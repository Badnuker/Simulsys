package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/uuidv7"
)

const (
	rejudgeBatchPageSize = 50
	rejudgeWaveInterval  = 250 * time.Millisecond
)

type RejudgeBatchInput struct {
	RejudgeInput
	AssessmentID *uuid.UUID `json:"assessment_id"`
	ProblemID    *uuid.UUID `json:"problem_id"`
}

type RejudgeBatchView struct {
	store.RejudgeBatch
	Status string `json:"status"`
}

func rejudgeBatchView(b store.RejudgeBatch) RejudgeBatchView {
	status := gradereport.StatusPending
	if b.FinishedAt != nil {
		status = gradereport.StatusCompleted
	} else if b.Cursor != nil {
		status = gradereport.StatusRunning
	}
	return RejudgeBatchView{RejudgeBatch: b, Status: status}
}

func (s *SubmissionService) authorizeRejudgeBatch(ctx context.Context, tx pgx.Tx, actor *auth.Principal, b store.RejudgeBatch) error {
	var problemID uuid.UUID
	if b.ProblemID != nil {
		problemID = *b.ProblemID
	}
	return s.authorizeRejudge(ctx, tx, actor, b.AssessmentID, problemID)
}

// CreateRejudgeBatch records a request for all submissions in one Assessment or all
// free-practice submissions for one Problem. No Evaluation is created in the request transaction.
func (s *SubmissionService) CreateRejudgeBatch(ctx context.Context, actor *auth.Principal, in RejudgeBatchInput, ip string) (RejudgeBatchView, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsWrite) {
		return RejudgeBatchView{}, ErrForbidden
	}
	if (in.AssessmentID == nil) == (in.ProblemID == nil) {
		return RejudgeBatchView{}, fmt.Errorf("%w: specify exactly one of assessment_id and problem_id", ErrInvalidInput)
	}
	now := s.clk.Now().UTC()
	b := store.RejudgeBatch{
		ID: uuidv7.NewAt(now), AssessmentID: in.AssessmentID, ProblemID: in.ProblemID,
		ForceOverrideReviewed: in.ForceOverrideReviewed, CreatedAt: now,
	}
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.authorizeRejudgeBatch(ctx, tx, actor, b); err != nil {
			return err
		}
		var err error
		b.Reason, err = in.reason()
		if err != nil {
			return err
		}
		if err := s.rejudgeBatches.CreateTx(ctx, tx, b); err != nil {
			return err
		}
		actorID, actorType := auth.ActorFromPrincipal(actor)
		metadata := rejudgeAuditMetadata(b.ForceOverrideReviewed, b.Reason)
		if b.AssessmentID != nil {
			metadata["assessment_id"] = *b.AssessmentID
		} else {
			metadata["problem_id"] = *b.ProblemID
		}
		return s.execution.audit.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID, ActorType: actorType, Action: auth.AuditActionRejudgeBatchCreated,
			TargetType: "rejudge_batch", TargetID: b.ID.String(), IPAddress: ip, Metadata: metadata,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			err = ErrNotFound
		}
		return RejudgeBatchView{}, err
	}
	select {
	case s.rejudgeWake <- struct{}{}:
	default:
	}
	return rejudgeBatchView(b), nil
}

func (s *SubmissionService) GetRejudgeBatch(ctx context.Context, actor *auth.Principal, id uuid.UUID) (RejudgeBatchView, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return RejudgeBatchView{}, ErrForbidden
	}
	b, err := s.rejudgeBatches.Get(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return RejudgeBatchView{}, ErrNotFound
	}
	if err != nil {
		return RejudgeBatchView{}, err
	}
	if err := s.authorizeRejudgeBatch(ctx, nil, actor, b); err != nil {
		return RejudgeBatchView{}, err
	}
	return rejudgeBatchView(b), nil
}

// RunRejudgeBatches picks up persisted rejudge batches at startup and yields between pages to
// keep bulk work from continuously competing with interactive requests for database locks.
func (s *SubmissionService) RunRejudgeBatches(ctx context.Context, logger *slog.Logger) {
	timer := s.clk.NewTimer(rejudgeWaveInterval)
	timer.Stop()
	defer timer.Stop()
	for ctx.Err() == nil {
		found, more, err := s.buildRejudgeWave(ctx)
		switch {
		case err != nil || more:
			if err != nil && ctx.Err() == nil {
				logger.Error("build rejudge batch page", "err", err)
			}
			timer.Reset(rejudgeWaveInterval)
			select {
			case <-ctx.Done():
			case <-timer.C():
			}
		case !found:
			select {
			case <-ctx.Done():
			case <-s.rejudgeWake:
			}
		}
	}
}

func (s *SubmissionService) buildRejudgeWave(ctx context.Context) (found, more bool, err error) {
	var workIDs []uuid.UUID
	created := 0
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		b, err := s.rejudgeBatches.NextForUpdateTx(ctx, tx)
		if errors.Is(err, store.ErrNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		candidates, err := s.rejudgeBatches.PageForUpdateTx(ctx, tx, b, rejudgeBatchPageSize)
		if err != nil {
			return fmt.Errorf("read rejudge batch %s page: %w", b.ID, err)
		}
		now := s.clk.Now().UTC()
		reviewedSkipped := 0
		skippedCount := 0
		for i := range candidates {
			candidate := &candidates[i]
			b.Cursor = &candidate.ID
			if candidate.HasReviewRecord && !b.ForceOverrideReviewed {
				reviewedSkipped++
				skippedCount++
				continue
			}
			if candidate.ProblemKind == store.ProblemKindGroup {
				_, groupWorkIDs, err := s.rejudgeGroupFullTx(ctx, tx, candidate.ID, candidate.ProblemRevisionID,
					store.EvalTriggerBatchRejudge, b.ForceOverrideReviewed, &b.ID, b.Reason, store.WorkUnitPriorityBatchRejudge, now)
				if errors.Is(err, ErrPluginDisabled) || errors.Is(err, ErrInvalidInput) {
					skippedCount++
					continue
				}
				if err != nil {
					return fmt.Errorf("create group Evaluation in rejudge batch %s: %w", b.ID, err)
				}
				workIDs = append(workIDs, groupWorkIDs...)
				created++
				continue
			}
			if !candidate.PluginEnabled || requireActivatedExecutionMode(candidate.ExecutionMode) != nil {
				skippedCount++
				continue
			}
			_, workID, err := s.createEvaluationTx(ctx, tx, store.Evaluation{
				SubmissionID: candidate.ID, TriggerKind: store.EvalTriggerBatchRejudge,
				ForceOverrideReviewed: b.ForceOverrideReviewed, RejudgeBatchID: &b.ID, RejudgeReason: b.Reason, CreatedAt: now,
			}, candidate.ExecutionMode, store.WorkUnitPriorityBatchRejudge)
			if err != nil {
				return fmt.Errorf("create Evaluation in rejudge batch %s: %w", b.ID, err)
			}
			workIDs = append(workIDs, workID)
			created++
		}
		more = len(candidates) == rejudgeBatchPageSize && *b.Cursor != *b.UpperSubmissionID
		if !more {
			b.FinishedAt = &now
		}
		return s.rejudgeBatches.AdvanceTx(ctx, tx, b.ID, b.Cursor, created, reviewedSkipped, skippedCount, b.FinishedAt)
	})
	if err == nil && s.enqueuer != nil {
		for _, workID := range workIDs {
			s.enqueuer.Enqueue(workID)
		}
	}
	return found, more, err
}
