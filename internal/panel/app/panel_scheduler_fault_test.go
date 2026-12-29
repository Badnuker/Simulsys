package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

const evalRoute = "/api/v1/evaluations/"

type scheduleFixture struct {
	h          *testkit.PanelHarness
	admin      *testkit.CookieClient
	dispatches chan *simulsysv1.DispatchWorkUnit
	acks       chan *simulsysv1.WorkUnitAck
	cancels    chan *simulsysv1.CancelWorkUnit
	dropAcks   atomic.Bool
}

func newScheduleFixture(t *testing.T, opts ...testkit.HarnessOption) *scheduleFixture {
	t.Helper()
	h := testkit.NewPanelHarness(t, opts...)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)
	return scheduleFixtureFor(h, admin)
}

func scheduleFixtureFor(h *testkit.PanelHarness, admin *testkit.CookieClient) *scheduleFixture {
	return &scheduleFixture{h: h, admin: admin, dispatches: make(chan *simulsysv1.DispatchWorkUnit, 16), acks: make(chan *simulsysv1.WorkUnitAck, 16), cancels: make(chan *simulsysv1.CancelWorkUnit, 16)}
}

func (f *scheduleFixture) node(t *testing.T, name string) *testkit.FaultInjectingNode {
	t.Helper()
	return f.h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:      name,
		Capabilities:  []string{"plugin:builtin.objective@^1.0"},
		Plugins:       []*simulsysv1.PluginInfo{{PluginId: "builtin.objective", Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "single_shot", CircuitState: "closed"}},
		TotalCapacity: &simulsysv1.PoolCapacity{LightweightSlots: 1},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) { f.dispatches <- req },
		OnWorkUnitAck: func(ack *simulsysv1.WorkUnitAck) {
			if !f.dropAcks.Load() {
				f.acks <- ack
			}
		},
		OnCancelWork: func(cancel *simulsysv1.CancelWorkUnit) { f.cancels <- cancel },
	})
}

func scheduleJSON(t *testing.T, resp *http.Response, expected int) map[string]any {
	t.Helper()
	defer resp.Body.Close()
	var result map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		t.Fatalf("decode response (status %d): %v", resp.StatusCode, err)
	}
	if resp.StatusCode != expected {
		t.Fatalf("HTTP %d, want %d: %v", resp.StatusCode, expected, result)
	}
	return result
}

func (f *scheduleFixture) publish(t *testing.T, author *testkit.CookieClient) string {
	t.Helper()
	created := scheduleJSON(t, author.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Fault injection quiz", "statement_md": "What is 2 + 2?", "visibility": "public",
		"plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": validObjectiveDraftConfig("4"),
	}), http.StatusCreated)
	id := created["problem"].(map[string]any)["id"].(string)
	scheduleJSON(t, author.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/publish", nil), http.StatusCreated)
	return id
}

func scheduleSubmit(t *testing.T, actor *testkit.CookieClient, problem string) (evaluation, submission string) {
	t.Helper()
	created := scheduleJSON(t, actor.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problem+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"selected_option_id": "4"}},
	}), http.StatusCreated)
	return created["evaluation"].(map[string]any)["id"].(string), created["submission"].(map[string]any)["id"].(string)
}

func scheduleReceive[T any](t *testing.T, messages <-chan T) T {
	t.Helper()
	select {
	case msg := <-messages:
		return msg
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for control message")
	}
	panic("unreachable")
}

func scheduleReport(t *testing.T, node *testkit.FaultInjectingNode, message *simulsysv1.WorkUnitCompleted) {
	t.Helper()
	if err := node.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Completed{Completed: message}}); err != nil {
		t.Fatal(err)
	}
}

func scheduleCompleted(req *simulsysv1.DispatchWorkUnit) *simulsysv1.WorkUnitCompleted {
	return &simulsysv1.WorkUnitCompleted{
		LeaseId: req.GetLeaseId(), SeqNo: 1, WorkUnitId: req.GetWorkUnitId(), AttemptNo: req.GetAttemptNo(), Succeeded: true,
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: []byte(`{"verdict":"Accepted","normalized_score":1,"stages":[{"stage_id":"judge","case_runs":[{"case_id":"example","verdict":"Accepted","dispatch_attempt":99}]}]}`),
	}
}

func (f *scheduleFixture) expectAck(t *testing.T, lease string, status simulsysv1.AckStatus) {
	t.Helper()
	ack := scheduleReceive(t, f.acks)
	if ack.GetLeaseId() != lease || ack.GetStatus() != status {
		t.Fatalf("ACK = %v; want %s %v", ack, lease, status)
	}
}

func scheduleEvaluation(t *testing.T, actor *testkit.CookieClient, evaluation string) map[string]any {
	t.Helper()
	return scheduleJSON(t, actor.DoJSON(t, http.MethodGet, evalRoute+evaluation, nil), http.StatusOK)["evaluation"].(map[string]any)
}

func TestPanel_Scheduler_TransientRetryFencesOldResults(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "retry")
	problem := f.publish(t, f.admin)
	eval, _ := scheduleSubmit(t, f.admin, problem)
	first := scheduleReceive(t, f.dispatches)
	failure := scheduleCompleted(first)
	failure.Succeeded = false
	failure.Error = &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, Message: "temporary outage"}
	scheduleReport(t, node, failure)
	f.expectAck(t, first.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	if got := scheduleEvaluation(t, f.admin, eval)["status"]; got != "Running" {
		t.Fatalf("Evaluation after transient fault = %v", got)
	}

	second := scheduleReceive(t, f.dispatches)
	if second.GetEvaluationId() != eval || second.GetWorkUnitId() != first.GetWorkUnitId() || second.GetAttemptNo() != 2 || second.GetLeaseId() == first.GetLeaseId() {
		t.Fatalf("retry dispatch = %v", second)
	}
	// The committed retry-triggering report is safe to replay, but another report for the old lease is fenced.
	scheduleReport(t, node, failure)
	f.expectAck(t, first.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	late := proto.Clone(scheduleCompleted(first)).(*simulsysv1.WorkUnitCompleted)
	late.SeqNo = 2
	scheduleReport(t, node, late)
	f.expectAck(t, first.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	if cancel := scheduleReceive(t, f.cancels); cancel.GetLeaseId() != first.GetLeaseId() {
		t.Fatalf("stale cancel = %v", cancel)
	}

	scheduleReport(t, node, scheduleCompleted(second))
	f.expectAck(t, second.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	view := scheduleEvaluation(t, f.admin, eval)
	if view["status"] != "Completed" {
		t.Fatalf("final status = %v, diagnostic = %v", view["status"], view["diagnostic_summary"])
	}
	stage := view["report"].(map[string]any)["stages"].([]any)[0].(map[string]any)
	caseRun := stage["case_runs"].([]any)[0].(map[string]any)
	if caseRun["dispatch_attempt"] != float64(2) {
		t.Fatalf("case run = %v", caseRun)
	}
}

func scheduleHeartbeat(t *testing.T, node *testkit.FaultInjectingNode, slots int32, redline bool, active ...string) {
	t.Helper()
	if err := node.SendHeartbeat(&simulsysv1.CreditAndHeartbeat{
		AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: slots},
		ActiveLeaseIds:   active,
		Telemetry:        &simulsysv1.NodeTelemetry{DiskRedline: redline, SidecarHealthy: true},
	}); err != nil {
		t.Fatal(err)
	}
}

func scheduleNodeView(t *testing.T, admin *testkit.CookieClient, node *testkit.FaultInjectingNode) map[string]any {
	t.Helper()
	list := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/admin/nodes", nil), http.StatusOK)
	for _, item := range list["nodes"].([]any) {
		view := item.(map[string]any)
		if view["id"] == node.NodeID().String() {
			return view
		}
	}
	t.Fatalf("missing enrolled Judge Node %s", node.NodeID())
	return nil
}

func (f *scheduleFixture) heartbeat(t *testing.T, node *testkit.FaultInjectingNode, slots int32, redline bool, active ...string) {
	t.Helper()
	before := scheduleNodeView(t, f.admin, node)["heartbeat_count"].(float64)
	scheduleHeartbeat(t, node, slots, redline, active...)
	waitEventually(t, 2*time.Second, func() bool {
		return scheduleNodeView(t, f.admin, node)["heartbeat_count"].(float64) > before
	})
}

func scheduleOps(t *testing.T, admin *testkit.CookieClient) map[string]any {
	t.Helper()
	return scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/admin/ops/status", nil), http.StatusOK)
}

func scheduleUnmatchable(t *testing.T, admin *testkit.CookieClient) float64 {
	t.Helper()
	return scheduleOps(t, admin)["red_flags"].(map[string]any)["unmatchable_work_units"].(float64)
}

func TestPanel_Scheduler_CreditAndRedlineCancel(t *testing.T) {
	f := newScheduleFixture(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.UnmatchableWaitTimeout = 2 * time.Minute
	}))
	node := f.node(t, "credit")
	problem := f.publish(t, f.admin)
	running, _ := scheduleSubmit(t, f.admin, problem)
	dispatch := scheduleReceive(t, f.dispatches)
	f.heartbeat(t, node, 0, false, dispatch.GetLeaseId())
	pending, _ := scheduleSubmit(t, f.admin, problem)
	for range 7 {
		f.h.Clock.Advance(20 * time.Second)
		f.heartbeat(t, node, 0, false, dispatch.GetLeaseId())
	}
	if n := scheduleUnmatchable(t, f.admin); n != 0 {
		t.Fatalf("full compatible node flagged %v unmatchable units", n)
	}
	if status := scheduleEvaluation(t, f.admin, pending)["status"]; status != "Pending" {
		t.Fatalf("full compatible node: %v", status)
	}

	f.heartbeat(t, node, 0, true, dispatch.GetLeaseId())
	scheduleJSON(t, f.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/"+node.NodeID().String()+"/drain", nil), http.StatusOK)
	canceled := scheduleJSON(t, f.admin.DoJSON(t, http.MethodPost, evalRoute+running+"/cancel", nil), http.StatusOK)["evaluation"].(map[string]any)
	if canceled["status"] != "Canceled" {
		t.Fatalf("cancel response: %v", canceled)
	}
	if cancel := scheduleReceive(t, f.cancels); cancel.GetLeaseId() != dispatch.GetLeaseId() {
		t.Fatalf("Cancel at zero Credit = %v", cancel)
	}
	scheduleReport(t, node, scheduleCompleted(dispatch))
	f.expectAck(t, dispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	waitEventually(t, 2*time.Second, func() bool {
		f.h.Clock.Advance(5 * time.Second)
		return scheduleUnmatchable(t, f.admin) == 1
	})
	if status := scheduleEvaluation(t, f.admin, pending)["status"]; status != "Pending" {
		t.Fatalf("red flag should precede failure: %v", status)
	}
	f.h.Clock.Advance(2 * time.Minute)
	waitEventually(t, 2*time.Second, func() bool {
		view := scheduleEvaluation(t, f.admin, pending)
		return view["status"] == "Failed" && view["verdict"] == "SystemError"
	})
}

func TestPanel_Scheduler_DisconnectAndLeaseExpiryExhaustSameEvaluation(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "lease-recovery")
	problem := f.publish(t, f.admin)
	eval, _ := scheduleSubmit(t, f.admin, problem)
	first := scheduleReceive(t, f.dispatches)
	node.DropStream()
	waitEventually(t, 2*time.Second, func() bool { return scheduleNodeView(t, f.admin, node)["online"] == false })
	node.Reconnect(t, func(hello *simulsysv1.NodeHello) { hello.InflightLeaseIds = []string{first.GetLeaseId()} })
	if !slices.Equal(node.Welcome().GetCancelLeaseIds(), []string{first.GetLeaseId()}) {
		t.Fatalf("no stale lease instruction on reconnect: %v", node.Welcome())
	}
	second := scheduleReceive(t, f.dispatches)
	if second.GetAttemptNo() != 2 || second.GetEvaluationId() != eval {
		t.Fatalf("disconnect retry = %v", second)
	}
	f.h.Clock.Advance(29 * time.Second)
	f.heartbeat(t, node, 0, false, second.GetLeaseId())
	f.h.Clock.Advance(29 * time.Second)
	f.heartbeat(t, node, 0, false, second.GetLeaseId())
	if status := scheduleEvaluation(t, f.admin, eval)["status"]; status != "Running" {
		t.Fatalf("lease did not survive in-memory renewals: %v", status)
	}
	f.h.Clock.Advance(31 * time.Second)
	if cancel := scheduleReceive(t, f.cancels); cancel.GetLeaseId() != second.GetLeaseId() {
		t.Fatalf("expired lease cancel = %v", cancel)
	}
	f.heartbeat(t, node, 1, false)
	third := scheduleReceive(t, f.dispatches)
	if third.GetAttemptNo() != 3 || third.GetEvaluationId() != eval {
		t.Fatalf("TTL retry = %v", third)
	}
	if err := node.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Progress{Progress: &simulsysv1.WorkUnitProgress{LeaseId: second.GetLeaseId(), SeqNo: 7}}}); err != nil {
		t.Fatal(err)
	}
	f.expectAck(t, second.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	if cancel := scheduleReceive(t, f.cancels); cancel.GetLeaseId() != second.GetLeaseId() {
		t.Fatalf("stale progress cancel = %v", cancel)
	}
	comp := scheduleCompleted(third)
	comp.Succeeded = false
	comp.Error = &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR}
	scheduleReport(t, node, comp)
	f.expectAck(t, third.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	view := scheduleEvaluation(t, f.admin, eval)
	if view["status"] != "Failed" || view["verdict"] != "SystemError" {
		t.Fatalf("retry exhaustion = %v", view)
	}
	attempts := view["diagnostic_summary"].(map[string]any)["attempts"].([]any)
	var categories []string
	for _, attempt := range attempts {
		categories = append(categories, attempt.(map[string]any)["error_category"].(string))
	}
	if !slices.Equal(categories, []string{"NODE_DISCONNECTED", "LEASE_EXPIRED", "TRANSIENT_INFRA_ERROR"}) {
		t.Fatalf("attempt timeline = %v", attempts)
	}
}

func TestPanel_Scheduler_RestartReconcilesLeasesAndLostACK(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "rejoin")
	problem := f.publish(t, f.admin)
	committed, _ := scheduleSubmit(t, f.admin, problem)
	cachedDispatch := scheduleReceive(t, f.dispatches)
	replay := scheduleCompleted(cachedDispatch)
	f.dropAcks.Store(true)
	scheduleReport(t, node, replay)
	waitEventually(t, 2*time.Second, func() bool { return scheduleEvaluation(t, f.admin, committed)["status"] == "Completed" })

	kept, _ := scheduleSubmit(t, f.admin, problem)
	keep := scheduleReceive(t, f.dispatches)
	f.heartbeat(t, node, 0, false, keep.GetLeaseId())
	missingNode := f.node(t, "does-not-rejoin")
	unclaimed, _ := scheduleSubmit(t, f.admin, problem)
	old := scheduleReceive(t, f.dispatches)
	f.h.RestartPanel(t)
	f.admin = f.h.Login(t, f.h.AdminUsername, f.h.AdminPassword)
	f.h.Clock.Advance(20 * time.Second)
	f.dropAcks.Store(false)
	node.Reconnect(t, func(hello *simulsysv1.NodeHello) {
		hello.InflightLeaseIds = []string{keep.GetLeaseId(), old.GetLeaseId()}
		hello.AvailableCredits = &simulsysv1.PoolCredits{}
	})
	welcome := node.Welcome()
	if !slices.Equal(welcome.GetKeepLeaseIds(), []string{keep.GetLeaseId()}) || !slices.Equal(welcome.GetCancelLeaseIds(), []string{old.GetLeaseId()}) {
		t.Fatalf("restart reconciliation = %v", welcome)
	}
	scheduleReport(t, node, replay)
	f.expectAck(t, cachedDispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	if got := scheduleEvaluation(t, f.admin, committed); got["status"] != "Completed" || got["effective_normalized_score"] != float64(1) {
		t.Fatalf("committed result changed on restart/replay: %v", got)
	}
	if got := scheduleEvaluation(t, f.admin, unclaimed)["status"]; got != "Running" {
		t.Fatalf("unclaimed Evaluation before grace: %v", got)
	}

	f.h.Clock.Advance(11 * time.Second)
	// The kept lease was renewed at Hello; finishing after the startup window still succeeds.
	scheduleReport(t, node, scheduleCompleted(keep))
	f.expectAck(t, keep.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	if got := scheduleEvaluation(t, f.admin, kept)["status"]; got != "Completed" {
		t.Fatalf("kept lease failed: %v", got)
	}
	f.heartbeat(t, node, 1, false)
	retry := scheduleReceive(t, f.dispatches)
	if retry.GetEvaluationId() != unclaimed || retry.GetAttemptNo() != 2 || retry.GetLeaseId() == old.GetLeaseId() {
		t.Fatalf("startup grace retry = %v", retry)
	}
	missingNode.Reconnect(t, func(hello *simulsysv1.NodeHello) { hello.InflightLeaseIds = []string{old.GetLeaseId()} })
	if !slices.Equal(missingNode.Welcome().GetCancelLeaseIds(), []string{old.GetLeaseId()}) {
		t.Fatalf("late Hello = %v", missingNode.Welcome())
	}
	scheduleReport(t, node, scheduleCompleted(retry))
	f.expectAck(t, retry.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
}

func TestPanel_Scheduler_RestartAcceptsUncommittedCompletionReplay(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "pending-ack-replay")
	problem := f.publish(t, f.admin)
	eval, _ := scheduleSubmit(t, f.admin, problem)
	dispatch := scheduleReceive(t, f.dispatches)

	// Panel restarts after DispatchWorkUnit and before WorkUnitCompleted is sent or committed.
	f.h.RestartPanel(t)
	f.admin = f.h.Login(t, f.h.AdminUsername, f.h.AdminPassword)
	f.h.Clock.Advance(10 * time.Second)

	// Per spec.md:192, a locally finished unit waiting for ACK is omitted from inflight_lease_ids[].
	node.Reconnect(t, func(hello *simulsysv1.NodeHello) {
		hello.InflightLeaseIds = nil
	})
	welcome := node.Welcome()
	if len(welcome.GetKeepLeaseIds()) != 0 || len(welcome.GetCancelLeaseIds()) != 0 {
		t.Fatalf("unexpected welcome lease instructions = %v", welcome)
	}

	// Replay the uncommitted WorkUnitCompleted right after NodeHello -> PanelWelcome.
	scheduleReport(t, node, scheduleCompleted(dispatch))
	f.expectAck(t, dispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	select {
	case cancel := <-f.cancels:
		t.Fatalf("unexpected CancelWorkUnit for authoritative replay: %v", cancel)
	default:
	}

	view := scheduleEvaluation(t, f.admin, eval)
	if view["status"] != "Completed" || view["verdict"] != "Accepted" || view["effective_normalized_score"] != float64(1) {
		t.Fatalf("evaluation after uncommitted replay = %v", view)
	}

	// Advancing past the 30s startup reconciliation grace window must not retry or alter the committed Evaluation.
	f.h.Clock.Advance(25 * time.Second)
	f.heartbeat(t, node, 1, false)
	select {
	case retry := <-f.dispatches:
		t.Fatalf("unexpected retry dispatch after committed replay: %v", retry)
	case <-time.After(150 * time.Millisecond):
	}
	after := scheduleEvaluation(t, f.admin, eval)
	if after["status"] != "Completed" || after["verdict"] != "Accepted" || after["effective_normalized_score"] != float64(1) {
		t.Fatalf("evaluation altered after grace window = %v", after)
	}
}

func TestPanel_Scheduler_RestartFencesStaleCompletionReplays(t *testing.T) {
	f := newScheduleFixture(t)
	canceledOwner := f.node(t, "stale-canceled-owner")
	problem := f.publish(t, f.admin)

	evalCanceled, _ := scheduleSubmit(t, f.admin, problem)
	dCanceled := scheduleReceive(t, f.dispatches)
	f.heartbeat(t, canceledOwner, 0, false, dCanceled.GetLeaseId())

	expiredOwner := f.node(t, "stale-expired-owner")
	evalExpired, _ := scheduleSubmit(t, f.admin, problem)
	dExpired := scheduleReceive(t, f.dispatches)
	f.heartbeat(t, expiredOwner, 0, false, dExpired.GetLeaseId())

	impostor := f.node(t, "stale-impostor")

	f.h.RestartPanel(t)
	f.admin = f.h.Login(t, f.h.AdminUsername, f.h.AdminPassword)
	f.h.Clock.Advance(10 * time.Second)

	// 1. Wrong nodeID replaying an uncommitted reconciling lease during the grace window must be fenced.
	impostor.Reconnect(t, func(hello *simulsysv1.NodeHello) {
		hello.InflightLeaseIds = nil
		hello.AvailableCredits = &simulsysv1.PoolCredits{}
	})
	scheduleReport(t, impostor, scheduleCompleted(dExpired))
	f.expectAck(t, dExpired.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	if cancel := scheduleReceive(t, f.cancels); cancel.GetLeaseId() != dExpired.GetLeaseId() {
		t.Fatalf("wrong-node stale cancel = %v", cancel)
	}
	if status := scheduleEvaluation(t, f.admin, evalExpired)["status"]; status != "Running" {
		t.Fatalf("wrong-node replay altered evaluation: %v", status)
	}

	// 2. Canceled evaluation during the grace window must fence the original owner's replay.
	scheduleJSON(t, f.admin.DoJSON(t, http.MethodPost, evalRoute+evalCanceled+"/cancel", nil), http.StatusOK)
	canceledOwner.Reconnect(t, func(hello *simulsysv1.NodeHello) {
		hello.InflightLeaseIds = nil
		hello.AvailableCredits = &simulsysv1.PoolCredits{}
	})
	scheduleReport(t, canceledOwner, scheduleCompleted(dCanceled))
	f.expectAck(t, dCanceled.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	if cancel := scheduleReceive(t, f.cancels); cancel.GetLeaseId() != dCanceled.GetLeaseId() {
		t.Fatalf("canceled stale cancel = %v", cancel)
	}
	if status := scheduleEvaluation(t, f.admin, evalCanceled)["status"]; status != "Canceled" {
		t.Fatalf("canceled evaluation altered by replay: %v", status)
	}

	// 3. Reconciling lease expired past the 30s grace window and retried must fence the old lease replay.
	f.h.Clock.Advance(25 * time.Second)
	f.heartbeat(t, canceledOwner, 1, false)
	retry := scheduleReceive(t, f.dispatches)
	if retry.GetEvaluationId() != evalExpired || retry.GetAttemptNo() != 2 || retry.GetLeaseId() == dExpired.GetLeaseId() {
		t.Fatalf("grace expiry retry = %v", retry)
	}
	expiredOwner.Reconnect(t, func(hello *simulsysv1.NodeHello) {
		hello.InflightLeaseIds = nil
		hello.AvailableCredits = &simulsysv1.PoolCredits{}
	})
	scheduleReport(t, expiredOwner, scheduleCompleted(dExpired))
	f.expectAck(t, dExpired.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	if cancel := scheduleReceive(t, f.cancels); cancel.GetLeaseId() != dExpired.GetLeaseId() {
		t.Fatalf("expired stale cancel = %v", cancel)
	}
	if status := scheduleEvaluation(t, f.admin, evalExpired)["status"]; status != "Running" {
		t.Fatalf("expired replay altered evaluation: %v", status)
	}

	// Completing the newer retry attempt still commits cleanly.
	scheduleReport(t, canceledOwner, scheduleCompleted(retry))
	f.expectAck(t, retry.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	if view := scheduleEvaluation(t, f.admin, evalExpired); view["status"] != "Completed" || view["verdict"] != "Accepted" {
		t.Fatalf("retry completion = %v", view)
	}
}

func TestPanel_Scheduler_RejectsExportedArtifactNotUploadedByCompletingLease(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "foreign-artifact-node")
	problem := f.publish(t, f.admin)
	student := f.user(t, "artifact_stu", "student")

	// Seed an existing active blob NOT uploaded or staged by the completing lease.
	secretBytes := []byte("confidential-blob-owned-by-another-entity")
	foreignBlob, err := f.h.Panel.BlobService().PutBlobWithReference(context.Background(), bytes.NewReader(secretBytes), blobstore.PutOptions{
		MediaType: "text/plain",
	}, blobstore.ReferenceSpec{
		OwnerType:  store.BlobOwnerDatasetManifest,
		OwnerID:    "foreign-dataset-owner",
		Visibility: store.BlobVisibilityHidden,
	})
	if err != nil {
		t.Fatalf("seed foreign active blob: %v", err)
	}

	evalID, subID := scheduleSubmit(t, student, problem)
	dispatch := scheduleReceive(t, f.dispatches)

	comp := scheduleCompleted(dispatch)
	comp.ExportedArtifacts = []*simulsysv1.ArtifactRef{
		{
			Name:       "stolen.txt",
			Sha256:     foreignBlob.SHA256,
			SizeBytes:  foreignBlob.SizeBytes,
			Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
			Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT,
			Visibility: simulsysv1.Visibility_VISIBILITY_PUBLIC,
			MediaType:  "text/plain",
		},
	}
	comp.GradeReportJson = []byte(fmt.Sprintf(
		`{"verdict":"Accepted","normalized_score":1,"artifacts":[{"name":"stolen.txt","sha256":%q,"size_bytes":%d,"kind":"blob","purpose":"report_attachment","visibility":"public","media_type":"text/plain"}]}`,
		foreignBlob.SHA256, foreignBlob.SizeBytes,
	))

	scheduleReport(t, node, comp)
	f.expectAck(t, dispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)

	view := scheduleEvaluation(t, f.admin, evalID)
	diag, _ := view["diagnostic_summary"].(map[string]any)
	if view["status"] != "Failed" || view["verdict"] != "SystemError" || diag["error_category"] != "INVALID_ARTIFACT_REF" {
		t.Fatalf("expected Failed (SystemError) INVALID_ARTIFACT_REF for foreign blob ref, got %v", view)
	}

	// Ensure no report_attachment reference was ever registered for this Evaluation.
	refs, err := f.h.Panel.BlobService().ListReferencesByOwner(context.Background(), store.BlobOwnerReportAttachment, evalID)
	if err != nil {
		t.Fatalf("ListReferencesByOwner: %v", err)
	}
	if len(refs) != 0 {
		t.Fatalf("expected 0 report_attachment references registered, got %+v", refs)
	}

	// Ensure the student cannot download the foreign blob through the submission artifacts endpoint.
	r := doRawDataReq(t, http.MethodGet, f.h.BaseURL()+"/data/v1/submissions/"+subID+"/artifacts/"+foreignBlob.SHA256, nil, nil, []*http.Cookie{student.SessionCookie})
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when requesting rejected foreign artifact, got %d", r.StatusCode)
	}
}
