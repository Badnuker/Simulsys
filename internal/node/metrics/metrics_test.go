package metrics

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"
)

var forbiddenHighCardinalityLabels = map[string]struct{}{
	"submission_id": {},
	"evaluation_id": {},
	"work_unit_id":  {},
	"problem_id":    {},
	"user_id":       {},
	"assessment_id": {},
	"lease_id":      {},
}

func TestNodeRegistry_IsolatedAndLowCardinality(t *testing.T) {
	reg := NewRegistry(Collectors{
		CacheBytesUsed: func() uint64 { return 4096 },
		CacheBytesFree: func() uint64 { return 1024 * 1024 * 1024 },
		PluginCircuits: func() []PluginCircuitSample {
			return []PluginCircuitSample{
				{PluginID: "builtin.objective", PluginVersion: "1.0.0", CircuitState: "closed"},
				{PluginID: "plugin.oi_coding", PluginVersion: "1.0.0", CircuitState: "half_open"},
				{PluginID: "plugin.flaky", PluginVersion: "1.0.0", CircuitState: "open"},
			}
		},
	})

	reg.RecordSandboxExecution("precision_sandbox", "ok", 120*time.Millisecond)
	reg.RecordSandboxExecution("precision_sandbox", "tle", 1000*time.Millisecond)
	reg.IncCacheHit()
	reg.IncCacheMiss()
	reg.InitPluginRestartCounter("plugin.oi_coding", "1.0.0")
	reg.IncPluginRestart("plugin.oi_coding", "1.0.0")

	// Verify isolation: nothing leaked into prometheus.DefaultGatherer.
	defaultFams, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather default registry: %v", err)
	}
	for _, mf := range defaultFams {
		if len(mf.GetName()) >= 9 && mf.GetName()[:9] == "simulsys_" {
			t.Fatalf("metric %q leaked into global DefaultRegisterer", mf.GetName())
		}
	}

	rr := httptest.NewRecorder()
	reg.Handler().ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rr.Code)
	}

	parser := expfmt.NewTextParser(model.UTF8Validation)
	fams, err := parser.TextToMetricFamilies(rr.Body)
	if err != nil {
		t.Fatalf("parse prometheus output: %v", err)
	}

	required := []string{
		"simulsys_sandbox_executions_total",
		"simulsys_sandbox_duration_seconds",
		"simulsys_cache_bytes_used",
		"simulsys_cache_bytes_free",
		"simulsys_cache_hits_total",
		"simulsys_cache_misses_total",
		"simulsys_plugin_restarts_total",
		"simulsys_plugin_circuit_state",
	}
	for _, name := range required {
		if _, ok := fams[name]; !ok {
			t.Errorf("missing required node metric family %q", name)
		}
	}

	// Verify circuit state numeric encoding: 0=closed, 1=half_open, 2=open.
	circuitMF := fams["simulsys_plugin_circuit_state"]
	gotCircuits := make(map[string]float64)
	for _, m := range circuitMF.GetMetric() {
		var pid string
		for _, lp := range m.GetLabel() {
			if lp.GetName() == "plugin_id" {
				pid = lp.GetValue()
			}
		}
		gotCircuits[pid] = m.GetGauge().GetValue()
	}
	if gotCircuits["builtin.objective"] != 0 || gotCircuits["plugin.oi_coding"] != 1 || gotCircuits["plugin.flaky"] != 2 {
		t.Fatalf("unexpected circuit state values: %+v", gotCircuits)
	}

	for name, mf := range fams {
		for _, m := range mf.GetMetric() {
			for _, lp := range m.GetLabel() {
				if _, bad := forbiddenHighCardinalityLabels[lp.GetName()]; bad {
					t.Errorf("metric %q exports forbidden high-cardinality label %q", name, lp.GetName())
				}
			}
		}
	}
}
