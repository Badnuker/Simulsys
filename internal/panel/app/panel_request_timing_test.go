package app_test

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"simulsys/internal/panel/app"
	"simulsys/internal/testkit"
)

type timingSyncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *timingSyncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *timingSyncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (b *timingSyncBuffer) findRequestLog(t *testing.T, requestID string, timeout time.Duration) map[string]any {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		for _, line := range strings.Split(strings.TrimSpace(b.String()), "\n") {
			if strings.TrimSpace(line) == "" {
				continue
			}
			var rec map[string]any
			if err := json.Unmarshal([]byte(line), &rec); err != nil {
				t.Fatalf("parse panel log line %q: %v", line, err)
			}
			if rec["msg"] == "http_request" && rec["request_id"] == requestID {
				return rec
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("no http_request log for request_id=%q within %v; logs:\n%s", requestID, timeout, b.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
}

var timingServerTimingRegexp = regexp.MustCompile(`^app;dur=([0-9]+\.[0-9]{3}), db;dur=([0-9]+\.[0-9]{3}), pool;dur=([0-9]+\.[0-9]{3})$`)

func parseTimingServerTiming(t *testing.T, value string) (appMS, dbMS, poolMS float64) {
	t.Helper()
	m := timingServerTimingRegexp.FindStringSubmatch(strings.TrimSpace(value))
	if m == nil {
		t.Fatalf("Server-Timing %q does not match expected format", value)
	}
	parse := func(s string) float64 {
		f, err := strconv.ParseFloat(s, 64)
		if err != nil {
			t.Fatalf("parse Server-Timing number %q: %v", s, err)
		}
		return f
	}
	return parse(m[1]), parse(m[2]), parse(m[3])
}

func mustTimingInt(t *testing.T, rec map[string]any, key string) int {
	t.Helper()
	v, ok := rec[key].(float64)
	if !ok {
		t.Fatalf("log field %q missing or not numeric in %+v", key, rec)
	}
	return int(v)
}

func assertNoTimingLeak(t *testing.T, rec map[string]any, secrets ...string) {
	t.Helper()
	raw, err := json.Marshal(rec)
	if err != nil {
		t.Fatalf("marshal log record: %v", err)
	}
	text := string(raw)
	for _, s := range secrets {
		if s != "" && strings.Contains(text, s) {
			t.Fatalf("request log leaked %q: %s", s, text)
		}
	}
}

func TestPanel_RequestTiming_RealHTTPDBMetricsHeadersRedactionAndIsolation(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping Panel request timing PostgreSQL integration test in -short mode")
	}

	var logs timingSyncBuffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(app.WithLogger(logger)))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// 1. Real authenticated API request: headers + per-request DB/pool totals + log fields.
	resp := admin.DoJSON(t, http.MethodGet, "/api/v1/problems", nil)
	reqID := resp.Header.Get("X-Request-Id")
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/problems status=%d body=%s", resp.StatusCode, body)
	}
	if reqID == "" {
		t.Fatal("missing X-Request-Id on real Panel response")
	}
	appMS, dbMS, poolMS := parseTimingServerTiming(t, resp.Header.Get("Server-Timing"))
	if appMS < 0 || dbMS <= 0 || poolMS < 0 {
		t.Fatalf("unexpected Server-Timing values app=%v db=%v pool=%v", appMS, dbMS, poolMS)
	}
	problemsLog := logs.findRequestLog(t, reqID, 3*time.Second)
	if problemsLog["route"] != "/api/v1/problems" || problemsLog["method"] != "GET" || mustTimingInt(t, problemsLog, "status") != http.StatusOK {
		t.Fatalf("unexpected problems request log: %+v", problemsLog)
	}
	if problemsLog["canceled"] != false || problemsLog["db_queries"].(float64) < 1 || problemsLog["db_ms"].(float64) <= 0 {
		t.Fatalf("expected traced DB work in real request log: %+v", problemsLog)
	}

	// 2. Route grouping + secret redaction: raw problem id, query token, header, cookies, body/password.
	const (
		secretPath   = "secret-problem-id-xyz"
		secretQuery  = "topsecretquery"
		secretHeader = "topsecretheader"
		secretCookie = "topsecretcookie"
	)
	// Cookie-authenticated request with extra secret cookie, reusing the logged-in session.
	problemReq, err := http.NewRequest(http.MethodGet, h.BaseURL()+"/api/v1/problems/"+secretPath+"?access_token="+secretQuery, nil)
	if err != nil {
		t.Fatalf("build problem request: %v", err)
	}
	problemReq.Header.Set("X-Secret", secretHeader)
	problemReq.Header.Set("Authorization", "Bearer supersecrettoken")
	problemReq.AddCookie(admin.SessionCookie)
	problemReq.AddCookie(&http.Cookie{Name: "extra", Value: secretCookie})
	problemResp, err := (&http.Client{Timeout: 10 * time.Second}).Do(problemReq)
	if err != nil {
		t.Fatalf("problem request failed: %v", err)
	}
	problemReqID := problemResp.Header.Get("X-Request-Id")
	io.Copy(io.Discard, problemResp.Body)
	problemResp.Body.Close()
	parseTimingServerTiming(t, problemResp.Header.Get("Server-Timing"))
	problemLog := logs.findRequestLog(t, problemReqID, 3*time.Second)
	if problemLog["route"] != "/api/v1/problems/{problem_id}" || problemLog["method"] != "GET" {
		t.Fatalf("route grouping failed: %+v", problemLog)
	}
	if mustTimingInt(t, problemLog, "status") != problemResp.StatusCode {
		t.Fatalf("logged status %v != response status %d", problemLog["status"], problemResp.StatusCode)
	}
	assertNoTimingLeak(t, problemLog,
		secretPath, secretQuery, secretHeader, secretCookie,
		"supersecrettoken", admin.SessionCookie.Value, h.AdminPassword, "Authorization", "Cookie",
	)

	// 3. SPA fallback and method-mismatch unmatched labels never expose raw paths or query strings.
	spaPath := "/spa/deep/secret-link"
	spaResp := h.RawRequest(t, http.MethodGet, spaPath+"?token=spasecretquery", nil, nil, nil)
	spaReqID := spaResp.Header.Get("X-Request-Id")
	io.Copy(io.Discard, spaResp.Body)
	spaResp.Body.Close()
	parseTimingServerTiming(t, spaResp.Header.Get("Server-Timing"))
	spaLog := logs.findRequestLog(t, spaReqID, 3*time.Second)
	if spaLog["route"] != "fallback" || mustTimingInt(t, spaLog, "status") != http.StatusOK {
		t.Fatalf("unexpected fallback log: %+v", spaLog)
	}
	assertNoTimingLeak(t, spaLog, spaPath, "deep", "spasecretquery")

	unmatchedResp := h.RawRequest(t, http.MethodDelete, "/api/v1/problems", nil, nil, nil)
	unmatchedReqID := unmatchedResp.Header.Get("X-Request-Id")
	io.Copy(io.Discard, unmatchedResp.Body)
	unmatchedResp.Body.Close()
	if unmatchedResp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("method mismatch status=%d, want 405", unmatchedResp.StatusCode)
	}
	parseTimingServerTiming(t, unmatchedResp.Header.Get("Server-Timing"))
	unmatchedLog := logs.findRequestLog(t, unmatchedReqID, 3*time.Second)
	if unmatchedLog["route"] != "unmatched" || unmatchedLog["method"] != "DELETE" || mustTimingInt(t, unmatchedLog, "status") != http.StatusMethodNotAllowed {
		t.Fatalf("unexpected unmatched log: %+v", unmatchedLog)
	}

	// 4. Concurrent real requests keep per-request DB aggregates isolated and request IDs distinct.
	const concurrency = 4
	type loginResult struct {
		requestID string
		status    int
		err       error
	}
	results := make([]loginResult, concurrency)
	var wg sync.WaitGroup
	for i := range concurrency {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			payload, _ := json.Marshal(map[string]string{
				"username": h.AdminUsername,
				"password": h.AdminPassword,
			})
			req, err := http.NewRequest(http.MethodPost, h.BaseURL()+"/api/v1/auth/login", bytes.NewReader(payload))
			if err != nil {
				results[idx].err = err
				return
			}
			req.Header.Set("Content-Type", "application/json")
			resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
			if err != nil {
				results[idx].err = err
				return
			}
			io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
			results[idx] = loginResult{requestID: resp.Header.Get("X-Request-Id"), status: resp.StatusCode}
		}(i)
	}
	wg.Wait()
	seenRequestIDs := make(map[string]bool, concurrency)
	for i, res := range results {
		if res.err != nil {
			t.Fatalf("concurrent login %d failed: %v", i, res.err)
		}
		if res.status != http.StatusOK || res.requestID == "" {
			t.Fatalf("concurrent login %d status=%d request_id=%q", i, res.status, res.requestID)
		}
		if seenRequestIDs[res.requestID] {
			t.Fatalf("duplicate request_id %q across concurrent login requests", res.requestID)
		}
		seenRequestIDs[res.requestID] = true
		rec := logs.findRequestLog(t, res.requestID, 3*time.Second)
		if rec["route"] != "/api/v1/auth/login" || rec["method"] != "POST" || mustTimingInt(t, rec, "status") != http.StatusOK {
			t.Fatalf("unexpected concurrent login log %d: %+v", i, rec)
		}
		if rec["canceled"] != false || rec["db_queries"].(float64) < 1 {
			t.Fatalf("concurrent login %d missing isolated DB tracing: %+v", i, rec)
		}
		assertNoTimingLeak(t, rec, h.AdminPassword)
	}

	// 5. Real Panel Ops /metrics exposes the HTTP histogram with finite labels/buckets.
	panelFams := scrapeMetricsWithToken(t, h.OpsURL(), "")
	assertLowCardinalityMetrics(t, "panel", panelFams)
	loginMetric := findMetric(panelFams, "simulsys_http_request_duration_seconds", map[string]string{
		"route":  "/api/v1/auth/login",
		"method": "POST",
	})
	if loginMetric == nil || loginMetric.GetHistogram().GetSampleCount() < concurrency {
		t.Fatalf("expected login HTTP histogram with >=%d samples, got %v", concurrency, loginMetric)
	}
	problemMetric := findMetric(panelFams, "simulsys_http_request_duration_seconds", map[string]string{
		"route":  "/api/v1/problems/{problem_id}",
		"method": "GET",
	})
	if problemMetric == nil || problemMetric.GetHistogram().GetSampleCount() < 1 {
		t.Fatalf("expected grouped problem_id HTTP histogram, got %v", problemMetric)
	}
	if got := len(problemMetric.GetHistogram().GetBucket()); got < 13 {
		t.Fatalf("HTTP histogram buckets = %d, want at least 13", got)
	}
	for _, mf := range panelFams {
		for _, m := range mf.GetMetric() {
			for _, lp := range m.GetLabel() {
				if lp.GetName() != "route" {
					continue
				}
				for _, forbidden := range []string{secretPath, secretQuery, "spasecretquery", "?", "secret-link"} {
					if strings.Contains(lp.GetValue(), forbidden) {
						t.Fatalf("metric %q route label leaked %q: %q", mf.GetName(), forbidden, lp.GetValue())
					}
				}
			}
		}
	}
	if strings.Contains(logs.String(), h.AdminPassword) {
		t.Fatalf("Panel logs leaked admin password")
	}
}
