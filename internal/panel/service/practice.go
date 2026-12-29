package service

import (
	"context"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

func (s *ProblemService) PracticeCatalog(ctx context.Context, actor *auth.Principal, filter store.PracticeFilter) (store.PracticePage, error) {
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) || !actor.AllowsScope(rbac.ScopeSubmissionsRead) {
		return store.PracticePage{}, ErrForbidden
	}
	return s.problems.PracticeCatalog(ctx, actor.User.ID, filter)
}
