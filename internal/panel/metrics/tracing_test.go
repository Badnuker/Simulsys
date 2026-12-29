package metrics

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	dto "github.com/prometheus/client_model/go"
)

func TestPGXTracer_ConcurrentRequestScopeIsolation(t *testing.T) {
	tracer := NewPGXTracer()
	scopeA := NewRequestScope()
	scopeB := NewRequestScope()
	ctxA := WithRequestScope(context.Background(), scopeA)
	ctxB := WithRequestScope(context.Background(), scopeB)

	var wg sync.WaitGroup
	worker := func(ctx context.Context, queries, acquires int) {
		defer wg.Done()
		for range queries {
			qctx := tracer.TraceQueryStart(ctx, nil, pgx.TraceQueryStartData{SQL: "SELECT secret_value FROM hidden_table"})
			time.Sleep(2 * time.Millisecond)
			tracer.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})
		}
		for range acquires {
			actx := tracer.TraceAcquireStart(ctx, nil, pgxpool.TraceAcquireStartData{})
			time.Sleep(2 * time.Millisecond)
			tracer.TraceAcquireEnd(actx, nil, pgxpool.TraceAcquireEndData{})
		}
	}
	wg.Add(2)
	go worker(ctxA, 3, 2)
	go worker(ctxB, 1, 1)
	wg.Wait()

	snapA := scopeA.Snapshot()
	snapB := scopeB.Snapshot()
	if snapA.DBQueries != 3 {
		t.Fatalf("scope A db_queries = %d, want 3", snapA.DBQueries)
	}
	if snapB.DBQueries != 1 {
		t.Fatalf("scope B db_queries = %d, want 1", snapB.DBQueries)
	}
	if snapA.DBDuration <= 0 || snapB.DBDuration <= 0 {
		t.Fatalf("expected positive db durations, got A=%v B=%v", snapA.DBDuration, snapB.DBDuration)
	}
	if snapA.PoolWait <= 0 || snapB.PoolWait <= 0 {
		t.Fatalf("expected positive pool waits, got A=%v B=%v", snapA.PoolWait, snapB.PoolWait)
	}
	// Scheduling order does not imply duration order. Updating one scope must
	// leave the other unchanged even when both used the same tracer.
	tracer.TraceQueryEnd(tracer.TraceQueryStart(ctxA, nil, pgx.TraceQueryStartData{}), nil, pgx.TraceQueryEndData{})
	if scopeA.Snapshot().DBQueries != 4 || scopeB.Snapshot() != snapB {
		t.Fatal("an additional query changed the wrong request scope")
	}
}

func TestPGXTracer_UnscopedContextsBatchAndCopyFrom(t *testing.T) {
	tracer := NewPGXTracer()
	background := context.Background()
	qctx := tracer.TraceQueryStart(background, nil, pgx.TraceQueryStartData{})
	tracer.TraceQueryEnd(qctx, nil, pgx.TraceQueryEndData{})
	actx := tracer.TraceAcquireStart(background, nil, pgxpool.TraceAcquireStartData{})
	tracer.TraceAcquireEnd(actx, nil, pgxpool.TraceAcquireEndData{})

	if snap := RequestScopeFromContext(background); snap != nil {
		t.Fatalf("background context unexpectedly has scope %+v", snap)
	}
	var nilScope *RequestScope
	if snap := nilScope.Snapshot(); snap != (RequestScopeSnapshot{}) {
		t.Fatalf("nil scope snapshot = %+v, want zero", snap)
	}

	scope := NewRequestScope()
	ctx := WithRequestScope(context.Background(), scope)

	bctx := tracer.TraceBatchStart(ctx, nil, pgx.TraceBatchStartData{})
	time.Sleep(2 * time.Millisecond)
	tracer.TraceBatchQuery(bctx, nil, pgx.TraceBatchQueryData{SQL: "UPDATE t SET x = $1"})
	tracer.TraceBatchQuery(bctx, nil, pgx.TraceBatchQueryData{ReadStartTime: time.Now().Add(-time.Millisecond)})
	tracer.TraceBatchEnd(bctx, nil, pgx.TraceBatchEndData{})

	cctx := tracer.TraceCopyFromStart(ctx, nil, pgx.TraceCopyFromStartData{})
	time.Sleep(2 * time.Millisecond)
	tracer.TraceCopyFromEnd(cctx, nil, pgx.TraceCopyFromEndData{})

	snap := scope.Snapshot()
	if snap.DBQueries != 3 {
		t.Fatalf("batch(2)+copy_from(1) db_queries = %d, want 3", snap.DBQueries)
	}
	if snap.DBDuration <= 0 {
		t.Fatalf("expected positive aggregate db duration, got %v", snap.DBDuration)
	}
}

func TestRegistry_HTTPRequestHistogramFiniteLabelsAndBuckets(t *testing.T) {
	reg := NewRegistry(Collectors{})
	reg.ObserveHTTPRequest("/api/v1/problems/{problem_id}", "get", 120*time.Millisecond)
	reg.ObserveHTTPRequest("fallback", "GET", 5*time.Millisecond)
	reg.ObserveHTTPRequest("", "BREW", 300*time.Millisecond)
	reg.ObserveHTTPRequest("/api/v1/x?secret=should-not-leak", "DELETE", 10*time.Millisecond)

	fams, err := reg.Gather()
	if err != nil {
		t.Fatalf("gather registry: %v", err)
	}
	var hist *dto.MetricFamily
	for _, mf := range fams {
		if mf.GetName() == "simulsys_http_request_duration_seconds" {
			hist = mf
			break
		}
	}
	if hist == nil {
		t.Fatal("missing simulsys_http_request_duration_seconds metric family")
	}
	if got := len(hist.GetMetric()); got != 4 {
		t.Fatalf("expected 4 label series, got %d", got)
	}

	seen := map[string]bool{}
	for _, m := range hist.GetMetric() {
		labels := map[string]string{}
		for _, lp := range m.GetLabel() {
			labels[lp.GetName()] = lp.GetValue()
			if _, bad := forbiddenHighCardinalityLabels[lp.GetName()]; bad {
				t.Errorf("forbidden high-cardinality label %q", lp.GetName())
			}
		}
		key := labels["route"] + "|" + labels["method"]
		seen[key] = true
		if strings.Contains(labels["route"], "?") || strings.Contains(labels["route"], "secret") {
			t.Errorf("route label leaked raw query/user value: %q", labels["route"])
		}
		if h := m.GetHistogram(); h.GetSampleCount() < 1 {
			t.Errorf("series %s missing sample", key)
		}
		if got := len(m.GetHistogram().GetBucket()); got < 13 {
			t.Errorf("series %s has %d buckets, want at least 13 explicit bounds", key, got)
		}
	}
	for _, want := range []string{
		"/api/v1/problems/{problem_id}|GET",
		"fallback|GET",
		"unmatched|OTHER",
		"/api/v1/x|DELETE",
	} {
		if !seen[want] {
			t.Errorf("missing expected histogram series %q", want)
		}
	}
	// Nil receiver must stay a no-op.
	var nilReg *Registry
	nilReg.ObserveHTTPRequest("/api/v1/x", "GET", time.Second)
}
