package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/criyle/go-judge/pb"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	"simulsys/internal/node/broker"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/testkit"
	"simulsys/internal/testkit/fakegojudge"
)

func waitBrokerCond(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}

func TestTier1Sidecar_HealthProbe_HeartbeatCapabilitiesAndReadyzRecovery(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "tier1-sidecar-node"
		cfg.GoJudgeAddr = gj.Addr()
		cfg.Capabilities = []string{"sandbox:precision_sandbox", "lang:cpp"}
	})

	fetchNodeState := func() (sidecarHealthy bool, caps []string, found bool) {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/nodes", nil)
		defer resp.Body.Close()
		var body struct {
			Nodes []struct {
				ID           string   `json:"id"`
				Capabilities []string `json:"capabilities"`
				Telemetry    *struct {
					SidecarHealthy bool `json:"sidecar_healthy"`
				} `json:"telemetry"`
			} `json:"nodes"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		for _, n := range body.Nodes {
			if n.ID == nh.NodeID().String() {
				if n.Telemetry == nil {
					return false, n.Capabilities, false
				}
				return n.Telemetry.SidecarHealthy, n.Capabilities, true
			}
		}
		return false, nil, false
	}

	// 1. Healthy sidecar -> /readyz 200 OK, heartbeat reports sidecar_healthy=true & sandbox:precision_sandbox.
	rz := nh.OpsGET(t, "/readyz")
	var readyBody struct {
		Status string            `json:"status"`
		Checks map[string]string `json:"checks"`
	}
	_ = json.NewDecoder(rz.Body).Decode(&readyBody)
	rz.Body.Close()
	if rz.StatusCode != http.StatusOK || readyBody.Checks["sidecar"] != "ok" {
		t.Fatalf("expected healthy /readyz 200 with sidecar=ok, got status=%d body=%+v", rz.StatusCode, readyBody)
	}

	waitBrokerCond(t, 3*time.Second, func() bool {
		h.Clock.Advance(5 * time.Second)
		healthy, caps, ok := fetchNodeState()
		return ok && healthy && slices.Contains(caps, "sandbox:precision_sandbox") && slices.Contains(caps, "lang:cpp")
	})

	// 2. Sidecar goes down -> /readyz flips to 503, capability sandbox:precision_sandbox removed, ops red flag set.
	gj.SetHealthy(false)
	waitBrokerCond(t, 3*time.Second, func() bool {
		h.Clock.Advance(5 * time.Second)
		healthy, caps, ok := fetchNodeState()
		return ok && !healthy && !slices.Contains(caps, "sandbox:precision_sandbox") && slices.Contains(caps, "lang:cpp")
	})

	rzDown := nh.OpsGET(t, "/readyz")
	var downBody struct {
		Checks map[string]string `json:"checks"`
	}
	_ = json.NewDecoder(rzDown.Body).Decode(&downBody)
	rzDown.Body.Close()
	if rzDown.StatusCode != http.StatusServiceUnavailable || !strings.HasPrefix(downBody.Checks["sidecar"], "fail:") {
		t.Fatalf("expected /readyz 503 when sidecar unhealthy, got status=%d body=%+v", rzDown.StatusCode, downBody)
	}

	opsResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/ops/status", nil)
	var opsBody struct {
		RedFlags struct {
			SidecarUnhealthyNodes []string `json:"sidecar_unhealthy_nodes"`
		} `json:"red_flags"`
	}
	_ = json.NewDecoder(opsResp.Body).Decode(&opsBody)
	opsResp.Body.Close()
	if !slices.Contains(opsBody.RedFlags.SidecarUnhealthyNodes, nh.NodeID().String()) {
		t.Fatalf("expected node %s in sidecar_unhealthy_nodes, got %v", nh.NodeID(), opsBody.RedFlags.SidecarUnhealthyNodes)
	}

	// 3. Sidecar recovers -> /readyz returns 200 OK, sandbox:precision_sandbox restored automatically.
	gj.SetHealthy(true)
	waitBrokerCond(t, 3*time.Second, func() bool {
		h.Clock.Advance(5 * time.Second)
		healthy, caps, ok := fetchNodeState()
		return ok && healthy && slices.Contains(caps, "sandbox:precision_sandbox")
	})

	rzUp := nh.OpsGET(t, "/readyz")
	rzUp.Body.Close()
	if rzUp.StatusCode != http.StatusOK {
		t.Fatalf("expected /readyz 200 after sidecar recovery, got %d", rzUp.StatusCode)
	}
}

type brokerE2EPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	hostAddrFn func() string

	mu           sync.Mutex
	exportedRefs []*simulsysv1.ArtifactRef
}

func (p *brokerE2EPlugin) PluginID() string           { return "plugin.broker_e2e" }
func (p *brokerE2EPlugin) Version() string            { return "1.0.0" }
func (p *brokerE2EPlugin) PluginAPIVersion() string   { return "v1" }
func (p *brokerE2EPlugin) ExecutionMode() string      { return "staged_dag" }
func (p *brokerE2EPlugin) BaseCapabilities() []string { return nil }

func (p *brokerE2EPlugin) ValidateProblem(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}

func (p *brokerE2EPlugin) Plan(_ context.Context, _ *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	planJSON := `{
		"stages": [
			{
				"stage_id": "run_pair",
				"kind": "execute",
				"gate_policy": "all_units_passed",
				"required_capabilities": ["sandbox:precision_sandbox"],
				"units": [
					{
						"unit_id": "u1",
						"execution_class": "isolated_single",
						"resource_budget": {"cpu_cores": 1, "memory_mb": 128, "timeout_ms": 15000},
						"unit_payload": {"case_id": "c1"}
					},
					{
						"unit_id": "u2",
						"execution_class": "isolated_single",
						"resource_budget": {"cpu_cores": 1, "memory_mb": 128, "timeout_ms": 15000},
						"unit_payload": {"case_id": "c2"}
					}
				]
			}
		]
	}`
	return &simulsysv1.PlanResponse{ExecutionPlanJson: []byte(planJSON)}, nil
}

func (p *brokerE2EPlugin) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	conn, client, err := broker.DialHostService(p.hostAddrFn())
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	// Write a source file inside task_work_dir, stage it, report >64KB progress, run a process with copy_out_cached,
	// and export artifacts via both source_path (u1) and file_handle (u2) to exercise both HostService.ExportArtifact paths.
	srcFile := filepath.Join(req.GetTaskWorkDir(), "input.txt")
	if err := os.WriteFile(srcFile, []byte("case-"+req.GetUnitId()), 0o600); err != nil {
		return nil, err
	}
	staged, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
		TaskToken:  req.GetTaskToken(),
		SourcePath: srcFile,
	})
	if err != nil {
		return nil, fmt.Errorf("StageFile: %w", err)
	}

	// Report progress (>64KB) before blocking in RunProcess so Panel observes live_progress with 64KB cap.
	bigLog := bytes.Repeat([]byte("A"), 70*1024)
	if _, err := client.ReportProgress(ctx, &simulsysv1.ReportProgressRequest{
		TaskToken:      req.GetTaskToken(),
		CompletedCases: 1,
		TotalCases:     2,
		LogChunk:       bigLog,
	}); err != nil {
		return nil, fmt.Errorf("ReportProgress: %w", err)
	}

	runResp, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: req.GetTaskToken(),
		Process: &simulsysv1.ProcessSpec{
			Name:          "case-" + req.GetUnitId(),
			Argv:          []string{"./sol", req.GetUnitId()},
			CpuLimitMs:    1000,
			MemoryLimitMb: 128,
			CopyIn: map[string]*simulsysv1.CopyInSource{
				"in.txt": {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: staged.GetFileHandle()}},
			},
			CopyOutCached: []string{"cached.out"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("RunProcess: %w", err)
	}

	exportReq := &simulsysv1.ExportArtifactRequest{
		TaskToken:  req.GetTaskToken(),
		Name:       "out-" + req.GetUnitId(),
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
	}
	if req.GetUnitId() == "u1" {
		exportReq.SourcePath = srcFile
	} else {
		exportReq.FileHandle = runResp.GetResult().GetCachedFileHandles()["cached.out"]
	}
	expResp, err := client.ExportArtifact(ctx, exportReq)
	if err != nil {
		return nil, fmt.Errorf("ExportArtifact(%s): %w", req.GetUnitId(), err)
	}
	p.mu.Lock()
	p.exportedRefs = append(p.exportedRefs, expResp.GetArtifact())
	p.mu.Unlock()

	unitResult := fmt.Sprintf(`{"case_runs":[{"case_id":"%s","verdict":"Accepted","score":1.0,"max_score":1.0,"visibility":"public","time_ms":10,"memory_kb":4096}]}`, req.GetUnitId())
	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson:    []byte(unitResult),
		ExportedArtifacts: []*simulsysv1.ArtifactRef{expResp.GetArtifact()},
	}, nil
}

func (p *brokerE2EPlugin) Aggregate(_ context.Context, _ *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	report := `{
		"verdict": "Accepted",
		"normalized_score": 1.0,
		"stages": [],
		"score_items": [{"id": "all", "label": "All", "score": 1.0, "max_score": 1.0, "visibility": "public"}]
	}`
	return &simulsysv1.AggregateResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: []byte(report),
	}, nil
}

func TestHostBroker_EndToEnd_ReportProgressExportArtifactFileHandleCleanupAndCPUSet(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })

	// Barrier inside fake go-judge so both isolated_single units run concurrently and we verify exclusive cpuSetLimit!
	var barrierMu sync.Mutex
	seenCPUs := make([]string, 0, 2)
	bothArrived := make(chan struct{})
	releaseExec := make(chan struct{})
	gj.SetExecHandler(func(ctx context.Context, req *pb.Request, fs *fakegojudge.FileStore) (*pb.Response, error) {
		cmd := req.GetCmd()[0]
		barrierMu.Lock()
		seenCPUs = append(seenCPUs, cmd.GetCpuSetLimit())
		arrived := len(seenCPUs)
		if arrived == 2 {
			close(bothArrived)
		}
		barrierMu.Unlock()

		select {
		case <-releaseExec:
		case <-ctx.Done():
			return nil, ctx.Err()
		}

		cachedID := fs.Add("cached.out", []byte("artifact-from-go-judge"))
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Accepted,
					ExitStatus: 0,
					Time:       10_000_000,
					RunTime:    15_000_000,
					Memory:     4 * 1024 * 1024,
					FileIDs:    map[string]string{"cached.out": cachedID},
				}.Build(),
			},
		}.Build(), nil
	})

	var nodeRef *nodeapp.JudgeNode
	plug := &brokerE2EPlugin{
		hostAddrFn: func() string { return nodeRef.HostServiceAddr() },
	}
	reg := pluginhost.NewRegistry([]string{"plugin.broker_e2e@1.0.0"})
	reg.RegisterAvailable(plug)

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "broker-e2e-node"
		cfg.GoJudgeAddr = gj.Addr()
		cfg.IsolatedCPUs = "2,4"
		cfg.PipeProxyCPU = "1"
		cfg.EnabledPlugins = []string{"plugin.broker_e2e@1.0.0"}
		cfg.PoolCapacity.IsolatedSingleSlots = 2
		cfg.PoolCapacity.IsolatedSingleMemoryMB = 1024
	}, nodeapp.WithPluginRegistry(reg))
	nodeRef = nh.Node

	// Register and enable plugin manifest on Panel.
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": map[string]any{
			"plugin_id":             "plugin.broker_e2e",
			"version":               "1.0.0",
			"plugin_api_version":    "v1",
			"execution_mode":        "staged_dag",
			"required_capabilities": []string{"sandbox:precision_sandbox"},
			"problem_config_schema": map[string]any{"type": "object"},
			"answer_payload_schema": map[string]any{"type": "object"},
		},
		"enabled": true,
	}), http.StatusCreated)

	probResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Broker E2E Problem",
		"visibility":     "public",
		"plugin_id":      "plugin.broker_e2e",
		"plugin_version": "1.0.0",
		"draft_config":   map[string]any{},
	}), http.StatusCreated)
	probID := probResp["problem"].(map[string]any)["id"].(string)

	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated)

	created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"code": "int main(){}"}},
	}), http.StatusCreated)
	evalID := created["evaluation"].(map[string]any)["id"].(string)

	// Wait until BOTH isolated_single units are concurrently executing inside fake go-judge!
	select {
	case <-bothArrived:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for 2 concurrent isolated_single units to reach go-judge")
	}

	// Verify strictly exclusive physical CPU core assignment ("2" and "4")!
	barrierMu.Lock()
	cpusCopy := slices.Clone(seenCPUs)
	barrierMu.Unlock()
	slices.Sort(cpusCopy)
	if !slices.Equal(cpusCopy, []string{"2", "4"}) {
		t.Fatalf("expected exclusive cpuSetLimit [2 4], got %v", cpusCopy)
	}

	// Advance FakeClock by 200ms so ProgressCoalescer flushes ReportProgress to Panel -> verify live_progress!
	waitBrokerCond(t, 3*time.Second, func() bool {
		h.Clock.Advance(250 * time.Millisecond)
		evalResp := admin.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
		defer evalResp.Body.Close()
		var evalBody struct {
			Evaluation struct {
				LiveProgress *stageddag.LiveProgressSnapshot `json:"live_progress"`
			} `json:"evaluation"`
		}
		_ = json.NewDecoder(evalResp.Body).Decode(&evalBody)
		lp := evalBody.Evaluation.LiveProgress
		if lp == nil || lp.CompletedCases < 1 || len(lp.Stages) == 0 || len(lp.Stages[0].Units) == 0 {
			return false
		}
		// Every unit's log tail must be capped at <= 64KB by node ProgressCoalescer!
		for _, u := range lp.Stages[0].Units {
			if len(u.LogTail) > stageddag.MaxLiveProgressUnitLogBytes {
				t.Errorf("unit %s log_tail=%d exceeded 64KB cap", u.UnitID, len(u.LogTail))
			}
			if len(u.LogTail) == stageddag.MaxLiveProgressUnitLogBytes {
				return true
			}
		}
		return false
	})

	// Release executions and wait for Evaluation to complete as Accepted.
	close(releaseExec)
	waitBrokerCond(t, 5*time.Second, func() bool {
		evalResp := admin.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
		defer evalResp.Body.Close()
		var evalBody struct {
			Evaluation struct {
				Status  string `json:"status"`
				Verdict string `json:"verdict"`
			} `json:"evaluation"`
		}
		_ = json.NewDecoder(evalResp.Body).Decode(&evalBody)
		return evalBody.Evaluation.Status == "Completed" && evalBody.Evaluation.Verdict == "Accepted"
	})

	// Verify EVERY FileHandle (2 StageFile + 2 copy_out_cached = 4) was automatically deleted via FileDelete!
	waitBrokerCond(t, 3*time.Second, func() bool {
		return gj.FileStore().LiveCount() == 0 && len(gj.FileStore().DeletedIDs()) == 4
	})
}
