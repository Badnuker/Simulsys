package scheduler

import (
	"encoding/json"
	"maps"
	"slices"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
)

type stageUnitKey struct {
	stageID string
	unitID  string
}

// PlannedUnit describes a newly unlocked (or gate-skipped) ExecuteUnit Work Unit produced by ComputeDAGAdvance.
type PlannedUnit struct {
	StageID        string
	UnitID         string
	ExecutionClass string
	UnitPayload    json.RawMessage
	Skipped        bool
}

// DAGAdvancePlan is the pure, deterministic decision for advancing a staged_dag Execution Plan
// one fixed-point step given the current Work Units of an Evaluation.
type DAGAdvancePlan struct {
	SkipOpenUnitIDs []uuid.UUID
	NewUnits        []PlannedUnit
	CreateAggregate bool
}

// ComputeDAGAdvance evaluates fail_fast_group early stops, fixed-point cascading stage gates
// (all_units_passed, any_unit_passed, always), and implicit Aggregate readiness without I/O.
func ComputeDAGAdvance(plan *stageddag.ExecutionPlan, existing []store.WorkUnit) DAGAdvancePlan {
	var out DAGAdvancePlan
	if plan == nil {
		return out
	}

	unitByKey := make(map[stageUnitKey]store.WorkUnit, len(existing))
	for _, u := range existing {
		unitByKey[stageUnitKey{u.StageID, u.UnitID}] = u
	}

	// 1. Identify fail_fast_groups whose member already completed with unit_outcome=FAILED.
	failedGroups := make(map[string]bool)
	groupByKey := make(map[stageUnitKey]string)
	for _, st := range plan.Stages {
		for _, u := range st.Units {
			if u.FailFastGroup == "" {
				continue
			}
			k := stageUnitKey{st.StageID, u.UnitID}
			groupByKey[k] = u.FailFastGroup
			if row, exists := unitByKey[k]; exists &&
				row.Status == store.WorkUnitStatusSucceeded &&
				row.UnitOutcome != nil && *row.UnitOutcome == store.UnitOutcomeFailed {
				failedGroups[u.FailFastGroup] = true
			}
		}
	}

	if len(failedGroups) > 0 {
		for _, st := range plan.Stages {
			for _, u := range st.Units {
				k := stageUnitKey{st.StageID, u.UnitID}
				row, exists := unitByKey[k]
				if !exists || row.Kind != store.WorkUnitKindExecuteUnit {
					continue
				}
				if row.Status != store.WorkUnitStatusQueued && row.Status != store.WorkUnitStatusDispatched {
					continue
				}
				if grp := groupByKey[k]; grp != "" && failedGroups[grp] {
					out.SkipOpenUnitIDs = append(out.SkipOpenUnitIDs, row.ID)
					row.Status = store.WorkUnitStatusSkipped
					unitByKey[k] = row
				}
			}
		}
	}

	// 2. Fixed-point stage expansion so cascading Skipped stages settle in one pass.
	for {
		progressed := false
		for _, st := range plan.Stages {
			expanded := false
			for _, u := range st.Units {
				if _, ok := unitByKey[stageUnitKey{st.StageID, u.UnitID}]; ok {
					expanded = true
					break
				}
			}
			if expanded {
				continue
			}

			allDepsSettled := true
			gateSatisfied := true
			for _, depID := range st.DependsOn {
				depStage := findStage(plan, depID)
				if depStage == nil {
					allDepsSettled = false
					break
				}
				settled, passedAll, passedAny := evalStageState(depStage, unitByKey)
				if !settled {
					allDepsSettled = false
					break
				}
				switch st.GatePolicy {
				case stageddag.GatePolicyAllUnitsPassed:
					if !passedAll {
						gateSatisfied = false
					}
				case stageddag.GatePolicyAnyUnitPassed:
					if !passedAny {
						gateSatisfied = false
					}
				case stageddag.GatePolicyAlways:
					// Always satisfied once upstream stage settles.
				}
			}
			if !allDepsSettled {
				continue
			}

			progressed = true
			for _, u := range st.Units {
				skipUnit := !gateSatisfied || (u.FailFastGroup != "" && failedGroups[u.FailFastGroup])
				status := store.WorkUnitStatusQueued
				if skipUnit {
					status = store.WorkUnitStatusSkipped
				}
				unitByKey[stageUnitKey{st.StageID, u.UnitID}] = store.WorkUnit{
					StageID: st.StageID,
					UnitID:  u.UnitID,
					Kind:    store.WorkUnitKindExecuteUnit,
					Status:  status,
				}
				out.NewUnits = append(out.NewUnits, PlannedUnit{
					StageID:        st.StageID,
					UnitID:         u.UnitID,
					ExecutionClass: u.ExecutionClass,
					UnitPayload:    u.UnitPayload,
					Skipped:        skipUnit,
				})
			}
		}
		if !progressed {
			break
		}
	}

	// 3. Implicit Aggregate unlocks once every planned stage has settled (Succeeded or Skipped).
	allSettled := true
	for i := range plan.Stages {
		settled, _, _ := evalStageState(&plan.Stages[i], unitByKey)
		if !settled {
			allSettled = false
			break
		}
	}
	out.CreateAggregate = allSettled
	return out
}

func findStage(plan *stageddag.ExecutionPlan, stageID string) *stageddag.StageSpec {
	for i := range plan.Stages {
		if plan.Stages[i].StageID == stageID {
			return &plan.Stages[i]
		}
	}
	return nil
}

func evalStageState(st *stageddag.StageSpec, unitByKey map[stageUnitKey]store.WorkUnit) (settled, allPassed, anyPassed bool) {
	allPassed = true
	for _, u := range st.Units {
		row, exists := unitByKey[stageUnitKey{st.StageID, u.UnitID}]
		if !exists {
			return false, false, false
		}
		switch row.Status {
		case store.WorkUnitStatusSucceeded:
			if row.UnitOutcome != nil && *row.UnitOutcome == store.UnitOutcomePassed {
				anyPassed = true
			} else {
				allPassed = false
			}
		case store.WorkUnitStatusSkipped:
			allPassed = false
		default:
			return false, false, false
		}
	}
	return true, allPassed, anyPassed
}

// ApplyStagedAttemptAttribution stamps authoritative upstream ExecuteUnit attempt numbers onto
// Aggregate's Grade Report: each Case Run keeps its originating ExecuteUnit's dispatch_attempt
// (never overwritten by Aggregate's attempt_no), and each StageReport records max(attempt_no).
func ApplyStagedAttemptAttribution(units []store.WorkUnit, report *gradereport.GradeReport) {
	if report == nil {
		return
	}
	stageMaxAttempt := make(map[string]int32)
	byStageCase := make(map[string]map[string]int32)
	byCaseAttempt := make(map[string]int32)
	caseAmbiguous := make(map[string]bool)

	for _, wu := range units {
		if wu.Kind != store.WorkUnitKindExecuteUnit {
			continue
		}
		attempt := int32(wu.AttemptNo)
		if attempt > stageMaxAttempt[wu.StageID] {
			stageMaxAttempt[wu.StageID] = attempt
		}
		if wu.Status != store.WorkUnitStatusSucceeded || len(wu.UnitResultJSON) == 0 {
			continue
		}
		cases, err := stageddag.ExtractUnitCaseRuns(wu.UnitResultJSON)
		if err != nil {
			continue
		}
		if byStageCase[wu.StageID] == nil {
			byStageCase[wu.StageID] = make(map[string]int32)
		}
		for _, cr := range cases {
			crAttempt := cr.DispatchAttempt
			if crAttempt <= 0 {
				crAttempt = attempt
			}
			byStageCase[wu.StageID][cr.CaseID] = crAttempt
			if prev, exists := byCaseAttempt[cr.CaseID]; exists && prev != crAttempt {
				caseAmbiguous[cr.CaseID] = true
			} else {
				byCaseAttempt[cr.CaseID] = crAttempt
			}
		}
	}

	for i := range report.Stages {
		st := &report.Stages[i]
		var maxFromCases int32
		for j := range st.CaseRuns {
			cr := &st.CaseRuns[j]
			switch {
			case byStageCase[st.StageID] != nil && byStageCase[st.StageID][cr.CaseID] > 0:
				cr.DispatchAttempt = byStageCase[st.StageID][cr.CaseID]
			case cr.Verdict == gradereport.VerdictSkipped:
				cr.DispatchAttempt = 0
			case !caseAmbiguous[cr.CaseID] && byCaseAttempt[cr.CaseID] > 0:
				cr.DispatchAttempt = byCaseAttempt[cr.CaseID]
			case stageMaxAttempt[st.StageID] > 0:
				cr.DispatchAttempt = stageMaxAttempt[st.StageID]
			default:
				cr.DispatchAttempt = 0
			}
			if cr.DispatchAttempt > maxFromCases {
				maxFromCases = cr.DispatchAttempt
			}
		}
		if stMax, ok := stageMaxAttempt[st.StageID]; ok {
			st.MaxAttemptNo = stMax
		} else {
			st.MaxAttemptNo = maxFromCases
		}
	}
}

// ResolveUnitInputs resolves cross-stage named input_artifacts from upstream Succeeded ExecuteUnits
// in deterministic alias order and returns the proto ArtifactRef map plus normalized SHA-256 allowlist.
func ResolveUnitInputs(units []store.WorkUnit, unitSpec stageddag.StageUnitSpec) (map[string]*simulsysv1.ArtifactRef, []string) {
	if len(unitSpec.InputArtifacts) == 0 {
		return nil, nil
	}
	resolved := make(map[string]*simulsysv1.ArtifactRef, len(unitSpec.InputArtifacts))
	var allowedSHAs []string
	for _, alias := range slices.Sorted(maps.Keys(unitSpec.InputArtifacts)) {
		spec := unitSpec.InputArtifacts[alias]
		var found *gradereport.ArtifactRefReport
		for _, wu := range units {
			if wu.Kind != store.WorkUnitKindExecuteUnit || wu.Status != store.WorkUnitStatusSucceeded || wu.StageID != spec.FromStage {
				continue
			}
			if spec.FromUnit != "" && wu.UnitID != spec.FromUnit {
				continue
			}
			if len(wu.NamedOutputsJSON) == 0 {
				continue
			}
			var outputs map[string]gradereport.ArtifactRefReport
			if err := json.Unmarshal(wu.NamedOutputsJSON, &outputs); err != nil {
				continue
			}
			if ref, ok := outputs[spec.OutputName]; ok {
				refCopy := ref
				found = &refCopy
				break
			}
		}
		if found != nil {
			resolved[alias] = reportArtifactToProto(*found)
			if norm, err := blobstore.NormalizeSHA256(found.SHA256); err == nil {
				allowedSHAs = append(allowedSHAs, norm)
			}
		}
	}
	return resolved, allowedSHAs
}

// BuildAggregatePayload assembles the canonical StageResultsPayload JSON and deduplicated
// ArtifactRef descriptor slice for an implicit Aggregate Work Unit.
func BuildAggregatePayload(plan *stageddag.ExecutionPlan, units []store.WorkUnit) ([]byte, []*simulsysv1.ArtifactRef, error) {
	unitMap := make(map[stageUnitKey]store.WorkUnit, len(units))
	for _, wu := range units {
		if wu.Kind == store.WorkUnitKindExecuteUnit {
			unitMap[stageUnitKey{wu.StageID, wu.UnitID}] = wu
		}
	}

	payload := stageddag.StageResultsPayload{
		Stages: make([]stageddag.StageResultSummary, 0, len(plan.Stages)),
	}
	var artifactRefs []*simulsysv1.ArtifactRef
	seenArt := make(map[string]struct{})

	for _, st := range plan.Stages {
		stSummary := stageddag.StageResultSummary{
			StageID: st.StageID,
			Kind:    st.Kind,
			Units:   make([]stageddag.UnitResultSummary, 0, len(st.Units)),
		}
		allSkipped := true
		for _, u := range st.Units {
			wu, exists := unitMap[stageUnitKey{st.StageID, u.UnitID}]
			status := store.WorkUnitStatusSkipped
			var outcome string
			var attemptNo int32
			var unitResult, unitMeta json.RawMessage
			var namedOutputs map[string]gradereport.ArtifactRefReport
			if exists {
				status = wu.Status
				if wu.UnitOutcome != nil {
					outcome = *wu.UnitOutcome
				}
				attemptNo = int32(wu.AttemptNo)
				if len(wu.UnitResultJSON) > 0 {
					unitResult = json.RawMessage(wu.UnitResultJSON)
				}
				if len(wu.UnitMetadataJSON) > 0 {
					unitMeta = json.RawMessage(wu.UnitMetadataJSON)
				}
				if len(wu.NamedOutputsJSON) > 0 {
					_ = json.Unmarshal(wu.NamedOutputsJSON, &namedOutputs)
					for _, slot := range slices.Sorted(maps.Keys(namedOutputs)) {
						ref := namedOutputs[slot]
						dedupKey := st.StageID + "\x00" + u.UnitID + "\x00" + slot + "\x00" + ref.SHA256
						if _, dup := seenArt[dedupKey]; !dup {
							seenArt[dedupKey] = struct{}{}
							artifactRefs = append(artifactRefs, reportArtifactToProto(ref))
						}
					}
				}
			}
			if status != store.WorkUnitStatusSkipped {
				allSkipped = false
			}
			if attemptNo > stSummary.MaxAttemptNo {
				stSummary.MaxAttemptNo = attemptNo
			}
			stSummary.Units = append(stSummary.Units, stageddag.UnitResultSummary{
				UnitID:       u.UnitID,
				Status:       status,
				Outcome:      outcome,
				AttemptNo:    attemptNo,
				UnitResult:   unitResult,
				NamedOutputs: namedOutputs,
				UnitMetadata: unitMeta,
			})
		}
		if allSkipped {
			stSummary.Status = store.WorkUnitStatusSkipped
		} else {
			stSummary.Status = store.WorkUnitStatusSucceeded
		}
		payload.Stages = append(payload.Stages, stSummary)
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return nil, nil, err
	}
	return raw, artifactRefs, nil
}
