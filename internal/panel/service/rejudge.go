package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

type RejudgeInput struct {
	ForceOverrideReviewed bool   `json:"force_override_reviewed"`
	Reason                string `json:"reason"`
	MemberID              string `json:"member_id,omitempty"`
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
	if !role.CanManageEvaluation() {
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
// For Problem Group submissions, passing member_id rejudges only that single member without
// re-running other members; omitting member_id rejudges the full group.
func (s *SubmissionService) Rejudge(ctx context.Context, actor *auth.Principal, id uuid.UUID, in RejudgeInput, ip string) (EvaluationView, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsWrite) {
		return EvaluationView{}, ErrForbidden
	}
	var ev store.Evaluation
	var workIDs []uuid.UUID
	var notifyParentID uuid.UUID
	memberID := strings.TrimSpace(in.MemberID)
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
		now := s.clk.Now().UTC()
		metadata := rejudgeAuditMetadata(in.ForceOverrideReviewed, reason)
		metadata["submission_id"] = id

		if target.ProblemKind == store.ProblemKindGroup {
			if memberID != "" {
				var pID uuid.UUID
				pID, ev, workIDs, err = s.rejudgeGroupMemberTx(ctx, tx, target, memberID, in.ForceOverrideReviewed, reason, now)
				if err != nil {
					return err
				}
				notifyParentID = pID
				metadata["parent_evaluation_id"] = pID
				metadata["member_id"] = memberID
			} else {
				if target.HasReviewRecord && !in.ForceOverrideReviewed {
					return ErrConflict
				}
				ev, workIDs, err = s.rejudgeGroupFullTx(ctx, tx, target.ID, target.ProblemRevisionID, store.EvalTriggerSingleRejudge, in.ForceOverrideReviewed, nil, reason, store.WorkUnitPrioritySingleRejudge, now)
				if err != nil {
					return err
				}
			}
		} else {
			if memberID != "" {
				return fmt.Errorf("%w: member_id is only supported for Problem Group submissions", ErrInvalidInput)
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
			var workID uuid.UUID
			ev, workID, err = s.createEvaluationTx(ctx, tx, store.Evaluation{
				SubmissionID: target.ID, TriggerKind: store.EvalTriggerSingleRejudge,
				ForceOverrideReviewed: in.ForceOverrideReviewed, RejudgeReason: reason, CreatedAt: now,
			}, target.ExecutionMode, store.WorkUnitPrioritySingleRejudge)
			if err != nil {
				return err
			}
			workIDs = []uuid.UUID{workID}
		}

		actorID, actorType := auth.ActorFromPrincipal(actor)
		return s.execution.audit.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID, ActorType: actorType, Action: auth.AuditActionEvaluationRejudgeRequested,
			TargetType: "evaluation", TargetID: ev.ID.String(), IPAddress: ip,
			Metadata: metadata,
		})
	})
	if err != nil {
		return EvaluationView{}, err
	}
	if s.enqueuer != nil {
		for _, workID := range workIDs {
			s.enqueuer.Enqueue(workID)
		}
	}
	if notifyParentID != uuid.Nil && s.events != nil {
		s.events.Publish(auth.EvaluationEventTopic(notifyParentID), []byte("state"))
	}
	return toEvaluationView(ev, nil, nil), nil
}
