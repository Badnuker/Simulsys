package runner_test

import (
	"context"
	"sync"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/node/runner"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/gradereport"
)

type badOutputPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	id         string
	version    string
	reportJSON string
	mode       simulsysv1.CompletionMode
}

func (b *badOutputPlugin) PluginID() string          { return b.id }
func (b *badOutputPlugin) Version() string           { return b.version }
func (b *badOutputPlugin) PluginAPIVersion() string  { return "v1" }
func (b *badOutputPlugin) ExecutionMode() string     { return "single_shot" }
func (b *badOutputPlugin) BaseCapabilities() []string { return []string{"plugin:" + b.id + "@^1.0"} }
func (b *badOutputPlugin) EvaluateSingleShot(_ context.Context, _ *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	return &simulsysv1.EvaluateSingleShotResponse{
		CompletionMode:  b.mode,
		GradeReportJson: []byte(b.reportJSON),
	}, nil
}

func TestRunner_ExecuteObjective_RetransmitCache_AckAndSlotRelease(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 2})
	reg := pluginhost.NewRegistry([]string{"builtin.objective"})
	reg.RegisterAvailable(objective.New())

	var mu sync.Mutex
	var sent []*simulsysv1.NodeToPanelMessage
	sendFn := func(msg *simulsysv1.NodeToPanelMessage) error {
		mu.Lock()
		sent = append(sent, msg)
		mu.Unlock()
		return nil
	}

	r := runner.New(p, reg, sendFn, nil, nil, clk)

	dispatch := &simulsysv1.DispatchWorkUnit{
		WorkUnitId:        "wu-1",
		EvaluationId:      "eval-1",
		SubmissionId:      "sub-1",
		LeaseId:           "lease-1",
		AttemptNo:         1,
		Kind:              simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT,
		ExecutionClass:    simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		PluginId:          "builtin.objective",
		PluginVersion:     "1.0.0",
		ProblemConfigJson: []byte(`{"items":[{"item_id":"q1","kind":"single_choice","prompt":"2+2","options":["3","4"],"points":10,"answer_key":"4"}]}`),
		AnswerPayloadJson: []byte(`{"schema_version":"v1","content":{"q1":"4"},"attachments":[]}`),
		Budget:            &simulsysv1.ResourceBudget{LightweightSlots: 1, TimeoutMs: 5000},
	}

	r.HandleDispatchWork(context.Background(), dispatch)

	// Credit slot MUST be released after execution finishes.
	if p.InflightCount() != 0 || p.AvailableCredits().GetLightweightSlots() != 2 {
		t.Fatalf("expected pool credit released, inflight=%d avail=%d", p.InflightCount(), p.AvailableCredits().GetLightweightSlots())
	}

	// Result MUST remain in retransmit cache until WorkUnitAck arrives!
	if r.UnackedCount() != 1 || !r.HasUnackedLease("lease-1") {
		t.Fatalf("expected lease-1 retained in retransmit cache before ACK, unacked=%d", r.UnackedCount())
	}

	mu.Lock()
	if len(sent) != 1 || sent[0].GetCompleted() == nil {
		mu.Unlock()
		t.Fatalf("expected 1 WorkUnitCompleted sent, got %d", len(sent))
	}
	comp := sent[0].GetCompleted()
	mu.Unlock()

	if !comp.GetSucceeded() || comp.GetLeaseId() != "lease-1" || comp.GetSeqNo() <= 0 {
		t.Fatalf("unexpected WorkUnitCompleted: %+v", comp)
	}
	rep, err := gradereport.ValidateAutoOutput(comp.GetCompletionMode(), comp.GetGradeReportJson())
	if err != nil || *rep.Verdict != gradereport.VerdictAccepted || *rep.NormalizedScore != 1.0 {
		t.Fatalf("unexpected grade report: rep=%+v err=%v", rep, err)
	}

	// Simulate reconnect PanelWelcome before ACK -> runner MUST retransmit the same (lease_id, seq_no)!
	r.HandleWelcome(&simulsysv1.PanelWelcome{})
	mu.Lock()
	if len(sent) != 2 || sent[1].GetCompleted().GetLeaseId() != "lease-1" || sent[1].GetCompleted().GetSeqNo() != comp.GetSeqNo() {
		mu.Unlock()
		t.Fatalf("expected retransmission on HandleWelcome with same (lease_id, seq_no), got %+v", sent)
	}
	mu.Unlock()

	// WorkUnitAck(ACCEPTED) clears the retransmit cache!
	r.HandleWorkUnitAck(&simulsysv1.WorkUnitAck{
		LeaseId: "lease-1",
		SeqNo:   comp.GetSeqNo(),
		Status:  simulsysv1.AckStatus_ACK_STATUS_ACCEPTED,
	})
	if r.UnackedCount() != 0 {
		t.Fatalf("expected retransmit cache cleared after ACCEPTED ack, got %d", r.UnackedCount())
	}
}

func TestRunner_NodeSideOutputInvariantValidation_AndStaleLeaseAck(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 2})
	reg := pluginhost.NewRegistry([]string{"faulty.plugin"})
	reg.RegisterAvailable(&badOutputPlugin{
		id:         "faulty.plugin",
		version:    "1.0.0",
		mode:       simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		reportJSON: `{"verdict":"Graded","normalized_score":1.5}`,
	})

	var sent []*simulsysv1.NodeToPanelMessage
	r := runner.New(p, reg, func(msg *simulsysv1.NodeToPanelMessage) error {
		sent = append(sent, msg)
		return nil
	}, nil, nil, clk)

	r.HandleDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId:     "wu-bad",
		LeaseId:        "lease-bad",
		AttemptNo:      1,
		Kind:           simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT,
		ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		PluginId:       "faulty.plugin",
		PluginVersion:  "1.0.0",
		Budget:         &simulsysv1.ResourceBudget{LightweightSlots: 1},
	})

	if len(sent) != 1 || sent[0].GetCompleted() == nil {
		t.Fatalf("expected 1 WorkUnitCompleted, got %d", len(sent))
	}
	comp := sent[0].GetCompleted()
	if comp.GetSucceeded() {
		t.Fatal("expected Judge Node to reject invalid plugin output (Graded / score > 1)")
	}
	if comp.GetError() == nil || comp.GetError().GetCategory() != "INVALID_PLUGIN_OUTPUT" {
		t.Fatalf("expected INVALID_PLUGIN_OUTPUT error category, got %+v", comp.GetError())
	}
	if _, fails := reg.CircuitStats("faulty.plugin", "1.0.0"); fails != 1 {
		t.Fatalf("expected infra failure recorded for invalid plugin output, got %d", fails)
	}

	// STALE_LEASE ACK also clears retransmit cache cleanly.
	r.HandleWorkUnitAck(&simulsysv1.WorkUnitAck{
		LeaseId: "lease-bad",
		SeqNo:   comp.GetSeqNo(),
		Status:  simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE,
	})
	if r.UnackedCount() != 0 {
		t.Fatalf("expected STALE_LEASE ack to clear retransmit cache, got %d", r.UnackedCount())
	}
}

func TestRunner_DisabledPluginRefused(t *testing.T) {
	p := pool.New(pool.Capacity{LightweightSlots: 2})
	reg := pluginhost.NewRegistry(nil) // NO plugins enabled!
	reg.RegisterAvailable(objective.New())

	var sent []*simulsysv1.NodeToPanelMessage
	r := runner.New(p, reg, func(msg *simulsysv1.NodeToPanelMessage) error {
		sent = append(sent, msg)
		return nil
	}, nil, nil, nil)

	r.HandleDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId:     "wu-dis",
		LeaseId:        "lease-dis",
		AttemptNo:      1,
		Kind:           simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT,
		ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		PluginId:       "builtin.objective",
		PluginVersion:  "1.0.0",
		Budget:         &simulsysv1.ResourceBudget{LightweightSlots: 1},
	})

	if len(sent) != 1 || sent[0].GetCompleted().GetSucceeded() {
		t.Fatalf("expected disabled plugin execution to fail, got %+v", sent)
	}
	if sent[0].GetCompleted().GetError().GetCategory() != "PLUGIN_UNAVAILABLE" {
		t.Fatalf("expected PLUGIN_UNAVAILABLE, got %+v", sent[0].GetCompleted().GetError())
	}
}
