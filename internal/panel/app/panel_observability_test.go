package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	dto "github.com/prometheus/client_model/go"
	"github.com/prometheus/common/expfmt"
	"github.com/prometheus/common/model"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	"simulsys/internal/node/artifact"
	"simulsys/internal/node/broker"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/diskspace"
	"simulsys/internal/testkit"
	"simulsys/internal/testkit/fakegojudge"
)

var forbiddenMetricLabels = map[string]struct{}{
	"submission_id": {},
	"evaluation_id": {},
	"work_unit_id":  {},
	"problem_id":    {},
	"user_id":       {},
	"assessment_id": {},
	"lease_id":      {},
}

func scrapeMetricsWithToken(t *testing.T, baseOpsURL, token string) map[string]*dto.MetricFamily {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, baseOpsURL+"/metrics", nil)
	if err != nil {
		t.Fatalf("new /metrics request: %v", err)
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 5 * time.Second}).Do(req)
	if err != nil {
		t.Fatalf("GET %s/metrics failed: %v", baseOpsURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(resp.Body)
		t.Fatalf("GET %s/metrics returned %d: %s", baseOpsURL, resp.StatusCode, string(body))
	}
	parser := expfmt.NewTextParser(model.UTF8Validation)
	fams, err := parser.TextToMetricFamilies(resp.Body)
	if err != nil {
		t.Fatalf("parse metrics from %s/metrics: %v", baseOpsURL, err)
	}
	return fams
}

func assertLowCardinalityMetrics(t *testing.T, source string, fams map[string]*dto.MetricFamily) {
	t.Helper()
	for name, mf := range fams {
		for _, m := range mf.GetMetric() {
			for _, lp := range m.GetLabel() {
				if _, bad := forbiddenMetricLabels[lp.GetName()]; bad {
					t.Errorf("%s metric %q exports forbidden high-cardinality label %q=%q", source, name, lp.GetName(), lp.GetValue())
				}
			}
		}
	}
}

func findMetric(fams map[string]*dto.MetricFamily, name string, wantLabels map[string]string) *dto.Metric {
	mf, ok := fams[name]
	if !ok {
		return nil
	}
	for _, m := range mf.GetMetric() {
		matched := true
		for k, v := range wantLabels {
			found := false
			for _, lp := range m.GetLabel() {
				if lp.GetName() == k && lp.GetValue() == v {
					found = true
					break
				}
			}
			if !found {
				matched = false
				break
			}
		}
		if matched {
			return m
		}
	}
	return nil
}

func TestObservability_DualMetrics_LowCardinality_Auth_AndRealWorkloads(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping postgres observability integration test in -short mode")
	}

	const panelOpsToken = "panel-ops-secret-token-xyz"
	const nodeOpsToken = "node-ops-secret-token-abc"

	h := testkit.NewPanelHarness(t,
		testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
			cfg.OpsBearerToken = panelOpsToken
			cfg.DisableBackgroundGC = true
		}),
	)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)

	// 1. Verify Panel Ops Bearer Token auth on /metrics while /healthz and /readyz stay unauthenticated.
	for _, path := range []string{"/healthz", "/readyz"} {
		resp := h.OpsGET(t, path)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("Panel GET %s without token expected 200, got %d", path, resp.StatusCode)
		}
	}
	unauthMetrics := h.OpsGET(t, "/metrics")
	unauthMetrics.Body.Close()
	if unauthMetrics.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Panel GET /metrics without token expected 401, got %d", unauthMetrics.StatusCode)
	}
	wrongReq, _ := http.NewRequest(http.MethodGet, h.OpsURL()+"/metrics", nil)
	wrongReq.Header.Set("Authorization", "Bearer wrong-panel-token")
	wrongResp, err := (&http.Client{Timeout: 5 * time.Second}).Do(wrongReq)
	if err != nil {
		t.Fatalf("wrong token request failed: %v", err)
	}
	wrongResp.Body.Close()
	if wrongResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Panel GET /metrics with wrong token expected 401, got %d", wrongResp.StatusCode)
	}

	// 2. Start fake go-judge sidecar + real Judge Node with OpsBearerToken, builtin.objective, and external plugin.
	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })

	pluginsRoot := t.TempDir()
	installE2EPluginPackage(t, pluginsRoot, "plugin.ext_obs", "1.0.0", "single_shot", nil)

	const nodeFreeDisk = uint64(42 * 1024 * 1024 * 1024)
	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "obs-judge-node"
		cfg.OpsBearerToken = nodeOpsToken
		cfg.GoJudgeAddr = gj.Addr()
		cfg.PluginsDir = pluginsRoot
		cfg.EnabledPlugins = []string{"builtin.objective", "plugin.ext_obs"}
		cfg.Capabilities = []string{"sandbox:precision_sandbox", "lang:cpp"}
		cfg.BlobsDir = filepath.Join(h.StorageDir, "blobs")
	}, nodeapp.WithFreeDiskFunc(func(string) (uint64, error) {
		return nodeFreeDisk, nil
	}))

	// Verify Judge Node Ops Bearer Token auth on /metrics while /healthz and /readyz stay unauthenticated.
	for _, path := range []string{"/healthz", "/readyz"} {
		resp := nh.OpsGET(t, path)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("Node GET %s without token expected 200, got %d", path, resp.StatusCode)
		}
	}
	unauthNodeMetrics := nh.OpsGET(t, "/metrics")
	unauthNodeMetrics.Body.Close()
	if unauthNodeMetrics.StatusCode != http.StatusUnauthorized {
		t.Fatalf("Node GET /metrics without token expected 401, got %d", unauthNodeMetrics.StatusCode)
	}

	// 3. Publish and run a real objective evaluation so Panel evaluation & queue wait metrics increment.
	createdProb := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Observability Objective Problem",
		"statement_md":   "What is 2 + 2?",
		"visibility":     "public",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   validObjectiveDraftConfig("4"),
	}), http.StatusCreated)
	probID := createdProb["problem"].(map[string]any)["id"].(string)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated)

	evalID, _ := scheduleSubmit(t, admin, probID)
	waitBrokerCond(t, 5*time.Second, func() bool {
		ev := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil), http.StatusOK)
		return ev["evaluation"].(map[string]any)["status"] == "Completed"
	})

	// 4. Trigger a real BlobStore GC run on Panel so simulsys_blob_gc_runs_total{outcome="ok"} increments.
	gcResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil)
	gcResp.Body.Close()
	if gcResp.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/v1/admin/blobs/gc expected 200, got %d", gcResp.StatusCode)
	}

	// 5. Exercise real sandbox execution via Judge Node's Host Sandbox Broker (increments sandbox metrics).
	taskDir := t.TempDir()
	const testToken = "obs-task-token"
	if err := nh.Node.Broker().RegisterTask(broker.TaskRegistration{
		TaskToken:    testToken,
		LeaseID:      "obs-lease",
		EvaluationID: evalID,
		TaskWorkDir:  taskDir,
		Context:      context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask failed: %v", err)
	}
	t.Cleanup(func() { nh.Node.Broker().UnregisterTask(testToken) })

	if _, err := nh.Node.Broker().RunProcess(context.Background(), &simulsysv1.RunProcessRequest{
		TaskToken: testToken,
		Process: &simulsysv1.ProcessSpec{
			Name:           "obs-proc",
			SandboxProfile: "precision_sandbox",
			Argv:           []string{"/bin/echo", "ok"},
			CpuLimitMs:     1000,
			ClockLimitMs:   2000,
			MemoryLimitMb:  64,
		},
	}); err != nil {
		t.Fatalf("Broker.RunProcess failed: %v", err)
	}

	// 6. Exercise real cache hit (local BlobsDir) and cache miss (HTTP download) via Node's ArtifactManager.
	hitBytes := []byte("cached-blob-content")
	hitSum := sha256.Sum256(hitBytes)
	hitDigest := hex.EncodeToString(hitSum[:])
	hitPath := filepath.Join(h.StorageDir, "blobs", hitDigest[:2], hitDigest[2:4], hitDigest)
	if err := os.MkdirAll(filepath.Dir(hitPath), 0o755); err != nil {
		t.Fatalf("mkdir local blob dir: %v", err)
	}
	if err := os.WriteFile(hitPath, hitBytes, 0o644); err != nil {
		t.Fatalf("write local blob: %v", err)
	}
	matRes, err := nh.Node.ArtifactManager().MaterializeInputs(context.Background(), artifact.TaskSession{
		TaskToken:   testToken,
		NodeID:      nh.NodeID().String(),
		TaskWorkDir: taskDir,
	}, map[string]*simulsysv1.ArtifactRef{
		"local_hit": {
			Name:      "hit.bin",
			Sha256:    hitDigest,
			SizeBytes: int64(len(hitBytes)),
			Kind:      simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		},
	})
	if err != nil || matRes.LocalHits != 1 {
		t.Fatalf("expected 1 local cache hit, got res=%+v err=%v", matRes, err)
	}

	// Simulate cache miss via HTTP download using an in-process test server on a separate manager? No,
	// use Node's real ArtifactManager with a digest absent from local BlobsDir served by a tiny local HTTP server!
	missBytes := []byte("remote-blob-content")
	missSum := sha256.Sum256(missBytes)
	missDigest := hex.EncodeToString(missSum[:])
	missMux := http.NewServeMux()
	missMux.HandleFunc("GET /data/v1/nodes/{node_id}/blobs/{sha}", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(missBytes)
	})
	missSrv := httptest.NewServer(missMux)
	defer missSrv.Close()
	missRes, err := nh.Node.ArtifactManager().MaterializeInputs(context.Background(), artifact.TaskSession{
		TaskToken:       testToken,
		NodeID:          nh.NodeID().String(),
		TaskWorkDir:     t.TempDir(),
		DataBaseURL:     missSrv.URL,
		DataAccessToken: "sim_data_dummy",
	}, map[string]*simulsysv1.ArtifactRef{
		"remote_miss": {
			Name:      "miss.bin",
			Sha256:    missDigest,
			SizeBytes: int64(len(missBytes)),
			Kind:      simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		},
	})
	if err != nil || missRes.HTTPDownloads != 1 {
		t.Fatalf("expected 1 cache miss HTTP download, got res=%+v err=%v", missRes, err)
	}

	// 7. Exercise external plugin crash + restart + circuit breaker states (closed -> open -> half_open -> closed).
	sup := nh.Node.PluginRegistry().ExternalSupervisorFor("plugin.ext_obs", "1.0.0")
	if sup == nil {
		t.Fatal("expected ExternalSupervisor for plugin.ext_obs@1.0.0")
	}
	origPID := sup.CurrentPID()
	if origPID <= 0 {
		t.Fatalf("expected positive child PID, got %d", origPID)
	}
	if proc, err := os.FindProcess(origPID); err == nil {
		_ = proc.Kill()
	}
	waitBrokerCond(t, 5*time.Second, func() bool {
		h.Clock.Advance(2 * time.Second)
		return sup.RestartCount() >= 1 && sup.CurrentPID() > 0 && sup.CurrentPID() != origPID
	})

	// Drive circuit breaker to open (state=2), scrape, then half_open (state=1), scrape, then closed (state=0).
	for range pluginhost.DefaultCircuitOpenThreshold {
		nh.Node.PluginRegistry().RecordInfraFailure("plugin.ext_obs", "1.0.0", "PLUGIN_CRASH")
	}
	nodeFamsOpen := scrapeMetricsWithToken(t, nh.OpsURL(), nodeOpsToken)
	openMetric := findMetric(nodeFamsOpen, "simulsys_plugin_circuit_state", map[string]string{
		"plugin_id":      "plugin.ext_obs",
		"plugin_version": "1.0.0",
	})
	if openMetric == nil || openMetric.GetGauge().GetValue() != 2 {
		t.Fatalf("expected simulsys_plugin_circuit_state=2 (open), got %v", openMetric)
	}

	h.Clock.Advance(pluginhost.DefaultCircuitCooldown + time.Second)
	if !nh.Node.PluginRegistry().TryEnterHalfOpen("plugin.ext_obs", "1.0.0", true) {
		t.Fatal("expected TryEnterHalfOpen to succeed after cooldown")
	}
	nodeFamsHalf := scrapeMetricsWithToken(t, nh.OpsURL(), nodeOpsToken)
	halfMetric := findMetric(nodeFamsHalf, "simulsys_plugin_circuit_state", map[string]string{
		"plugin_id":      "plugin.ext_obs",
		"plugin_version": "1.0.0",
	})
	if halfMetric == nil || halfMetric.GetGauge().GetValue() != 1 {
		t.Fatalf("expected simulsys_plugin_circuit_state=1 (half_open), got %v", halfMetric)
	}
	nh.Node.PluginRegistry().RecordSuccess("plugin.ext_obs", "1.0.0")

	// 8. Scrape final Panel & Node /metrics and assert all exported metrics + low-cardinality guard.
	panelFams := scrapeMetricsWithToken(t, h.OpsURL(), panelOpsToken)
	nodeFams := scrapeMetricsWithToken(t, nh.OpsURL(), nodeOpsToken)

	assertLowCardinalityMetrics(t, "panel", panelFams)
	assertLowCardinalityMetrics(t, "node", nodeFams)

	// Verify zero leakage into global prometheus.DefaultGatherer.
	defaultFams, err := prometheus.DefaultGatherer.Gather()
	if err != nil {
		t.Fatalf("gather default registry: %v", err)
	}
	for _, mf := range defaultFams {
		if strings.HasPrefix(mf.GetName(), "simulsys_") {
			t.Fatalf("metric %q leaked into global DefaultRegisterer", mf.GetName())
		}
	}

	// Assert Panel metric families & values.
	if m := findMetric(panelFams, "simulsys_evaluations_total", map[string]string{"plugin_id": "builtin.objective", "verdict": "Accepted"}); m == nil || m.GetCounter().GetValue() < 1 {
		t.Fatalf("expected simulsys_evaluations_total{plugin_id=builtin.objective,verdict=Accepted} >= 1, got %v", m)
	}
	if m := findMetric(panelFams, "simulsys_evaluation_duration_seconds", map[string]string{"plugin_id": "builtin.objective"}); m == nil || m.GetHistogram().GetSampleCount() < 1 {
		t.Fatalf("expected simulsys_evaluation_duration_seconds sample_count >= 1, got %v", m)
	}
	if m := findMetric(panelFams, "simulsys_queue_wait_seconds", map[string]string{"execution_class": "lightweight"}); m == nil || m.GetHistogram().GetSampleCount() < 1 {
		t.Fatalf("expected simulsys_queue_wait_seconds{execution_class=lightweight} sample_count >= 1, got %v", m)
	}
	for _, cls := range []string{"lightweight", "isolated_single", "heavy_parallel"} {
		if m := findMetric(panelFams, "simulsys_queue_depth", map[string]string{"execution_class": cls}); m == nil {
			t.Fatalf("missing simulsys_queue_depth for execution_class=%s", cls)
		}
	}
	if m := findMetric(panelFams, "simulsys_node_online", map[string]string{"node_id": nh.NodeID().String(), "state": "active"}); m == nil || m.GetGauge().GetValue() != 1 {
		t.Fatalf("expected simulsys_node_online=1 for active node, got %v", m)
	}
	if m := findMetric(panelFams, "simulsys_node_credits_available", map[string]string{"node_id": nh.NodeID().String(), "execution_class": "lightweight"}); m == nil || m.GetGauge().GetValue() <= 0 {
		t.Fatalf("expected positive simulsys_node_credits_available for lightweight, got %v", m)
	}
	if m := findMetric(panelFams, "simulsys_node_credits_used", map[string]string{"node_id": nh.NodeID().String(), "execution_class": "lightweight"}); m == nil {
		t.Fatalf("missing simulsys_node_credits_used for lightweight")
	}
	if _, ok := panelFams["simulsys_pending_unmatchable_evaluations"]; !ok {
		t.Fatalf("missing simulsys_pending_unmatchable_evaluations")
	}
	if m := findMetric(panelFams, "simulsys_blob_gc_runs_total", map[string]string{"outcome": "ok"}); m == nil || m.GetCounter().GetValue() < 1 {
		t.Fatalf("expected simulsys_blob_gc_runs_total{outcome=ok} >= 1, got %v", m)
	}
	for _, dbMetric := range []string{"simulsys_db_pool_acquired_conns", "simulsys_db_pool_idle_conns", "simulsys_db_pool_total_conns", "simulsys_db_pool_max_conns"} {
		if _, ok := panelFams[dbMetric]; !ok {
			t.Fatalf("missing DB pool metric %q", dbMetric)
		}
	}

	// Assert Judge Node metric families & values.
	if m := findMetric(nodeFams, "simulsys_sandbox_executions_total", map[string]string{"sandbox_profile": "precision_sandbox", "outcome": "ok"}); m == nil || m.GetCounter().GetValue() < 1 {
		t.Fatalf("expected simulsys_sandbox_executions_total{precision_sandbox,ok} >= 1, got %v", m)
	}
	if m := findMetric(nodeFams, "simulsys_sandbox_duration_seconds", map[string]string{"sandbox_profile": "precision_sandbox"}); m == nil || m.GetHistogram().GetSampleCount() < 1 {
		t.Fatalf("expected simulsys_sandbox_duration_seconds sample_count >= 1, got %v", m)
	}
	if m := findMetric(nodeFams, "simulsys_cache_bytes_free", nil); m == nil || uint64(m.GetGauge().GetValue()) != nodeFreeDisk {
		t.Fatalf("expected simulsys_cache_bytes_free=%d, got %v", nodeFreeDisk, m)
	}
	if _, ok := nodeFams["simulsys_cache_bytes_used"]; !ok {
		t.Fatalf("missing simulsys_cache_bytes_used")
	}
	if m := findMetric(nodeFams, "simulsys_cache_hits_total", nil); m == nil || m.GetCounter().GetValue() < 1 {
		t.Fatalf("expected simulsys_cache_hits_total >= 1, got %v", m)
	}
	if m := findMetric(nodeFams, "simulsys_cache_misses_total", nil); m == nil || m.GetCounter().GetValue() < 1 {
		t.Fatalf("expected simulsys_cache_misses_total >= 1, got %v", m)
	}
	if m := findMetric(nodeFams, "simulsys_plugin_restarts_total", map[string]string{"plugin_id": "plugin.ext_obs", "plugin_version": "1.0.0"}); m == nil || m.GetCounter().GetValue() < 1 {
		t.Fatalf("expected simulsys_plugin_restarts_total >= 1, got %v", m)
	}
	if m := findMetric(nodeFams, "simulsys_plugin_circuit_state", map[string]string{"plugin_id": "plugin.ext_obs", "plugin_version": "1.0.0"}); m == nil || m.GetGauge().GetValue() != 0 {
		t.Fatalf("expected simulsys_plugin_circuit_state=0 (closed) after recovery, got %v", m)
	}
}

type failDeleteBlobStore struct {
	blobstore.BlobStore
	failDelete atomic.Bool
}

func (f *failDeleteBlobStore) Delete(ctx context.Context, sha256 string) error {
	if f.failDelete.Load() {
		return errors.New("injected disk delete I/O failure")
	}
	return f.BlobStore.Delete(ctx, sha256)
}

func TestObservability_OpsStatus_Queues_AndFifthRedFlag_SelfHealing(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping postgres observability OpsStatus test in -short mode")
	}

	var (
		diskMu    sync.Mutex
		diskStats = diskspace.Stats{
			FreeBytes:  50 * (1 << 30), // 50 GiB
			TotalBytes: 100 * (1 << 30),
		}
	)
	setDisk := func(free, total uint64) {
		diskMu.Lock()
		diskStats = diskspace.Stats{FreeBytes: free, TotalBytes: total}
		diskMu.Unlock()
	}

	rawStorageDir := t.TempDir()
	lfs, err := blobstore.NewLocalFS(rawStorageDir)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	failStore := &failDeleteBlobStore{BlobStore: lfs}

	h := testkit.NewPanelHarness(t,
		testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
			cfg.StorageDir = rawStorageDir
			cfg.DisableBackgroundGC = true
			cfg.MinFreeStorageBytes = 1 << 30 // 1 GiB
		}),
		testkit.WithPanelOptions(
			app.WithBlobBackend(failStore),
			app.WithFreeDiskFunc(func(string) (diskspace.Stats, error) {
				diskMu.Lock()
				defer diskMu.Unlock()
				return diskStats, nil
			}),
		),
	)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)

	// Start a temporary node only to publish the problem, then shut it down so subsequent submission stays queued.
	fix := scheduleFixtureFor(h, admin)
	tempNode := fix.node(t, "temp-validator")
	probID := fix.publish(t, admin)
	tempNode.Close()

	// Enqueue a submission with no compatible online node -> populates queues.lightweight & unmatchable counter.
	scheduleSubmit(t, admin, probID)
	waitBrokerCond(t, 3*time.Second, func() bool {
		return h.Panel.Scheduler().QueueSnapshot()[store.ExecutionClassLightweight].Depth >= 1
	})
	h.Clock.Advance(35 * time.Second)

	fetchOps := func() map[string]any {
		t.Helper()
		return scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/admin/ops/status", nil), http.StatusOK)
	}

	// 1. Healthy storage (50 GiB / 100 GiB), GC never run, 1 queued lightweight task waiting >= 35s.
	ops1 := fetchOps()
	for _, existingKey := range []string{"online_nodes", "draining_nodes", "revoked_nodes", "offline_nodes", "total_capacity", "available_credits", "red_flags"} {
		if _, ok := ops1[existingKey]; !ok {
			t.Fatalf("OpsStatus missing existing field %q", existingKey)
		}
	}
	queues := ops1["queues"].(map[string]any)
	lwQueue := queues["lightweight"].(map[string]any)
	if lwQueue["depth"].(float64) < 1 || lwQueue["oldest_wait_seconds"].(float64) < 35 {
		t.Fatalf("expected lightweight queue depth>=1 and oldest_wait_seconds>=35, got %+v", lwQueue)
	}
	for _, cls := range []string{"isolated_single", "heavy_parallel"} {
		if _, ok := queues[cls]; !ok {
			t.Fatalf("OpsStatus.queues missing class %q", cls)
		}
	}
	rf1 := ops1["red_flags"].(map[string]any)
	if rf1["panel_storage_low_space"].(bool) || rf1["blob_gc_failing"].(bool) {
		t.Fatalf("expected both 5th red flags false initially, got %+v", rf1)
	}
	if uint64(ops1["storage_free_bytes"].(float64)) != 50*(1<<30) || ops1["storage_free_percent"].(float64) != 50.0 {
		t.Fatalf("unexpected storage space fields: bytes=%v pct=%v", ops1["storage_free_bytes"], ops1["storage_free_percent"])
	}

	// Verify Panel /metrics reflects simulsys_pending_unmatchable_evaluations >= 1 and simulsys_queue_depth{lightweight} >= 1.
	h.Panel.Scheduler().DispatchOnce(context.Background())
	pFams := scrapeMetricsWithToken(t, h.OpsURL(), "")
	if m := findMetric(pFams, "simulsys_pending_unmatchable_evaluations", nil); m == nil || m.GetGauge().GetValue() < 1 {
		t.Fatalf("expected simulsys_pending_unmatchable_evaluations >= 1, got %v", m)
	}
	if m := findMetric(pFams, "simulsys_queue_depth", map[string]string{"execution_class": "lightweight"}); m == nil || m.GetGauge().GetValue() < 1 {
		t.Fatalf("expected simulsys_queue_depth{lightweight} >= 1, got %v", m)
	}

	// 2. Trigger panel_storage_low_space by dropping below 1 GiB bytes.
	setDisk(512*(1<<20), 100*(1<<30)) // 512 MiB
	rfLowBytes := fetchOps()["red_flags"].(map[string]any)
	if !rfLowBytes["panel_storage_low_space"].(bool) {
		t.Fatalf("expected panel_storage_low_space=true when free < 1 GiB, got %+v", rfLowBytes)
	}

	// Trigger panel_storage_low_space by dropping below 10% even when > 1 GiB (5 GiB / 100 GiB = 5%).
	setDisk(5*(1<<30), 100*(1<<30))
	rfLowPct := fetchOps()["red_flags"].(map[string]any)
	if !rfLowPct["panel_storage_low_space"].(bool) {
		t.Fatalf("expected panel_storage_low_space=true when free < 10%%, got %+v", rfLowPct)
	}

	// Recover storage space -> panel_storage_low_space self-heals to false.
	setDisk(50*(1<<30), 100*(1<<30))
	rfRecovered := fetchOps()["red_flags"].(map[string]any)
	if rfRecovered["panel_storage_low_space"].(bool) {
		t.Fatalf("expected panel_storage_low_space=false after recovery, got %+v", rfRecovered)
	}

	// 3. Trigger blob_gc_failing: put an unreferenced orphan blob, advance past grace period, fail Delete twice.
	if _, err := h.Panel.BlobService().PutBlob(context.Background(), bytes.NewReader([]byte("orphan-gc-blob")), blobstore.PutOptions{
		MediaType: "application/octet-stream",
		MaxSize:   1024,
	}); err != nil {
		t.Fatalf("PutBlob orphan: %v", err)
	}
	h.Clock.Advance(config.DefaultGCGracePeriod + 2*time.Minute)

	failStore.failDelete.Store(true)
	// 1st failure: consecutive_failures == 1 -> blob_gc_failing stays false.
	if _, err := h.Panel.BlobGC().RunSweep(context.Background()); err != nil {
		t.Fatalf("RunSweep 1 unexpected fatal error: %v", err)
	}
	opsGC1 := fetchOps()
	gc1 := opsGC1["blob_gc"].(map[string]any)
	if gc1["last_outcome"] != "error" || gc1["consecutive_failures"].(float64) != 1 || opsGC1["red_flags"].(map[string]any)["blob_gc_failing"].(bool) {
		t.Fatalf("after 1st GC failure expected consecutive=1 and red_flag=false, got gc=%+v rf=%+v", gc1, opsGC1["red_flags"])
	}

	// 2nd consecutive failure -> blob_gc_failing flips to true!
	if _, err := h.Panel.BlobGC().RunSweep(context.Background()); err != nil {
		t.Fatalf("RunSweep 2 unexpected fatal error: %v", err)
	}
	opsGC2 := fetchOps()
	gc2 := opsGC2["blob_gc"].(map[string]any)
	if gc2["last_outcome"] != "error" || gc2["consecutive_failures"].(float64) != 2 || !opsGC2["red_flags"].(map[string]any)["blob_gc_failing"].(bool) {
		t.Fatalf("after 2nd GC failure expected consecutive=2 and blob_gc_failing=true, got gc=%+v rf=%+v", gc2, opsGC2["red_flags"])
	}
	pFamsErr := scrapeMetricsWithToken(t, h.OpsURL(), "")
	if m := findMetric(pFamsErr, "simulsys_blob_gc_runs_total", map[string]string{"outcome": "error"}); m == nil || m.GetCounter().GetValue() != 2 {
		t.Fatalf("expected simulsys_blob_gc_runs_total{outcome=error}==2, got %v", m)
	}

	// Allow delete to succeed -> 1 successful GC run clears consecutive_failures to 0 and turns off blob_gc_failing!
	failStore.failDelete.Store(false)
	if _, err := h.Panel.BlobGC().RunSweep(context.Background()); err != nil {
		t.Fatalf("RunSweep recovery failed: %v", err)
	}
	opsGC3 := fetchOps()
	gc3 := opsGC3["blob_gc"].(map[string]any)
	if gc3["last_outcome"] != "ok" || gc3["consecutive_failures"].(float64) != 0 || opsGC3["red_flags"].(map[string]any)["blob_gc_failing"].(bool) {
		t.Fatalf("after GC recovery expected ok/0/false, got gc=%+v rf=%+v", gc3, opsGC3["red_flags"])
	}
}

func TestObservability_AdminWorkUnitsTimeline_OverflowDownload_AndThreeTierRedaction(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping postgres admin diagnostics timeline test in -short mode")
	}

	fix := newScheduleFixture(t)
	node := fix.node(t, "diag-fault-node")
	defer node.Close()

	// Create an Instructor (Problem Maintainer) and a Student.
	createUser := func(username, role string) (*testkit.CookieClient, string) {
		resp := scheduleJSON(t, fix.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
			"users": []map[string]any{{
				"username":     username,
				"email":        username + "@simulsys.local",
				"display_name": username,
				"password":     "UserPass123!",
				"global_role":  role,
			}},
		}), http.StatusCreated)
		_ = resp
		client := fix.h.Login(t, username, "UserPass123!")
		me := scheduleJSON(t, client.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil), http.StatusOK)
		return client, me["user"].(map[string]any)["id"].(string)
	}

	maintainer, _ := createUser("diag_maintainer", "instructor")
	student, _ := createUser("diag_student", "student")

	probID := fix.publish(t, maintainer)
	evalID, subID := scheduleSubmit(t, student, probID)

	// Wait for dispatch, then report a non-retryable failure with > 16 KiB stderr_tail containing secrets.
	req := scheduleReceive(t, fix.dispatches)
	const secretNodeCred = "sim_node_secret_do_not_leak_999"
	const secretBearer = "Bearer top_secret_jwt_value_888"
	hugeStderr := "fatal plugin crash: token=" + secretNodeCred + " auth=" + secretBearer + "\n" + strings.Repeat("stack-frame-line-0123456789\n", 800)

	scheduleReport(t, node, &simulsysv1.WorkUnitCompleted{
		LeaseId:    req.GetLeaseId(),
		SeqNo:      1,
		WorkUnitId: req.GetWorkUnitId(),
		AttemptNo:  req.GetAttemptNo(),
		Succeeded:  false,
		Error: &simulsysv1.StructuredError{
			Code:       simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_UNSPECIFIED,
			Category:   "PLUGIN_CRASH",
			Message:    "plugin crashed with " + secretNodeCred,
			StderrTail: hugeStderr,
		},
	})
	_ = scheduleReceive(t, fix.acks)

	timelinePath := "/api/v1/admin/evaluations/" + evalID + "/work-units"

	// 1. Access control: unauthenticated -> 401; Student -> 403; Maintainer -> 403; Admin -> 200.
	unauthResp := fix.h.RawRequest(t, http.MethodGet, timelinePath, nil, nil, nil)
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated timeline expected 401, got %d", unauthResp.StatusCode)
	}
	for name, client := range map[string]*testkit.CookieClient{"student": student, "maintainer": maintainer} {
		resp := client.DoJSON(t, http.MethodGet, timelinePath, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s timeline expected 403, got %d", name, resp.StatusCode)
		}
	}

	// 2. Admin reads timeline and verifies fields + redacted diagnostic_summary + overflow ArtifactRef.
	timeline := scheduleJSON(t, fix.admin.DoJSON(t, http.MethodGet, timelinePath, nil), http.StatusOK)
	if timeline["evaluation_id"] != evalID || timeline["submission_id"] != subID {
		t.Fatalf("unexpected timeline envelope IDs: %+v", timeline)
	}
	wus := timeline["work_units"].([]any)
	if len(wus) != 1 {
		t.Fatalf("expected 1 work unit in timeline, got %d", len(wus))
	}
	wu := wus[0].(map[string]any)
	if wu["work_unit_id"] != req.GetWorkUnitId() ||
		wu["kind"] != store.WorkUnitKindSingleShot ||
		wu["execution_class"] != store.ExecutionClassLightweight ||
		wu["status"] != store.WorkUnitStatusFailed ||
		wu["attempt_no"].(float64) != 1 ||
		wu["node_id"] == nil || wu["lease_id"] == nil ||
		wu["dispatched_at"] == nil || wu["finished_at"] == nil {
		t.Fatalf("incomplete work unit timeline item: %+v", wu)
	}
	rawTimelineBytes, _ := json.Marshal(wu)
	if strings.Contains(string(rawTimelineBytes), secretNodeCred) || strings.Contains(string(rawTimelineBytes), "top_secret_jwt_value_888") {
		t.Fatalf("raw secret leaked in timeline diagnostic_summary: %s", string(rawTimelineBytes))
	}

	overflowArt, ok := wu["diagnostic_overflow_artifact"].(map[string]any)
	if !ok || overflowArt == nil {
		t.Fatalf("expected diagnostic_overflow_artifact for >16KiB diagnostic, got %+v", wu)
	}
	downloadURL := overflowArt["download_url"].(string)
	if !strings.HasPrefix(downloadURL, "/data/v1/submissions/"+subID+"/artifacts/") {
		t.Fatalf("unexpected diagnostic overflow download_url: %q", downloadURL)
	}
	if overflowArt["purpose"] != store.BlobOwnerDiagnosticOverflow || overflowArt["expires_at"] == nil {
		t.Fatalf("unexpected diagnostic_overflow_artifact metadata: %+v", overflowArt)
	}

	// 3. Data-plane download of diagnostic_overflow: Admin -> 200 (redacted), Maintainer -> 403, Student -> 403.
	adminDL := fix.admin.DoJSON(t, http.MethodGet, downloadURL, nil)
	adminDLBody, _ := io.ReadAll(adminDL.Body)
	adminDL.Body.Close()
	if adminDL.StatusCode != http.StatusOK {
		t.Fatalf("Admin download of diagnostic_overflow expected 200, got %d: %s", adminDL.StatusCode, string(adminDLBody))
	}
	if strings.Contains(string(adminDLBody), secretNodeCred) || strings.Contains(string(adminDLBody), "top_secret_jwt_value_888") {
		t.Fatalf("raw secret leaked in diagnostic_overflow artifact payload")
	}
	if !strings.Contains(string(adminDLBody), "stack-frame-line-0123456789") {
		t.Fatalf("expected full diagnostic overflow payload to contain stderr tail")
	}

	for name, client := range map[string]*testkit.CookieClient{"maintainer": maintainer, "student": student} {
		resp := client.DoJSON(t, http.MethodGet, downloadURL, nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("%s download of diagnostic_overflow expected 403, got %d", name, resp.StatusCode)
		}
	}

	// 4. Verify 3-tier redaction on GET /api/v1/evaluations/{eval_id} stays intact.
	stuEval := scheduleJSON(t, student.DoJSON(t, http.MethodGet, evalRoute+evalID, nil), http.StatusOK)["evaluation"].(map[string]any)
	stuDiag := stuEval["diagnostic_summary"].(map[string]any)
	if _, hasErrCat := stuDiag["error_category"]; hasErrCat {
		t.Fatalf("Tier 3 Student must NOT receive internal error_category, got %+v", stuDiag)
	}
	maintEval := scheduleJSON(t, maintainer.DoJSON(t, http.MethodGet, evalRoute+evalID, nil), http.StatusOK)["evaluation"].(map[string]any)
	maintDiag := maintEval["diagnostic_summary"].(map[string]any)
	if maintDiag["error_category"] != "PLUGIN_CRASH" {
		t.Fatalf("Tier 2 Maintainer expected error_category=PLUGIN_CRASH, got %+v", maintDiag)
	}
	if _, hasStderr := maintDiag["stderr_tail"]; hasStderr {
		t.Fatalf("Tier 2 Maintainer must NOT receive stderr_tail on PLUGIN_CRASH, got %+v", maintDiag)
	}
	adminEval := scheduleJSON(t, fix.admin.DoJSON(t, http.MethodGet, evalRoute+evalID, nil), http.StatusOK)["evaluation"].(map[string]any)
	adminDiag := adminEval["diagnostic_summary"].(map[string]any)
	if adminDiag["error_category"] != "PLUGIN_CRASH" || adminDiag["stderr_tail"] == nil {
		t.Fatalf("Tier 1 Admin expected full diagnostic with stderr_tail, got %+v", adminDiag)
	}

	// 5. Advance clock past 14-day diagnostic_overflow TTL -> Admin download returns 403 & timeline omits artifact ref.
	fix.h.Clock.Advance(blobstore.DefaultDiagnosticOverflowTTL + time.Minute)
	adminAfterTTL := fix.h.Login(t, fix.h.AdminUsername, fix.h.AdminPassword)
	expiredDL := adminAfterTTL.DoJSON(t, http.MethodGet, downloadURL, nil)
	expiredDL.Body.Close()
	if expiredDL.StatusCode != http.StatusForbidden {
		t.Fatalf("expired diagnostic_overflow download expected 403, got %d", expiredDL.StatusCode)
	}
	timelineAfterTTL := scheduleJSON(t, adminAfterTTL.DoJSON(t, http.MethodGet, timelinePath, nil), http.StatusOK)
	wuAfterTTL := timelineAfterTTL["work_units"].([]any)[0].(map[string]any)
	if wuAfterTTL["diagnostic_overflow_artifact"] != nil {
		t.Fatalf("expected expired diagnostic_overflow_artifact to be omitted after 14d TTL, got %+v", wuAfterTTL["diagnostic_overflow_artifact"])
	}
}
