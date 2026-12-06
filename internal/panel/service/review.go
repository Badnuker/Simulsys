package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/uuidv7"
)

type ReviewInput struct {
	Kind             string             `json:"kind"`
	NormalizedScore  *float64           `json:"normalized_score"`
	ScoreItemScores  []ReviewScoreInput `json:"score_item_scores"`
	Comment          string             `json:"comment"`
	InternalNote     string             `json:"internal_note"`
	WaiveLatePenalty bool               `json:"waive_late_penalty"`
}

type ReviewScoreInput struct {
	ScoreItemID string   `json:"score_item_id"`
	Score       *float64 `json:"score"`
	MaxScore    float64  `json:"max_score"`
	Comment     string   `json:"comment"`
}

// evaluationStaff resolves authority in the Submission's context, never through ownership
// of a Problem merely referenced by an Assessment.
func (s *SubmissionService) evaluationStaff(ctx context.Context, tx pgx.Tx, actor *auth.Principal, assessmentID *uuid.UUID, problemID uuid.UUID) (rbac.SubmissionRole, error) {
	if actor == nil {
		return rbac.SubmissionRoleNone, nil
	}
	if actor.User.GlobalRole == rbac.RoleAdmin {
		return rbac.SubmissionRoleAdmin, nil
	}
	if assessmentID != nil {
		role, err := s.assessmentVisibility.staffRole(ctx, tx, actor, *assessmentID)
		if err != nil {
			return rbac.SubmissionRoleNone, err
		}
		return rbac.ResolveSubmissionRole(rbac.SubmissionRoleInput{
			GlobalRole:          actor.User.GlobalRole,
			InAssessment:        true,
			AssessmentStaffRole: role,
		}), nil
	}
	var maintainer bool
	var err error
	if tx == nil {
		maintainer, err = s.problems.IsMaintainer(ctx, problemID, actor.User.ID)
	} else {
		maintainer, err = s.problems.IsMaintainerTx(ctx, tx, problemID, actor.User.ID)
	}
	if err != nil {
		return rbac.SubmissionRoleNone, err
	}
	return rbac.ResolveSubmissionRole(rbac.SubmissionRoleInput{
		GlobalRole:          actor.User.GlobalRole,
		InAssessment:        false,
		IsProblemMaintainer: maintainer,
	}), nil
}

func (s *SubmissionService) CreateReview(ctx context.Context, actor *auth.Principal, evaluationID uuid.UUID, input ReviewInput, ip string) (store.ReviewRecord, error) {
	if !actor.AllowsScope(rbac.ScopeReviewsWrite) {
		return store.ReviewRecord{}, ErrForbidden
	}
	meta, err := s.evaluations.GetByID(ctx, evaluationID)
	if errors.Is(err, store.ErrNotFound) {
		return store.ReviewRecord{}, ErrNotFound
	}
	if err != nil {
		return store.ReviewRecord{}, err
	}
	var rec store.ReviewRecord
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		// Share the Submission -> Evaluation lock order with cancellation and Rejudge so a
		// review on any historical Evaluation is also serialized with an active switch.
		sub, err := s.submissions.GetForUpdateTx(ctx, tx, meta.SubmissionID)
		if err != nil {
			return err
		}
		ev, err := s.evaluations.GetForUpdateTx(ctx, tx, evaluationID)
		if err != nil {
			return err
		}
		role, err := s.evaluationStaff(ctx, tx, actor, sub.AssessmentID, sub.ProblemID)
		if err != nil {
			return err
		}
		self := actor.User.ID == sub.UserID
		if !role.CanCreateReview(self, input.WaiveLatePenalty) {
			return ErrForbidden
		}
		switch input.Kind {
		case store.ReviewKindInitial:
			if ev.Status != gradereport.StatusAwaitingReview {
				return ErrConflict
			}
		case store.ReviewKindOverride:
			if ev.Status != gradereport.StatusCompleted {
				return ErrConflict
			}
		default:
			return fmt.Errorf("%w: unknown Review Record kind", ErrInvalidInput)
		}
		if input.NormalizedScore == nil || !scoreWithin(*input.NormalizedScore, 1) {
			return fmt.Errorf("%w: normalized_score must be in [0, 1]", ErrInvalidInput)
		}
		score := *input.NormalizedScore
		var detail []store.ReviewScoreItem
		if input.ScoreItemScores != nil {
			rev, err := s.problems.GetRevisionTx(ctx, tx, sub.ProblemRevisionID)
			if err != nil {
				return err
			}
			rubric, err := frozenRubric(rev.ProblemConfigJSON)
			if err != nil {
				return err
			}
			detail, err = validateReviewRubric(rubric, input.ScoreItemScores, score)
			if err != nil {
				return err
			}
		}
		now := s.clk.Now().UTC()
		rec = store.ReviewRecord{
			ID: uuidv7.NewAt(now), EvaluationID: ev.ID, ReviewSeq: ev.NextReviewSeq + 1, Kind: input.Kind,
			ReviewerID: actor.User.ID, NormalizedScore: score, ScoreItemScores: detail, Comment: input.Comment,
			InternalNote: input.InternalNote, WaiveLatePenalty: input.WaiveLatePenalty, SelfReview: self, CreatedAt: now,
		}
		if input.Kind == store.ReviewKindInitial {
			graded := gradereport.VerdictGraded
			ev.Status, ev.Verdict, ev.FinishedAt = gradereport.StatusCompleted, &graded, &now
			ev.Summary = "Human review completed."
		}
		ev.EffectiveNormalizedScore, ev.LatestReviewID, ev.NextReviewSeq, ev.UpdatedAt = &score, &rec.ID, rec.ReviewSeq, now
		if err := s.evaluations.AppendReviewTx(ctx, tx, rec, ev); err != nil {
			return err
		}
		active, err := s.submissions.ProjectReviewTx(ctx, tx, sub, ev)
		if err != nil {
			return err
		}
		if active && sub.AssessmentID != nil {
			if err := s.assessmentVisibility.OnEvaluationFinalizedTx(ctx, tx, sub, ev); err != nil {
				return err
			}
		}
		actorID, actorType := auth.ActorFromPrincipal(actor)
		return s.execution.audit.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID, ActorType: actorType, Action: auth.AuditActionReviewRecordCreated,
			TargetType: "review_record", TargetID: rec.ID.String(), IPAddress: ip,
			Metadata: map[string]any{"evaluation_id": ev.ID, "submission_id": sub.ID, "kind": rec.Kind,
				"review_seq": rec.ReviewSeq, "self_review": self, "waive_late_penalty": rec.WaiveLatePenalty},
		})
	})
	if err != nil {
		return store.ReviewRecord{}, err
	}
	return rec, nil
}

func (s *SubmissionService) ListReviews(ctx context.Context, actor *auth.Principal, evaluationID uuid.UUID) ([]store.ReviewRecord, error) {
	if !actor.AllowsAnyScope(rbac.ScopeSubmissionsRead, rbac.ScopeReviewsWrite) {
		return nil, ErrForbidden
	}
	ev, err := s.evaluations.GetByID(ctx, evaluationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	sub, err := s.submissions.GetByID(ctx, ev.SubmissionID)
	if err != nil {
		return nil, err
	}
	role, err := s.evaluationStaff(ctx, nil, actor, sub.AssessmentID, sub.ProblemID)
	if err != nil {
		return nil, err
	}
	if !role.CanListReviews(actor.User.ID == sub.UserID) {
		return nil, ErrForbidden
	}
	return s.evaluations.ListReviews(ctx, evaluationID)
}

type rubricItem struct {
	ID        string  `json:"id"`
	Label     string  `json:"label"`
	MaxPoints float64 `json:"max_points"`
}

func frozenRubric(config []byte) ([]rubricItem, error) {
	var envelope struct {
		Rubric json.RawMessage `json:"rubric"`
	}
	// Plugin configurations can be non-objects; those have no Rubric to validate.
	if len(config) == 0 || config[0] != '{' {
		return nil, nil
	}
	if err := json.Unmarshal(config, &envelope); err != nil {
		return nil, err
	}
	var rubric []rubricItem
	if len(envelope.Rubric) != 0 {
		if err := json.Unmarshal(envelope.Rubric, &rubric); err != nil {
			return nil, fmt.Errorf("%w: frozen Problem Revision does not define a Rubric", ErrInvalidInput)
		}
	}
	return rubric, nil
}

func scoreWithin(score, max float64) bool { return score >= 0 && score <= max }

func validateReviewRubric(rubric []rubricItem, given []ReviewScoreInput, normalized float64) ([]store.ReviewScoreItem, error) {
	if len(rubric) == 0 || len(given) != len(rubric) {
		return nil, fmt.Errorf("%w: score_item_scores must cover the frozen Rubric exactly", ErrInvalidInput)
	}
	byID := make(map[string]ReviewScoreInput, len(given))
	for _, item := range given {
		if _, dup := byID[item.ScoreItemID]; dup {
			return nil, fmt.Errorf("%w: duplicate score_item_id %q", ErrInvalidInput, item.ScoreItemID)
		}
		byID[item.ScoreItemID] = item
	}
	detail := make([]store.ReviewScoreItem, 0, len(rubric))
	var score, possible float64
	for _, frozen := range rubric {
		item, exists := byID[frozen.ID]
		if !exists || frozen.MaxPoints <= 0 || item.MaxScore != frozen.MaxPoints || item.Score == nil || !scoreWithin(*item.Score, frozen.MaxPoints) {
			return nil, fmt.Errorf("%w: invalid score or frozen max_score for Rubric item %q", ErrInvalidInput, frozen.ID)
		}
		delete(byID, frozen.ID)
		detail = append(detail, store.ReviewScoreItem{ScoreItemID: frozen.ID, Score: *item.Score, MaxScore: frozen.MaxPoints, Comment: item.Comment})
		score += *item.Score
		possible += frozen.MaxPoints
	}
	const tolerance = 1e-9
	if possible <= 0 || math.IsInf(possible, 0) || math.Abs(score/possible-normalized) > tolerance {
		return nil, fmt.Errorf("%w: normalized_score does not match the frozen Rubric total", ErrInvalidInput)
	}
	return detail, nil
}

func (s *SubmissionService) applyReviewReport(ctx context.Context, ev store.Evaluation, sub store.Submission, report *gradereport.GradeReport) error {
	report.Verdict, report.NormalizedScore = ev.Verdict, ev.EffectiveNormalizedScore
	if ev.LatestReviewID == nil {
		return nil
	}
	detail, override, err := s.evaluations.ReviewReportDetail(ctx, ev.ID, *ev.LatestReviewID)
	if err != nil {
		return err
	}
	if override {
		id := ev.LatestReviewID.String()
		report.ScoreOverriddenBy = &id
	}
	if len(detail) == 0 {
		return nil
	}

	byID := make(map[string]int, len(report.ScoreItems))
	for i, item := range report.ScoreItems {
		byID[item.ID] = i
	}
	var labels map[string]string
	graded := gradereport.VerdictGraded
	for _, item := range detail {
		i, exists := byID[item.ScoreItemID]
		if !exists {
			// A failed automatic preflight may have no Rubric draft. Use the frozen labels.
			if labels == nil {
				rev, err := s.problems.GetRevision(ctx, sub.ProblemRevisionID)
				if err != nil {
					return err
				}
				rubric, err := frozenRubric(rev.ProblemConfigJSON)
				if err != nil {
					return err
				}
				labels = make(map[string]string, len(rubric))
				for _, frozen := range rubric {
					labels[frozen.ID] = frozen.Label
				}
			}
			i = len(report.ScoreItems)
			report.ScoreItems = append(report.ScoreItems, gradereport.ScoreItemReport{ID: item.ScoreItemID, Label: labels[item.ScoreItemID], Visibility: gradereport.VisibilityHidden})
		}
		score := item.Score
		line := &report.ScoreItems[i]
		line.Score, line.MaxScore, line.Comment, line.Verdict = &score, item.MaxScore, item.Comment, &graded
	}
	return nil
}
