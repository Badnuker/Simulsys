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

	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/shared/uuidv7"
)

// MemberEvaluationView exposes a single frozen Problem Group Member's child Evaluation
// inside a parent Problem Group EvaluationView, subject to the same role and visibility redaction.
type MemberEvaluationView struct {
	MemberID                 string                          `json:"member_id"`
	Ordinal                  int                             `json:"ordinal"`
	Points                   float64                         `json:"points"`
	ChildProblemID           uuid.UUID                       `json:"child_problem_id"`
	ChildProblemRevisionID   uuid.UUID                       `json:"child_problem_revision_id"`
	Title                    string                          `json:"title"`
	PluginID                 string                          `json:"plugin_id"`
	PluginVersion            string                          `json:"plugin_version"`
	EvaluationID             uuid.UUID                       `json:"evaluation_id"`
	Status                   string                          `json:"status"`
	Verdict                  *string                         `json:"verdict"`
	AutoNormalizedScore      *float64                        `json:"auto_normalized_score"`
	EffectiveNormalizedScore *float64                        `json:"effective_normalized_score"`
	EarnedPoints             *float64                        `json:"earned_points,omitempty"`
	Summary                  string                          `json:"summary,omitempty"`
	Report                   *gradereport.GradeReport        `json:"report,omitempty"`
	LiveProgress             *stageddag.LiveProgressSnapshot `json:"live_progress,omitempty"`
	DiagnosticSummary        any                             `json:"diagnostic_summary,omitempty"`
	StartedAt                *time.Time                      `json:"started_at,omitempty"`
	FinishedAt               *time.Time                      `json:"finished_at,omitempty"`
	UpdatedAt                time.Time                       `json:"updated_at"`
}

type preparedGroupMember struct {
	member           store.ProblemGroupRevisionMember
	childRev         store.ProblemRevision
	executionMode    string
	answered         bool
	memberPayloadRaw []byte
}

// createGroupSubmissionTx validates a unified Problem Group Submission (content indexed by member_id),
// creates the top-level Submission and parent Evaluation, and fans out 100% plugin-agnostic child
// Evaluations + initial Work Units for each frozen Problem Group Member.
func (s *SubmissionService) createGroupSubmissionTx(
	ctx context.Context,
	tx pgx.Tx,
	sub store.Submission,
	rev store.ProblemRevision,
	payload AnswerPayload,
	priority string,
) (CreateSubmissionResult, []uuid.UUID, error) {
	var result CreateSubmissionResult

	members, err := s.problems.ListGroupRevisionMembersTx(ctx, tx, rev.ID)
	if err != nil {
		return result, nil, err
	}
	if len(members) == 0 {
		return result, nil, fmt.Errorf("%w: problem group revision has no frozen members", ErrInvalidInput)
	}

	sv := strings.TrimSpace(payload.SchemaVersion)
	if sv == "" {
		return result, nil, fmt.Errorf("%w: answer_payload.schema_version is required", ErrInvalidInput)
	}
	trimmedContent := bytes.TrimSpace(payload.Content)
	if len(trimmedContent) == 0 || bytes.Equal(trimmedContent, []byte("null")) {
		return result, nil, fmt.Errorf("%w: answer_payload.content is required", ErrInvalidInput)
	}

	var rawMemberMap map[string]json.RawMessage
	if err := json.Unmarshal(trimmedContent, &rawMemberMap); err != nil || rawMemberMap == nil {
		return result, nil, fmt.Errorf("%w: problem group answer_payload.content must be a JSON object keyed by member_id", ErrInvalidInput)
	}

	validMemberIDs := make(map[string]struct{}, len(members))
	for _, m := range members {
		validMemberIDs[m.MemberID] = struct{}{}
	}
	for k := range rawMemberMap {
		if _, ok := validMemberIDs[k]; !ok {
			return result, nil, fmt.Errorf("%w: unknown problem group member_id %q", ErrInvalidInput, k)
		}
	}

	canonicalAttachments, err := validateAnswerAttachments(payload.Attachments)
	if err != nil {
		return result, nil, err
	}

	prepared := make([]preparedGroupMember, 0, len(members))
	canonicalContentMap := make(map[string]json.RawMessage, len(members))
	for _, m := range members {
		childRev, err := s.problems.GetRevisionTx(ctx, tx, m.ChildProblemRevisionID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return result, nil, ErrNotFound
			}
			return result, nil, err
		}
		pluginRec, manifest, err := decodeStoredPlugin(s.pluginSvc.plugins.GetForSubmissionTx(ctx, tx, childRev.PluginID, childRev.PluginVersion))
		if err != nil {
			return result, nil, err
		}
		if !pluginRec.Enabled {
			return result, nil, fmt.Errorf("%w: plugin %s@%s is disabled", ErrPluginDisabled, childRev.PluginID, childRev.PluginVersion)
		}
		if err := requireActivatedExecutionMode(pluginRec.ExecutionMode); err != nil {
			return result, nil, err
		}

		rawAns, exists := rawMemberMap[m.MemberID]
		trimmedAns := bytes.TrimSpace(rawAns)
		if !exists || len(trimmedAns) == 0 || bytes.Equal(trimmedAns, []byte("null")) {
			prepared = append(prepared, preparedGroupMember{
				member:        m,
				childRev:      childRev,
				executionMode: pluginRec.ExecutionMode,
				answered:      false,
			})
			continue
		}

		memberCanonical, _, err := ValidateAndCanonicalizeAnswerPayload(manifest, AnswerPayload{
			SchemaVersion: sv,
			Content:       trimmedAns,
			Attachments:   canonicalAttachments,
		})
		if err != nil {
			return result, nil, fmt.Errorf("%w: member %s: %v", ErrInvalidInput, m.MemberID, err)
		}
		canonicalContentMap[m.MemberID] = trimmedAns
		prepared = append(prepared, preparedGroupMember{
			member:           m,
			childRev:         childRev,
			executionMode:    pluginRec.ExecutionMode,
			answered:         true,
			memberPayloadRaw: memberCanonical,
		})
	}

	canonicalContentBytes, err := json.Marshal(canonicalContentMap)
	if err != nil {
		return result, nil, fmt.Errorf("marshal canonical group answer content: %w", err)
	}
	canonicalEnvelope, err := json.Marshal(AnswerPayload{
		SchemaVersion: sv,
		Content:       json.RawMessage(canonicalContentBytes),
		Attachments:   canonicalAttachments,
	})
	if err != nil {
		return result, nil, fmt.Errorf("marshal canonical group answer_payload: %w", err)
	}

	now := sub.CreatedAt
	sub.ID = uuidv7.NewAt(now)
	sub.AnswerPayloadJSON = canonicalEnvelope
	sub.EffectiveStatus = gradereport.StatusPending
	if err := s.submissions.CreateTx(ctx, tx, sub); err != nil {
		return result, nil, err
	}

	seq, err := s.submissions.AllocateNextEvalSeqTx(ctx, tx, sub.ID)
	if err != nil {
		return result, nil, err
	}
	parentEval := store.Evaluation{
		ID:           uuidv7.NewAt(now),
		SubmissionID: sub.ID,
		EvalSeq:      seq,
		TriggerKind:  store.EvalTriggerInitial,
		Status:       gradereport.StatusPending,
		CreatedAt:    now,
		UpdatedAt:    now,
	}
	if err := s.evaluations.CreateTx(ctx, tx, parentEval); err != nil {
		return result, nil, err
	}
	if err := s.submissions.SetActiveEvaluationTx(ctx, tx, sub.ID, parentEval.ID); err != nil {
		return result, nil, err
	}
	if err := s.referenceAttachmentsTx(ctx, tx, sub, canonicalAttachments); err != nil {
		return result, nil, err
	}
	sub.ActiveEvaluationID = &parentEval.ID
	sub.NextEvalSeq = parentEval.EvalSeq

	workIDs := make([]uuid.UUID, 0, len(prepared))
	hasUnanswered := false
	for _, item := range prepared {
		memberID := item.member.MemberID
		childRevID := item.member.ChildProblemRevisionID
		pts := item.member.Points
		childID := uuidv7.NewAt(now)

		if !item.answered {
			hasUnanswered = true
			zero := 0.0
			verdict := gradereport.VerdictWrongAnswer
			childEval := store.Evaluation{
				ID:                       childID,
				SubmissionID:             sub.ID,
				ParentEvaluationID:       &parentEval.ID,
				GroupMemberID:            &memberID,
				ProblemRevisionID:        &childRevID,
				MemberPoints:             &pts,
				EvalSeq:                  1,
				TriggerKind:              store.EvalTriggerInitial,
				Status:                   gradereport.StatusCompleted,
				Verdict:                  &verdict,
				AutoNormalizedScore:      &zero,
				EffectiveNormalizedScore: &zero,
				Summary:                  "Unanswered",
				StartedAt:                &now,
				FinishedAt:               &now,
				CreatedAt:                now,
				UpdatedAt:                now,
			}
			if err := s.evaluations.CreateTx(ctx, tx, childEval); err != nil {
				return result, nil, err
			}
			rawScore := 0.0
			rawMax := pts
			repJSON, err := json.Marshal(gradereport.GradeReport{
				Verdict:         &verdict,
				NormalizedScore: &zero,
				RawScore:        &rawScore,
				RawMaxScore:     &rawMax,
				Summary:         "Unanswered",
			})
			if err != nil {
				return result, nil, err
			}
			if err := s.evaluations.InsertReportOnceTx(ctx, tx, store.EvaluationReport{
				EvaluationID: childID,
				ReportJSON:   repJSON,
				CreatedAt:    now,
			}); err != nil {
				return result, nil, err
			}
			continue
		}

		childEval := store.Evaluation{
			ID:                      childID,
			SubmissionID:            sub.ID,
			ParentEvaluationID:      &parentEval.ID,
			GroupMemberID:           &memberID,
			ProblemRevisionID:       &childRevID,
			MemberPoints:            &pts,
			MemberAnswerPayloadJSON: item.memberPayloadRaw,
			EvalSeq:                 1,
			TriggerKind:             store.EvalTriggerInitial,
			Status:                  gradereport.StatusPending,
			CreatedAt:               now,
			UpdatedAt:               now,
		}
		if err := s.evaluations.CreateTx(ctx, tx, childEval); err != nil {
			return result, nil, err
		}

		workID := uuidv7.NewAt(now)
		stageID, unitID, kind := "single_shot", "single_shot", store.WorkUnitKindSingleShot
		if item.executionMode == store.ExecutionModeStagedDAG {
			stageID, unitID, kind = stageddag.PlanStageID, stageddag.PlanUnitID, store.WorkUnitKindPlan
		}
		if err := s.workUnits.CreateTx(ctx, tx, store.WorkUnit{
			ID:              workID,
			EvaluationID:    childID,
			StageID:         stageID,
			UnitID:          unitID,
			Kind:            kind,
			ExecutionClass:  store.ExecutionClassLightweight,
			Priority:        priority,
			Status:          store.WorkUnitStatusQueued,
			MaxAttempts:     3,
			UnitPayloadJSON: []byte(`{}`),
			CreatedAt:       now,
			UpdatedAt:       now,
		}); err != nil {
			return result, nil, err
		}
		workIDs = append(workIDs, workID)
	}

	if hasUnanswered && s.execution.lifecycle != nil {
		recomputed, err := s.execution.lifecycle.RecomputeGroupParentTx(ctx, tx, sub, parentEval.ID, now)
		if err != nil {
			return result, nil, err
		}
		parentEval = recomputed
		sub.EffectiveStatus = parentEval.Status
		sub.EffectiveVerdict = parentEval.Verdict
		sub.EffectiveNormalizedScore = parentEval.EffectiveNormalizedScore
	}

	return CreateSubmissionResult{
		Submission: toSubmissionView(sub),
		Evaluation: toEvaluationView(parentEval, nil, nil),
	}, workIDs, nil
}

func (s *SubmissionService) loadGroupMemberEvaluations(
	ctx context.Context,
	role rbac.SubmissionRole,
	sub store.Submission,
	parentEval store.Evaluation,
	visibility rbac.VisibilityPolicy,
) ([]MemberEvaluationView, error) {
	if parentEval.ParentEvaluationID != nil {
		return nil, nil
	}
	children, err := s.evaluations.ListChildrenByParent(ctx, parentEval.ID)
	if err != nil {
		return nil, err
	}
	if len(children) == 0 {
		return nil, nil
	}

	childByMember := make(map[string]store.Evaluation, len(children))
	for _, c := range children {
		if c.GroupMemberID != nil {
			childByMember[*c.GroupMemberID] = c
		}
	}

	frozenMembers, err := s.problems.ListGroupRevisionMembers(ctx, sub.ProblemRevisionID)
	if err != nil {
		return nil, err
	}

	out := make([]MemberEvaluationView, 0, len(frozenMembers))
	for _, m := range frozenMembers {
		child, ok := childByMember[m.MemberID]
		if !ok {
			continue
		}
		childRev, err := s.problems.GetRevision(ctx, m.ChildProblemRevisionID)
		if err != nil {
			return nil, err
		}

		var childReport *gradereport.GradeReport
		if visibility.AllowsReportLoad() {
			childReport, err = s.loadGradeReport(ctx, child.ID)
			if err != nil {
				return nil, err
			}
			if childReport != nil {
				if err := s.applyReviewReport(ctx, child, sub, childReport); err != nil {
					return nil, err
				}
			}
			childReport = visibility.RedactGradeReport(role, childReport)
			if childReport != nil {
				if err := s.applyObjectiveFeedbackVisibilityForRevision(ctx, role, sub, m.ChildProblemRevisionID, visibility, childReport); err != nil {
					return nil, err
				}
			}
		}

		var diagView any
		if child.Status == gradereport.StatusFailed && visibility.AllowsDiagnosticLoad() {
			diagView = s.loadRedactedDiagnosticSummary(ctx, role, child.ID)
		}

		summary := child.Summary
		if child.Status == gradereport.StatusFailed {
			summary = failedEvaluationMessage
		}
		redacted := visibility.RedactEvaluationFields(rbac.EvaluationSummaryFields{
			Summary:                  summary,
			Verdict:                  child.Verdict,
			AutoNormalizedScore:      child.AutoNormalizedScore,
			EffectiveNormalizedScore: child.EffectiveNormalizedScore,
			DiagnosticSummary:        diagView,
		}, child.LatestReviewID != nil)

		var earned *float64
		if redacted.EffectiveNormalizedScore != nil {
			v := (*redacted.EffectiveNormalizedScore) * m.Points
			earned = &v
		}

		var liveProg *stageddag.LiveProgressSnapshot
		if (child.Status == gradereport.StatusPending || child.Status == gradereport.StatusRunning) && s.execution.canceler != nil {
			liveProg = visibility.RedactLiveProgress(role, s.execution.canceler.LiveProgress(child.ID))
		}

		out = append(out, MemberEvaluationView{
			MemberID:                 m.MemberID,
			Ordinal:                  m.Ordinal,
			Points:                   m.Points,
			ChildProblemID:           m.ChildProblemID,
			ChildProblemRevisionID:   m.ChildProblemRevisionID,
			Title:                    childRev.Title,
			PluginID:                 childRev.PluginID,
			PluginVersion:            childRev.PluginVersion,
			EvaluationID:             child.ID,
			Status:                   child.Status,
			Verdict:                  redacted.Verdict,
			AutoNormalizedScore:      redacted.AutoNormalizedScore,
			EffectiveNormalizedScore: redacted.EffectiveNormalizedScore,
			EarnedPoints:             earned,
			Summary:                  redacted.Summary,
			Report:                   childReport,
			LiveProgress:             liveProg,
			DiagnosticSummary:        redacted.DiagnosticSummary,
			StartedAt:                child.StartedAt,
			FinishedAt:               child.FinishedAt,
			UpdatedAt:                child.UpdatedAt,
		})
	}
	return out, nil
}
