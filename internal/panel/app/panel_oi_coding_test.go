package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/criyle/go-judge/pb"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pool"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/testkit"
	"simulsys/internal/testkit/fakegojudge"
	"simulsys/plugins/oi_coding"
)

var (
	oiPluginBinOnce sync.Once
	oiPluginBinPath string
	oiPluginBinErr  error
)

func buildOICodingPluginBinary(t *testing.T) string {
	t.Helper()
	oiPluginBinOnce.Do(func() {
		dir, err := os.MkdirTemp("", "simulsys-e2e-oi-coding-*")
		if err != nil {
			oiPluginBinErr = err
			return
		}
		binName := "simulsys-plugin-oi-coding"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		out := filepath.Join(dir, binName)
		cmd := exec.Command("go", "build", "-buildvcs=false", "-o", out, "../../../cmd/simulsys-plugin-oi-coding")
		if raw, err := cmd.CombinedOutput(); err != nil {
			oiPluginBinErr = errors.New("build simulsys-plugin-oi-coding failed: " + err.Error() + "\n" + string(raw))
			return
		}
		oiPluginBinPath = out
	})
	if oiPluginBinErr != nil {
		t.Fatal(oiPluginBinErr)
	}
	return oiPluginBinPath
}

func installOICodingPluginPackage(t *testing.T, pluginsDir string) {
	t.Helper()
	binSrc := buildOICodingPluginBinary(t)
	pkgDir := filepath.Join(pluginsDir, oi_coding.PluginID, oi_coding.PluginVersion)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	binName := "simulsys-plugin-oi-coding"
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
	if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), oi_coding.ManifestJSON(), 0o644); err != nil {
		t.Fatal(err)
	}
	rtBytes, _ := json.Marshal(map[string]any{
		"command":            "./" + binName,
		"args":               []string{},
		"env_allowlist":      []string{"PATH", oi_coding.EnvLanguagesConfig, oi_coding.EnvLanguagesJSON, oi_coding.EnvPython3Bin},
		"working_dir_policy": "package_dir",
		"startup_timeout_ms": 10000,
	})
	if err := os.WriteFile(filepath.Join(pkgDir, "runtime.json"), rtBytes, 0o644); err != nil {
		t.Fatal(err)
	}
}

func registerOICodingManifest(t *testing.T, admin *testkit.CookieClient) {
	t.Helper()
	var manifestObj map[string]any
	if err := json.Unmarshal(oi_coding.ManifestJSON(), &manifestObj); err != nil {
		t.Fatalf("unmarshal oi_coding manifest: %v", err)
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": manifestObj,
		"enabled":  true,
	}), http.StatusCreated, nil)
}

func uploadOIDataset(t *testing.T, h *testkit.PanelHarness, actor *testkit.CookieClient, problemID string, files map[string]string) string {
	t.Helper()
	root := "/api/v1/problems/" + problemID
	var current struct {
		Problem struct {
			Version int64 `json:"draft_version"`
		} `json:"problem"`
	}
	responseJSON(t, actor.DoJSON(t, http.MethodGet, root, nil), http.StatusOK, &current)
	url := h.BaseURL() + root + "/dataset?expected_draft_version=" + strconv.FormatInt(current.Problem.Version, 10)
	resp := doRawDataReq(t, http.MethodPost, url, buildTestTar(t, files), map[string]string{
		httpapi.CSRFHeaderName: actor.CSRFToken,
		"Content-Type":         "application/x-tar",
	}, []*http.Cookie{actor.SessionCookie, actor.CSRFCookie})
	var out struct {
		DatasetDigest string `json:"dataset_digest"`
	}
	responseJSON(t, resp, http.StatusCreated, &out)
	return out.DatasetDigest
}

func submitOICode(t *testing.T, actor *testkit.CookieClient, problemID, lang, code string) (evalID, subID string) {
	t.Helper()
	var created struct {
		Submission struct {
			ID string `json:"id"`
		} `json:"submission"`
		Evaluation struct {
			ID string `json:"id"`
		} `json:"evaluation"`
	}
	responseJSON(t, actor.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "v1",
			"content": map[string]any{
				"language":    lang,
				"source_code": code,
			},
			"attachments": []any{},
		},
	}), http.StatusCreated, &created)
	return created.Evaluation.ID, created.Submission.ID
}

type oiEvalDetail struct {
	Evaluation struct {
		ID      string                   `json:"id"`
		Status  string                   `json:"status"`
		Verdict *string                  `json:"verdict"`
		Report  *gradereport.GradeReport `json:"report"`
	} `json:"evaluation"`
}

func waitForOIEval(t *testing.T, client *testkit.CookieClient, evalID string, timeout time.Duration) oiEvalDetail {
	t.Helper()
	var out oiEvalDetail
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

// oiFakeExecState records sandbox assertions and drives deterministic fakegojudge behavior for OI E2E tests.
type oiFakeExecState struct {
	mu                   sync.Mutex
	sawExtraGrader       bool
	sawInjectedTestlib   bool
	sawPyCompile         bool
	sawFileIO            bool
	sawBidirectionalPipe bool
	caseExecCount        atomic.Int32
	slowCaseStarted      chan struct{}
	releaseSlowCase      chan struct{}
}

func (st *oiFakeExecState) handler() fakegojudge.ExecHandler {
	return func(ctx context.Context, req *pb.Request, fs *fakegojudge.FileStore) (*pb.Response, error) {
		cmds := req.GetCmd()

		// 1. Interactive dual-process RunProcessGroup.
		if len(cmds) == 2 {
			return st.handleInteractive(ctx, req, fs)
		}

		cmd := cmds[0]
		args := cmd.GetArgs()
		if len(args) == 0 {
			return nil, errors.New("empty args")
		}
		bin := args[0]

		// Verify ONLINE_JUDGE=1 is always injected.
		if !slices.Contains(cmd.GetEnv(), "ONLINE_JUDGE=1") {
			return nil, errors.New("missing ONLINE_JUDGE=1 in sandbox env")
		}

		// 2. Compilation (gcc / g++ / py_compile).
		if bin == "gcc" || bin == "g++" || (bin == "python3" && slices.Contains(args, "py_compile")) {
			return st.handleCompile(req, cmd)
		}

		// 3. Custom testlib.h SPJ checker.
		if bin == "./checker" {
			return st.handleChecker(req, cmd)
		}

		// 4. User execution (./main or python3 main.py).
		return st.handleUserRun(ctx, req, cmd, fs)
	}
}

func (st *oiFakeExecState) handleCompile(req *pb.Request, cmd *pb.Request_CmdType) (*pb.Response, error) {
	args := cmd.GetArgs()
	bin := args[0]
	copyIn := cmd.GetCopyIn()

	// Ensure -static is never forced on C/C++.
	if (bin == "gcc" || bin == "g++") && slices.Contains(args, "-static") {
		return nil, errors.New("unexpected -static flag in compile command")
	}

	// Detect checker / interactor compilation vs user solution compilation.
	if copyIn["checker.cpp"] != nil || copyIn["interactor.cpp"] != nil {
		if tl := copyIn["testlib.h"]; tl != nil && len(tl.GetMemory().GetContent()) > 0 {
			st.mu.Lock()
			st.sawInjectedTestlib = true
			st.mu.Unlock()
		}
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
					Time:       20_000_000,
					RunTime:    25_000_000,
					Memory:     32 * 1024 * 1024,
					Files:      outFiles,
				}.Build(),
			},
		}.Build(), nil
	}

	// User solution compile.
	if bin == "python3" {
		st.mu.Lock()
		st.sawPyCompile = true
		st.mu.Unlock()
	}
	if copyIn["grader.h"] != nil && slices.Contains(args, "grader.cpp") {
		st.mu.Lock()
		st.sawExtraGrader = true
		st.mu.Unlock()
	}

	var src []byte
	for _, k := range []string{"main.c", "main.cpp", "main.py"} {
		if f := copyIn[k]; f != nil {
			src = f.GetMemory().GetContent()
			break
		}
	}
	srcStr := string(src)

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
					Files: map[string][]byte{
						"stderr": []byte("/tmp/secret-node-host/main.cpp:1:1: error: simulated syntax error\n"),
					},
				}.Build(),
			},
		}.Build(), nil
	}

	outFiles := map[string][]byte{"stderr": nil, "stdout": nil}
	for _, co := range cmd.GetCopyOut() {
		// Embed source markers inside the simulated binary bytes.
		outFiles[co.GetName()] = append([]byte("BIN:"), src...)
	}
	return pb.Response_builder{
		RequestID: req.GetRequestID(),
		Results: []*pb.Response_Result{
			pb.Response_Result_builder{
				Status:     pb.Response_Result_Accepted,
				ExitStatus: 0,
				Time:       30_000_000,
				RunTime:    40_000_000,
				Memory:     64 * 1024 * 1024,
				Files:      outFiles,
			}.Build(),
		},
	}.Build(), nil
}

func (st *oiFakeExecState) handleUserRun(ctx context.Context, req *pb.Request, cmd *pb.Request_CmdType, fs *fakegojudge.FileStore) (*pb.Response, error) {
	st.caseExecCount.Add(1)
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

	// Read test input from either file I/O copy_in or stdin.
	var inputData string
	var fileOutName string
	for _, co := range cmd.GetCopyOut() {
		fileOutName = co.GetName()
	}
	if fileOutName != "" {
		st.mu.Lock()
		st.sawFileIO = true
		st.mu.Unlock()
		for k, f := range copyIn {
			if k != "main" && k != "main.py" && f.WhichFile() == pb.Request_File_Memory_case {
				inputData = strings.TrimSpace(string(f.GetMemory().GetContent()))
			}
		}
	} else if len(cmd.GetFiles()) > 0 && cmd.GetFiles()[0].WhichFile() == pb.Request_File_Memory_case {
		inputData = strings.TrimSpace(string(cmd.GetFiles()[0].GetMemory().GetContent()))
	}

	// Support cross-node fail_fast_group test: block slow case until canceled or released.
	if strings.Contains(prog, "SLOW_ON_"+inputData) {
		if st.slowCaseStarted != nil {
			select {
			case st.slowCaseStarted <- struct{}{}:
			default:
			}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-st.releaseSlowCase:
		}
	}

	makeRes := func(status pb.Response_Result_StatusType, exitCode int32, outText string) *pb.Response {
		outFiles := map[string][]byte{"stderr": nil}
		if fileOutName != "" {
			outFiles[fileOutName] = []byte(outText)
			outFiles["stdout"] = nil
		} else {
			outFiles["stdout"] = []byte(outText)
		}
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     status,
					ExitStatus: exitCode,
					Time:       15_000_000,
					RunTime:    20_000_000,
					Memory:     8 * 1024 * 1024,
					Files:      outFiles,
				}.Build(),
			},
		}.Build()
	}

	switch {
	case strings.Contains(prog, "MODE:TLE"):
		return makeRes(pb.Response_Result_TimeLimitExceeded, 0, ""), nil
	case strings.Contains(prog, "MODE:MLE"):
		return makeRes(pb.Response_Result_MemoryLimitExceeded, 0, ""), nil
	case strings.Contains(prog, "MODE:OLE"):
		return makeRes(pb.Response_Result_OutputLimitExceeded, 0, ""), nil
	case strings.Contains(prog, "MODE:RE"):
		return makeRes(pb.Response_Result_Signalled, 11, ""), nil
	case strings.Contains(prog, "FAIL_ON_"+inputData):
		return makeRes(pb.Response_Result_Accepted, 0, "WRONG\n"), nil
	case strings.Contains(prog, "MODE:WA"):
		return makeRes(pb.Response_Result_Accepted, 0, "WRONG\n"), nil
	case strings.Contains(prog, "MODE:SPJ_PARTIAL"):
		return makeRes(pb.Response_Result_Accepted, 0, "PARTIAL_060\n"), nil
	default:
		// Echo "OK:<inputData>\n" (which matches our dataset expected outputs).
		return makeRes(pb.Response_Result_Accepted, 0, "OK:"+inputData+"\n"), nil
	}
}

func (st *oiFakeExecState) handleChecker(req *pb.Request, cmd *pb.Request_CmdType) (*pb.Response, error) {
	userOut := ""
	if f := cmd.GetCopyIn()["user.out"]; f != nil {
		userOut = strings.TrimSpace(string(f.GetMemory().GetContent()))
	}
	switch {
	case userOut == "PARTIAL_060":
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_NonZeroExitStatus,
					ExitStatus: 7,
					Files:      map[string][]byte{"stderr": []byte("points 0.60 close enough\n")},
				}.Build(),
			},
		}.Build(), nil
	case strings.HasPrefix(userOut, "OK:"):
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Accepted,
					ExitStatus: 0,
					Files:      map[string][]byte{"stderr": []byte("ok spj accepted\n")},
				}.Build(),
			},
		}.Build(), nil
	default:
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_NonZeroExitStatus,
					ExitStatus: 1,
					Files:      map[string][]byte{"stderr": []byte("wrong answer spj mismatch\n")},
				}.Build(),
			},
		}.Build(), nil
	}
}

func (st *oiFakeExecState) handleInteractive(_ context.Context, req *pb.Request, fs *fakegojudge.FileStore) (*pb.Response, error) {
	if len(req.GetPipeMapping()) == 2 {
		st.mu.Lock()
		st.sawBidirectionalPipe = true
		st.mu.Unlock()
	}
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

	switch {
	case strings.Contains(prog, "INTER:SIGPIPE"):
		// User crashes (SIGSEGV, exit_order=1), causing interactor to get SIGPIPE (signal 13, exit_order=2) -> MUST be RE, NEVER SE!
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Signalled,
					ExitStatus: 11,
					Time:       5_000_000,
					RunTime:    10_000_000,
					Memory:     4 * 1024 * 1024,
					ExitOrder:  1,
				}.Build(),
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Signalled,
					ExitStatus: 13,
					ExitOrder:  2,
					Files:      map[string][]byte{"stderr": []byte("interactor got sigpipe\n")},
				}.Build(),
			},
		}.Build(), nil

	case strings.Contains(prog, "INTER:DEADLOCK"):
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:    pb.Response_Result_TimeLimitExceeded,
					RunTime:   5_000_000_000,
					ExitOrder: 2,
				}.Build(),
				pb.Response_Result_builder{
					Status:    pb.Response_Result_TimeLimitExceeded,
					RunTime:   5_000_000_000,
					ExitOrder: 1,
					Files:     map[string][]byte{"stderr": []byte("deadlock clock limit reached\n")},
				}.Build(),
			},
		}.Build(), nil

	default:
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
						"stderr":   []byte("ok guessed secret in 3 queries\n"),
						"tout.txt": []byte("query_log=3\n"),
					},
				}.Build(),
			},
		}.Build(), nil
	}
}

func TestPanel_OICoding_RemoteDataset(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	pluginsDir := t.TempDir()
	installOICodingPluginPackage(t, pluginsDir)
	registerOICodingManifest(t, admin)
	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = gj.Close() })
	gj.SetExecHandler((&oiFakeExecState{}).handler())
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		// No shared datasets, blobs or staging directories on the remote machine.
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{oi_coding.PluginID}
		cfg.GoJudgeAddr = gj.Addr()
		cfg.Capabilities = []string{"lang:cpp"}
	})
	root := createOIWorkspace(t, admin, map[string]any{
		"judge_mode": "standard", "allowed_languages": []string{"cpp"},
		"time_limit_ms": 1000, "memory_limit_mb": 64, "output_limit_kb": 64,
		"io_mode": "stdio", "checker": map[string]string{"kind": "token_ignore_ws"},
	})
	id := strings.TrimPrefix(root, "/api/v1/problems/")
	uploadOIDataset(t, h, admin, id, map[string]string{
		"dataset.json": `{"cases":[{"points":100}]}`,
		"cases/1.in":   "remote", "cases/1.out": "OK:remote\n",
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPost, root+"/publish", nil), http.StatusCreated, nil)
	eval, _ := submitOICode(t, admin, id, "cpp", "int main(){}")
	result := waitForOIEval(t, admin, eval, 15*time.Second).Evaluation
	if result.Status != "Completed" || result.Verdict == nil || *result.Verdict != gradereport.VerdictAccepted {
		t.Fatalf("expected remote Accepted, got %+v", result)
	}
}

func TestPanel_OICoding_E2E_Validate_Projection_Languages_Verdicts_FileIO_SPJ_AndInteractive(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Create student user for x-student-visible verification.
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "oi_student", "email": "oi_student@simulsys.local", "display_name": "OI Student", "password": "StudentPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import student failed: %d", imp.StatusCode)
	}
	student := h.Login(t, "oi_student", "StudentPass123!")

	pluginsDir := t.TempDir()
	installOICodingPluginPackage(t, pluginsDir)
	registerOICodingManifest(t, admin)

	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })

	execState := &oiFakeExecState{}
	gj.SetExecHandler(execState.handler())

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "oi-e2e-node-1"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{oi_coding.PluginID}
		cfg.GoJudgeAddr = gj.Addr()
		cfg.DataDir = filepath.Join(h.StorageDir, "datasets")
		cfg.BlobsDir = filepath.Join(h.StorageDir, "blobs")
		cfg.StagingDir = filepath.Join(h.StorageDir, "staging")
		cfg.Capabilities = []string{"lang:c", "lang:cpp", "lang:python3"}
		cfg.PoolCapacity = pool.Capacity{
			LightweightSlots:       4,
			IsolatedSingleSlots:    2,
			IsolatedSingleMemoryMB: 4096,
		}
	})

	// Wait until node advertises plugin.oi_coding + sandbox:precision_sandbox + lang:* capabilities.
	waitEventually(t, 5*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&summary)
		return summary.OnlineNodeCount == 1 &&
			slices.Contains(summary.Capabilities, oi_coding.BaseCapability) &&
			slices.Contains(summary.Capabilities, "sandbox:precision_sandbox") &&
			slices.Contains(summary.Capabilities, "lang:cpp")
	})

	// --- 1. ValidateProblem missing-file block & publish success + x-student-visible projection ---
	stdConfig := map[string]any{
		"judge_mode":             "standard",
		"allowed_languages":      []string{"c", "cpp", "python3"},
		"time_limit_ms":          1000,
		"memory_limit_mb":        256,
		"output_limit_kb":        4096,
		"io_mode":                "stdio",
		"forbid_pragma_optimize": true,
		"batch_size":             2,
		"extra_compile_files":    []string{"grader.cpp", "grader.h"},
		"checker":                map[string]any{"kind": "token_ignore_ws"},
		"subtasks": []map[string]any{
			{
				"id":           "st1",
				"label":        "Basic",
				"points":       100,
				"scoring_mode": "min",
				"fail_fast":    false,
				"cases": []map[string]any{
					{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "visibility": "public"},
					{"id": "2", "input": "cases/2.in", "output": "cases/2.out", "visibility": "hidden"},
				},
			},
		},
	}

	var probCreated struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "OI Standard Problem",
		"statement_md":   "# A+B",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config":   stdConfig,
	}), http.StatusCreated, &probCreated)
	stdProbID := probCreated.Problem.ID

	// Add an unfilled second case after importing a valid one-case package.
	uploadOIDataset(t, h, admin, stdProbID, map[string]string{
		"dataset.json": `{"cases":[{"points":100}]}`,
		"cases/1.in":   "case1",
		"cases/1.out":  "OK:case1\n",
		"grader.cpp":   "int g(){return 1;}",
		"grader.h":     "int g();",
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+stdProbID, map[string]any{
		"draft_config": stdConfig,
	}), http.StatusOK, nil)
	badPub := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+stdProbID+"/publish", nil)
	var badBody map[string]any
	responseJSON(t, badPub, http.StatusBadRequest, &badBody)
	if !strings.Contains(stringMustJSON(badBody), "PROBLEM_CONFIG_INVALID") || !strings.Contains(stringMustJSON(badBody), "2.in") {
		t.Fatalf("expected PROBLEM_CONFIG_INVALID diagnostic mentioning 2.in, got %+v", badBody)
	}
	// Verify PROBLEM_CONFIG_INVALID did NOT trip circuit breaker.
	if st, _ := nh.Node.PluginRegistry().CircuitStats(oi_coding.PluginID, oi_coding.PluginVersion); st != "closed" {
		t.Fatalf("PROBLEM_CONFIG_INVALID must not trip circuit breaker, got state=%q", st)
	}

	// Upload complete dataset -> publish succeeds!
	uploadOIDataset(t, h, admin, stdProbID, map[string]string{
		"dataset.json": `{"subtasks":[{"id":"st1","label":"Basic","points":100,"count":2}]}`,
		"cases/1.in":   "case1",
		"cases/1.out":  "OK:case1\n",
		"cases/2.in":   "case2",
		"cases/2.out":  "OK:case2\n",
		"grader.cpp":   "int g(){return 1;}",
		"grader.h":     "int g();",
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+stdProbID+"/publish", nil), http.StatusCreated, nil)

	// Student view MUST project ONLY x-student-visible fields (never cases, batch_size, extra_compile_files, checker).
	stuProbResp := student.DoJSON(t, http.MethodGet, "/api/v1/problems/"+stdProbID, nil)
	var stuProbRaw map[string]any
	responseJSON(t, stuProbResp, http.StatusOK, &stuProbRaw)
	stuStr := stringMustJSON(stuProbRaw)
	for _, secret := range []string{"batch_size", "extra_compile_files", "grader.cpp", "cases/1.in", "cases/2.out", `"checker"`} {
		if strings.Contains(stuStr, secret) {
			t.Fatalf("student problem view leaked forbidden secret %q: %s", secret, stuStr)
		}
	}
	if !strings.Contains(stuStr, "forbid_pragma_optimize") || !strings.Contains(stuStr, "allowed_languages") {
		t.Fatalf("student problem view missing expected visible fields: %s", stuStr)
	}

	// --- 2. C, C++, Python 3 CE short-circuit, pragma reject, AC/WA/TLE/MLE/OLE/RE ---
	verdictCases := []struct {
		name        string
		lang        string
		code        string
		wantVerdict string
		wantScore   float64
		wantZeroRun bool
	}{
		{"c AC", "c", "/* MODE:AC */ int main(){return 0;}", gradereport.VerdictAccepted, 1.0, false},
		{"cpp AC with extra_compile_files", "cpp", "/* MODE:AC */ int main(){return 0;}", gradereport.VerdictAccepted, 1.0, false},
		{"python3 AC with py_compile", "python3", "# MODE:AC\nprint('ok')\n", gradereport.VerdictAccepted, 1.0, false},
		{"cpp CE short-circuits", "cpp", "SYNTAX_ERR", gradereport.VerdictCompileError, 0.0, true},
		{"python3 py_compile CE short-circuits", "python3", "SYNTAX_ERR", gradereport.VerdictCompileError, 0.0, true},
		{"cpp forbid_pragma_optimize CE", "cpp", "#pragma GCC optimize(\"O3\")\nint main(){return 0;}", gradereport.VerdictCompileError, 0.0, true},
		{"cpp WA", "cpp", "/* MODE:WA */ int main(){return 0;}", gradereport.VerdictWrongAnswer, 0.0, false},
		{"cpp TLE", "cpp", "/* MODE:TLE */ int main(){return 0;}", gradereport.VerdictTimeLimitExceeded, 0.0, false},
		{"cpp MLE", "cpp", "/* MODE:MLE */ int main(){return 0;}", gradereport.VerdictMemoryLimitExceeded, 0.0, false},
		{"cpp OLE", "cpp", "/* MODE:OLE */ int main(){return 0;}", gradereport.VerdictOutputLimitExceeded, 0.0, false},
		{"cpp RE", "cpp", "/* MODE:RE */ int main(){return 0;}", gradereport.VerdictRuntimeError, 0.0, false},
	}

	for _, vc := range verdictCases {
		t.Run(vc.name, func(t *testing.T) {
			beforeRuns := execState.caseExecCount.Load()
			evalID, _ := submitOICode(t, admin, stdProbID, vc.lang, vc.code)
			detail := waitForOIEval(t, admin, evalID, 15*time.Second)
			if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != vc.wantVerdict {
				t.Fatalf("got status=%s verdict=%v report=%+v, want Completed/%s",
					detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report, vc.wantVerdict)
			}
			if detail.Evaluation.Report == nil || detail.Evaluation.Report.NormalizedScore == nil ||
				math.Abs(*detail.Evaluation.Report.NormalizedScore-vc.wantScore) > 1e-6 {
				t.Fatalf("unexpected score: %+v, want %v", detail.Evaluation.Report, vc.wantScore)
			}
			if vc.wantZeroRun && execState.caseExecCount.Load() != beforeRuns {
				t.Fatalf("expected CE short-circuit with 0 case runs, got %d new case runs", execState.caseExecCount.Load()-beforeRuns)
			}
			if vc.wantVerdict == gradereport.VerdictCompileError && strings.Contains(detail.Evaluation.Report.Summary, "/tmp/secret-node-host") {
				t.Fatalf("expected host absolute path stripped from CE summary, got %q", detail.Evaluation.Report.Summary)
			}
		})
	}
	if !execState.sawExtraGrader || !execState.sawPyCompile {
		t.Fatalf("expected extra_compile_files (%v) and py_compile (%v) exercised", execState.sawExtraGrader, execState.sawPyCompile)
	}

	// --- 3. File I/O + custom testlib.h SPJ partial score (auto-injected testlib.h) ---
	var spjProb struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "OI FileIO + SPJ",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config": map[string]any{
			"judge_mode":        "standard",
			"allowed_languages": []string{"cpp"},
			"time_limit_ms":     1000,
			"memory_limit_mb":   256,
			"io_mode":           "file",
			"input_filename":    "game.in",
			"output_filename":   "game.out",
			"checker":           map[string]any{"kind": "custom_testlib", "source_path": "checker.cpp"},
			"cases":             []map[string]any{{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 100}},
		},
	}), http.StatusCreated, &spjProb)
	uploadOIDataset(t, h, admin, spjProb.Problem.ID, map[string]string{
		"dataset.json": `{"cases":[{"points":100}]}`,
		"cases/1.in":   "spj1",
		"cases/1.out":  "OK:spj1\n",
		"checker.cpp":  "#include \"testlib.h\"\nint main(){}",
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+spjProb.Problem.ID+"/publish", nil), http.StatusCreated, nil)

	spjEvalID, _ := submitOICode(t, admin, spjProb.Problem.ID, "cpp", "/* MODE:SPJ_PARTIAL */ int main(){}")
	spjDetail := waitForOIEval(t, admin, spjEvalID, 15*time.Second)
	if spjDetail.Evaluation.Verdict == nil || *spjDetail.Evaluation.Verdict != gradereport.VerdictPartial ||
		math.Abs(*spjDetail.Evaluation.Report.NormalizedScore-0.60) > 1e-6 {
		t.Fatalf("expected SPJ Partial 0.60, got %+v", spjDetail.Evaluation)
	}
	if !execState.sawFileIO || !execState.sawInjectedTestlib {
		t.Fatalf("expected file I/O (%v) and auto-injected testlib.h (%v)", execState.sawFileIO, execState.sawInjectedTestlib)
	}

	// --- 4. Interactive problem: AC (with interactive log report_attachment), SIGPIPE -> RE not SE, Deadlock -> TLE ---
	var intProb struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "OI Interactive Guess",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config": map[string]any{
			"judge_mode":        "interactive",
			"allowed_languages": []string{"cpp"},
			"time_limit_ms":     1000,
			"memory_limit_mb":   256,
			"interactor": map[string]any{
				"source_path":    "interactor.cpp",
				"clock_limit_ms": 5000,
				"export_log":     true,
				"log_visibility": "after_close",
			},
			"cases": []map[string]any{{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 100}},
		},
	}), http.StatusCreated, &intProb)
	uploadOIDataset(t, h, admin, intProb.Problem.ID, map[string]string{
		"dataset.json":   `{"cases":[{"points":100}]}`,
		"cases/1.in":     "42\n",
		"cases/1.out":    "42\n",
		"interactor.cpp": "#include \"testlib.h\"\nint main(){}",
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+intProb.Problem.ID+"/publish", nil), http.StatusCreated, nil)

	// 4a. Interactive AC + exported report_attachment.
	intACEvalID, _ := submitOICode(t, admin, intProb.Problem.ID, "cpp", "/* INTER:AC */ int main(){}")
	intAC := waitForOIEval(t, admin, intACEvalID, 15*time.Second)
	if intAC.Evaluation.Verdict == nil || *intAC.Evaluation.Verdict != gradereport.VerdictAccepted {
		t.Fatalf("expected Interactive Accepted, got %+v", intAC.Evaluation)
	}
	if !execState.sawBidirectionalPipe {
		t.Fatal("expected RunProcessGroup bidirectional pipes")
	}
	if len(intAC.Evaluation.Report.Artifacts) != 1 || intAC.Evaluation.Report.Artifacts[0].Visibility != gradereport.VisibilityAfterClose {
		t.Fatalf("expected 1 after_close interactive log report_attachment, got %+v", intAC.Evaluation.Report.Artifacts)
	}

	// 4b. Interactive user crash causing interactor SIGPIPE -> MUST be RuntimeError, NEVER SystemError!
	intREEvalID, _ := submitOICode(t, admin, intProb.Problem.ID, "cpp", "/* INTER:SIGPIPE */ int main(){}")
	intRE := waitForOIEval(t, admin, intREEvalID, 15*time.Second)
	if intRE.Evaluation.Status != "Completed" || intRE.Evaluation.Verdict == nil || *intRE.Evaluation.Verdict != gradereport.VerdictRuntimeError {
		t.Fatalf("expected Interactive SIGPIPE -> Completed/RuntimeError (NEVER SE), got status=%s verdict=%v", intRE.Evaluation.Status, intRE.Evaluation.Verdict)
	}

	// 4c. Interactive deadlock -> TimeLimitExceeded!
	intTLEEvalID, _ := submitOICode(t, admin, intProb.Problem.ID, "cpp", "/* INTER:DEADLOCK */ int main(){}")
	intTLE := waitForOIEval(t, admin, intTLEEvalID, 15*time.Second)
	if intTLE.Evaluation.Verdict == nil || *intTLE.Evaluation.Verdict != gradereport.VerdictTimeLimitExceeded {
		t.Fatalf("expected Interactive deadlock -> TimeLimitExceeded, got %+v", intTLE.Evaluation)
	}
}

func TestPanel_OICoding_E2E_TwoNodes_SubtaskDeps_CrossNodeFailFast_AndMultiRoleVisibility(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Create instructor (assessment manager), grader, and student.
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "oi_mgr", "email": "oi_mgr@simulsys.local", "display_name": "OI Manager", "password": "MgrPass123!", "global_role": "instructor"},
			{"username": "oi_grader", "email": "oi_grader@simulsys.local", "display_name": "OI Grader", "password": "GraderPass123!", "global_role": "student"},
			{"username": "oi_stu", "email": "oi_stu@simulsys.local", "display_name": "OI Stu", "password": "StuPass123!", "global_role": "student"},
		},
	})
	responseJSON(t, imp, http.StatusCreated, nil)
	mgr := h.Login(t, "oi_mgr", "MgrPass123!")
	grader := h.Login(t, "oi_grader", "GraderPass123!")
	stu := h.Login(t, "oi_stu", "StuPass123!")
	var graderMe struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	responseJSON(t, grader.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil), http.StatusOK, &graderMe)
	userIDs := map[string]string{"oi_grader": graderMe.User.ID}

	pluginsDir := t.TempDir()
	installOICodingPluginPackage(t, pluginsDir)
	registerOICodingManifest(t, admin)

	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })

	execState := &oiFakeExecState{
		slowCaseStarted: make(chan struct{}, 2),
		releaseSlowCase: make(chan struct{}),
	}
	t.Cleanup(func() { close(execState.releaseSlowCase) })
	gj.SetExecHandler(execState.handler())

	// Start 2 real Judge Nodes (1 isolated_single slot each) so batch_001 and batch_002 of st1 run
	// concurrently across Node 1 & Node 2! Node 2 omits shared BlobsDir/StagingDir to exercise HTTP
	// cross-node intermediate artifact transfer from Panel's Data Plane.
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "oi-cluster-node-1"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{oi_coding.PluginID}
		cfg.GoJudgeAddr = gj.Addr()
		cfg.DataDir = filepath.Join(h.StorageDir, "datasets")
		cfg.BlobsDir = filepath.Join(h.StorageDir, "blobs")
		cfg.StagingDir = filepath.Join(h.StorageDir, "staging")
		cfg.Capabilities = []string{"lang:cpp"}
		cfg.PoolCapacity = pool.Capacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMB: 2048}
	})
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "oi-cluster-node-2"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{oi_coding.PluginID}
		cfg.GoJudgeAddr = gj.Addr()
		cfg.DataDir = filepath.Join(h.StorageDir, "datasets")
		// Intentionally leave BlobsDir/StagingDir empty to force HTTP cross-node intermediate streaming!
		cfg.Capabilities = []string{"lang:cpp"}
		cfg.PoolCapacity = pool.Capacity{LightweightSlots: 2, IsolatedSingleSlots: 1, IsolatedSingleMemoryMB: 2048}
	})

	waitEventually(t, 5*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&summary)
		return summary.OnlineNodeCount == 2 && slices.Contains(summary.Capabilities, oi_coding.BaseCapability)
	})

	// Create problem with 3 subtasks:
	// - st1 (40 pts, min, fail_fast=true, batch_size=1 -> 2 cross-node batches c1_fail & c2_slow, public)
	// - st2 (30 pts, min, depends_on=["st1"] -> MUST cascade Skipped, after_close)
	// - st3 (30 pts, sum, independent, 2 cases c4_ok + c5_wa -> 15/30 pts, hidden)
	var createdProb struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, mgr.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "OI Subtask DAG & FailFast",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config": map[string]any{
			"judge_mode":        "standard",
			"allowed_languages": []string{"cpp"},
			"time_limit_ms":     1000,
			"memory_limit_mb":   256,
			"batch_size":        1,
			"subtasks": []map[string]any{
				{
					"id":           "st1",
					"label":        "Subtask 1 (FailFast)",
					"points":       40,
					"scoring_mode": "min",
					"fail_fast":    true,
					"visibility":   "public",
					"cases": []map[string]any{
						{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "visibility": "public"},
						{"id": "2", "input": "cases/2.in", "output": "cases/2.out", "visibility": "public"},
					},
				},
				{
					"id":           "st2",
					"label":        "Subtask 2 (Depends on st1)",
					"points":       30,
					"scoring_mode": "min",
					"depends_on":   []string{"st1"},
					"visibility":   "after_close",
					"cases": []map[string]any{
						{"id": "3", "input": "cases/3.in", "output": "cases/3.out", "visibility": "after_close"},
					},
				},
				{
					"id":           "st3",
					"label":        "Subtask 3 (Sum Scoring)",
					"points":       30,
					"scoring_mode": "sum",
					"visibility":   "hidden",
					"cases": []map[string]any{
						{"id": "4", "input": "cases/4.in", "output": "cases/4.out", "visibility": "hidden"},
						{"id": "5", "input": "cases/5.in", "output": "cases/5.out", "visibility": "hidden"},
					},
				},
			},
		},
	}), http.StatusCreated, &createdProb)
	probID := createdProb.Problem.ID

	uploadOIDataset(t, h, mgr, probID, map[string]string{
		"dataset.json": `{"subtasks":[
			{"id":"st1","points":40,"count":2,"fail_fast":true,"visibility":"public"},
			{"id":"st2","points":30,"count":1,"depends_on":["st1"],"visibility":"after_close"},
			{"id":"st3","points":30,"count":2,"scoring_mode":"sum"}
		]}`,
		"cases/1.in": "C1", "cases/1.out": "OK:C1\n",
		"cases/2.in": "C2", "cases/2.out": "OK:C2\n",
		"cases/3.in": "C3", "cases/3.out": "OK:C3\n",
		"cases/4.in": "C4", "cases/4.out": "OK:C4\n",
		"cases/5.in": "C5", "cases/5.out": "OK:C5\n",
	})
	responseJSON(t, mgr.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated, nil)

	// Create Assessment with two-stage visibility: during=full_feedback (public only), after_close=full_feedback (public + after_close).
	endsAt := h.Clock.Now().Add(10 * time.Minute)
	var assessCreated struct {
		Assessment struct {
			ID string `json:"id"`
		} `json:"assessment"`
	}
	responseJSON(t, mgr.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{
		"title":             "OI Contest",
		"access_mode":       "public",
		"starts_at":         h.Clock.Now().Add(-time.Minute).Format(time.RFC3339),
		"ends_at":           endsAt.Format(time.RFC3339),
		"during_assessment": "full_feedback",
		"after_assessment":  "full_feedback",
	}), http.StatusCreated, &assessCreated)
	aid := assessCreated.Assessment.ID

	// Grant oi_grader Assessment Grader role and mount item.
	responseJSON(t, mgr.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/members", map[string]any{
		"user_id": userIDs["oi_grader"],
		"role":    "grader",
	}), http.StatusCreated, nil)

	var itemCreated struct {
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	responseJSON(t, mgr.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/items", map[string]any{
		"problem_id": probID,
		"max_points": 100,
	}), http.StatusCreated, &itemCreated)

	// Student starts attempt and submits code:
	// - C1 fails (WA) immediately -> triggers cross-node fail_fast_group cancel on C2 (which blocks on SLOW_ON_C2 until canceled!)
	// - st2 (C3) depends on st1 -> cascaded to Skipped!
	// - st3 runs C4 (AC) and C5 (WA) -> 15/30 sum points!
	responseJSON(t, stu.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/attempts", nil), http.StatusCreated, nil)
	var subResp struct {
		Evaluation struct {
			ID string `json:"id"`
		} `json:"evaluation"`
	}
	responseJSON(t, stu.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/items/"+itemCreated.Item.ID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "v1",
			"content": map[string]any{
				"language":    "cpp",
				"source_code": "/* FAIL_ON_C1 SLOW_ON_C2 FAIL_ON_C5 */ int main(){return 0;}",
			},
			"attachments": []any{},
		},
	}), http.StatusCreated, &subResp)
	evalID := subResp.Evaluation.ID

	// Wait for completion WITHOUT releasing releaseSlowCase: proves cross-node fail_fast_group canceled C2!
	mgrView := waitForOIEval(t, mgr, evalID, 20*time.Second)
	if mgrView.Evaluation.Status != "Completed" || mgrView.Evaluation.Verdict == nil || *mgrView.Evaluation.Verdict != gradereport.VerdictPartial {
		t.Fatalf("expected Completed/Partial, got %+v", mgrView.Evaluation)
	}
	if mgrView.Evaluation.Report == nil || math.Abs(*mgrView.Evaluation.Report.NormalizedScore-0.15) > 1e-6 {
		t.Fatalf("expected normalized_score=0.15 (15/100), got %+v", mgrView.Evaluation.Report)
	}

	// Manager & Grader MUST see all 3 subtasks (public + after_close + hidden) and exact verdicts.
	for roleName, client := range map[string]*testkit.CookieClient{"manager": mgr, "grader": grader} {
		view := waitForOIEval(t, client, evalID, 5*time.Second)
		itemsByID := make(map[string]gradereport.ScoreItemReport)
		for _, si := range view.Evaluation.Report.ScoreItems {
			itemsByID[si.ID] = si
		}
		if len(itemsByID) != 3 {
			t.Fatalf("%s expected 3 score_items (public+after_close+hidden), got %+v", roleName, view.Evaluation.Report.ScoreItems)
		}
		if *itemsByID["st1"].Score != 0 || *itemsByID["st2"].Verdict != gradereport.VerdictSkipped || math.Abs(*itemsByID["st3"].Score-15) > 1e-6 {
			t.Fatalf("%s unexpected subtask scores: st1=%+v st2=%+v st3=%+v", roleName, itemsByID["st1"], itemsByID["st2"], itemsByID["st3"])
		}
		// Verify C2 was skipped due to cross-node fail_fast_group cancellation!
		for _, st := range view.Evaluation.Report.Stages {
			if st.StageID == "subtask_st1" {
				if len(st.CaseRuns) != 2 || st.CaseRuns[0].Verdict != gradereport.VerdictWrongAnswer || st.CaseRuns[1].Verdict != gradereport.VerdictSkipped {
					t.Fatalf("%s expected st1 [WrongAnswer, Skipped], got %+v", roleName, st.CaseRuns)
				}
			}
		}
	}

	// Student DURING assessment: MUST see ONLY public (st1), NEVER after_close (st2) or hidden (st3)!
	stuDuring := waitForOIEval(t, stu, evalID, 5*time.Second)
	if len(stuDuring.Evaluation.Report.ScoreItems) != 1 || stuDuring.Evaluation.Report.ScoreItems[0].ID != "st1" {
		t.Fatalf("student during assessment must see only public st1, got %+v", stuDuring.Evaluation.Report.ScoreItems)
	}

	// Advance FakeClock past ends_at -> Student AFTER CLOSE sees public (st1) + after_close (st2), still NEVER hidden (st3)!
	h.Clock.Advance(15 * time.Minute)
	stuAfter := waitForOIEval(t, stu, evalID, 5*time.Second)
	var afterIDs []string
	for _, si := range stuAfter.Evaluation.Report.ScoreItems {
		afterIDs = append(afterIDs, si.ID)
	}
	if !slices.Equal(afterIDs, []string{"st1", "st2"}) {
		t.Fatalf("student after close must see [st1, st2] (never hidden st3), got %v", afterIDs)
	}
}

func stringMustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}
