package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	panelmetrics "simulsys/internal/panel/metrics"
	"simulsys/internal/shared/clock"
)

var serverTimingPattern = regexp.MustCompile(`^app;dur=([0-9]+\.[0-9]{3}), db;dur=([0-9]+\.[0-9]{3}), pool;dur=([0-9]+\.[0-9]{3})$`)

type timingLogBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *timingLogBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *timingLogBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *timingLogBuffer) requestLogs(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("parse log line %q: %v", line, err)
		}
		if rec["msg"] == "http_request" {
			out = append(out, rec)
		}
	}
	return out
}

func findRequestLogByID(t *testing.T, buf *timingLogBuffer, requestID string) map[string]any {
	t.Helper()
	for _, rec := range buf.requestLogs(t) {
		if rec["request_id"] == requestID {
			return rec
		}
	}
	t.Fatalf("no http_request log with request_id=%q; logs:\n%s", requestID, buf.String())
	return nil
}

func parseServerTiming(t *testing.T, value string) (app, db, pool float64) {
	t.Helper()
	m := serverTimingPattern.FindStringSubmatch(strings.TrimSpace(value))
	if m == nil {
		t.Fatalf("Server-Timing %q does not match expected format", value)
	}
	parse := func(s string) float64 {
		var f float64
		if err := json.Unmarshal([]byte(s), &f); err != nil {
			t.Fatalf("parse Server-Timing number %q: %v", s, err)
		}
		return f
	}
	return parse(m[1]), parse(m[2]), parse(m[3])
}

func TestRouterRequestTiming_LogsHeadersRoutesStatusCancelSSEAndRange(t *testing.T) {
	var (
		logs    timingLogBuffer
		obsMu   sync.Mutex
		obsKeys = map[string]int{}
	)
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	tracer := panelmetrics.NewPGXTracer()
	clk := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	cancelStarted := make(chan struct{})
	var flusherOK bool

	rt := NewRouter(clk, func(mux *http.ServeMux) {
		mux.HandleFunc("GET /api/v1/problems/{problem_id}", func(w http.ResponseWriter, r *http.Request) {
			qctx := tracer.TraceQueryStart(r.Context(), nil, pgx.TraceQueryStartData{SQL: "SELECT secret FROM t"})
			time.Sleep(3 * time.Millisecond)
			tracer.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})
			actx := tracer.TraceAcquireStart(r.Context(), nil, pgxpool.TraceAcquireStartData{})
			time.Sleep(3 * time.Millisecond)
			tracer.TraceAcquireEnd(actx, nil, pgxpool.TraceAcquireEndData{})

			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"body":"body-secret-value"}`)
		})
		mux.HandleFunc("POST /api/v1/items", func(w http.ResponseWriter, r *http.Request) {
			WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "boom", nil)
		})
		mux.HandleFunc("GET /api/v1/empty", func(w http.ResponseWriter, r *http.Request) {})
		mux.HandleFunc("GET /api/v1/media", func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			http.ServeContent(w, r, "media.bin", time.Unix(0, 0), bytes.NewReader([]byte("0123456789abcdef")))
		})
		mux.HandleFunc("GET /api/v1/stream", func(w http.ResponseWriter, r *http.Request) {
			f, ok := w.(http.Flusher)
			flusherOK = ok
			if !ok {
				WriteError(w, r, http.StatusInternalServerError, CodeInternalError, "streaming unsupported", nil)
				return
			}
			w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "event: one\ndata: {}\n\n")
			f.Flush()
			time.Sleep(270 * time.Millisecond)
			_, _ = io.WriteString(w, "event: two\ndata: {}\n\n")
			f.Flush()
		})
		mux.HandleFunc("GET /api/v1/cancel", func(w http.ResponseWriter, r *http.Request) {
			close(cancelStarted)
			<-r.Context().Done()
		})
	})
	rt.SetFallback(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, "<html>spa</html>")
	}))
	rt.SetRequestTiming(&RequestTiming{
		Logger: logger,
		Observe: func(route, method string, duration time.Duration) {
			obsMu.Lock()
			obsKeys[route+"|"+method]++
			obsMu.Unlock()
		},
	})

	// 1. Matched route: template route (no raw path/query/headers/body), DB timing, headers, debug log.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/problems/problem-secret-42?token=topsecretquery", nil)
	req.Header.Set("Authorization", "Bearer supersecrettoken")
	req.Header.Set("Cookie", "simulsys_session=supersecretcookie")
	rec := httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201", rec.Code)
	}
	reqID := rec.Header().Get("X-Request-Id")
	if reqID == "" {
		t.Fatal("missing X-Request-Id response header")
	}
	appMS, dbMS, poolMS := parseServerTiming(t, rec.Header().Get("Server-Timing"))
	if appMS < 0 || dbMS <= 0 || poolMS <= 0 {
		t.Fatalf("Server-Timing values app=%v db=%v pool=%v, want db/pool > 0", appMS, dbMS, poolMS)
	}
	logRec := findRequestLogByID(t, &logs, reqID)
	if logRec["route"] != "/api/v1/problems/{problem_id}" ||
		logRec["method"] != "GET" ||
		logRec["status"] != float64(http.StatusCreated) ||
		logRec["canceled"] != false ||
		logRec["db_queries"] != float64(1) ||
		logRec["db_ms"].(float64) <= 0 ||
		logRec["pool_wait_ms"].(float64) <= 0 {
		t.Fatalf("unexpected request log: %+v", logRec)
	}
	if logRec["level"] != "DEBUG" {
		t.Fatalf("fast 201 request log level = %v, want DEBUG", logRec["level"])
	}
	for _, secret := range []string{
		"problem-secret-42", "topsecretquery", "supersecrettoken", "supersecretcookie",
		"body-secret-value", "SELECT secret", "Authorization", "simulsys_session",
	} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("log leaked sensitive value %q:\n%s", secret, logs.String())
		}
	}

	// 2. Server error logs normally at ERROR.
	req = httptest.NewRequest(http.MethodPost, "/api/v1/items", nil)
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	parseServerTiming(t, rec.Header().Get("Server-Timing"))
	errLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	if errLog["level"] != "ERROR" || errLog["status"] != float64(http.StatusInternalServerError) || errLog["route"] != "/api/v1/items" {
		t.Fatalf("unexpected 500 log: %+v", errLog)
	}

	// 3. Handler returning without writing gets implicit 200 and Server-Timing.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/empty", nil)
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("implicit status = %d, want 200", rec.Code)
	}
	parseServerTiming(t, rec.Header().Get("Server-Timing"))
	emptyLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	if emptyLog["status"] != float64(http.StatusOK) || emptyLog["route"] != "/api/v1/empty" || emptyLog["canceled"] != false {
		t.Fatalf("unexpected implicit-success log: %+v", emptyLog)
	}

	// 4. SPA fallback uses fixed fallback label and never raw path/query.
	req = httptest.NewRequest(http.MethodGet, "/spa/deep/link?x=spasecret", nil)
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("fallback status = %d, want 200", rec.Code)
	}
	parseServerTiming(t, rec.Header().Get("Server-Timing"))
	fallbackLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	if fallbackLog["route"] != panelmetrics.RouteFallback || fallbackLog["status"] != float64(http.StatusOK) {
		t.Fatalf("unexpected fallback log: %+v", fallbackLog)
	}
	if strings.Contains(logs.String(), "spa/deep/link") || strings.Contains(logs.String(), "spasecret") {
		t.Fatalf("fallback log leaked raw path/query:\n%s", logs.String())
	}

	// 5. Method mismatch (405) uses fixed unmatched label and logs WARN (4xx) without raw path.
	req = httptest.NewRequest(http.MethodDelete, "/api/v1/problems/problem-secret-43", nil)
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("method mismatch status = %d, want 405", rec.Code)
	}
	parseServerTiming(t, rec.Header().Get("Server-Timing"))
	unmatchedLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	if unmatchedLog["route"] != panelmetrics.RouteUnmatched || unmatchedLog["level"] != "WARN" || unmatchedLog["method"] != "DELETE" {
		t.Fatalf("unexpected unmatched log: %+v", unmatchedLog)
	}
	if strings.Contains(logs.String(), "problem-secret-43") {
		t.Fatalf("unmatched log leaked raw path:\n%s", logs.String())
	}

	// 6. Method is bounded to OTHER for non-standard methods.
	req = httptest.NewRequest("BREW", "/api/v1/problems/x", nil)
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	parseServerTiming(t, rec.Header().Get("Server-Timing"))
	otherLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	if otherLog["method"] != panelmetrics.MethodOther || otherLog["route"] != panelmetrics.RouteUnmatched {
		t.Fatalf("unexpected custom-method log: %+v", otherLog)
	}

	// 7. Range/media streaming still returns 206 and correct bytes through timing writer.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/media", nil)
	req.Header.Set("Range", "bytes=2-6")
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent || rec.Body.String() != "23456" || rec.Header().Get("Content-Range") != "bytes 2-6/16" {
		t.Fatalf("range response status=%d body=%q content-range=%q", rec.Code, rec.Body.String(), rec.Header().Get("Content-Range"))
	}
	parseServerTiming(t, rec.Header().Get("Server-Timing"))
	mediaLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	if mediaLog["route"] != "/api/v1/media" || mediaLog["status"] != float64(http.StatusPartialContent) {
		t.Fatalf("unexpected media log: %+v", mediaLog)
	}

	// 8. SSE flushes through wrapper and is excluded from slow-log escalation even when >=250ms.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/stream", nil)
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, req)
	if !flusherOK {
		t.Fatal("SSE handler did not receive http.Flusher through timing writer")
	}
	if !strings.Contains(rec.Body.String(), "event: one") || !strings.Contains(rec.Body.String(), "event: two") {
		t.Fatalf("SSE body missing flushed frames: %q", rec.Body.String())
	}
	streamAppMS, _, _ := parseServerTiming(t, rec.Header().Get("Server-Timing"))
	streamLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	streamDurationMS, _ := streamLog["duration_ms"].(float64)
	if streamDurationMS < 250 {
		t.Fatalf("stream duration_ms = %v, want >= 250 for slow-exclusion check", streamDurationMS)
	}
	if streamAppMS >= streamDurationMS-100 {
		t.Fatalf("Server-Timing app=%v should be captured at first headers well before stream end=%v", streamAppMS, streamDurationMS)
	}
	if streamLog["level"] != "DEBUG" {
		t.Fatalf("slow SSE stream log level = %v, want DEBUG (excluded from slow alarm)", streamLog["level"])
	}

	// 9. Canceled request logs canceled=true with implicit 200 status.
	cancelCtx, cancel := context.WithCancel(context.Background())
	cancelReq := httptest.NewRequest(http.MethodGet, "/api/v1/cancel", nil).WithContext(cancelCtx)
	cancelRec := httptest.NewRecorder()
	done := make(chan struct{})
	go func() {
		rt.ServeHTTP(cancelRec, cancelReq)
		close(done)
	}()
	select {
	case <-cancelStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("cancel handler did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("canceled handler did not return")
	}
	cancelLog := findRequestLogByID(t, &logs, cancelRec.Header().Get("X-Request-Id"))
	if cancelLog["canceled"] != true || cancelLog["status"] != float64(http.StatusOK) || cancelLog["route"] != "/api/v1/cancel" || cancelLog["level"] != "INFO" {
		t.Fatalf("unexpected canceled log: %+v", cancelLog)
	}

	rt.Register(func(mux *http.ServeMux) {
		mux.HandleFunc("GET /private/{key}/", http.NotFound)
	})
	rec = httptest.NewRecorder()
	rt.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/private/hidden-redirect-value", nil))
	redirectLog := findRequestLogByID(t, &logs, rec.Header().Get("X-Request-Id"))
	if rec.Code != http.StatusTemporaryRedirect || rec.Header().Get("Location") != "/private/hidden-redirect-value/" {
		t.Fatalf("expected ServeMux slash redirect, got %d %s", rec.Code, rec.Header().Get("Location"))
	}
	if redirectLog["route"] != "/private/{key}/" || strings.Contains(logs.String(), "hidden-redirect-value") {
		t.Fatalf("synthetic redirect must use the registered template: %+v", redirectLog)
	}

	// All observations use finite route labels and bounded methods.
	obsMu.Lock()
	defer obsMu.Unlock()
	for _, key := range []string{
		"/api/v1/problems/{problem_id}|GET",
		"/api/v1/items|POST",
		"/api/v1/empty|GET",
		"fallback|GET",
		"unmatched|DELETE",
		"unmatched|OTHER",
		"/api/v1/media|GET",
		"/api/v1/stream|GET",
		"/api/v1/cancel|GET",
	} {
		if obsKeys[key] == 0 {
			t.Errorf("missing observation for %q; got %v", key, obsKeys)
		}
	}
}
