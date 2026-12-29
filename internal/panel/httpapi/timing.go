package httpapi

import (
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	panelmetrics "simulsys/internal/panel/metrics"
)

// SlowRequestThreshold is the duration at/above which non-streaming Panel requests are logged as slow.
const SlowRequestThreshold = 250 * time.Millisecond

// RequestTiming configures per-request Panel latency logging and Prometheus observation.
type RequestTiming struct {
	Logger  *slog.Logger
	Observe func(route, method string, duration time.Duration)
}

// timingResponseWriter captures status and commits Server-Timing before the first response headers,
// while transparently preserving http.Flusher (SSE), io.ReaderFrom, and Unwrap/ResponseController
// behavior used by range/media streaming.
type timingResponseWriter struct {
	http.ResponseWriter
	start       time.Time
	scope       *panelmetrics.RequestScope
	status      int
	wroteHeader bool
	timingSet   bool
	stream      bool
}

func (w *timingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *timingResponseWriter) WriteHeader(code int) {
	if code >= 100 && code <= 199 {
		w.ResponseWriter.WriteHeader(code)
		return
	}
	if w.wroteHeader {
		return
	}
	w.status = code
	w.wroteHeader = true
	w.writeTimingHeader()
	w.ResponseWriter.WriteHeader(code)
}

func (w *timingResponseWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

func (w *timingResponseWriter) WriteString(s string) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if sw, ok := w.ResponseWriter.(io.StringWriter); ok {
		return sw.WriteString(s)
	}
	return w.ResponseWriter.Write([]byte(s))
}

func (w *timingResponseWriter) Flush() {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *timingResponseWriter) ReadFrom(r io.Reader) (int64, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if rf, ok := w.ResponseWriter.(io.ReaderFrom); ok {
		return rf.ReadFrom(r)
	}
	return io.Copy(struct{ io.Writer }{w}, r)
}

func (w *timingResponseWriter) writeTimingHeader() {
	if w.timingSet {
		return
	}
	w.timingSet = true
	w.stream = isEventStreamContentType(w.Header().Get("Content-Type"))
	snap := w.scope.Snapshot()
	w.Header().Set("Server-Timing", formatServerTiming(time.Since(w.start), snap.DBDuration, snap.PoolWait))
}

func (w *timingResponseWriter) finish() {
	if !w.wroteHeader {
		w.status = http.StatusOK
		w.writeTimingHeader()
	}
}

func isEventStreamContentType(ct string) bool {
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	return strings.EqualFold(strings.TrimSpace(ct), "text/event-stream")
}

func formatServerTiming(app, db, pool time.Duration) string {
	return "app;dur=" + formatMillis(app) +
		", db;dur=" + formatMillis(db) +
		", pool;dur=" + formatMillis(pool)
}

func formatMillis(d time.Duration) string {
	return strconv.FormatFloat(roundedMillis(d), 'f', 3, 64)
}

func roundedMillis(d time.Duration) float64 {
	if d <= 0 {
		return 0
	}
	ms := float64(d) / float64(time.Millisecond)
	// Microsecond resolution keeps logs and headers compact and stable.
	return float64(int64(ms*1000+0.5)) / 1000
}

// normalizeRoutePattern strips the optional ServeMux method prefix, yielding a fixed path template.
func normalizeRoutePattern(pattern string) string {
	pattern = strings.TrimSpace(pattern)
	if pattern == "" {
		return ""
	}
	if i := strings.IndexByte(pattern, ' '); i >= 0 {
		pattern = strings.TrimSpace(pattern[i+1:])
	}
	if pattern == "" {
		return ""
	}
	return pattern
}

func requestLogLevel(status int, canceled, slow bool) slog.Level {
	switch {
	case status >= http.StatusInternalServerError:
		return slog.LevelError
	case status >= http.StatusBadRequest:
		return slog.LevelWarn
	case slow:
		return slog.LevelWarn
	case canceled:
		return slog.LevelInfo
	default:
		return slog.LevelDebug
	}
}

func logRequestCompletion(logger *slog.Logger, r *http.Request, route, method string, status int, duration time.Duration, canceled, stream bool, snap panelmetrics.RequestScopeSnapshot) {
	if logger == nil {
		return
	}
	slow := !stream && duration >= SlowRequestThreshold
	level := requestLogLevel(status, canceled, slow)
	logger.LogAttrs(r.Context(), level, "http_request",
		slog.String("route", route),
		slog.String("request_id", RequestIDFromContext(r.Context())),
		slog.String("method", method),
		slog.Int("status", status),
		slog.Float64("duration_ms", roundedMillis(duration)),
		slog.Bool("canceled", canceled),
		slog.Int64("db_queries", snap.DBQueries),
		slog.Float64("db_ms", roundedMillis(snap.DBDuration)),
		slog.Float64("pool_wait_ms", roundedMillis(snap.PoolWait)),
	)
}
