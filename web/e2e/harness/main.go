// Command harness boots a real, mock-free Simulsys full-stack environment for
// Playwright Chromium E2E tests:
//   - Isolated PostgreSQL 16+ database (created on startup, dropped on exit)
//   - Real simulsys-panel serving the real embedded offline SPA (internal/panel/webui/dist/)
//   - Bootstrapped plugins: builtin.objective, builtin.short_answer, plugin.oi_coding
//     (with web/report-viewer), plugin.reference_slots (with web/{problem-editor,answer-input,report-viewer} + add.wasm),
//     and plugin.reference_timeout (deterministic 5s handshake timeout test slot)
//   - In-process fakegojudge supporting standard C++/Python, interactive dual-process
//     execution with exported interactive-*.log, and a deterministic SystemError trigger
//   - Real simulsys-node with real supervised external plugin.oi_coding subprocess
package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/criyle/go-judge/pb"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	"simulsys/internal/node/broker"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	panelapp "simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	panelconfig "simulsys/internal/panel/config"
	"simulsys/internal/panel/webui"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/plugins/shortanswer"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/testkit/fakegojudge"
	"simulsys/plugins/oi_coding"
)

const (
	defaultTestDatabaseURL = "postgres://simulsys:simulsys@127.0.0.1:55432/simulsys_test?sslmode=disable"
	defaultAdminUser       = "admin"
	defaultAdminPass       = "AdminPass123!"
	defaultNodeName        = "e2e-node-1"
)

type readyPayload struct {
	Ready      bool   `json:"ready"`
	BaseURL    string `json:"base_url"`
	OpsURL     string `json:"ops_url"`
	NodeOpsURL string `json:"node_ops_url"`
	AdminUser  string `json:"admin_user"`
	AdminPass  string `json:"admin_pass"`
	NodeName   string `json:"node_name"`
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	slog.SetDefault(logger)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Also shut down cleanly when parent closes stdin (reliable cross-platform teardown on Windows).
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		_, _ = io.Copy(io.Discard, os.Stdin)
		cancel()
	}()

	if err := run(ctx, logger); err != nil {
		fmt.Fprintf(os.Stderr, "e2e-harness error: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, logger *slog.Logger) error {
	// 1. Verify the real offline SPA is embedded (not placeholder-only).
	if _, err := fs.Stat(webui.EmbeddedDistFS(), "index.html"); err != nil {
		return fmt.Errorf("embedded SPA dist/index.html missing (%v); run `pnpm -r build` first", err)
	}

	repoRoot, err := findRepoRoot()
	if err != nil {
		return err
	}

	// 2. Provision an isolated PostgreSQL 16+ database.
	adminDSN := strings.TrimSpace(os.Getenv("TEST_DATABASE_URL"))
	if adminDSN == "" {
		adminDSN = defaultTestDatabaseURL
	}
	dbName, dbDSN, err := createIsolatedDB(ctx, adminDSN)
	if err != nil {
		return err
	}
	defer func() {
		dropCtx, dropCancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer dropCancel()
		if err := dropIsolatedDB(dropCtx, adminDSN, dbName); err != nil {
			fmt.Fprintf(os.Stderr, "e2e-harness: drop db %s warning: %v\n", dbName, err)
		}
	}()

	// 3. Prepare temporary workspace for storage, Panel bootstrap plugins, and Node external plugins.
	tmpRoot, err := os.MkdirTemp("", "simulsys-e2e-*")
	if err != nil {
		return fmt.Errorf("create temp root: %w", err)
	}
	defer func() {
		blobstore.MakeTreeWritable(tmpRoot)
		_ = os.RemoveAll(tmpRoot)
	}()

	storageDir := filepath.Join(tmpRoot, "storage")
	bootstrapPluginsDir := filepath.Join(tmpRoot, "bootstrap-plugins")
	nodePluginsDir := filepath.Join(tmpRoot, "node-plugins")
	nodeWorkDir := filepath.Join(tmpRoot, "node-work")
	for _, d := range []string{storageDir, bootstrapPluginsDir, nodePluginsDir, nodeWorkDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}

	// 4. Build external simulsys-plugin-oi-coding binary and stage plugin packages.
	if err := stageOICodingPlugin(repoRoot, bootstrapPluginsDir, nodePluginsDir); err != nil {
		return err
	}
	refManifestBytes, err := stageReferencePlugin(repoRoot, bootstrapPluginsDir)
	if err != nil {
		return err
	}
	timeoutManifestBytes, err := stageTimeoutPlugin(bootstrapPluginsDir)
	if err != nil {
		return err
	}

	// 5. Start real simulsys-panel.
	enrollToken := "sim_enroll_" + randomHex(16)
	panelCfg := panelconfig.DefaultPanelConfig()
	panelCfg.DatabaseURL = dbDSN
	panelCfg.HTTPAddr = "127.0.0.1:0"
	panelCfg.ControlAddr = "127.0.0.1:0"
	panelCfg.OpsAddr = "127.0.0.1:0"
	panelCfg.StorageDir = storageDir
	panelCfg.LocalInsecureTransport = true
	panelCfg.BootstrapPluginsDir = bootstrapPluginsDir
	panelCfg.BootstrapEnrollmentToken = enrollToken
	panelCfg.BootstrapAdmin = panelconfig.BootstrapAdminConfig{
		Username:    defaultAdminUser,
		Email:       "admin@simulsys.local",
		DisplayName: "Admin",
		Password:    defaultAdminPass,
	}

	panel, err := panelapp.NewPanel(panelCfg, panelapp.WithLogger(logger))
	if err != nil {
		return fmt.Errorf("NewPanel: %w", err)
	}
	startPanelCtx, cancelPanelStart := context.WithTimeout(ctx, 30*time.Second)
	err = panel.Start(startPanelCtx)
	cancelPanelStart()
	if err != nil {
		return fmt.Errorf("panel.Start: %w", err)
	}
	defer func() {
		shutCtx, cancelShut := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelShut()
		_ = panel.Shutdown(shutCtx)
	}()

	// 6. Start in-process fakegojudge.
	gj, err := fakegojudge.Start("")
	if err != nil {
		return fmt.Errorf("start fakegojudge: %w", err)
	}
	defer func() { _ = gj.Close() }()
	gj.SetExecHandler(e2eFakeGoJudgeHandler())

	sidecarClient, err := broker.NewGRPCSidecarClient(gj.Addr())
	if err != nil {
		return fmt.Errorf("connect sidecar client: %w", err)
	}
	defer func() { _ = sidecarClient.Close() }()

	// 7. Start real simulsys-node with builtins + reference slots + external plugin.oi_coding.
	enabledPlugins := []string{
		"builtin.objective",
		"builtin.short_answer",
		oi_coding.PluginID,
		"plugin.reference_slots",
		"plugin.reference_timeout",
	}
	reg := pluginhost.NewRegistry(enabledPlugins)
	reg.RegisterAvailable(objective.New())
	reg.RegisterAvailable(shortanswer.New())
	reg.RegisterAvailable(newReferenceSlotsPlugin("plugin.reference_slots", refManifestBytes))
	reg.RegisterAvailable(newReferenceSlotsPlugin("plugin.reference_timeout", timeoutManifestBytes))

	nodeCfg := nodeconfig.DefaultNodeConfig()
	nodeCfg.DataDir = filepath.Join(storageDir, "datasets")
	nodeCfg.BlobsDir = filepath.Join(storageDir, "blobs")
	nodeCfg.StagingDir = filepath.Join(storageDir, "staging")
	nodeCfg.PanelAddr = panel.ControlAddr()
	nodeCfg.OpsAddr = "127.0.0.1:0"
	nodeCfg.WorkDir = nodeWorkDir
	nodeCfg.PluginsDir = nodePluginsDir
	nodeCfg.NodeName = defaultNodeName
	nodeCfg.EnrollmentToken = enrollToken
	nodeCfg.LocalInsecureTransport = true
	nodeCfg.EnabledPlugins = enabledPlugins
	nodeCfg.MinFreeDiskBytes = 1024
	nodeCfg.PoolCapacity = pool.Capacity{
		LightweightSlots:       8,
		IsolatedSingleSlots:    4,
		IsolatedSingleMemoryMB: 4096,
		HeavyParallelCPUCores:  4,
		HeavyParallelMemoryMB:  4096,
	}

	node, err := nodeapp.NewJudgeNode(
		nodeCfg,
		nodeapp.WithLogger(logger),
		nodeapp.WithPluginRegistry(reg),
		nodeapp.WithSidecarClient(sidecarClient),
		nodeapp.WithLanguageProbe(func() []string {
			return []string{"lang:cpp", "lang:c", "lang:python3"}
		}),
	)
	if err != nil {
		return fmt.Errorf("NewJudgeNode: %w", err)
	}
	startNodeCtx, cancelNodeStart := context.WithTimeout(ctx, 20*time.Second)
	err = node.Start(startNodeCtx)
	cancelNodeStart()
	if err != nil {
		return fmt.Errorf("node.Start: %w", err)
	}
	defer func() {
		shutCtx, cancelShut := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancelShut()
		_ = node.Shutdown(shutCtx)
	}()

	// Wait until Judge Node completes Connect handshake and reports telemetry.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if node.Agent().IsConnected() {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !node.Agent().IsConnected() {
		return errors.New("judge node did not complete Connect handshake within 15s")
	}

	// 8. Emit single-line readiness JSON on stdout.
	ready := readyPayload{
		Ready:      true,
		BaseURL:    "http://" + panel.HTTPAddr(),
		OpsURL:     "http://" + panel.OpsAddr(),
		NodeOpsURL: "http://" + node.OpsAddr(),
		AdminUser:  defaultAdminUser,
		AdminPass:  defaultAdminPass,
		NodeName:   defaultNodeName,
	}
	enc := json.NewEncoder(os.Stdout)
	if err := enc.Encode(ready); err != nil {
		return err
	}

	<-ctx.Done()
	return nil
}

func findRepoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("could not locate repo root containing go.mod")
		}
		dir = parent
	}
}

func createIsolatedDB(ctx context.Context, adminDSN string) (string, string, error) {
	connCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	adminConn, err := pgx.Connect(connCtx, adminDSN)
	if err != nil {
		return "", "", fmt.Errorf("connect PostgreSQL (%s): %w", adminDSN, err)
	}
	defer adminConn.Close(connCtx)

	var versionNum int
	if err := adminConn.QueryRow(connCtx, "SELECT current_setting('server_version_num')::int").Scan(&versionNum); err != nil {
		return "", "", fmt.Errorf("query server_version_num: %w", err)
	}
	if versionNum < 160000 {
		return "", "", fmt.Errorf("PostgreSQL 16+ required, got %d", versionNum)
	}

	dbName := "simulsys_e2e_" + randomHex(6)
	if _, err := adminConn.Exec(connCtx, "CREATE DATABASE "+pgx.Identifier{dbName}.Sanitize()); err != nil {
		return "", "", fmt.Errorf("CREATE DATABASE %s: %w", dbName, err)
	}

	u, err := url.Parse(adminDSN)
	if err != nil {
		return "", "", err
	}
	u.Path = "/" + dbName
	return dbName, u.String(), nil
}

func dropIsolatedDB(ctx context.Context, adminDSN, dbName string) error {
	adminConn, err := pgx.Connect(ctx, adminDSN)
	if err != nil {
		return err
	}
	defer adminConn.Close(ctx)

	_, _ = adminConn.Exec(ctx,
		"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()",
		dbName,
	)
	_, err = adminConn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{dbName}.Sanitize())
	return err
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func stageOICodingPlugin(repoRoot, bootstrapPluginsDir, nodePluginsDir string) error {
	binName := "simulsys-plugin-oi-coding"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}

	nodePkgDir := filepath.Join(nodePluginsDir, oi_coding.PluginID, oi_coding.PluginVersion)
	if err := os.MkdirAll(nodePkgDir, 0o755); err != nil {
		return err
	}
	binOut := filepath.Join(nodePkgDir, binName)
	buildCmd := exec.Command("go", "build", "-buildvcs=false", "-o", binOut, "./cmd/simulsys-plugin-oi-coding")
	buildCmd.Dir = repoRoot
	if raw, err := buildCmd.CombinedOutput(); err != nil {
		return fmt.Errorf("build simulsys-plugin-oi-coding: %w\n%s", err, string(raw))
	}

	if err := os.WriteFile(filepath.Join(nodePkgDir, "manifest.json"), oi_coding.ManifestJSON(), 0o644); err != nil {
		return err
	}
	rtBytes, _ := json.Marshal(map[string]any{
		"command":            "./" + binName,
		"args":               []string{},
		"env_allowlist":      []string{"PATH", oi_coding.EnvLanguagesConfig, oi_coding.EnvLanguagesJSON, oi_coding.EnvPython3Bin},
		"working_dir_policy": "package_dir",
		"startup_timeout_ms": 10000,
	})
	if err := os.WriteFile(filepath.Join(nodePkgDir, "runtime.json"), rtBytes, 0o644); err != nil {
		return err
	}

	// Stage manifest + web/report-viewer assets for Panel BootstrapPluginsDir.
	panelPkgDir := filepath.Join(bootstrapPluginsDir, oi_coding.PluginID, oi_coding.PluginVersion)
	if err := os.MkdirAll(panelPkgDir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(panelPkgDir, "manifest.json"), oi_coding.ManifestJSON(), 0o644); err != nil {
		return err
	}
	return copyDir(filepath.Join(repoRoot, "plugins", "oi_coding", "web"), filepath.Join(panelPkgDir, "web"))
}

func stageReferencePlugin(repoRoot, bootstrapPluginsDir string) ([]byte, error) {
	srcDir := filepath.Join(repoRoot, "testdata", "reference_plugin_package")
	manifestBytes, err := os.ReadFile(filepath.Join(srcDir, "manifest.json"))
	if err != nil {
		return nil, fmt.Errorf("read reference manifest: %w", err)
	}
	dstDir := filepath.Join(bootstrapPluginsDir, "plugin.reference_slots", "1.0.0")
	if err := copyDir(srcDir, dstDir); err != nil {
		return nil, err
	}
	return manifestBytes, nil
}

func stageTimeoutPlugin(bootstrapPluginsDir string) ([]byte, error) {
	manifest := map[string]any{
		"plugin_id":          "plugin.reference_timeout",
		"version":            "1.0.0",
		"plugin_api_version": "v1",
		"execution_mode":     "single_shot",
		"display_name":       "Reference Timeout Slot",
		"description":        "Deterministic 5s handshake timeout verification plugin (never emits READY).",
		"base_capabilities":  []string{"plugin:plugin.reference_timeout@^1.0"},
		"problem_config_schema": map[string]any{
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"type":                 "object",
			"required":             []string{"prompt_note", "max_points"},
			"additionalProperties": false,
			"properties": map[string]any{
				"prompt_note": map[string]any{"type": "string", "minLength": 1, "x-student-visible": true},
				"max_points":  map[string]any{"type": "integer", "minimum": 1, "maximum": 1000, "x-student-visible": true},
			},
		},
		"answer_payload_schema": map[string]any{
			"$schema":              "https://json-schema.org/draft/2020-12/schema",
			"type":                 "object",
			"required":             []string{"answer_text"},
			"additionalProperties": false,
			"properties": map[string]any{
				"answer_text": map[string]any{"type": "string", "minLength": 1},
			},
		},
		"ui_schema": map[string]any{
			"problem_editor": map[string]any{"widget": "form"},
			"answer_input":   map[string]any{"widget": "form", "workspace_layout": "split"},
			"report_viewer":  map[string]any{"widget": "grade_report"},
		},
		"ui_slots": map[string]any{
			"report_viewer": map[string]any{
				"entry":      "report-viewer/index.html",
				"mode":       "augment",
				"needs_wasm": false,
			},
		},
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, err
	}
	dstDir := filepath.Join(bootstrapPluginsDir, "plugin.reference_timeout", "1.0.0")
	webDir := filepath.Join(dstDir, "web", "report-viewer")
	if err := os.MkdirAll(webDir, 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dstDir, "manifest.json"), manifestBytes, 0o644); err != nil {
		return nil, err
	}
	// Minimal HTML that intentionally never establishes MessageChannel READY handshake -> triggers 5s timeout.
	timeoutHTML := `<!doctype html>
<html lang="zh-CN">
  <head><meta charset="UTF-8" /><title>Timeout Slot</title></head>
  <body><main data-testid="timeout-slot-stalled">Intentionally stalling READY handshake for 5s timeout E2E...</main></body>
</html>
`
	if err := os.WriteFile(filepath.Join(webDir, "index.html"), []byte(timeoutHTML), 0o644); err != nil {
		return nil, err
	}
	return manifestBytes, nil
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(target, raw, 0o644)
	})
}

// referenceSlotsPlugin is a lightweight in-process ProblemPluginService used by the E2E harness
// so submissions against plugin.reference_slots and plugin.reference_timeout execute end-to-end
// on the real Judge Node and produce real GradeReports with visible text artifacts.
type referenceSlotsPlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
	id           string
	manifestJSON []byte
}

var _ pluginhost.BuiltinPlugin = (*referenceSlotsPlugin)(nil)

func newReferenceSlotsPlugin(id string, manifestJSON []byte) *referenceSlotsPlugin {
	return &referenceSlotsPlugin{id: id, manifestJSON: manifestJSON}
}

func (p *referenceSlotsPlugin) PluginID() string           { return p.id }
func (p *referenceSlotsPlugin) Version() string            { return "1.0.0" }
func (p *referenceSlotsPlugin) PluginAPIVersion() string   { return "v1" }
func (p *referenceSlotsPlugin) ExecutionMode() string      { return "single_shot" }
func (p *referenceSlotsPlugin) BaseCapabilities() []string { return []string{"plugin:" + p.id + "@^1.0"} }

func (p *referenceSlotsPlugin) GetManifest(context.Context, *simulsysv1.GetManifestRequest) (*simulsysv1.GetManifestResponse, error) {
	return &simulsysv1.GetManifestResponse{ManifestJson: p.manifestJSON}, nil
}

func (p *referenceSlotsPlugin) ValidateProblem(_ context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	var cfg struct {
		PromptNote string `json:"prompt_note"`
		MaxPoints  int    `json:"max_points"`
	}
	if err := json.Unmarshal(req.GetProblemConfigJson(), &cfg); err != nil || strings.TrimSpace(cfg.PromptNote) == "" || cfg.MaxPoints < 1 {
		d := &simulsysv1.ValidationDiagnostic{
			Path:     "/prompt_note",
			Code:     "INVALID_REFERENCE_CONFIG",
			Message:  "prompt_note must be non-empty and max_points >= 1",
			Severity: "error",
		}
		return &simulsysv1.PluginValidateProblemResponse{
			Diagnostics: []*simulsysv1.ValidationDiagnostic{d},
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  d.Message,
			},
		}, nil
	}
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}
func (p *referenceSlotsPlugin) EvaluateSingleShot(_ context.Context, req *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	var ans struct {
		Content struct {
			AnswerText string `json:"answer_text"`
		} `json:"content"`
		AnswerText  string `json:"answer_text"`
		Attachments []any  `json:"attachments"`
	}
	_ = json.Unmarshal(req.GetAnswerPayloadJson(), &ans)
	answerText := ans.Content.AnswerText
	if answerText == "" {
		answerText = ans.AnswerText
	}

	verdict := gradereport.VerdictAccepted
	score := 1.0
	report := gradereport.GradeReport{
		Verdict:         &verdict,
		NormalizedScore: &score,
		Summary:         fmt.Sprintf("Reference evaluation accepted (answer_text=%q, attachments=%d)", answerText, len(ans.Attachments)),
		Stages: []gradereport.StageReport{
			{
				StageID: "reference",
				Kind:    "run",
				Verdict: verdict,
				CaseRuns: []gradereport.CaseRunReport{
					{
						CaseID:          "ref-check-1",
						Visibility:      gradereport.VisibilityPublic,
						Verdict:         verdict,
						DispatchAttempt: max(req.GetAttemptNo(), 1),
						Note:            "Reference answer verified",
					},
				},
			},
		},
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	return &simulsysv1.EvaluateSingleShotResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: raw,
	}, nil
}

// e2eFakeGoJudgeHandler simulates criyle/go-judge for standard C++/Python,
// dual-process interactive problems (emitting interactive-*.log), and a deterministic
// SystemError trigger when source code contains "FORCE_SYSTEM_ERROR".
func e2eFakeGoJudgeHandler() fakegojudge.ExecHandler {
	return func(_ context.Context, req *pb.Request, fs *fakegojudge.FileStore) (*pb.Response, error) {
		cmds := req.GetCmd()
		if len(cmds) == 0 {
			return nil, errors.New("empty cmd list")
		}
		if len(cmds) == 2 {
			return handleFakeInteractive(req, fs)
		}

		cmd := cmds[0]
		args := cmd.GetArgs()
		if len(args) == 0 {
			return nil, errors.New("empty args")
		}
		bin := args[0]

		if bin == "gcc" || bin == "g++" || (bin == "python3" && slices.Contains(args, "py_compile")) {
			return handleFakeCompile(req, cmd)
		}
		return handleFakeUserRun(req, cmd, fs)
	}
}

func handleFakeCompile(req *pb.Request, cmd *pb.Request_CmdType) (*pb.Response, error) {
	copyIn := cmd.GetCopyIn()
	if copyIn["checker.cpp"] != nil || copyIn["interactor.cpp"] != nil {
		outFiles := map[string][]byte{"stderr": nil, "stdout": nil}
		for _, co := range cmd.GetCopyOut() {
			outFiles[co.GetName()] = []byte("COMPILED-HELPER:" + co.GetName())
		}
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Accepted,
					ExitStatus: 0,
					Time:       15_000_000,
					RunTime:    20_000_000,
					Memory:     24 * 1024 * 1024,
					Files:      outFiles,
				}.Build(),
			},
		}.Build(), nil
	}

	var src []byte
	for _, k := range []string{"main.c", "main.cpp", "main.py"} {
		if f := copyIn[k]; f != nil {
			src = f.GetMemory().GetContent()
			break
		}
	}
	srcStr := string(src)
	if strings.Contains(srcStr, "FORCE_SYSTEM_ERROR") {
		return nil, status.Error(codes.Internal, "simulated go-judge sidecar internal failure (FORCE_SYSTEM_ERROR)")
	}
	if strings.Contains(srcStr, "SYNTAX_ERR") {
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_NonZeroExitStatus,
					ExitStatus: 1,
					Time:       10_000_000,
					RunTime:    12_000_000,
					Memory:     16 * 1024 * 1024,
					Files:      map[string][]byte{"stderr": []byte("main.cpp:1:1: error: simulated syntax error\n")},
				}.Build(),
			},
		}.Build(), nil
	}

	outFiles := map[string][]byte{"stderr": nil, "stdout": nil}
	for _, co := range cmd.GetCopyOut() {
		outFiles[co.GetName()] = append([]byte("BIN:"), src...)
	}
	return pb.Response_builder{
		RequestID: req.GetRequestID(),
		Results: []*pb.Response_Result{
			pb.Response_Result_builder{
				Status:     pb.Response_Result_Accepted,
				ExitStatus: 0,
				Time:       25_000_000,
				RunTime:    30_000_000,
				Memory:     48 * 1024 * 1024,
				Files:      outFiles,
			}.Build(),
		},
	}.Build(), nil
}

func handleFakeUserRun(req *pb.Request, cmd *pb.Request_CmdType, fs *fakegojudge.FileStore) (*pb.Response, error) {
	copyIn := cmd.GetCopyIn()
	var progBytes []byte
	for _, key := range []string{"main", "main.py"} {
		if f := copyIn[key]; f != nil {
			if f.WhichFile() == pb.Request_File_Cached_case {
				_, data, ok := fs.Get(f.GetCached().GetFileID())
				if !ok {
					return nil, errors.New("missing cached solution handle")
				}
				progBytes = data
			} else if f.WhichFile() == pb.Request_File_Memory_case {
				progBytes = f.GetMemory().GetContent()
			}
			break
		}
	}
	prog := string(progBytes)
	if strings.Contains(prog, "FORCE_SYSTEM_ERROR") {
		return nil, status.Error(codes.Internal, "simulated go-judge sidecar internal failure (FORCE_SYSTEM_ERROR)")
	}

	var stdinData string
	if len(cmd.GetFiles()) > 0 && cmd.GetFiles()[0].WhichFile() == pb.Request_File_Memory_case {
		stdinData = strings.TrimSpace(string(cmd.GetFiles()[0].GetMemory().GetContent()))
	}

	stdout := stdinData + "\n"
	if strings.Contains(prog, "WRONG_ANSWER") {
		stdout = "WRONG_OUTPUT\n"
	}
	return pb.Response_builder{
		RequestID: req.GetRequestID(),
		Results: []*pb.Response_Result{
			pb.Response_Result_builder{
				Status:     pb.Response_Result_Accepted,
				ExitStatus: 0,
				Time:       10_000_000,
				RunTime:    15_000_000,
				Memory:     8 * 1024 * 1024,
				Files:      map[string][]byte{"stdout": []byte(stdout), "stderr": nil},
			}.Build(),
		},
	}.Build(), nil
}

func handleFakeInteractive(req *pb.Request, fs *fakegojudge.FileStore) (*pb.Response, error) {
	userCmd := req.GetCmd()[0]
	var progBytes []byte
	for _, key := range []string{"main", "main.py"} {
		if f := userCmd.GetCopyIn()[key]; f != nil && f.WhichFile() == pb.Request_File_Cached_case {
			_, data, _ := fs.Get(f.GetCached().GetFileID())
			progBytes = data
			break
		}
	}
	prog := string(progBytes)
	if strings.Contains(prog, "FORCE_SYSTEM_ERROR") {
		return nil, status.Error(codes.Internal, "simulated go-judge interactive internal failure (FORCE_SYSTEM_ERROR)")
	}

	return pb.Response_builder{
		RequestID: req.GetRequestID(),
		Results: []*pb.Response_Result{
			pb.Response_Result_builder{
				Status:     pb.Response_Result_Accepted,
				ExitStatus: 0,
				Time:       12_000_000,
				RunTime:    20_000_000,
				Memory:     6 * 1024 * 1024,
				ExitOrder:  1,
			}.Build(),
			pb.Response_Result_builder{
				Status:     pb.Response_Result_Accepted,
				ExitStatus: 0,
				ExitOrder:  2,
				Files: map[string][]byte{
					"stderr":   []byte("ok guessed secret 42 in 3 queries\n"),
					"tout.txt": []byte("turn=1 ask=50 reply=HIGH\nturn=2 ask=25 reply=LOW\nturn=3 ask=42 reply=EXACT\n"),
				},
			}.Build(),
		},
	}.Build(), nil
}
