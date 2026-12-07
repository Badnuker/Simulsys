package httpapi

import (
	"net/http"

	"simulsys/internal/shared/clock"
)

// RouteRegistrar registers HTTP routes onto the business & data plane ServeMux.
// Downstream tickets implement RouteRegistrar to mount domain endpoints without editing core router wiring.
type RouteRegistrar func(mux *http.ServeMux)

// Router wraps the business & data plane HTTP mux with global middleware (e.g., request_id)
// and an optional unmatched-route fallback handler (e.g., embedded Web SPA).
type Router struct {
	mux      *http.ServeMux
	fallback http.Handler
	handler  http.Handler
}

// NewRouter creates a business & data plane router with the provided clock and route registrars.
func NewRouter(clk clock.Clock, registrars ...RouteRegistrar) *Router {
	mux := http.NewServeMux()
	for _, reg := range registrars {
		if reg != nil {
			reg(mux)
		}
	}
	rt := &Router{
		mux: mux,
	}
	rt.handler = RequestIDMiddleware(clk)(http.HandlerFunc(rt.dispatch))
	return rt
}

// SetFallback configures a handler invoked whenever no registered mux route matches a request
// (i.e. ServeMux would otherwise emit 404). Existing routes returning 405 Method Not Allowed
// continue to be handled directly by ServeMux.
func (rt *Router) SetFallback(h http.Handler) {
	rt.fallback = h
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

func (rt *Router) dispatch(w http.ResponseWriter, r *http.Request) {
	if rt.fallback == nil {
		rt.mux.ServeHTTP(w, r)
		return
	}

	h, pattern := rt.mux.Handler(r)
	if pattern != "" {
		// Always delegate through rt.mux.ServeHTTP so Go 1.22+ ServeMux populates r.PathValue(...).
		rt.mux.ServeHTTP(w, r)
		return
	}

	intercept := &notFoundInterceptor{
		ResponseWriter: w,
		header:         make(http.Header),
	}
	h.ServeHTTP(intercept, r)
	if intercept.suppressed404 {
		rt.fallback.ServeHTTP(w, r)
		return
	}
	if !intercept.wroteHeader {
		rt.fallback.ServeHTTP(w, r)
	}
}

type notFoundInterceptor struct {
	http.ResponseWriter
	header        http.Header
	wroteHeader   bool
	suppressed404 bool
}

func (w *notFoundInterceptor) Header() http.Header {
	if w.wroteHeader && !w.suppressed404 {
		return w.ResponseWriter.Header()
	}
	return w.header
}

func (w *notFoundInterceptor) WriteHeader(code int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	if code == http.StatusNotFound {
		w.suppressed404 = true
		return
	}
	dst := w.ResponseWriter.Header()
	for k, vals := range w.header {
		dst[k] = append([]string(nil), vals...)
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *notFoundInterceptor) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.suppressed404 {
		return len(p), nil
	}
	return w.ResponseWriter.Write(p)
}
