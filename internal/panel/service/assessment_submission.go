package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

func (s *SubmissionService) CreateAssessmentSubmission(ctx context.Context, actor *auth.Principal, id, itemID uuid.UUID, attemptID *uuid.UUID, payload AnswerPayload) (result CreateSubmissionResult, err error) {
	if actor == nil || actor.User.GlobalRole != rbac.RoleStudent || !actor.AllowsScope(rbac.ScopeSubmissionsWrite) || s.assessments == nil {
		return result, ErrForbidden
	}
	a := s.assessments
	var workIDs []uuid.UUID
	err = assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		assessment, item, attempt, policy, err := a.submissionContext(ctx, tx, actor, id, itemID)
		if err != nil {
			return err
		}
		if attemptID != nil && *attemptID != attempt.ID {
			return ErrForbidden
		}
		now := s.clk.Now().UTC()
		late, penalty, err := a.checkSubmissionPolicy(ctx, tx, assessment, item, attempt, policy, now)
		if err != nil {
			return err
		}
		rev, err := s.problems.GetRevisionTx(ctx, tx, item.PinnedRevisionID)
		if err != nil {
			return err
		}
		sub := store.Submission{UserID: actor.User.ID, ProblemID: item.ProblemID, ProblemRevisionID: rev.ID, AssessmentID: &id, AssessmentItemID: &itemID, AssessmentAttemptID: &attempt.ID, IsLate: late, LatePenaltyRatio: penalty, CreatedAt: now}
		priority := store.WorkUnitPriorityNormalSubmission
		if assessment.DurationSeconds != nil {
			priority = store.WorkUnitPriorityInteractiveRealtime
		}
		result, workIDs, err = s.createSubmissionTx(ctx, tx, sub, rev, payload, priority)
		if err != nil {
			return err
		}
		// Unanswered groups can finish synchronously, before the first report read.
		visibility := submissionPolicyVisibility(assessment, policy, rbac.SubmissionRoleOwnerStudent, now)
		result.Submission.FileDownloadRestricted = !visibility.AllowsSubmissionArtifactDownload(rbac.SubmissionRoleOwnerStudent)
		result.Evaluation = redactEvaluationView(result.Evaluation, visibility, false)
		if visibility.Level == rbac.VisibilityNone {
			result.Submission.EffectiveVerdict = nil
			result.Submission.EffectiveNormalizedScore = nil
			result.Submission.EffectivePoints = nil
		}
		return a.assessments.ProjectScoresTx(ctx, tx, id, &sub.UserID, &itemID)
	}))
	if err == nil && s.enqueuer != nil {
		for _, workID := range workIDs {
			s.enqueuer.Enqueue(workID)
		}
	}
	return
}

// ListAssessmentSubmissions lets activity staff discover submissions to review.
func (s *SubmissionService) ListAssessmentSubmissions(ctx context.Context, actor *auth.Principal, id uuid.UUID, after *uuid.UUID) ([]SubmissionView, *uuid.UUID, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsRead) || s.assessments == nil {
		return nil, nil, ErrForbidden
	}
	a := s.assessments
	role, err := a.StaffRole(ctx, actor, id)
	if err != nil {
		return nil, nil, err
	}
	if role == "" {
		return nil, nil, ErrForbidden
	}
	if _, err := a.assessments.Get(ctx, id); err != nil {
		return nil, nil, assessmentError(err)
	}
	const pageSize = 100
	subs, err := s.submissions.ListAssessment(ctx, id, after, pageSize+1)
	if err != nil {
		return nil, nil, err
	}
	var next *uuid.UUID
	if len(subs) > pageSize {
		value := subs[pageSize-1].ID
		next = &value
		subs = subs[:pageSize]
	}
	out := make([]SubmissionView, 0, len(subs))
	for _, sub := range subs {
		out = append(out, toSubmissionView(sub))
	}
	return out, next, nil
}

func (s *AssessmentService) submissionContext(ctx context.Context, tx pgx.Tx, actor *auth.Principal, id, itemID uuid.UUID) (a store.Assessment, item store.AssessmentItem, attempt store.AssessmentAttempt, policy store.AssessmentPolicy, err error) {
	a, err = s.assessments.ShareTx(ctx, tx, id)
	if err != nil {
		return
	}
	ok, err := s.admitted(ctx, tx, actor, a)
	if err != nil {
		return a, item, attempt, policy, err
	}
	if !ok {
		return a, item, attempt, policy, ErrForbidden
	}
	attempt, err = s.assessments.AttemptTx(ctx, tx, id, actor.User.ID)
	if errors.Is(err, store.ErrNotFound) {
		err = ErrForbidden
	}
	if err != nil {
		return
	}
	item, err = s.assessments.GetItem(ctx, tx, id, itemID)
	if err != nil {
		return
	}
	policy, err = itemPolicy(a, item.PolicyOverrides)
	return
}

func (s *AssessmentService) checkSubmissionPolicy(ctx context.Context, tx pgx.Tx, a store.Assessment, item store.AssessmentItem, attempt store.AssessmentAttempt, p store.AssessmentPolicy, now time.Time) (late bool, penalty float64, err error) {
	if a.ClosedAt != nil || now.Before(attempt.StartedAt) {
		return false, 0, fmt.Errorf("%w: assessment is closed or has not started", ErrConflict)
	}
	late = now.After(attempt.EffectiveDeadline)
	if late {
		if p.LatePolicy == "reject" || now.After(*p.LateDeadline) {
			return true, 0, fmt.Errorf("%w: submission deadline passed", ErrConflict)
		}
		if p.LatePolicy == "accept_with_penalty" {
			var cfg latePenalty
			if err := json.Unmarshal(p.LatePenaltyConfig, &cfg); err != nil {
				return true, 0, err
			}
			penalty = cfg.Ratio
			if cfg.Kind == "step" {
				penalty = math.Min(1, penalty*math.Ceil(now.Sub(attempt.EffectiveDeadline).Seconds()/float64(cfg.StepSeconds)))
			}
		}
	}
	if p.MaxSubmissions != nil || p.CooldownSeconds > 0 {
		n, last, err := s.assessments.SubmissionUsageTx(ctx, tx, attempt, item.ID)
		if err != nil {
			return late, penalty, err
		}
		if p.MaxSubmissions != nil && n >= *p.MaxSubmissions {
			return late, penalty, fmt.Errorf("%w: submission quota exhausted", ErrConflict)
		}
		if last != nil && now.Before(last.Add(time.Duration(p.CooldownSeconds)*time.Second)) {
			return late, penalty, fmt.Errorf("%w: submission cooldown has not elapsed", ErrConflict)
		}
	}
	return
}

func (s *AssessmentService) Gradebook(ctx context.Context, actor *auth.Principal, id uuid.UUID) ([]store.AssessmentItemScore, error) {
	if err := s.manage(ctx, nil, actor, id, rbac.ScopeAssessmentsRead); err != nil {
		return nil, err
	}
	if _, err := s.assessments.Get(ctx, id); err != nil {
		return nil, assessmentError(err)
	}
	return s.assessments.Scores(ctx, id)
}

func (s *AssessmentService) RebuildGradebook(ctx context.Context, actor *auth.Principal, id uuid.UUID) error {
	return assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if _, err := s.assessments.LockTx(ctx, tx, id); err != nil {
			return err
		}
		if err := s.manage(ctx, tx, actor, id, rbac.ScopeAssessmentsWrite); err != nil {
			return err
		}
		return s.assessments.ProjectScoresTx(ctx, tx, id, nil, nil)
	}))
}

func (s *AssessmentService) OnEvaluationFinalizedTx(ctx context.Context, tx pgx.Tx, sub store.Submission, _ store.Evaluation) error {
	if sub.AssessmentID == nil {
		return nil
	}
	if err := s.assessments.ProjectSubmissionPointsTx(ctx, tx, sub.ID); err != nil {
		return err
	}
	return s.assessments.ProjectScoresTx(ctx, tx, *sub.AssessmentID, &sub.UserID, sub.AssessmentItemID)
}

func (s *AssessmentService) submissionVisibility(ctx context.Context, role rbac.SubmissionRole, sub store.Submission) (rbac.VisibilityPolicy, error) {
	a, err := s.assessments.Get(ctx, *sub.AssessmentID)
	if err != nil {
		return rbac.VisibilityPolicy{}, err
	}
	item, err := s.assessments.GetItem(ctx, nil, *sub.AssessmentID, *sub.AssessmentItemID)
	if err != nil {
		return rbac.VisibilityPolicy{}, err
	}
	p, err := itemPolicy(a, item.PolicyOverrides)
	if err != nil {
		return rbac.VisibilityPolicy{}, err
	}
	return submissionPolicyVisibility(a, p, role, s.clk.Now()), nil
}

func submissionPolicyVisibility(a store.Assessment, p store.AssessmentPolicy, role rbac.SubmissionRole, now time.Time) rbac.VisibilityPolicy {
	afterClose := a.ClosedAt != nil || !now.Before(a.EndsAt)
	return rbac.ResolveVisibility(role, true, p.DuringAssessment, p.AfterAssessment, afterClose)
}
