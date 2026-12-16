package scheduler

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/store"
)

// CancelEvaluation commits cancellation, projection, and fail-closed audit before notifying active
// leases. Serializing with dispatchMu prevents CancelWorkUnit from arriving before DispatchWorkUnit.
func (s *Scheduler) CancelEvaluation(ctx context.Context, evaluationID uuid.UUID, auditEntry auth.AuditEntry) (store.Evaluation, error) {
	if s.audit == nil {
		return store.Evaluation{}, errors.New("audit service is required to cancel evaluation")
	}

	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()

	meta, err := s.evaluations.GetByID(ctx, evaluationID)
	if err != nil {
		return store.Evaluation{}, err
	}
	now := s.clk.Now().UTC()
	var eval store.Evaluation
	var units []store.WorkUnit
	var revisionID uuid.UUID
	if err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		sub, locked, err := s.lifecycle.LockTx(ctx, tx, meta.SubmissionID, meta.ID)
		if err != nil {
			return err
		}
		revisionID = effectiveRevisionID(sub, locked)
		eval, units, err = s.lifecycle.CancelTx(ctx, tx, sub, locked, now)
		if err != nil {
			return err
		}
		return s.audit.RecordTx(ctx, tx, auditEntry)
	}); err != nil {
		return store.Evaluation{}, err
	}

	s.liveProgress.Delete(evaluationID)
	s.publishEvaluationEvent(evaluationID, "terminal")
	if eval.ParentEvaluationID != nil {
		s.publishEvaluationEvent(*eval.ParentEvaluationID, "state")
	}
	s.applyCanceledUnitsPostCommit(units, "evaluation_canceled")
	if obs := s.metricsObserver(); obs != nil {
		obs.RecordEvaluation(s.resolvePluginIDForSubmission(ctx, revisionID), "Canceled", now.Sub(eval.CreatedAt))
	}
	s.Wake()
	return eval, nil
}
