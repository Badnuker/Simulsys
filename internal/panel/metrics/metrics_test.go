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

func TestPanelRegistry_IsolatedAndLowCardinality(t *testing.T) {
	reg := NewRegistry(Collectors{
		QueueSnapshot: func() map[string]QueueClassSnapshot {
			return map[string]QueueClassSnapshot{
				"lightweight":     {Depth: 3, OldestWaitSeconds: 12.5},
				"isolated_single": {Depth: 1, OldestWaitSeconds: 4.0},
				"heavy_parallel":  {Depth: 0, OldestWaitSeconds: 0},
			}
		},
		NodeMetrics: func() []NodeMetricSample {
			return []NodeMetricSample{
				{
					NodeID:              "node-1",
					Online:              true,
					State:               "active",
					LightweightAvail:    6,
					LightweightUsed:     2,
					IsolatedSingleAvail: 1,
					IsolatedSingleUsed:  0,
					HeavyParallelAvail:  2,
					HeavyParallelUsed:   0,
				},
			}
		},
		UnmatchableCount: func() int { return 2 },
		DBPoolStats: func() *DBPoolSnapshot {
			return &DBPoolSnapshot{
				AcquiredConns:        2,
				IdleConns:            4,
				TotalConns:           6,
				MaxConns:             20,
				ConstructingConns:    0,
				AcquireCount:         15,
				EmptyAcquireCount:    1,
				CanceledAcquireCount: 0,
				AcquireDuration:      250 * time.Millisecond,
			}
		},
	})

	reg.ObserveQueueWait("lightweight", 1500*time.Millisecond)
	reg.RecordEvaluation("plugin.oi_coding", "Accepted", 3200*time.Millisecond)
	reg.IncBlobGCRun("ok")
	reg.IncBlobGCRun("error")
	reg.ObserveHTTPRequest("/api/v1/problems/{problem_id}", "GET", 25*time.Millisecond)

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

	// Scrape HTTP /metrics and parse with expfmt.
	rr := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/metrics", nil)
	reg.Handler().ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", rr.Code)
	}

	parser := expfmt.NewTextParser(model.UTF8Validation)
	fams, err := parser.TextToMetricFamilies(rr.Body)
	if err != nil {
		t.Fatalf("parse prometheus output: %v", err)
	}

	required := []string{
		"simulsys_queue_depth",
		"simulsys_queue_wait_seconds",
		"simulsys_evaluations_total",
		"simulsys_evaluation_duration_seconds",
		"simulsys_node_credits_available",
		"simulsys_node_credits_used",
		"simulsys_node_online",
		"simulsys_pending_unmatchable_evaluations",
		"simulsys_blob_gc_runs_total",
		"simulsys_http_request_duration_seconds",
		"simulsys_db_pool_acquired_conns",
		"simulsys_db_pool_idle_conns",
		"simulsys_db_pool_total_conns",
		"simulsys_db_pool_max_conns",
	}
	for _, name := range required {
		if _, ok := fams[name]; !ok {
			t.Errorf("missing required metric family %q", name)
		}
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
