package httpapi

import (
	"net/http"

	"simulsys/internal/shared/clock"
)

// RouteRegistrar registers HTTP routes onto the business & data plane ServeMux.
// Downstream tickets implement RouteRegistrar to mount domain endpoints without editing core router wiring.
type RouteRegistrar func(mux *http.ServeMux)

// Router wraps the business & data plane HTTP mux with global middleware (e.g., request_id).
type Router struct {
	mux     *http.ServeMux
	handler http.Handler
}

// NewRouter creates a business & data plane router with the provided clock and route registrars.
func NewRouter(clk clock.Clock, registrars ...RouteRegistrar) *Router {
	mux := http.NewServeMux()
	for _, reg := range registrars {
		if reg != nil {
			reg(mux)
		}
	}
	handler := RequestIDMiddleware(clk)(mux)
	return &Router{
		mux:     mux,
		handler: handler,
	}
}

// Register adds additional routes to the business mux before serving traffic.
func (rt *Router) Register(reg RouteRegistrar) {
	if reg != nil {
		reg(rt.mux)
	}
}

func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rt.handler.ServeHTTP(w, r)
}
