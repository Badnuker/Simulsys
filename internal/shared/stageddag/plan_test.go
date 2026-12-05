package stageddag_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
)

func TestValidateExecutionPlan_ValidPlans(t *testing.T) {
	t.Run("minimal single-stage plan", func(t *testing.T) {
		raw := []byte(`{
			"stages": [
				{
					"stage_id": "run",
					"kind": "test",
					"units": [
						{
							"unit_id": "u1",
							"execution_class": "lightweight"
						}
					]
				}
			]
		}`)
		plan, err := stageddag.ValidateExecutionPlan(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(plan.Stages) != 1 || plan.Stages[0].GatePolicy != stageddag.GatePolicyAllUnitsPassed {
			t.Fatalf("unexpected normalized plan: %+v", plan)
		}
		if string(plan.Stages[0].Units[0].UnitPayload) != "{}" {
			t.Fatalf("expected empty unit_payload normalized to {}, got %q", string(plan.Stages[0].Units[0].UnitPayload))
		}
	})

	t.Run("multi-stage DAG with budgets capabilities and transitive ancestor input_artifacts", func(t *testing.T) {
		raw := []byte(`{
			"stages": [
				{
					"stage_id": "build",
					"kind": "compile",
					"required_capabilities": ["sandbox:precision_sandbox"],
					"units": [
						{
							"unit_id": "compile",
							"execution_class": "isolated_single",
							"resource_budget": {"cpu_cores": 1, "memory_mb": 1024, "timeout_ms": 10000},
							"required_capabilities": ["lang:cpp"],
							"output_slots": ["binary"],
							"unit_payload": {"lang": "cpp"}
						}
					]
				},
				{
					"stage_id": "subtask_1",
					"kind": "test",
					"depends_on": ["build"],
					"gate_policy": "all_units_passed",
					"units": [
						{
							"unit_id": "batch_1",
							"execution_class": "isolated_single",
							"resource_budget": {"memory_mb": 256, "timeout_ms": 5000},
							"input_artifacts": {
								"bin": {"from_stage": "build", "from_unit": "compile", "output_name": "binary"}
							},
							"fail_fast_group": "st1",
							"unit_payload": {"cases": ["1", "2"]}
						}
					]
				},
				{
					"stage_id": "summary_check",
					"kind": "verify",
					"depends_on": ["subtask_1"],
					"gate_policy": "any_unit_passed",
					"units": [
						{
							"unit_id": "check_1",
							"execution_class": "heavy_parallel",
							"resource_budget": {"cpu_cores": 2, "memory_mb": 2048, "timeout_ms": 15000},
							"input_artifacts": {
								"orig_bin": {"from_stage": "build", "output_name": "binary"}
							}
						}
					]
				}
			]
		}`)
		plan, err := stageddag.ValidateExecutionPlan(raw)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(plan.Stages) != 3 {
			t.Fatalf("expected 3 stages, got %d", len(plan.Stages))
		}
		roots := plan.RootStages()
		if len(roots) != 1 || roots[0].StageID != "build" {
			t.Fatalf("expected single root stage build, got %+v", roots)
		}
	})
}

func TestValidateExecutionPlan_RejectsInvalidPlans(t *testing.T) {
	makeStages := func(n int) []byte {
		stages := make([]map[string]any, n)
		for i := range n {
			stages[i] = map[string]any{
				"stage_id": fmt.Sprintf("s%d", i),
				"units": []map[string]any{
					{"unit_id": "u1", "execution_class": "lightweight"},
				},
			}
		}
		b, _ := json.Marshal(map[string]any{"stages": stages})
		return b
	}

	makeUnits := func(n int) []byte {
		units := make([]map[string]any, n)
		for i := range n {
			units[i] = map[string]any{
				"unit_id":         fmt.Sprintf("u%d", i),
				"execution_class": "lightweight",
			}
		}
		b, _ := json.Marshal(map[string]any{
			"stages": []map[string]any{
				{"stage_id": "s1", "units": units},
			},
		})
		return b
	}

	oversizedPayload := []byte(fmt.Sprintf(
		`{"stages":[{"stage_id":"s1","units":[{"unit_id":"u1","execution_class":"lightweight","unit_payload":{"pad":"%s"}}]}]}`,
		strings.Repeat("x", stageddag.MaxUnitPayloadBytes),
	))

	tests := []struct {
		name string
		raw  []byte
	}{
		{name: "empty body", raw: nil},
		{name: "malformed json", raw: []byte(`{not-json`)},
		{name: "empty stages", raw: []byte(`{"stages":[]}`)},
		{name: "too many stages (65)", raw: makeStages(stageddag.MaxStages + 1)},
		{name: "too many total units (2049)", raw: makeUnits(stageddag.MaxTotalUnits + 1)},
		{name: "stage with zero units", raw: []byte(`{"stages":[{"stage_id":"s1","units":[]}]}`)},
		{name: "unit_payload over 64KB", raw: oversizedPayload},
		{name: "duplicate stage_id", raw: []byte(`{"stages":[{"stage_id":"s1","units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"s1","units":[{"unit_id":"u2","execution_class":"lightweight"}]}]}`)},
		{name: "duplicate unit_id within stage", raw: []byte(`{"stages":[{"stage_id":"s1","units":[{"unit_id":"u1","execution_class":"lightweight"},{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "reserved stage_id __aggregate", raw: []byte(`{"stages":[{"stage_id":"__aggregate","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "reserved stage_id __plan", raw: []byte(`{"stages":[{"stage_id":"__plan","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "explicit kind aggregate", raw: []byte(`{"stages":[{"stage_id":"final","kind":"aggregate","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "explicit kind AGGREGATE case-insensitive", raw: []byte(`{"stages":[{"stage_id":"final","kind":"AGGREGATE","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "explicit kind plan", raw: []byte(`{"stages":[{"stage_id":"init","kind":"plan","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "self cycle", raw: []byte(`{"stages":[{"stage_id":"s1","depends_on":["s1"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "two-node cycle", raw: []byte(`{"stages":[{"stage_id":"a","depends_on":["b"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"b","depends_on":["a"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "three-node cycle", raw: []byte(`{"stages":[{"stage_id":"a","depends_on":["c"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"b","depends_on":["a"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"c","depends_on":["b"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "unknown depends_on", raw: []byte(`{"stages":[{"stage_id":"a","depends_on":["missing"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "invalid gate_policy", raw: []byte(`{"stages":[{"stage_id":"a","gate_policy":"sometimes","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "input_artifacts from self", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight","input_artifacts":{"x":{"from_stage":"a","output_name":"out"}}}]}]}`)},
		{name: "input_artifacts from sibling (non-ancestor)", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"b","units":[{"unit_id":"u1","execution_class":"lightweight","input_artifacts":{"x":{"from_stage":"a","output_name":"out"}}}]}]}`)},
		{name: "input_artifacts from descendant", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight","input_artifacts":{"x":{"from_stage":"b","output_name":"out"}}}]},{"stage_id":"b","depends_on":["a"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "input_artifacts unknown from_unit", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"b","depends_on":["a"],"units":[{"unit_id":"u1","execution_class":"lightweight","input_artifacts":{"x":{"from_stage":"a","from_unit":"missing","output_name":"out"}}}]}]}`)},
		{name: "input_artifacts undeclared output_slot", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight","output_slots":["bin"]}]},{"stage_id":"b","depends_on":["a"],"units":[{"unit_id":"u1","execution_class":"lightweight","input_artifacts":{"x":{"from_stage":"a","from_unit":"u1","output_name":"other"}}}]}]}`)},
		{name: "input_artifacts traversal alias", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"b","depends_on":["a"],"units":[{"unit_id":"u1","execution_class":"lightweight","input_artifacts":{"../escape":{"from_stage":"a","output_name":"out"}}}]}]}`)},
		{name: "invalid execution_class", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"gpu_magic"}]}]}`)},
		{name: "negative memory_mb", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"isolated_single","resource_budget":{"memory_mb":-1}}]}]}`)},
		{name: "negative timeout_ms", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight","resource_budget":{"timeout_ms":-5}}]}]}`)},
		{name: "isolated_single with cpu_cores > 1", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"isolated_single","resource_budget":{"cpu_cores":2,"memory_mb":256}}]}]}`)},
		{name: "isolated_single with lightweight_slots", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"isolated_single","resource_budget":{"lightweight_slots":1}}]}]}`)},
		{name: "lightweight with cpu_cores", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight","resource_budget":{"cpu_cores":1}}]}]}`)},
		{name: "heavy_parallel with lightweight_slots", raw: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"heavy_parallel","resource_budget":{"lightweight_slots":1}}]}]}`)},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := stageddag.ValidateExecutionPlan(tc.raw); err == nil {
				t.Fatalf("expected validation error for %s, got nil", tc.name)
			}
		})
	}
}

func TestStampUnitResultAttempt(t *testing.T) {
	raw := []byte(`{
		"compile_log": "ok",
		"case_runs": [
			{"case_id": "c1", "verdict": "Accepted", "visibility": "public", "dispatch_attempt": 99},
			{"case_id": "c2", "verdict": "WrongAnswer", "visibility": "hidden", "dispatch_attempt": 0}
		]
	}`)
	stamped, caseRuns, err := stageddag.StampUnitResultAttempt(raw, 2)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(caseRuns) != 2 || caseRuns[0].DispatchAttempt != 2 || caseRuns[1].DispatchAttempt != 2 {
		t.Fatalf("expected dispatch_attempt=2 on all case_runs, got %+v", caseRuns)
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(stamped, &obj); err != nil {
		t.Fatalf("unmarshal stamped json: %v", err)
	}
	if string(obj["compile_log"]) != `"ok"` {
		t.Fatalf("expected compile_log preserved, got %s", string(obj["compile_log"]))
	}
	var parsedCases []gradereport.CaseRunReport
	if err := json.Unmarshal(obj["case_runs"], &parsedCases); err != nil {
		t.Fatalf("unmarshal stamped case_runs: %v", err)
	}
	if parsedCases[0].DispatchAttempt != 2 || parsedCases[1].DispatchAttempt != 2 {
		t.Fatalf("expected stamped json case_runs to have attempt 2, got %+v", parsedCases)
	}

	// Empty input normalizes to {}.
	emptyStamped, emptyCases, err := stageddag.StampUnitResultAttempt(nil, 1)
	if err != nil || !bytes.Equal(emptyStamped, []byte("{}")) || len(emptyCases) != 0 {
		t.Fatalf("empty result = %q cases=%v err=%v", emptyStamped, emptyCases, err)
	}

	// Non-object JSON is rejected.
	if _, _, err := stageddag.StampUnitResultAttempt([]byte(`[1,2,3]`), 1); err == nil {
		t.Fatal("expected non-object JSON rejected")
	}

	// Invalid visibility is rejected.
	if _, _, err := stageddag.StampUnitResultAttempt([]byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted","visibility":"bogus"}]}`), 1); err == nil {
		t.Fatal("expected invalid visibility rejected")
	}
}
