package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/store"
)

type RejudgeInput struct {
	ForceOverrideReviewed bool   `json:"force_override_reviewed"`
	Reason                string `json:"reason"`
}

func (in RejudgeInput) reason() (*string, error) {
	reason := strings.TrimSpace(in.Reason)
	if reason != "" {
		return &reason, nil
	}
	if in.ForceOverrideReviewed {
		return nil, fmt.Errorf("%w: a reason is required to override reviewed submissions", ErrInvalidInput)
	}
	return nil, nil
}

func (s *SubmissionService) authorizeRejudge(ctx context.Context, tx pgx.Tx, actor *auth.Principal, assessmentID *uuid.UUID, problemID uuid.UUID) error {
	role, err := s.evaluationStaff(ctx, tx, actor, assessmentID, problemID)
	if err != nil {
		return err
	}
	if role != SubmissionRoleAdmin && role != SubmissionRoleAssessmentStaff && role != SubmissionRoleMaintainer {
		return ErrForbidden
	}
	return nil
}

func rejudgeAuditMetadata(force bool, reason *string) map[string]any {
	metadata := map[string]any{"force_override_reviewed": force}
	if reason != nil {
		metadata["reason"] = *reason
	}
	return metadata
}

// Rejudge creates an independent Evaluation using the Submission's frozen Problem Revision.
func (s *SubmissionService) Rejudge(ctx context.Context, actor *auth.Principal, id uuid.UUID, in RejudgeInput, ip string) (EvaluationView, error) {
	if actor == nil || !hasSubmissionWriteScope(actor) {
		return EvaluationView{}, ErrForbidden
	}
	var ev store.Evaluation
	var workID uuid.UUID
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		target, err := s.submissions.RejudgeTargetForUpdateTx(ctx, tx, id)
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := s.authorizeRejudge(ctx, tx, actor, target.AssessmentID, target.ProblemID); err != nil {
			return err
		}
		reason, err := in.reason()
		if err != nil {
			return err
		}
		if target.HasReviewRecord && !in.ForceOverrideReviewed {
			return ErrConflict
		}
		if !target.PluginEnabled {
			return ErrPluginDisabled
		}
		if err := requireActivatedExecutionMode(target.ExecutionMode); err != nil {
			return err
		}
		ev, workID, err = s.createEvaluationTx(ctx, tx, store.Evaluation{
			SubmissionID: target.ID, TriggerKind: store.EvalTriggerSingleRejudge,
			ForceOverrideReviewed: in.ForceOverrideReviewed, RejudgeReason: reason, CreatedAt: s.clk.Now().UTC(),
		}, target.ExecutionMode, store.WorkUnitPrioritySingleRejudge)
		if err != nil {
			return err
		}
		actorID, actorType := auth.ActorFromPrincipal(actor)
		metadata := rejudgeAuditMetadata(in.ForceOverrideReviewed, reason)
		metadata["submission_id"] = id
		return s.execution.audit.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID, ActorType: actorType, Action: auth.AuditActionEvaluationRejudgeRequested,
			TargetType: "evaluation", TargetID: ev.ID.String(), IPAddress: ip,
			Metadata: metadata,
		})
	})
	if err != nil {
		return EvaluationView{}, err
	}
	s.enqueuer.Enqueue(workID)
	return toEvaluationView(ev, nil, nil), nil
}
