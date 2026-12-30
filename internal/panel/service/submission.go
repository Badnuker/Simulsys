package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/answerfiles"
	"simulsys/answertext"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/evaluation"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/jsonschema"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/shared/uuidv7"
)

// WorkUnitEnqueuer notifies the scheduler when a new Queued Work Unit has been durably committed.
type WorkUnitEnqueuer interface {
	Enqueue(workUnitID uuid.UUID)
}

// SubmissionConfig supplies all dependencies for constructing a fully initialized SubmissionService.
type SubmissionConfig struct {
	Pool        *pgxpool.Pool
	Plugins     *PluginService
	Blobs       *blobstore.Service
	Assessments *AssessmentService
	Lifecycle   *evaluation.Lifecycle
	Canceler    EvaluationCanceler
	Audit       *auth.AuditService
	Events      auth.EventBroker
	Enqueuer    WorkUnitEnqueuer
	Clock       clock.Clock
}

// AnswerAttachment is a single attachment entry inside Answer Payload.
type AnswerAttachment struct {
	MemberID    string `json:"member_id,omitempty"`
	ReferenceID string `json:"reference_id,omitempty"`
	ArtifactID  string `json:"artifact_id,omitempty"`
	Name        string `json:"name"`
	SHA256      string `json:"sha256"`
	SizeBytes   int64  `json:"size_bytes"`
	Kind        string `json:"kind,omitempty"`
	MediaType   string `json:"media_type,omitempty"`
	Label       string `json:"label,omitempty"`
}

// AnswerPayload is the canonical immutable Answer Payload envelope: { schema_version, content, attachments[] }.
type AnswerPayload struct {
	SchemaVersion string             `json:"schema_version"`
	Content       json.RawMessage    `json:"content"`
	Attachments   []AnswerAttachment `json:"attachments"`
}

// CreateFreePracticeSubmissionInput carries inputs for open-practice submission creation.
type CreateFreePracticeSubmissionInput struct {
	ProblemRevisionID *uuid.UUID
	AnswerPayload     AnswerPayload
}

// SubmissionView is the JSON view returned for a Submission.
type SubmissionView struct {
	ID                       uuid.UUID            `json:"id"`
	UserID                   uuid.UUID            `json:"user_id"`
	ProblemID                uuid.UUID            `json:"problem_id"`
	ProblemRevisionID        uuid.UUID            `json:"problem_revision_id"`
	AssessmentID             *uuid.UUID           `json:"assessment_id"`
	AssessmentItemID         *uuid.UUID           `json:"assessment_item_id"`
	AssessmentAttemptID      *uuid.UUID           `json:"assessment_attempt_id"`
	AnswerPayload            json.RawMessage      `json:"answer_payload"`
	FileDownloadRestricted   bool                 `json:"file_download_restricted,omitempty"`
	IsLate                   bool                 `json:"is_late"`
	LatePenaltyRatio         float64              `json:"late_penalty_ratio"`
	ActiveEvaluationID       *uuid.UUID           `json:"active_evaluation_id"`
	RejudgeInProgress        bool                 `json:"rejudge_in_progress"`
	EffectiveStatus          string               `json:"effective_status"`
	EffectiveVerdict         *string              `json:"effective_verdict"`
	EffectiveNormalizedScore *float64             `json:"effective_normalized_score"`
	EffectivePoints          *float64             `json:"effective_points,omitempty"`
	ScoredPortion            *store.ScoredPortion `json:"scored_portion,omitempty"`
	GradebookPoints          *float64             `json:"gradebook_points,omitempty"`
	HasReviewRecord          bool                 `json:"has_review_record"`
	LateWaived               bool                 `json:"late_waived"`
	CreatedAt                time.Time            `json:"created_at"`
}

// EvaluationView is the JSON view returned for an Evaluation, including role-redacted Grade Report
// and 3-tier redacted DiagnosticSummary.
type EvaluationView struct {
	ID                       uuid.UUID                       `json:"id"`
	SubmissionID             uuid.UUID                       `json:"submission_id"`
	ActiveEvaluationID       *uuid.UUID                      `json:"active_evaluation_id,omitempty"`
	RejudgeInProgress        bool                            `json:"rejudge_in_progress,omitempty"`
	EffectivePoints          *float64                        `json:"effective_points,omitempty"`
	HasReviewRecord          bool                            `json:"has_review_record,omitempty"`
	ParentEvaluationID       *uuid.UUID                      `json:"parent_evaluation_id,omitempty"`
	GroupMemberID            *string                         `json:"group_member_id,omitempty"`
	EvalSeq                  int                             `json:"eval_seq"`
	TriggerKind              string                          `json:"trigger_kind"`
	RejudgeBatchID           *uuid.UUID                      `json:"rejudge_batch_id,omitempty"`
	Status                   string                          `json:"status"`
	Verdict                  *string                         `json:"verdict"`
	AutoNormalizedScore      *float64                        `json:"auto_normalized_score"`
	EffectiveNormalizedScore *float64                        `json:"effective_normalized_score"`
	Summary                  string                          `json:"summary,omitempty"`
	Report                   *gradereport.GradeReport        `json:"report,omitempty"`
	MemberEvaluations        []MemberEvaluationView          `json:"member_evaluations,omitempty"`
	LiveProgress             *stageddag.LiveProgressSnapshot `json:"live_progress,omitempty"`
	DiagnosticSummary        any                             `json:"diagnostic_summary,omitempty"`
	StartedAt                *time.Time                      `json:"started_at,omitempty"`
	FinishedAt               *time.Time                      `json:"finished_at,omitempty"`
	CreatedAt                time.Time                       `json:"created_at"`
	UpdatedAt                time.Time                       `json:"updated_at"`
}

// CreateSubmissionResult is returned by POST /api/v1/problems/{problem_id}/submissions.
type CreateSubmissionResult struct {
	Submission SubmissionView `json:"submission"`
	Evaluation EvaluationView `json:"evaluation"`
}

// SubmissionService manages immutable Submissions, initial Evaluation creation,
// role- and visibility-redacted Grade Report queries, and /data/v1/ submission artifact authorization.
type SubmissionService struct {
	execution evaluationSupport

	pool           *pgxpool.Pool
	submissions    *store.SubmissionStore
	evaluations    *store.EvaluationStore
	workUnits      *store.WorkUnitStore
	problems       *store.ProblemStore
	rejudgeBatches *store.RejudgeBatchStore
	rejudgeWake    chan struct{}
	blobs          *blobstore.Service
	pluginSvc      *PluginService
	assessments    *AssessmentService
	events         auth.EventBroker
	enqueuer       WorkUnitEnqueuer
	clk            clock.Clock
}

func NewSubmissionService(cfg SubmissionConfig) *SubmissionService {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	return &SubmissionService{
		execution: evaluationSupport{
			lifecycle: cfg.Lifecycle,
			canceler:  cfg.Canceler,
			audit:     cfg.Audit,
		},
		pool:           cfg.Pool,
		submissions:    store.NewSubmissionStore(cfg.Pool),
		evaluations:    store.NewEvaluationStore(cfg.Pool),
		workUnits:      store.NewWorkUnitStore(cfg.Pool),
		rejudgeBatches: store.NewRejudgeBatchStore(cfg.Pool),
		rejudgeWake:    make(chan struct{}, 1),
		problems:       store.NewProblemStore(cfg.Pool),
		blobs:          cfg.Blobs,
		pluginSvc:      cfg.Plugins,
		assessments:    cfg.Assessments,
		events:         cfg.Events,
		enqueuer:       cfg.Enqueuer,
		clk:            clk,
	}
}

// SubmissionStore returns the underlying SubmissionStore (e.g. for RevisionReferenceChecker wiring).
func (s *SubmissionService) SubmissionStore() *store.SubmissionStore {
	return s.submissions
}

// EventBroker returns the live EventBroker attached to this SubmissionService (may be nil).
func (s *SubmissionService) EventBroker() auth.EventBroker {
	return s.events
}

// CreateFreePracticeSubmission creates an immutable open-practice Submission (assessment_id = NULL,
// assessment_attempt_id = NULL), permanently bound to a published Problem Revision, validates
// Answer Payload against manifest.answer_payload_schema, allocates eval_seq=1 under Submission row lock
// with initial status=Pending and verdict=NULL, immediately sets active_evaluation_id, creates the
// initial Queued Work Unit, and notifies the Scheduler after DB commit.
func (s *SubmissionService) CreateFreePracticeSubmission(
	ctx context.Context,
	actor *auth.Principal,
	problemID uuid.UUID,
	in CreateFreePracticeSubmissionInput,
) (CreateSubmissionResult, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsWrite) {
		return CreateSubmissionResult{}, ErrForbidden
	}

	rev, err := s.practiceRevision(ctx, actor, problemID, in.ProblemRevisionID)
	if err != nil {
		return CreateSubmissionResult{}, err
	}

	sub := store.Submission{UserID: actor.User.ID, ProblemID: problemID, ProblemRevisionID: rev.ID, CreatedAt: s.clk.Now().UTC()}
	var result CreateSubmissionResult
	var workIDs []uuid.UUID
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		result, workIDs, err = s.createSubmissionTx(ctx, tx, sub, rev, in.AnswerPayload, store.WorkUnitPriorityNormalSubmission)
		return err
	})
	if err == nil && s.enqueuer != nil {
		for _, workID := range workIDs {
			s.enqueuer.Enqueue(workID)
		}
	}
	return result, err
}

func (s *SubmissionService) createSubmissionTx(ctx context.Context, tx pgx.Tx, sub store.Submission, rev store.ProblemRevision, payload AnswerPayload, priority string) (CreateSubmissionResult, []uuid.UUID, error) {
	if rev.ProblemKind == store.ProblemKindGroup {
		return s.createGroupSubmissionTx(ctx, tx, sub, rev, payload, priority)
	}
	var result CreateSubmissionResult
	pluginRec, manifest, err := decodeStoredPlugin(s.pluginSvc.plugins.GetForSubmissionTx(ctx, tx, rev.PluginID, rev.PluginVersion))
	if err != nil {
		return result, nil, err
	}
	if !pluginRec.Enabled {
		return result, nil, fmt.Errorf("%w: plugin %s@%s is disabled", ErrPluginDisabled, rev.PluginID, rev.PluginVersion)
	}
	if err := requireActivatedExecutionMode(pluginRec.ExecutionMode); err != nil {
		return result, nil, err
	}
	for _, file := range payload.Attachments {
		if file.MemberID != "" {
			return result, nil, fmt.Errorf("%w: unexpected group member", ErrInvalidInput)
		}
	}
	canonical, attachments, err := ValidateAndCanonicalizeAnswerPayload(manifest, payload)
	if err != nil {
		return result, nil, err
	}
	scope := uploadScope(sub, "")
	images, err := checkTextAnswer(ctx, tx, sub, scope, manifest, rev, payload.Content, len(attachments) > 0)
	if err != nil {
		return result, nil, err
	}
	if manifest.AnswerFilePolicy {
		if err := s.checkAnswerFiles(ctx, tx, sub, rev, manifest, scope, payload); err != nil {
			return result, nil, err
		}
	}
	now := sub.CreatedAt
	sub.ID = uuidv7.NewAt(now)
	sub.AnswerPayloadJSON = canonical
	sub.EffectiveStatus = gradereport.StatusPending
	if err := s.submissions.CreateTx(ctx, tx, sub); err != nil {
		return result, nil, err
	}
	ev, workID, err := s.createEvaluationTx(ctx, tx, store.Evaluation{
		SubmissionID: sub.ID, TriggerKind: store.EvalTriggerInitial, CreatedAt: now,
	}, pluginRec.ExecutionMode, priority)
	if err != nil {
		return result, nil, err
	}
	if err := s.submissions.SetActiveEvaluationTx(ctx, tx, sub.ID, ev.ID); err != nil {
		return result, nil, err
	}
	if !manifest.AnswerFilePolicy {
		scope = ""
	}
	if err := s.referenceAttachmentsTx(ctx, tx, sub, attachments, scope, images); err != nil {
		return result, nil, err
	}
	sub.ActiveEvaluationID = &ev.ID
	sub.NextEvalSeq = ev.EvalSeq
	return CreateSubmissionResult{Submission: toSubmissionView(sub), Evaluation: toEvaluationView(ev, nil, nil)}, []uuid.UUID{workID}, nil
}

func supportsAnswerText(manifest PluginManifest) bool {
	var schema struct {
		Text bool `json:"x-answer-text"`
	}
	return json.Unmarshal(manifest.AnswerPayloadSchema, &schema) == nil && schema.Text
}

// Assessment submissions keep soft failures for review. Image ownership,
// unlike a word minimum, is a hard check in every submission context.
func checkTextAnswer(ctx context.Context, tx pgx.Tx, sub store.Submission, scope string, manifest PluginManifest, rev store.ProblemRevision, content []byte, hasAttachments bool) ([]blobstore.SubmissionAttachmentClaim, error) {
	if !supportsAnswerText(manifest) {
		return nil, nil
	}
	var answer answertext.Content
	if len(content) != 0 {
		if err := json.Unmarshal(content, &answer); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
	}
	if sub.AssessmentID != nil && len(answer.InlineImages) == 0 {
		return nil, nil
	}
	var config answerfiles.Rules
	if err := json.Unmarshal(rev.ProblemConfigJSON, &config); err != nil {
		return nil, err
	}
	var text answertext.Rules
	if config.AnswerMode != "file" {
		if err := json.Unmarshal(rev.ProblemConfigJSON, &text); err != nil {
			return nil, err
		}
	}
	var images []blobstore.SubmissionAttachmentClaim
	if len(answer.InlineImages) != 0 {
		if !manifest.AnswerFilePolicy || config.AnswerMode == "file" || !text.ImagesAllowed() {
			return nil, fmt.Errorf("%w: inline images are disabled", ErrInvalidInput)
		}
		var err error
		images, err = checkInlineImages(ctx, tx, sub, scope, answer)
		if err != nil {
			return nil, err
		}
	}
	if sub.AssessmentID == nil {
		online := false
		if config.AnswerMode != "file" {
			words := text.Count(answer.Text)
			online = words > 0 || len(images) > 0
			if online {
				if issue := text.Issue(words); issue != "" {
					return nil, fmt.Errorf("%w: %s", ErrInvalidInput, issue)
				}
			}
		}
		if issue := config.RequirementIssue(online, hasAttachments); issue != "" {
			return nil, fmt.Errorf("%w: %s", ErrInvalidInput, issue)
		}
	}
	return images, nil
}

func requireActivatedExecutionMode(mode string) error {
	if mode != store.ExecutionModeSingleShot && mode != store.ExecutionModeStagedDAG {
		return fmt.Errorf("%w: execution mode %q is not activated", ErrInvalidInput, mode)
	}
	return nil
}

func (s *SubmissionService) createEvaluationTx(ctx context.Context, tx pgx.Tx, ev store.Evaluation, executionMode, priority string) (store.Evaluation, uuid.UUID, error) {
	seq, err := s.submissions.AllocateNextEvalSeqTx(ctx, tx, ev.SubmissionID)
	if err != nil {
		return ev, uuid.Nil, err
	}
	now := ev.CreatedAt
	ev.ID, ev.EvalSeq, ev.Status, ev.UpdatedAt = uuidv7.NewAt(now), seq, gradereport.StatusPending, now
	if err := s.evaluations.CreateTx(ctx, tx, ev); err != nil {
		return ev, uuid.Nil, err
	}
	workID := uuidv7.NewAt(now)
	stageID, unitID, kind := "single_shot", "single_shot", store.WorkUnitKindSingleShot
	if executionMode == store.ExecutionModeStagedDAG {
		stageID, unitID, kind = stageddag.PlanStageID, stageddag.PlanUnitID, store.WorkUnitKindPlan
	}
	err = s.workUnits.CreateTx(ctx, tx, store.WorkUnit{
		ID: workID, EvaluationID: ev.ID, StageID: stageID, UnitID: unitID,
		Kind: kind, ExecutionClass: store.ExecutionClassLightweight, Priority: priority,
		Status: store.WorkUnitStatusQueued, MaxAttempts: 3, UnitPayloadJSON: []byte(`{}`), CreatedAt: now, UpdatedAt: now,
	})
	return ev, workID, err
}

func (s *SubmissionService) referenceAttachmentsTx(ctx context.Context, tx pgx.Tx, sub store.Submission, attachments []AnswerAttachment, scope string, claims []blobstore.SubmissionAttachmentClaim) error {
	if len(attachments) == 0 && len(claims) == 0 {
		return nil
	}
	if claims == nil {
		claims = make([]blobstore.SubmissionAttachmentClaim, 0, len(attachments))
	}
	for _, att := range attachments {
		claims = append(claims, blobstore.SubmissionAttachmentClaim{
			Scope:     scope,
			SHA256:    att.SHA256,
			SizeBytes: att.SizeBytes,
		})
	}
	if err := s.blobs.BindSubmissionAttachmentsTx(ctx, tx, sub.UserID, sub.ID, claims, sub.CreatedAt); err != nil {
		if errors.Is(err, blobstore.ErrInvalidSubmissionAttachment) {
			return fmt.Errorf("%w: %v", ErrInvalidInput, err)
		}
		return err
	}
	return nil
}

// ListSubmissionsInput configures cursor-paginated submission listing via GET /api/v1/submissions.
type ListSubmissionsInput struct {
	View         string
	ProblemID    *uuid.UUID
	AssessmentID *uuid.UUID
	Status       string
	Verdict      string
	After        *uuid.UUID
	Limit        int
}

// ListSubmissions returns a cursor-paginated, role-scoped, and visibility-redacted page of Submissions.
//   - view=mine: owner-only results and disclosure policy, regardless of staff permissions.
//   - Admin: global visibility across all submissions matching filters by default.
//   - Assessment Manager / Grader passing an authorized assessment_id: all submissions in that assessment.
//   - All other callers (Student or non-collaborator): strictly scoped to own submissions with visibility redaction.
func (s *SubmissionService) ListSubmissions(
	ctx context.Context,
	actor *auth.Principal,
	in ListSubmissionsInput,
) ([]SubmissionView, *uuid.UUID, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return nil, nil, ErrForbidden
	}

	status := strings.TrimSpace(in.Status)
	if status != "" && !isValidEvaluationStatus(status) {
		return nil, nil, fmt.Errorf("%w: invalid status %q", ErrInvalidInput, status)
	}
	verdict := strings.TrimSpace(in.Verdict)
	if verdict != "" && !gradereport.IsValidEvaluationTopLevelVerdict(verdict) {
		return nil, nil, fmt.Errorf("%w: invalid verdict %q", ErrInvalidInput, verdict)
	}

	limit := in.Limit
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}

	role := rbac.SubmissionRoleOwnerStudent
	if in.View != "mine" {
		if actor.User.GlobalRole == rbac.RoleAdmin {
			role = rbac.SubmissionRoleAdmin
		} else if in.AssessmentID != nil && s.assessments != nil {
			staff, err := s.assessments.StaffRole(ctx, actor, *in.AssessmentID)
			if err != nil {
				return nil, nil, err
			}
			if authorized := rbac.AssessmentStaffSubmissionRole(staff); authorized.IsStaffViewer() {
				role = authorized
			}
		}
	}

	filter := store.SubmissionFilter{
		ProblemID:    in.ProblemID,
		AssessmentID: in.AssessmentID,
		Status:       status,
		Verdict:      verdict,
		After:        in.After,
		Limit:        limit + 1,
	}
	switch in.View {
	case "", "mine":
		if !role.IsStaffViewer() {
			filter.UserID = &actor.User.ID
		}
	case "review":
		if in.AssessmentID == nil || !role.IsStaffViewer() {
			return nil, nil, ErrForbidden
		}
		filter.ExcludeUserID = &actor.User.ID
	default:
		return nil, nil, ErrInvalidInput
	}

	// For non-staff callers filtering by verdict, hidden assessment submissions must be excluded
	// without causing premature short pages; loop over cursor windows until we fill limit+1 visible rows or exhaust.
	type visKey struct {
		assessmentID uuid.UUID
		itemID       uuid.UUID
	}
	visCache := make(map[visKey]rbac.VisibilityPolicy)
	resolveOwnerVisibility := func(sub store.Submission) (rbac.VisibilityPolicy, error) {
		if sub.AssessmentID == nil || sub.AssessmentItemID == nil {
			return rbac.FullVisibility(), nil
		}
		key := visKey{assessmentID: *sub.AssessmentID, itemID: *sub.AssessmentItemID}
		if v, ok := visCache[key]; ok {
			return v, nil
		}
		v, err := s.visibilityFor(ctx, rbac.SubmissionRoleOwnerStudent, sub)
		if err != nil {
			return rbac.VisibilityPolicy{}, err
		}
		visCache[key] = v
		return v, nil
	}

	out := make([]SubmissionView, 0, limit)
	var nextCursor *uuid.UUID
	for {
		rows, err := s.submissions.List(ctx, filter)
		if err != nil {
			return nil, nil, err
		}
		if len(rows) == 0 {
			break
		}
		for _, sub := range rows {
			vis := rbac.FullVisibility()
			if !role.IsStaffViewer() && sub.AssessmentID != nil {
				vis, err = resolveOwnerVisibility(sub)
				if err != nil {
					return nil, nil, err
				}
				if vis.Level == rbac.VisibilityNone && verdict != "" {
					// Never expose existence of a hidden verdict through ?verdict= filter.
					continue
				}
			}
			if len(out) == limit {
				lastID := out[limit-1].ID
				nextCursor = &lastID
				return out, nextCursor, nil
			}
			out = append(out, visibleSubmission(sub, actor.User.ID, role, vis))
		}
		if len(rows) < filter.Limit {
			break
		}
		lastRawID := rows[len(rows)-1].ID
		filter.After = &lastRawID
	}

	return out, nextCursor, nil
}

func isValidEvaluationStatus(status string) bool {
	switch status {
	case gradereport.StatusPending,
		gradereport.StatusRunning,
		gradereport.StatusAwaitingReview,
		gradereport.StatusCompleted,
		gradereport.StatusFailed,
		gradereport.StatusCanceled:
		return true
	default:
		return false
	}
}

// GetSubmission returns a single Submission if actor is authorized (owner, Admin, free-practice Problem Maintainer,
// or Assessment staff via the Assessment access check; other Students get 403 FORBIDDEN).
func (s *SubmissionService) GetSubmission(ctx context.Context, actor *auth.Principal, submissionID uuid.UUID) (SubmissionView, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return SubmissionView{}, ErrForbidden
	}
	sub, err := s.submissions.GetByID(ctx, submissionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return SubmissionView{}, ErrNotFound
		}
		return SubmissionView{}, err
	}
	role, err := s.authorizeSubmissionRead(ctx, actor, sub)
	if err != nil {
		return SubmissionView{}, err
	}
	if !role.CanReadSubmission() {
		return SubmissionView{}, ErrForbidden
	}
	visibility, err := s.visibilityFor(ctx, role, sub)
	if err != nil {
		return SubmissionView{}, err
	}
	return visibleSubmission(sub, actor.User.ID, role, visibility), nil
}

func visibleSubmission(sub store.Submission, userID uuid.UUID, role rbac.SubmissionRole, visibility rbac.VisibilityPolicy) SubmissionView {
	view := toSubmissionView(sub)
	view.FileDownloadRestricted = !visibility.AllowsSubmissionArtifactDownload(role)
	if visibility.Level == rbac.VisibilityNone {
		view.EffectiveVerdict = nil
		view.EffectiveNormalizedScore = nil
		view.EffectivePoints = nil
		view.HasReviewRecord = false
		view.LateWaived = false
	} else if view.EffectivePoints != nil && sub.UserID == userID {
		view.GradebookPoints = sub.GradebookPoints
	}
	return view
}

// ListSubmissionEvaluations lists all Evaluations for submissionID ordered by eval_seq DESC.
func (s *SubmissionService) ListSubmissionEvaluations(ctx context.Context, actor *auth.Principal, submissionID uuid.UUID) ([]EvaluationView, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return nil, ErrForbidden
	}
	sub, err := s.submissions.GetByID(ctx, submissionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	role, err := s.authorizeSubmissionRead(ctx, actor, sub)
	if err != nil {
		return nil, err
	}
	if !role.CanReadSubmission() {
		return nil, ErrForbidden
	}

	evals, err := s.evaluations.ListBySubmission(ctx, submissionID)
	if err != nil {
		return nil, err
	}
	visibility, err := s.visibilityFor(ctx, role, sub)
	if err != nil {
		return nil, err
	}
	out := make([]EvaluationView, 0, len(evals))
	for _, ev := range evals {
		out = append(out, visibleRun(sub, ev, visibility, nil, nil))
	}
	return out, nil
}

func (s *SubmissionService) visibilityFor(ctx context.Context, role rbac.SubmissionRole, sub store.Submission) (rbac.VisibilityPolicy, error) {
	if role != rbac.SubmissionRoleOwnerStudent || sub.AssessmentID == nil {
		return rbac.FullVisibility(), nil
	}
	if s.assessments == nil {
		return rbac.HiddenVisibility(), nil
	}
	return s.assessments.submissionVisibility(ctx, role, sub)
}

func (s *SubmissionService) applyObjectiveFeedbackVisibility(
	ctx context.Context,
	role rbac.SubmissionRole,
	sub store.Submission,
	visibility rbac.VisibilityPolicy,
	report *gradereport.GradeReport,
) error {
	return s.applyObjectiveFeedbackVisibilityForRevision(ctx, role, sub, sub.ProblemRevisionID, visibility, report)
}

func (s *SubmissionService) applyObjectiveFeedbackVisibilityForRevision(
	ctx context.Context,
	role rbac.SubmissionRole,
	sub store.Submission,
	revisionID uuid.UUID,
	visibility rbac.VisibilityPolicy,
	report *gradereport.GradeReport,
) error {
	if report == nil {
		return nil
	}

	var objMap map[string]any
	if report.Metrics != nil {
		if m, ok := report.Metrics["objective"].(map[string]any); ok && m != nil {
			objMap = m
		}
	}

	var rev store.ProblemRevision
	revLoaded := false
	loadRev := func() (store.ProblemRevision, error) {
		if revLoaded {
			return rev, nil
		}
		r, err := s.problems.GetRevision(ctx, revisionID)
		if err != nil {
			return store.ProblemRevision{}, err
		}
		rev = r
		revLoaded = true
		return rev, nil
	}

	type objectiveConfigForVisibility struct {
		Kind                      string          `json:"kind"`
		Points                    float64         `json:"points,omitempty"`
		PartialCreditMode         string          `json:"partial_credit_mode,omitempty"`
		AnswerKey                 json.RawMessage `json:"answer_key,omitempty"`
		ExplanationMD             string          `json:"explanation_md,omitempty"`
		ShowExplanationInPractice bool            `json:"show_explanation_in_practice,omitempty"`
		Options                   []struct {
			OptionID  string `json:"option_id"`
			ContentMD string `json:"content_md"`
		} `json:"options,omitempty"`
		Blanks []struct {
			BlankID         string   `json:"blank_id"`
			Label           string   `json:"label,omitempty"`
			Weight          float64  `json:"weight,omitempty"`
			AcceptedAnswers []string `json:"accepted_answers"`
		} `json:"blanks,omitempty"`
	}

	var (
		cfg       objectiveConfigForVisibility
		cfgParsed bool
	)

	if objMap == nil {
		if !strings.EqualFold(strings.TrimSpace(report.Summary), "Unanswered") {
			return nil
		}
		r, err := loadRev()
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return nil
			}
			return err
		}
		if r.PluginID != "builtin.objective" {
			return nil
		}
		if err := json.Unmarshal(r.ProblemConfigJSON, &cfg); err != nil {
			return nil
		}
		cfgParsed = true
		switch cfg.Kind {
		case "single_choice":
			opts := make([]any, 0, len(cfg.Options))
			for _, o := range cfg.Options {
				opts = append(opts, map[string]any{
					"option_id":  o.OptionID,
					"content_md": o.ContentMD,
				})
			}
			objMap = map[string]any{
				"kind":       cfg.Kind,
				"options":    opts,
				"unanswered": true,
				"student_answer": map[string]any{
					"selected_option_id": nil,
				},
			}
		case "multi_choice":
			opts := make([]any, 0, len(cfg.Options))
			for _, o := range cfg.Options {
				opts = append(opts, map[string]any{
					"option_id":  o.OptionID,
					"content_md": o.ContentMD,
				})
			}
			objMap = map[string]any{
				"kind":                cfg.Kind,
				"partial_credit_mode": cfg.PartialCreditMode,
				"options":             opts,
				"unanswered":          true,
				"student_answer": map[string]any{
					"selected_option_ids": []string{},
				},
			}
		case "true_false":
			objMap = map[string]any{
				"kind":       cfg.Kind,
				"unanswered": true,
				"student_answer": map[string]any{
					"boolean_answer": nil,
				},
			}
		case "fill_blank":
			totalWeight := 0.0
			weights := make([]float64, len(cfg.Blanks))
			for i, b := range cfg.Blanks {
				w := b.Weight
				if w <= 0 {
					w = 1
				}
				weights[i] = w
				totalWeight += w
			}
			totalPoints := cfg.Points
			if report.RawMaxScore != nil && *report.RawMaxScore > 0 {
				totalPoints = *report.RawMaxScore
			}
			blanks := make([]any, 0, len(cfg.Blanks))
			for i, b := range cfg.Blanks {
				label := b.Label
				if strings.TrimSpace(label) == "" {
					label = b.BlankID
				}
				maxScore := 0.0
				if totalWeight > 0 && totalPoints > 0 {
					maxScore = totalPoints * (weights[i] / totalWeight)
				}
				blanks = append(blanks, map[string]any{
					"blank_id":       b.BlankID,
					"label":          label,
					"student_answer": "",
					"verdict":        gradereport.VerdictWrongAnswer,
					"score":          0.0,
					"max_score":      maxScore,
				})
			}
			objMap = map[string]any{
				"kind":       cfg.Kind,
				"blanks":     blanks,
				"unanswered": true,
				"student_answer": map[string]any{
					"blank_answers": map[string]string{},
					"answers":       map[string]string{},
				},
			}
		default:
			return nil
		}
		if report.Metrics == nil {
			report.Metrics = map[string]any{}
		}
		report.Metrics["objective"] = objMap
	}

	// Default-deny: always strip sensitive keys first before deciding whether policy permits revealing them.
	delete(objMap, "reference_answer")
	delete(objMap, "answer_key")
	delete(objMap, "explanation_md")
	if rawBlanks, ok := objMap["blanks"].([]any); ok {
		for _, rb := range rawBlanks {
			if bm, ok := rb.(map[string]any); ok {
				delete(bm, "accepted_answers")
			}
		}
	}

	if !cfgParsed {
		r, err := loadRev()
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				objMap["feedback_revealed"] = false
				return nil
			}
			return err
		}
		if err := json.Unmarshal(r.ProblemConfigJSON, &cfg); err != nil {
			objMap["feedback_revealed"] = false
			return nil
		}
	}

	allowFeedback := false
	switch {
	case role.IsStaffViewer():
		allowFeedback = true
	case sub.AssessmentID != nil:
		allowFeedback = visibility.Level == rbac.VisibilityFullFeedback
	default:
		allowFeedback = cfg.ShowExplanationInPractice
	}

	if !allowFeedback {
		objMap["feedback_revealed"] = false
		return nil
	}

	objMap["feedback_revealed"] = true
	switch cfg.Kind {
	case "single_choice":
		var key string
		if err := json.Unmarshal(cfg.AnswerKey, &key); err == nil {
			objMap["reference_answer"] = key
		}
	case "multi_choice":
		var keys []string
		if err := json.Unmarshal(cfg.AnswerKey, &keys); err == nil {
			objMap["reference_answer"] = keys
		}
	case "true_false":
		var key bool
		if err := json.Unmarshal(cfg.AnswerKey, &key); err == nil {
			objMap["reference_answer"] = key
		}
	case "fill_blank":
		refMap := make(map[string][]string, len(cfg.Blanks))
		for _, b := range cfg.Blanks {
			refMap[b.BlankID] = b.AcceptedAnswers
		}
		objMap["reference_answer"] = refMap
		if rawBlanks, ok := objMap["blanks"].([]any); ok {
			for _, rb := range rawBlanks {
				if bm, ok := rb.(map[string]any); ok {
					if bid, ok := bm["blank_id"].(string); ok {
						if accepted, exists := refMap[bid]; exists {
							bm["accepted_answers"] = accepted
						}
					}
				}
			}
		}
	}
	if strings.TrimSpace(cfg.ExplanationMD) != "" {
		objMap["explanation_md"] = cfg.ExplanationMD
	}
	return nil
}

func redactEvaluationView(ev EvaluationView, v rbac.VisibilityPolicy, reviewed bool) EvaluationView {
	// Child overrides do not set a latest_review_id on the group parent.
	if v.Level == rbac.VisibilityScoreAndVerdictOnly && ev.AutoNormalizedScore != nil && ev.EffectiveNormalizedScore != nil && *ev.AutoNormalizedScore != *ev.EffectiveNormalizedScore {
		reviewed = true
	}
	redacted := v.RedactEvaluationFields(rbac.EvaluationSummaryFields{
		Summary:                  ev.Summary,
		Verdict:                  ev.Verdict,
		AutoNormalizedScore:      ev.AutoNormalizedScore,
		EffectiveNormalizedScore: ev.EffectiveNormalizedScore,
		DiagnosticSummary:        ev.DiagnosticSummary,
	}, reviewed)
	ev.Summary = redacted.Summary
	ev.Verdict = redacted.Verdict
	ev.AutoNormalizedScore = redacted.AutoNormalizedScore
	ev.EffectiveNormalizedScore = redacted.EffectiveNormalizedScore
	ev.DiagnosticSummary = redacted.DiagnosticSummary
	return ev
}

// Points include assessment weighting and late penalties. They are a projection
// of the active run only, not the raw points of a selected historical run.
func visibleRun(sub store.Submission, ev store.Evaluation, visibility rbac.VisibilityPolicy, report *gradereport.GradeReport, diagnostic any) EvaluationView {
	view := redactEvaluationView(toEvaluationView(ev, report, diagnostic), visibility, ev.LatestReviewID != nil)
	view.ActiveEvaluationID = sub.ActiveEvaluationID
	view.RejudgeInProgress = sub.RejudgeInProgress
	if visibility.Level != rbac.VisibilityNone {
		view.HasReviewRecord = ev.LatestReviewID != nil
		if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID == ev.ID {
			view.EffectivePoints = sub.EffectivePoints
			view.HasReviewRecord = sub.HasReviewRecord
		}
	}
	return view
}

// GetEvaluation returns an Evaluation along with its role- and visibility-redacted Grade Report
// and 3-tier redacted DiagnosticSummary.
func (s *SubmissionService) GetEvaluation(ctx context.Context, actor *auth.Principal, evaluationID uuid.UUID) (EvaluationView, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return EvaluationView{}, ErrForbidden
	}
	ev, err := s.evaluations.GetByID(ctx, evaluationID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return EvaluationView{}, ErrNotFound
		}
		return EvaluationView{}, err
	}
	sub, err := s.submissions.GetByID(ctx, ev.SubmissionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return EvaluationView{}, ErrNotFound
		}
		return EvaluationView{}, err
	}
	role, err := s.authorizeSubmissionRead(ctx, actor, sub)
	if err != nil {
		return EvaluationView{}, err
	}
	if !role.CanReadSubmission() {
		return EvaluationView{}, ErrForbidden
	}
	visibility, err := s.visibilityFor(ctx, role, sub)
	if err != nil {
		return EvaluationView{}, err
	}

	if ev.ParentEvaluationID != nil && !allowsMemberFeedback(visibility) {
		return EvaluationView{}, ErrForbidden
	}
	var report *gradereport.GradeReport
	if visibility.AllowsReportLoad() {
		report, err = s.loadGradeReport(ctx, ev.ID)
		if err != nil {
			return EvaluationView{}, err
		}

		// Apply overlays before visibility so derived review feedback receives the same filtering.
		if report != nil {
			if err := s.applyReviewReport(ctx, ev, sub, report, nil); err != nil {
				return EvaluationView{}, err
			}
		}
		report = visibility.RedactGradeReport(role, report)
		if report != nil {
			revID := sub.ProblemRevisionID
			if ev.ProblemRevisionID != nil {
				revID = *ev.ProblemRevisionID
			}
			if err := s.applyObjectiveFeedbackVisibilityForRevision(ctx, role, sub, revID, visibility, report); err != nil {
				return EvaluationView{}, err
			}
		}
	}

	// Load and 3-tier redact DiagnosticSummary when Evaluation failed.
	var diagView any
	if ev.Status == gradereport.StatusFailed && visibility.AllowsDiagnosticLoad() {
		diagView = s.loadRedactedDiagnosticSummary(ctx, role, ev.ID)
	}

	view := visibleRun(sub, ev, visibility, report, diagView)
	memberEvals, err := s.loadGroupMemberEvaluations(ctx, role, sub, ev, visibility)
	if err != nil {
		return EvaluationView{}, err
	}
	if len(memberEvals) > 0 {
		view.MemberEvaluations = memberEvals
	}
	if !role.IsStaffViewer() && sub.AssessmentID != nil && sub.AssessmentItemID != nil && sub.AssessmentAttemptID != nil && s.assessments != nil {
		if policy, pErr := s.assessments.ResolveItemPolicy(ctx, *sub.AssessmentID, *sub.AssessmentItemID); pErr == nil && (policy.ShuffleItems || policy.ShuffleOptions) {
			memberID := ""
			if ev.GroupMemberID != nil {
				memberID = *ev.GroupMemberID
			}
			applyAssessmentShuffleToReport(view.Report, view.MemberEvaluations, *sub.AssessmentAttemptID, sub.ProblemRevisionID, memberID, policy.ShuffleItems, policy.ShuffleOptions)
		}
	}
	if (ev.Status == gradereport.StatusPending || ev.Status == gradereport.StatusRunning) && s.execution.canceler != nil {
		view.LiveProgress = visibility.RedactLiveProgress(role, s.execution.canceler.LiveProgress(ev.ID))
	}
	return view, nil
}

type submissionDownload struct {
	sub        store.Submission
	role       rbac.SubmissionRole
	afterClose bool
}

func (s *SubmissionService) authorizeDownload(ctx context.Context, principal *auth.Principal, submissionID string) (*submissionDownload, error) {
	if !principal.AllowsScope(rbac.ScopeSubmissionsRead) {
		return nil, nil
	}
	id, err := uuid.Parse(submissionID)
	if err != nil {
		return nil, nil
	}
	sub, err := s.submissions.GetByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	role, err := s.authorizeSubmissionRead(ctx, principal, sub)
	if err != nil || !role.CanReadSubmission() {
		return nil, err
	}
	visibility, err := s.visibilityFor(ctx, role, sub)
	if err != nil || !visibility.AllowsSubmissionArtifactDownload(role) {
		return nil, err
	}
	return &submissionDownload{sub, role, visibility.AfterClose}, nil
}

func (s *SubmissionService) visibleArtifact(ctx context.Context, d *submissionDownload, sha256, memberID string) (bool, error) {
	return s.blobs.HasVisibleSubmissionArtifact(ctx, d.sub.ID, sha256, memberID, s.clk.Now(), d.role.IsStaffViewer(), d.afterClose, d.role == rbac.SubmissionRoleAdmin)
}

// CanDownloadSubmissionArtifact verifies submission access and the same visibility policy as report reads.
func (s *SubmissionService) CanDownloadSubmissionArtifact(ctx context.Context, principal *auth.Principal, submissionID, sha256, memberID string) (bool, error) {
	d, err := s.authorizeDownload(ctx, principal, submissionID)
	if err != nil || d == nil {
		return false, err
	}
	return s.visibleArtifact(ctx, d, sha256, memberID)
}

// DownloadableAttachments resolves the whole selection against the frozen answer before any bytes are sent.
func (s *SubmissionService) DownloadableAttachments(ctx context.Context, principal *auth.Principal, submissionID, memberID string, refs []string) ([]AnswerAttachment, error) {
	d, err := s.authorizeDownload(ctx, principal, submissionID)
	if err != nil || d == nil {
		return nil, err
	}
	var answer struct {
		Attachments []AnswerAttachment `json:"attachments"`
	}
	if err := json.Unmarshal(d.sub.AnswerPayloadJSON, &answer); err != nil {
		return nil, err
	}
	if len(refs) == 0 || len(refs) > len(answer.Attachments) {
		return nil, nil
	}
	selected := make(map[string]bool, len(refs))
	for _, ref := range refs {
		if ref == "" || selected[ref] {
			return nil, nil
		}
		selected[ref] = true
	}
	files := answer.Attachments[:0]
	for _, file := range answer.Attachments {
		if file.MemberID == memberID && selected[file.ReferenceID] {
			delete(selected, file.ReferenceID)
			files = append(files, file)
		}
	}
	if len(selected) != 0 {
		return nil, nil
	}
	for _, file := range files {
		if allowed, err := s.visibleArtifact(ctx, d, file.SHA256, memberID); err != nil || !allowed {
			return nil, err
		}
	}
	return files, nil
}

// ValidateAndCanonicalizeAnswerPayload validates the Answer Payload envelope
// { schema_version, content, attachments[] } and validates content against manifest.AnswerPayloadSchema.
func ValidateAndCanonicalizeAnswerPayload(manifest PluginManifest, payload AnswerPayload) ([]byte, []AnswerAttachment, error) {
	sv := strings.TrimSpace(payload.SchemaVersion)
	if sv == "" {
		return nil, nil, fmt.Errorf("%w: answer_payload.schema_version is required", ErrInvalidInput)
	}
	content := bytes.TrimSpace(payload.Content)
	if len(content) == 0 || bytes.Equal(content, []byte("null")) {
		return nil, nil, fmt.Errorf("%w: answer_payload.content is required", ErrInvalidInput)
	}

	schema, err := jsonschema.CompileDraft202012(manifest.AnswerPayloadSchema)
	if err != nil {
		return nil, nil, fmt.Errorf("%w: compile answer_payload_schema: %v", ErrInvalidInput, err)
	}
	if err := schema.ValidateJSON(content); err != nil {
		return nil, nil, fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}

	attachments, err := validateAnswerAttachments(payload.Attachments)
	if err != nil {
		return nil, nil, err
	}

	canonical := AnswerPayload{
		SchemaVersion: sv,
		Content:       json.RawMessage(content),
		Attachments:   attachments,
	}
	raw, err := json.Marshal(canonical)
	if err != nil {
		return nil, nil, fmt.Errorf("marshal canonical answer_payload: %w", err)
	}
	return raw, attachments, nil
}

func validateAnswerAttachments(in []AnswerAttachment) ([]AnswerAttachment, error) {
	attachments := make([]AnswerAttachment, 0, len(in))
	for i, att := range in {
		name := strings.TrimSpace(att.Name)
		if name == "" {
			return nil, fmt.Errorf("%w: answer_payload.attachments[%d].name is required", ErrInvalidInput, i)
		}
		normSHA, err := blobstore.NormalizeSHA256(att.SHA256)
		if err != nil {
			return nil, fmt.Errorf("%w: answer_payload.attachments[%d].sha256: %v", ErrInvalidInput, i, err)
		}
		if att.SizeBytes < 0 {
			return nil, fmt.Errorf("%w: answer_payload.attachments[%d].size_bytes must be non-negative", ErrInvalidInput, i)
		}
		att.Name = name
		att.SHA256 = normSHA
		attachments = append(attachments, att)
	}
	return attachments, nil
}

func (s *SubmissionService) authorizeSubmissionRead(ctx context.Context, actor *auth.Principal, sub store.Submission) (rbac.SubmissionRole, error) {
	if actor == nil {
		return rbac.SubmissionRoleNone, nil
	}
	if actor.User.GlobalRole == rbac.RoleAdmin {
		return rbac.SubmissionRoleAdmin, nil
	}
	if sub.AssessmentID != nil {
		if s.assessments != nil {
			return s.assessments.AuthorizeSubmission(ctx, actor, sub)
		}
		return rbac.ResolveSubmissionRole(rbac.SubmissionRoleInput{
			GlobalRole:   actor.User.GlobalRole,
			InAssessment: true,
			IsOwner:      sub.UserID == actor.User.ID,
		}), nil
	}
	isMaint, err := s.problems.IsMaintainer(ctx, sub.ProblemID, actor.User.ID)
	if err != nil {
		return rbac.SubmissionRoleNone, err
	}
	return rbac.ResolveSubmissionRole(rbac.SubmissionRoleInput{
		GlobalRole:          actor.User.GlobalRole,
		InAssessment:        false,
		IsProblemMaintainer: isMaint,
		IsOwner:             sub.UserID == actor.User.ID,
	}), nil
}

func (s *SubmissionService) loadRedactedDiagnosticSummary(ctx context.Context, role rbac.SubmissionRole, evaluationID uuid.UUID) any {
	if !role.IsDiagnosticStaff() {
		return rbac.RedactDiagnosticSummary(role, evaluationID.String(), nil, failedEvaluationMessage)
	}

	wus, err := s.workUnits.ListByEvaluation(ctx, evaluationID)
	if err != nil {
		return rbac.RedactDiagnosticSummary(role, evaluationID.String(), nil, failedEvaluationMessage)
	}

	var chosen *store.WorkUnit
	for i := len(wus) - 1; i >= 0; i-- {
		if len(wus[i].DiagnosticSummaryJSON) == 0 {
			continue
		}
		if wus[i].Status == store.WorkUnitStatusFailed {
			chosen = &wus[i]
			break
		}
		if chosen == nil {
			chosen = &wus[i]
		}
	}
	var parsed map[string]any
	if chosen != nil {
		if err := json.Unmarshal(chosen.DiagnosticSummaryJSON, &parsed); err != nil {
			return rbac.RedactDiagnosticSummary(role, evaluationID.String(), nil, failedEvaluationMessage)
		}
		cat, _ := parsed["error_category"].(string)
		if role.CanReadDiagnosticOverflow(cat) && chosen.DiagnosticOverflowSHA256 != nil &&
			s.clk.Now().Before(chosen.UpdatedAt.Add(blobstore.DefaultDiagnosticOverflowTTL)) {
			var full map[string]any
			if err := s.decodeInternalJSON(ctx, *chosen.DiagnosticOverflowSHA256, &full); err == nil {
				parsed = full
			}
		}
	}
	return rbac.RedactDiagnosticSummary(role, evaluationID.String(), parsed, failedEvaluationMessage)
}

func (s *SubmissionService) isAdminOrProblemMaintainer(ctx context.Context, actor *auth.Principal, problemID uuid.UUID) (bool, error) {
	if actor == nil {
		return false, nil
	}
	if actor.User.GlobalRole == rbac.RoleAdmin {
		return true, nil
	}
	return s.problems.IsMaintainer(ctx, problemID, actor.User.ID)
}

func toSubmissionView(sub store.Submission) SubmissionView {
	return SubmissionView{
		ID:                       sub.ID,
		UserID:                   sub.UserID,
		ProblemID:                sub.ProblemID,
		ProblemRevisionID:        sub.ProblemRevisionID,
		AssessmentID:             sub.AssessmentID,
		AssessmentItemID:         sub.AssessmentItemID,
		AssessmentAttemptID:      sub.AssessmentAttemptID,
		AnswerPayload:            json.RawMessage(sub.AnswerPayloadJSON),
		IsLate:                   sub.IsLate,
		LatePenaltyRatio:         sub.LatePenaltyRatio,
		ActiveEvaluationID:       sub.ActiveEvaluationID,
		RejudgeInProgress:        sub.RejudgeInProgress,
		EffectiveStatus:          sub.EffectiveStatus,
		EffectiveVerdict:         sub.EffectiveVerdict,
		EffectiveNormalizedScore: sub.EffectiveNormalizedScore,
		EffectivePoints:          sub.EffectivePoints,
		ScoredPortion:            sub.ScoredPortion,
		HasReviewRecord:          sub.HasReviewRecord,
		LateWaived:               sub.LateWaived,
		CreatedAt:                sub.CreatedAt,
	}
}

func toEvaluationView(ev store.Evaluation, report *gradereport.GradeReport, diag any) EvaluationView {
	if ev.Status == gradereport.StatusFailed {
		ev.Summary = failedEvaluationMessage
	}
	return EvaluationView{
		ID:                       ev.ID,
		SubmissionID:             ev.SubmissionID,
		ParentEvaluationID:       ev.ParentEvaluationID,
		GroupMemberID:            ev.GroupMemberID,
		EvalSeq:                  ev.EvalSeq,
		TriggerKind:              ev.TriggerKind,
		RejudgeBatchID:           ev.RejudgeBatchID,
		Status:                   ev.Status,
		Verdict:                  ev.Verdict,
		AutoNormalizedScore:      ev.AutoNormalizedScore,
		EffectiveNormalizedScore: ev.EffectiveNormalizedScore,
		Summary:                  ev.Summary,
		Report:                   report,
		DiagnosticSummary:        diag,
		StartedAt:                ev.StartedAt,
		FinishedAt:               ev.FinishedAt,
		CreatedAt:                ev.CreatedAt,
		UpdatedAt:                ev.UpdatedAt,
	}
}
