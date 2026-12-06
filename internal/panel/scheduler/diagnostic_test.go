package scheduler

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestBuildDiagnosticSummary_BoundedAndOverflowTruncation(t *testing.T) {
	evalID := uuid.New()
	nodeID := uuid.New()
	leaseID := uuid.New()
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	// 1. Small diagnostic fits inline without overflow.
	res1, err := BuildDiagnosticSummary(nil, evalID, &nodeID, &leaseID, 1, failure{
		category: "PLUGIN_TIMEOUT",
		message:  "timed out",
	}, now)
	if err != nil {
		t.Fatalf("BuildDiagnosticSummary small: %v", err)
	}
	if res1.Overflowed || len(res1.InlineJSON) > MaxDiagnosticSummaryBytes {
		t.Fatalf("expected non-overflow diagnostic, overflowed=%v len=%d", res1.Overflowed, len(res1.InlineJSON))
	}

	// 2. Oversized diagnostic (>16 KiB) preserves FullJSON and truncates InlineJSON with Overflow=true and <=3 attempts.
	prev := res1.InlineJSON
	for attempt := 2; attempt <= 5; attempt++ {
		r, err := BuildDiagnosticSummary(prev, evalID, &nodeID, &leaseID, attempt, failure{
			category: "PLUGIN_CRASH",
			message:  strings.Repeat("x", 200),
		}, now.Add(time.Duration(attempt)*time.Second))
		if err != nil {
			t.Fatalf("attempt %d: %v", attempt, err)
		}
		prev = r.InlineJSON
	}

	bigRes, err := BuildDiagnosticSummary(prev, evalID, &nodeID, &leaseID, 6, failure{
		category: "PLUGIN_CRASH",
		message:  strings.Repeat("中文错误", 1000),
		stderr:   strings.Repeat("S", 20*1024),
		details:  map[string]any{"blob": strings.Repeat("D", 10*1024)},
	}, now.Add(time.Minute))
	if err != nil {
		t.Fatalf("BuildDiagnosticSummary overflow: %v", err)
	}
	if !bigRes.Overflowed {
		t.Fatal("expected Overflowed=true for >16 KiB diagnostic")
	}
	if len(bigRes.InlineJSON) > MaxDiagnosticSummaryBytes {
		t.Fatalf("inline diagnostic exceeded %d bytes: got %d", MaxDiagnosticSummaryBytes, len(bigRes.InlineJSON))
	}
	var inline DiagnosticSummary
	if err := json.Unmarshal(bigRes.InlineJSON, &inline); err != nil {
		t.Fatalf("unmarshal inline diagnostic: %v", err)
	}
	if !inline.Overflow || inline.StderrTail != "" || inline.Details != nil || len(inline.Attempts) != 3 {
		t.Fatalf("unexpected truncated inline diagnostic: %+v", inline)
	}
}
