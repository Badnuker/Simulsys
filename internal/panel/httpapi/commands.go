package httpapi

import (
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/service"
)

func CommandRoutes(middleware *AuthMiddleware, pool *pgxpool.Pool) RouteRegistrar {
	return func(mux *http.ServeMux) {
		mux.Handle("GET /api/v1/commands", middleware.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			actor, _ := auth.PrincipalFromContext(r.Context())
			params := r.URL.Query()
			result, err := service.Commands(r.Context(), pool, actor, params.Get("q"), params["recent"])
			if err != nil {
				writeServiceError(w, r, "commands", err)
				return
			}
			w.Header().Set("Cache-Control", "no-store")
			WriteJSON(w, http.StatusOK, result)
		})))
	}
}
