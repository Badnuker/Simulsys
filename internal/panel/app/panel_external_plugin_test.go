package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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

	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/redact"
	"simulsys/internal/testkit"
)

var (
	e2eExtPluginOnce sync.Once
	e2eExtPluginBin  string
	e2eExtPluginErr  error
)

func buildE2EExtPluginBinary(t *testing.T) string {
	t.Helper()
	e2eExtPluginOnce.Do(func() {
		dir, err := os.MkdirTemp("", "simulsys-e2e-extplugin-*")
		if err != nil {
			e2eExtPluginErr = err
			return
		}
		binName := "extplugin"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		out := filepath.Join(dir, binName)
		cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, "../../testkit/extplugin")
		if raw, err := cmd.CombinedOutput(); err != nil {
			e2eExtPluginErr = errors.New("build extplugin failed: " + err.Error() + "\n" + string(raw))
			return
		}
		e2eExtPluginBin = out
	})
	if e2eExtPluginErr != nil {
		t.Fatal(e2eExtPluginErr)
	}
	return e2eExtPluginBin
}

func externalPluginManifest(pluginID, version, mode string) map[string]any {
	parts := strings.Split(version, ".")
	capStr := "plugin:" + pluginID + "@^" + parts[0] + "." + parts[1]
	return map[string]any{
		"plugin_id":          pluginID,
		"version":            version,
		"plugin_api_version": "v1",
		"execution_mode":     mode,
		"display_name":       "External Test Plugin " + pluginID,
		"base_capabilities":  []string{capStr},
		"problem_config_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
		"answer_payload_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
	}
}

func installE2EPluginPackage(t *testing.T, pluginsDir, pluginID, version, mode string, extraArgs []string) {
	t.Helper()
	binSrc := buildE2EExtPluginBinary(t)
	pkgDir := filepath.Join(pluginsDir, pluginID, version)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "plugin"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	rawBin, err := os.ReadFile(binSrc)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, binName), rawBin, 0o755); err != nil {
		t.Fatal(err)
	}
	manifestBytes, _ := json.Marshal(externalPluginManifest(pluginID, version, mode))
	if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		t.Fatal(err)
	}
	rtBytes, _ := json.Marshal(map[string]any{
		"command":            "./" + binName,
		"args":               extraArgs,
		"env_allowlist":      []string{"PATH"},
		"working_dir_policy": "package_dir",
		"startup_timeout_ms": 10000,
	})
	if err := os.WriteFile(filepath.Join(pkgDir, "runtime.json"), rtBytes, 0o644); err != nil {
		t.Fatal(err)
	}
}

type threadSafeLogBuf struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *threadSafeLogBuf) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *threadSafeLogBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func registerExternalManifest(t *testing.T, admin *testkit.CookieClient, pluginID, version, mode string) {
	t.Helper()
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": externalPluginManifest(pluginID, version, mode),
		"enabled":  true,
	}), http.StatusCreated, nil)
}

func createAndPublishExtProblem(t *testing.T, admin *testkit.CookieClient, title, pluginID, version string, draftConfig map[string]any) string {
	t.Helper()
	var created struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          title,
		"visibility":     "public",
		"plugin_id":      pluginID,
		"plugin_version": version,
		"draft_config":   draftConfig,
	}), http.StatusCreated, &created)
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+created.Problem.ID+"/publish", nil), http.StatusCreated, nil)
	return created.Problem.ID
}

func submitExtAnswer(t *testing.T, admin *testkit.CookieClient, problemID string) string {
	t.Helper()
	var created struct {
		Evaluation struct {
			ID string `json:"id"`
		} `json:"evaluation"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "v1",
			"content":        map[string]any{"answer": "ok"},
			"attachments":    []any{},
		},
	}), http.StatusCreated, &created)
	return created.Evaluation.ID
}

type evalViewResp struct {
	Evaluation struct {
		ID      string  `json:"id"`
		Status  string  `json:"status"`
		Verdict *string `json:"verdict"`
		Report  *struct {
			Verdict string `json:"verdict"`
			Stages  []struct {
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

func waitForEvaluationTerminal(t *testing.T, client *testkit.CookieClient, evalID string, timeout time.Duration) evalViewResp {
	t.Helper()
	var out evalViewResp
	waitEventually(t, timeout, func() bool {
		resp := client.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return false
		}
		return out.Evaluation.Status == "Completed" || out.Evaluation.Status == "Failed" || out.Evaluation.Status == "Canceled"
	})
	return out
}

func TestPanel_ExternalPlugin_ExplicitEnable_TamperReject_MultiMajor_AndStagedDAG(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	pluginsDir := t.TempDir()
	// Install packages:
	// - ext.multi: 1.1.0, 1.2.0 (major 1 -> highest 1.2.0 selected), 2.0.0 (major 2 -> coexists!)
	// - ext.dag: 1.0.0 (staged_dag)
	// - ext.tamper: 1.0.0 (GetManifest tampered to 9.9.9 -> MUST be rejected & killed!)
	installE2EPluginPackage(t, pluginsDir, "ext.multi", "1.1.0", "single_shot", nil)
	installE2EPluginPackage(t, pluginsDir, "ext.multi", "1.2.0", "single_shot", nil)
	installE2EPluginPackage(t, pluginsDir, "ext.multi", "2.0.0", "single_shot", nil)
	installE2EPluginPackage(t, pluginsDir, "ext.dag", "1.0.0", "staged_dag", nil)
	installE2EPluginPackage(t, pluginsDir, "ext.tamper", "1.0.0", "single_shot", []string{"--tamper-version=9.9.9"})

	registerExternalManifest(t, admin, "ext.multi", "1.2.0", "single_shot")
	registerExternalManifest(t, admin, "ext.multi", "2.0.0", "single_shot")
	registerExternalManifest(t, admin, "ext.dag", "1.0.0", "staged_dag")
	registerExternalManifest(t, admin, "ext.tamper", "1.0.0", "single_shot")

	// 1. Before explicit enablement: Judge Node with PluginsDir set but EnabledPlugins=nil MUST NOT start or advertise any external plugin.
	nodeDisabled := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-ext-disabled"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = nil
	})
	waitEventually(t, 5*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
			Plugins         []any    `json:"plugins"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&summary)
		return summary.OnlineNodeCount == 1 && len(summary.Plugins) == 0 && len(summary.Capabilities) == 0
	})
	// Attempt to publish ext.multi@1.2.0 before enabling -> MUST fail (503 no eligible validation node).
	var draftMulti1 struct {
		Problem struct{ ID string } `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Multi v1", "visibility": "public", "plugin_id": "ext.multi", "plugin_version": "1.2.0", "draft_config": map[string]any{"tag": "v1"},
	}), http.StatusCreated, &draftMulti1)
	pubBefore := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+draftMulti1.Problem.ID+"/publish", nil)
	pubBefore.Body.Close()
	if pubBefore.StatusCode == http.StatusCreated {
		t.Fatal("expected publish to fail before external plugin is explicitly enabled on any Judge Node")
	}
	_ = nodeDisabled

	// 2. Start Judge Node WITH explicit EnabledPlugins = [ext.multi, ext.dag, ext.tamper].
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-ext-enabled"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{"ext.multi", "ext.dag", "ext.tamper"}
	})

	// Verify capabilities/summary advertises ext.multi@1.2.0, ext.multi@2.0.0, ext.dag@1.0.0 — NOT 1.1.0 and NOT tampered ext.tamper!
	waitEventually(t, 5*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
			Plugins         []struct {
				PluginID string `json:"plugin_id"`
				Version  string `json:"version"`
			} `json:"plugins"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&summary)
		if summary.OnlineNodeCount < 2 {
			return false
		}
		var keys []string
		for _, p := range summary.Plugins {
			keys = append(keys, p.PluginID+"@"+p.Version)
		}
		if slices.Contains(keys, "ext.multi@1.1.0") || slices.Contains(keys, "ext.tamper@1.0.0") {
			t.Errorf("unexpected lower-minor or tampered plugin advertised: %v", keys)
			return true
		}
		return slices.Contains(keys, "ext.multi@1.2.0") &&
			slices.Contains(keys, "ext.multi@2.0.0") &&
			slices.Contains(keys, "ext.dag@1.0.0")
	})

	// 3. Multi-major routing: publish & submit to BOTH ext.multi@1.2.0 AND ext.multi@2.0.0 concurrently!
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+draftMulti1.Problem.ID+"/publish", nil), http.StatusCreated, nil)
	probMulti2 := createAndPublishExtProblem(t, admin, "Multi v2", "ext.multi", "2.0.0", map[string]any{"tag": "v2"})

	eval1 := waitForEvaluationTerminal(t, admin, submitExtAnswer(t, admin, draftMulti1.Problem.ID), 10*time.Second)
	eval2 := waitForEvaluationTerminal(t, admin, submitExtAnswer(t, admin, probMulti2), 10*time.Second)
	if eval1.Evaluation.Status != "Completed" || eval1.Evaluation.Report == nil || eval1.Evaluation.Report.Stages[0].CaseRuns[0].CaseID != "ext.multi@1.2.0" {
		t.Fatalf("expected major 1 routed to ext.multi@1.2.0, got %+v", eval1)
	}
	if eval2.Evaluation.Status != "Completed" || eval2.Evaluation.Report == nil || eval2.Evaluation.Report.Stages[0].CaseRuns[0].CaseID != "ext.multi@2.0.0" {
		t.Fatalf("expected major 2 routed to ext.multi@2.0.0, got %+v", eval2)
	}
	if eval1.Evaluation.Report.Stages[0].CaseRuns[0].Note == "" || eval1.Evaluation.Report.Stages[0].CaseRuns[0].Note == eval2.Evaluation.Report.Stages[0].CaseRuns[0].Note {
		t.Fatalf("expected distinct processes for major 1 vs major 2, got notes: %q vs %q",
			eval1.Evaluation.Report.Stages[0].CaseRuns[0].Note, eval2.Evaluation.Report.Stages[0].CaseRuns[0].Note)
	}

	// 4. Staged DAG full pipeline (Plan -> ExecuteUnit -> Aggregate) through real external plugin process!
	probDAG := createAndPublishExtProblem(t, admin, "External Staged DAG", "ext.dag", "1.0.0", map[string]any{})
	evalDAG := waitForEvaluationTerminal(t, admin, submitExtAnswer(t, admin, probDAG), 10*time.Second)
	if evalDAG.Evaluation.Status != "Completed" || evalDAG.Evaluation.Report == nil || evalDAG.Evaluation.Report.Verdict != "Accepted" {
		t.Fatalf("expected staged_dag external plugin Accepted, got %+v", evalDAG)
	}
	if evalDAG.Evaluation.Report.Stages[0].CaseRuns[0].CaseID != "dag-ext.dag@1.0.0" {
		t.Fatalf("unexpected staged_dag case_id: %+v", evalDAG.Evaluation.Report)
	}
}

func TestPanel_ExternalPlugin_CrashRetry_CircuitBreakerSelfHeal_ConfigInvalid_Logs_AndZeroOrphans(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	pluginsDir := t.TempDir()
	grandchildFile := filepath.Join(t.TempDir(), "grandchild.pid")
	installE2EPluginPackage(t, pluginsDir, "ext.resilient", "1.0.0", "single_shot",
		[]string{"--grandchild-pid-file=" + grandchildFile})
	registerExternalManifest(t, admin, "ext.resilient", "1.0.0", "single_shot")

	var logBuf threadSafeLogBuf
	nodeLogger := slog.New(slog.NewJSONHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-ext-resilient"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{"ext.resilient"}
	}, nodeapp.WithLogger(nodeLogger))

	sup := nh.Node.PluginRegistry().ExternalSupervisorFor("ext.resilient", "1.0.0")
	if sup == nil {
		t.Fatal("expected ExternalSupervisor for ext.resilient@1.0.0")
	}

	// 1. Repeated PROBLEM_CONFIG_INVALID (5 times) MUST NEVER open circuit breaker!
	for i := 0; i < 5; i++ {
		var badProb struct {
			Problem struct{ ID string } `json:"problem"`
		}
		responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
			"title": "Bad config", "visibility": "public", "plugin_id": "ext.resilient", "plugin_version": "1.0.0",
			"draft_config": map[string]any{"invalid_config": true},
		}), http.StatusCreated, &badProb)
		pubResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+badProb.Problem.ID+"/publish", nil)
		pubResp.Body.Close()
		if pubResp.StatusCode == http.StatusCreated {
			t.Fatalf("iteration %d: expected PROBLEM_CONFIG_INVALID publish rejection", i)
		}
	}
	if st, errs := nh.Node.PluginRegistry().CircuitStats("ext.resilient", "1.0.0"); st != pluginhost.CircuitStateClosed || errs != 0 {
		t.Fatalf("PROBLEM_CONFIG_INVALID MUST NOT increment circuit breaker: state=%s errs=%d", st, errs)
	}

	// 2. Log redaction & 4KB truncation verified on real JudgeNode slog output!
	probLog := createAndPublishExtProblem(t, admin, "Log test", "ext.resilient", "1.0.0", map[string]any{"log_secrets": true})
	evalLog := waitForEvaluationTerminal(t, admin, submitExtAnswer(t, admin, probLog), 10*time.Second)
	if evalLog.Evaluation.Status != "Completed" {
		t.Fatalf("expected Completed log test eval, got %+v", evalLog)
	}
	waitEventually(t, 3*time.Second, func() bool {
		s := logBuf.String()
		return strings.Contains(s, redact.RedactedPlaceholder) && strings.Contains(s, `"truncated":true`)
	})
	logs := logBuf.String()
	for _, secret := range []string{"sim_node_supersecret123", "sim_data_tok999", "secret-jwt-xyz", "hunter2"} {
		if strings.Contains(logs, secret) {
			t.Fatalf("secret %q leaked into JudgeNode slog output:\n%s", secret, logs)
		}
	}

	// 3. Kill live plugin child process mid-flight -> in-flight Evaluation automatically retries & succeeds (dispatch_attempt >= 2)!
	startedFile := filepath.Join(t.TempDir(), "eval-started.pid")
	waitFile := filepath.Join(t.TempDir(), "eval-proceed.flag")
	probCrash := createAndPublishExtProblem(t, admin, "Crash retry test", "ext.resilient", "1.0.0", map[string]any{
		"started_file": startedFile,
		"wait_file":    waitFile,
	})
	crashEvalID := submitExtAnswer(t, admin, probCrash)

	var attempt1PID int
	waitEventually(t, 5*time.Second, func() bool {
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

	// Kill attempt #1's live OS process while EvaluateSingleShot is blocked waiting on waitFile!
	if proc, err := os.FindProcess(attempt1PID); err == nil {
		_ = proc.Kill()
	}

	// Wait for supervisor to notice crash, then allow attempt #2 to complete and advance FakeClock 1s to restart plugin!
	waitEventually(t, 3*time.Second, func() bool {
		return sup.CurrentPID() == 0
	})
	if err := os.WriteFile(waitFile, []byte("go"), 0o600); err != nil {
		t.Fatal(err)
	}
	h.Clock.Advance(1 * time.Second)
	waitEventually(t, 5*time.Second, func() bool {
		return sup.CurrentPID() > 0 && sup.CurrentPID() != attempt1PID
	})
	// Advance 250ms so Panel's Scheduler dispatches the retried Work Unit immediately.
	h.Clock.Advance(250 * time.Millisecond)

	retriedEval := waitForEvaluationTerminal(t, admin, crashEvalID, 10*time.Second)
	if retriedEval.Evaluation.Status != "Completed" || retriedEval.Evaluation.Report == nil || retriedEval.Evaluation.Report.Verdict != "Accepted" {
		t.Fatalf("expected crashed Evaluation to retry and succeed, got %+v", retriedEval)
	}
	if gotAttempt := retriedEval.Evaluation.Report.Stages[0].CaseRuns[0].DispatchAttempt; gotAttempt < 2 {
		t.Fatalf("expected dispatch_attempt >= 2 after plugin crash retry, got %d", gotAttempt)
	}

	// Publish probe problem BEFORE opening the breaker so the Evaluation itself acts as the single half_open probe!
	probProbe := createAndPublishExtProblem(t, admin, "Self-heal probe", "ext.resilient", "1.0.0", map[string]any{})

	// 4. 3 consecutive crashes -> circuit opens -> urgent heartbeat removes capability & reports open in OpsStatus
	//    -> 30s cooldown + SERVING -> half_open -> single probe succeeds -> closed & capability re-advertised!
	for i := 1; i <= 3; i++ {
		pid := sup.CurrentPID()
		if pid <= 0 {
			t.Fatalf("crash %d: expected running plugin process", i)
		}
		if proc, err := os.FindProcess(pid); err == nil {
			_ = proc.Kill()
		}
		wantErrs := i
		waitEventually(t, 3*time.Second, func() bool {
			_, errs := nh.Node.PluginRegistry().CircuitStats("ext.resilient", "1.0.0")
			return errs >= wantErrs && sup.CurrentPID() == 0
		})
		if i < 3 {
			// Advance backoff (1s after crash 1, 2s after crash 2) to respawn before next crash.
			h.Clock.Advance(time.Duration(1<<(i-1)) * time.Second)
			waitEventually(t, 5*time.Second, func() bool { return sup.CurrentPID() > 0 })
		}
	}

	// Verify Panel IMMEDIATELY reflects circuit open & capability removed!
	waitEventually(t, 5*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/ops/status", nil)
		defer resp.Body.Close()
		var ops struct {
			RedFlags struct {
				OpenCircuitPlugins []string `json:"open_circuit_plugins"`
			} `json:"red_flags"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&ops)

		capResp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer capResp.Body.Close()
		var caps struct {
			Capabilities []string `json:"capabilities"`
		}
		_ = json.NewDecoder(capResp.Body).Decode(&caps)

		return len(ops.RedFlags.OpenCircuitPlugins) == 1 &&
			strings.Contains(ops.RedFlags.OpenCircuitPlugins[0], "ext.resilient@1.0.0") &&
			!slices.Contains(caps.Capabilities, "plugin:ext.resilient@^1.0")
	})

	// Advance 30s cooldown -> restarts (after 4s) & health SERVING -> half_open -> capability re-advertised!
	h.Clock.Advance(30 * time.Second)
	waitEventually(t, 5*time.Second, func() bool {
		st, _ := nh.Node.PluginRegistry().CircuitStats("ext.resilient", "1.0.0")
		if st != pluginhost.CircuitStateHalfOpen {
			return false
		}
		capResp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer capResp.Body.Close()
		var caps struct {
			Capabilities []string `json:"capabilities"`
		}
		_ = json.NewDecoder(capResp.Body).Decode(&caps)
		return slices.Contains(caps.Capabilities, "plugin:ext.resilient@^1.0")
	})

	// Single probe Evaluation succeeds -> self-heals to closed & clears OpsStatus red flag!
	probeEval := waitForEvaluationTerminal(t, admin, submitExtAnswer(t, admin, probProbe), 10*time.Second)
	if probeEval.Evaluation.Status != "Completed" {
		t.Fatalf("expected self-heal probe Accepted, got %+v", probeEval)
	}
	waitEventually(t, 5*time.Second, func() bool {
		st, errs := nh.Node.PluginRegistry().CircuitStats("ext.resilient", "1.0.0")
		if st != pluginhost.CircuitStateClosed || errs != 0 {
			return false
		}
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/ops/status", nil)
		defer resp.Body.Close()
		var ops struct {
			RedFlags struct {
				OpenCircuitPlugins []string `json:"open_circuit_plugins"`
			} `json:"red_flags"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&ops)
		return len(ops.RedFlags.OpenCircuitPlugins) == 0
	})

	// 5. Graceful JudgeNode.Shutdown leaves ZERO leftover child or grandchild processes!
	finalPluginPID := sup.CurrentPID()
	var grandchildPID int
	if b, err := os.ReadFile(grandchildFile); err == nil {
		grandchildPID, _ = strconv.Atoi(strings.TrimSpace(string(b)))
	}
	if finalPluginPID <= 0 || grandchildPID <= 0 {
		t.Fatalf("expected live plugin PID (%d) and grandchild PID (%d) before Shutdown", finalPluginPID, grandchildPID)
	}

	shutCtx, cancelShut := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancelShut()
	if err := nh.Node.Shutdown(shutCtx); err != nil {
		t.Fatalf("JudgeNode.Shutdown failed: %v", err)
	}
	waitEventually(t, 3*time.Second, func() bool {
		return !pluginhost.ProcessAlive(finalPluginPID) && !pluginhost.ProcessAlive(grandchildPID)
	})
}
