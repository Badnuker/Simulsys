package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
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

// AssessmentSubmissionAuthorizer is the Ticket 08 extension seam for authorizing access to
// assessment-scoped submissions (Assessment Manager / Assessment Grader / Participant).
type AssessmentSubmissionAuthorizer interface {
	AuthorizeSubmission(ctx context.Context, actor *auth.Principal, sub store.Submission) (rbac.SubmissionRole, error)
}

// AnswerAttachment is a single attachment entry inside Answer Payload.
type AnswerAttachment struct {
	ArtifactID string `json:"artifact_id,omitempty"`
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Kind       string `json:"kind,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	Label      string `json:"label,omitempty"`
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
	ID                       uuid.UUID       `json:"id"`
	UserID                   uuid.UUID       `json:"user_id"`
	ProblemID                uuid.UUID       `json:"problem_id"`
	ProblemRevisionID        uuid.UUID       `json:"problem_revision_id"`
	AssessmentID             *uuid.UUID      `json:"assessment_id"`
	AssessmentItemID         *uuid.UUID      `json:"assessment_item_id"`
	AssessmentAttemptID      *uuid.UUID      `json:"assessment_attempt_id"`
	AnswerPayload            json.RawMessage `json:"answer_payload"`
	IsLate                   bool            `json:"is_late"`
	LatePenaltyRatio         float64         `json:"late_penalty_ratio"`
	ActiveEvaluationID       *uuid.UUID      `json:"active_evaluation_id"`
	RejudgeInProgress        bool            `json:"rejudge_in_progress"`
	EffectiveStatus          string          `json:"effective_status"`
	EffectiveVerdict         *string         `json:"effective_verdict"`
	EffectiveNormalizedScore *float64        `json:"effective_normalized_score"`
	EffectivePoints          *float64        `json:"effective_points,omitempty"`
	HasReviewRecord          bool            `json:"has_review_record"`
	LateWaived               bool            `json:"late_waived"`
	CreatedAt                time.Time       `json:"created_at"`
}

// EvaluationView is the JSON view returned for an Evaluation, including role-redacted Grade Report
// and 3-tier redacted DiagnosticSummary.
type EvaluationView struct {
	ID                       uuid.UUID                `json:"id"`
	SubmissionID             uuid.UUID                `json:"submission_id"`
	EvalSeq                  int                      `json:"eval_seq"`
	TriggerKind              string                   `json:"trigger_kind"`
	RejudgeBatchID           *uuid.UUID               `json:"rejudge_batch_id,omitempty"`
	Status                   string                   `json:"status"`
	Verdict                  *string                  `json:"verdict"`
	AutoNormalizedScore      *float64                 `json:"auto_normalized_score"`
	EffectiveNormalizedScore *float64                 `json:"effective_normalized_score"`
	Summary                  string                   `json:"summary,omitempty"`
	Report                   *gradereport.GradeReport        `json:"report,omitempty"`
	LiveProgress             *stageddag.LiveProgressSnapshot `json:"live_progress,omitempty"`
	DiagnosticSummary        any                             `json:"diagnostic_summary,omitempty"`
	StartedAt                *time.Time               `json:"started_at,omitempty"`
	FinishedAt               *time.Time               `json:"finished_at,omitempty"`
	CreatedAt                time.Time                `json:"created_at"`
	UpdatedAt                time.Time                `json:"updated_at"`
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
	blobs          *store.BlobStore
	pluginSvc      *PluginService
	enqueuer       WorkUnitEnqueuer
	clk            clock.Clock

	mu                   sync.RWMutex
	assessmentAuthz      AssessmentSubmissionAuthorizer
	assessmentVisibility *AssessmentService
	maxAttachmentBytes   int64
}

func NewSubmissionService(
	pool *pgxpool.Pool,
	pluginSvc *PluginService,
	enqueuer WorkUnitEnqueuer,
	clk clock.Clock,
) *SubmissionService {
	if clk == nil {
		clk = clock.NewReal()
	}
	blobs := store.NewBlobStore(pool)
	return &SubmissionService{
		pool:               pool,
		submissions:        store.NewSubmissionStore(pool),
		evaluations:        store.NewEvaluationStore(pool),
		workUnits:          store.NewWorkUnitStore(pool),
		rejudgeBatches:     store.NewRejudgeBatchStore(pool),
		rejudgeWake:        make(chan struct{}, 1),
		problems:           store.NewProblemStore(pool),
		blobs:              blobs,
		pluginSvc:          pluginSvc,
		enqueuer:           enqueuer,
		clk:                clk,
		maxAttachmentBytes: blobstore.DefaultMaxSubmissionAttach,
	}
}

// SubmissionStore returns the underlying SubmissionStore (e.g. for RevisionReferenceChecker wiring).
func (s *SubmissionService) SubmissionStore() *store.SubmissionStore {
	return s.submissions
}

// SetAssessmentAuthorizer plugs in Ticket 08's assessment submission access authorizer.
func (s *SubmissionService) SetAssessmentAuthorizer(a AssessmentSubmissionAuthorizer) {
	s.mu.Lock()
	s.assessmentAuthz = a
	s.mu.Unlock()
}

// SetAssessmentPolicy wires assessment read and phase policy at startup.
func (s *SubmissionService) SetAssessmentPolicy(a *AssessmentService, maxAttachmentBytes int64) {
	s.SetAssessmentAuthorizer(a)
	s.assessmentVisibility = a
	s.maxAttachmentBytes = maxAttachmentBytes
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

	prob, err := s.problems.GetProblem(ctx, problemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return CreateSubmissionResult{}, ErrNotFound
		}
		return CreateSubmissionResult{}, err
	}

	isAuthor, err := s.isAdminOrProblemMaintainer(ctx, actor, problemID)
	if err != nil {
		return CreateSubmissionResult{}, err
	}
	if !isAuthor && prob.Visibility != store.ProblemVisibilityPublic {
		return CreateSubmissionResult{}, ErrForbidden
	}

	var targetRevID uuid.UUID
	if in.ProblemRevisionID != nil {
		targetRevID = *in.ProblemRevisionID
	} else if prob.LatestRevisionID != nil {
		targetRevID = *prob.LatestRevisionID
	} else {
		return CreateSubmissionResult{}, fmt.Errorf("%w: problem has no published revision", ErrInvalidInput)
	}

	rev, err := s.problems.GetRevision(ctx, targetRevID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return CreateSubmissionResult{}, ErrNotFound
		}
		return CreateSubmissionResult{}, err
	}
	if rev.ProblemID != problemID {
		return CreateSubmissionResult{}, ErrNotFound
	}
	if !isAuthor && rev.ArchivedAt != nil {
		return CreateSubmissionResult{}, fmt.Errorf("%w: target problem revision is archived", ErrInvalidInput)
	}

	sub := store.Submission{UserID: actor.User.ID, ProblemID: problemID, ProblemRevisionID: rev.ID, CreatedAt: s.clk.Now().UTC()}
	var result CreateSubmissionResult
	var workID uuid.UUID
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		result, workID, err = s.createSubmissionTx(ctx, tx, sub, rev, in.AnswerPayload, store.WorkUnitPriorityNormalSubmission)
		return err
	})
	if err == nil && s.enqueuer != nil {
		s.enqueuer.Enqueue(workID)
	}
	return result, err
}

func (s *SubmissionService) createSubmissionTx(ctx context.Context, tx pgx.Tx, sub store.Submission, rev store.ProblemRevision, payload AnswerPayload, priority string) (CreateSubmissionResult, uuid.UUID, error) {
	var result CreateSubmissionResult
	pluginRec, manifest, err := decodeStoredPlugin(s.pluginSvc.plugins.GetForSubmissionTx(ctx, tx, rev.PluginID, rev.PluginVersion))
	if err != nil {
		return result, uuid.Nil, err
	}
	if !pluginRec.Enabled {
		return result, uuid.Nil, fmt.Errorf("%w: plugin %s@%s is disabled", ErrPluginDisabled, rev.PluginID, rev.PluginVersion)
	}
	if err := requireActivatedExecutionMode(pluginRec.ExecutionMode); err != nil {
		return result, uuid.Nil, err
	}
	canonical, attachments, err := ValidateAndCanonicalizeAnswerPayload(manifest, payload)
	if err != nil {
		return result, uuid.Nil, err
	}
	now := sub.CreatedAt
	sub.ID = uuidv7.NewAt(now)
	sub.AnswerPayloadJSON = canonical
	sub.EffectiveStatus = gradereport.StatusPending
	if err := s.submissions.CreateTx(ctx, tx, sub); err != nil {
		return result, uuid.Nil, err
	}
	ev, workID, err := s.createEvaluationTx(ctx, tx, store.Evaluation{
		SubmissionID: sub.ID, TriggerKind: store.EvalTriggerInitial, CreatedAt: now,
	}, pluginRec.ExecutionMode, priority)
	if err != nil {
		return result, uuid.Nil, err
	}
	if err := s.submissions.SetActiveEvaluationTx(ctx, tx, sub.ID, ev.ID); err != nil {
		return result, uuid.Nil, err
	}
	if err := s.referenceAttachmentsTx(ctx, tx, sub, attachments); err != nil {
		return result, uuid.Nil, err
	}
	sub.ActiveEvaluationID = &ev.ID
	sub.NextEvalSeq = ev.EvalSeq
	return CreateSubmissionResult{Submission: toSubmissionView(sub), Evaluation: toEvaluationView(ev, nil, nil)}, workID, nil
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

func (s *SubmissionService) referenceAttachmentsTx(ctx context.Context, tx pgx.Tx, sub store.Submission, attachments []AnswerAttachment) error {
	remaining := s.maxAttachmentBytes
	for _, att := range attachments {
		if att.SizeBytes > remaining {
			return fmt.Errorf("%w: submission attachments exceed the total size limit", ErrInvalidInput)
		}
		remaining -= att.SizeBytes
	}
	// Lock distinct digests in deterministic order across concurrent submissions.
	digests := make(map[string]int64, len(attachments))
	keys := make([]string, 0, len(attachments))
	for _, att := range attachments {
		if size, exists := digests[att.SHA256]; exists {
			if size != att.SizeBytes {
				return fmt.Errorf("%w: conflicting attachment sizes", ErrInvalidInput)
			}
			continue
		}
		keys = append(keys, att.SHA256)
		digests[att.SHA256] = att.SizeBytes
	}
	sort.Strings(keys)
	userID := sub.UserID.String()
	for _, digest := range keys {
		obj, err := s.blobs.LockObjectForUpdateTx(ctx, tx, digest)
		if errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("%w: attachment is not a live upload by this user", ErrInvalidInput)
		}
		if err != nil {
			return err
		}
		if obj.Status == store.BlobStatusDeleting {
			return blobstore.ErrBlobDeleting
		}
		owned, err := s.blobs.HasLiveUpload(ctx, tx, userID, digest, sub.CreatedAt)
		if err != nil {
			return err
		}
		if !owned || obj.SizeBytes != digests[digest] {
			return fmt.Errorf("%w: attachment is not a live upload of the declared size by this user", ErrInvalidInput)
		}
		if err := s.blobs.InsertReferenceTx(ctx, tx, store.BlobReference{
			ID: uuidv7.NewAt(sub.CreatedAt), BlobSHA256: digest, OwnerType: store.BlobOwnerSubmissionAttachment,
			OwnerID: sub.ID.String(), Visibility: store.BlobVisibilityPublic, CreatedAt: sub.CreatedAt,
		}); err != nil {
			return err
		}
	}
	return nil
}

// GetSubmission returns a single Submission if actor is authorized (owner, Admin, free-practice Problem Maintainer,
// or Assessment staff via Ticket 08 hook; other Students get 403 FORBIDDEN).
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
	view := toSubmissionView(sub)
	visibility, err := s.visibilityFor(ctx, role, sub)
	if err != nil {
		return SubmissionView{}, err
	}
	if visibility.Level == rbac.VisibilityNone {
		view.EffectiveVerdict = nil
		view.EffectiveNormalizedScore = nil
		view.EffectivePoints = nil
		view.HasReviewRecord = false
		view.LateWaived = false
	}
	return view, nil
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
		out = append(out, redactEvaluationView(toEvaluationView(ev, nil, nil), visibility, ev.LatestReviewID != nil))
	}
	return out, nil
}

func (s *SubmissionService) visibilityFor(ctx context.Context, role rbac.SubmissionRole, sub store.Submission) (rbac.VisibilityPolicy, error) {
	if role != rbac.SubmissionRoleOwnerStudent || sub.AssessmentID == nil {
		return rbac.FullVisibility(), nil
	}
	if s.assessmentVisibility == nil {
		return rbac.HiddenVisibility(), nil
	}
	return s.assessmentVisibility.submissionVisibility(ctx, role, sub)
}

func redactEvaluationView(ev EvaluationView, v rbac.VisibilityPolicy, reviewed bool) EvaluationView {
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

	var report *gradereport.GradeReport
	if visibility.AllowsReportLoad() {
		report, err = s.loadGradeReport(ctx, ev.ID)
		if err != nil {
			return EvaluationView{}, err
		}

		// Apply overlays before visibility so derived review feedback receives the same filtering.
		if report != nil {
			if err := s.applyReviewReport(ctx, ev, sub, report); err != nil {
				return EvaluationView{}, err
			}
		}
		report = visibility.RedactGradeReport(role, report)
	}

	// Load and 3-tier redact DiagnosticSummary when Evaluation failed.
	var diagView any
	if ev.Status == gradereport.StatusFailed && visibility.AllowsDiagnosticLoad() {
		diagView = s.loadRedactedDiagnosticSummary(ctx, role, ev.ID)
	}

	view := redactEvaluationView(toEvaluationView(ev, report, diagView), visibility, ev.LatestReviewID != nil)
	if (ev.Status == gradereport.StatusPending || ev.Status == gradereport.StatusRunning) && s.execution.canceler != nil {
		view.LiveProgress = visibility.RedactLiveProgress(role, s.execution.canceler.LiveProgress(ev.ID))
	}
	return view, nil
}

// CanDownloadSubmissionArtifact verifies submission access and the same visibility policy as report reads.
func (s *SubmissionService) CanDownloadSubmissionArtifact(ctx context.Context, principal *auth.Principal, submissionID, sha256 string) (bool, error) {
	if !principal.AllowsScope(rbac.ScopeSubmissionsRead) {
		return false, nil
	}
	subUUID, err := uuid.Parse(submissionID)
	if err != nil {
		return false, nil
	}

	sub, err := s.submissions.GetByID(ctx, subUUID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return false, nil
		}
		return false, err
	}

	role, err := s.authorizeSubmissionRead(ctx, principal, sub)
	if err != nil {
		return false, err
	}
	if !role.CanReadSubmission() {
		return false, nil
	}
	visibility, err := s.visibilityFor(ctx, role, sub)
	if err != nil {
		return false, err
	}

	if !visibility.AllowsSubmissionArtifactDownload(role) {
		return false, nil
	}
	return s.blobs.HasVisibleSubmissionArtifact(ctx, sub.ID, sha256, s.clk.Now(), role.IsStaffViewer(), visibility.AfterClose)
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

	attachments := make([]AnswerAttachment, 0, len(payload.Attachments))
	for i, att := range payload.Attachments {
		name := strings.TrimSpace(att.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("%w: answer_payload.attachments[%d].name is required", ErrInvalidInput, i)
		}
		normSHA, err := blobstore.NormalizeSHA256(att.SHA256)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: answer_payload.attachments[%d].sha256: %v", ErrInvalidInput, i, err)
		}
		if att.SizeBytes < 0 {
			return nil, nil, fmt.Errorf("%w: answer_payload.attachments[%d].size_bytes must be non-negative", ErrInvalidInput, i)
		}
		att.Name = name
		att.SHA256 = normSHA
		attachments = append(attachments, att)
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

func (s *SubmissionService) authorizeSubmissionRead(ctx context.Context, actor *auth.Principal, sub store.Submission) (rbac.SubmissionRole, error) {
	if actor == nil {
		return rbac.SubmissionRoleNone, nil
	}
	if actor.User.GlobalRole == rbac.RoleAdmin {
		return rbac.SubmissionRoleAdmin, nil
	}
	if sub.AssessmentID != nil {
		s.mu.RLock()
		authz := s.assessmentAuthz
		s.mu.RUnlock()
		if authz != nil {
			return authz.AuthorizeSubmission(ctx, actor, sub)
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
