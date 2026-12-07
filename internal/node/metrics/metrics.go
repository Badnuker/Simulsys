package metrics

import (
	"net/http"
	"strings"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	dto "github.com/prometheus/client_model/go"
)

// PluginCircuitSample describes one enabled plugin's live circuit-breaker state for Prometheus export.
type PluginCircuitSample struct {
	PluginID      string
	PluginVersion string
	CircuitState  string // "closed", "half_open", "open"
}

// Collectors supplies live pull-based callbacks scraped on Judge Node GET /metrics.
type Collectors struct {
	CacheBytesUsed func() uint64
	CacheBytesFree func() uint64
	PluginCircuits func() []PluginCircuitSample
}

// Registry owns Judge Node's isolated Prometheus registry and low-cardinality ADR-0010 metrics.
type Registry struct {
	reg *prometheus.Registry

	sandboxExecutionsTotal  *prometheus.CounterVec
	sandboxDurationSeconds  *prometheus.HistogramVec
	cacheHitsTotal          prometheus.Counter
	cacheMissesTotal        prometheus.Counter
	pluginRestartsTotal     *prometheus.CounterVec
}

// NewRegistry creates an isolated prometheus.Registry for Judge Node without touching prometheus.DefaultRegisterer.
func NewRegistry(c Collectors) *Registry {
	reg := prometheus.NewRegistry()

	r := &Registry{
		reg: reg,
		sandboxExecutionsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "simulsys_sandbox_executions_total",
			Help: "Total sandbox process executions on this Judge Node grouped by sandbox_profile and outcome.",
		}, []string{"sandbox_profile", "outcome"}),
		sandboxDurationSeconds: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Name:    "simulsys_sandbox_duration_seconds",
			Help:    "Wall-clock duration of sandbox executions grouped by sandbox_profile.",
			Buckets: []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10, 30, 60},
		}, []string{"sandbox_profile"}),
		cacheHitsTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "simulsys_cache_hits_total",
			Help: "Total local CAS/cache hits when materializing Work Unit input artifacts.",
		}),
		cacheMissesTotal: prometheus.NewCounter(prometheus.CounterOpts{
			Name: "simulsys_cache_misses_total",
			Help: "Total cache misses requiring HTTP download from Panel when materializing input artifacts.",
		}),
		pluginRestartsTotal: prometheus.NewCounterVec(prometheus.CounterOpts{
			Name: "simulsys_plugin_restarts_total",
			Help: "Total supervised external Problem Plugin restarts grouped by plugin_id and plugin_version.",
		}, []string{"plugin_id", "plugin_version"}),
	}

	reg.MustRegister(
		r.sandboxExecutionsTotal,
		r.sandboxDurationSeconds,
		r.cacheHitsTotal,
		r.cacheMissesTotal,
		r.pluginRestartsTotal,
		&nodePullCollector{collectors: c},
	)
	return r
}

// RecordSandboxExecution records one sandbox process execution count and duration.
func (r *Registry) RecordSandboxExecution(profile, outcome string, duration time.Duration) {
	if r == nil {
		return
	}
	profile = strings.TrimSpace(profile)
	if profile == "" {
		profile = "precision_sandbox"
	}
	outcome = strings.TrimSpace(outcome)
	if outcome == "" {
		outcome = "unknown"
	}
	if duration < 0 {
		duration = 0
	}
	r.sandboxExecutionsTotal.WithLabelValues(profile, outcome).Inc()
	r.sandboxDurationSeconds.WithLabelValues(profile).Observe(duration.Seconds())
}

// IncCacheHit increments simulsys_cache_hits_total.
func (r *Registry) IncCacheHit() {
	if r == nil {
		return
	}
	r.cacheHitsTotal.Inc()
}

// IncCacheMiss increments simulsys_cache_misses_total.
func (r *Registry) IncCacheMiss() {
	if r == nil {
		return
	}
	r.cacheMissesTotal.Inc()
}

// InitPluginRestartCounter initializes the restart counter series at 0 for a supervised plugin.
func (r *Registry) InitPluginRestartCounter(pluginID, pluginVersion string) {
	if r == nil {
		return
	}
	r.pluginRestartsTotal.WithLabelValues(pluginID, pluginVersion).Add(0)
}

// IncPluginRestart increments simulsys_plugin_restarts_total{plugin_id, plugin_version}.
func (r *Registry) IncPluginRestart(pluginID, pluginVersion string) {
	if r == nil {
		return
	}
	r.pluginRestartsTotal.WithLabelValues(pluginID, pluginVersion).Inc()
}

// Handler returns the Prometheus HTTP scrape handler bound exclusively to this isolated registry.
func (r *Registry) Handler() http.Handler {
	return promhttp.HandlerFor(r.reg, promhttp.HandlerOpts{})
}

// Gather collects all metric families from this isolated registry.
func (r *Registry) Gather() ([]*dto.MetricFamily, error) {
	return r.reg.Gather()
}

// EncodeCircuitState converts circuit breaker state strings to ADR-0010 numeric values:
// 0 = closed, 1 = half_open, 2 = open.
func EncodeCircuitState(state string) float64 {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "half_open":
		return 1
	case "open":
		return 2
	default:
		return 0
	}
}

type nodePullCollector struct {
	collectors Collectors
}

var (
	descCacheBytesUsed = prometheus.NewDesc(
		"simulsys_cache_bytes_used",
		"Current bytes used in Judge Node's local working/cache directory.",
		nil, nil,
	)
	descCacheBytesFree = prometheus.NewDesc(
		"simulsys_cache_bytes_free",
		"Available free filesystem bytes on Judge Node's working/cache volume.",
		nil, nil,
	)
	descPluginCircuitState = prometheus.NewDesc(
		"simulsys_plugin_circuit_state",
		"Problem Plugin circuit-breaker state (0=closed, 1=half_open, 2=open).",
		[]string{"plugin_id", "plugin_version"}, nil,
	)
)

func (c *nodePullCollector) Describe(ch chan<- *prometheus.Desc) {
	ch <- descCacheBytesUsed
	ch <- descCacheBytesFree
	ch <- descPluginCircuitState
}

func (c *nodePullCollector) Collect(ch chan<- prometheus.Metric) {
	var used uint64
	if c.collectors.CacheBytesUsed != nil {
		used = c.collectors.CacheBytesUsed()
	}
	ch <- prometheus.MustNewConstMetric(descCacheBytesUsed, prometheus.GaugeValue, float64(used))

	var free uint64
	if c.collectors.CacheBytesFree != nil {
		free = c.collectors.CacheBytesFree()
	}
	ch <- prometheus.MustNewConstMetric(descCacheBytesFree, prometheus.GaugeValue, float64(free))

	if c.collectors.PluginCircuits != nil {
		for _, p := range c.collectors.PluginCircuits() {
			ch <- prometheus.MustNewConstMetric(
				descPluginCircuitState,
				prometheus.GaugeValue,
				EncodeCircuitState(p.CircuitState),
				p.PluginID,
				p.PluginVersion,
			)
		}
	}
}
