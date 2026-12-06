package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/node/runner"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/testkit"
)

type stagedFaultEnv struct {
	h          *testkit.PanelHarness
	admin      *testkit.CookieClient
	problemID  string
	dispatches chan routedFaultDispatch
	acks       chan *simulsysv1.WorkUnitAck
	cancels    chan routedFaultCancel
}

type routedFaultDispatch struct {
	nodeName string
	node     *testkit.FaultInjectingNode
	req      *simulsysv1.DispatchWorkUnit
}

type routedFaultCancel struct {
	nodeName string
	cancel   *simulsysv1.CancelWorkUnit
}

func newStagedFaultEnv(t *testing.T, opts ...testkit.HarnessOption) *stagedFaultEnv {
	t.Helper()
	h := testkit.NewPanelHarness(t, opts...)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": probeStagedManifest("1.0.0"),
		"enabled":  true,
	}), http.StatusCreated)
	return &stagedFaultEnv{
		h:          h,
		admin:      admin,
		dispatches: make(chan routedFaultDispatch, 64),
		acks:       make(chan *simulsysv1.WorkUnitAck, 64),
		cancels:    make(chan routedFaultCancel, 64),
	}
}

func (e *stagedFaultEnv) addNode(t *testing.T, name string, caps []string, capPool *simulsysv1.PoolCapacity) *testkit.FaultInjectingNode {
	t.Helper()
	allCaps := append([]string{"plugin:" + probeStagedPluginID + "@^1.0"}, caps...)
	if capPool == nil {
		capPool = &simulsysv1.PoolCapacity{LightweightSlots: 4, IsolatedSingleSlots: 2, IsolatedSingleMemoryMb: 1024}
	}
	var ref *testkit.FaultInjectingNode
	ref = e.h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:      name,
		Capabilities:  allCaps,
		Plugins:       []*simulsysv1.PluginInfo{{PluginId: probeStagedPluginID, Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "staged_dag", CircuitState: "closed"}},
		TotalCapacity: capPool,
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) {
			e.dispatches <- routedFaultDispatch{nodeName: name, node: ref, req: req}
		},
		OnWorkUnitAck: func(ack *simulsysv1.WorkUnitAck) {
			e.acks <- ack
		},
		OnCancelWork: func(cancel *simulsysv1.CancelWorkUnit) {
			e.cancels <- routedFaultCancel{nodeName: name, cancel: cancel}
		},
	})
	return ref
}

func (e *stagedFaultEnv) publishProblem(t *testing.T, title string) (probID, revID string) {
	t.Helper()
	probResp := scheduleJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          title,
		"visibility":     "public",
		"plugin_id":      probeStagedPluginID,
		"plugin_version": "1.0.0",
		"draft_config":   map[string]any{"expected": "ok"},
	}), http.StatusCreated)
	probID = probResp["problem"].(map[string]any)["id"].(string)
	pubResp := scheduleJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated)
	revID = pubResp["revision"].(map[string]any)["id"].(string)
	e.problemID = probID
	return probID, revID
}

func (e *stagedFaultEnv) submit(t *testing.T, actor *testkit.CookieClient, probID, code string) (evalID, subID string) {
	t.Helper()
	created := scheduleJSON(t, actor.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"code": code}},
	}), http.StatusCreated)
	return created["evaluation"].(map[string]any)["id"].(string), created["submission"].(map[string]any)["id"].(string)
}

func TestPanel_StagedDAG_GatePoliciesAndCascadingSkip(t *testing.T) {
	e := newStagedFaultEnv(t)
	e.addNode(t, "gate-node", nil, nil)
	probID, _ := e.publishProblem(t, "Gate Policies DAG")
	evalID, _ := e.submit(t, e.admin, probID, "ok")

	planDisp := scheduleReceive(t, e.dispatches)
	if planDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN {
		t.Fatalf("expected PLAN, got %v", planDisp.req.GetKind())
	}

	planJSON := []byte(`{
		"stages": [
			{
				"stage_id": "s_root",
				"kind": "test",
				"units": [
					{"unit_id": "u_pass", "execution_class": "lightweight"},
					{"unit_id": "u_fail", "execution_class": "lightweight"}
				]
			},
			{
				"stage_id": "s_all",
				"kind": "test",
				"depends_on": ["s_root"],
				"gate_policy": "all_units_passed",
				"units": [
					{"unit_id": "u_all", "execution_class": "lightweight"}
				]
			},
			{
				"stage_id": "s_cascade",
				"kind": "test",
				"depends_on": ["s_all"],
				"gate_policy": "any_unit_passed",
				"units": [
					{"unit_id": "u_cascade", "execution_class": "lightweight"}
				]
			},
			{
				"stage_id": "s_any",
				"kind": "test",
				"depends_on": ["s_root"],
				"gate_policy": "any_unit_passed",
				"units": [
					{"unit_id": "u_any", "execution_class": "lightweight"}
				]
			},
			{
				"stage_id": "s_always",
				"kind": "finalize",
				"depends_on": ["s_cascade", "s_any"],
				"gate_policy": "always",
				"units": [
					{"unit_id": "u_always", "execution_class": "lightweight"}
				]
			}
		]
	}`)
	scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
	})
	scheduleReceive(t, e.acks)

	// Receive both root units: u_pass -> PASSED, u_fail -> FAILED.
	rootDisps := make(map[string]routedFaultDispatch, 2)
	for range 2 {
		d := scheduleReceive(t, e.dispatches)
		if d.req.GetStageId() != "s_root" {
			t.Fatalf("expected s_root unit, got %s/%s", d.req.GetStageId(), d.req.GetUnitId())
		}
		rootDisps[d.req.GetUnitId()] = d
	}
	scheduleReport(t, rootDisps["u_pass"].node, &simulsysv1.WorkUnitCompleted{
		LeaseId: rootDisps["u_pass"].req.GetLeaseId(), SeqNo: 1, WorkUnitId: rootDisps["u_pass"].req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{"ok":true}`),
	})
	scheduleReceive(t, e.acks)
	scheduleReport(t, rootDisps["u_fail"].node, &simulsysv1.WorkUnitCompleted{
		LeaseId: rootDisps["u_fail"].req.GetLeaseId(), SeqNo: 1, WorkUnitId: rootDisps["u_fail"].req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED, UnitResultJson: []byte(`{"ok":false}`),
	})
	scheduleReceive(t, e.acks)

	// Only s_any/u_any must be dispatched now; s_all and s_cascade must cascade to Skipped without dispatch.
	anyDisp := scheduleReceive(t, e.dispatches)
	if anyDisp.req.GetStageId() != "s_any" || anyDisp.req.GetUnitId() != "u_any" {
		t.Fatalf("expected s_any/u_any, got %s/%s", anyDisp.req.GetStageId(), anyDisp.req.GetUnitId())
	}
	select {
	case extra := <-e.dispatches:
		t.Fatalf("unexpected extra dispatch while s_any is still running: %s/%s", extra.req.GetStageId(), extra.req.GetUnitId())
	case <-time.After(150 * time.Millisecond):
	}

	// Complete s_any with FAILED -> s_always (gate_policy: always) MUST still run!
	scheduleReport(t, anyDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: anyDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: anyDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED, UnitResultJson: []byte(`{"any_failed":true}`),
	})
	scheduleReceive(t, e.acks)

	alwaysDisp := scheduleReceive(t, e.dispatches)
	if alwaysDisp.req.GetStageId() != "s_always" || alwaysDisp.req.GetUnitId() != "u_always" {
		t.Fatalf("expected s_always/u_always, got %s/%s", alwaysDisp.req.GetStageId(), alwaysDisp.req.GetUnitId())
	}
	scheduleReport(t, alwaysDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: alwaysDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: alwaysDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{"always_ran":true}`),
	})
	scheduleReceive(t, e.acks)

	// Implicit Aggregate must be dispatched with exact settled & skipped stage results.
	aggDisp := scheduleReceive(t, e.dispatches)
	if aggDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE {
		t.Fatalf("expected AGGREGATE, got %v", aggDisp.req.GetKind())
	}
	var stageResults stageddag.StageResultsPayload
	if err := json.Unmarshal(aggDisp.req.GetStageResultsJson(), &stageResults); err != nil {
		t.Fatalf("unmarshal stage_results_json: %v", err)
	}
	gotStages := make(map[string]stageddag.StageResultSummary, len(stageResults.Stages))
	for _, st := range stageResults.Stages {
		gotStages[st.StageID] = st
	}
	if len(gotStages) != 5 {
		t.Fatalf("expected 5 stages in Aggregate payload, got %d: %+v", len(gotStages), stageResults.Stages)
	}
	if gotStages["s_root"].Status != "Succeeded" || gotStages["s_all"].Status != "Skipped" ||
		gotStages["s_cascade"].Status != "Skipped" || gotStages["s_any"].Status != "Succeeded" ||
		gotStages["s_always"].Status != "Succeeded" {
		t.Fatalf("unexpected stage statuses in Aggregate payload: %+v", gotStages)
	}
	if gotStages["s_all"].Units[0].Status != "Skipped" || gotStages["s_cascade"].Units[0].Status != "Skipped" {
		t.Fatalf("expected s_all and s_cascade unit status=Skipped, got %+v / %+v", gotStages["s_all"], gotStages["s_cascade"])
	}

	scheduleReport(t, aggDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: aggDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: aggDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded:      true,
		CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: []byte(`{
			"verdict": "Partial",
			"normalized_score": 0.5,
			"summary": "gate policies verified",
			"stages": [
				{"stage_id": "s_root", "kind": "test", "verdict": "Partial"},
				{"stage_id": "s_all", "kind": "test", "verdict": "Skipped"},
				{"stage_id": "s_cascade", "kind": "test", "verdict": "Skipped"},
				{"stage_id": "s_any", "kind": "test", "verdict": "WrongAnswer"},
				{"stage_id": "s_always", "kind": "finalize", "verdict": "Accepted"}
			]
		}`),
	})
	scheduleReceive(t, e.acks)

	ev := scheduleEvaluation(t, e.admin, evalID)
	if ev["status"] != "Completed" || ev["verdict"] != "Partial" || ev["effective_normalized_score"] != float64(0.5) {
		t.Fatalf("unexpected final evaluation: %+v", ev)
	}
}

func TestPanel_StagedDAG_FailFastGroup_CrossNodeEarlyStopAndLateFence(t *testing.T) {
	e := newStagedFaultEnv(t)
	nodeCap := &simulsysv1.PoolCapacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMb: 512}
	e.addNode(t, "ff-node-1", nil, nodeCap)
	e.addNode(t, "ff-node-2", nil, nodeCap)

	probID, _ := e.publishProblem(t, "FailFast Group Cross-Node")
	evalID, _ := e.submit(t, e.admin, probID, "wrong")

	planDisp := scheduleReceive(t, e.dispatches)
	planJSON := []byte(`{
		"stages": [
			{
				"stage_id": "subtask1",
				"kind": "test",
				"units": [
					{"unit_id": "u1", "execution_class": "isolated_single", "fail_fast_group": "sg1", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}},
					{"unit_id": "u2", "execution_class": "isolated_single", "fail_fast_group": "sg1", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}},
					{"unit_id": "u3", "execution_class": "isolated_single", "fail_fast_group": "sg1", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}}
				]
			},
			{
				"stage_id": "subtask2",
				"kind": "test",
				"depends_on": ["subtask1"],
				"gate_policy": "all_units_passed",
				"units": [
					{"unit_id": "u4", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}}
				]
			},
			{
				"stage_id": "independent",
				"kind": "test",
				"units": [
					{"unit_id": "u_indep", "execution_class": "lightweight", "fail_fast_group": "sg2"}
				]
			}
		]
	}`)
	scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
	})
	scheduleReceive(t, e.acks)

	// With 2 nodes x 1 isolated_single slot each, exactly 2 of {u1, u2, u3} are dispatched across the 2 nodes
	// while the 3rd stays Queued, and independent/u_indep (lightweight) is dispatched concurrently.
	var sgDisps []routedFaultDispatch
	var indepDisp routedFaultDispatch
	for range 3 {
		d := scheduleReceive(t, e.dispatches)
		if d.req.GetStageId() == "subtask1" {
			sgDisps = append(sgDisps, d)
		} else if d.req.GetStageId() == "independent" {
			indepDisp = d
		} else {
			t.Fatalf("unexpected initial dispatch: %s/%s", d.req.GetStageId(), d.req.GetUnitId())
		}
	}
	if len(sgDisps) != 2 || indepDisp.req == nil {
		t.Fatalf("expected 2 subtask1 dispatches and 1 independent dispatch, got sg=%d indep=%v", len(sgDisps), indepDisp.req != nil)
	}
	if sgDisps[0].nodeName == sgDisps[1].nodeName {
		t.Fatalf("expected subtask1 units dispatched across 2 distinct nodes, both landed on %s", sgDisps[0].nodeName)
	}

	// Report saturated 0 isolated_single credits on peer node to verify CancelWorkUnit bypasses Credit limits.
	failing := sgDisps[0]
	peer := sgDisps[1]
	if err := peer.node.SendHeartbeat(&simulsysv1.CreditAndHeartbeat{
		AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: 0, IsolatedSingleSlots: 0, IsolatedSingleMemoryMb: 0},
		ActiveLeaseIds:   []string{peer.req.GetLeaseId()},
	}); err != nil {
		t.Fatalf("send zero-credit heartbeat: %v", err)
	}

	// Trigger fail_fast_group early stop by completing failing unit with normal FAILED outcome.
	scheduleReport(t, failing.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: failing.req.GetLeaseId(), SeqNo: 1, WorkUnitId: failing.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		UnitResultJson: []byte(`{"case_runs":[{"case_id":"c1","verdict":"WrongAnswer"}]}`),
	})
	ack := scheduleReceive(t, e.acks)
	if ack.GetLeaseId() != failing.req.GetLeaseId() || ack.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_ACCEPTED {
		t.Fatalf("unexpected failing unit ACK: %+v", ack)
	}

	// Peer node MUST immediately receive CancelWorkUnit for its in-flight sg1 unit.
	gotCancel := scheduleReceive(t, e.cancels)
	if gotCancel.nodeName != peer.nodeName || gotCancel.cancel.GetLeaseId() != peer.req.GetLeaseId() {
		t.Fatalf("expected CancelWorkUnit on %s lease %s, got %s lease %s", peer.nodeName, peer.req.GetLeaseId(), gotCancel.nodeName, gotCancel.cancel.GetLeaseId())
	}

	// Independent unit (different fail_fast_group) MUST NOT be canceled.
	select {
	case extraCancel := <-e.cancels:
		t.Fatalf("unexpected extra CancelWorkUnit: %+v", extraCancel)
	case <-time.After(150 * time.Millisecond):
	}

	// Simulate a late completion from the canceled peer unit -> must be safely fenced as STALE_LEASE
	// without marking the Evaluation Failed (SystemError).
	scheduleReport(t, peer.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: peer.req.GetLeaseId(), SeqNo: 1, WorkUnitId: peer.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson: []byte(`{"case_runs":[{"case_id":"c2","verdict":"Accepted"}]}`),
	})
	staleAck := scheduleReceive(t, e.acks)
	if staleAck.GetLeaseId() != peer.req.GetLeaseId() || staleAck.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE {
		t.Fatalf("expected STALE_LEASE ACK for late fail_fast peer, got %+v", staleAck)
	}
	// Drain the defensive cancel sent alongside STALE_LEASE.
	_ = scheduleReceive(t, e.cancels)

	// Third Queued sg1 unit and downstream subtask2 must NEVER be dispatched.
	select {
	case extraDisp := <-e.dispatches:
		t.Fatalf("expected queued fail_fast peer & downstream subtask2 to be skipped, got dispatch %s/%s", extraDisp.req.GetStageId(), extraDisp.req.GetUnitId())
	case <-time.After(150 * time.Millisecond):
	}

	// Now complete independent/u_indep -> implicit Aggregate must be dispatched!
	scheduleReport(t, indepDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: indepDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: indepDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson: []byte(`{"case_runs":[{"case_id":"c_indep","verdict":"Accepted"}]}`),
	})
	scheduleReceive(t, e.acks)

	aggDisp := scheduleReceive(t, e.dispatches)
	if aggDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE {
		t.Fatalf("expected AGGREGATE after fail_fast + independent settled, got %v %s/%s", aggDisp.req.GetKind(), aggDisp.req.GetStageId(), aggDisp.req.GetUnitId())
	}
	var stageResults stageddag.StageResultsPayload
	if err := json.Unmarshal(aggDisp.req.GetStageResultsJson(), &stageResults); err != nil {
		t.Fatalf("unmarshal stage_results_json: %v", err)
	}
	byStage := make(map[string]stageddag.StageResultSummary, len(stageResults.Stages))
	for _, st := range stageResults.Stages {
		byStage[st.StageID] = st
	}
	if byStage["subtask2"].Status != "Skipped" {
		t.Fatalf("expected subtask2 status=Skipped, got %+v", byStage["subtask2"])
	}
	skippedCount, failedCount := 0, 0
	for _, u := range byStage["subtask1"].Units {
		switch u.Status {
		case "Skipped":
			skippedCount++
		case "Succeeded":
			if u.Outcome == "FAILED" {
				failedCount++
			}
		default:
			t.Fatalf("unexpected subtask1 unit status %+v", u)
		}
	}
	if failedCount != 1 || skippedCount != 2 {
		t.Fatalf("expected subtask1 to have 1 Succeeded/FAILED and 2 Skipped units, got failed=%d skipped=%d units=%+v", failedCount, skippedCount, byStage["subtask1"].Units)
	}

	scheduleReport(t, aggDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: aggDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: aggDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded:      true,
		CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: []byte(`{
			"verdict": "Partial",
			"normalized_score": 0.5,
			"summary": "fail_fast early stop settled cleanly",
			"stages": [
				{"stage_id": "subtask1", "kind": "test", "verdict": "WrongAnswer", "case_runs": [{"case_id": "c1", "verdict": "WrongAnswer"}]},
				{"stage_id": "subtask2", "kind": "test", "verdict": "Skipped"},
				{"stage_id": "independent", "kind": "test", "verdict": "Accepted", "case_runs": [{"case_id": "c_indep", "verdict": "Accepted"}]}
			]
		}`),
	})
	scheduleReceive(t, e.acks)

	ev := scheduleEvaluation(t, e.admin, evalID)
	if ev["status"] != "Completed" || ev["verdict"] != "Partial" {
		t.Fatalf("expected Completed/Partial (not SystemError), got %+v", ev)
	}
}

func TestPanel_StagedDAG_UnrecoverableErrors_CancelAllAndNeverAggregate(t *testing.T) {
	t.Run("problem_config_invalid_cancels_inflight_and_queued_and_preserves_failed_diagnostic", func(t *testing.T) {
		e := newStagedFaultEnv(t)
		nodeCap := &simulsysv1.PoolCapacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMb: 512}
		e.addNode(t, "err-node-1", nil, nodeCap)
		e.addNode(t, "err-node-2", nil, nodeCap)
		probID, _ := e.publishProblem(t, "Unrecoverable Config Invalid")
		evalID, _ := e.submit(t, e.admin, probID, "code")

		planDisp := scheduleReceive(t, e.dispatches)
		planJSON := []byte(`{
			"stages": [{
				"stage_id": "run",
				"kind": "test",
				"units": [
					{"unit_id": "u1", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}},
					{"unit_id": "u2", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}},
					{"unit_id": "u3", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}}
				]
			}]
		}`)
		scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
		})
		scheduleReceive(t, e.acks)

		first := scheduleReceive(t, e.dispatches)
		second := scheduleReceive(t, e.dispatches)
		// Deterministically pick the unit that sorts LATER (higher ID) as uPeer so it would be scanned
		// first in reverse order if loadRedactedDiagnosticSummary didn't prioritize Status=Failed!
		uFail, uPeer := first, second
		if first.req.GetWorkUnitId() > second.req.GetWorkUnitId() {
			uFail, uPeer = second, first
		}
		scheduleReport(t, uPeer.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: uPeer.req.GetLeaseId(), SeqNo: 1, WorkUnitId: uPeer.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: false, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
			Error: &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, Message: "transient bump"},
		})
		scheduleReceive(t, e.acks)
		// One queued unit (either u3 or uPeer retry) gets dispatched now.
		inflightPeer := scheduleReceive(t, e.dispatches)

		// Now fail uFail with PROBLEM_CONFIG_INVALID -> immediate full-eval stop!
		scheduleReport(t, uFail.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: uFail.req.GetLeaseId(), SeqNo: 1, WorkUnitId: uFail.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: false, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
			Error: &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID, Message: "missing test case file"},
		})
		scheduleReceive(t, e.acks)

		cancelMsg := scheduleReceive(t, e.cancels)
		if cancelMsg.cancel.GetLeaseId() != inflightPeer.req.GetLeaseId() {
			t.Fatalf("expected CancelWorkUnit for inflight peer %s, got %s", inflightPeer.req.GetLeaseId(), cancelMsg.cancel.GetLeaseId())
		}

		// Neither queued units nor Aggregate may ever be dispatched.
		select {
		case extra := <-e.dispatches:
			t.Fatalf("expected no further dispatches or Aggregate after PROBLEM_CONFIG_INVALID, got %v %s/%s", extra.req.GetKind(), extra.req.GetStageId(), extra.req.GetUnitId())
		case <-time.After(150 * time.Millisecond):
		}

		ev := scheduleEvaluation(t, e.admin, evalID)
		if ev["status"] != "Failed" || ev["verdict"] != "SystemError" {
			t.Fatalf("expected Failed (SystemError), got %+v", ev)
		}
		diag := ev["diagnostic_summary"].(map[string]any)
		if diag["error_category"] != "PROBLEM_CONFIG_INVALID" {
			t.Fatalf("expected diagnostic error_category=PROBLEM_CONFIG_INVALID, got %+v", diag)
		}
	})

	t.Run("transient_retry_exhaustion_cancels_peer_and_never_aggregates", func(t *testing.T) {
		e := newStagedFaultEnv(t)
		nodeCap := &simulsysv1.PoolCapacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMb: 512}
		e.addNode(t, "retry-node-1", nil, nodeCap)
		e.addNode(t, "retry-node-2", nil, nodeCap)
		probID, _ := e.publishProblem(t, "Unrecoverable Retry Exhaustion")
		evalID, _ := e.submit(t, e.admin, probID, "code")

		planDisp := scheduleReceive(t, e.dispatches)
		planJSON := []byte(`{
			"stages": [{
				"stage_id": "run",
				"kind": "test",
				"units": [
					{"unit_id": "u_flaky", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}},
					{"unit_id": "u_steady", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}}
				]
			}]
		}`)
		scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
		})
		scheduleReceive(t, e.acks)

		var flaky, steady routedFaultDispatch
		for range 2 {
			d := scheduleReceive(t, e.dispatches)
			if d.req.GetUnitId() == "u_flaky" {
				flaky = d
			} else {
				steady = d
			}
		}

		// Exhaust max_attempts = 3 on u_flaky while u_steady stays in-flight.
		for attempt := int32(1); attempt <= 3; attempt++ {
			if flaky.req.GetAttemptNo() != attempt {
				t.Fatalf("expected flaky attempt %d, got %d", attempt, flaky.req.GetAttemptNo())
			}
			scheduleReport(t, flaky.node, &simulsysv1.WorkUnitCompleted{
				LeaseId: flaky.req.GetLeaseId(), SeqNo: 1, WorkUnitId: flaky.req.GetWorkUnitId(), AttemptNo: attempt,
				Succeeded: false, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
				Error: &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, Message: "sidecar crash"},
			})
			scheduleReceive(t, e.acks)
			if attempt < 3 {
				flaky = scheduleReceive(t, e.dispatches)
			}
		}

		cancelMsg := scheduleReceive(t, e.cancels)
		if cancelMsg.cancel.GetLeaseId() != steady.req.GetLeaseId() {
			t.Fatalf("expected CancelWorkUnit for steady lease %s, got %s", steady.req.GetLeaseId(), cancelMsg.cancel.GetLeaseId())
		}
		select {
		case extra := <-e.dispatches:
			t.Fatalf("expected no Aggregate after retry exhaustion, got %v", extra.req.GetKind())
		case <-time.After(150 * time.Millisecond):
		}

		ev := scheduleEvaluation(t, e.admin, evalID)
		if ev["status"] != "Failed" || ev["verdict"] != "SystemError" {
			t.Fatalf("expected Failed (SystemError), got %+v", ev)
		}
	})

	t.Run("unmatchable_node_timeout_cancels_inflight_peer_and_never_aggregates", func(t *testing.T) {
		e := newStagedFaultEnv(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
			cfg.UnmatchableWaitTimeout = 2 * time.Second
		}))
		e.addNode(t, "only-node", nil, nil)
		probID, _ := e.publishProblem(t, "Unrecoverable Unmatchable Timeout")
		evalID, _ := e.submit(t, e.admin, probID, "code")

		planDisp := scheduleReceive(t, e.dispatches)
		planJSON := []byte(`{
			"stages": [
				{
					"stage_id": "run_ok",
					"kind": "test",
					"units": [{"unit_id": "u_ok", "execution_class": "lightweight"}]
				},
				{
					"stage_id": "run_missing",
					"kind": "test",
					"required_capabilities": ["lang:nonexistent"],
					"units": [{"unit_id": "u_missing", "execution_class": "lightweight"}]
				}
			]
		}`)
		scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
		})
		scheduleReceive(t, e.acks)

		okDisp := scheduleReceive(t, e.dispatches)
		if okDisp.req.GetStageId() != "run_ok" {
			t.Fatalf("expected run_ok/u_ok, got %s/%s", okDisp.req.GetStageId(), okDisp.req.GetUnitId())
		}

		// Advance clock past unmatchableWaitTimeout while keeping lease alive via heartbeat.
		for range 3 {
			e.h.Clock.Advance(time.Second)
			_ = okDisp.node.SendHeartbeat(&simulsysv1.CreditAndHeartbeat{
				AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: 3, IsolatedSingleSlots: 2, IsolatedSingleMemoryMb: 1024},
				ActiveLeaseIds:   []string{okDisp.req.GetLeaseId()},
			})
			time.Sleep(30 * time.Millisecond)
		}

		cancelMsg := scheduleReceive(t, e.cancels)
		if cancelMsg.cancel.GetLeaseId() != okDisp.req.GetLeaseId() {
			t.Fatalf("expected CancelWorkUnit for run_ok lease %s, got %s", okDisp.req.GetLeaseId(), cancelMsg.cancel.GetLeaseId())
		}
		select {
		case extra := <-e.dispatches:
			t.Fatalf("expected no Aggregate after unmatchable timeout, got %v", extra.req.GetKind())
		case <-time.After(150 * time.Millisecond):
		}

		ev := scheduleEvaluation(t, e.admin, evalID)
		if ev["status"] != "Failed" || ev["verdict"] != "SystemError" {
			t.Fatalf("expected Failed (SystemError), got %+v", ev)
		}
		diag := ev["diagnostic_summary"].(map[string]any)
		if diag["error_category"] != "NO_COMPATIBLE_NODE" {
			t.Fatalf("expected NO_COMPATIBLE_NODE, got %+v", diag)
		}
	})

	t.Run("invalid_execute_unit_output_cancels_peer_and_never_aggregates", func(t *testing.T) {
		e := newStagedFaultEnv(t)
		nodeCap := &simulsysv1.PoolCapacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMb: 512}
		e.addNode(t, "inv-node-1", nil, nodeCap)
		e.addNode(t, "inv-node-2", nil, nodeCap)
		probID, _ := e.publishProblem(t, "Unrecoverable Invalid Output")
		evalID, _ := e.submit(t, e.admin, probID, "code")

		planDisp := scheduleReceive(t, e.dispatches)
		planJSON := []byte(`{
			"stages": [{
				"stage_id": "run",
				"kind": "test",
				"units": [
					{"unit_id": "u1", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}},
					{"unit_id": "u2", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}}
				]
			}]
		}`)
		scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
		})
		scheduleReceive(t, e.acks)

		u1 := scheduleReceive(t, e.dispatches)
		u2 := scheduleReceive(t, e.dispatches)

		// Report invalid unit_result_json (not a JSON object) on u1 -> immediate INVALID_PLUGIN_OUTPUT!
		scheduleReport(t, u1.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: u1.req.GetLeaseId(), SeqNo: 1, WorkUnitId: u1.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`["not-an-object"]`),
		})
		scheduleReceive(t, e.acks)

		cancelMsg := scheduleReceive(t, e.cancels)
		if cancelMsg.cancel.GetLeaseId() != u2.req.GetLeaseId() {
			t.Fatalf("expected CancelWorkUnit for peer %s, got %s", u2.req.GetLeaseId(), cancelMsg.cancel.GetLeaseId())
		}
		select {
		case extra := <-e.dispatches:
			t.Fatalf("expected no Aggregate after invalid plugin output, got %v", extra.req.GetKind())
		case <-time.After(150 * time.Millisecond):
		}

		ev := scheduleEvaluation(t, e.admin, evalID)
		if ev["status"] != "Failed" || ev["verdict"] != "SystemError" {
			t.Fatalf("expected Failed (SystemError), got %+v", ev)
		}
		diag := ev["diagnostic_summary"].(map[string]any)
		if diag["error_category"] != "INVALID_PLUGIN_OUTPUT" {
			t.Fatalf("expected INVALID_PLUGIN_OUTPUT, got %+v", diag)
		}
	})
}

func TestPanel_StagedDAG_PanelRestartSelfHealing_AndDisconnectRetryAttempt(t *testing.T) {
	t.Run("restart_at_plan_execute_and_aggregate_with_disconnect_retry_attempt2", func(t *testing.T) {
		e := newStagedFaultEnv(t)
		nodeCap := &simulsysv1.PoolCapacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMb: 512}
		node1 := e.addNode(t, "restart-node-1", nil, nodeCap)
		node2 := e.addNode(t, "restart-node-2", nil, nodeCap)
		probID, _ := e.publishProblem(t, "Mid-DAG Restart Self-Healing")
		evalID, _ := e.submit(t, e.admin, probID, "code")

		// 1. Plan runs and commits 2-stage DAG: prepare(p1) -> run(u1, u2).
		planDisp := scheduleReceive(t, e.dispatches)
		// Advertise 0 credits on both nodes before plan completes so prepare/p1 stays Queued across Restart #1.
		for _, n := range []*testkit.FaultInjectingNode{node1, node2} {
			_ = n.SendHeartbeat(&simulsysv1.CreditAndHeartbeat{
				AvailableCredits: &simulsysv1.PoolCredits{},
			})
		}
		planJSON := []byte(`{
			"stages": [
				{
					"stage_id": "prepare",
					"kind": "compile",
					"units": [{"unit_id": "p1", "execution_class": "lightweight"}]
				},
				{
					"stage_id": "run",
					"kind": "test",
					"depends_on": ["prepare"],
					"gate_policy": "all_units_passed",
					"units": [
						{"unit_id": "u1", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}},
						{"unit_id": "u2", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256}}
					]
				}
			]
		}`)
		scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
		})
		scheduleReceive(t, e.acks)

		// Restart #1: right after plan completed (prepare/p1 is Queued).
		e.h.RestartPanel(t, func(cfg *config.PanelConfig) { cfg.SkipAutoMigrate = true })
		e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)
		node1.Reconnect(t, nil)
		node2.Reconnect(t, nil)

		prepDisp := scheduleReceive(t, e.dispatches)
		if prepDisp.req.GetStageId() != "prepare" || prepDisp.req.GetUnitId() != "p1" {
			t.Fatalf("expected prepare/p1 after Restart #1, got %s/%s", prepDisp.req.GetStageId(), prepDisp.req.GetUnitId())
		}
		scheduleReport(t, prepDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: prepDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: prepDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`{"compiled":true}`),
		})
		scheduleReceive(t, e.acks)

		// 2. Receive both run/u1 and run/u2 across node1 and node2. Complete u1 on attempt 1, keep u2 in-flight.
		runByUnit := map[string]routedFaultDispatch{}
		for range 2 {
			d := scheduleReceive(t, e.dispatches)
			runByUnit[d.req.GetUnitId()] = d
		}
		u1 := runByUnit["u1"]
		u2 := runByUnit["u2"]
		scheduleReport(t, u1.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: u1.req.GetLeaseId(), SeqNo: 1, WorkUnitId: u1.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted","dispatch_attempt":55}]}`),
		})
		scheduleReceive(t, e.acks)

		// Restart #2: mid-execute_unit (prepare/p1 and run/u1 Succeeded, run/u2 in-flight Dispatched!).
		e.h.RestartPanel(t, func(cfg *config.PanelConfig) { cfg.SkipAutoMigrate = true })
		e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)

		// Advance 15s (< 30s startup reconciliation grace window): u2 must NOT be re-dispatched yet!
		u1.node.Reconnect(t, nil)
		e.h.Clock.Advance(15 * time.Second)
		select {
		case premature := <-e.dispatches:
			t.Fatalf("u2 must stay protected during 30s startup grace window, got premature dispatch %s/%s", premature.req.GetStageId(), premature.req.GetUnitId())
		case <-time.After(150 * time.Millisecond):
		}

		// Reconnect u2's node within 30s grace window claiming u2's lease -> Panel keeps the lease!
		u2.node.Reconnect(t, func(h *simulsysv1.NodeHello) {
			h.InflightLeaseIds = []string{u2.req.GetLeaseId()}
			h.AvailableCredits = &simulsysv1.PoolCredits{LightweightSlots: 2, IsolatedSingleSlots: 0, IsolatedSingleMemoryMb: 256}
		})
		welcome := u2.node.Welcome()
		if !slices.Contains(welcome.GetKeepLeaseIds(), u2.req.GetLeaseId()) {
			t.Fatalf("expected PanelWelcome to keep reconciled lease %s, got keep=%v cancel=%v", u2.req.GetLeaseId(), welcome.GetKeepLeaseIds(), welcome.GetCancelLeaseIds())
		}

		// Now abruptly drop u2's node stream -> disconnect triggers retry as attempt_no=2 on the remaining node!
		u2.node.DropStream()
		u2Retry := scheduleReceive(t, e.dispatches)
		if u2Retry.req.GetStageId() != "run" || u2Retry.req.GetUnitId() != "u2" || u2Retry.req.GetAttemptNo() != 2 {
			t.Fatalf("expected u2 disconnect retry attempt=2, got %s/%s attempt=%d", u2Retry.req.GetStageId(), u2Retry.req.GetUnitId(), u2Retry.req.GetAttemptNo())
		}

		// Zero out credits before completing u2 retry so implicit Aggregate stays Queued across Restart #3.
		_ = u2Retry.node.SendHeartbeat(&simulsysv1.CreditAndHeartbeat{
			AvailableCredits: &simulsysv1.PoolCredits{},
			ActiveLeaseIds:   []string{u2Retry.req.GetLeaseId()},
		})
		scheduleReport(t, u2Retry.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: u2Retry.req.GetLeaseId(), SeqNo: 1, WorkUnitId: u2Retry.req.GetWorkUnitId(), AttemptNo: 2,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`{"case_runs":[{"case_id":"c2","verdict":"Accepted","dispatch_attempt":99}]}`),
		})
		scheduleReceive(t, e.acks)

		// Restart #3: right before Aggregate is dispatched!
		e.h.RestartPanel(t, func(cfg *config.PanelConfig) { cfg.SkipAutoMigrate = true })
		e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)
		node1.Reconnect(t, nil)

		aggDisp := scheduleReceive(t, e.dispatches)
		if aggDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE {
			t.Fatalf("expected AGGREGATE after Restart #3, got %v %s/%s", aggDisp.req.GetKind(), aggDisp.req.GetStageId(), aggDisp.req.GetUnitId())
		}

		// Verify zero duplicate work_units were created across all 3 restarts (exactly 5 rows: __plan, p1, u1, u2, __aggregate).
		evalUUID := uuid.MustParse(evalID)
		wus, err := store.NewWorkUnitStore(e.h.Panel.Pool()).ListByEvaluation(context.Background(), evalUUID)
		if err != nil {
			t.Fatalf("list work units: %v", err)
		}
		if len(wus) != 5 {
			t.Fatalf("expected exactly 5 work_units with zero duplicates after 3 restarts, got %d", len(wus))
		}

		// Complete Aggregate trying to overwrite dispatch_attempt -> Panel must preserve c1=1, c2=2, run max_attempt_no=2!
		scheduleReport(t, aggDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: aggDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: aggDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded:      true,
			CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			GradeReportJson: []byte(`{
				"verdict": "Accepted",
				"normalized_score": 1.0,
				"stages": [
					{"stage_id": "prepare", "kind": "compile", "verdict": "Accepted"},
					{"stage_id": "run", "kind": "test", "verdict": "Accepted", "max_attempt_no": 1, "case_runs": [
						{"case_id": "c1", "verdict": "Accepted", "dispatch_attempt": 1},
						{"case_id": "c2", "verdict": "Accepted", "dispatch_attempt": 1}
					]}
				]
			}`),
		})
		scheduleReceive(t, e.acks)

		ev := scheduleEvaluation(t, e.admin, evalID)
		if ev["status"] != "Completed" || ev["verdict"] != "Accepted" {
			t.Fatalf("expected Completed/Accepted, got %+v", ev)
		}
		stages := ev["report"].(map[string]any)["stages"].([]any)
		runStage := stages[1].(map[string]any)
		if runStage["max_attempt_no"] != float64(2) {
			t.Fatalf("expected run stage max_attempt_no=2, got %+v", runStage)
		}
		got := map[string]float64{}
		for _, raw := range runStage["case_runs"].([]any) {
			cr := raw.(map[string]any)
			got[cr["case_id"].(string)] = cr["dispatch_attempt"].(float64)
		}
		if got["c1"] != 1 || got["c2"] != 2 {
			t.Fatalf("expected dispatch_attempt c1=1 c2=2, got %+v", got)
		}
	})

	t.Run("restore_rebuilds_dag_readiness_from_evaluation_plans_and_work_units", func(t *testing.T) {
		e := newStagedFaultEnv(t)
		node := e.addNode(t, "rebuild-node", nil, nil)
		probID, _ := e.publishProblem(t, "Restore Rebuilds DAG Readiness")
		evalID, _ := e.submit(t, e.admin, probID, "code")

		planDisp := scheduleReceive(t, e.dispatches)
		planJSON := []byte(`{
			"stages": [
				{"stage_id": "s1", "kind": "compile", "units": [{"unit_id": "u1", "execution_class": "lightweight"}]},
				{"stage_id": "s2", "kind": "test", "depends_on": ["s1"], "gate_policy": "all_units_passed", "units": [{"unit_id": "u2", "execution_class": "lightweight"}]}
			]
		}`)
		scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
		})
		scheduleReceive(t, e.acks)

		s1Disp := scheduleReceive(t, e.dispatches)
		_ = node.SendHeartbeat(&simulsysv1.CreditAndHeartbeat{
			AvailableCredits: &simulsysv1.PoolCredits{},
			ActiveLeaseIds:   []string{s1Disp.req.GetLeaseId()},
		})
		scheduleReport(t, s1Disp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: s1Disp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: s1Disp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`{"ok":true}`),
		})
		scheduleReceive(t, e.acks)

		// Remove the unstarted s2/u2 row to simulate a half-materialized DAG state before restart:
		// Restore MUST inspect evaluation_plans + completed s1/u1 and rebuild s2/u2 readiness!
		evalUUID := uuid.MustParse(evalID)
		if _, err := e.h.Panel.Pool().Exec(context.Background(),
			`DELETE FROM work_units WHERE evaluation_id = $1 AND stage_id = 's2'`, evalUUID); err != nil {
			t.Fatalf("delete s2 work_unit: %v", err)
		}

		e.h.RestartPanel(t, func(cfg *config.PanelConfig) { cfg.SkipAutoMigrate = true })
		e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)
		node.Reconnect(t, nil)

		s2Disp := scheduleReceive(t, e.dispatches)
		if s2Disp.req.GetStageId() != "s2" || s2Disp.req.GetUnitId() != "u2" {
			t.Fatalf("expected Restore to rebuild ready stage s2/u2, got %s/%s", s2Disp.req.GetStageId(), s2Disp.req.GetUnitId())
		}
		_ = node.SendHeartbeat(&simulsysv1.CreditAndHeartbeat{
			AvailableCredits: &simulsysv1.PoolCredits{},
			ActiveLeaseIds:   []string{s2Disp.req.GetLeaseId()},
		})
		scheduleReport(t, s2Disp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: s2Disp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: s2Disp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted"}]}`),
		})
		scheduleReceive(t, e.acks)

		// Also verify Restore rebuilds missing implicit Aggregate when all planned stages are settled.
		if _, err := e.h.Panel.Pool().Exec(context.Background(),
			`DELETE FROM work_units WHERE evaluation_id = $1 AND kind = 'aggregate'`, evalUUID); err != nil {
			t.Fatalf("delete aggregate work_unit: %v", err)
		}

		e.h.RestartPanel(t, func(cfg *config.PanelConfig) { cfg.SkipAutoMigrate = true })
		e.admin = e.h.Login(t, e.h.AdminUsername, e.h.AdminPassword)
		node.Reconnect(t, nil)

		aggDisp := scheduleReceive(t, e.dispatches)
		if aggDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE {
			t.Fatalf("expected Restore to rebuild implicit AGGREGATE, got %v", aggDisp.req.GetKind())
		}
		scheduleReport(t, aggDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: aggDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: aggDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded:      true,
			CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			GradeReportJson: []byte(`{
				"verdict": "Accepted",
				"normalized_score": 1.0,
				"stages": [
					{"stage_id": "s1", "kind": "compile", "verdict": "Accepted"},
					{"stage_id": "s2", "kind": "test", "verdict": "Accepted", "case_runs": [{"case_id": "c1", "verdict": "Accepted"}]}
				]
			}`),
		})
		scheduleReceive(t, e.acks)

		ev := scheduleEvaluation(t, e.admin, evalID)
		if ev["status"] != "Completed" || ev["verdict"] != "Accepted" {
			t.Fatalf("expected Completed/Accepted, got %+v", ev)
		}
	})
}

func TestPanel_StagedDAG_LiveProgress_InMemoryVisibilityAndCleanup(t *testing.T) {
	e := newStagedFaultEnv(t)
	node := e.addNode(t, "progress-node", nil, &simulsysv1.PoolCapacity{LightweightSlots: 8, IsolatedSingleSlots: 4, IsolatedSingleMemoryMb: 2048})
	probID, revID := e.publishProblem(t, "Live Progress Visibility")

	imported := scheduleJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "lp_student", "email": "lp_student@simulsys.local", "display_name": "LP Student", "password": "StudentPass123!", "global_role": "student"},
			{"username": "lp_grader", "email": "lp_grader@simulsys.local", "display_name": "LP Grader", "password": "GraderPass123!", "global_role": "student"},
		},
	}), http.StatusCreated)
	userIDs := map[string]string{}
	for _, raw := range imported["users"].([]any) {
		u := raw.(map[string]any)
		userIDs[u["username"].(string)] = u["id"].(string)
	}
	student := e.h.Login(t, "lp_student", "StudentPass123!")
	grader := e.h.Login(t, "lp_grader", "GraderPass123!")

	now := e.h.Clock.Now().UTC()
	assResp := scheduleJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{
		"title":               "Live Progress Exam",
		"access_mode":         "public",
		"starts_at":           now.Add(-time.Minute).Format(time.RFC3339),
		"ends_at":             now.Add(2 * time.Hour).Format(time.RFC3339),
		"duration_seconds":    3600,
		"scoring_aggregation": "best_score",
		"late_policy":         "reject",
		"during_assessment":   "none",
		"after_assessment":    "full_feedback",
	}), http.StatusCreated)
	assID := assResp["assessment"].(map[string]any)["id"].(string)
	scheduleJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assID+"/members", map[string]any{
		"user_id": userIDs["lp_grader"],
		"role":    "grader",
	}), http.StatusCreated)

	mountItem := func(ordinal int, during string) string {
		body := map[string]any{
			"problem_id":          probID,
			"problem_revision_id": revID,
			"max_points":          100,
			"ordinal":             ordinal,
		}
		if during != "" {
			body["policy_overrides"] = map[string]any{"during_assessment": during}
		}
		resp := scheduleJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assID+"/items", body), http.StatusCreated)
		return resp["item"].(map[string]any)["id"].(string)
	}
	itemNone := mountItem(1, "")
	itemCases := mountItem(2, "case_summary")
	itemFull := mountItem(3, "full_feedback")

	scheduleJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assID+"/attempts", nil), http.StatusCreated)

	submitItem := func(itemID string) (evalID string, execDisp routedFaultDispatch) {
		subResp := scheduleJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assID+"/items/"+itemID+"/submissions", map[string]any{
			"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"code": "ok"}},
		}), http.StatusCreated)
		evalID = subResp["evaluation"].(map[string]any)["id"].(string)
		planDisp := scheduleReceive(t, e.dispatches)
		scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
			LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
			Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			ExecutionPlanJson: []byte(`{"stages":[{"stage_id":"run","kind":"test","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`),
		})
		scheduleReceive(t, e.acks)
		execDisp = scheduleReceive(t, e.dispatches)
		return evalID, execDisp
	}

	// 1. Visibility = "none" + ProgressCoalescer (200ms + 64KB cap) + zero DB writes + cleanup on Completed.
	evalNone, dispNone := submitItem(itemNone)
	var evalUpdatedBefore, wuUpdatedBefore time.Time
	evalNoneUUID := uuid.MustParse(evalNone)
	if err := e.h.Panel.Pool().QueryRow(context.Background(), `SELECT updated_at FROM evaluations WHERE id = $1`, evalNoneUUID).Scan(&evalUpdatedBefore); err != nil {
		t.Fatalf("query eval updated_at: %v", err)
	}
	if err := e.h.Panel.Pool().QueryRow(context.Background(), `SELECT updated_at FROM work_units WHERE id = $1`, uuid.MustParse(dispNone.req.GetWorkUnitId())).Scan(&wuUpdatedBefore); err != nil {
		t.Fatalf("query work_unit updated_at: %v", err)
	}

	coalescer := runner.NewProgressCoalescer(dispNone.req.GetLeaseId(), e.h.Clock, func(p *simulsysv1.WorkUnitProgress) {
		_ = node.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Progress{Progress: p}})
	})
	coalescer.Record(1, 5, []byte("case 1 ok\n"))
	e.h.Clock.Advance(50 * time.Millisecond)
	coalescer.Record(2, 5, []byte("case 2 ok\n"))
	e.h.Clock.Advance(200 * time.Millisecond)
	// Also push >64KB to verify 64KB cumulative cap end-to-end.
	coalescer.Record(3, 5, bytes.Repeat([]byte("X"), 70*1024))
	coalescer.Close()

	// Wait for Panel to ingest coalesced WorkUnitProgress into memory.
	waitEventually(t, 2*time.Second, func() bool {
		ev := scheduleEvaluation(t, e.admin, evalNone)
		lp, _ := ev["live_progress"].(map[string]any)
		return lp != nil && lp["completed_cases"] == float64(3)
	})

	// Verify ADR-0009 zero DB writes on WorkUnitProgress!
	var evalUpdatedAfter, wuUpdatedAfter time.Time
	_ = e.h.Panel.Pool().QueryRow(context.Background(), `SELECT updated_at FROM evaluations WHERE id = $1`, evalNoneUUID).Scan(&evalUpdatedAfter)
	_ = e.h.Panel.Pool().QueryRow(context.Background(), `SELECT updated_at FROM work_units WHERE id = $1`, uuid.MustParse(dispNone.req.GetWorkUnitId())).Scan(&wuUpdatedAfter)
	if !evalUpdatedAfter.Equal(evalUpdatedBefore) || !wuUpdatedAfter.Equal(wuUpdatedBefore) {
		t.Fatalf("WorkUnitProgress must perform ZERO DB writes: eval=%v->%v wu=%v->%v", evalUpdatedBefore, evalUpdatedAfter, wuUpdatedBefore, wuUpdatedAfter)
	}

	// Admin and Grader see full stage/unit progress + rolling log_tail (capped at 64KB).
	for _, actor := range []*testkit.CookieClient{e.admin, grader} {
		ev := scheduleEvaluation(t, actor, evalNone)
		lp, ok := ev["live_progress"].(map[string]any)
		if !ok || lp == nil {
			t.Fatalf("expected staff/grader to see live_progress, got %+v", ev)
		}
		if lp["completed_cases"] != float64(3) || lp["total_cases"] != float64(5) {
			t.Fatalf("unexpected aggregate live_progress: %+v", lp)
		}
		stages := lp["stages"].([]any)
		st0 := stages[0].(map[string]any)
		if st0["stage_id"] != "run" {
			t.Fatalf("unexpected stage in live_progress: %+v", st0)
		}
		u0 := st0["units"].([]any)[0].(map[string]any)
		logTail, _ := u0["log_tail"].(string)
		if !strings.HasPrefix(logTail, "case 1 ok\ncase 2 ok\n") {
			t.Fatalf("expected log_tail prefix, got len=%d prefix=%q", len(logTail), logTail[:min(40, len(logTail))])
		}
		if len(logTail) > runner.MaxWorkUnitLogBytes {
			t.Fatalf("log_tail exceeded 64KB cap: %d", len(logTail))
		}
	}

	// Student with visibility="none" MUST NOT see live_progress!
	stuNoneView := scheduleEvaluation(t, student, evalNone)
	if stuNoneView["live_progress"] != nil {
		t.Fatalf("expected live_progress hidden for visibility=none student, got %+v", stuNoneView["live_progress"])
	}

	// Stale-lease progress must be fenced with STALE_LEASE and ignored.
	_ = node.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Progress{
			Progress: &simulsysv1.WorkUnitProgress{LeaseId: uuid.NewString(), SeqNo: 1, CompletedCases: 99, TotalCases: 99, LogChunk: []byte("stale")},
		},
	})
	staleAck := scheduleReceive(t, e.acks)
	if staleAck.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE {
		t.Fatalf("expected STALE_LEASE for stale progress, got %+v", staleAck)
	}
	_ = scheduleReceive(t, e.cancels)

	// Finish evalNone -> live_progress must be cleaned up automatically on Completed!
	scheduleReport(t, dispNone.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: dispNone.req.GetLeaseId(), SeqNo: 1, WorkUnitId: dispNone.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, UnitResultJson: []byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted"}]}`),
	})
	scheduleReceive(t, e.acks)
	aggNone := scheduleReceive(t, e.dispatches)
	scheduleReport(t, aggNone.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: aggNone.req.GetLeaseId(), SeqNo: 1, WorkUnitId: aggNone.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: []byte(`{"verdict":"Accepted","normalized_score":1,"stages":[{"stage_id":"run","verdict":"Accepted","case_runs":[{"case_id":"c1","verdict":"Accepted"}]}]}`),
	})
	scheduleReceive(t, e.acks)
	if doneEv := scheduleEvaluation(t, e.admin, evalNone); doneEv["live_progress"] != nil {
		t.Fatalf("expected live_progress cleaned up after Completed, got %+v", doneEv["live_progress"])
	}
	if e.h.Panel.Scheduler().LiveProgress(evalNoneUUID) != nil {
		t.Fatal("expected in-memory LiveProgress entry removed after Completed")
	}

	// 2. Visibility = "case_summary" -> Student sees stage counters only (no units/log_tail); cleanup on Cancel.
	evalCases, dispCases := submitItem(itemCases)
	_ = node.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Progress{
			Progress: &simulsysv1.WorkUnitProgress{LeaseId: dispCases.req.GetLeaseId(), SeqNo: 1, CompletedCases: 4, TotalCases: 10, LogChunk: []byte("hidden case 4 trace\n")},
		},
	})
	waitEventually(t, 2*time.Second, func() bool {
		return e.h.Panel.Scheduler().LiveProgress(uuid.MustParse(evalCases)) != nil
	})
	stuCasesLP := scheduleEvaluation(t, student, evalCases)["live_progress"].(map[string]any)
	if stuCasesLP["completed_cases"] != float64(4) || stuCasesLP["total_cases"] != float64(10) {
		t.Fatalf("unexpected case_summary student live_progress: %+v", stuCasesLP)
	}
	stuCasesStage := stuCasesLP["stages"].([]any)[0].(map[string]any)
	if stuCasesStage["units"] != nil {
		t.Fatalf("case_summary student must not see unit/log_tail details, got %+v", stuCasesStage)
	}
	scheduleJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+evalCases+"/cancel", nil), http.StatusOK)
	_ = scheduleReceive(t, e.cancels)
	if e.h.Panel.Scheduler().LiveProgress(uuid.MustParse(evalCases)) != nil {
		t.Fatal("expected in-memory LiveProgress entry removed after Cancel")
	}

	// 3. Visibility = "full_feedback" -> Student sees stage & unit counters (no raw log_tail); Grader sees log_tail; cleanup on Failed.
	evalFull, dispFull := submitItem(itemFull)
	_ = node.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Progress{
			Progress: &simulsysv1.WorkUnitProgress{LeaseId: dispFull.req.GetLeaseId(), SeqNo: 1, CompletedCases: 2, TotalCases: 8, LogChunk: []byte("grader log line\n")},
		},
	})
	waitEventually(t, 2*time.Second, func() bool {
		return e.h.Panel.Scheduler().LiveProgress(uuid.MustParse(evalFull)) != nil
	})
	stuFullLP := scheduleEvaluation(t, student, evalFull)["live_progress"].(map[string]any)
	stuFullUnit := stuFullLP["stages"].([]any)[0].(map[string]any)["units"].([]any)[0].(map[string]any)
	if stuFullUnit["completed_cases"] != float64(2) || stuFullUnit["log_tail"] != nil {
		t.Fatalf("full_feedback student should see unit counters without raw log_tail, got %+v", stuFullUnit)
	}
	graderFullUnit := scheduleEvaluation(t, grader, evalFull)["live_progress"].(map[string]any)["stages"].([]any)[0].(map[string]any)["units"].([]any)[0].(map[string]any)
	if graderFullUnit["log_tail"] != "grader log line\n" {
		t.Fatalf("grader should see log_tail, got %+v", graderFullUnit)
	}
	scheduleReport(t, dispFull.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: dispFull.req.GetLeaseId(), SeqNo: 1, WorkUnitId: dispFull.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: false, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		Error: &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID, Message: "bad config"},
	})
	scheduleReceive(t, e.acks)
	if e.h.Panel.Scheduler().LiveProgress(uuid.MustParse(evalFull)) != nil {
		t.Fatal("expected in-memory LiveProgress entry removed after Failed")
	}
}

type twoNodeStagedPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	ffExec       atomic.Int32
	slowCanceled atomic.Int32
	forbiddenHit atomic.Bool
}

func (p *twoNodeStagedPlugin) PluginID() string           { return probeStagedPluginID }
func (p *twoNodeStagedPlugin) Version() string            { return "1.0.0" }
func (p *twoNodeStagedPlugin) PluginAPIVersion() string   { return "v1" }
func (p *twoNodeStagedPlugin) ExecutionMode() string      { return "staged_dag" }
func (p *twoNodeStagedPlugin) BaseCapabilities() []string { return []string{"plugin:" + probeStagedPluginID + "@^1.0"} }

func (p *twoNodeStagedPlugin) ValidateProblem(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}

func (p *twoNodeStagedPlugin) Plan(_ context.Context, req *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	var ans struct {
		Content struct {
			Code string `json:"code"`
		} `json:"content"`
	}
	_ = json.Unmarshal(req.GetAnswerPayloadJson(), &ans)

	var plan stageddag.ExecutionPlan
	switch ans.Content.Code {
	case "compile_fail":
		plan = stageddag.ExecutionPlan{
			Stages: []stageddag.StageSpec{
				{
					StageID: "build",
					Kind:    "compile",
					Units:   []stageddag.StageUnitSpec{{UnitID: "compile", ExecutionClass: stageddag.ExecutionClassLightweight}},
				},
				{
					StageID:    "run",
					Kind:       "test",
					DependsOn:  []string{"build"},
					GatePolicy: stageddag.GatePolicyAllUnitsPassed,
					Units: []stageddag.StageUnitSpec{
						{UnitID: "r1", ExecutionClass: stageddag.ExecutionClassIsolatedSingle, ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 5000}},
						{UnitID: "r2", ExecutionClass: stageddag.ExecutionClassIsolatedSingle, ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 5000}},
					},
				},
			},
		}
	case "fail_fast_abort":
		plan = stageddag.ExecutionPlan{
			Stages: []stageddag.StageSpec{
				{
					StageID: "subtask1",
					Kind:    "test",
					Units: []stageddag.StageUnitSpec{
						{UnitID: "u1", ExecutionClass: stageddag.ExecutionClassIsolatedSingle, FailFastGroup: "sg1", ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 10000}},
						{UnitID: "u2", ExecutionClass: stageddag.ExecutionClassIsolatedSingle, FailFastGroup: "sg1", ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 10000}},
						{UnitID: "u3", ExecutionClass: stageddag.ExecutionClassIsolatedSingle, FailFastGroup: "sg1", ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 10000}},
					},
				},
				{
					StageID:    "subtask2",
					Kind:       "test",
					DependsOn:  []string{"subtask1"},
					GatePolicy: stageddag.GatePolicyAllUnitsPassed,
					Units:      []stageddag.StageUnitSpec{{UnitID: "u_dep", ExecutionClass: stageddag.ExecutionClassIsolatedSingle, ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 5000}}},
				},
			},
		}
	default:
		plan = stageddag.ExecutionPlan{
			Stages: []stageddag.StageSpec{
				{
					StageID: "build",
					Kind:    "compile",
					Units:   []stageddag.StageUnitSpec{{UnitID: "compile", ExecutionClass: stageddag.ExecutionClassLightweight}},
				},
				{
					StageID:    "run",
					Kind:       "test",
					DependsOn:  []string{"build"},
					GatePolicy: stageddag.GatePolicyAllUnitsPassed,
					Units: []stageddag.StageUnitSpec{
						{UnitID: "r1", ExecutionClass: stageddag.ExecutionClassIsolatedSingle, ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 5000}},
					},
				},
			},
		}
	}
	raw, _ := json.Marshal(plan)
	return &simulsysv1.PlanResponse{ExecutionPlanJson: raw}, nil
}

func (p *twoNodeStagedPlugin) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	var ans struct {
		Content struct {
			Code string `json:"code"`
		} `json:"content"`
	}
	_ = json.Unmarshal(req.GetAnswerPayloadJson(), &ans)

	switch ans.Content.Code {
	case "compile_fail":
		if req.GetStageId() == "build" {
			return &simulsysv1.ExecuteUnitResponse{
				UnitOutcome:    simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
				UnitResultJson: []byte(`{"compile_error":"expected ';' before '}'"}`),
			}, nil
		}
		p.forbiddenHit.Store(true)
		return &simulsysv1.ExecuteUnitResponse{UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED}, nil

	case "fail_fast_abort":
		if req.GetStageId() != "subtask1" {
			p.forbiddenHit.Store(true)
			return &simulsysv1.ExecuteUnitResponse{UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED}, nil
		}
		// Whichever of the 2 concurrently dispatched units starts first (odd) blocks on ctx.Done()
		// on Node A; the 2nd unit (even) on Node B immediately returns FAILED to trigger cross-node
		// fail_fast_group CancelWorkUnit, while the 3rd Queued unit is Skipped without ever executing.
		if p.ffExec.Add(1)%2 == 1 {
			<-ctx.Done()
			p.slowCanceled.Add(1)
			return nil, ctx.Err()
		}
		return &simulsysv1.ExecuteUnitResponse{
			UnitOutcome:    simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
			UnitResultJson: []byte(`{"case_runs":[{"case_id":"c1","verdict":"WrongAnswer"}]}`),
		}, nil

	default:
		if req.GetStageId() == "build" {
			return &simulsysv1.ExecuteUnitResponse{
				UnitOutcome:    simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
				UnitResultJson: []byte(`{"compiled":true}`),
			}, nil
		}
		return &simulsysv1.ExecuteUnitResponse{
			UnitOutcome:    simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson: []byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted","visibility":"public"}]}`),
		}, nil
	}
}

func (p *twoNodeStagedPlugin) Aggregate(_ context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	var stageResults stageddag.StageResultsPayload
	if err := json.Unmarshal(req.GetStageResultsJson(), &stageResults); err != nil {
		return nil, err
	}
	byStage := make(map[string]stageddag.StageResultSummary, len(stageResults.Stages))
	for _, st := range stageResults.Stages {
		byStage[st.StageID] = st
	}

	var rep gradereport.GradeReport
	if build, ok := byStage["build"]; ok && len(build.Units) > 0 && build.Units[0].Outcome == "FAILED" {
		v := gradereport.VerdictCompileError
		zero := 0.0
		rep = gradereport.GradeReport{
			Verdict:         &v,
			NormalizedScore: &zero,
			Summary:         "compilation failed",
			Stages: []gradereport.StageReport{
				{StageID: "build", Kind: "compile", Verdict: gradereport.VerdictCompileError},
				{StageID: "run", Kind: "test", Verdict: gradereport.VerdictSkipped},
			},
		}
	} else if st1, ok := byStage["subtask1"]; ok {
		v := gradereport.VerdictWrongAnswer
		zero := 0.0
		var cases []gradereport.CaseRunReport
		for _, u := range st1.Units {
			crs, _ := stageddag.ExtractUnitCaseRuns(u.UnitResult)
			cases = append(cases, crs...)
		}
		rep = gradereport.GradeReport{
			Verdict:         &v,
			NormalizedScore: &zero,
			Summary:         "fail_fast subtask1 stopped early",
			Stages: []gradereport.StageReport{
				{StageID: "subtask1", Kind: "test", Verdict: gradereport.VerdictWrongAnswer, CaseRuns: cases},
				{StageID: "subtask2", Kind: "test", Verdict: gradereport.VerdictSkipped},
			},
		}
	} else {
		v := gradereport.VerdictAccepted
		one := 1.0
		rep = gradereport.GradeReport{
			Verdict:         &v,
			NormalizedScore: &one,
			Summary:         "all passed",
			Stages: []gradereport.StageReport{
				{StageID: "build", Kind: "compile", Verdict: gradereport.VerdictAccepted},
				{StageID: "run", Kind: "test", Verdict: gradereport.VerdictAccepted, CaseRuns: []gradereport.CaseRunReport{{CaseID: "c1", Verdict: gradereport.VerdictAccepted, Visibility: "public"}}},
			},
		}
	}
	raw, _ := json.Marshal(rep)
	return &simulsysv1.AggregateResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: raw,
	}, nil
}

func TestPanel_StagedDAG_TwoRealNodes_FailFastCompileErrorAndRejudgeReviewedProtection(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": probeStagedManifest("1.0.0"),
		"enabled":  true,
	}), http.StatusCreated)

	sharedPlugin := &twoNodeStagedPlugin{}
	startRealNode := func(name string) {
		reg := pluginhost.NewRegistry([]string{probeStagedPluginID})
		reg.RegisterAvailable(sharedPlugin)
		h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
			cfg.NodeName = name
			cfg.EnabledPlugins = []string{probeStagedPluginID}
			cfg.PoolCapacity = pool.Capacity{
				LightweightSlots:       4,
				IsolatedSingleSlots:    1,
				IsolatedSingleMemoryMB: 512,
			}
		}, nodeapp.WithPluginRegistry(reg))
	}
	startRealNode("real-dag-node-1")
	startRealNode("real-dag-node-2")

	probResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Two-Node Staged DAG E2E",
		"visibility":     "public",
		"plugin_id":      probeStagedPluginID,
		"plugin_version": "1.0.0",
		"draft_config":   map[string]any{"expected": "ok"},
	}), http.StatusCreated)
	probID := probResp["problem"].(map[string]any)["id"].(string)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated)

	submit := func(code string) (subID, evalID string) {
		resp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
			"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"code": code}},
		}), http.StatusCreated)
		return resp["submission"].(map[string]any)["id"].(string), resp["evaluation"].(map[string]any)["id"].(string)
	}

	// 1. Compile failure cascades Skipped onto "run" stage and emits CompileError via implicit Aggregate.
	_, ceEvalID := submit("compile_fail")
	ceView := waitEvaluationTerminal(t, admin, ceEvalID)
	if ceView["status"] != "Completed" || ceView["verdict"] != "CompileError" {
		t.Fatalf("expected Completed/CompileError on build failure, got %+v", ceView)
	}
	if sharedPlugin.forbiddenHit.Load() {
		t.Fatal("skipped downstream run stage must never execute on any Judge Node")
	}

	// 2. Cross-node fail_fast_group early stop across 2 real Judge Nodes:
	// u_slow_peer blocks on Node A while u_fast_fail fails on Node B -> real CancelWorkUnit aborts u_slow_peer,
	// u_queued_tail and subtask2/u_dep are Skipped, and implicit Aggregate settles cleanly as WrongAnswer!
	_, ffEvalID := submit("fail_fast_abort")
	ffView := waitEvaluationTerminal(t, admin, ffEvalID)
	if ffView["status"] != "Completed" || ffView["verdict"] != "WrongAnswer" {
		t.Fatalf("expected Completed/WrongAnswer after real 2-node fail_fast_group early stop, got %+v", ffView)
	}
	waitEventually(t, 2*time.Second, func() bool {
		return sharedPlugin.slowCanceled.Load() >= 1
	})
	if gotExec := sharedPlugin.ffExec.Load(); gotExec != 2 {
		t.Fatalf("expected exactly 2 subtask1 units executed (3rd queued unit skipped), got %d", gotExec)
	}
	if sharedPlugin.forbiddenHit.Load() {
		t.Fatal("dependent subtask2 must never execute")
	}

	// 3. Single & Batch Rejudge on staged_dag: active_evaluation_id switch & reviewed protection!
	subUnrev, evalUnrev1 := submit("ok")
	subRev, evalRev1 := submit("ok")
	if v := waitEvaluationTerminal(t, admin, evalUnrev1); v["status"] != "Completed" || v["verdict"] != "Accepted" {
		t.Fatalf("unexpected evalUnrev1: %+v", v)
	}
	if v := waitEvaluationTerminal(t, admin, evalRev1); v["status"] != "Completed" || v["verdict"] != "Accepted" {
		t.Fatalf("unexpected evalRev1: %+v", v)
	}

	// Add a Review Record to subRev's active evaluation so it is protected from non-forced Rejudge.
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+evalRev1+"/reviews", map[string]any{
		"kind":             "score_override",
		"normalized_score": 0.8,
		"comment":          "manual review protection test",
	}), http.StatusCreated)

	// Single Rejudge WITHOUT force_override_reviewed must return 409 Conflict!
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/submissions/"+subRev+"/rejudge", map[string]any{
		"reason": "should be blocked by review protection",
	}), http.StatusConflict)

	// Batch Rejudge WITHOUT force_override_reviewed skips reviewed submission and rejudges unreviewed ones.
	batchResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/rejudge-batches", map[string]any{
		"problem_id": probID,
		"reason":     "batch staged_dag reviewed protection check",
	}), http.StatusAccepted)
	batchID := batchResp["batch"].(map[string]any)["id"].(string)
	var batchDone map[string]any
	waitEventually(t, 5*time.Second, func() bool {
		h.Clock.Advance(300 * time.Millisecond)
		b := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/rejudge-batches/"+batchID, nil), http.StatusOK)["batch"].(map[string]any)
		if b["status"] == "Completed" {
			batchDone = b
			return true
		}
		return false
	})
	// 4 total submissions on probID: ce, ff, subUnrev (3 unreviewed) + subRev (1 reviewed skipped).
	if batchDone["evaluations_created"] != float64(3) || batchDone["reviewed_skipped"] != float64(1) {
		t.Fatalf("expected evaluations_created=3 reviewed_skipped=1, got %+v", batchDone)
	}

	// Verify subUnrev switched active_evaluation_id to its new eval_seq=2 once completed.
	unrevHistory := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+subUnrev+"/evaluations", nil), http.StatusOK)["evaluations"].([]any)
	if len(unrevHistory) != 2 {
		t.Fatalf("expected 2 evaluations on unreviewed submission, got %d", len(unrevHistory))
	}
	evalUnrev2 := unrevHistory[0].(map[string]any)["id"].(string)
	if v := waitEvaluationTerminal(t, admin, evalUnrev2); v["status"] != "Completed" || v["verdict"] != "Accepted" {
		t.Fatalf("unexpected evalUnrev2: %+v", v)
	}
	subUnrevView := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+subUnrev, nil), http.StatusOK)["submission"].(map[string]any)
	if subUnrevView["active_evaluation_id"] != evalUnrev2 {
		t.Fatalf("expected subUnrev active_evaluation_id switched to %s, got %v", evalUnrev2, subUnrevView["active_evaluation_id"])
	}

	// Verify subRev STILL points to evalRev1 after non-forced batch rejudge.
	subRevView := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+subRev, nil), http.StatusOK)["submission"].(map[string]any)
	if subRevView["active_evaluation_id"] != evalRev1 || subRevView["has_review_record"] != true {
		t.Fatalf("expected subRev protected at %s with has_review_record=true, got %+v", evalRev1, subRevView)
	}

	// Single Rejudge WITH force_override_reviewed=true + reason succeeds and switches active_evaluation_id to eval_seq=2!
	forcedResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/submissions/"+subRev+"/rejudge", map[string]any{
		"force_override_reviewed": true,
		"reason":                  "authorized override after testcase fix",
	}), http.StatusAccepted)
	evalRev2 := forcedResp["evaluation"].(map[string]any)["id"].(string)
	if v := waitEvaluationTerminal(t, admin, evalRev2); v["status"] != "Completed" || v["verdict"] != "Accepted" || v["eval_seq"] != float64(2) {
		t.Fatalf("unexpected forced evalRev2: %+v", v)
	}
	subRevAfter := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+subRev, nil), http.StatusOK)["submission"].(map[string]any)
	if subRevAfter["active_evaluation_id"] != evalRev2 {
		t.Fatalf("expected forced rejudge to switch active_evaluation_id to %s, got %v", evalRev2, subRevAfter["active_evaluation_id"])
	}
}
