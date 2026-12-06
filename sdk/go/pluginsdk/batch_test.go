package pluginsdk_test

import (
	"encoding/json"
	"testing"

	"simulsys/sdk/go/pluginsdk"
)

func makeTestCases(n int) []pluginsdk.CaseItem {
	out := make([]pluginsdk.CaseItem, n)
	for i := range n {
		out[i] = pluginsdk.CaseItem{
			CaseID:     "case_" + string(rune('a'+i)),
			InputPath:  "data/" + string(rune('a'+i)) + ".in",
			OutputPath: "data/" + string(rune('a'+i)) + ".ans",
			Visibility: "public",
		}
	}
	return out
}

func TestBatchCases_BalancedSplitAndOrderPreservation(t *testing.T) {
	tests := []struct {
		name           string
		totalCases     int
		batchSize      int
		wantBatchSizes []int
	}{
		{
			name:           "empty cases",
			totalCases:     0,
			batchSize:      4,
			wantBatchSizes: nil,
		},
		{
			name:           "default batch size when zero",
			totalCases:     5,
			batchSize:      0,
			wantBatchSizes: []int{3, 2},
		},
		{
			name:           "default batch size when negative",
			totalCases:     9,
			batchSize:      -2,
			wantBatchSizes: []int{3, 3, 3},
		},
		{
			name:           "single case",
			totalCases:     1,
			batchSize:      4,
			wantBatchSizes: []int{1},
		},
		{
			name:           "exact fit one batch",
			totalCases:     4,
			batchSize:      4,
			wantBatchSizes: []int{4},
		},
		{
			name:           "six cases split evenly",
			totalCases:     6,
			batchSize:      4,
			wantBatchSizes: []int{3, 3},
		},
		{
			name:           "seven cases balanced 4 and 3",
			totalCases:     7,
			batchSize:      4,
			wantBatchSizes: []int{4, 3},
		},
		{
			name:           "ten cases balanced 4 3 3",
			totalCases:     10,
			batchSize:      4,
			wantBatchSizes: []int{4, 3, 3},
		},
		{
			name:           "batch size 1 puts each case alone",
			totalCases:     3,
			batchSize:      1,
			wantBatchSizes: []int{1, 1, 1},
		},
		{
			name:           "batch size larger than total",
			totalCases:     3,
			batchSize:      10,
			wantBatchSizes: []int{3},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cases := makeTestCases(tc.totalCases)
			batches := pluginsdk.BatchCases(cases, pluginsdk.BatchOptions{
				StageID:   "subtask_1",
				BatchSize: tc.batchSize,
			})

			if len(batches) != len(tc.wantBatchSizes) {
				t.Fatalf("got %d batches, want %d", len(batches), len(tc.wantBatchSizes))
			}

			var flattened []pluginsdk.CaseItem
			for i, b := range batches {
				if len(b.Cases) != tc.wantBatchSizes[i] {
					t.Errorf("batch[%d] len=%d, want %d", i, len(b.Cases), tc.wantBatchSizes[i])
				}
				if b.BatchIndex != i {
					t.Errorf("batch[%d] index=%d, want %d", i, b.BatchIndex, i)
				}
				if b.UnitID == "" {
					t.Errorf("batch[%d] has empty UnitID", i)
				}
				if b.FailFastGroup != "" {
					t.Errorf("batch[%d] expected empty FailFastGroup when FailFast=false, got %q", i, b.FailFastGroup)
				}
				flattened = append(flattened, b.Cases...)
			}

			if len(flattened) != len(cases) {
				t.Fatalf("flattened len=%d, want %d", len(flattened), len(cases))
			}
			for i := range cases {
				if flattened[i].CaseID != cases[i].CaseID {
					t.Fatalf("order mismatch at %d: got %q, want %q", i, flattened[i].CaseID, cases[i].CaseID)
				}
			}
		})
	}
}

func TestBatchCases_FailFastGroupDeterministicAndJSONRoundTrip(t *testing.T) {
	cases := makeTestCases(6)

	autoBatches := pluginsdk.BatchCases(cases, pluginsdk.BatchOptions{
		StageID:   "subtask_2",
		BatchSize: 2,
		FailFast:  true,
	})
	if len(autoBatches) != 3 {
		t.Fatalf("expected 3 batches, got %d", len(autoBatches))
	}
	wantGroup := autoBatches[0].FailFastGroup
	if wantGroup == "" {
		t.Fatal("expected non-empty deterministic FailFastGroup when FailFast=true")
	}
	for i, b := range autoBatches {
		if !b.FailFast {
			t.Errorf("batch[%d] FailFast should be true", i)
		}
		if b.FailFastGroup != wantGroup {
			t.Errorf("batch[%d] FailFastGroup=%q, want consistent %q", i, b.FailFastGroup, wantGroup)
		}
		raw, err := json.Marshal(b)
		if err != nil {
			t.Fatalf("marshal batch[%d]: %v", i, err)
		}
		var decoded pluginsdk.CaseBatch
		if err := json.Unmarshal(raw, &decoded); err != nil {
			t.Fatalf("unmarshal batch[%d]: %v", i, err)
		}
		if decoded.UnitID != b.UnitID || decoded.FailFastGroup != b.FailFastGroup || len(decoded.Cases) != len(b.Cases) {
			t.Fatalf("JSON round-trip mismatch: got %+v, want %+v", decoded, b)
		}
	}

	// Explicit FailFastGroup & custom UnitPrefix.
	explicit := pluginsdk.BatchCases(cases, pluginsdk.BatchOptions{
		StageID:       "subtask_2",
		UnitPrefix:    "st2_b",
		BatchSize:     3,
		FailFast:      true,
		FailFastGroup: "custom-ff-group",
	})
	if len(explicit) != 2 {
		t.Fatalf("expected 2 batches, got %d", len(explicit))
	}
	if explicit[0].UnitID != "st2_b_001" || explicit[1].UnitID != "st2_b_002" {
		t.Fatalf("unexpected unit IDs: %q, %q", explicit[0].UnitID, explicit[1].UnitID)
	}
	for i, b := range explicit {
		if b.FailFastGroup != "custom-ff-group" {
			t.Errorf("batch[%d] expected custom-ff-group, got %q", i, b.FailFastGroup)
		}
	}
}
