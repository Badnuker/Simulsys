package scheduler

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
)

func strPtr(s string) *string { return &s }

func TestComputeDAGAdvance_FailFast_CascadingSkip_GatePolicies_AndAggregate(t *testing.T) {
	plan := &stageddag.ExecutionPlan{
		Stages: []stageddag.StageSpec{
			{
				StageID: "build",
				Kind:    "build",
				Units:   []stageddag.StageUnitSpec{{UnitID: "b1", ExecutionClass: store.ExecutionClassLightweight}},
			},
			{
				StageID:    "run",
				Kind:       "execute",
				DependsOn:  []string{"build"},
				GatePolicy: stageddag.GatePolicyAllUnitsPassed,
				Units: []stageddag.StageUnitSpec{
					{UnitID: "u1", ExecutionClass: store.ExecutionClassIsolatedSingle, FailFastGroup: "ff:s1"},
					{UnitID: "u2", ExecutionClass: store.ExecutionClassIsolatedSingle, FailFastGroup: "ff:s1"},
					{UnitID: "u3", ExecutionClass: store.ExecutionClassIsolatedSingle, FailFastGroup: "ff:s2"},
				},
			},
			{
				StageID:    "bonus",
				Kind:       "execute",
				DependsOn:  []string{"run"},
				GatePolicy: stageddag.GatePolicyAllUnitsPassed,
				Units:      []stageddag.StageUnitSpec{{UnitID: "bn1", ExecutionClass: store.ExecutionClassLightweight}},
			},
			{
				StageID:    "always_post",
				Kind:       "post",
				DependsOn:  []string{"bonus"},
				GatePolicy: stageddag.GatePolicyAlways,
				Units:      []stageddag.StageUnitSpec{{UnitID: "p1", ExecutionClass: store.ExecutionClassLightweight}},
			},
		},
	}

	// 1. Initial expansion unlocks only root stage ("build").
	step1 := ComputeDAGAdvance(plan, nil)
	if len(step1.NewUnits) != 1 || step1.NewUnits[0].StageID != "build" || step1.NewUnits[0].Skipped || step1.CreateAggregate {
		t.Fatalf("unexpected step1: %+v", step1)
	}

	// 2. If build fails (Succeeded + FAILED), run & bonus cascade to Skipped, while always_post unlocks Queued!
	stepBuildFail := ComputeDAGAdvance(plan, []store.WorkUnit{{
		ID: uuid.New(), StageID: "build", UnitID: "b1", Kind: store.WorkUnitKindExecuteUnit,
		Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomeFailed),
	}})
	if len(stepBuildFail.NewUnits) != 5 {
		t.Fatalf("expected 5 cascading units (3 run + 1 bonus + 1 always_post), got %d: %+v", len(stepBuildFail.NewUnits), stepBuildFail.NewUnits)
	}
	for _, u := range stepBuildFail.NewUnits {
		if u.StageID == "always_post" {
			if u.Skipped {
				t.Fatal("GatePolicyAlways stage must unlock as Queued even when upstream skipped")
			}
		} else if !u.Skipped {
			t.Fatalf("expected %s/%s to cascade-skip after build failure", u.StageID, u.UnitID)
		}
	}
	if stepBuildFail.CreateAggregate {
		t.Fatal("Aggregate must NOT unlock while always_post is still Queued")
	}

	// 3. fail_fast_group: build passed, u1 FAILED while u2 (same group) is Dispatched and u3 (other group) is Passed.
	//    u2 must be skipped, bonus cascades to Skipped, always_post unlocks Queued.
	u2ID := uuid.New()
	stepFF := ComputeDAGAdvance(plan, []store.WorkUnit{
		{ID: uuid.New(), StageID: "build", UnitID: "b1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomePassed)},
		{ID: uuid.New(), StageID: "run", UnitID: "u1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomeFailed)},
		{ID: u2ID, StageID: "run", UnitID: "u2", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusDispatched},
		{ID: uuid.New(), StageID: "run", UnitID: "u3", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomePassed)},
	})
	if !slices.Equal(stepFF.SkipOpenUnitIDs, []uuid.UUID{u2ID}) {
		t.Fatalf("expected fail_fast_group to skip open peer u2 (%s), got %v", u2ID, stepFF.SkipOpenUnitIDs)
	}
	if len(stepFF.NewUnits) != 2 || stepFF.NewUnits[0].StageID != "bonus" || !stepFF.NewUnits[0].Skipped ||
		stepFF.NewUnits[1].StageID != "always_post" || stepFF.NewUnits[1].Skipped {
		t.Fatalf("unexpected fail_fast cascade: %+v", stepFF.NewUnits)
	}

	// 4. Once always_post settles, implicit Aggregate unlocks!
	stepDone := ComputeDAGAdvance(plan, []store.WorkUnit{
		{ID: uuid.New(), StageID: "build", UnitID: "b1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomePassed)},
		{ID: uuid.New(), StageID: "run", UnitID: "u1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomeFailed)},
		{ID: u2ID, StageID: "run", UnitID: "u2", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSkipped},
		{ID: uuid.New(), StageID: "run", UnitID: "u3", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomePassed)},
		{ID: uuid.New(), StageID: "bonus", UnitID: "bn1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSkipped},
		{ID: uuid.New(), StageID: "always_post", UnitID: "p1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, UnitOutcome: strPtr(store.UnitOutcomePassed)},
	})
	if !stepDone.CreateAggregate || len(stepDone.NewUnits) != 0 {
		t.Fatalf("expected CreateAggregate=true once all stages settled, got %+v", stepDone)
	}
}

func TestApplyStagedAttemptAttribution_PreservesUpstreamAttemptAndSkippedZero(t *testing.T) {
	units := []store.WorkUnit{
		{
			StageID: "run", UnitID: "u1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, AttemptNo: 2,
			UnitResultJSON: []byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted","dispatch_attempt":2}]}`),
		},
		{
			StageID: "run", UnitID: "u2", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded, AttemptNo: 3,
			UnitResultJSON: []byte(`{"case_runs":[{"case_id":"c2","verdict":"WrongAnswer"}]}`),
		},
	}
	report := &gradereport.GradeReport{
		Stages: []gradereport.StageReport{{
			StageID: "run",
			CaseRuns: []gradereport.CaseRunReport{
				{CaseID: "c1", Verdict: gradereport.VerdictAccepted, DispatchAttempt: 99},
				{CaseID: "c2", Verdict: gradereport.VerdictWrongAnswer, DispatchAttempt: 99},
				{CaseID: "c3", Verdict: gradereport.VerdictSkipped, DispatchAttempt: 99},
			},
		}},
	}

	ApplyStagedAttemptAttribution(units, report)

	st := report.Stages[0]
	if st.MaxAttemptNo != 3 {
		t.Fatalf("Stage.MaxAttemptNo = %d, want 3", st.MaxAttemptNo)
	}
	if st.CaseRuns[0].DispatchAttempt != 2 || st.CaseRuns[1].DispatchAttempt != 3 || st.CaseRuns[2].DispatchAttempt != 0 {
		t.Fatalf("unexpected CaseRun DispatchAttempts: %+v", st.CaseRuns)
	}
}

func TestResolveUnitInputs_AndBuildAggregatePayload(t *testing.T) {
	shaBin := strings.Repeat("a", 64)
	shaLog := strings.Repeat("b", 64)
	outputsJSON, _ := json.Marshal(map[string]gradereport.ArtifactRefReport{
		"bin": {Name: "solution", SHA256: shaBin, SizeBytes: 123, Kind: "blob", Purpose: store.BlobOwnerIntermediateArtifact, Visibility: store.BlobVisibilityHidden},
		"log": {Name: "build.log", SHA256: shaLog, SizeBytes: 45, Kind: "blob", Purpose: store.BlobOwnerReportAttachment, Visibility: store.BlobVisibilityPublic},
	})
	plan := &stageddag.ExecutionPlan{
		Stages: []stageddag.StageSpec{
			{StageID: "build", Kind: "build", Units: []stageddag.StageUnitSpec{{UnitID: "b1"}}},
			{StageID: "run", Kind: "execute", Units: []stageddag.StageUnitSpec{{UnitID: "u1"}}},
		},
	}
	units := []store.WorkUnit{
		{
			StageID: "build", UnitID: "b1", Kind: store.WorkUnitKindExecuteUnit, Status: store.WorkUnitStatusSucceeded,
			AttemptNo: 2, UnitOutcome: strPtr(store.UnitOutcomePassed), NamedOutputsJSON: outputsJSON,
		},
	}

	resolved, allowed := ResolveUnitInputs(units, stageddag.StageUnitSpec{
		InputArtifacts: map[string]stageddag.ArtifactInputSpec{
			"sol": {FromStage: "build", FromUnit: "b1", OutputName: "bin"},
		},
	})
	if resolved["sol"] == nil || resolved["sol"].GetSha256() != shaBin || !slices.Equal(allowed, []string{shaBin}) {
		t.Fatalf("unexpected ResolveUnitInputs: resolved=%+v allowed=%v", resolved, allowed)
	}

	raw, refs, err := BuildAggregatePayload(plan, units)
	if err != nil {
		t.Fatalf("BuildAggregatePayload: %v", err)
	}
	var parsed stageddag.StageResultsPayload
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal StageResultsPayload: %v", err)
	}
	if len(parsed.Stages) != 2 || parsed.Stages[0].Status != store.WorkUnitStatusSucceeded || parsed.Stages[1].Status != store.WorkUnitStatusSkipped {
		t.Fatalf("unexpected aggregate stages: %+v", parsed.Stages)
	}
	if len(refs) != 2 || refs[0].GetSha256() != shaBin || refs[1].GetSha256() != shaLog {
		t.Fatalf("expected deterministic sorted ArtifactRefs [bin, log], got %+v", refs)
	}
}
