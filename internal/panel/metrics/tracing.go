package metrics

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Fixed safe route labels for Panel requests that do not map to a registered route template.
const (
	RouteFallback  = "fallback"
	RouteUnmatched = "unmatched"
	MethodOther    = "OTHER"
)

type requestScopeKey struct{}

type queryStartKey struct{}
type batchStartKey struct{}
type copyFromStartKey struct{}
type acquireStartKey struct{}

// RequestScopeSnapshot is a point-in-time view of a single HTTP request's traced DB work.
type RequestScopeSnapshot struct {
	DBQueries  int64
	DBDuration time.Duration
	PoolWait   time.Duration
}

// RequestScope aggregates pgx query and pool-acquisition metrics for one HTTP request.
// All fields are atomic so concurrent queries inside a single request stay race-free, while
// each request carries its own scope in context so concurrent requests never share aggregates.
type RequestScope struct {
	dbQueries     atomic.Int64
	dbNanos       atomic.Int64
	poolWaitNanos atomic.Int64
}

// NewRequestScope creates an empty per-request tracing scope.
func NewRequestScope() *RequestScope {
	return &RequestScope{}
}

// WithRequestScope returns a context carrying scope for downstream pgx tracing.
func WithRequestScope(ctx context.Context, scope *RequestScope) context.Context {
	if scope == nil {
		return ctx
	}
	return context.WithValue(ctx, requestScopeKey{}, scope)
}

// RequestScopeFromContext retrieves the per-request tracing scope, or nil outside a traced request.
func RequestScopeFromContext(ctx context.Context) *RequestScope {
	if ctx == nil {
		return nil
	}
	scope, _ := ctx.Value(requestScopeKey{}).(*RequestScope)
	return scope
}

// Snapshot returns the current aggregated DB metrics for this request scope.
func (s *RequestScope) Snapshot() RequestScopeSnapshot {
	if s == nil {
		return RequestScopeSnapshot{}
	}
	return RequestScopeSnapshot{
		DBQueries:  s.dbQueries.Load(),
		DBDuration: time.Duration(s.dbNanos.Load()),
		PoolWait:   time.Duration(s.poolWaitNanos.Load()),
	}
}

func (s *RequestScope) addQuery(d time.Duration) {
	if s == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	s.dbQueries.Add(1)
	s.dbNanos.Add(int64(d))
}

func (s *RequestScope) addPoolWait(d time.Duration) {
	if s == nil {
		return
	}
	if d < 0 {
		d = 0
	}
	s.poolWaitNanos.Add(int64(d))
}

// PGXTracer implements pgx query/batch/copy tracing and pgxpool acquire tracing.
// It only reads SQL/args-free timing data and never logs or stores SQL text or arguments.
type PGXTracer struct{}

// NewPGXTracer creates a tracer suitable for pgxpool.Config.ConnConfig.Tracer.
func NewPGXTracer() *PGXTracer {
	return &PGXTracer{}
}

var (
	_ pgx.QueryTracer       = (*PGXTracer)(nil)
	_ pgx.BatchTracer       = (*PGXTracer)(nil)
	_ pgx.CopyFromTracer    = (*PGXTracer)(nil)
	_ pgxpool.AcquireTracer = (*PGXTracer)(nil)
)

// TraceQueryStart records the query start time only when the context belongs to a traced request.
func (t *PGXTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	if RequestScopeFromContext(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, queryStartKey{}, time.Now())
}

// TraceQueryEnd records query count and elapsed duration for a traced request.
func (t *PGXTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryEndData) {
	scope := RequestScopeFromContext(ctx)
	if scope == nil {
		return
	}
	start, _ := ctx.Value(queryStartKey{}).(time.Time)
	if start.IsZero() {
		scope.addQuery(0)
		return
	}
	scope.addQuery(time.Since(start))
}

// TraceBatchStart records batch start time for fallback duration when a query read start is absent.
func (t *PGXTracer) TraceBatchStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceBatchStartData) context.Context {
	if RequestScopeFromContext(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, batchStartKey{}, time.Now())
}

// TraceBatchQuery counts each batch query and records its elapsed duration.
func (t *PGXTracer) TraceBatchQuery(ctx context.Context, _ *pgx.Conn, data pgx.TraceBatchQueryData) {
	scope := RequestScopeFromContext(ctx)
	if scope == nil {
		return
	}
	start := data.ReadStartTime
	if start.IsZero() {
		start, _ = ctx.Value(batchStartKey{}).(time.Time)
	}
	if start.IsZero() {
		scope.addQuery(0)
		return
	}
	scope.addQuery(time.Since(start))
}

// TraceBatchEnd is a no-op; per-query timing is recorded in TraceBatchQuery.
func (t *PGXTracer) TraceBatchEnd(context.Context, *pgx.Conn, pgx.TraceBatchEndData) {}

// TraceCopyFromStart records copy start time only for traced requests.
func (t *PGXTracer) TraceCopyFromStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceCopyFromStartData) context.Context {
	if RequestScopeFromContext(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, copyFromStartKey{}, time.Now())
}

// TraceCopyFromEnd records one query and elapsed duration for a copy operation.
func (t *PGXTracer) TraceCopyFromEnd(ctx context.Context, _ *pgx.Conn, _ pgx.TraceCopyFromEndData) {
	scope := RequestScopeFromContext(ctx)
	if scope == nil {
		return
	}
	start, _ := ctx.Value(copyFromStartKey{}).(time.Time)
	if start.IsZero() {
		scope.addQuery(0)
		return
	}
	scope.addQuery(time.Since(start))
}

// TraceAcquireStart records the connection pool acquisition start time for a traced request.
func (t *PGXTracer) TraceAcquireStart(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireStartData) context.Context {
	if RequestScopeFromContext(ctx) == nil {
		return ctx
	}
	return context.WithValue(ctx, acquireStartKey{}, time.Now())
}

// TraceAcquireEnd records cumulative pool acquisition wait, including failed/canceled acquires.
func (t *PGXTracer) TraceAcquireEnd(ctx context.Context, _ *pgxpool.Pool, _ pgxpool.TraceAcquireEndData) {
	scope := RequestScopeFromContext(ctx)
	if scope == nil {
		return
	}
	start, _ := ctx.Value(acquireStartKey{}).(time.Time)
	if start.IsZero() {
		return
	}
	scope.addPoolWait(time.Since(start))
}

// NormalizeHTTPMethod bounds arbitrary request methods to a small finite label set.
func NormalizeHTTPMethod(method string) string {
	switch strings.ToUpper(strings.TrimSpace(method)) {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS", "CONNECT", "TRACE":
		return strings.ToUpper(strings.TrimSpace(method))
	default:
		return MethodOther
	}
}

func normalizeRouteLabel(route string) string {
	route = strings.TrimSpace(route)
	if i := strings.IndexByte(route, '?'); i >= 0 {
		route = strings.TrimSpace(route[:i])
	}
	if route == "" {
		return RouteUnmatched
	}
	return route
}
