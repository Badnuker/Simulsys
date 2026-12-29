package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/uuidv7"
	"simulsys/manualgrading"
)

type ReviewInput struct {
	MemberID          string             `json:"member_id,omitempty"`
	ExpectedReviewSeq *int               `json:"expected_review_seq,omitempty"`
	Kind              string             `json:"kind"`
	Score             *float64           `json:"score"`
	NormalizedScore   *float64           `json:"normalized_score"`
	ScoreItemScores   []ReviewScoreInput `json:"score_item_scores"`
	Comment           string             `json:"comment"`
	InternalNote      string             `json:"internal_note"`
	WaiveLatePenalty  bool               `json:"waive_late_penalty"`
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
		role, err := s.assessments.staffRole(ctx, tx, actor, *assessmentID)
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
	var targetEvalID uuid.UUID
	var parentEvalID *uuid.UUID
	memberID := strings.TrimSpace(input.MemberID)
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		// Share the Submission -> Evaluation lock order with scheduler transitions via evaluation.Lifecycle.
		// For Problem Group child evaluations, always lock Submission -> Parent Evaluation -> Child Evaluation.
		var sub store.Submission
		var ev store.Evaluation
		if meta.ParentEvaluationID != nil {
			var err error
			sub, _, err = s.execution.lifecycle.LockTx(ctx, tx, meta.SubmissionID, *meta.ParentEvaluationID)
			if err != nil {
				return err
			}
			ev, err = s.evaluations.GetLatestChildForUpdateTx(ctx, tx, *meta.ParentEvaluationID, *meta.GroupMemberID)
			if err != nil {
				return err
			}
			if memberID != "" && (ev.GroupMemberID == nil || *ev.GroupMemberID != memberID) {
				return fmt.Errorf("%w: member_id %q does not match target child evaluation", ErrInvalidInput, memberID)
			}
		} else {
			var err error
			sub, ev, err = s.execution.lifecycle.LockTx(ctx, tx, meta.SubmissionID, evaluationID)
			if err != nil {
				return err
			}
			subRev, err := s.problems.GetRevisionTx(ctx, tx, sub.ProblemRevisionID)
			if err != nil {
				return err
			}
			if subRev.ProblemKind == store.ProblemKindGroup {
				if memberID == "" {
					return fmt.Errorf("%w: member_id is required to review a Problem Group evaluation", ErrInvalidInput)
				}
				child, err := s.evaluations.GetLatestChildForUpdateTx(ctx, tx, ev.ID, memberID)
				if errors.Is(err, store.ErrNotFound) {
					return fmt.Errorf("%w: unknown problem group member_id %q", ErrInvalidInput, memberID)
				}
				if err != nil {
					return err
				}
				ev = child
			} else if memberID != "" {
				return fmt.Errorf("%w: member_id is only supported for Problem Group evaluations", ErrInvalidInput)
			}
		}

		role, err := s.evaluationStaff(ctx, tx, actor, sub.AssessmentID, sub.ProblemID)
		if err != nil {
			return err
		}
		self := actor.User.ID == sub.UserID
		if !role.CanCreateReview(self, input.WaiveLatePenalty) {
			return ErrForbidden
		}
		// An old tab must not append to a superseded run, even if the new
		// member evaluation happens to have the same review sequence.
		top := evaluationID
		if meta.ParentEvaluationID != nil {
			if ev.ID != evaluationID {
				return ErrConflict
			}
			top = *meta.ParentEvaluationID
		}
		if sub.ActiveEvaluationID == nil || top != *sub.ActiveEvaluationID {
			return ErrConflict
		}
		if ev.Verdict != nil && *ev.Verdict == gradereport.VerdictSelfCheck {
			return ErrConflict
		}
		if input.ExpectedReviewSeq != nil && *input.ExpectedReviewSeq != ev.NextReviewSeq {
			return ErrConflict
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
		rev, err := s.problems.GetRevisionTx(ctx, tx, reviewRevisionID(sub, ev))
		if err != nil {
			return err
		}
		rules, err := frozenGrading(rev.ProblemConfigJSON)
		if err != nil {
			return err
		}
		score, detail, err := reviewScore(rules, input)
		if err != nil {
			return err
		}
		now := s.clk.Now().UTC()
		rec = store.ReviewRecord{
			ID: uuidv7.NewAt(now), EvaluationID: ev.ID, GroupMemberID: ev.GroupMemberID,
			ReviewSeq: ev.NextReviewSeq + 1, Kind: input.Kind,
			ReviewerID: actor.User.ID, NormalizedScore: score, ScoreItemScores: detail, Comment: input.Comment,
			InternalNote: input.InternalNote, WaiveLatePenalty: input.WaiveLatePenalty, SelfReview: self, CreatedAt: now,
		}
		ev, err = s.execution.lifecycle.ApplyReviewTx(ctx, tx, sub, ev, rec, now)
		if err != nil {
			return err
		}
		targetEvalID = ev.ID
		parentEvalID = ev.ParentEvaluationID

		auditMeta := map[string]any{
			"evaluation_id":      ev.ID,
			"submission_id":      sub.ID,
			"kind":               rec.Kind,
			"review_seq":         rec.ReviewSeq,
			"self_review":        self,
			"waive_late_penalty": rec.WaiveLatePenalty,
		}
		if ev.ParentEvaluationID != nil {
			auditMeta["parent_evaluation_id"] = *ev.ParentEvaluationID
		}
		if ev.GroupMemberID != nil {
			auditMeta["member_id"] = *ev.GroupMemberID
		}
		actorID, actorType := auth.ActorFromPrincipal(actor)
		return s.execution.audit.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID, ActorType: actorType, Action: auth.AuditActionReviewRecordCreated,
			TargetType: "review_record", TargetID: rec.ID.String(), IPAddress: ip,
			Metadata: auditMeta,
		})
	})
	if err != nil {
		return store.ReviewRecord{}, err
	}
	if s.events != nil {
		if targetEvalID != uuid.Nil {
			s.events.Publish(auth.EvaluationEventTopic(targetEvalID), []byte("review"))
		}
		if parentEvalID != nil && *parentEvalID != targetEvalID {
			s.events.Publish(auth.EvaluationEventTopic(*parentEvalID), []byte("review"))
		}
	}
	return rec, nil
}

func (s *SubmissionService) ListReviews(ctx context.Context, actor *auth.Principal, evaluationID uuid.UUID, memberID string) ([]store.ReviewRecord, error) {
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
	trimmedMember := strings.TrimSpace(memberID)
	if ev.ParentEvaluationID == nil {
		subRev, err := s.problems.GetRevision(ctx, sub.ProblemRevisionID)
		if err != nil {
			return nil, err
		}
		if subRev.ProblemKind == store.ProblemKindGroup {
			return s.evaluations.ListReviewsByParent(ctx, evaluationID, trimmedMember)
		}
		if trimmedMember != "" {
			return nil, fmt.Errorf("%w: member_id is only supported for Problem Group evaluations", ErrInvalidInput)
		}
		return s.evaluations.ListReviews(ctx, evaluationID)
	}
	if trimmedMember != "" && (ev.GroupMemberID == nil || *ev.GroupMemberID != trimmedMember) {
		return nil, fmt.Errorf("%w: member_id %q does not match target child evaluation", ErrInvalidInput, trimmedMember)
	}
	return s.evaluations.ListReviews(ctx, evaluationID)
}

func reviewRevisionID(sub store.Submission, ev store.Evaluation) uuid.UUID {
	if ev.ProblemRevisionID != nil {
		return *ev.ProblemRevisionID
	}
	return sub.ProblemRevisionID
}

func frozenGrading(config []byte) (manualgrading.Rules, error) {
	var envelope struct {
		Grading manualgrading.Rules `json:"manual_grading"`
	}
	if len(config) > 0 && config[0] == '{' {
		if err := json.Unmarshal(config, &envelope); err != nil {
			return manualgrading.Rules{}, err
		}
	}
	return envelope.Grading.Active(), nil
}

func reviewScore(rules manualgrading.Rules, input ReviewInput) (float64, []store.ReviewScoreItem, error) {
	if rules.Mode == manualgrading.Holistic {
		if input.Score == nil || input.NormalizedScore != nil || input.ScoreItemScores != nil || rules.MaxPoints <= 0 || !manualgrading.ValidPoints(*input.Score) || *input.Score > rules.MaxPoints {
			return 0, nil, fmt.Errorf("%w: enter a score between 0 and the frozen maximum with up to two decimal places", ErrInvalidInput)
		}
		return *input.Score / rules.MaxPoints, nil, nil
	}
	if input.Score != nil || input.NormalizedScore == nil || !scoreWithin(*input.NormalizedScore, 1) {
		return 0, nil, fmt.Errorf("%w: normalized_score must be in [0, 1]", ErrInvalidInput)
	}
	if input.ScoreItemScores == nil && (rules.Mode != manualgrading.Analytic || input.Kind == store.ReviewKindOverride) {
		return *input.NormalizedScore, nil, nil
	}
	return validateReviewRubric(rules.Rubric, input.ScoreItemScores, *input.NormalizedScore)
}

func scoreWithin(score, max float64) bool { return score >= 0 && score <= max }

func validateReviewRubric(rubric []manualgrading.Item, given []ReviewScoreInput, normalized float64) (float64, []store.ReviewScoreItem, error) {
	if len(rubric) == 0 || len(given) != len(rubric) {
		return 0, nil, fmt.Errorf("%w: score_item_scores must cover the frozen Rubric exactly", ErrInvalidInput)
	}
	byID := make(map[string]ReviewScoreInput, len(given))
	for _, item := range given {
		if _, dup := byID[item.ScoreItemID]; dup {
			return 0, nil, fmt.Errorf("%w: duplicate score_item_id %q", ErrInvalidInput, item.ScoreItemID)
		}
		byID[item.ScoreItemID] = item
	}
	detail := make([]store.ReviewScoreItem, 0, len(rubric))
	var score, possible float64
	for _, frozen := range rubric {
		item, exists := byID[frozen.ID]
		if !exists || frozen.MaxPoints <= 0 || item.MaxScore != frozen.MaxPoints || item.Score == nil || !manualgrading.ValidPoints(*item.Score) || *item.Score > frozen.MaxPoints {
			return 0, nil, fmt.Errorf("%w: invalid score or frozen max_score for Rubric item %q", ErrInvalidInput, frozen.ID)
		}
		delete(byID, frozen.ID)
		detail = append(detail, store.ReviewScoreItem{ScoreItemID: frozen.ID, Score: *item.Score, MaxScore: frozen.MaxPoints, Comment: item.Comment})
		score += math.Round(*item.Score * 100)
		possible += math.Round(frozen.MaxPoints * 100)
	}
	rate := score / possible
	if possible <= 0 || math.IsInf(possible, 0) || math.Abs(rate-normalized) > 1e-12 {
		return 0, nil, fmt.Errorf("%w: normalized_score does not match the frozen Rubric total", ErrInvalidInput)
	}
	return rate, detail, nil
}

func (s *SubmissionService) applyReviewReport(ctx context.Context, ev store.Evaluation, sub store.Submission, report *gradereport.GradeReport, revision *store.ProblemRevision) error {
	report.Verdict, report.NormalizedScore = ev.Verdict, ev.EffectiveNormalizedScore
	if ev.Verdict != nil && *ev.Verdict == gradereport.VerdictSelfCheck {
		return s.applySelfCheck(ctx, reviewRevisionID(sub, ev), report)
	}
	// A blank assessment answer finishes at preflight without a review record.
	completed := sub.AssessmentID != nil && ev.Status == gradereport.StatusCompleted
	if ev.LatestReviewID == nil && (!completed || ev.Verdict == nil || *ev.Verdict != gradereport.VerdictWrongAnswer) {
		return nil
	}
	if revision == nil {
		rev, err := s.problems.GetRevision(ctx, reviewRevisionID(sub, ev))
		if err != nil {
			return err
		}
		revision = &rev
	}
	rules, err := frozenGrading(revision.ProblemConfigJSON)
	if err != nil {
		return err
	}
	if completed && (rules.Mode == manualgrading.Holistic || rules.Mode == manualgrading.Analytic) {
		report.ReferenceAnswerMD = rules.ReferenceAnswerMD
	}
	if ev.LatestReviewID == nil {
		return nil
	}
	detail, override, comment, err := s.evaluations.ReviewReportDetail(ctx, ev.ID, *ev.LatestReviewID)
	if err != nil {
		return err
	}
	report.ReviewComment = comment
	if rules.Mode == manualgrading.Holistic && ev.EffectiveNormalizedScore != nil {
		points := math.Round(*ev.EffectiveNormalizedScore*rules.MaxPoints*100) / 100
		report.RawScore, report.RawMaxScore = &points, &rules.MaxPoints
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
				labels = make(map[string]string, len(rules.Rubric))
				for _, frozen := range rules.Rubric {
					labels[frozen.ID] = frozen.Label
				}
			}
			i = len(report.ScoreItems)
			report.ScoreItems = append(report.ScoreItems, gradereport.ScoreItemReport{ID: item.ScoreItemID, Label: labels[item.ScoreItemID], Visibility: gradereport.VisibilityHidden})
		}
		score := item.Score
		line := &report.ScoreItems[i]
		line.Score, line.MaxScore, line.Comment, line.Verdict = &score, item.MaxScore, item.Comment, &graded
		line.Visibility = gradereport.VisibilityPublic
	}
	return nil
}
