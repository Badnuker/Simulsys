package evaluation

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/manualgrading"
)

// GradebookProjector is invoked inside the exact same PostgreSQL transaction as Evaluation
// finalization, cancellation, or Review Record projection (strictly before WorkUnitAck).
type GradebookProjector interface {
	OnEvaluationFinalizedTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error
}

// GradebookProjectorFunc adapts a plain function to GradebookProjector.
type GradebookProjectorFunc func(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error

func (f GradebookProjectorFunc) OnEvaluationFinalizedTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error {
	return f(ctx, tx, sub, eval)
}

// ExecutionOpen reports whether an Evaluation status can still execute or commit Work Units.
func ExecutionOpen(status string) bool {
	return status == gradereport.StatusPending || status == gradereport.StatusRunning
}

// Lifecycle is the single transactional guardian of Panel Evaluation invariants:
// global Submission -> Evaluation row lock ordering, terminal transitions, 24h intermediate
// artifact TTL stamping, Rejudge active-evaluation activation, Review Record projection,
// and same-transaction GradebookProjector fan-out.
type Lifecycle struct {
	submissions *store.SubmissionStore
	evaluations *store.EvaluationStore
	workUnits   *store.WorkUnitStore
	blobs       *blobstore.Service

	mu         sync.Mutex
	projectors []GradebookProjector
}

// NewLifecycle constructs a Lifecycle backed by pool and optional blobstore Service.
func NewLifecycle(pool *pgxpool.Pool, blobs *blobstore.Service) *Lifecycle {
	return &Lifecycle{
		submissions: store.NewSubmissionStore(pool),
		evaluations: store.NewEvaluationStore(pool),
		workUnits:   store.NewWorkUnitStore(pool),
		blobs:       blobs,
	}
}

// AddGradebookProjector registers a same-transaction gradebook projection hook.
func (l *Lifecycle) AddGradebookProjector(p GradebookProjector) {
	if p == nil {
		return
	}
	l.mu.Lock()
	l.projectors = append(l.projectors, p)
	l.mu.Unlock()
}

// LockTx acquires row locks strictly in Submission -> Evaluation order to prevent cross-path deadlocks.
func (l *Lifecycle) LockTx(ctx context.Context, tx pgx.Tx, submissionID, evaluationID uuid.UUID) (store.Submission, store.Evaluation, error) {
	sub, err := l.submissions.GetForUpdateTx(ctx, tx, submissionID)
	if err != nil {
		return store.Submission{}, store.Evaluation{}, err
	}
	eval, err := l.evaluations.GetForUpdateTx(ctx, tx, evaluationID)
	return sub, eval, err
}

// MarkRunningTx transitions a Pending Evaluation (and its parent / active Submission projection) to Running.
func (l *Lifecycle) MarkRunningTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, now time.Time) error {
	if eval.Status == gradereport.StatusPending {
		if err := l.evaluations.MarkRunningTx(ctx, tx, eval.ID, now); err != nil {
			return err
		}
	}
	if eval.ParentEvaluationID != nil {
		parent, err := l.evaluations.GetForUpdateTx(ctx, tx, *eval.ParentEvaluationID)
		if err != nil {
			return err
		}
		if parent.Status == gradereport.StatusPending {
			if err := l.evaluations.MarkRunningTx(ctx, tx, parent.ID, now); err != nil {
				return err
			}
		}
		if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID == parent.ID && sub.EffectiveStatus == gradereport.StatusPending {
			if err := l.submissions.UpdateEffectiveProjectionTx(ctx, tx, sub.ID, gradereport.StatusRunning, nil, nil, nil); err != nil {
				return err
			}
		}
		return nil
	}
	if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID == eval.ID && sub.EffectiveStatus == gradereport.StatusPending {
		if err := l.submissions.UpdateEffectiveProjectionTx(ctx, tx, sub.ID, gradereport.StatusRunning, nil, nil, nil); err != nil {
			return err
		}
	}
	return nil
}

// FinalizeAutoTx commits an automatic terminal Evaluation outcome (Completed, AwaitingReview, or Failed),
// stamps 24h intermediate artifact expiry, activates eligible Rejudge evaluations, and projects scores.
// For Problem Group child Evaluations, it transactionally recomputes the parent Evaluation's aggregate
// status and weighted normalized score instead of overwriting the Submission directly with a single child.
func (l *Lifecycle) FinalizeAutoTx(
	ctx context.Context,
	tx pgx.Tx,
	sub store.Submission,
	eval store.Evaluation,
	status string,
	verdict *string,
	score *float64,
	summary string,
	now time.Time,
) error {
	if err := l.evaluations.CompleteAutoTx(ctx, tx, eval.ID, status, verdict, score, summary, now); err != nil {
		return err
	}
	if err := l.expireIntermediatesTx(ctx, tx, eval.ID, now); err != nil {
		return err
	}
	eval.Status, eval.Verdict, eval.Summary = status, verdict, summary
	eval.AutoNormalizedScore, eval.EffectiveNormalizedScore = score, score
	eval.UpdatedAt, eval.FinishedAt = now, &now

	if eval.ParentEvaluationID != nil {
		_, err := l.RecomputeGroupParentTx(ctx, tx, sub, *eval.ParentEvaluationID, now)
		return err
	}

	if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID != eval.ID &&
		(status == gradereport.StatusCompleted || status == gradereport.StatusAwaitingReview) &&
		(!sub.HasReviewRecord || eval.ForceOverrideReviewed) {
		switched, err := l.submissions.ActivateReadyRejudgeTx(ctx, tx, sub, eval)
		if err != nil {
			return err
		}
		if switched {
			sub.ActiveEvaluationID = &eval.ID
			sub.LateWaived = false
		}
	}
	return l.projectEffectiveTx(ctx, tx, sub, eval)
}

// RecomputeGroupParentTx transactionally recomputes a parent Problem Group Evaluation's status,
// verdict, and points-weighted normalized score from its latest child Evaluations, updating the
// parent row, Submission effective projection, and GradebookProjectors when active.
func (l *Lifecycle) RecomputeGroupParentTx(
	ctx context.Context,
	tx pgx.Tx,
	sub store.Submission,
	parentEvalID uuid.UUID,
	now time.Time,
) (store.Evaluation, error) {
	parent, err := l.evaluations.GetForUpdateTx(ctx, tx, parentEvalID)
	if err != nil {
		return store.Evaluation{}, err
	}
	children, err := l.evaluations.ListChildrenByParentTx(ctx, tx, parentEvalID)
	if err != nil {
		return store.Evaluation{}, err
	}
	if len(children) == 0 {
		return parent, nil
	}

	wasScored := parent.EffectiveNormalizedScore != nil
	agg := AggregateGroupChildren(children, now)
	if err := l.evaluations.UpdateGroupAggregateTx(
		ctx, tx, parent.ID,
		agg.Status, agg.Verdict, agg.AutoScore, agg.EffectiveScore, agg.Summary, agg.FinishedAt, now,
	); err != nil {
		return store.Evaluation{}, err
	}

	parent.Status = agg.Status
	parent.Verdict = agg.Verdict
	parent.AutoNormalizedScore = agg.AutoScore
	parent.EffectiveNormalizedScore = agg.EffectiveScore
	parent.Summary = agg.Summary
	parent.FinishedAt = agg.FinishedAt
	parent.UpdatedAt = now

	parentTerminalOrReview := parent.Status == gradereport.StatusCompleted ||
		parent.Status == gradereport.StatusAwaitingReview

	if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID != parent.ID &&
		parentTerminalOrReview && (!sub.HasReviewRecord || parent.ForceOverrideReviewed) {
		switched, err := l.submissions.ActivateReadyRejudgeTx(ctx, tx, sub, parent)
		if err != nil {
			return store.Evaluation{}, err
		}
		if switched {
			sub.ActiveEvaluationID = &parent.ID
			sub.LateWaived = false
		}
	}

	if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID == parent.ID {
		if err := l.submissions.UpdateEffectiveProjectionTx(
			ctx, tx, sub.ID, parent.Status, parent.Verdict, parent.EffectiveNormalizedScore, nil,
		); err != nil {
			return store.Evaluation{}, err
		}
		sub.EffectiveStatus = parent.Status
		sub.EffectiveVerdict = parent.Verdict
		sub.EffectiveNormalizedScore = parent.EffectiveNormalizedScore
		sub.EffectivePoints = nil
		// A single-member rejudge can reopen a previously scored parent.
		if wasScored || parentTerminalOrReview || parent.Status == gradereport.StatusFailed || parent.Status == gradereport.StatusCanceled {
			if err := l.runGradebookProjectorsTx(ctx, tx, sub, parent); err != nil {
				return store.Evaluation{}, err
			}
		}
	}
	return parent, nil
}

// PracticeReport identifies non-scoring practice by the frozen grading contract,
// including members completed locally without dispatching a work unit.
func PracticeReport(rev store.ProblemRevision) *gradereport.GradeReport {
	var cfg struct {
		Grading struct {
			Mode string `json:"mode"`
		} `json:"manual_grading"`
	}
	if json.Unmarshal(rev.ProblemConfigJSON, &cfg) != nil || (cfg.Grading.Mode != manualgrading.Holistic && cfg.Grading.Mode != manualgrading.Analytic) {
		return nil
	}
	verdict := gradereport.VerdictSelfCheck
	return &gradereport.GradeReport{Verdict: &verdict}
}

// GroupAggregateResult holds the pure deterministic aggregation of Problem Group child Evaluations.
type GroupAggregateResult struct {
	Status         string
	Verdict        *string
	AutoScore      *float64
	EffectiveScore *float64
	Summary        string
	FinishedAt     *time.Time
}

// AggregateGroupChildren computes the parent Problem Group Evaluation's status, verdict, and
// points-weighted normalized score from its latest child Evaluations.
func AggregateGroupChildren(children []store.Evaluation, now time.Time) GroupAggregateResult {
	var (
		totalPoints       float64
		weightedAuto      float64
		weightedEffective float64
		autoCount         int
		selfCheck         bool
		openCount         int
		awaitingCount     int
		failedCount       int
		canceledCount     int
		completedCount    int
	)

	for _, c := range children {
		pts := 1.0
		if c.MemberPoints != nil && *c.MemberPoints > 0 {
			pts = *c.MemberPoints
		}
		totalPoints += pts
		if c.AutoNormalizedScore != nil {
			weightedAuto += (*c.AutoNormalizedScore) * pts
			autoCount++
		}
		if c.EffectiveNormalizedScore != nil {
			weightedEffective += (*c.EffectiveNormalizedScore) * pts
		}
		switch c.Status {
		case gradereport.StatusPending, gradereport.StatusRunning:
			openCount++
		case gradereport.StatusAwaitingReview:
			awaitingCount++
		case gradereport.StatusFailed:
			failedCount++
		case gradereport.StatusCanceled:
			canceledCount++
		case gradereport.StatusCompleted:
			completedCount++
			if c.Verdict != nil && *c.Verdict == gradereport.VerdictSelfCheck {
				selfCheck = true
			}
		}
	}

	clampScore := func(v float64) float64 {
		if totalPoints <= 0 {
			return 0
		}
		norm := v / totalPoints
		if math.IsNaN(norm) || math.IsInf(norm, 0) || norm < 0 {
			return 0
		}
		if norm > 1 {
			return 1
		}
		return norm
	}

	total := len(children)
	done := completedCount + awaitingCount
	if openCount > 0 {
		return GroupAggregateResult{
			Status:     gradereport.StatusRunning,
			Verdict:    nil,
			Summary:    fmt.Sprintf("%d/%d members evaluated", done, total),
			FinishedAt: nil,
		}
	}
	if failedCount > 0 {
		verdict := gradereport.VerdictSystemError
		return GroupAggregateResult{
			Status:         gradereport.StatusFailed,
			Verdict:        &verdict,
			AutoScore:      nil,
			EffectiveScore: nil,
			Summary:        "One or more group members failed evaluation.",
			FinishedAt:     &now,
		}
	}
	if canceledCount > 0 {
		return GroupAggregateResult{
			Status:         gradereport.StatusCanceled,
			Verdict:        nil,
			AutoScore:      nil,
			EffectiveScore: nil,
			Summary:        "",
			FinishedAt:     &now,
		}
	}
	if awaitingCount > 0 {
		return GroupAggregateResult{
			Status:     gradereport.StatusAwaitingReview,
			Summary:    fmt.Sprintf("%d/%d members awaiting review", awaitingCount, total),
			FinishedAt: &now,
		}
	}

	// A normalized score always describes the entire group. Partial points
	// remain on the individual members, never scaled to the whole paper.
	if selfCheck {
		verdict := gradereport.VerdictSelfCheck
		return GroupAggregateResult{Status: gradereport.StatusCompleted, Verdict: &verdict, FinishedAt: &now}
	}
	finalScore := clampScore(weightedEffective)
	var autoScorePtr *float64
	if autoCount == total {
		v := clampScore(weightedAuto)
		autoScorePtr = &v
	}
	var verdict string
	switch {
	case finalScore >= 1.0-1e-9:
		verdict = gradereport.VerdictAccepted
	case finalScore > 1e-9:
		verdict = gradereport.VerdictPartial
	default:
		verdict = gradereport.VerdictWrongAnswer
	}
	return GroupAggregateResult{
		Status:         gradereport.StatusCompleted,
		Verdict:        &verdict,
		AutoScore:      autoScorePtr,
		EffectiveScore: &finalScore,
		Summary:        fmt.Sprintf("%d/%d members completed", completedCount, total),
		FinishedAt:     &now,
	}
}

// CancelTx cancels an open or AwaitingReview Evaluation, stamps 24h intermediate artifact expiry,
// cancels all open Work Units for the Evaluation (and any child Evaluations if it is a Problem Group),
// and projects the canceled status if active.
func (l *Lifecycle) CancelTx(
	ctx context.Context,
	tx pgx.Tx,
	sub store.Submission,
	eval store.Evaluation,
	now time.Time,
) (store.Evaluation, []store.WorkUnit, error) {
	if !ExecutionOpen(eval.Status) && eval.Status != gradereport.StatusAwaitingReview {
		return store.Evaluation{}, nil, store.ErrConflict
	}
	if err := l.evaluations.CancelTx(ctx, tx, eval.ID, now); err != nil {
		return store.Evaluation{}, nil, err
	}
	if err := l.expireIntermediatesTx(ctx, tx, eval.ID, now); err != nil {
		return store.Evaluation{}, nil, err
	}
	canceledUnits, err := l.workUnits.CancelOpenForEvaluationTx(ctx, tx, eval.ID, now)
	if err != nil {
		return store.Evaluation{}, nil, err
	}

	// If canceling a parent Problem Group Evaluation, cascade cancellation to all open children.
	if eval.ParentEvaluationID == nil {
		canceledChildren, err := l.evaluations.CancelChildrenByParentTx(ctx, tx, eval.ID, now)
		if err != nil {
			return store.Evaluation{}, nil, err
		}
		for _, child := range canceledChildren {
			if err := l.expireIntermediatesTx(ctx, tx, child.ID, now); err != nil {
				return store.Evaluation{}, nil, err
			}
			childUnits, err := l.workUnits.CancelOpenForEvaluationTx(ctx, tx, child.ID, now)
			if err != nil {
				return store.Evaluation{}, nil, err
			}
			canceledUnits = append(canceledUnits, childUnits...)
		}
	}

	eval.Status, eval.Verdict, eval.Summary = gradereport.StatusCanceled, nil, ""
	eval.AutoNormalizedScore, eval.EffectiveNormalizedScore = nil, nil
	eval.UpdatedAt, eval.FinishedAt = now, &now
	if eval.ParentEvaluationID != nil {
		if _, err := l.RecomputeGroupParentTx(ctx, tx, sub, *eval.ParentEvaluationID, now); err != nil {
			return store.Evaluation{}, nil, err
		}
		return eval, canceledUnits, nil
	}
	if err := l.projectEffectiveTx(ctx, tx, sub, eval); err != nil {
		return store.Evaluation{}, nil, err
	}
	return eval, canceledUnits, nil
}

// ApplyReviewTx appends an immutable Review Record, transitions AwaitingReview -> Completed on
// initial reviews, projects the reviewed score onto Submission, and notifies GradebookProjectors
// when the reviewed Evaluation is the Submission's active Evaluation.
func (l *Lifecycle) ApplyReviewTx(
	ctx context.Context,
	tx pgx.Tx,
	sub store.Submission,
	eval store.Evaluation,
	rec store.ReviewRecord,
	now time.Time,
) (store.Evaluation, error) {
	score := rec.NormalizedScore
	if rec.Kind == store.ReviewKindInitial {
		graded := gradereport.VerdictGraded
		eval.Status, eval.Verdict, eval.FinishedAt = gradereport.StatusCompleted, &graded, &now
		eval.Summary = "Human review completed."
	}
	eval.EffectiveNormalizedScore = &score
	eval.LatestReviewID = &rec.ID
	eval.NextReviewSeq = rec.ReviewSeq
	eval.UpdatedAt = now

	if err := l.evaluations.AppendReviewTx(ctx, tx, rec, eval); err != nil {
		return store.Evaluation{}, err
	}
	if eval.ParentEvaluationID != nil {
		lateWaived, err := l.submissions.ProjectGroupMemberReviewTx(ctx, tx, sub, *eval.ParentEvaluationID)
		if err != nil {
			return store.Evaluation{}, err
		}
		sub.HasReviewRecord = true
		sub.LateWaived = lateWaived
		if _, err := l.RecomputeGroupParentTx(ctx, tx, sub, *eval.ParentEvaluationID, now); err != nil {
			return store.Evaluation{}, err
		}
		return eval, nil
	}
	active, err := l.submissions.ProjectReviewTx(ctx, tx, sub, eval)
	if err != nil {
		return store.Evaluation{}, err
	}
	if active {
		if err := l.runGradebookProjectorsTx(ctx, tx, sub, eval); err != nil {
			return store.Evaluation{}, err
		}
	}
	return eval, nil
}

func (l *Lifecycle) expireIntermediatesTx(ctx context.Context, tx pgx.Tx, evalID uuid.UUID, now time.Time) error {
	if l.blobs == nil {
		return nil
	}
	_, err := l.blobs.ExpireEvaluationIntermediatesTx(ctx, tx, evalID, now)
	return err
}

func (l *Lifecycle) projectEffectiveTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error {
	if sub.ActiveEvaluationID == nil || *sub.ActiveEvaluationID != eval.ID {
		return nil
	}
	if err := l.submissions.UpdateEffectiveProjectionTx(ctx, tx, sub.ID, eval.Status, eval.Verdict, eval.EffectiveNormalizedScore, nil); err != nil {
		return err
	}
	sub.EffectiveStatus, sub.EffectiveVerdict, sub.EffectiveNormalizedScore = eval.Status, eval.Verdict, eval.EffectiveNormalizedScore
	sub.EffectivePoints = nil
	return l.runGradebookProjectorsTx(ctx, tx, sub, eval)
}

func (l *Lifecycle) runGradebookProjectorsTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error {
	l.mu.Lock()
	projectors := append([]GradebookProjector(nil), l.projectors...)
	l.mu.Unlock()
	for _, proj := range projectors {
		if err := proj.OnEvaluationFinalizedTx(ctx, tx, sub, eval); err != nil {
			return err
		}
	}
	return nil
}
