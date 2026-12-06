package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/criyle/go-judge/pb"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/testkit"
	"simulsys/internal/testkit/fakegojudge"
)

func pythonRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve caller path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func isStrictPythonEnabled() bool {
	v := strings.TrimSpace(strings.ToLower(os.Getenv("SIMULSYS_STRICT_PYTHON")))
	return v == "1" || v == "true" || v == "yes"
}

func resolvePythonForE2E(t *testing.T, repoRoot string) (string, string) {
	t.Helper()
	sdkSrc := filepath.Join(repoRoot, "sdk", "python", "src")

	var candidates []string
	if envBin := strings.TrimSpace(os.Getenv("SIMULSYS_PYTHON_BIN")); envBin != "" {
		candidates = append(candidates, envBin)
	}
	if runtime.GOOS == "windows" {
		candidates = append(candidates, filepath.Join(repoRoot, "sdk", "python", ".venv", "Scripts", "python.exe"))
	} else {
		candidates = append(candidates, filepath.Join(repoRoot, "sdk", "python", ".venv", "bin", "python"))
	}
	for _, name := range []string{"python3", "python"} {
		if path, err := exec.LookPath(name); err == nil {
			candidates = append(candidates, path)
		}
	}

	probeScript := "import sys, grpc, grpc_health.v1.health, google.protobuf; " +
		"from simulsys.v1 import problem_plugin_pb2_grpc, host_service_pb2_grpc; " +
		"import simulsys_sdk; " +
		"assert sys.version_info >= (3, 10)"

	var reasons []string
	seen := make(map[string]struct{}, len(candidates))
	for _, cand := range candidates {
		cleaned := filepath.Clean(cand)
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		if _, err := os.Stat(cleaned); err != nil {
			continue
		}
		cmd := exec.Command(cleaned, "-c", probeScript)
		pyPath := sdkSrc
		if existing := os.Getenv("PYTHONPATH"); existing != "" {
			pyPath = sdkSrc + string(os.PathListSeparator) + existing
		}
		cmd.Env = append(os.Environ(), "PYTHONPATH="+pyPath)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return cleaned, pyPath
		}
		reasons = append(reasons, cleaned+": "+strings.TrimSpace(string(out)))
	}

	msg := "Python 3.10+ with grpcio, grpcio-health-checking, and protobuf is required for cross-language Python plugin E2E. " +
		"Create sdk/python/.venv and run `pip install -e sdk/python[dev]` (or pass -StrictPython in CI)."
	if len(reasons) > 0 {
		msg += " Probed candidates failed: " + strings.Join(reasons, " | ")
	}
	if isStrictPythonEnabled() {
		t.Fatalf("SIMULSYS_STRICT_PYTHON=1: %s", msg)
	}
	t.Skip(msg)
	return "", ""
}

func installPythonReferencePackage(t *testing.T, repoRoot, pluginsDir, pythonBin string) map[string]any {
	t.Helper()
	srcDir := filepath.Join(repoRoot, "plugins", "python_reference")
	manifestBytes, err := os.ReadFile(filepath.Join(srcDir, "manifest.json"))
	if err != nil {
		t.Fatalf("read python_reference manifest.json: %v", err)
	}
	runtimeBytes, err := os.ReadFile(filepath.Join(srcDir, "runtime.json"))
	if err != nil {
		t.Fatalf("read python_reference runtime.json: %v", err)
	}
	pluginBytes, err := os.ReadFile(filepath.Join(srcDir, "plugin.py"))
	if err != nil {
		t.Fatalf("read python_reference plugin.py: %v", err)
	}

	var manifest map[string]any
	if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
		t.Fatalf("unmarshal python_reference manifest.json: %v", err)
	}
	var rt map[string]any
	if err := json.Unmarshal(runtimeBytes, &rt); err != nil {
		t.Fatalf("unmarshal python_reference runtime.json: %v", err)
	}
	// Point runtime.json command at the verified Python interpreter (e.g., sdk/python/.venv).
	rt["command"] = pythonBin
	patchedRuntime, err := json.Marshal(rt)
	if err != nil {
		t.Fatalf("marshal patched runtime.json: %v", err)
	}

	pluginID, _ := manifest["plugin_id"].(string)
	version, _ := manifest["version"].(string)
	pkgDir := filepath.Join(pluginsDir, pluginID, version)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "runtime.json"), patchedRuntime, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "plugin.py"), pluginBytes, 0o755); err != nil {
		t.Fatal(err)
	}
	return manifest
}

func TestPanel_PythonExternalPlugin_EndToEnd_HostCallbacks_ConfigInvalid_AndCrashRecovery(t *testing.T) {
	repoRoot := pythonRepoRoot(t)
	pythonBin, pyPath := resolvePythonForE2E(t, repoRoot)
	t.Setenv("PYTHONPATH", pyPath)

	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })

	// Configure fake go-judge sidecar to verify real RunProcess + StageFile copy_in + copy_out_cached
	// and optionally pause on c2 so we observe live_progress from Python's ReportProgress callback!
	var (
		execMu         sync.Mutex
		execCases      []string
		pauseCase      string
		pausedCh       chan struct{}
		releasePauseCh chan struct{}
	)
	expectedOutputs := map[string][]byte{
		"c1": []byte("3\n"),
		"c2": []byte("42\n"),
	}
	gj.SetExecHandler(func(ctx context.Context, req *pb.Request, fs *fakegojudge.FileStore) (*pb.Response, error) {
		cmd := req.GetCmd()[0]
		caseID := ""
		if len(cmd.GetArgs()) >= 2 {
			caseID = cmd.GetArgs()[1]
		}
		execMu.Lock()
		execCases = append(execCases, caseID)
		shouldPause := pauseCase != "" && caseID == pauseCase
		pCh := pausedCh
		rCh := releasePauseCh
		execMu.Unlock()

		if shouldPause {
			close(pCh)
			select {
			case <-rCh:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		stdout := expectedOutputs[caseID]
		cachedID := fs.Add("cached.out", []byte("py-cached-"+caseID))
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Accepted,
					ExitStatus: 0,
					Time:       12_000_000,
					RunTime:    20_000_000,
					Memory:     8 * 1024 * 1024,
					Files:      map[string][]byte{"stdout": stdout},
					FileIDs:    map[string]string{"cached.out": cachedID},
				}.Build(),
			},
		}.Build(), nil
	})

	pluginsDir := t.TempDir()
	manifest := installPythonReferencePackage(t, repoRoot, pluginsDir, pythonBin)
	pluginID := manifest["plugin_id"].(string)
	version := manifest["version"].(string)

	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": manifest,
		"enabled":  true,
	}), http.StatusCreated, nil)

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-py-e2e"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{pluginID}
		cfg.GoJudgeAddr = gj.Addr()
		cfg.Capabilities = []string{"sandbox:precision_sandbox"}
	})

	// 1. Verify GetManifest() handshake succeeded and Judge Node advertises Python plugin capability.
	waitEventually(t, 10*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			Capabilities []string `json:"capabilities"`
			Plugins      []struct {
				PluginID string `json:"plugin_id"`
				Version  string `json:"version"`
			} `json:"plugins"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&summary)
		foundPlugin := false
		for _, p := range summary.Plugins {
			if p.PluginID == pluginID && p.Version == version {
				foundPlugin = true
				break
			}
		}
		return foundPlugin &&
			slices.Contains(summary.Capabilities, "plugin:"+pluginID+"@^1.0") &&
			slices.Contains(summary.Capabilities, "sandbox:precision_sandbox")
	})

	sup := nh.Node.PluginRegistry().ExternalSupervisorFor(pluginID, version)
	if sup == nil || sup.CurrentPID() <= 0 {
		t.Fatalf("expected live Python plugin supervisor and PID, got %v", sup)
	}

	// 2. ValidateProblem: repeated PROBLEM_CONFIG_INVALID MUST be rejected and NEVER trip circuit breaker!
	for i := 0; i < 4; i++ {
		var badProb struct {
			Problem struct{ ID string } `json:"problem"`
		}
		responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
			"title":          "Invalid Python Problem",
			"visibility":     "public",
			"plugin_id":      pluginID,
			"plugin_version": version,
			"draft_config":   map[string]any{"invalid_config": true},
		}), http.StatusCreated, &badProb)
		pubResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+badProb.Problem.ID+"/publish", nil)
		pubResp.Body.Close()
		if pubResp.StatusCode == http.StatusCreated {
			t.Fatalf("iteration %d: expected ValidateProblem PROBLEM_CONFIG_INVALID rejection", i)
		}
	}
	if st, errs := nh.Node.PluginRegistry().CircuitStats(pluginID, version); st != pluginhost.CircuitStateClosed || errs != 0 {
		t.Fatalf("PROBLEM_CONFIG_INVALID MUST NOT increment circuit breaker: state=%s errs=%d", st, errs)
	}

	// 3. Full staged_dag (Plan -> ExecuteUnit -> implicit Aggregate) + all HostService callbacks:
	//    StageFile, RunProcess, ReportProgress (verified via live_progress), and ExportArtifact (verified via Aggregate metrics).
	execMu.Lock()
	pauseCase = "c2"
	pausedCh = make(chan struct{})
	releasePauseCh = make(chan struct{})
	execMu.Unlock()

	validCases := []map[string]any{
		{"id": "c1", "input": "1 2\n", "expected": "3\n", "points": 50.0, "visibility": "public"},
		{"id": "c2", "input": "20 22\n", "expected": "42\n", "points": 50.0, "visibility": "public"},
	}
	probID := createAndPublishExtProblem(t, admin, "Python Staged DAG E2E", pluginID, version, map[string]any{
		"checker_mode": "token_ignore_ws",
		"batch_size":   2,
		"cases":        validCases,
	})
	evalID := submitExtAnswer(t, admin, probID)

	// Wait until c1 has finished (and reported progress) and c2 is paused inside fakegojudge.
	select {
	case <-pausedCh:
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for Python ExecuteUnit to reach case c2 in fakegojudge")
	}

	// Advance FakeClock so ProgressCoalescer flushes Python's ReportProgress -> verify live_progress on Panel!
	waitEventually(t, 5*time.Second, func() bool {
		h.Clock.Advance(250 * time.Millisecond)
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
		defer resp.Body.Close()
		var body struct {
			Evaluation struct {
				LiveProgress *stageddag.LiveProgressSnapshot `json:"live_progress"`
			} `json:"evaluation"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&body)
		lp := body.Evaluation.LiveProgress
		return lp != nil && lp.CompletedCases >= 1 && lp.TotalCases == 2
	})

	// Release c2 and verify Completed / Accepted report including ExportArtifact round-trip & FileHandle cleanup!
	close(releasePauseCh)
	execMu.Lock()
	pauseCase = ""
	execMu.Unlock()

	var fullEval struct {
		Evaluation struct {
			Status  string  `json:"status"`
			Verdict *string `json:"verdict"`
			Report  *struct {
				Verdict         string         `json:"verdict"`
				NormalizedScore float64        `json:"normalized_score"`
				Metrics         map[string]any `json:"metrics"`
				Stages          []struct {
					StageID  string `json:"stage_id"`
					CaseRuns []struct {
						CaseID          string `json:"case_id"`
						Verdict         string `json:"verdict"`
						DispatchAttempt int32  `json:"dispatch_attempt"`
						Note            string `json:"note"`
					} `json:"case_runs"`
				} `json:"stages"`
			} `json:"report"`
		} `json:"evaluation"`
	}
	waitEventually(t, 10*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		_ = json.NewDecoder(resp.Body).Decode(&fullEval)
		return fullEval.Evaluation.Status == "Completed" || fullEval.Evaluation.Status == "Failed"
	})
	if fullEval.Evaluation.Status != "Completed" || fullEval.Evaluation.Report == nil || fullEval.Evaluation.Report.Verdict != "Accepted" {
		t.Fatalf("expected Python staged_dag evaluation Completed/Accepted, got %+v", fullEval)
	}
	if fullEval.Evaluation.Report.NormalizedScore != 1.0 {
		t.Fatalf("expected normalized_score=1.0, got %v", fullEval.Evaluation.Report.NormalizedScore)
	}
	if len(fullEval.Evaluation.Report.Stages) != 1 || len(fullEval.Evaluation.Report.Stages[0].CaseRuns) != 2 {
		t.Fatalf("expected 1 stage with 2 case runs, got %+v", fullEval.Evaluation.Report.Stages)
	}
	if artCount, _ := fullEval.Evaluation.Report.Metrics["artifact_refs_received"].(float64); artCount < 1 {
		t.Fatalf("expected Aggregate to receive >=1 ExportArtifact ref, got metrics=%+v", fullEval.Evaluation.Report.Metrics)
	}
	// Verify Host Sandbox Broker cleaned up every FileHandle (1 StageFile + 2 copy_out_cached = 3).
	waitEventually(t, 5*time.Second, func() bool {
		return gj.FileStore().LiveCount() == 0 && len(gj.FileStore().DeletedIDs()) >= 3
	})

	// 4. Child process crash mid-flight -> automatic supervisor restart & Work Unit retry recovery!
	startedFile := filepath.Join(t.TempDir(), "py-started.pid")
	waitFile := filepath.Join(t.TempDir(), "py-proceed.flag")
	crashProbID := createAndPublishExtProblem(t, admin, "Python Crash Recovery", pluginID, version, map[string]any{
		"checker_mode": "token_ignore_ws",
		"batch_size":   2,
		"started_file": startedFile,
		"wait_file":    waitFile,
		"cases": []map[string]any{
			{"id": "c1", "input": "1 2\n", "expected": "3\n", "points": 100.0, "visibility": "public"},
		},
	})
	crashEvalID := submitExtAnswer(t, admin, crashProbID)

	var attempt1PID int
	waitEventually(t, 10*time.Second, func() bool {
		b, err := os.ReadFile(startedFile)
		if err != nil {
			return false
		}
		pid, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || pid <= 0 {
			return false
		}
		attempt1PID = pid
		return true
	})

	// Kill the live Python plugin child process mid-flight during ExecuteUnit!
	if proc, err := os.FindProcess(attempt1PID); err == nil {
		_ = proc.Kill()
	}

	waitEventually(t, 5*time.Second, func() bool {
		return sup.CurrentPID() == 0
	})
	if err := os.WriteFile(waitFile, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Advance FakeClock 1s to trigger exponential backoff restart of the Python child process.
	h.Clock.Advance(1 * time.Second)
	waitEventually(t, 10*time.Second, func() bool {
		return sup.CurrentPID() > 0 && sup.CurrentPID() != attempt1PID
	})
	// Advance FakeClock so Panel dispatches the retried ExecuteUnit immediately.
	h.Clock.Advance(250 * time.Millisecond)

	retriedEval := waitForEvaluationTerminal(t, admin, crashEvalID, 15*time.Second)
	if retriedEval.Evaluation.Status != "Completed" || retriedEval.Evaluation.Report == nil || retriedEval.Evaluation.Report.Verdict != "Accepted" {
		t.Fatalf("expected crashed Python Evaluation to retry and succeed, got %+v", retriedEval)
	}
	if gotAttempt := retriedEval.Evaluation.Report.Stages[0].CaseRuns[0].DispatchAttempt; gotAttempt < 2 {
		t.Fatalf("expected dispatch_attempt >= 2 after Python child crash retry, got %d", gotAttempt)
	}

	// 5. Graceful JudgeNode.Shutdown cleanly stops the Python child process with zero orphans!
	finalPID := sup.CurrentPID()
	if finalPID <= 0 {
		t.Fatalf("expected live Python child PID before shutdown, got %d", finalPID)
	}
	shutCtx, cancelShut := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancelShut()
	if err := nh.Node.Shutdown(shutCtx); err != nil {
		t.Fatalf("JudgeNode.Shutdown failed: %v", err)
	}
	waitEventually(t, 5*time.Second, func() bool {
		return !pluginhost.ProcessAlive(finalPID)
	})
}
