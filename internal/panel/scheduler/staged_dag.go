package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/shared/uuidv7"
)

type commitEffects struct {
	enqueueIDs    []uuid.UUID
	canceledUnits []store.WorkUnit
	cancelReason  string
	evalTerminal  bool
}

func workUnitKindToProto(kind string) simulsysv1.WorkUnitKind {
	switch kind {
	case store.WorkUnitKindSingleShot:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT
	case store.WorkUnitKindPlan:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN
	case store.WorkUnitKindExecuteUnit:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT
	case store.WorkUnitKindAggregate:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE
	default:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_UNSPECIFIED
	}
}

func (s *Scheduler) loadEvaluationPlan(ctx context.Context, routing *dispatchRouting, evalID uuid.UUID) (*stageddag.ExecutionPlan, error) {
	if routing != nil {
		if cached, ok := routing.plans[evalID]; ok {
			return cached, nil
		}
	}
	rec, err := s.evaluations.GetPlan(ctx, evalID)
	if err != nil {
		return nil, err
	}
	var plan stageddag.ExecutionPlan
	if err := json.Unmarshal(rec.PlanJSON, &plan); err != nil {
		return nil, fmt.Errorf("unmarshal evaluation plan %s: %w", evalID, err)
	}
	if routing != nil {
		routing.plans[evalID] = &plan
	}
	return &plan, nil
}

func mergeUnitBudget(class simulsysv1.ExecutionClass, spec *stageddag.ResourceBudgetSpec) *simulsysv1.ResourceBudget {
	b := defaultBudgetForClass(class)
	if spec == nil {
		return b
	}
	if spec.LightweightSlots > 0 {
		b.LightweightSlots = spec.LightweightSlots
	}
	if spec.CPUCores > 0 {
		b.CpuCores = spec.CPUCores
	}
	if spec.MemoryMB > 0 {
		b.MemoryMb = spec.MemoryMB
	}
	if spec.TimeoutMS > 0 {
		b.TimeoutMs = spec.TimeoutMS
	}
	return b
}

func mergeCapabilities(lists ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, list := range lists {
		for _, c := range list {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if _, ok := seen[c]; !ok {
				seen[c] = struct{}{}
				out = append(out, c)
			}
		}
	}
	return out
}

func (s *Scheduler) resolveUnitInputs(ctx context.Context, evalID uuid.UUID, unitSpec stageddag.StageUnitSpec) (map[string]*simulsysv1.ArtifactRef, []string, error) {
	if len(unitSpec.InputArtifacts) == 0 {
		return nil, nil, nil
	}
	units, err := s.workUnits.ListByEvaluation(ctx, evalID)
	if err != nil {
		return nil, nil, err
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
	return resolved, allowedSHAs, nil
}

func (s *Scheduler) buildAggregateDispatchPayload(ctx context.Context, routing *dispatchRouting, evalID uuid.UUID) ([]byte, []*simulsysv1.ArtifactRef, error) {
	plan, err := s.loadEvaluationPlan(ctx, routing, evalID)
	if err != nil {
		return nil, nil, fmt.Errorf("load plan for aggregate %s: %w", evalID, err)
	}
	units, err := s.workUnits.ListByEvaluation(ctx, evalID)
	if err != nil {
		return nil, nil, fmt.Errorf("list work units for aggregate %s: %w", evalID, err)
	}
	type unitKey struct{ stageID, unitID string }
	unitMap := make(map[unitKey]store.WorkUnit, len(units))
	for _, wu := range units {
		if wu.Kind == store.WorkUnitKindExecuteUnit {
			unitMap[unitKey{wu.StageID, wu.UnitID}] = wu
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
			wu, exists := unitMap[unitKey{st.StageID, u.UnitID}]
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

func (s *Scheduler) commitPlanTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, wu store.WorkUnit, completed *simulsysv1.WorkUnitCompleted, now time.Time) (commitEffects, error) {
	seq := completed.GetSeqNo()
	plan, err := stageddag.ValidateExecutionPlan(completed.GetExecutionPlanJson())
	if err != nil {
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_PLUGIN_OUTPUT", message: err.Error()}, false, now)
	}
	canonicalPlan, err := json.Marshal(plan)
	if err != nil {
		return commitEffects{}, err
	}
	if err := s.evaluations.InsertPlanOnceTx(ctx, tx, store.EvaluationPlan{
		EvaluationID: eval.ID,
		PlanJSON:     canonicalPlan,
		CreatedAt:    now,
	}); err != nil {
		return commitEffects{}, err
	}
	outcome := store.UnitOutcomePassed
	if err := s.workUnits.MarkTerminalTx(ctx, tx, wu.ID, store.WorkUnitStatusSucceeded, *wu.LeaseID, seq, &outcome, nil, now); err != nil {
		return commitEffects{}, err
	}

	var effects commitEffects
	// Lazily materialize ONLY root stages (no depends_on) into Queued work_units.
	for _, st := range plan.RootStages() {
		for _, u := range st.Units {
			newID := uuidv7.NewAt(now)
			created, err := s.workUnits.CreateIdempotentTx(ctx, tx, store.WorkUnit{
				ID:              newID,
				EvaluationID:    eval.ID,
				StageID:         st.StageID,
				UnitID:          u.UnitID,
				Kind:            store.WorkUnitKindExecuteUnit,
				ExecutionClass:  u.ExecutionClass,
				Priority:        wu.Priority,
				Status:          store.WorkUnitStatusQueued,
				MaxAttempts:     3,
				UnitPayloadJSON: u.UnitPayload,
				CreatedAt:       now,
				UpdatedAt:       now,
			})
			if err != nil {
				return commitEffects{}, err
			}
			if created {
				effects.enqueueIDs = append(effects.enqueueIDs, newID)
			}
		}
	}
	return effects, nil
}

func (s *Scheduler) commitExecuteUnitTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, wu store.WorkUnit, completed *simulsysv1.WorkUnitCompleted, now time.Time) (commitEffects, error) {
	seq := completed.GetSeqNo()
	var outcome string
	switch completed.GetUnitOutcome() {
	case simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED:
		outcome = store.UnitOutcomePassed
	case simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED:
		outcome = store.UnitOutcomeFailed
	default:
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{
			category: "INVALID_PLUGIN_OUTPUT",
			message:  fmt.Sprintf("invalid ExecuteUnit unit_outcome %v", completed.GetUnitOutcome()),
		}, false, now)
	}

	stampedResult, _, err := stageddag.StampUnitResultAttempt(completed.GetUnitResultJson(), int32(wu.AttemptNo))
	if err != nil {
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_PLUGIN_OUTPUT", message: err.Error()}, false, now)
	}

	var unitMetaJSON []byte
	if rawMeta := bytes.TrimSpace(completed.GetUnitMetadataJson()); len(rawMeta) > 0 && !bytes.Equal(rawMeta, []byte("null")) {
		if !json.Valid(rawMeta) {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_PLUGIN_OUTPUT", message: "unit_metadata_json is not valid JSON"}, false, now)
		}
		unitMetaJSON = rawMeta
	}

	exports, canonicalNamed, err := s.verifyWorkUnitArtifactsTx(ctx, tx, eval.ID, *wu.LeaseID, completed.GetExportedArtifacts(), completed.GetNamedOutputs(), now)
	if errors.Is(err, errInvalidArtifact) {
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
	}
	if err != nil {
		return commitEffects{}, err
	}

	if err := s.registerWorkUnitArtifactsTx(ctx, tx, eval.ID, exports); err != nil {
		if errors.Is(err, errInvalidArtifact) {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
		}
		return commitEffects{}, err
	}

	var namedOutputsJSON []byte
	if len(canonicalNamed) > 0 {
		namedOutputsJSON, err = json.Marshal(canonicalNamed)
		if err != nil {
			return commitEffects{}, err
		}
	}

	if err := s.workUnits.MarkExecuteUnitTerminalTx(ctx, tx, wu.ID, *wu.LeaseID, seq, outcome, namedOutputsJSON, stampedResult, unitMetaJSON, now); err != nil {
		return commitEffects{}, err
	}

	return s.advanceDAGTx(ctx, tx, eval.ID, wu.Priority, now)
}

func (s *Scheduler) advanceDAGTx(ctx context.Context, tx pgx.Tx, evalID uuid.UUID, priority string, now time.Time) (commitEffects, error) {
	planRec, err := s.evaluations.GetPlanTx(ctx, tx, evalID)
	if err != nil {
		return commitEffects{}, fmt.Errorf("load evaluation_plan %s: %w", evalID, err)
	}
	var plan stageddag.ExecutionPlan
	if err := json.Unmarshal(planRec.PlanJSON, &plan); err != nil {
		return commitEffects{}, fmt.Errorf("unmarshal evaluation_plan %s: %w", evalID, err)
	}
	units, err := s.workUnits.ListByEvaluationTx(ctx, tx, evalID)
	if err != nil {
		return commitEffects{}, err
	}

	type unitKey struct{ stageID, unitID string }
	unitByKey := make(map[unitKey]store.WorkUnit, len(units))
	for _, u := range units {
		unitByKey[unitKey{u.StageID, u.UnitID}] = u
	}

	var effects commitEffects

	// Enforce fail_fast_group early stop in the same transaction: any open peer (Queued or Dispatched)
	// in a group whose member already returned Succeeded + FAILED transitions to Skipped, and previously
	// Dispatched peers are returned for post-commit lease removal and Credit-free CancelWorkUnit broadcast.
	failedGroups := make(map[string]bool)
	groupByKey := make(map[unitKey]string)
	for _, st := range plan.Stages {
		for _, u := range st.Units {
			if u.FailFastGroup == "" {
				continue
			}
			k := unitKey{st.StageID, u.UnitID}
			groupByKey[k] = u.FailFastGroup
			if row, exists := unitByKey[k]; exists &&
				row.Status == store.WorkUnitStatusSucceeded &&
				row.UnitOutcome != nil && *row.UnitOutcome == store.UnitOutcomeFailed {
				failedGroups[u.FailFastGroup] = true
			}
		}
	}
	if len(failedGroups) > 0 {
		var toSkip []uuid.UUID
		for k, row := range unitByKey {
			if row.Kind != store.WorkUnitKindExecuteUnit {
				continue
			}
			if row.Status != store.WorkUnitStatusQueued && row.Status != store.WorkUnitStatusDispatched {
				continue
			}
			if grp := groupByKey[k]; grp != "" && failedGroups[grp] {
				toSkip = append(toSkip, row.ID)
			}
		}
		if len(toSkip) > 0 {
			skipped, err := s.workUnits.SkipOpenByIDsTx(ctx, tx, evalID, toSkip, now)
			if err != nil {
				return commitEffects{}, err
			}
			for _, sk := range skipped {
				unitByKey[unitKey{sk.StageID, sk.UnitID}] = sk
			}
			effects.canceledUnits = append(effects.canceledUnits, skipped...)
			effects.cancelReason = "fail_fast_group"
		}
	}

	// Iterate until fixed point so cascading Skipped stages settle in one transaction.
	for {
		progressed := false
		for _, st := range plan.Stages {
			// Check if stage has already been expanded (any unit row exists).
			expanded := false
			for _, u := range st.Units {
				if _, ok := unitByKey[unitKey{st.StageID, u.UnitID}]; ok {
					expanded = true
					break
				}
			}
			if expanded {
				continue
			}

			// Evaluate all dependencies of st.
			allDepsSettled := true
			gateSatisfied := true
			for _, depID := range st.DependsOn {
				depStage := findStage(&plan, depID)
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
				newID := uuidv7.NewAt(now)
				row := store.WorkUnit{
					ID:              newID,
					EvaluationID:    evalID,
					StageID:         st.StageID,
					UnitID:          u.UnitID,
					Kind:            store.WorkUnitKindExecuteUnit,
					ExecutionClass:  u.ExecutionClass,
					Priority:        priority,
					Status:          store.WorkUnitStatusQueued,
					MaxAttempts:     3,
					UnitPayloadJSON: u.UnitPayload,
					CreatedAt:       now,
					UpdatedAt:       now,
				}
				skipUnit := !gateSatisfied || (u.FailFastGroup != "" && failedGroups[u.FailFastGroup])
				if skipUnit {
					row.Status = store.WorkUnitStatusSkipped
					row.FinishedAt = &now
				}
				created, err := s.workUnits.CreateIdempotentTx(ctx, tx, row)
				if err != nil {
					return commitEffects{}, err
				}
				if created {
					unitByKey[unitKey{st.StageID, u.UnitID}] = row
					if !skipUnit {
						effects.enqueueIDs = append(effects.enqueueIDs, newID)
					}
				}
			}
		}
		if !progressed {
			break
		}
	}

	// If every planned stage is now settled (every unit Succeeded or Skipped), idempotently create implicit Aggregate.
	allSettled := true
	for _, st := range plan.Stages {
		settled, _, _ := evalStageState(&st, unitByKey)
		if !settled {
			allSettled = false
			break
		}
	}
	if allSettled {
		aggID := uuidv7.NewAt(now)
		created, err := s.workUnits.CreateIdempotentTx(ctx, tx, store.WorkUnit{
			ID:              aggID,
			EvaluationID:    evalID,
			StageID:         stageddag.AggregateStageID,
			UnitID:          stageddag.AggregateUnitID,
			Kind:            store.WorkUnitKindAggregate,
			ExecutionClass:  store.ExecutionClassLightweight,
			Priority:        priority,
			Status:          store.WorkUnitStatusQueued,
			MaxAttempts:     3,
			UnitPayloadJSON: []byte(`{}`),
			CreatedAt:       now,
			UpdatedAt:       now,
		})
		if err != nil {
			return commitEffects{}, err
		}
		if created {
			effects.enqueueIDs = append(effects.enqueueIDs, aggID)
		}
	}

	return effects, nil
}

func findStage(plan *stageddag.ExecutionPlan, stageID string) *stageddag.StageSpec {
	for i := range plan.Stages {
		if plan.Stages[i].StageID == stageID {
			return &plan.Stages[i]
		}
	}
	return nil
}

func evalStageState[K ~struct{ stageID, unitID string }](st *stageddag.StageSpec, unitByKey map[K]store.WorkUnit) (settled, allPassed, anyPassed bool) {
	allPassed = true
	for _, u := range st.Units {
		row, exists := unitByKey[K{st.StageID, u.UnitID}]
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

// applyStagedAttemptAttributionTx enforces authoritative upstream ExecuteUnit attempt numbers on
// Aggregate's Grade Report: each Case Run keeps its originating ExecuteUnit's dispatch_attempt
// (never overwritten by Aggregate's attempt_no), and each StageReport records max(attempt_no).
func (s *Scheduler) applyStagedAttemptAttributionTx(ctx context.Context, tx pgx.Tx, evalID uuid.UUID, report *gradereport.GradeReport) error {
	units, err := s.workUnits.ListByEvaluationTx(ctx, tx, evalID)
	if err != nil {
		return err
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
	return nil
}

func protoArtifactToReport(a *simulsysv1.ArtifactRef) gradereport.ArtifactRefReport {
	kind := "blob"
	if a.GetKind() == simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE {
		kind = "dir_archive"
	}
	purpose := store.BlobOwnerIntermediateArtifact
	if a.GetPurpose() == simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT {
		purpose = store.BlobOwnerReportAttachment
	}
	return gradereport.ArtifactRefReport{
		ArtifactID: a.GetArtifactId(),
		Name:       a.GetName(),
		SHA256:     a.GetSha256(),
		SizeBytes:  a.GetSizeBytes(),
		Kind:       kind,
		Purpose:    purpose,
		Visibility: protoVisibilityToStore(a.GetVisibility()),
		MediaType:  a.GetMediaType(),
		Label:      a.GetLabel(),
	}
}

func reportArtifactToProto(a gradereport.ArtifactRefReport) *simulsysv1.ArtifactRef {
	kind := simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB
	if a.Kind == "dir_archive" {
		kind = simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE
	}
	purpose := simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE
	if a.Purpose == store.BlobOwnerReportAttachment {
		purpose = simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT
	}
	vis := simulsysv1.Visibility_VISIBILITY_HIDDEN
	switch a.Visibility {
	case store.BlobVisibilityPublic:
		vis = simulsysv1.Visibility_VISIBILITY_PUBLIC
	case store.BlobVisibilityAfterClose:
		vis = simulsysv1.Visibility_VISIBILITY_AFTER_CLOSE
	}
	return &simulsysv1.ArtifactRef{
		ArtifactId: a.ArtifactID,
		Name:       a.Name,
		Sha256:     a.SHA256,
		SizeBytes:  a.SizeBytes,
		Kind:       kind,
		Purpose:    purpose,
		Visibility: vis,
		MediaType:  a.MediaType,
		Label:      a.Label,
	}
}

func (s *Scheduler) applyCanceledUnitsPostCommit(units []store.WorkUnit, reason string) {
	for _, unit := range units {
		delete(s.queue, unit.ID)
		s.mu.Lock()
		delete(s.pendingEnqueues, unit.ID)
		s.mu.Unlock()
		if unit.LeaseID != nil && unit.NodeID != nil {
			id := unit.LeaseID.String()
			s.removeLease(id)
			s.sendCancel(*unit.NodeID, id, reason)
		}
	}
}

func isValidWorkUnitKind(kind string) bool {
	switch kind {
	case store.WorkUnitKindSingleShot, store.WorkUnitKindPlan, store.WorkUnitKindExecuteUnit, store.WorkUnitKindAggregate:
		return true
	default:
		return false
	}
}

// restoreStagedDAGs loads evaluation_plans and all work_units (including completed upstream units)
// for every non-terminal staged_dag Evaluation on Panel startup, idempotently rebuilding DAG
// readiness (missing root/downstream stages, cascading Skipped stages, and implicit Aggregate)
// without duplicating existing Work Units.
func (s *Scheduler) restoreStagedDAGs(ctx context.Context) error {
	plans, err := s.evaluations.ListPlansForNonTerminal(ctx)
	if err != nil {
		return err
	}
	now := s.clk.Now().UTC()
	for _, p := range plans {
		meta, err := s.evaluations.GetByID(ctx, p.EvaluationID)
		if errors.Is(err, store.ErrNotFound) {
			continue
		}
		if err != nil {
			return err
		}
		if !executionOpen(meta.Status) {
			continue
		}
		if err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
			_, eval, err := s.lockEvaluation(ctx, tx, meta.SubmissionID, meta.ID)
			if err != nil || !executionOpen(eval.Status) {
				return err
			}
			units, err := s.workUnits.ListByEvaluationTx(ctx, tx, eval.ID)
			if err != nil {
				return err
			}
			priority := store.WorkUnitPriorityNormalSubmission
			if len(units) > 0 && units[0].Priority != "" {
				priority = units[0].Priority
			}
			_, err = s.advanceDAGTx(ctx, tx, eval.ID, priority, now)
			return err
		}); err != nil {
			return fmt.Errorf("restore staged_dag evaluation %s: %w", p.EvaluationID, err)
		}
	}
	return nil
}

// ErrPlanNotFound is returned when an execute_unit or aggregate cannot locate its persisted evaluation_plans row.
var ErrPlanNotFound = errors.New("evaluation plan not found")
