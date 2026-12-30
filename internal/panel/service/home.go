package service

import (
	"context"
	"encoding/json"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

func (s *AssessmentService) Pending(ctx context.Context, actor *auth.Principal) ([]store.PendingAssessment, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeAssessmentsRead) || !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return nil, ErrForbidden
	}
	if actor.User.GlobalRole != rbac.RoleStudent {
		return []store.PendingAssessment{}, nil
	}
	return s.assessments.Pending(ctx, actor.User.ID, s.clk.Now())
}

func (s *AssessmentService) Teaching(ctx context.Context, actor *auth.Principal) ([]store.TeachingAssessment, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeAssessmentsRead) || !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return nil, ErrForbidden
	}
	return s.assessments.Teaching(ctx, actor.User.ID)
}

func (s *AssessmentService) RecentManagement(ctx context.Context, actor *auth.Principal) ([]store.ManagedAssessment, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeAssessmentsRead) {
		return nil, ErrForbidden
	}
	return s.assessments.RecentManagement(ctx, actor.User.ID)
}

func (s *ProblemService) RecentMaintenance(ctx context.Context, actor *auth.Principal) ([]store.MaintainedProblem, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return nil, ErrForbidden
	}
	return s.problems.RecentMaintenance(ctx, actor.User.ID)
}

func (s *SubmissionService) RecentPractice(ctx context.Context, actor *auth.Principal) ([]store.RecentPractice, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeSubmissionsRead) || !actor.AllowsScope(rbac.ScopeProblemsRead) {
		return nil, ErrForbidden
	}
	return s.submissions.RecentPractice(ctx, actor.User.ID)
}

func (s *SubmissionService) RecentFeedback(ctx context.Context, actor *auth.Principal) ([]store.Feedback, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeSubmissionsRead) || !actor.AllowsScope(rbac.ScopeProblemsRead) || !actor.AllowsScope(rbac.ScopeAssessmentsRead) {
		return nil, ErrForbidden
	}
	const limit, batch = 5, 20
	now := s.clk.Now()
	out := make([]store.Feedback, 0, limit)
	var before int64
	for {
		rows, err := s.submissions.FeedbackCandidates(ctx, actor.User.ID, before, batch)
		if err != nil {
			return nil, err
		}
		for i := range rows {
			row := &rows[i]
			if row.Overrides != nil {
				policy := row.Activity.AssessmentPolicy
				if err := json.Unmarshal(row.Overrides, &policy); err != nil {
					return nil, err
				}
				if !submissionPolicyVisibility(row.Activity, policy, rbac.SubmissionRoleOwnerStudent, now).AllowsReportLoad() {
					continue
				}
			}
			out = append(out, row.Feedback)
			if len(out) == limit {
				return out, nil
			}
		}
		if len(rows) < batch {
			return out, nil
		}
		before = rows[len(rows)-1].Order
	}
}
