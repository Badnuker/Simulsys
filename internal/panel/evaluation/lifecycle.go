package evaluation

import (
	"context"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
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

	mu         sync.Mutex
	blobs      *blobstore.Service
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

// SetBlobService attaches or updates the BlobStore used to stamp 24h intermediate artifact TTLs.
func (l *Lifecycle) SetBlobService(blobs *blobstore.Service) {
	l.mu.Lock()
	l.blobs = blobs
	l.mu.Unlock()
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

// MarkRunningTx transitions a Pending Evaluation (and its active Submission projection) to Running.
func (l *Lifecycle) MarkRunningTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, now time.Time) error {
	if eval.Status == gradereport.StatusPending {
		if err := l.evaluations.MarkRunningTx(ctx, tx, eval.ID, now); err != nil {
			return err
		}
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

// CancelTx cancels an open or AwaitingReview Evaluation, stamps 24h intermediate artifact expiry,
// cancels all open Work Units for the Evaluation, and projects the canceled status if active.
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
	eval.Status, eval.Verdict, eval.Summary = gradereport.StatusCanceled, nil, ""
	eval.AutoNormalizedScore, eval.EffectiveNormalizedScore = nil, nil
	eval.UpdatedAt, eval.FinishedAt = now, &now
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
	l.mu.Lock()
	blobs := l.blobs
	l.mu.Unlock()
	if blobs == nil {
		return nil
	}
	expiresAt := now.UTC().Add(blobstore.DefaultIntermediateArtifactTTL)
	_, err := blobs.Store().SetIntermediateArtifactExpiryTx(ctx, tx, evalID.String(), expiresAt)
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
