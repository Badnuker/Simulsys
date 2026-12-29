package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/jsonschema"
	"simulsys/internal/shared/uuidv7"
	"simulsys/oicases"
)

var (
	ErrDraftVersionConflict = errors.New("problem draft was modified during validation; please re-validate and publish again")
	ErrRevisionInUse        = errors.New("problem revision is referenced and cannot be hard-deleted")
	ErrNoPublishedRevision  = errors.New("this problem has no published revision available to solve")
	ErrTransientInfra       = errors.New("transient infrastructure error during ValidateProblem")
	ErrProblemConfigInvalid = errors.New("problem configuration or dataset failed plugin ValidateProblem")
	ErrPluginDisabled       = errors.New("selected plugin is disabled")
	ErrPluginImmutable      = errors.New("problem plugin is immutable")
)

// ValidationDiagnosticView is the structured diagnostic returned to Problem Maintainers on publish failure.
type ValidationDiagnosticView struct {
	Path     string `json:"path,omitempty"`
	Code     string `json:"code,omitempty"`
	Message  string `json:"message"`
	Severity string `json:"severity,omitempty"`
}

// ProblemConfigInvalidError carries structured diagnostics blocking publish.
type ProblemConfigInvalidError struct {
	Message     string                     `json:"message"`
	Diagnostics []ValidationDiagnosticView `json:"diagnostics,omitempty"`
	Details     any                        `json:"details,omitempty"`
}

func (e *ProblemConfigInvalidError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return ErrProblemConfigInvalid.Error()
}

func (e *ProblemConfigInvalidError) Unwrap() error {
	return ErrProblemConfigInvalid
}

// RevisionReferenceChecker checks references from Submissions and locked Assessment Items
// to prevent hard-deleting any referenced Problem Revision.
type RevisionReferenceChecker interface {
	IsRevisionReferenced(ctx context.Context, tx pgx.Tx, revisionID uuid.UUID) (bool, error)
}

// RevisionReferenceCheckerFunc adapts a plain function to RevisionReferenceChecker.
type RevisionReferenceCheckerFunc func(ctx context.Context, tx pgx.Tx, revisionID uuid.UUID) (bool, error)

func (f RevisionReferenceCheckerFunc) IsRevisionReferenced(ctx context.Context, tx pgx.Tx, revisionID uuid.UUID) (bool, error) {
	return f(ctx, tx, revisionID)
}

// ProblemAuthoringView is returned to Admin and Problem Maintainers in authoring context.
type ProblemAuthoringView struct {
	ID                 uuid.UUID              `json:"id"`
	Slug               *string                `json:"slug,omitempty"`
	Title              string                 `json:"title"`
	StatementMD        string                 `json:"statement_md"`
	Visibility         string                 `json:"visibility"`
	ProblemKind        string                 `json:"problem_kind"`
	VisibilityScope    string                 `json:"visibility_scope"`
	PluginID           string                 `json:"plugin_id"`
	PluginVersion      string                 `json:"plugin_version"`
	DraftConfig        json.RawMessage        `json:"draft_config"`
	DraftDatasetDigest *string                `json:"draft_dataset_digest,omitempty"`
	DraftVersion       int64                  `json:"draft_version"`
	LatestRevisionID   *uuid.UUID             `json:"latest_revision_id,omitempty"`
	LatestRevision     *RevisionAuthorView    `json:"latest_revision,omitempty"`
	GroupMembers       []GroupDraftMemberView `json:"group_members,omitempty"`
	GroupSummary       *GroupSummaryView      `json:"group_summary,omitempty"`
	CreatedBy          uuid.UUID              `json:"created_by"`
	CreatedAt          time.Time              `json:"created_at"`
	UpdatedAt          time.Time              `json:"updated_at"`
	IsMaintainer       bool                   `json:"is_maintainer"`
}

// ProblemPublicView is the projected view for solvers and non-maintainers.
// It NEVER includes draft_config, draft_dataset_digest, or un-projected problem_config.
type ProblemPublicView struct {
	ID               uuid.UUID           `json:"id"`
	Slug             *string             `json:"slug,omitempty"`
	Title            string              `json:"title"`
	StatementMD      string              `json:"statement_md"`
	Visibility       string              `json:"visibility"`
	ProblemKind      string              `json:"problem_kind"`
	VisibilityScope  string              `json:"visibility_scope"`
	PluginID         string              `json:"plugin_id"`
	PluginVersion    string              `json:"plugin_version"`
	LatestRevisionID *uuid.UUID          `json:"latest_revision_id,omitempty"`
	LatestRevision   *RevisionPublicView `json:"latest_revision,omitempty"`
	GroupSummary     *GroupSummaryView   `json:"group_summary,omitempty"`
	CreatedAt        time.Time           `json:"created_at"`
	UpdatedAt        time.Time           `json:"updated_at"`
}

// RevisionAuthorView exposes the full immutable snapshot to Admin and Problem Maintainers.
type RevisionAuthorView struct {
	ID             uuid.UUID                       `json:"id"`
	ProblemID      uuid.UUID                       `json:"problem_id"`
	RevisionNo     int                             `json:"revision_no"`
	Title          string                          `json:"title"`
	StatementMD    string                          `json:"statement_md"`
	ProblemKind    string                          `json:"problem_kind"`
	PluginID       string                          `json:"plugin_id"`
	PluginVersion  string                          `json:"plugin_version"`
	ProblemConfig  json.RawMessage                 `json:"problem_config"`
	DatasetDigest  *string                         `json:"dataset_digest,omitempty"`
	DefaultScoring json.RawMessage                 `json:"default_scoring"`
	GroupMembers   []GroupRevisionMemberAuthorView `json:"group_members,omitempty"`
	ArchivedAt     *time.Time                      `json:"archived_at,omitempty"`
	PublishedBy    uuid.UUID                       `json:"published_by"`
	CreatedAt      time.Time                       `json:"created_at"`
}

// RevisionPublicView exposes ONLY recursively x-student-visible projected public_problem_config to students/non-maintainers.
type RevisionPublicView struct {
	ID                  uuid.UUID                       `json:"id"`
	ProblemID           uuid.UUID                       `json:"problem_id"`
	RevisionNo          int                             `json:"revision_no"`
	Title               string                          `json:"title"`
	StatementMD         string                          `json:"statement_md"`
	ProblemKind         string                          `json:"problem_kind"`
	PluginID            string                          `json:"plugin_id"`
	PluginVersion       string                          `json:"plugin_version"`
	PublicProblemConfig json.RawMessage                 `json:"public_problem_config"`
	DefaultScoring      json.RawMessage                 `json:"default_scoring"`
	GroupMembers        []GroupRevisionMemberPublicView `json:"group_members,omitempty"`
	CreatedAt           time.Time                       `json:"created_at"`
}

// MaintainerView represents a Problem Maintainer entry.
type MaintainerView struct {
	ProblemID uuid.UUID  `json:"problem_id"`
	UserID    uuid.UUID  `json:"user_id"`
	GrantedBy *uuid.UUID `json:"granted_by,omitempty"`
	CreatedAt time.Time  `json:"created_at"`
}

// CreateProblemInput holds draft creation parameters.
type CreateProblemInput struct {
	Slug          *string
	Title         string
	StatementMD   string
	Visibility    string
	ProblemKind   string
	PluginID      string
	PluginVersion string
	DraftConfig   json.RawMessage
	IPAddress     string
}

// UpdateProblemDraftInput holds partial draft update parameters.
type UpdateProblemDraftInput struct {
	Slug                 *string
	ClearSlug            bool
	Title                *string
	StatementMD          *string
	Visibility           *string
	ProblemKind          *string
	PluginID             *string
	PluginVersion        *string
	DraftConfig          json.RawMessage
	ExpectedDraftVersion *int64
	DatasetFiles         []blobstore.DatasetFileInput
	DatasetCaseSources   []int // nil preserves case bindings; [] explicitly clears them
}

// PublishRevisionInput configures a ValidateProblem + PublishRevision operation.
type PublishRevisionInput struct {
	DefaultScoring         json.RawMessage
	Deadline               time.Duration
	ExpectedDraftVersion   *int64
	ExpectedInlineVersions map[string]int64
}

// PublishRevisionResult returns the newly frozen immutable ProblemRevision plus optional plugin derived summary.
type PublishRevisionResult struct {
	Revision            RevisionAuthorView `json:"revision"`
	DraftVersion        int64              `json:"draft_version"`
	Slug                *string            `json:"slug"`
	ValidationRequestID string             `json:"validation_request_id"`
	DerivedSummary      json.RawMessage    `json:"derived_summary,omitempty"`
}

// DatasetSummaryFile describes a single file entry in a read-only Dataset Manifest summary (no file contents).
type DatasetSummaryFile struct {
	Path      string `json:"path"`
	SizeBytes int64  `json:"size_bytes"`
	Mode      string `json:"mode"`
	SHA256    string `json:"sha256"`
}

// DatasetSummaryView is the read-only metadata summary returned by GET /api/v1/problems/{problem_id}/dataset/summary.
type DatasetSummaryView struct {
	DatasetDigest string               `json:"dataset_digest"`
	FileCount     int                  `json:"file_count"`
	TotalBytes    int64                `json:"total_bytes"`
	Files         []DatasetSummaryFile `json:"files"`
	Directories   []string             `json:"directories,omitempty"`
}

// ProblemService coordinates Problem drafts, Problem Maintainer RBAC, CAS dataset binding/download,
// ValidateProblem publishing, immutable Problem Revisions, archive/delete protection, and x-student-visible projection.
type ProblemService struct {
	pool        *pgxpool.Pool
	problems    *store.ProblemStore
	users       *store.UserStore
	pluginSvc   *PluginService
	blobSvc     *blobstore.Service
	nodeControl *controlplane.Service
	auditSvc    *auth.AuditService
	clk         clock.Clock

	mu          sync.RWMutex
	refCheckers []RevisionReferenceChecker
}

func NewProblemService(
	pool *pgxpool.Pool,
	pluginSvc *PluginService,
	blobSvc *blobstore.Service,
	nodeControl *controlplane.Service,
	auditSvc *auth.AuditService,
	clk clock.Clock,
) *ProblemService {
	if clk == nil {
		clk = clock.NewReal()
	}
	problemStore := store.NewProblemStore(pool)
	svc := &ProblemService{
		pool:        pool,
		problems:    problemStore,
		users:       store.NewUserStore(pool),
		pluginSvc:   pluginSvc,
		blobSvc:     blobSvc,
		nodeControl: nodeControl,
		auditSvc:    auditSvc,
		clk:         clk,
	}
	svc.AddRevisionReferenceChecker(problemStore)
	return svc
}

// AddRevisionReferenceChecker registers a downstream reference checker
// invoked inside the DeleteRevision transaction before allowing hard delete.
func (s *ProblemService) AddRevisionReferenceChecker(c RevisionReferenceChecker) {
	if c == nil {
		return
	}
	s.mu.Lock()
	s.refCheckers = append(s.refCheckers, c)
	s.mu.Unlock()
}

// CanDownloadDataset implements dataplane.DatasetAccessAuthorizer:
// permits ONLY Admin or a Problem Maintainer of a Problem bound to datasetDigest (draft or revision),
// respecting PAT scopes. Non-maintainer Instructors & Students are ALWAYS denied even on public Problems.
func (s *ProblemService) CanDownloadDataset(ctx context.Context, principal *auth.Principal, datasetDigest string) (bool, error) {
	if principal == nil {
		return false, nil
	}
	if !principal.AllowsScope(rbac.ScopeProblemsRead) {
		return false, nil
	}
	if principal.User.GlobalRole == rbac.RoleAdmin {
		return true, nil
	}
	norm, err := blobstore.NormalizeSHA256(datasetDigest)
	if err != nil {
		return false, nil
	}
	return s.problems.UserMaintainsDataset(ctx, principal.User.ID, norm)
}

// CreateProblem creates a new Problem draft (default visibility=private), validates draft_config
// is a valid JSON object, and atomically auto-grants Problem Maintainer to creator.
func (s *ProblemService) CreateProblem(ctx context.Context, actor *auth.Principal, in CreateProblemInput) (ProblemAuthoringView, error) {
	if actor == nil || !rbac.CanCreateProblemOrAssessment(actor.User.GlobalRole) {
		return ProblemAuthoringView{}, ErrForbidden
	}
	if !actor.AllowsScope(rbac.ScopeProblemsWrite) {
		return ProblemAuthoringView{}, ErrForbidden
	}

	kind := strings.TrimSpace(in.ProblemKind)
	if kind == "" {
		kind = store.ProblemKindAtomic
	}
	if kind != store.ProblemKindAtomic && kind != store.ProblemKindGroup {
		return ProblemAuthoringView{}, fmt.Errorf("%w: problem_kind must be 'atomic' or 'group'", ErrInvalidInput)
	}

	title := strings.TrimSpace(in.Title)
	if title == "" && !builtinmanifests.RequiresTitleAtPublish(strings.TrimSpace(in.PluginID)) {
		if kind == store.ProblemKindGroup {
			title = "Untitled Problem Group"
		} else {
			title = "Untitled Problem"
		}
	}
	vis := strings.TrimSpace(in.Visibility)
	if vis == "" {
		vis = store.ProblemVisibilityPrivate
	}
	if vis != store.ProblemVisibilityPrivate && vis != store.ProblemVisibilityPublic {
		return ProblemAuthoringView{}, fmt.Errorf("%w: visibility must be 'private' or 'public'", ErrInvalidInput)
	}

	var (
		pluginID      string
		pluginVersion string
		draftCfg      []byte
	)
	if kind == store.ProblemKindGroup {
		if s.auditSvc == nil {
			return ProblemAuthoringView{}, auth.ErrAuditServiceUnavailable
		}
		if strings.TrimSpace(in.PluginID) != "" || strings.TrimSpace(in.PluginVersion) != "" {
			return ProblemAuthoringView{}, fmt.Errorf("%w: problem group cannot bind to a single plugin", ErrInvalidInput)
		}
		draftCfg = []byte("{}")
	} else {
		pluginRec, manifest, err := s.requireEnabledPlugin(ctx, in.PluginID, in.PluginVersion)
		if err != nil {
			return ProblemAuthoringView{}, err
		}
		pluginID = pluginRec.PluginID
		pluginVersion = pluginRec.Version

		draftCfg = initialDraftConfig(in.DraftConfig, manifest.DefaultTemplate)
		if err := validateDraftConfig(draftCfg); err != nil {
			return ProblemAuthoringView{}, err
		}
		if pluginRec.PluginID == oiCodingPluginID {
			if err := validateOICaseBindings(draftCfg, nil); err != nil {
				return ProblemAuthoringView{}, err
			}
		}
	}

	var slugPtr *string
	if in.Slug != nil {
		trimmed := strings.TrimSpace(*in.Slug)
		if trimmed != "" {
			slugPtr = &trimmed
		}
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	prob := store.Problem{
		ID:              uuidv7.NewAt(now),
		Slug:            slugPtr,
		Title:           title,
		StatementMD:     in.StatementMD,
		Visibility:      vis,
		ProblemKind:     kind,
		VisibilityScope: store.ProblemVisibilityScopeLibrary,
		PluginID:        pluginID,
		PluginVersion:   pluginVersion,
		DraftConfigJSON: draftCfg,
		DraftVersion:    1,
		CreatedBy:       actor.User.ID,
		CreatedAt:       now,
		UpdatedAt:       now,
	}

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.problems.CreateProblemTx(ctx, tx, prob); err != nil {
			return err
		}
		if err := s.syncDraftImages(ctx, tx, prob); err != nil {
			return err
		}
		grantedBy := actor.User.ID
		if err := s.problems.AddMaintainerTx(ctx, tx, store.ProblemMaintainer{
			ProblemID: prob.ID,
			UserID:    actor.User.ID,
			GrantedBy: &grantedBy,
			CreatedAt: now,
		}); err != nil {
			return err
		}
		if kind == store.ProblemKindGroup {
			return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
				ActorUserID: actorID,
				ActorType:   actorType,
				Action:      auth.AuditActionProblemGroupCreated,
				TargetType:  "problem",
				TargetID:    prob.ID.String(),
				Metadata: map[string]any{
					"problem_id":   prob.ID.String(),
					"problem_kind": kind,
					"visibility":   vis,
				},
				IPAddress: in.IPAddress,
			})
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return ProblemAuthoringView{}, ErrConflict
		}
		return ProblemAuthoringView{}, err
	}

	view := toProblemAuthoringView(prob, nil, true)
	if kind == store.ProblemKindGroup {
		view.GroupMembers = []GroupDraftMemberView{}
		view.GroupSummary = &GroupSummaryView{PluginBreakdown: []GroupPluginCount{}}
	}
	return view, nil
}

type practiceListItem struct {
	ID               uuid.UUID         `json:"id"`
	Slug             *string           `json:"slug,omitempty"`
	Title            string            `json:"title"`
	Visibility       string            `json:"visibility"`
	ProblemKind      string            `json:"problem_kind"`
	PluginID         string            `json:"plugin_id"`
	PluginVersion    string            `json:"plugin_version"`
	LatestRevisionID *uuid.UUID        `json:"latest_revision_id,omitempty"`
	RevisionNo       *int              `json:"revision_no,omitempty"`
	GroupSummary     *GroupSummaryView `json:"group_summary,omitempty"`
}

// ListProblems returns public problems + private problems maintained by actor (Admin sees all).
func (s *ProblemService) ListProblems(ctx context.Context, actor *auth.Principal, solve bool) ([]any, error) {
	if actor == nil {
		return nil, ErrForbidden
	}
	if !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return nil, ErrForbidden
	}

	isAdmin := actor.User.GlobalRole == rbac.RoleAdmin
	if solve {
		rows, err := s.problems.ListPracticeProblems(ctx, actor.User.ID, isAdmin)
		if err != nil {
			return nil, err
		}
		items := make([]any, 0, len(rows))
		for _, row := range rows {
			item := practiceListItem{
				ID: row.ID, Slug: row.Slug, Title: row.Title, Visibility: row.Visibility,
				ProblemKind: row.ProblemKind, PluginID: row.PluginID, PluginVersion: row.PluginVersion,
				LatestRevisionID: row.LatestRevisionID, RevisionNo: row.RevisionNo,
			}
			if row.ProblemKind == store.ProblemKindGroup && row.RevisionNo != nil {
				counts := make(map[string]int)
				for _, id := range row.MemberPlugins {
					counts[id]++
				}
				summary := buildGroupSummary(len(row.MemberPlugins), row.TotalPoints, counts)
				item.GroupSummary = &summary
			}
			items = append(items, item)
		}
		return items, nil
	}
	items, err := s.problems.ListVisibleProblems(ctx, actor.User.ID, isAdmin)
	if err != nil {
		return nil, err
	}

	out := make([]any, 0, len(items))
	for _, prob := range items {
		isMaint := isAdmin
		if !isMaint {
			isMaint, err = s.problems.IsMaintainer(ctx, prob.ID, actor.User.ID)
			if err != nil {
				return nil, err
			}
		}

		var latestAuthorRev *RevisionAuthorView
		var latestPubRev *RevisionPublicView
		if prob.LatestRevisionID != nil {
			if rev, err := s.problems.GetRevision(ctx, *prob.LatestRevisionID); err == nil {
				if isMaint {
					if aRev, err := s.hydrateRevisionAuthorView(ctx, rev); err == nil {
						latestAuthorRev = &aRev
					}
				} else if rev.ArchivedAt == nil {
					if pRev, err := s.projectRevisionForStudent(ctx, rev); err == nil {
						latestPubRev = &pRev
					}
				}
			}
		}

		if isMaint {
			v := toProblemAuthoringView(prob, latestAuthorRev, true)
			if prob.ProblemKind == store.ProblemKindGroup {
				if _, summary, err := s.loadGroupDraftMembersView(ctx, prob.ID); err == nil {
					v.GroupSummary = &summary
				}
			}
			out = append(out, v)
		} else {
			v := toProblemPublicView(prob, latestPubRev)
			if prob.ProblemKind == store.ProblemKindGroup && latestPubRev != nil {
				summary := s.buildGroupRevisionSummary(latestPubRev.GroupMembers)
				v.GroupSummary = &summary
			}
			out = append(out, v)
		}
	}
	return out, nil
}

// GetProblem returns the authoring view to Admin and Problem Maintainers by default.
// Solve mode always returns the latest active publication with student-visible config.
func (s *ProblemService) GetProblem(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, solve bool) (any, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return nil, ErrForbidden
	}
	prob, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}

	isAuthor, err := s.isAdminOrMaintainer(ctx, actor, problemID)
	if err != nil {
		return nil, err
	}
	if !isAuthor && (prob.Visibility != store.ProblemVisibilityPublic || prob.VisibilityScope != store.ProblemVisibilityScopeLibrary) {
		return nil, ErrForbidden
	}

	if isAuthor && !solve {
		return s.hydrateProblemAuthoringView(ctx, prob, true)
	}

	var pubRev *RevisionPublicView
	if prob.LatestRevisionID != nil {
		rev, err := s.problems.GetRevision(ctx, *prob.LatestRevisionID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, err
		}
		if err == nil && rev.ArchivedAt == nil {
			projected, err := s.projectRevisionForStudent(ctx, rev)
			if err != nil {
				return nil, err
			}
			pubRev = &projected
		}
	}
	pubView := toProblemPublicView(prob, pubRev)
	if pubRev != nil && pubRev.ProblemKind == store.ProblemKindGroup {
		summary := s.buildGroupRevisionSummary(pubRev.GroupMembers)
		pubView.GroupSummary = &summary
	}
	if !solve {
		return pubView, nil
	}
	if pubRev == nil {
		return nil, ErrNoPublishedRevision
	}
	// The Problem row also holds mutable draft text. Even an empty published statement wins.
	pubView.Title = pubRev.Title
	pubView.StatementMD = pubRev.StatementMD
	pubView.UpdatedAt = pubRev.CreatedAt
	controls, err := s.pluginSvc.practiceDescriptors(ctx, pubRev)
	if err != nil {
		return nil, err
	}
	return struct {
		ProblemPublicView
		IsMaintainer  bool                 `json:"is_maintainer"`
		UIDescriptors []PluginUIDescriptor `json:"ui_descriptors"`
	}{pubView, isAuthor, controls}, nil
}

// UpdateProblemDraft mutates a Problem draft (Admin or Problem Maintainer only), validates
// draft_config is a valid JSON object, and atomically increments draft_version.
func (s *ProblemService) UpdateProblemDraft(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, in UpdateProblemDraftInput) (ProblemAuthoringView, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsWrite) {
		return ProblemAuthoringView{}, ErrForbidden
	}
	if ok, err := s.isAdminOrMaintainer(ctx, actor, problemID); err != nil {
		return ProblemAuthoringView{}, err
	} else if !ok {
		return ProblemAuthoringView{}, ErrForbidden
	}

	now := s.clk.Now().UTC()
	var updated store.Problem
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.problems.GetProblemForUpdateTx(ctx, tx, problemID)
		if err != nil {
			return err
		}
		if in.ExpectedDraftVersion != nil && cur.DraftVersion != *in.ExpectedDraftVersion {
			return ErrDraftVersionConflict
		}

		if in.ClearSlug {
			cur.Slug = nil
		} else if in.Slug != nil {
			trimmed := strings.TrimSpace(*in.Slug)
			if trimmed == "" {
				cur.Slug = nil
			} else {
				cur.Slug = &trimmed
			}
		}
		if in.Title != nil {
			t := strings.TrimSpace(*in.Title)
			if t == "" && !builtinmanifests.RequiresTitleAtPublish(cur.PluginID) {
				return fmt.Errorf("%w: title cannot be empty", ErrInvalidInput)
			}
			cur.Title = t
		}
		if in.StatementMD != nil {
			cur.StatementMD = *in.StatementMD
		}
		if in.Visibility != nil {
			v := strings.TrimSpace(*in.Visibility)
			if v != store.ProblemVisibilityPrivate && v != store.ProblemVisibilityPublic {
				return fmt.Errorf("%w: visibility must be 'private' or 'public'", ErrInvalidInput)
			}
			if cur.VisibilityScope == store.ProblemVisibilityScopeGroupPrivate && v == store.ProblemVisibilityPublic {
				return fmt.Errorf("%w: group_private inline problem cannot be made public before promotion", ErrInvalidInput)
			}
			cur.Visibility = v
		}

		if in.ProblemKind != nil && strings.TrimSpace(*in.ProblemKind) != cur.ProblemKind {
			return ErrProblemKindImmutable
		}

		if (in.PluginID != nil && strings.TrimSpace(*in.PluginID) != cur.PluginID) ||
			(in.PluginVersion != nil && strings.TrimSpace(*in.PluginVersion) != cur.PluginVersion) {
			return ErrPluginImmutable
		}

		if cur.ProblemKind == store.ProblemKindGroup {
			if len(in.DatasetFiles) > 0 || in.DatasetCaseSources != nil {
				return fmt.Errorf("%w: problem group does not support dataset files", ErrInvalidInput)
			}
		}

		if in.DatasetCaseSources != nil {
			if cur.PluginID != oiCodingPluginID {
				return fmt.Errorf("%w: dataset_case_sources is only supported for OI problems", ErrInvalidInput)
			}
			raw := bytes.TrimSpace(in.DraftConfig)
			if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
				return fmt.Errorf("%w: dataset_case_sources requires draft_config", ErrInvalidInput)
			}
		}
		if len(in.DraftConfig) > 0 {
			cur.DraftConfigJSON = in.DraftConfig
		}
		if err := validateDraftConfig(cur.DraftConfigJSON); err != nil {
			return err
		}
		if cur.PluginID == oiCodingPluginID && len(in.DraftConfig) > 0 {
			if err := validateOICaseBindings(cur.DraftConfigJSON, in.DatasetCaseSources); err != nil {
				return err
			}
		}
		if len(in.DatasetFiles) > 0 || in.DatasetCaseSources != nil {
			if in.ExpectedDraftVersion == nil {
				return fmt.Errorf("%w: dataset changes require expected_draft_version", ErrInvalidInput)
			}
			result, err := s.mergeDraftDatasetTx(ctx, tx, cur, datasetChanges{
				files: in.DatasetFiles, sources: in.DatasetCaseSources,
			})
			if err != nil {
				return err
			}
			cur.DraftDatasetDigest = &result.DatasetDigest
		} else if err := s.validateBoundDatasetTx(ctx, tx, cur); err != nil {
			return err
		}

		if err := s.syncDraftImages(ctx, tx, cur); err != nil {
			return err
		}
		cur.UpdatedAt = now
		updated, err = s.problems.UpdateProblemDraftTx(ctx, tx, cur)
		return err
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ProblemAuthoringView{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return ProblemAuthoringView{}, ErrConflict
		}
		return ProblemAuthoringView{}, err
	}
	return s.hydrateProblemAuthoringView(ctx, updated, true)
}

// DiscardDraft deletes an unpublished Problem or restores its latest published revision.
// The expected revision prevents a confirmation for one action from performing the other.
func (s *ProblemService) DiscardDraft(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, expectedRevision *uuid.UUID, ip string) (bool, error) {
	if err := s.authorizeProblemWrite(ctx, actor, problemID); err != nil {
		return false, err
	}
	if s.auditSvc == nil {
		return false, auth.ErrAuditServiceUnavailable
	}
	deleted := false
	actorID, actorType := auth.ActorFromPrincipal(actor)
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.problems.GetProblemForUpdateTx(ctx, tx, problemID)
		if err != nil {
			return err
		}
		if (cur.LatestRevisionID == nil) != (expectedRevision == nil) ||
			(cur.LatestRevisionID != nil && *cur.LatestRevisionID != *expectedRevision) {
			return ErrDraftVersionConflict
		}
		action := auth.AuditActionProblemDraftReverted
		if cur.LatestRevisionID == nil {
			if _, err := s.blobSvc.DeleteReferencesByOwnerTx(ctx, tx, store.BlobOwnerDraftDataset, problemID.String()); err != nil {
				return err
			}
			if err := s.problems.DeleteDraftImagesTx(ctx, tx, problemID); err != nil {
				return err
			}
			if err := s.problems.DeleteProblemTx(ctx, tx, problemID); err != nil {
				return err
			}
			deleted = true
			action = auth.AuditActionProblemDraftDeleted
		} else {
			rev, err := s.problems.GetRevisionTx(ctx, tx, *cur.LatestRevisionID)
			if err != nil {
				return err
			}
			cur.Title = rev.Title
			cur.StatementMD = rev.StatementMD
			cur.Visibility = rev.Visibility
			cur.DraftConfigJSON = rev.ProblemConfigJSON
			if err := s.syncDraftImages(ctx, tx, cur); err != nil {
				return err
			}
			cur.DraftDatasetDigest = rev.DatasetDigest
			if err := s.validateBoundDatasetTx(ctx, tx, cur); err != nil {
				return err
			}
			cur.UpdatedAt = s.clk.Now().UTC()
			if _, err := s.problems.UpdateProblemDraftTx(ctx, tx, cur); err != nil {
				return err
			}
			if err := s.problems.RestoreDatasetDirectoriesTx(ctx, tx, problemID, rev.ID); err != nil {
				return err
			}
			if cur.ProblemKind == store.ProblemKindGroup {
				frozen, err := s.problems.ListGroupRevisionMembersTx(ctx, tx, rev.ID)
				if err != nil {
					return err
				}
				restored := make([]store.ProblemGroupDraftMember, 0, len(frozen))
				for _, m := range frozen {
					childRevID := m.ChildProblemRevisionID
					restored = append(restored, store.ProblemGroupDraftMember{
						GroupProblemID:         problemID,
						MemberID:               m.MemberID,
						Ordinal:                m.Ordinal,
						Points:                 m.Points,
						SourceProblemID:        m.ChildProblemID,
						PinnedSourceRevisionID: &childRevID,
						CreatedAt:              cur.UpdatedAt,
						UpdatedAt:              cur.UpdatedAt,
					})
				}
				if err := s.problems.ReplaceGroupDraftMembersTx(ctx, tx, problemID, restored); err != nil {
					return err
				}
			}
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID, ActorType: actorType, Action: action,
			TargetType: "problem", TargetID: problemID.String(), IPAddress: ip,
		})
	})
	if errors.Is(err, store.ErrNotFound) {
		return false, ErrNotFound
	}
	if store.IsForeignKeyViolation(err) {
		return false, ErrConflict
	}
	return deleted, err
}

// GrantMaintainer adds a user as Problem Maintainer on problemID and appends an Audit Log entry.
func (s *ProblemService) GrantMaintainer(ctx context.Context, actor *auth.Principal, problemID, targetUserID uuid.UUID, ip string) (MaintainerView, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsWrite) {
		return MaintainerView{}, ErrForbidden
	}
	if _, err := s.problems.GetProblem(ctx, problemID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return MaintainerView{}, ErrNotFound
		}
		return MaintainerView{}, err
	}
	if ok, err := s.isAdminOrMaintainer(ctx, actor, problemID); err != nil {
		return MaintainerView{}, err
	} else if !ok {
		return MaintainerView{}, ErrForbidden
	}
	if _, err := s.users.GetByID(ctx, targetUserID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return MaintainerView{}, ErrNotFound
		}
		return MaintainerView{}, err
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	rec := store.ProblemMaintainer{
		ProblemID: problemID,
		UserID:    targetUserID,
		GrantedBy: actorID,
		CreatedAt: now,
	}

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.problems.AddMaintainerTx(ctx, tx, rec); err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemMaintainerGranted,
			TargetType:  "problem",
			TargetID:    problemID.String(),
			Metadata: map[string]any{
				"problem_id":     problemID.String(),
				"target_user_id": targetUserID.String(),
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		return MaintainerView{}, err
	}
	return MaintainerView{
		ProblemID: rec.ProblemID,
		UserID:    rec.UserID,
		GrantedBy: rec.GrantedBy,
		CreatedAt: rec.CreatedAt,
	}, nil
}

// RevokeMaintainer removes targetUserID as Problem Maintainer on problemID and appends an Audit Log entry.
func (s *ProblemService) RevokeMaintainer(ctx context.Context, actor *auth.Principal, problemID, targetUserID uuid.UUID, ip string) error {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsWrite) {
		return ErrForbidden
	}
	if _, err := s.problems.GetProblem(ctx, problemID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	if ok, err := s.isAdminOrMaintainer(ctx, actor, problemID); err != nil {
		return err
	} else if !ok {
		return ErrForbidden
	}

	actorID, actorType := auth.ActorFromPrincipal(actor)
	return store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		removed, err := s.problems.RemoveMaintainerTx(ctx, tx, problemID, targetUserID)
		if err != nil {
			return err
		}
		if !removed {
			return ErrNotFound
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemMaintainerRevoked,
			TargetType:  "problem",
			TargetID:    problemID.String(),
			Metadata: map[string]any{
				"problem_id":     problemID.String(),
				"target_user_id": targetUserID.String(),
			},
			IPAddress: ip,
		})
	})
}

// ListMaintainers returns maintainers of problemID (Admin or Problem Maintainer only).
func (s *ProblemService) ListMaintainers(ctx context.Context, actor *auth.Principal, problemID uuid.UUID) ([]MaintainerView, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return nil, ErrForbidden
	}
	if ok, err := s.isAdminOrMaintainer(ctx, actor, problemID); err != nil {
		return nil, err
	} else if !ok {
		return nil, ErrForbidden
	}
	list, err := s.problems.ListMaintainers(ctx, problemID)
	if err != nil {
		return nil, err
	}
	out := make([]MaintainerView, 0, len(list))
	for _, m := range list {
		out = append(out, MaintainerView{
			ProblemID: m.ProblemID,
			UserID:    m.UserID,
			GrantedBy: m.GrantedBy,
			CreatedAt: m.CreatedAt,
		})
	}
	return out, nil
}

// BindDraftDatasetArchive ingests an archive into CAS BlobStore
// and binds draft_dataset_digest on problemID while incrementing draft_version.
func (s *ProblemService) BindDraftDatasetArchive(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, r io.Reader, format string, expectedVersion *int64) (blobstore.DatasetResult, int64, json.RawMessage, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsWrite) {
		return blobstore.DatasetResult{}, 0, nil, ErrForbidden
	}
	problem, err := s.problems.GetProblem(ctx, problemID)
	if errors.Is(err, store.ErrNotFound) {
		return blobstore.DatasetResult{}, 0, nil, ErrNotFound
	}
	if err != nil {
		return blobstore.DatasetResult{}, 0, nil, err
	}
	ok, err := s.isAdminOrMaintainer(ctx, actor, problemID)
	if err != nil {
		return blobstore.DatasetResult{}, 0, nil, err
	}
	if !ok {
		return blobstore.DatasetResult{}, 0, nil, ErrForbidden
	}
	var control blobstore.DatasetArchiveControl
	// The Problem Plugin is immutable, so the archive policy can be selected
	// before staging and kept through the version-checked draft write.
	if problem.PluginID == oiCodingPluginID {
		if expectedVersion == nil {
			return blobstore.DatasetResult{}, 0, nil, fmt.Errorf("%w: OI archive import requires expected_draft_version", ErrInvalidInput)
		}
		control = blobstore.DatasetArchiveControl{
			Path:         oicases.DescriptorPath,
			MaxBytes:     oicases.DescriptorLimit,
			ReservedPath: oicases.IsReservedDescriptorPath,
		}
	}
	staged, err := s.blobSvc.StageDatasetArchive(ctx, r, format, control)
	if err != nil {
		return blobstore.DatasetResult{}, 0, nil, err
	}
	defer staged.Cleanup()
	result, updated, err := s.writeDraftDataset(ctx, problemID, func(ctx context.Context, tx pgx.Tx, p *store.Problem) (blobstore.DatasetResult, error) {
		if expectedVersion != nil && p.DraftVersion != *expectedVersion {
			return blobstore.DatasetResult{}, ErrDraftVersionConflict
		}
		if p.PluginID == oiCodingPluginID {
			config, err := importOICaseBindings(staged, p.DraftConfigJSON)
			if err != nil {
				return blobstore.DatasetResult{}, err
			}
			if err := validateDraftConfig(config); err != nil {
				return blobstore.DatasetResult{}, err
			}
			p.DraftConfigJSON = config
		}
		if err := s.problems.ReplaceDraftDatasetDirectoriesTx(ctx, tx, problemID, nil); err != nil {
			return blobstore.DatasetResult{}, err
		}
		return s.blobSvc.CommitDataset(ctx, staged, blobstore.DatasetOptions{
			OwnerType: store.BlobOwnerDraftDataset, OwnerID: problemID.String(), Tx: tx,
		})
	})
	var config json.RawMessage
	if updated.PluginID == oiCodingPluginID {
		config = updated.DraftConfigJSON
	}
	return result, updated.DraftVersion, config, err
}

// GetDatasetSummary returns the canonical Dataset Manifest file listing and totals for a Problem's
// draft or a specific Problem Revision without returning file contents or emitting a download audit event.
// Only Admin and Problem Maintainers of problemID are authorized.
func (s *ProblemService) GetDatasetSummary(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, revisionID *uuid.UUID) (DatasetSummaryView, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return DatasetSummaryView{}, ErrForbidden
	}
	prob, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return DatasetSummaryView{}, ErrNotFound
		}
		return DatasetSummaryView{}, err
	}
	ok, err := s.isAdminOrMaintainer(ctx, actor, problemID)
	if err != nil {
		return DatasetSummaryView{}, err
	}
	if !ok {
		return DatasetSummaryView{}, ErrForbidden
	}

	var digest string
	if revisionID != nil {
		rev, err := s.problems.GetRevision(ctx, *revisionID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return DatasetSummaryView{}, ErrNotFound
			}
			return DatasetSummaryView{}, err
		}
		if rev.ProblemID != problemID {
			return DatasetSummaryView{}, ErrNotFound
		}
		if rev.DatasetDigest != nil {
			digest = *rev.DatasetDigest
		}
	} else if prob.DraftDatasetDigest != nil {
		digest = *prob.DraftDatasetDigest
	}
	var directories []string
	if revisionID == nil {
		directories, err = s.problems.ListDraftDatasetDirectories(ctx, problemID)
		if err != nil {
			return DatasetSummaryView{}, err
		}
	}
	if digest == "" {
		return DatasetSummaryView{Files: []DatasetSummaryFile{}, Directories: directories}, nil
	}

	manifest, _, err := s.blobSvc.GetDatasetManifest(ctx, digest)
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			return DatasetSummaryView{}, ErrNotFound
		}
		return DatasetSummaryView{}, err
	}

	files := make([]DatasetSummaryFile, 0, len(manifest.Entries))
	var totalBytes int64
	for _, entry := range manifest.Entries {
		files = append(files, DatasetSummaryFile{
			Path:      entry.Path,
			SizeBytes: entry.Size,
			Mode:      entry.Mode,
			SHA256:    entry.SHA256,
		})
		totalBytes += entry.Size
	}
	return DatasetSummaryView{
		DatasetDigest: digest,
		FileCount:     len(files),
		TotalBytes:    totalBytes,
		Files:         files,
		Directories:   directories,
	}, nil
}

// WriteProblemDatasetArchive authorizes and audits a dataset export before writing its contents.
func (s *ProblemService) WriteProblemDatasetArchive(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, revisionID *uuid.UUID, packageVersion *int64, format string, w io.Writer, ip string) (string, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return "", ErrForbidden
	}
	prob, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", ErrNotFound
		}
		return "", err
	}
	ok, err := s.isAdminOrMaintainer(ctx, actor, problemID)
	if err != nil {
		return "", err
	}
	if !ok {
		return "", ErrForbidden
	}

	var digest string
	if revisionID != nil {
		rev, err := s.problems.GetRevision(ctx, *revisionID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return "", ErrNotFound
			}
			return "", err
		}
		if rev.ProblemID != problemID {
			return "", ErrNotFound
		}
		if rev.DatasetDigest != nil {
			digest = *rev.DatasetDigest
		}
	} else if prob.DraftDatasetDigest != nil {
		digest = *prob.DraftDatasetDigest
	}
	if packageVersion != nil {
		if revisionID != nil || prob.PluginID != oiCodingPluginID {
			return "", fmt.Errorf("%w: package export requires an OI draft", ErrInvalidInput)
		}
		if prob.DraftVersion != *packageVersion {
			return "", ErrDraftVersionConflict
		}
	}
	if digest == "" {
		return "", ErrNotFound
	}

	manifest, _, err := s.blobSvc.GetDatasetManifest(ctx, digest)
	if err != nil {
		if errors.Is(err, blobstore.ErrNotFound) {
			return "", ErrNotFound
		}
		return "", err
	}

	var descriptor []byte
	if packageVersion != nil {
		descriptor, err = exportOIDescriptor(prob.DraftConfigJSON, manifest)
		if err != nil {
			return "", err
		}
	}

	if s.auditSvc == nil {
		return "", fmt.Errorf("dataset export: %w", auth.ErrAuditServiceUnavailable)
	}
	actorID, actorType := auth.ActorFromPrincipal(actor)
	meta := map[string]any{
		"problem_id":     problemID.String(),
		"dataset_digest": digest,
		"source":         "problem_dataset_endpoint",
	}
	if revisionID != nil {
		meta["revision_id"] = revisionID.String()
	}
	if err := s.auditSvc.Record(ctx, auth.AuditEntry{
		ActorUserID: actorID,
		ActorType:   actorType,
		Action:      auth.AuditActionProblemDatasetDownloaded,
		TargetType:  "dataset",
		TargetID:    digest,
		Metadata:    meta,
		IPAddress:   ip,
	}); err != nil {
		return "", fmt.Errorf("dataset export audit failed: %w", err)
	}

	var closeArchive func() error
	var writeEntry func(name string, mode int64, size int64, reader io.Reader) error
	if format == "zip" {
		zw := zip.NewWriter(w)
		closeArchive = zw.Close
		writeEntry = func(name string, mode int64, _ int64, reader io.Reader) error {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate}
			h.SetMode(os.FileMode(mode))
			entry, err := zw.CreateHeader(h)
			if err != nil {
				return err
			}
			_, err = io.Copy(entry, reader)
			return err
		}
	} else {
		tw := tar.NewWriter(w)
		closeArchive = tw.Close
		writeEntry = func(name string, mode, size int64, reader io.Reader) error {
			if err := tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: size}); err != nil {
				return err
			}
			_, err := io.Copy(tw, reader)
			return err
		}
	}
	if descriptor != nil {
		if err := writeEntry(oicases.DescriptorPath, 0o644, int64(len(descriptor)), bytes.NewReader(descriptor)); err != nil {
			return "", err
		}
	}
	for _, entry := range manifest.Entries {
		rc, _, _, err := s.blobSvc.OpenBlob(ctx, entry.SHA256)
		if err != nil {
			return "", err
		}
		mode := int64(0o644)
		if entry.Mode == "0755" {
			mode = 0o755
		}
		err = writeEntry(entry.Path, mode, entry.Size, rc)
		rc.Close()
		if err != nil {
			return "", err
		}
	}
	if err := closeArchive(); err != nil {
		return "", err
	}
	return digest, nil
}

// PublishRevision executes ValidateProblem on an online Judge Node's lightweight Credit slot
// against a locked draft snapshot (draft_version, problem_config, dataset_digest), verifies optimistic
// lock draft_version inside the publish transaction ("never validate A, publish B"), freezes an immutable
// Problem Revision with monotonic revision_no, permanently pins dataset blobs, and writes Audit Log.
func (s *ProblemService) PublishRevision(ctx context.Context, actor *auth.Principal, problemID uuid.UUID, in PublishRevisionInput, ip string) (PublishRevisionResult, error) {
	if err := s.authorizeProblemWrite(ctx, actor, problemID); err != nil {
		return PublishRevisionResult{}, err
	}
	if s.auditSvc == nil {
		return PublishRevisionResult{}, auth.ErrAuditServiceUnavailable
	}

	// Step 1: Lock immutable draft snapshot in memory BEFORE calling Judge Node (NO DB lock held over RPC!).
	snapshot, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PublishRevisionResult{}, ErrNotFound
		}
		return PublishRevisionResult{}, err
	}
	if in.ExpectedDraftVersion != nil && snapshot.DraftVersion != *in.ExpectedDraftVersion {
		return PublishRevisionResult{}, ErrDraftVersionConflict
	}
	if snapshot.ProblemKind == store.ProblemKindGroup {
		return s.publishProblemGroup(ctx, actor, snapshot, in, ip)
	}
	_, manifest, err := s.requireEnabledPlugin(ctx, snapshot.PluginID, snapshot.PluginVersion)
	if err != nil {
		return PublishRevisionResult{}, err
	}
	valRes, err := s.validateProblemOnNode(ctx, snapshot, manifest, in.Deadline)
	if err != nil {
		return PublishRevisionResult{}, err
	}
	resp := valRes.Response

	// Step 3: Optimistic-lock Publish Transaction — rejects if draft_version changed during ValidateProblem!
	defaultScoring := normalizeJSONObject(in.DefaultScoring)
	if len(bytes.TrimSpace(in.DefaultScoring)) == 0 && len(bytes.TrimSpace(manifest.DefaultScoring)) > 0 {
		defaultScoring = normalizeJSONObject(manifest.DefaultScoring)
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)

	var createdRev store.ProblemRevision
	var result PublishRevisionResult
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		locked, err := s.problems.GetProblemForUpdateTx(ctx, tx, problemID)
		if err != nil {
			return err
		}
		// Hard invariant: never validate draft A and publish draft B!
		if locked.DraftVersion != snapshot.DraftVersion {
			return ErrDraftVersionConflict
		}

		nextRevNo, err := s.problems.NextRevisionNoTx(ctx, tx, problemID)
		if err != nil {
			return err
		}

		rev := store.ProblemRevision{
			ID:                 uuidv7.NewAt(now),
			ProblemID:          problemID,
			RevisionNo:         nextRevNo,
			Title:              snapshot.Title,
			StatementMD:        snapshot.StatementMD,
			Visibility:         snapshot.Visibility,
			PluginID:           snapshot.PluginID,
			PluginVersion:      snapshot.PluginVersion,
			ProblemConfigJSON:  append([]byte(nil), snapshot.DraftConfigJSON...),
			DatasetDigest:      snapshot.DraftDatasetDigest,
			DefaultScoringJSON: defaultScoring,
			PublishedBy:        actor.User.ID,
			CreatedAt:          now,
		}
		if err := s.createRevisionWithImages(ctx, tx, rev, manifest); err != nil {
			return err
		}
		if err := s.problems.SnapshotDatasetDirectoriesTx(ctx, tx, problemID, rev.ID); err != nil {
			return err
		}
		if err := s.problems.SetLatestRevisionTx(ctx, tx, problemID, &rev.ID, now); err != nil {
			return err
		}
		if snapshot.DraftDatasetDigest != nil && *snapshot.DraftDatasetDigest != "" {
			if err := s.blobSvc.PinDatasetForRevisionTx(ctx, tx, *snapshot.DraftDatasetDigest, rev.ID.String()); err != nil {
				return err
			}
		}
		meta := map[string]any{
			"problem_id":            problemID.String(),
			"revision_id":           rev.ID.String(),
			"revision_no":           rev.RevisionNo,
			"draft_version":         snapshot.DraftVersion,
			"plugin_id":             rev.PluginID,
			"plugin_version":        rev.PluginVersion,
			"validation_request_id": valRes.ValidationRequestID,
			"validated_by_node_id":  valRes.NodeID.String(),
		}
		if rev.DatasetDigest != nil {
			meta["dataset_digest"] = *rev.DatasetDigest
		}
		if err := s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemRevisionPublished,
			TargetType:  "problem_revision",
			TargetID:    rev.ID.String(),
			Metadata:    meta,
			IPAddress:   ip,
		}); err != nil {
			return err
		}
		if locked.LatestRevisionID == nil && locked.Slug == nil {
			code, err := s.problems.NextProblemCodeTx(ctx, tx)
			if err != nil {
				return err
			}
			locked.Slug = &code
			locked.UpdatedAt = now
			locked, err = s.problems.UpdateProblemDraftTx(ctx, tx, locked)
			if err != nil {
				if store.IsUniqueViolation(err) {
					return store.ErrConflict
				}
				return err
			}
		}
		createdRev = rev
		result.DraftVersion, result.Slug = locked.DraftVersion, locked.Slug
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PublishRevisionResult{}, ErrNotFound
		}
		return PublishRevisionResult{}, err
	}

	var derived json.RawMessage
	if len(resp.GetDerivedSummaryJson()) > 0 {
		derived = json.RawMessage(resp.GetDerivedSummaryJson())
	}
	result.Revision = toRevisionAuthorView(createdRev)
	result.ValidationRequestID = valRes.ValidationRequestID
	result.DerivedSummary = derived
	return result, nil
}

// ListRevisions returns full immutable revisions to Admin/Problem Maintainer, or non-archived
// x-student-visible projected revisions to students/non-maintainers on public Problems.
func (s *ProblemService) ListRevisions(ctx context.Context, actor *auth.Principal, problemID uuid.UUID) ([]any, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return nil, ErrForbidden
	}
	prob, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	isAuthor, err := s.isAdminOrMaintainer(ctx, actor, problemID)
	if err != nil {
		return nil, err
	}
	if !isAuthor && (prob.Visibility != store.ProblemVisibilityPublic || prob.VisibilityScope != store.ProblemVisibilityScopeLibrary) {
		return nil, ErrForbidden
	}

	revs, err := s.problems.ListRevisions(ctx, problemID, isAuthor)
	if err != nil {
		return nil, err
	}
	out := make([]any, 0, len(revs))
	for _, r := range revs {
		if isAuthor {
			view, err := s.hydrateRevisionAuthorView(ctx, r)
			if err != nil {
				return nil, err
			}
			out = append(out, view)
		} else {
			pub, err := s.projectRevisionForStudent(ctx, r)
			if err != nil {
				return nil, err
			}
			out = append(out, pub)
		}
	}
	return out, nil
}

// GetRevision reads the requested Problem Revision, never a newer publication.
// Solve mode excludes archived revisions and projects the config even for maintainers.
func (s *ProblemService) GetRevision(ctx context.Context, actor *auth.Principal, problemID, revisionID uuid.UUID, solve bool) (any, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return nil, ErrForbidden
	}
	prob, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	isAuthor, err := s.isAdminOrMaintainer(ctx, actor, problemID)
	if err != nil {
		return nil, err
	}
	if !isAuthor && (prob.Visibility != store.ProblemVisibilityPublic || prob.VisibilityScope != store.ProblemVisibilityScopeLibrary) {
		return nil, ErrForbidden
	}

	rev, err := s.problems.GetRevision(ctx, revisionID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	if rev.ProblemID != problemID {
		return nil, ErrNotFound
	}
	if isAuthor && !solve {
		return s.hydrateRevisionAuthorView(ctx, rev)
	}
	if rev.ArchivedAt != nil {
		return nil, ErrNotFound
	}
	return s.projectRevisionForStudent(ctx, rev)
}

// ArchiveRevision soft-archives an immutable Problem Revision (Admin or Problem Maintainer only) with Audit Log.
func (s *ProblemService) ArchiveRevision(ctx context.Context, actor *auth.Principal, problemID, revisionID uuid.UUID, ip string) (RevisionAuthorView, error) {
	if err := s.authorizeProblemWrite(ctx, actor, problemID); err != nil {
		return RevisionAuthorView{}, err
	}
	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)

	var archived store.ProblemRevision
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		archived, err = s.problems.ArchiveRevisionTx(ctx, tx, problemID, revisionID, now)
		if err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemRevisionArchived,
			TargetType:  "problem_revision",
			TargetID:    revisionID.String(),
			Metadata: map[string]any{
				"problem_id":  problemID.String(),
				"revision_id": revisionID.String(),
				"revision_no": archived.RevisionNo,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return RevisionAuthorView{}, ErrNotFound
		}
		return RevisionAuthorView{}, err
	}
	return toRevisionAuthorView(archived), nil
}

// DeleteRevision blocks hard deletion with ErrRevisionInUse (409 REVISION_IN_USE) if ANY registered
// RevisionReferenceChecker or DB foreign key reports the revision is referenced.
func (s *ProblemService) DeleteRevision(ctx context.Context, actor *auth.Principal, problemID, revisionID uuid.UUID) error {
	if err := s.authorizeProblemWrite(ctx, actor, problemID); err != nil {
		return err
	}

	s.mu.RLock()
	checkers := append([]RevisionReferenceChecker(nil), s.refCheckers...)
	s.mu.RUnlock()

	now := s.clk.Now().UTC()
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		prob, err := s.problems.GetProblemForUpdateTx(ctx, tx, problemID)
		if err != nil {
			return err
		}
		if _, err := s.problems.GetRevisionForUpdateTx(ctx, tx, problemID, revisionID); err != nil {
			return err
		}
		for _, checker := range checkers {
			referenced, err := checker.IsRevisionReferenced(ctx, tx, revisionID)
			if err != nil {
				return err
			}
			if referenced {
				return ErrRevisionInUse
			}
		}

		// If deleting the problem's latest_revision_id, repoint to previous revision (or NULL) first.
		if prob.LatestRevisionID != nil && *prob.LatestRevisionID == revisionID {
			prevID, err := s.problems.LatestRemainingRevisionIDTx(ctx, tx, problemID, revisionID)
			if err != nil {
				return err
			}
			if err := s.problems.SetLatestRevisionTx(ctx, tx, problemID, prevID, now); err != nil {
				return err
			}
		}
		if _, err := s.blobSvc.DeleteReferencesByOwnerTx(ctx, tx, store.BlobOwnerRevisionImage, revisionID.String()); err != nil {
			return err
		}
		if err := s.problems.DeleteRevisionTx(ctx, tx, problemID, revisionID); err != nil {
			if store.IsForeignKeyViolation(err) {
				return ErrRevisionInUse
			}
			return err
		}
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		return ErrNotFound
	}
	return err
}

func (s *ProblemService) projectRevisionForStudent(ctx context.Context, rev store.ProblemRevision) (RevisionPublicView, error) {
	if rev.ProblemKind == store.ProblemKindGroup {
		frozen, err := s.problems.ListFrozenProblemGroupMembers(ctx, rev.ID)
		if err != nil {
			return RevisionPublicView{}, fmt.Errorf("load frozen group revision members: %w", err)
		}
		members := make([]GroupRevisionMemberPublicView, 0, len(frozen))
		// Group members cannot themselves be groups. Resolve each pinned schema once per request.
		schemas := make(map[pluginVersionKey]json.RawMessage)
		for _, m := range frozen {
			key := pluginVersionKey{id: m.PluginID, version: m.PluginVersion}
			schema, ok := schemas[key]
			if !ok {
				_, manifest, err := s.pluginSvc.GetByIDVersion(ctx, m.PluginID, m.PluginVersion)
				if err != nil {
					return RevisionPublicView{}, fmt.Errorf("load member plugin manifest: %w", err)
				}
				schema = manifest.ProblemConfigSchema
				schemas[key] = schema
			}
			projected, err := jsonschema.ProjectStudentVisible(schema, m.ProblemConfigJSON)
			if err != nil {
				return RevisionPublicView{}, fmt.Errorf("project member %s: %w", m.MemberID, err)
			}
			members = append(members, GroupRevisionMemberPublicView{
				MemberID:               m.MemberID,
				Ordinal:                m.Ordinal,
				Points:                 m.Points,
				ChildProblemID:         m.ChildProblemID,
				ChildProblemRevisionID: m.ChildProblemRevisionID,
				ChildRevisionNo:        m.RevisionNo,
				Title:                  m.Title,
				StatementMD:            m.StatementMD,
				PluginID:               m.PluginID,
				PluginVersion:          m.PluginVersion,
				PublicProblemConfig:    json.RawMessage(projected),
				DefaultScoring:         json.RawMessage(m.DefaultScoringJSON),
			})
		}
		return RevisionPublicView{
			ID:                  rev.ID,
			ProblemID:           rev.ProblemID,
			RevisionNo:          rev.RevisionNo,
			Title:               rev.Title,
			StatementMD:         rev.StatementMD,
			ProblemKind:         store.ProblemKindGroup,
			PluginID:            "",
			PluginVersion:       "",
			PublicProblemConfig: json.RawMessage(`{}`),
			DefaultScoring:      json.RawMessage(rev.DefaultScoringJSON),
			GroupMembers:        members,
			CreatedAt:           rev.CreatedAt,
		}, nil
	}

	_, manifest, err := s.pluginSvc.GetByIDVersion(ctx, rev.PluginID, rev.PluginVersion)
	if err != nil {
		return RevisionPublicView{}, fmt.Errorf("load plugin manifest for x-student-visible projection: %w", err)
	}
	projected, err := jsonschema.ProjectStudentVisible(manifest.ProblemConfigSchema, rev.ProblemConfigJSON)
	if err != nil {
		return RevisionPublicView{}, fmt.Errorf("project x-student-visible config: %w", err)
	}
	kind := rev.ProblemKind
	if kind == "" {
		kind = store.ProblemKindAtomic
	}
	return RevisionPublicView{
		ID:                  rev.ID,
		ProblemID:           rev.ProblemID,
		RevisionNo:          rev.RevisionNo,
		Title:               rev.Title,
		StatementMD:         rev.StatementMD,
		ProblemKind:         kind,
		PluginID:            rev.PluginID,
		PluginVersion:       rev.PluginVersion,
		PublicProblemConfig: json.RawMessage(projected),
		DefaultScoring:      json.RawMessage(rev.DefaultScoringJSON),
		CreatedAt:           rev.CreatedAt,
	}, nil
}

func (s *ProblemService) requireEnabledPlugin(ctx context.Context, pluginID, pluginVersion string) (store.Plugin, PluginManifest, error) {
	pluginID = strings.TrimSpace(pluginID)
	pluginVersion = strings.TrimSpace(pluginVersion)
	if pluginID == "" || pluginVersion == "" {
		return store.Plugin{}, PluginManifest{}, fmt.Errorf("%w: plugin_id and plugin_version are required", ErrInvalidInput)
	}
	if !builtinmanifests.AvailableForAuthoring(pluginID) {
		return store.Plugin{}, PluginManifest{}, fmt.Errorf("%w: unknown built-in plugin %s", ErrInvalidInput, pluginID)
	}
	rec, manifest, err := s.pluginSvc.GetByIDVersion(ctx, pluginID, pluginVersion)
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return store.Plugin{}, PluginManifest{}, fmt.Errorf("%w: plugin %s@%s is not registered on Panel", ErrInvalidInput, pluginID, pluginVersion)
		}
		return store.Plugin{}, PluginManifest{}, err
	}
	if !rec.Enabled {
		return store.Plugin{}, PluginManifest{}, fmt.Errorf("%w: plugin %s@%s is disabled on Panel", ErrPluginDisabled, pluginID, pluginVersion)
	}
	return rec, manifest, nil
}

func (s *ProblemService) authorizeProblemWrite(ctx context.Context, actor *auth.Principal, problemID uuid.UUID) error {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsWrite) {
		return ErrForbidden
	}
	if _, err := s.problems.GetProblem(ctx, problemID); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		return err
	}
	ok, err := s.isAdminOrMaintainer(ctx, actor, problemID)
	if err != nil {
		return err
	}
	if !ok {
		return ErrForbidden
	}
	return nil
}

func (s *ProblemService) validateProblemOnNode(
	ctx context.Context,
	snapshot store.Problem,
	manifest PluginManifest,
	deadline time.Duration,
) (controlplane.ValidateProblemResult, error) {
	// Only new atomic revisions pass through here, including inline publishes and promotions.
	if builtinmanifests.RequiresTitleAtPublish(snapshot.PluginID) && strings.TrimSpace(snapshot.Title) == "" {
		const message = "title must not be blank before publishing"
		return controlplane.ValidateProblemResult{}, &ProblemConfigInvalidError{
			Message: message,
			Diagnostics: []ValidationDiagnosticView{{
				Path: "/title", Code: "MISSING_TITLE", Message: message, Severity: "error",
			}},
		}
	}
	if builtinmanifests.RequiresStatement(snapshot.PluginID) && strings.TrimSpace(snapshot.StatementMD) == "" {
		const message = "statement_md must contain a question stem before publishing"
		return controlplane.ValidateProblemResult{}, &ProblemConfigInvalidError{
			Message: message,
			Diagnostics: []ValidationDiagnosticView{{
				Path: "/statement_md", Code: "MISSING_STATEMENT", Message: message, Severity: "error",
			}},
		}
	}
	if err := validateConfigAgainstManifest(manifest, snapshot.DraftConfigJSON); err != nil {
		return controlplane.ValidateProblemResult{}, err
	}
	if manifest.AnswerFilePolicy {
		if err := checkFileLimits(snapshot.DraftConfigJSON, s.blobSvc.Quotas()); err != nil {
			return controlplane.ValidateProblemResult{}, err
		}
	}
	var datasetDigest string
	if snapshot.DraftDatasetDigest != nil {
		datasetDigest = *snapshot.DraftDatasetDigest
	}

	// Independent ValidateProblem over real NodeControlService gRPC (NEVER holds a DB tx!).
	valRes, err := s.nodeControl.ValidateProblem(ctx, controlplane.ValidateProblemInput{
		PluginID:             snapshot.PluginID,
		PluginVersion:        snapshot.PluginVersion,
		RequiredCapabilities: manifest.EffectiveRequiredCapabilities(),
		ProblemConfigJSON:    snapshot.DraftConfigJSON,
		DatasetDigest:        datasetDigest,
		Deadline:             deadline,
	})
	if err != nil {
		switch {
		case errors.Is(err, controlplane.ErrNoEligibleValidationNode),
			errors.Is(err, controlplane.ErrValidationTimeout),
			errors.Is(err, controlplane.ErrValidationNodeOffline):
			return controlplane.ValidateProblemResult{}, fmt.Errorf("%w: %v", ErrTransientInfra, err)
		default:
			return controlplane.ValidateProblemResult{}, fmt.Errorf("%w: %v", ErrTransientInfra, err)
		}
	}

	resp := valRes.Response
	if resp == nil {
		return controlplane.ValidateProblemResult{}, fmt.Errorf("%w: empty ValidateProblemResponse", ErrTransientInfra)
	}
	if resp.GetError() != nil {
		switch resp.GetError().GetCode() {
		case simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID:
			return controlplane.ValidateProblemResult{}, &ProblemConfigInvalidError{
				Message:     nonEmpty(resp.GetError().GetMessage(), "problem configuration failed plugin validation"),
				Diagnostics: protoDiagnosticsToViews(resp.GetDiagnostics()),
				Details:     parseOptionalJSON(resp.GetError().GetDetailsJson()),
			}
		case simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR:
			return controlplane.ValidateProblemResult{}, fmt.Errorf("%w: %s", ErrTransientInfra, resp.GetError().GetMessage())
		default:
			if !resp.GetValid() {
				return controlplane.ValidateProblemResult{}, &ProblemConfigInvalidError{
					Message:     nonEmpty(resp.GetError().GetMessage(), "problem configuration failed plugin validation"),
					Diagnostics: protoDiagnosticsToViews(resp.GetDiagnostics()),
					Details:     parseOptionalJSON(resp.GetError().GetDetailsJson()),
				}
			}
		}
	}
	if !resp.GetValid() {
		return controlplane.ValidateProblemResult{}, &ProblemConfigInvalidError{
			Message:     "problem configuration failed plugin validation",
			Diagnostics: protoDiagnosticsToViews(resp.GetDiagnostics()),
		}
	}
	return valRes, nil
}

func (s *ProblemService) isAdminOrMaintainer(ctx context.Context, actor *auth.Principal, problemID uuid.UUID) (bool, error) {
	if actor == nil {
		return false, nil
	}
	if actor.User.GlobalRole == rbac.RoleAdmin {
		return true, nil
	}
	ok, err := s.problems.IsMaintainer(ctx, problemID, actor.User.ID)
	if err != nil || ok {
		return ok, err
	}
	prob, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}
	if prob.VisibilityScope == store.ProblemVisibilityScopeGroupPrivate && prob.OwnerGroupID != nil {
		return s.problems.IsMaintainer(ctx, *prob.OwnerGroupID, actor.User.ID)
	}
	return false, nil
}

func validateConfigAgainstManifest(manifest PluginManifest, configJSON []byte) error {
	schema, err := jsonschema.CompileDraft202012(manifest.ProblemConfigSchema)
	if err != nil {
		return fmt.Errorf("%w: compile problem_config_schema: %v", ErrInvalidInput, err)
	}
	if err := schema.ValidateJSON(configJSON); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidInput, err)
	}
	return nil
}

// Apply the template only on creation and only when the field was omitted. In particular,
// an explicit null is not an instruction to erase or replace the configuration.
func initialDraftConfig(raw, template json.RawMessage) []byte {
	if len(raw) == 0 {
		return normalizeJSONObject(template)
	}
	return raw
}

// validateDraftConfig allows incomplete configs (e.g., missing answers), but explicitly submitted invalid JSON
// or non-object configs (null, array, primitive) are rejected.
func validateDraftConfig(configJSON []byte) error {
	trimmed := bytes.TrimSpace(configJSON)
	if len(trimmed) == 0 {
		return nil // normalizeJSONObject will convert to {}
	}

	var raw any
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return fmt.Errorf("%w: draft_config must be valid JSON: %v", ErrInvalidInput, err)
	}
	if _, ok := raw.(map[string]any); !ok {
		return fmt.Errorf("%w: draft_config must be a JSON object, not %T", ErrInvalidInput, raw)
	}

	return nil
}

func normalizeJSONObject(raw json.RawMessage) []byte {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte("{}")
	}
	return append([]byte(nil), trimmed...)
}

func toProblemAuthoringView(p store.Problem, latest *RevisionAuthorView, isMaintainer bool) ProblemAuthoringView {
	kind := p.ProblemKind
	if kind == "" {
		kind = store.ProblemKindAtomic
	}
	scope := p.VisibilityScope
	if scope == "" {
		scope = store.ProblemVisibilityScopeLibrary
	}
	return ProblemAuthoringView{
		ID:                 p.ID,
		Slug:               p.Slug,
		Title:              p.Title,
		StatementMD:        p.StatementMD,
		Visibility:         p.Visibility,
		ProblemKind:        kind,
		VisibilityScope:    scope,
		PluginID:           p.PluginID,
		PluginVersion:      p.PluginVersion,
		DraftConfig:        json.RawMessage(p.DraftConfigJSON),
		DraftDatasetDigest: p.DraftDatasetDigest,
		DraftVersion:       p.DraftVersion,
		LatestRevisionID:   p.LatestRevisionID,
		LatestRevision:     latest,
		CreatedBy:          p.CreatedBy,
		CreatedAt:          p.CreatedAt,
		UpdatedAt:          p.UpdatedAt,
		IsMaintainer:       isMaintainer,
	}
}

func toProblemPublicView(p store.Problem, latest *RevisionPublicView) ProblemPublicView {
	kind := p.ProblemKind
	if kind == "" {
		kind = store.ProblemKindAtomic
	}
	scope := p.VisibilityScope
	if scope == "" {
		scope = store.ProblemVisibilityScopeLibrary
	}
	return ProblemPublicView{
		ID:               p.ID,
		Slug:             p.Slug,
		Title:            p.Title,
		StatementMD:      p.StatementMD,
		Visibility:       p.Visibility,
		ProblemKind:      kind,
		VisibilityScope:  scope,
		PluginID:         p.PluginID,
		PluginVersion:    p.PluginVersion,
		LatestRevisionID: p.LatestRevisionID,
		LatestRevision:   latest,
		CreatedAt:        p.CreatedAt,
		UpdatedAt:        p.UpdatedAt,
	}
}

func toRevisionAuthorView(r store.ProblemRevision) RevisionAuthorView {
	kind := r.ProblemKind
	if kind == "" {
		kind = store.ProblemKindAtomic
	}
	return RevisionAuthorView{
		ID:             r.ID,
		ProblemID:      r.ProblemID,
		RevisionNo:     r.RevisionNo,
		Title:          r.Title,
		StatementMD:    r.StatementMD,
		ProblemKind:    kind,
		PluginID:       r.PluginID,
		PluginVersion:  r.PluginVersion,
		ProblemConfig:  json.RawMessage(r.ProblemConfigJSON),
		DatasetDigest:  r.DatasetDigest,
		DefaultScoring: json.RawMessage(r.DefaultScoringJSON),
		ArchivedAt:     r.ArchivedAt,
		PublishedBy:    r.PublishedBy,
		CreatedAt:      r.CreatedAt,
	}
}

func protoDiagnosticsToViews(diags []*simulsysv1.ValidationDiagnostic) []ValidationDiagnosticView {
	if len(diags) == 0 {
		return nil
	}
	out := make([]ValidationDiagnosticView, 0, len(diags))
	for _, d := range diags {
		if d == nil {
			continue
		}
		out = append(out, ValidationDiagnosticView{
			Path:     d.GetPath(),
			Code:     d.GetCode(),
			Message:  d.GetMessage(),
			Severity: d.GetSeverity(),
		})
	}
	return out
}

func parseOptionalJSON(raw string) any {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil
	}
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return s
	}
	return v
}

func nonEmpty(a, fallback string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return fallback
}

// resolvePinableRevisionTx validates that actor may pin a revision of problemID inside an Assessment
// and locks both the Problem and target Problem Revision rows inside tx.
func (s *ProblemService) resolvePinableRevisionTx(ctx context.Context, tx pgx.Tx, actor *auth.Principal, problemID uuid.UUID, requestedRevisionID *uuid.UUID) (store.Problem, store.ProblemRevision, error) {
	problem, err := s.problems.GetProblemForUpdateTx(ctx, tx, problemID)
	if err != nil {
		return store.Problem{}, store.ProblemRevision{}, err
	}
	if problem.VisibilityScope != store.ProblemVisibilityScopeLibrary {
		return store.Problem{}, store.ProblemRevision{}, ErrForbidden
	}
	if problem.Visibility != store.ProblemVisibilityPublic && actor.User.GlobalRole != rbac.RoleAdmin {
		maintainer, err := s.problems.IsMaintainerTx(ctx, tx, problem.ID, actor.User.ID)
		if err != nil {
			return store.Problem{}, store.ProblemRevision{}, err
		}
		if !maintainer {
			return store.Problem{}, store.ProblemRevision{}, ErrForbidden
		}
	}
	revID := requestedRevisionID
	if revID == nil {
		revID = problem.LatestRevisionID
	}
	if revID == nil {
		return store.Problem{}, store.ProblemRevision{}, fmt.Errorf("%w: problem has no published revision", ErrInvalidInput)
	}
	rev, err := s.problems.GetRevisionForUpdateTx(ctx, tx, problem.ID, *revID)
	if err != nil {
		return store.Problem{}, store.ProblemRevision{}, err
	}
	if rev.ArchivedAt != nil {
		return store.Problem{}, store.ProblemRevision{}, fmt.Errorf("%w: problem revision is archived", ErrInvalidInput)
	}
	return problem, rev, nil
}

func (s *ProblemService) getStoredRevision(ctx context.Context, revisionID uuid.UUID) (store.ProblemRevision, error) {
	return s.problems.GetRevision(ctx, revisionID)
}
