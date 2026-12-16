package runner_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/broker"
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

func (b *badOutputPlugin) PluginID() string           { return b.id }
func (b *badOutputPlugin) Version() string            { return b.version }
func (b *badOutputPlugin) PluginAPIVersion() string   { return "v1" }
func (b *badOutputPlugin) ExecutionMode() string      { return "single_shot" }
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

	r := runner.New(runner.Config{
		Pool:     p,
		Registry: reg,
		Send:     sendFn,
		Clock:    clk,
	})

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
		ProblemConfigJson: []byte(`{"kind":"single_choice","options":[{"option_id":"opt_a","content_md":"3"},{"option_id":"opt_b","content_md":"4"}],"points":10,"answer_key":"opt_b"}`),
		AnswerPayloadJson: []byte(`{"schema_version":"v1","content":{"selected_option_id":"opt_b"},"attachments":[]}`),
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
	r := runner.New(runner.Config{
		Pool:     p,
		Registry: reg,
		Send: func(msg *simulsysv1.NodeToPanelMessage) error {
			sent = append(sent, msg)
			return nil
		},
		Clock: clk,
	})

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
	r := runner.New(runner.Config{
		Pool:     p,
		Registry: reg,
		Send: func(msg *simulsysv1.NodeToPanelMessage) error {
			sent = append(sent, msg)
			return nil
		},
	})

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

type stagedTestPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	id      string
	version string

	valFn  func(context.Context, *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error)
	planFn func(context.Context, *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error)
	execFn func(context.Context, *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error)
	aggFn  func(context.Context, *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error)
}

func (p *stagedTestPlugin) PluginID() string           { return p.id }
func (p *stagedTestPlugin) Version() string            { return p.version }
func (p *stagedTestPlugin) PluginAPIVersion() string   { return "v1" }
func (p *stagedTestPlugin) ExecutionMode() string      { return "staged_dag" }
func (p *stagedTestPlugin) BaseCapabilities() []string { return []string{"plugin:" + p.id + "@^1.0"} }
func (p *stagedTestPlugin) ValidateProblem(ctx context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return p.valFn(ctx, req)
}
func (p *stagedTestPlugin) Plan(ctx context.Context, req *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	return p.planFn(ctx, req)
}
func (p *stagedTestPlugin) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	return p.execFn(ctx, req)
}
func (p *stagedTestPlugin) Aggregate(ctx context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	return p.aggFn(ctx, req)
}

func TestRunner_StagedDAG_PlanExecuteAggregate_AndTaskWorkDirCleanup(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMB: 1024})
	workRoot := t.TempDir()

	var seenDirs []string
	var seenTokens []string
	plug := &stagedTestPlugin{
		id:      "test.staged",
		version: "1.0.0",
		planFn: func(_ context.Context, req *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
			if req.GetTaskWorkDir() == "" {
				t.Error("expected non-empty task_work_dir in PlanRequest")
			}
			if _, err := os.Stat(req.GetTaskWorkDir()); err != nil {
				t.Errorf("expected task_work_dir to exist during Plan: %v", err)
			}
			if err := os.WriteFile(filepath.Join(req.GetTaskWorkDir(), "scratch.txt"), []byte("tmp"), 0o600); err != nil {
				t.Errorf("write inside task_work_dir: %v", err)
			}
			seenDirs = append(seenDirs, req.GetTaskWorkDir())
			seenTokens = append(seenTokens, req.GetTaskToken())
			return &simulsysv1.PlanResponse{
				ExecutionPlanJson: []byte(`{"stages":[{"stage_id":"run","units":[{"unit_id":"u1","execution_class":"isolated_single"}]}]}`),
			}, nil
		},
		execFn: func(_ context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
			if req.GetStageId() != "run" || req.GetUnitId() != "u1" {
				t.Errorf("unexpected stage/unit: %s/%s", req.GetStageId(), req.GetUnitId())
			}
			if _, err := os.Stat(req.GetTaskWorkDir()); err != nil {
				t.Errorf("expected task_work_dir to exist during ExecuteUnit: %v", err)
			}
			seenDirs = append(seenDirs, req.GetTaskWorkDir())
			seenTokens = append(seenTokens, req.GetTaskToken())
			outcome := simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED
			if string(req.GetUnitPayloadJson()) == `{"fail_user":true}` {
				outcome = simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED
			}
			return &simulsysv1.ExecuteUnitResponse{
				UnitOutcome:      outcome,
				UnitResultJson:   []byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted"}]}`),
				UnitMetadataJson: []byte(`{"runner":"test"}`),
			}, nil
		},
		aggFn: func(_ context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
			if string(req.GetStageResultsJson()) != `{"stages":[]}` {
				t.Errorf("unexpected stage_results_json: %s", string(req.GetStageResultsJson()))
			}
			if _, err := os.Stat(req.GetTaskWorkDir()); err != nil {
				t.Errorf("expected task_work_dir to exist during Aggregate: %v", err)
			}
			seenDirs = append(seenDirs, req.GetTaskWorkDir())
			seenTokens = append(seenTokens, req.GetTaskToken())
			return &simulsysv1.AggregateResponse{
				CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
				GradeReportJson: []byte(`{"verdict":"Accepted","normalized_score":1}`),
			}, nil
		},
	}

	reg := pluginhost.NewRegistry([]string{"test.staged"})
	reg.RegisterAvailable(plug)

	var mu sync.Mutex
	var sent []*simulsysv1.WorkUnitCompleted
	r := runner.New(runner.Config{
		Pool:     p,
		Registry: reg,
		Send: func(msg *simulsysv1.NodeToPanelMessage) error {
			mu.Lock()
			if comp := msg.GetCompleted(); comp != nil {
				sent = append(sent, comp)
			}
			mu.Unlock()
			return nil
		},
		WorkDir: workRoot,
		Clock:   clk,
	})

	// 1. PLAN
	r.HandleDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId: "wu-plan", LeaseId: "lease-plan", AttemptNo: 1,
		Kind: simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN, ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		PluginId: "test.staged", PluginVersion: "1.0.0", DataAccessToken: "sim_data_secret_1",
		Budget: &simulsysv1.ResourceBudget{LightweightSlots: 1, TimeoutMs: 5000},
	})
	// 2. EXECUTE_UNIT (PASSED)
	r.HandleDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId: "wu-exec-1", LeaseId: "lease-exec-1", AttemptNo: 1,
		StageId: "run", UnitId: "u1", UnitPayloadJson: []byte(`{}`),
		Kind: simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT, ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE,
		PluginId: "test.staged", PluginVersion: "1.0.0", DataAccessToken: "sim_data_secret_2",
		Budget: &simulsysv1.ResourceBudget{MemoryMb: 256, TimeoutMs: 5000},
	})
	// 3. EXECUTE_UNIT (user answer FAILED -> Succeeded=true, UnitOutcome=FAILED, zero infra failure)
	r.HandleDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId: "wu-exec-2", LeaseId: "lease-exec-2", AttemptNo: 1,
		StageId: "run", UnitId: "u1", UnitPayloadJson: []byte(`{"fail_user":true}`),
		Kind: simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT, ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE,
		PluginId: "test.staged", PluginVersion: "1.0.0", DataAccessToken: "sim_data_secret_3",
		Budget: &simulsysv1.ResourceBudget{MemoryMb: 256, TimeoutMs: 5000},
	})
	// 4. AGGREGATE
	r.HandleDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId: "wu-agg", LeaseId: "lease-agg", AttemptNo: 1,
		StageResultsJson: []byte(`{"stages":[]}`),
		Kind:             simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE, ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		PluginId: "test.staged", PluginVersion: "1.0.0", DataAccessToken: "sim_data_secret_4",
		Budget: &simulsysv1.ResourceBudget{LightweightSlots: 1, TimeoutMs: 5000},
	})

	if len(sent) != 4 {
		t.Fatalf("expected 4 completions, got %d", len(sent))
	}
	if !sent[0].GetSucceeded() || len(sent[0].GetExecutionPlanJson()) == 0 {
		t.Fatalf("unexpected plan completion: %+v", sent[0])
	}
	if !sent[1].GetSucceeded() || sent[1].GetUnitOutcome() != simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED || len(sent[1].GetUnitMetadataJson()) == 0 {
		t.Fatalf("unexpected exec1 completion: %+v", sent[1])
	}
	if !sent[2].GetSucceeded() || sent[2].GetUnitOutcome() != simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED {
		t.Fatalf("expected exec2 user failure as Succeeded=true UnitOutcome=FAILED, got %+v", sent[2])
	}
	if _, fails := reg.CircuitStats("test.staged", "1.0.0"); fails != 0 {
		t.Fatalf("expected zero infra failures for normal user-answer FAILED outcome, got %d", fails)
	}
	if !sent[3].GetSucceeded() || len(sent[3].GetGradeReportJson()) == 0 {
		t.Fatalf("unexpected aggregate completion: %+v", sent[3])
	}

	// All 4 task_work_dirs must be distinct and automatically cleaned up.
	dirSet := make(map[string]struct{})
	for i, dir := range seenDirs {
		if _, dup := dirSet[dir]; dup {
			t.Fatalf("duplicate task_work_dir reused: %s", dir)
		}
		dirSet[dir] = struct{}{}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("expected task_work_dir[%d] (%s) cleaned up, stat err=%v", i, dir, err)
		}
	}
	// Task tokens must be opaque and never expose raw sim_data_* tokens.
	for i, tok := range seenTokens {
		if tok == "" || strings.HasPrefix(tok, "sim_data_") {
			t.Fatalf("expected opaque task_token[%d], got %q", i, tok)
		}
	}
}

func TestRunner_StagedDAG_CancelCleansTaskWorkDir_AndInvalidPlanRejected(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 2})
	workRoot := t.TempDir()

	startedCh := make(chan string, 1)
	doneCh := make(chan struct{})
	plug := &stagedTestPlugin{
		id:      "test.staged.fault",
		version: "1.0.0",
		planFn: func(_ context.Context, _ *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
			return &simulsysv1.PlanResponse{ExecutionPlanJson: []byte(`{"stages":[]}`)}, nil
		},
		execFn: func(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
			startedCh <- req.GetTaskWorkDir()
			<-ctx.Done()
			close(doneCh)
			return nil, ctx.Err()
		},
	}

	reg := pluginhost.NewRegistry([]string{"test.staged.fault"})
	reg.RegisterAvailable(plug)

	var mu sync.Mutex
	var sent []*simulsysv1.WorkUnitCompleted
	r := runner.New(runner.Config{
		Pool:     p,
		Registry: reg,
		Send: func(msg *simulsysv1.NodeToPanelMessage) error {
			mu.Lock()
			if comp := msg.GetCompleted(); comp != nil {
				sent = append(sent, comp)
			}
			mu.Unlock()
			return nil
		},
		WorkDir: workRoot,
		Clock:   clk,
	})

	// Invalid plan rejected with INVALID_PLUGIN_OUTPUT.
	r.HandleDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId: "wu-bad-plan", LeaseId: "lease-bad-plan", AttemptNo: 1,
		Kind: simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN, ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		PluginId: "test.staged.fault", PluginVersion: "1.0.0",
		Budget: &simulsysv1.ResourceBudget{LightweightSlots: 1},
	})
	mu.Lock()
	if len(sent) != 1 || sent[0].GetSucceeded() || sent[0].GetError().GetCategory() != "INVALID_PLUGIN_OUTPUT" {
		mu.Unlock()
		t.Fatalf("expected INVALID_PLUGIN_OUTPUT for empty plan, got %+v", sent)
	}
	mu.Unlock()

	// Cancel in-flight execute_unit cleans up task_work_dir.
	r.StartDispatchWork(context.Background(), &simulsysv1.DispatchWorkUnit{
		WorkUnitId: "wu-cancel", LeaseId: "lease-cancel", AttemptNo: 1,
		StageId: "run", UnitId: "u1",
		Kind: simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT, ExecutionClass: simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		PluginId: "test.staged.fault", PluginVersion: "1.0.0",
		Budget: &simulsysv1.ResourceBudget{LightweightSlots: 1},
	})
	dir := <-startedCh
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("expected task_work_dir to exist while running: %v", err)
	}
	r.HandleCancelWork(&simulsysv1.CancelWorkUnit{LeaseId: "lease-cancel", Reason: "test"})
	<-doneCh
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := os.Stat(dir); os.IsNotExist(err) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("expected task_work_dir %s removed after cancel", dir)
}

func TestRunner_ValidateProblem_OpaqueToken_FailClosedBroker_SlotIsolation_AndFaults(t *testing.T) {
	clk := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 2})
	hb, err := broker.New(broker.Config{
		WorkDir: t.TempDir(),
		Clock:   clk,
	})
	if err != nil {
		t.Fatalf("broker.New: %v", err)
	}

	var modeMu sync.Mutex
	mode := "ok"
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	var seenToken, seenWorkDir string

	plug := &stagedTestPlugin{
		id:      "test.validate",
		version: "1.0.0",
		valFn: func(ctx context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
			modeMu.Lock()
			cur := mode
			modeMu.Unlock()
			seenToken = req.GetTaskToken()
			seenWorkDir = req.GetTaskWorkDir()
			switch cur {
			case "ok":
				started <- struct{}{}
				<-release
				// Any HostService callback using the validation token MUST fail closed with Unauthenticated.
				_, hostErr := hb.ReportProgress(ctx, &simulsysv1.ReportProgressRequest{TaskToken: req.GetTaskToken()})
				if status.Code(hostErr) != codes.Unauthenticated {
					t.Errorf("expected fail-closed Unauthenticated on HostService during ValidateProblem, got %v", hostErr)
				}
				return &simulsysv1.PluginValidateProblemResponse{Valid: true, DerivedSummaryJson: []byte(`{"cases":2}`)}, nil
			case "config_invalid":
				return &simulsysv1.PluginValidateProblemResponse{
					Valid: false,
					Error: &simulsysv1.StructuredError{
						Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
						Category: "BAD_CONFIG",
						Message:  "missing test cases",
					},
				}, nil
			case "timeout":
				started <- struct{}{}
				<-ctx.Done()
				return nil, ctx.Err()
			case "panic":
				panic("boom validate")
			default:
				return nil, nil
			}
		},
	}

	reg := pluginhost.NewRegistry([]string{"test.validate"})
	reg.RegisterAvailable(plug)

	var mu sync.Mutex
	var resps []*simulsysv1.ValidateProblemResponse
	r := runner.New(runner.Config{
		Pool:       p,
		Registry:   reg,
		HostBroker: hb,
		Send: func(msg *simulsysv1.NodeToPanelMessage) error {
			mu.Lock()
			if vr := msg.GetValidateResp(); vr != nil {
				resps = append(resps, vr)
			}
			mu.Unlock()
			return nil
		},
		Clock: clk,
	})

	// 1. In-flight ValidateProblem: deducts lightweight slot, NEVER appears in ActiveLeaseIDs,
	//    never leaks raw DataAccessToken, and has empty task_work_dir.
	done := make(chan struct{})
	go func() {
		r.HandleValidateProblem(context.Background(), &simulsysv1.DispatchValidateProblem{
			ValidationRequestId: "val-1",
			PluginId:            "test.validate",
			PluginVersion:       "1.0.0",
			DataAccessToken:     "sim_data_top_secret",
			DeadlineMs:          5000,
		})
		close(done)
	}()
	<-started
	if p.AvailableCredits().GetLightweightSlots() != 1 || p.InflightCount() != 1 {
		t.Fatalf("expected 1 lightweight credit reserved while validating, avail=%d inflight=%d",
			p.AvailableCredits().GetLightweightSlots(), p.InflightCount())
	}
	if leases := p.ActiveLeaseIDs(); len(leases) != 0 {
		t.Fatalf("ValidateProblem must NEVER leak into ActiveLeaseIDs, got %v", leases)
	}
	close(release)
	<-done

	if seenToken == "" || seenToken == "sim_data_top_secret" || strings.HasPrefix(seenToken, "sim_data_") {
		t.Fatalf("expected opaque UUIDv7 task_token for ValidateProblem, got %q", seenToken)
	}
	if seenWorkDir != "" {
		t.Fatalf("expected empty task_work_dir for lightweight ValidateProblem, got %q", seenWorkDir)
	}
	if p.AvailableCredits().GetLightweightSlots() != 2 || p.InflightCount() != 0 {
		t.Fatalf("expected validation slot released after completion")
	}

	// 2. PROBLEM_CONFIG_INVALID must NOT count toward circuit breaker.
	modeMu.Lock()
	mode = "config_invalid"
	modeMu.Unlock()
	r.HandleValidateProblem(context.Background(), &simulsysv1.DispatchValidateProblem{
		ValidationRequestId: "val-2", PluginId: "test.validate", PluginVersion: "1.0.0", DeadlineMs: 5000,
	})
	if _, fails := reg.CircuitStats("test.validate", "1.0.0"); fails != 0 {
		t.Fatalf("PROBLEM_CONFIG_INVALID must not increment circuit failures, got %d", fails)
	}

	// 3. Deadline timeout driven deterministically by FakeClock increments infra failure and releases slot.
	modeMu.Lock()
	mode = "timeout"
	modeMu.Unlock()
	doneTimeout := make(chan struct{})
	go func() {
		r.HandleValidateProblem(context.Background(), &simulsysv1.DispatchValidateProblem{
			ValidationRequestId: "val-3", PluginId: "test.validate", PluginVersion: "1.0.0", DeadlineMs: 1000,
		})
		close(doneTimeout)
	}()
	<-started
	clk.Advance(1000 * time.Millisecond)
	<-doneTimeout
	if _, fails := reg.CircuitStats("test.validate", "1.0.0"); fails != 1 {
		t.Fatalf("expected 1 circuit failure after ValidateProblem timeout, got %d", fails)
	}

	// 4. Panic is trapped as PLUGIN_CRASH and increments infra failure without crashing Judge Node.
	modeMu.Lock()
	mode = "panic"
	modeMu.Unlock()
	r.HandleValidateProblem(context.Background(), &simulsysv1.DispatchValidateProblem{
		ValidationRequestId: "val-4", PluginId: "test.validate", PluginVersion: "1.0.0", DeadlineMs: 5000,
	})
	if _, fails := reg.CircuitStats("test.validate", "1.0.0"); fails != 2 {
		t.Fatalf("expected 2 circuit failures after panic, got %d", fails)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(resps) != 4 {
		t.Fatalf("expected 4 ValidateProblemResponse messages, got %d", len(resps))
	}
	if !resps[0].GetValid() {
		t.Fatalf("expected val-1 valid, got %+v", resps[0])
	}
	if resps[1].GetValid() || resps[1].GetError().GetCode() != simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID {
		t.Fatalf("unexpected val-2 response: %+v", resps[1])
	}
	if resps[2].GetError().GetCategory() != "PLUGIN_TIMEOUT" {
		t.Fatalf("expected PLUGIN_TIMEOUT for val-3, got %+v", resps[2].GetError())
	}
	if resps[3].GetError().GetCategory() != "PLUGIN_CRASH" {
		t.Fatalf("expected PLUGIN_CRASH for val-4, got %+v", resps[3].GetError())
	}
}
