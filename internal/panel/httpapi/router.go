package httpapi

import (
	"net/http"
	"strings"
	"time"

	panelmetrics "simulsys/internal/panel/metrics"
	"simulsys/internal/shared/clock"
)

// RouteRegistrar registers HTTP routes onto the business & data plane ServeMux.
// Domain handlers implement RouteRegistrar to mount domain endpoints without editing core router wiring.
type RouteRegistrar func(mux *http.ServeMux)

// Router wraps the business & data plane HTTP mux with global middleware (e.g., request_id)
// and an optional unmatched-route fallback handler (e.g., embedded Web SPA).
type Router struct {
	mux      *http.ServeMux
	fallback http.Handler
	handler  http.Handler
	timing   *RequestTiming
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

// SetRequestTiming installs per-request latency logging and metric observation on the router.
// Call before serving traffic. A nil config disables timing.
func (rt *Router) SetRequestTiming(cfg *RequestTiming) {
	rt.timing = cfg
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
	h, pattern := rt.mux.Handler(r)
	if rt.timing == nil {
		rt.serve(h, pattern, w, r)
		return
	}
	scope := panelmetrics.NewRequestScope()
	start := time.Now()
	tw := &timingResponseWriter{
		ResponseWriter: w,
		start:          start,
		scope:          scope,
	}
	r = r.WithContext(panelmetrics.WithRequestScope(r.Context(), scope))
	usedFallback := false
	defer func() {
		duration := time.Since(start)
		tw.finish()
		snap := scope.Snapshot()
		route := normalizeRoutePattern(pattern)
		// ServeMux can return a concrete path for a synthetic slash redirect.
		// Never label a metric with that user-controlled path.
		if tw.status >= 300 && tw.status < 400 && !strings.Contains(pattern, " ") {
			route = panelmetrics.RouteUnmatched
		}
		if route == "" {
			if usedFallback {
				route = panelmetrics.RouteFallback
			} else {
				route = panelmetrics.RouteUnmatched
			}
		}
		method := panelmetrics.NormalizeHTTPMethod(r.Method)
		canceled := r.Context().Err() != nil
		if rt.timing.Logger != nil {
			logRequestCompletion(rt.timing.Logger, r, route, method, tw.status, duration, canceled, tw.stream, snap)
		}
		if rt.timing.Observe != nil {
			rt.timing.Observe(route, method, duration)
		}
	}()

	usedFallback = rt.serve(h, pattern, tw, r)
}

// serve dispatches a request to the matched mux handler or the configured fallback.
// It reports whether the fallback handler handled the request.
func (rt *Router) serve(h http.Handler, pattern string, w http.ResponseWriter, r *http.Request) bool {
	if rt.fallback == nil {
		rt.mux.ServeHTTP(w, r)
		return false
	}
	if pattern != "" {
		// Always delegate through rt.mux.ServeHTTP so Go 1.22+ ServeMux populates r.PathValue(...).
		rt.mux.ServeHTTP(w, r)
		return false
	}

	intercept := &notFoundInterceptor{
		ResponseWriter: w,
		header:         make(http.Header),
	}
	h.ServeHTTP(intercept, r)
	if intercept.suppressed404 {
		rt.fallback.ServeHTTP(w, r)
		return true
	}
	if !intercept.wroteHeader {
		rt.fallback.ServeHTTP(w, r)
		return true
	}
	return false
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
