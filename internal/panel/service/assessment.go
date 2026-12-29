package service

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/uuidv7"
)

// ErrAttemptRequired is returned when a student tries to view a shuffled Assessment item
// before starting their personal AssessmentAttempt.
var ErrAttemptRequired = errors.New("assessment attempt must be started before viewing shuffled item")

type AssessmentService struct {
	pool        *pgxpool.Pool
	assessments *store.AssessmentStore
	problems    *ProblemService
	audit       *auth.AuditService
	clk         clock.Clock
}

func NewAssessmentService(pool *pgxpool.Pool, problems *ProblemService, audit *auth.AuditService, clk clock.Clock) *AssessmentService {
	return &AssessmentService{pool, store.NewAssessmentStore(pool), problems, audit, clk}
}

type CreateAssessmentInput struct {
	store.Assessment
	InviteCode string `json:"invite_code"`
}

type AddAssessmentItemInput struct {
	ProblemID       uuid.UUID       `json:"problem_id"`
	RevisionID      *uuid.UUID      `json:"problem_revision_id"`
	Ordinal         int             `json:"ordinal"`
	MaxPoints       float64         `json:"max_points"`
	PolicyOverrides json.RawMessage `json:"policy_overrides"`
}

type UpdateAssessmentInput struct {
	ShuffleItems   *bool `json:"shuffle_items"`
	ShuffleOptions *bool `json:"shuffle_options"`
}

type UpdateAssessmentItemInput struct {
	PolicyOverrides json.RawMessage `json:"policy_overrides"`
}

type AssessmentView struct {
	store.Assessment
	MyRoles []string `json:"my_roles"`
}

type ListAssessmentsInput struct {
	View  string
	After *uuid.UUID
	Limit int
}

type latePenalty struct {
	Kind        string  `json:"kind"`
	Ratio       float64 `json:"ratio"`
	StepSeconds int     `json:"step_seconds"`
}

func invalidAssessment(reason string) error { return fmt.Errorf("%w: %s", ErrInvalidInput, reason) }

func assessmentError(err error) error {
	if errors.Is(err, store.ErrNotFound) || store.IsForeignKeyViolation(err) {
		return ErrNotFound
	}
	if store.IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func validatePolicy(p store.AssessmentPolicy, starts time.Time) error {
	if p.MaxSubmissions != nil && (*p.MaxSubmissions <= 0 || *p.MaxSubmissions > math.MaxInt32) || p.CooldownSeconds < 0 || p.CooldownSeconds > math.MaxInt32 {
		return invalidAssessment("invalid quota or cooldown")
	}
	if p.ScoringAggregation != "best_score" && p.ScoringAggregation != "latest_submission" {
		return invalidAssessment("invalid scoring_aggregation")
	}
	for _, v := range []string{p.DuringAssessment, p.AfterAssessment} {
		if !rbac.IsValidVisibilityLevel(v) {
			return invalidAssessment("invalid visibility policy")
		}
	}
	switch p.LatePolicy {
	case "reject":
	case "accept_no_penalty", "accept_with_penalty":
		if p.LateDeadline == nil || !p.LateDeadline.After(starts) {
			return invalidAssessment("a late_deadline after starts_at is required")
		}
	default:
		return invalidAssessment("invalid late_policy")
	}
	if p.LatePolicy == "accept_with_penalty" {
		var cfg latePenalty
		d := json.NewDecoder(strings.NewReader(string(p.LatePenaltyConfig)))
		d.DisallowUnknownFields()
		if d.Decode(&cfg) != nil || cfg.Ratio <= 0 || cfg.Ratio > 1 || cfg.Kind != "fixed" && (cfg.Kind != "step" || cfg.StepSeconds <= 0 || cfg.StepSeconds > math.MaxInt32) {
			return invalidAssessment("invalid late_penalty_config")
		}
	}
	return nil
}

func itemPolicy(a store.Assessment, override json.RawMessage) (store.AssessmentPolicy, error) {
	p := a.AssessmentPolicy
	raw := strings.TrimSpace(string(override))
	d := json.NewDecoder(strings.NewReader(raw))
	d.DisallowUnknownFields()
	if !strings.HasPrefix(raw, "{") || d.Decode(&p) != nil {
		return p, invalidAssessment("invalid policy_overrides")
	}
	return p, validatePolicy(p, a.StartsAt)
}

func (s *AssessmentService) Create(ctx context.Context, actor *auth.Principal, in CreateAssessmentInput) (store.Assessment, error) {
	if !actor.AllowsScope(rbac.ScopeAssessmentsWrite) || !rbac.CanCreateProblemOrAssessment(actor.User.GlobalRole) {
		return store.Assessment{}, ErrForbidden
	}
	a := in.Assessment
	a.Title = strings.TrimSpace(a.Title)
	if a.Title == "" || a.StartsAt.IsZero() || !a.EndsAt.After(a.StartsAt) || a.DurationSeconds != nil && (*a.DurationSeconds <= 0 || *a.DurationSeconds > math.MaxInt32) {
		return a, invalidAssessment("invalid title, time window or duration")
	}
	a.InviteCodeHash = nil
	switch a.AccessMode {
	case "public", "roster_only":
	case "invite_code":
		if in.InviteCode == "" || len(in.InviteCode) > 256 {
			return a, invalidAssessment("invite_code must contain 1 to 256 bytes")
		}
		hash := sha256.Sum256([]byte(in.InviteCode))
		a.InviteCodeHash = hash[:]
	default:
		return a, invalidAssessment("invalid access_mode")
	}
	if a.LatePolicy == "" {
		a.LatePolicy = "reject"
	}
	if len(a.LatePenaltyConfig) == 0 {
		a.LatePenaltyConfig = json.RawMessage(`{}`)
	}
	if a.ScoringAggregation == "" {
		a.ScoringAggregation = "best_score"
	}
	if a.DuringAssessment == "" {
		a.DuringAssessment = rbac.VisibilityScoreAndVerdictOnly
	}
	if a.AfterAssessment == "" {
		a.AfterAssessment = rbac.VisibilityFullFeedback
	}
	if err := validatePolicy(a.AssessmentPolicy, a.StartsAt); err != nil {
		return a, err
	}
	a.CreatedAt = s.clk.Now().UTC()
	a.ID = uuidv7.NewAt(a.CreatedAt)
	a.CreatedBy = actor.User.ID
	a.ClosedAt = nil
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.assessments.CreateTx(ctx, tx, a); err != nil {
			return err
		}
		_, err := s.assessments.GrantTx(ctx, tx, a.ID, a.CreatedBy, a.CreatedBy, store.AssessmentRoleManager, a.CreatedAt)
		return err
	})
	return a, err
}

func (s *AssessmentService) staffRole(ctx context.Context, tx pgx.Tx, actor *auth.Principal, id uuid.UUID) (string, error) {
	if actor == nil {
		return "", nil
	}
	if actor.User.GlobalRole == rbac.RoleAdmin {
		return store.AssessmentRoleManager, nil
	}
	manager, grader, _, err := s.assessments.Roles(ctx, tx, id, actor.User.ID)
	if manager {
		return store.AssessmentRoleManager, err
	}
	if grader {
		return store.AssessmentRoleGrader, err
	}
	return "", err
}

func (s *AssessmentService) StaffRole(ctx context.Context, actor *auth.Principal, id uuid.UUID) (string, error) {
	return s.staffRole(ctx, nil, actor, id)
}

func (s *AssessmentService) manage(ctx context.Context, tx pgx.Tx, actor *auth.Principal, id uuid.UUID, requiredScope string) error {
	if !actor.AllowsScope(requiredScope) {
		return ErrForbidden
	}
	role, err := s.staffRole(ctx, tx, actor, id)
	if err != nil {
		return err
	}
	if role != store.AssessmentRoleManager {
		return ErrForbidden
	}
	return nil
}

func (s *AssessmentService) Members(ctx context.Context, actor *auth.Principal, id uuid.UUID) ([]store.AssessmentMember, error) {
	if err := s.manage(ctx, nil, actor, id, rbac.ScopeAssessmentsRead); err != nil {
		return nil, err
	}
	return s.assessments.Members(ctx, id)
}

func (s *AssessmentService) SetMember(ctx context.Context, actor *auth.Principal, id, user uuid.UUID, role string, grant bool, ip string) error {
	if role != store.AssessmentRoleManager && role != store.AssessmentRoleGrader && role != store.AssessmentRoleParticipant {
		return invalidAssessment("invalid member role")
	}
	return assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.assessments.LockTx(ctx, tx, id); err != nil {
			return err
		}
		if err := s.manage(ctx, tx, actor, id, rbac.ScopeAssessmentsWrite); err != nil {
			return err
		}
		var changed bool
		var err error
		action := auth.AuditActionAssessmentMemberRoleGranted
		if grant {
			changed, err = s.assessments.GrantTx(ctx, tx, id, user, actor.User.ID, role, s.clk.Now().UTC())
		} else {
			changed, err = s.assessments.RevokeTx(ctx, tx, id, user, role)
			action = auth.AuditActionAssessmentMemberRoleRevoked
			if err == nil && changed && role == store.AssessmentRoleManager {
				n, countErr := s.assessments.ManagerCountTx(ctx, tx, id)
				if countErr != nil {
					return countErr
				}
				if n == 0 {
					return ErrConflict
				}
			}
		}
		if err != nil || !changed {
			return err
		}
		if !grant && role != store.AssessmentRoleParticipant {
			if err := s.requireReviewers(ctx, tx, id); err != nil {
				return err
			}
		}
		actorID, actorType := auth.ActorFromPrincipal(actor)
		return s.audit.RecordTx(ctx, tx, auth.AuditEntry{ActorUserID: actorID, ActorType: actorType, Action: action, TargetType: "assessment", TargetID: id.String(), IPAddress: ip, Metadata: map[string]any{"user_id": user, "role": role}})
	}))
}

func (s *AssessmentService) requireReviewers(ctx context.Context, tx pgx.Tx, id uuid.UUID) error {
	w, err := s.assessments.ReviewWorkload(ctx, tx, id)
	if err != nil {
		return err
	}
	if w.Count > 0 && w.Reviewers == 0 {
		return fmt.Errorf("%w: manual review requires an active assessment manager or grader", ErrConflict)
	}
	return nil
}

func (s *AssessmentService) AddItem(ctx context.Context, actor *auth.Principal, id uuid.UUID, in AddAssessmentItemInput) (item store.AssessmentItem, err error) {
	err = assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		a, err := s.assessments.LockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.manage(ctx, tx, actor, id, rbac.ScopeAssessmentsWrite); err != nil {
			return err
		}
		if !(in.MaxPoints > 0) || math.IsInf(in.MaxPoints, 0) || in.Ordinal < 0 || in.Ordinal > math.MaxInt32 {
			return invalidAssessment("invalid max_points or ordinal")
		}
		if len(in.PolicyOverrides) == 0 {
			in.PolicyOverrides = json.RawMessage(`{}`)
		}
		if _, err := itemPolicy(a, in.PolicyOverrides); err != nil {
			return err
		}
		problem, rev, err := s.problems.resolvePinableRevisionTx(ctx, tx, actor, in.ProblemID, in.RevisionID)
		if err != nil {
			return err
		}
		now := s.clk.Now().UTC()
		item = store.AssessmentItem{ID: uuidv7.NewAt(now), AssessmentID: id, ProblemID: problem.ID, PinnedRevisionID: rev.ID, Ordinal: in.Ordinal, MaxPoints: in.MaxPoints, PolicyOverrides: in.PolicyOverrides, CreatedAt: now}
		if err := s.assessments.CreateItemTx(ctx, tx, &item); err != nil {
			return err
		}
		return s.requireReviewers(ctx, tx, id)
	}))
	return
}

func (s *AssessmentService) admitted(ctx context.Context, tx pgx.Tx, actor *auth.Principal, a store.Assessment) (bool, error) {
	if actor == nil {
		return false, nil
	}
	if a.AccessMode == "public" {
		return true, nil
	}
	_, _, participant, err := s.assessments.Roles(ctx, tx, a.ID, actor.User.ID)
	return participant, err
}

func (s *AssessmentService) Join(ctx context.Context, actor *auth.Principal, id uuid.UUID, code string) error {
	if !actor.AllowsScope(rbac.ScopeAssessmentsWrite) || actor.User.GlobalRole != rbac.RoleStudent {
		return ErrForbidden
	}
	return assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		a, err := s.assessments.LockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		admitted, err := s.admitted(ctx, tx, actor, a)
		if err != nil || admitted {
			return err
		}
		hash := sha256.Sum256([]byte(code))
		if a.AccessMode != "invite_code" || subtle.ConstantTimeCompare(hash[:], a.InviteCodeHash) != 1 {
			return ErrForbidden
		}
		if a.ClosedAt != nil || !s.clk.Now().Before(a.EndsAt) {
			return ErrConflict
		}
		_, err = s.assessments.GrantTx(ctx, tx, id, actor.User.ID, actor.User.ID, store.AssessmentRoleParticipant, s.clk.Now().UTC())
		return err
	}))
}

func (s *AssessmentService) Start(ctx context.Context, actor *auth.Principal, id uuid.UUID) (attempt store.AssessmentAttempt, err error) {
	if !actor.AllowsScope(rbac.ScopeAssessmentsWrite) || actor.User.GlobalRole != rbac.RoleStudent {
		return attempt, ErrForbidden
	}
	err = assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		a, err := s.assessments.LockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		ok, err := s.admitted(ctx, tx, actor, a)
		if err != nil {
			return err
		}
		if !ok {
			return ErrForbidden
		}
		now := s.clk.Now().UTC()
		if a.ClosedAt != nil || now.Before(a.StartsAt) || !now.Before(a.EndsAt) {
			return ErrConflict
		}
		end := a.EndsAt
		if a.DurationSeconds != nil {
			if personal := now.Add(time.Duration(*a.DurationSeconds) * time.Second); personal.Before(end) {
				end = personal
			}
		}
		attempt, err = s.assessments.StartAttemptTx(ctx, tx, store.AssessmentAttempt{ID: uuidv7.NewAt(now), AssessmentID: id, UserID: actor.User.ID, StartedAt: now, EffectiveDeadline: end})
		return err
	}))
	return
}

func (s *AssessmentService) Close(ctx context.Context, actor *auth.Principal, id uuid.UUID) error {
	return assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.assessments.LockTx(ctx, tx, id); err != nil {
			return err
		}
		if err := s.manage(ctx, tx, actor, id, rbac.ScopeAssessmentsWrite); err != nil {
			return err
		}
		return s.assessments.CloseTx(ctx, tx, id, s.clk.Now().UTC())
	}))
}

func (s *AssessmentService) viewAccess(ctx context.Context, actor *auth.Principal, id uuid.UUID) (store.Assessment, string, error) {
	if !actor.AllowsScope(rbac.ScopeAssessmentsRead) {
		return store.Assessment{}, "", ErrForbidden
	}
	a, err := s.assessments.Get(ctx, id)
	if err != nil {
		return a, "", assessmentError(err)
	}
	staff, err := s.StaffRole(ctx, actor, id)
	if err != nil || staff != "" {
		return a, staff, err
	}
	ok, err := s.admitted(ctx, nil, actor, a)
	if err != nil {
		return a, "", err
	}
	if !ok {
		return a, "", ErrForbidden
	}
	return a, "", nil
}

type AssessmentDetail struct {
	Assessment     store.Assessment         `json:"assessment"`
	Items          []store.AssessmentItem   `json:"items"`
	MyRoles        []string                 `json:"my_roles"`
	MyAttempt      *store.AssessmentAttempt `json:"my_attempt"`
	ReviewWorkload *store.ReviewWorkload    `json:"review_workload,omitempty"`
}

func (s *AssessmentService) Get(ctx context.Context, actor *auth.Principal, id uuid.UUID) (AssessmentDetail, error) {
	a, role, err := s.viewAccess(ctx, actor, id)
	if err != nil {
		return AssessmentDetail{}, err
	}
	detail := AssessmentDetail{Assessment: a, Items: []store.AssessmentItem{}}
	if role != "" || !s.clk.Now().Before(a.StartsAt) {
		detail.Items, err = s.assessments.Items(ctx, id)
		if err != nil {
			return AssessmentDetail{}, err
		}
	}
	if role == store.AssessmentRoleManager {
		workload, err := s.assessments.ReviewWorkload(ctx, nil, id)
		if err != nil {
			return AssessmentDetail{}, err
		}
		detail.ReviewWorkload = &workload
	}
	detail.MyRoles, detail.MyAttempt, err = s.MyRolesAndAttempt(ctx, actor, id)
	return detail, err
}

func (s *AssessmentService) Collaboration(ctx context.Context, actor *auth.Principal) (store.AssessmentCollaboration, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeAssessmentsRead) {
		return store.AssessmentCollaboration{}, ErrForbidden
	}
	return s.assessments.Collaboration(ctx, actor.User.ID)
}

func (s *AssessmentService) List(ctx context.Context, actor *auth.Principal, in ListAssessmentsInput) ([]AssessmentView, *uuid.UUID, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeAssessmentsRead) {
		return nil, nil, ErrForbidden
	}
	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	isAdmin := actor.User.GlobalRole == rbac.RoleAdmin
	var roles []string
	switch in.View {
	case "":
	case "manage":
		roles = []string{store.AssessmentRoleManager}
	case "review":
		roles = []string{store.AssessmentRoleManager, store.AssessmentRoleGrader}
	default:
		return nil, nil, ErrInvalidInput
	}
	rows, err := s.assessments.ListVisible(ctx, actor.User.ID, isAdmin, roles, in.After, limit+1)
	if err != nil {
		return nil, nil, err
	}
	var next *uuid.UUID
	if len(rows) > limit {
		rows = rows[:limit]
		cursor := rows[len(rows)-1].ID
		next = &cursor
	}
	ids := make([]uuid.UUID, len(rows))
	for i, a := range rows {
		ids[i] = a.ID
	}
	roleMap, err := s.assessments.UserRolesForAssessments(ctx, actor.User.ID, ids)
	if err != nil {
		return nil, nil, err
	}
	views := make([]AssessmentView, 0, len(rows))
	for _, a := range rows {
		roles := roleMap[a.ID]
		if roles == nil {
			roles = []string{}
		}
		views = append(views, AssessmentView{
			Assessment: a,
			MyRoles:    roles,
		})
	}
	return views, next, nil
}

func (s *AssessmentService) MyRolesAndAttempt(ctx context.Context, actor *auth.Principal, id uuid.UUID) ([]string, *store.AssessmentAttempt, error) {
	if actor == nil {
		return []string{}, nil, nil
	}
	roleMap, err := s.assessments.UserRolesForAssessments(ctx, actor.User.ID, []uuid.UUID{id})
	if err != nil {
		return nil, nil, err
	}
	roles := roleMap[id]
	if roles == nil {
		roles = []string{}
	}
	attempt, err := s.assessments.GetAttempt(ctx, id, actor.User.ID)
	if errors.Is(err, store.ErrNotFound) {
		return roles, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	return roles, &attempt, nil
}

func (s *AssessmentService) Update(ctx context.Context, actor *auth.Principal, id uuid.UUID, in UpdateAssessmentInput) (updated store.Assessment, err error) {
	err = assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		a, err := s.assessments.LockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.manage(ctx, tx, actor, id, rbac.ScopeAssessmentsWrite); err != nil {
			return err
		}
		shuffleItems := a.ShuffleItems
		if in.ShuffleItems != nil {
			shuffleItems = *in.ShuffleItems
		}
		shuffleOptions := a.ShuffleOptions
		if in.ShuffleOptions != nil {
			shuffleOptions = *in.ShuffleOptions
		}
		updated, err = s.assessments.UpdateShuffleTx(ctx, tx, id, shuffleItems, shuffleOptions, s.clk.Now().UTC())
		return err
	}))
	return
}

func (s *AssessmentService) UpdateItem(ctx context.Context, actor *auth.Principal, id, itemID uuid.UUID, in UpdateAssessmentItemInput) (item store.AssessmentItem, err error) {
	err = assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		a, err := s.assessments.LockTx(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := s.manage(ctx, tx, actor, id, rbac.ScopeAssessmentsWrite); err != nil {
			return err
		}
		if len(in.PolicyOverrides) == 0 {
			in.PolicyOverrides = json.RawMessage(`{}`)
		}
		if _, err := itemPolicy(a, in.PolicyOverrides); err != nil {
			return err
		}
		item, err = s.assessments.UpdateItemPolicyOverridesTx(ctx, tx, id, itemID, in.PolicyOverrides)
		return err
	}))
	return
}

func (s *AssessmentService) ResolveItemPolicy(ctx context.Context, assessmentID, itemID uuid.UUID) (store.AssessmentPolicy, error) {
	a, err := s.assessments.Get(ctx, assessmentID)
	if err != nil {
		return store.AssessmentPolicy{}, assessmentError(err)
	}
	item, err := s.assessments.GetItem(ctx, nil, assessmentID, itemID)
	if err != nil {
		return store.AssessmentPolicy{}, assessmentError(err)
	}
	return itemPolicy(a, item.PolicyOverrides)
}

func (s *AssessmentService) ItemRevision(ctx context.Context, actor *auth.Principal, id, itemID uuid.UUID, solve bool) (any, error) {
	a, role, err := s.viewAccess(ctx, actor, id)
	if err != nil {
		return nil, err
	}
	if role == "" && s.clk.Now().Before(a.StartsAt) {
		return nil, ErrForbidden
	}
	item, err := s.assessments.GetItem(ctx, nil, id, itemID)
	if err != nil {
		return nil, assessmentError(err)
	}
	rev, err := s.problems.getStoredRevision(ctx, item.PinnedRevisionID)
	if err != nil {
		return nil, assessmentError(err)
	}
	public, err := s.problems.projectRevisionForStudent(ctx, rev)
	if err != nil {
		return public, err
	}
	if role == "" {
		if policy, pErr := itemPolicy(a, item.PolicyOverrides); pErr == nil && (policy.ShuffleItems || policy.ShuffleOptions) {
			attempt, aErr := s.assessments.GetAttempt(ctx, id, actor.User.ID)
			if aErr != nil {
				if errors.Is(aErr, store.ErrNotFound) {
					return nil, ErrAttemptRequired
				}
				return nil, assessmentError(aErr)
			}
			applyAssessmentShuffleToRevision(&public, attempt.ID, rev.ID, policy.ShuffleItems, policy.ShuffleOptions)
		}
		return public, nil
	}
	if solve {
		return public, nil
	}
	if rev.ProblemKind == store.ProblemKindGroup && len(public.GroupMembers) > 0 {
		for i := range public.GroupMembers {
			childRev, err := s.problems.getStoredRevision(ctx, public.GroupMembers[i].ChildProblemRevisionID)
			if err != nil {
				return nil, assessmentError(err)
			}
			public.GroupMembers[i].ProblemConfig = json.RawMessage(childRev.ProblemConfigJSON)
		}
	}
	return itemReviewView{public, rev.ProblemConfigJSON}, nil
}

type itemReviewView struct {
	RevisionPublicView
	ReviewConfig json.RawMessage `json:"problem_config"`
}

func (s *AssessmentService) AuthorizeSubmission(ctx context.Context, actor *auth.Principal, sub store.Submission) (rbac.SubmissionRole, error) {
	if actor == nil {
		return rbac.SubmissionRoleNone, nil
	}
	role, err := s.StaffRole(ctx, actor, *sub.AssessmentID)
	if err != nil {
		return rbac.SubmissionRoleNone, err
	}
	return rbac.ResolveSubmissionRole(rbac.SubmissionRoleInput{
		GlobalRole:          actor.User.GlobalRole,
		InAssessment:        true,
		AssessmentStaffRole: role,
		IsOwner:             sub.UserID == actor.User.ID,
	}), nil
}
