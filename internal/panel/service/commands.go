package service

import (
	"context"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

type CommandPage struct {
	UserID        uuid.UUID                     `json:"user_id"`
	Collaboration store.AssessmentCollaboration `json:"collaboration"`
	Results       []store.Command               `json:"results"`
}

func Commands(ctx context.Context, pool *pgxpool.Pool, actor *auth.Principal, query string, recent []string) (CommandPage, error) {
	var page CommandPage
	if actor == nil || !actor.AllowsScope(rbac.ScopeProblemsRead) || !actor.AllowsScope(rbac.ScopeAssessmentsRead) {
		return page, ErrForbidden
	}
	query = strings.TrimSpace(query)
	if len(recent) > 8 || (query != "" && len(recent) != 0) {
		return page, ErrInvalidInput
	}
	ids := make([]uuid.UUID, len(recent))
	for i, ref := range recent {
		id, err := uuid.Parse(ref)
		if err != nil {
			return page, ErrInvalidInput
		}
		ids[i] = id
	}
	user := actor.User
	page.UserID = user.ID
	var err error
	page.Collaboration, err = store.NewAssessmentStore(pool).Collaboration(ctx, user.ID)
	if err != nil || (query == "" && len(ids) == 0) {
		return page, err
	}
	page.Results, err = store.ListCommands(ctx, pool, user.ID, user.GlobalRole == rbac.RoleAdmin, query, ids)
	return page, err
}
