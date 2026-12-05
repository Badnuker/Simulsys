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
	"simulsys/internal/shared/gradereport"
)

const SubmissionRoleAssessmentGrader SubmissionAccessRole = "assessment_grader"

func (s *SubmissionService) CreateAssessmentSubmission(ctx context.Context, actor *auth.Principal, a *AssessmentService, id, itemID uuid.UUID, attemptID *uuid.UUID, payload AnswerPayload) (result CreateSubmissionResult, err error) {
	if actor == nil || actor.User.GlobalRole != rbac.RoleStudent || !hasSubmissionWriteScope(actor) {
		return result, ErrForbidden
	}
	var workID uuid.UUID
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
		result, workID, err = s.createSubmissionTx(ctx, tx, sub, rev, payload, priority)
		if err != nil {
			return err
		}
		return a.assessments.ProjectScoresTx(ctx, tx, id, &sub.UserID, &itemID)
	}))
	if err == nil && s.enqueuer != nil {
		s.enqueuer.Enqueue(workID)
	}
	return
}

// ListAssessmentSubmissions lets activity staff discover submissions to review.
func (s *SubmissionService) ListAssessmentSubmissions(ctx context.Context, actor *auth.Principal, a *AssessmentService, id uuid.UUID, after *uuid.UUID) ([]SubmissionView, *uuid.UUID, error) {
	if actor == nil || !hasSubmissionReadScope(actor) {
		return nil, nil, ErrForbidden
	}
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

// CanUploadAssessmentAttachment applies the same admission, attempt and time/quota rules as submission creation.
func (s *AssessmentService) CanUploadAssessmentAttachment(ctx context.Context, actor *auth.Principal, id, itemID uuid.UUID) error {
	if actor == nil || actor.User.GlobalRole != rbac.RoleStudent || !hasSubmissionWriteScope(actor) {
		return ErrForbidden
	}
	return assessmentError(store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		a, item, attempt, p, err := s.submissionContext(ctx, tx, actor, id, itemID)
		if err != nil {
			return err
		}
		_, _, err = s.checkSubmissionPolicy(ctx, tx, a, item, attempt, p, s.clk.Now().UTC())
		return err
	}))
}

func (s *AssessmentService) Gradebook(ctx context.Context, actor *auth.Principal, id uuid.UUID) ([]store.AssessmentItemScore, error) {
	if err := s.manage(ctx, nil, actor, id); err != nil {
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
		if err := s.manage(ctx, tx, actor, id); err != nil {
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

type submissionVisibility struct {
	level      string
	afterClose bool
}

func (s *AssessmentService) submissionVisibility(ctx context.Context, sub store.Submission) (submissionVisibility, error) {
	a, err := s.assessments.Get(ctx, *sub.AssessmentID)
	if err != nil {
		return submissionVisibility{}, err
	}
	item, err := s.assessments.GetItem(ctx, nil, *sub.AssessmentID, *sub.AssessmentItemID)
	if err != nil {
		return submissionVisibility{}, err
	}
	p, err := itemPolicy(a, item.PolicyOverrides)
	if err != nil {
		return submissionVisibility{}, err
	}
	if a.ClosedAt != nil || !s.clk.Now().Before(a.EndsAt) {
		return submissionVisibility{p.AfterAssessment, true}, nil
	}
	return submissionVisibility{p.DuringAssessment, false}, nil
}

func (v submissionVisibility) allowsTag(tag string) bool {
	switch gradereport.NormalizeVisibility(tag) {
	case gradereport.VisibilityPublic:
		return true
	case gradereport.VisibilityAfterClose:
		return v.afterClose
	default:
		return false
	}
}

func (v submissionVisibility) redactReport(report *gradereport.GradeReport) *gradereport.GradeReport {
	if report == nil || v.level == visibilityNone {
		return nil
	}
	if v.level == visibilityScore {
		return &gradereport.GradeReport{Verdict: report.Verdict, NormalizedScore: report.NormalizedScore}
	}
	casesOnly := v.level == visibilityCases
	for i := range report.Stages {
		stage := &report.Stages[i]
		cases := stage.CaseRuns[:0]
		for _, c := range stage.CaseRuns {
			if !v.allowsTag(c.Visibility) {
				continue
			}
			if casesOnly {
				c.Note = ""
				c.Metrics = nil
				c.DispatchAttempt = 0
			}
			cases = append(cases, c)
		}
		if len(cases) != len(stage.CaseRuns) {
			stage.Verdict = ""
		}
		if casesOnly {
			stage.MaxAttemptNo = 0
		}
		stage.CaseRuns = cases
	}
	stages := report.Stages[:0]
	for _, stage := range report.Stages {
		if len(stage.CaseRuns) > 0 {
			stages = append(stages, stage)
		}
	}
	report.Stages = stages
	items := report.ScoreItems[:0]
	for _, item := range report.ScoreItems {
		if !v.allowsTag(item.Visibility) {
			continue
		}
		if casesOnly {
			item.Comment = ""
		}
		items = append(items, item)
	}
	report.ScoreItems = items
	if casesOnly {
		report.Artifacts = nil
		report.RawMaxScore = nil
		report.RawScore = nil
		report.Metrics = nil
		report.Summary = ""
	} else {
		artifacts := report.Artifacts[:0]
		for _, artifact := range report.Artifacts {
			if v.allowsTag(artifact.Visibility) {
				artifacts = append(artifacts, artifact)
			}
		}
		report.Artifacts = artifacts
	}
	return report
}
