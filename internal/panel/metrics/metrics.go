package metrics

import (
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
)

// Canonical Execution Class labels emitted on Panel queue and node credit metrics.
var canonicalExecutionClasses = []string{
	"lightweight",
	"isolated_single",
	"heavy_parallel",
}

// QueueClassSnapshot reports real-time in-memory queue depth and oldest wait duration for one Execution Class.
type QueueClassSnapshot struct {
	Depth             int
	OldestWaitSeconds float64
}

// NodeMetricSample represents a single Judge Node's live online state and credit usage for Prometheus export.
type NodeMetricSample struct {
	NodeID              string
	Online              bool
	State               string // "active", "draining", "offline"
	LightweightAvail    int32
	LightweightUsed     int32
	IsolatedSingleAvail int32
	IsolatedSingleUsed  int32
	HeavyParallelAvail  int32
	HeavyParallelUsed   int32
}

// DBPoolSnapshot mirrors pgxpool.Stat values for deterministic collection and testing.
type DBPoolSnapshot struct {
	AcquiredConns        int32
	IdleConns            int32
	TotalConns           int32
	MaxConns             int32
	ConstructingConns    int32
	AcquireCount         int64
	EmptyAcquireCount    int64
	CanceledAcquireCount int64
	AcquireDuration      time.Duration
}

// PGXPoolStats adapts a live *pgxpool.Pool into a DBPoolSnapshot provider.
func PGXPoolStats(pool *pgxpool.Pool) func() *DBPoolSnapshot {
	return func() *DBPoolSnapshot {
		if pool == nil {
			return nil
		}
		st := pool.Stat()
		if st == nil {
			return nil
		}
		return &DBPoolSnapshot{
			AcquiredConns:        st.AcquiredConns(),
			IdleConns:            st.IdleConns(),
			TotalConns:           st.TotalConns(),
			MaxConns:             st.MaxConns(),
			ConstructingConns:    st.ConstructingConns(),
			AcquireCount:         st.AcquireCount(),
			EmptyAcquireCount:    st.EmptyAcquireCount(),
			CanceledAcquireCount: st.CanceledAcquireCount(),
			AcquireDuration:      st.AcquireDuration(),
		}
	}
}

// Collectors supplies live pull-based callbacks scraped on GET /metrics.
type Collectors struct {
	QueueSnapshot    func() map[string]QueueClassSnapshot
	NodeMetrics      func() []NodeMetricSample
	UnmatchableCount func() int
	DBPoolStats      func() *DBPoolSnapshot
}

// Registry owns Panel's isolated Prometheus registry and low-cardinality metrics.
type Registry struct {
	reg *prometheus.Registry

	queueWaitSeconds           *prometheus.HistogramVec
	evaluationsTotal           *prometheus.CounterVec
	evaluationDurationSeconds  *prometheus.HistogramVec
	blobGCRunsTotal            *prometheus.CounterVec
	httpRequestDurationSeconds *prometheus.HistogramVec
}

// NewRegistry creates an isolated prometheus.Registry for Panel without touching prometheus.DefaultRegisterer.
func NewRegistry(c Collectors) *Registry {
	reg := prometheus.NewRegistry()

	r := &Registry{
		reg: reg,
		queueWaitSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "simulsys_queue_wait_seconds",
			Help:    "Time Work Units spent waiting in Panel's in-memory scheduler queue before dispatch.",
			Buckets: prometheus.DefBuckets,
		}, []string{"execution_class"}),
		evaluationsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "simulsys_evaluations_total",
			Help: "Total finalized Evaluations grouped by Problem Plugin ID and top-level Verdict.",
		}, []string{"plugin_id", "verdict"}),
		evaluationDurationSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "simulsys_evaluation_duration_seconds",
			Help:    "End-to-end Evaluation wall-clock duration from creation to terminal completion.",
			Buckets: []float64{0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60, 120, 300},
		}, []string{"plugin_id"}),
		blobGCRunsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "simulsys_blob_gc_runs_total",
			Help: "Total BlobStore Mark-and-Sweep GC executions grouped by outcome.",
		}, []string{"outcome"}),
		httpRequestDurationSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "simulsys_http_request_duration_seconds",
			Help:    "Panel business/data plane HTTP request duration grouped by normalized route template and bounded method.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60},
		}, []string{"route", "method"}),
	}

	reg.MustRegister(
		r.queueWaitSeconds,
		r.evaluationsTotal,
		r.evaluationDurationSeconds,
		r.blobGCRunsTotal,
		r.httpRequestDurationSeconds,
		&panelPullCollector{collectors: c},
	)
	return r
}

// ObserveQueueWait records how long a Work Unit waited before dispatch.
func (r *Registry) ObserveQueueWait(executionClass string, wait time.Duration) {
	if r == nil {
		return
	}
	if wait < 0 {
		wait = 0
	}
	r.queueWaitSeconds.WithLabelValues(normalizeExecutionClass(executionClass)).Observe(wait.Seconds())
}

// RecordEvaluation increments simulsys_evaluations_total and observes simulsys_evaluation_duration_seconds.
func (r *Registry) RecordEvaluation(pluginID, verdict string, duration time.Duration) {
	if r == nil {
		return
	}
	pluginID = strings.TrimSpace(pluginID)
	if pluginID == "" {
		pluginID = "unknown"
	}
	verdict = strings.TrimSpace(verdict)
	if verdict == "" {
		verdict = "unknown"
	}
	if duration < 0 {
		duration = 0
	}
	r.evaluationsTotal.WithLabelValues(pluginID, verdict).Inc()
	r.evaluationDurationSeconds.WithLabelValues(pluginID).Observe(duration.Seconds())
}

// IncBlobGCRun increments simulsys_blob_gc_runs_total{outcome}.
func (r *Registry) IncBlobGCRun(outcome string) {
	if r == nil {
		return
	}
	outcome = strings.TrimSpace(outcome)
	if outcome == "" {
		outcome = "unknown"
	}
	r.blobGCRunsTotal.WithLabelValues(outcome).Inc()
}

// ObserveHTTPRequest records a business/data plane HTTP request duration for a finite route label
// and bounded HTTP method. Raw paths, query strings, and other unbounded values must never be passed.
func (r *Registry) ObserveHTTPRequest(route, method string, duration time.Duration) {
	if r == nil {
		return
	}
	route = normalizeRouteLabel(route)
	method = NormalizeHTTPMethod(method)
	if duration < 0 {
		duration = 0
	}
	r.httpRequestDurationSeconds.WithLabelValues(route, method).Observe(duration.Seconds())
}

// Handler returns the Prometheus HTTP scrape handler bound exclusively to this isolated registry.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{})
}

// Gather collects all metric families from this isolated registry.
func (r *Registry) Gather() ([]*dto.MetricFamily, error) {
	return r.reg.Gather()
}

func normalizeExecutionClass(c string) string {
	switch strings.TrimSpace(c) {
	case "lightweight", "isolated_single", "heavy_parallel":
		return strings.TrimSpace(c)
	default:
		return "lightweight"
	}
}

type panelPullCollector struct {
	collectors Collectors
}

var (
	descQueueDepth = prometheus.NewDesc(
		"simulsys_queue_depth",
		"Current number of queued Work Units in Panel's in-memory scheduler queue per Execution Class.",
		[]string{"execution_class"}, nil,
	)
	descNodeCreditsAvailable = prometheus.NewDesc(
		"simulsys_node_credits_available",
		"Currently available scheduling credits reported by each online Judge Node per Execution Class.",
		[]string{"node_id", "execution_class"}, nil,
	)
	descNodeCreditsUsed = prometheus.NewDesc(
		"simulsys_node_credits_used",
		"Currently used scheduling credits on each online Judge Node per Execution Class.",
		[]string{"node_id", "execution_class"}, nil,
	)
	descNodeOnline = prometheus.NewDesc(
		"simulsys_node_online",
		"Judge Node online status (1=online, 0=offline) labeled by node_id and state.",
		[]string{"node_id", "state"}, nil,
	)
	descPendingUnmatchable = prometheus.NewDesc(
		"simulsys_pending_unmatchable_evaluations",
		"Current number of queued Work Units/Evaluations waiting with no compatible online Judge Node.",
		nil, nil,
	)
	descDBAcquiredConns = prometheus.NewDesc(
		"simulsys_db_pool_acquired_conns",
		"Number of currently acquired PostgreSQL connections in Panel's pgxpool.",
		nil, nil,
	)
	descDBIdleConns = prometheus.NewDesc(
		"simulsys_db_pool_idle_conns",
		"Number of currently idle PostgreSQL connections in Panel's pgxpool.",
		nil, nil,
	)
	descDBTotalConns = prometheus.NewDesc(
		"simulsys_db_pool_total_conns",
		"Total PostgreSQL connections currently managed by Panel's pgxpool.",
		nil, nil,
	)
	descDBMaxConns = prometheus.NewDesc(
		"simulsys_db_pool_max_conns",
		"Maximum configured PostgreSQL connections in Panel's pgxpool.",
		nil, nil,
	)
	descDBConstructingConns = prometheus.NewDesc(
		"simulsys_db_pool_constructing_conns",
		"Number of PostgreSQL connections currently being constructed by Panel's pgxpool.",
		nil, nil,
	)
	descDBAcquireCountTotal = prometheus.NewDesc(
		"simulsys_db_pool_acquire_count_total",
		"Cumulative count of successful connection acquires from Panel's pgxpool.",
		nil, nil,
	)
	descDBEmptyAcquireCountTotal = prometheus.NewDesc(
		"simulsys_db_pool_empty_acquire_count_total",
		"Cumulative count of acquires that waited for a connection from an empty pool.",
		nil, nil,
	)
	descDBCanceledAcquireCountTotal = prometheus.NewDesc(
		"simulsys_db_pool_canceled_acquire_count_total",
		"Cumulative count of connection acquires canceled before completion.",
		nil, nil,
	)
	descDBAcquireDurationSecondsTotal = prometheus.NewDesc(
		"simulsys_db_pool_acquire_duration_seconds_total",
		"Cumulative time spent acquiring PostgreSQL connections from Panel's pgxpool.",
		nil, nil,
	)
)

func (c *panelPullCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- descQueueDepth
	ch <- descNodeCreditsAvailable
	ch <- descNodeCreditsUsed
	ch <- descNodeOnline
	ch <- descPendingUnmatchable
	ch <- descDBAcquiredConns
	ch <- descDBIdleConns
	ch <- descDBTotalConns
	ch <- descDBMaxConns
	ch <- descDBConstructingConns
	ch <- descDBAcquireCountTotal
	ch <- descDBEmptyAcquireCountTotal
	ch <- descDBCanceledAcquireCountTotal
	ch <- descDBAcquireDurationSecondsTotal
}

func (c *panelPullCollector) Collect(ch chan<- prometheus.Metric) {
	// 1. Queue depth per Execution Class (always emit all 3 classes).
	var snap map[string]QueueClassSnapshot
	if c.collectors.QueueSnapshot != nil {
		snap = c.collectors.QueueSnapshot()
	}
	for _, cls := range canonicalExecutionClasses {
		depth := 0
		if snap != nil {
			depth = snap[cls].Depth
		}
		ch <- prometheus.MustNewConstMetric(descQueueDepth, prometheus.GaugeValue, float64(depth), cls)
	}

	// 2. Node online & credit metrics.
	if c.collectors.NodeMetrics != nil {
		for _, n := range c.collectors.NodeMetrics() {
			onlineVal := 0.0
			if n.Online {
				onlineVal = 1.0
			}
			state := n.State
			if state == "" {
				if n.Online {
					state = "active"
				} else {
					state = "offline"
				}
			}
			ch <- prometheus.MustNewConstMetric(descNodeOnline, prometheus.GaugeValue, onlineVal, n.NodeID, state)
			if n.Online {
				ch <- prometheus.MustNewConstMetric(descNodeCreditsAvailable, prometheus.GaugeValue, float64(n.LightweightAvail), n.NodeID, "lightweight")
				ch <- prometheus.MustNewConstMetric(descNodeCreditsUsed, prometheus.GaugeValue, float64(n.LightweightUsed), n.NodeID, "lightweight")
				ch <- prometheus.MustNewConstMetric(descNodeCreditsAvailable, prometheus.GaugeValue, float64(n.IsolatedSingleAvail), n.NodeID, "isolated_single")
				ch <- prometheus.MustNewConstMetric(descNodeCreditsUsed, prometheus.GaugeValue, float64(n.IsolatedSingleUsed), n.NodeID, "isolated_single")
				ch <- prometheus.MustNewConstMetric(descNodeCreditsAvailable, prometheus.GaugeValue, float64(n.HeavyParallelAvail), n.NodeID, "heavy_parallel")
				ch <- prometheus.MustNewConstMetric(descNodeCreditsUsed, prometheus.GaugeValue, float64(n.HeavyParallelUsed), n.NodeID, "heavy_parallel")
			}
		}
	}

	// 3. Pending unmatchable evaluations.
	unmatchable := 0
	if c.collectors.UnmatchableCount != nil {
		unmatchable = c.collectors.UnmatchableCount()
	}
	ch <- prometheus.MustNewConstMetric(descPendingUnmatchable, prometheus.GaugeValue, float64(unmatchable))

	// 4. PostgreSQL pgxpool stats.
	if c.collectors.DBPoolStats != nil {
		if st := c.collectors.DBPoolStats(); st != nil {
			ch <- prometheus.MustNewConstMetric(descDBAcquiredConns, prometheus.GaugeValue, float64(st.AcquiredConns))
			ch <- prometheus.MustNewConstMetric(descDBIdleConns, prometheus.GaugeValue, float64(st.IdleConns))
			ch <- prometheus.MustNewConstMetric(descDBTotalConns, prometheus.GaugeValue, float64(st.TotalConns))
			ch <- prometheus.MustNewConstMetric(descDBMaxConns, prometheus.GaugeValue, float64(st.MaxConns))
			ch <- prometheus.MustNewConstMetric(descDBConstructingConns, prometheus.GaugeValue, float64(st.ConstructingConns))
			ch <- prometheus.MustNewConstMetric(descDBAcquireCountTotal, prometheus.CounterValue, float64(st.AcquireCount))
			ch <- prometheus.MustNewConstMetric(descDBEmptyAcquireCountTotal, prometheus.CounterValue, float64(st.EmptyAcquireCount))
			ch <- prometheus.MustNewConstMetric(descDBCanceledAcquireCountTotal, prometheus.CounterValue, float64(st.CanceledAcquireCount))
			ch <- prometheus.MustNewConstMetric(descDBAcquireDurationSecondsTotal, prometheus.CounterValue, st.AcquireDuration.Seconds())
		}
	}
}
