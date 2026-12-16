package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/evaluation"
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
	parentEvalID  *uuid.UUID
	revisionID    uuid.UUID
	verdict       string
	evalDuration  time.Duration
}

func effectiveRevisionID(sub store.Submission, eval store.Evaluation) uuid.UUID {
	if eval.ProblemRevisionID != nil {
		return *eval.ProblemRevisionID
	}
	return sub.ProblemRevisionID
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
	resolved, allowedSHAs := ResolveUnitInputs(units, unitSpec)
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
	return BuildAggregatePayload(plan, units)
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

	var canonicalNamed map[string]gradereport.ArtifactRefReport
	if len(completed.GetExportedArtifacts()) > 0 || len(completed.GetNamedOutputs()) > 0 {
		if s.blobService == nil {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: "invalid exported artifact: blob service unavailable"}, false, now)
		}
		artReq, err := buildWorkUnitArtifactRequest(eval.ID, *wu.LeaseID, completed.GetExportedArtifacts(), completed.GetNamedOutputs(), nil, false, now)
		if errors.Is(err, blobstore.ErrInvalidArtifact) {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
		}
		canonicalNamed, err = s.blobService.PublishWorkUnitArtifactsTx(ctx, tx, artReq)
		if errors.Is(err, blobstore.ErrInvalidArtifact) {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
		}
		if err != nil {
			return commitEffects{}, err
		}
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

	decision := ComputeDAGAdvance(&plan, units)
	var effects commitEffects

	if len(decision.SkipOpenUnitIDs) > 0 {
		skipped, err := s.workUnits.SkipOpenByIDsTx(ctx, tx, evalID, decision.SkipOpenUnitIDs, now)
		if err != nil {
			return commitEffects{}, err
		}
		effects.canceledUnits = append(effects.canceledUnits, skipped...)
		effects.cancelReason = "fail_fast_group"
	}

	for _, planned := range decision.NewUnits {
		newID := uuidv7.NewAt(now)
		row := store.WorkUnit{
			ID:              newID,
			EvaluationID:    evalID,
			StageID:         planned.StageID,
			UnitID:          planned.UnitID,
			Kind:            store.WorkUnitKindExecuteUnit,
			ExecutionClass:  planned.ExecutionClass,
			Priority:        priority,
			Status:          store.WorkUnitStatusQueued,
			MaxAttempts:     3,
			UnitPayloadJSON: planned.UnitPayload,
			CreatedAt:       now,
			UpdatedAt:       now,
		}
		if planned.Skipped {
			row.Status = store.WorkUnitStatusSkipped
			row.FinishedAt = &now
		}
		created, err := s.workUnits.CreateIdempotentTx(ctx, tx, row)
		if err != nil {
			return commitEffects{}, err
		}
		if created && !planned.Skipped {
			effects.enqueueIDs = append(effects.enqueueIDs, newID)
		}
	}

	if decision.CreateAggregate {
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
		s.deleteQueuedWork(unit.ID)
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
		if !evaluation.ExecutionOpen(meta.Status) {
			continue
		}
		if err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
			_, eval, err := s.lifecycle.LockTx(ctx, tx, meta.SubmissionID, meta.ID)
			if err != nil || !evaluation.ExecutionOpen(eval.Status) {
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
