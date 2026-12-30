package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/criyle/go-judge/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/types/known/emptypb"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/testkit"
	"simulsys/plugins/oi_coding"
)

const (
	envGoJudgeAddr      = "SIMULSYS_GO_JUDGE_ADDR"
	envGoJudgeContainer = "SIMULSYS_GO_JUDGE_CONTAINER"
	envStrictGoJudge    = "SIMULSYS_STRICT_GO_JUDGE"
)

func requireRealGoJudgeAddr(t *testing.T) string {
	t.Helper()
	addr := strings.TrimSpace(os.Getenv(envGoJudgeAddr))
	if addr == "" {
		if strings.TrimSpace(os.Getenv(envStrictGoJudge)) == "1" {
			t.Fatalf("%s is required when %s=1 (real go-judge E2E must not silently skip)", envGoJudgeAddr, envStrictGoJudge)
		}
		t.Skip("SIMULSYS_GO_JUDGE_ADDR is not set; skipping Linux Tier 1 real go-judge E2E suite")
	}
	return addr
}

func startRealGoJudgeNode(t *testing.T, h *testkit.PanelHarness, admin *testkit.CookieClient, goJudgeAddr string, isolatedSlots int32) *testkit.NodeHarness {
	t.Helper()

	pluginsDir := t.TempDir()
	installOICodingPluginPackage(t, pluginsDir)
	registerOICodingManifest(t, admin)

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "real-go-judge-node"
		cfg.PluginsDir = pluginsDir
		cfg.EnabledPlugins = []string{oi_coding.PluginID}
		cfg.GoJudgeAddr = goJudgeAddr
		cfg.DataDir = filepath.Join(h.StorageDir, "datasets")
		cfg.BlobsDir = filepath.Join(h.StorageDir, "blobs")
		cfg.StagingDir = filepath.Join(h.StorageDir, "staging")
		cfg.Capabilities = []string{"lang:c", "lang:cpp", "lang:python3"}
		cfg.PoolCapacity = pool.Capacity{
			LightweightSlots:       4,
			IsolatedSingleSlots:    isolatedSlots,
			IsolatedSingleMemoryMB: 4096,
		}
	})

	// Verify Judge Node /readyz is 200 OK (real go-judge sidecar probe succeeded).
	waitEventually(t, 10*time.Second, func() bool {
		resp := nh.OpsGET(t, "/readyz")
		defer resp.Body.Close()
		return resp.StatusCode == http.StatusOK
	})

	// Verify Panel sees plugin.oi_coding + sandbox:precision_sandbox + lang:* capabilities.
	waitEventually(t, 10*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
			return false
		}
		return summary.OnlineNodeCount == 1 &&
			slices.Contains(summary.Capabilities, oi_coding.BaseCapability) &&
			slices.Contains(summary.Capabilities, "sandbox:precision_sandbox") &&
			slices.Contains(summary.Capabilities, "lang:c") &&
			slices.Contains(summary.Capabilities, "lang:cpp") &&
			slices.Contains(summary.Capabilities, "lang:python3")
	})

	return nh
}

func dialRawGoJudgeExecutor(t *testing.T, addr string) pb.ExecutorClient {
	t.Helper()
	trimmed := strings.TrimSpace(addr)
	dialOpts := []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	var target string
	switch {
	case strings.HasPrefix(trimmed, "unix://"):
		sockPath := strings.TrimPrefix(trimmed, "unix://")
		target = "passthrough:///unix"
		dialOpts = append(dialOpts, grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sockPath)
		}))
	case strings.HasPrefix(trimmed, "tcp://"):
		target = strings.TrimSpace(strings.TrimPrefix(trimmed, "tcp://"))
	default:
		target = trimmed
	}
	conn, err := grpc.NewClient(target, dialOpts...)
	if err != nil {
		t.Fatalf("dial raw go-judge %q: %v", addr, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return pb.NewExecutorClient(conn)
}

func findCaseRun(rep *gradereport.GradeReport, caseID string) (gradereport.CaseRunReport, bool) {
	if rep == nil {
		return gradereport.CaseRunReport{}, false
	}
	for _, st := range rep.Stages {
		for _, cr := range st.CaseRuns {
			if cr.CaseID == caseID {
				return cr, true
			}
		}
	}
	return gradereport.CaseRunReport{}, false
}

func metricInt64(m map[string]any, key string) (int64, bool) {
	if m == nil {
		return 0, false
	}
	v, ok := m[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int64(n), true
	case int64:
		return n, true
	case int:
		return int64(n), true
	default:
		return 0, false
	}
}

func TestPanel_RealGoJudge_E2E_Languages_Verdicts_And_FileIO(t *testing.T) {
	goJudgeAddr := requireRealGoJudgeAddr(t)

	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	startRealGoJudgeNode(t, h, admin, goJudgeAddr, 1)

	// --- 1. Standard stdio A+B problem for C / C++ / Python 3 and all real sandbox verdicts ---
	var stdProb struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Real Sandbox A+B",
		"statement_md":   "Read two integers a and b and output a + b.",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config": map[string]any{
			"judge_mode":        "standard",
			"allowed_languages": []string{"c", "cpp", "python3"},
			"time_limit_ms":     500,
			"memory_limit_mb":   32,
			"output_limit_kb":   64,
			"io_mode":           "stdio",
			"batch_size":        2,
			"checker":           map[string]any{"kind": "token_ignore_ws"},
			"subtasks": []map[string]any{
				{
					"id":           "st1",
					"label":        "Basic",
					"points":       100,
					"scoring_mode": "min",
					"fail_fast":    true,
					"cases": []map[string]any{
						{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "visibility": "public"},
						{"id": "2", "input": "cases/2.in", "output": "cases/2.out", "visibility": "public"},
					},
				},
			},
		},
	}), http.StatusCreated, &stdProb)
	stdProbID := stdProb.Problem.ID

	uploadOIDataset(t, h, admin, stdProbID, map[string]string{
		"dataset.json": `{"subtasks":[{"id":"st1","label":"Basic","points":100,"count":2,"fail_fast":true,"visibility":"public"}]}`,
		"cases/1.in":   "10 20\n",
		"cases/1.out":  "30\n",
		"cases/2.in":   "-7 15\n",
		"cases/2.out":  "8\n",
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+stdProbID+"/publish", nil), http.StatusCreated, nil)

	cases := []struct {
		name        string
		lang        string
		code        string
		wantVerdict string
		wantScore   float64
		wantSignal  int64
	}{
		{
			name: "c_Accepted",
			lang: "c",
			code: `#ifndef ONLINE_JUDGE
#error "ONLINE_JUDGE macro must be defined"
#endif
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
int main(void) {
    const char *oj = getenv("ONLINE_JUDGE");
    if (!oj || strcmp(oj, "1") != 0) return 2;
    long long a = 0, b = 0;
    if (scanf("%lld %lld", &a, &b) != 2) return 3;
    printf("%lld\n", a + b);
    return 0;
}
`,
			wantVerdict: gradereport.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name: "cpp_Accepted",
			lang: "cpp",
			code: `#ifndef ONLINE_JUDGE
#error "ONLINE_JUDGE macro must be defined"
#endif
#include <cstdlib>
#include <cstring>
#include <iostream>
int main() {
    const char *oj = std::getenv("ONLINE_JUDGE");
    if (!oj || std::strcmp(oj, "1") != 0) return 2;
    long long a = 0, b = 0;
    if (!(std::cin >> a >> b)) return 3;
    std::cout << (a + b) << '\n';
    return 0;
}
`,
			wantVerdict: gradereport.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name: "python3_Accepted",
			lang: "python3",
			code: `import os, sys
assert os.environ.get("ONLINE_JUDGE") == "1"
a, b = map(int, sys.stdin.read().split())
print(a + b)
`,
			wantVerdict: gradereport.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name:        "cpp_CompileError",
			lang:        "cpp",
			code:        "int main() { this_is_invalid_cpp_syntax }\n",
			wantVerdict: gradereport.VerdictCompileError,
			wantScore:   0.0,
		},
		{
			name:        "python3_py_compile_CompileError",
			lang:        "python3",
			code:        "def broken_syntax(:\n    return 1\n",
			wantVerdict: gradereport.VerdictCompileError,
			wantScore:   0.0,
		},
		{
			name: "cpp_WrongAnswer",
			lang: "cpp",
			code: `#include <iostream>
int main() {
    long long a = 0, b = 0;
    std::cin >> a >> b;
    std::cout << (a + b + 1) << '\n';
    return 0;
}
`,
			wantVerdict: gradereport.VerdictWrongAnswer,
			wantScore:   0.0,
		},
		{
			name: "cpp_TimeLimitExceeded_CPULoop",
			lang: "cpp",
			code: `int main() {
    volatile unsigned long long x = 0;
    while (true) {
        x = x + 1;
    }
    return 0;
}
`,
			wantVerdict: gradereport.VerdictTimeLimitExceeded,
			wantScore:   0.0,
		},
		{
			name: "cpp_TimeLimitExceeded_SleepWallClock",
			lang: "cpp",
			code: `#include <unistd.h>
int main() {
    sleep(10);
    return 0;
}
`,
			wantVerdict: gradereport.VerdictTimeLimitExceeded,
			wantScore:   0.0,
		},
		{
			name: "cpp_MemoryLimitExceeded_CgroupOOM",
			lang: "cpp",
			code: `#include <cstdint>
#include <cstdlib>
#include <cstring>
#include <vector>
int main() {
    const size_t chunk = 1024 * 1024;
    std::vector<char*> blocks;
    volatile uint64_t sink = 0;
    for (int i = 0; i < 96; ++i) {
        char *p = static_cast<char*>(std::malloc(chunk));
        if (!p) break;
        std::memset(p, i + 1, chunk);
        for (size_t off = 0; off < chunk; off += 4096) {
            sink += static_cast<unsigned char>(p[off]);
        }
        blocks.push_back(p);
    }
    return sink == 0 ? 1 : 0;
}
`,
			wantVerdict: gradereport.VerdictMemoryLimitExceeded,
			wantScore:   0.0,
		},
		{
			name: "cpp_OutputLimitExceeded_StdoutOverflow",
			lang: "cpp",
			code: `#include <cstdio>
#include <cstring>
int main() {
    char buf[4096];
    std::memset(buf, 'A', sizeof(buf));
    for (int i = 0; i < 128; ++i) {
        std::fwrite(buf, 1, sizeof(buf), stdout);
    }
    std::fflush(stdout);
    return 0;
}
`,
			wantVerdict: gradereport.VerdictOutputLimitExceeded,
			wantScore:   0.0,
		},
		{
			name: "cpp_RuntimeError_Segfault",
			lang: "cpp",
			code: `int main() {
    volatile int *p = nullptr;
    *p = 42;
    return 0;
}
`,
			wantVerdict: gradereport.VerdictRuntimeError,
			wantScore:   0.0,
			wantSignal:  11,
		},
		{
			// Integer division by zero need not trap on ARM64. Test signal reporting directly.
			name: "cpp_RuntimeError_SIGFPE",
			lang: "cpp",
			code: `#include <csignal>
int main() { return std::raise(SIGFPE); }
`,
			wantVerdict: gradereport.VerdictRuntimeError,
			wantScore:   0.0,
			wantSignal:  8,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			evalID, _ := submitOICode(t, admin, stdProbID, tc.lang, tc.code)
			detail := waitForOIEval(t, admin, evalID, 30*time.Second)
			if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != tc.wantVerdict {
				t.Fatalf("got status=%s verdict=%v report=%+v, want Completed/%s",
					detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report, tc.wantVerdict)
			}
			if detail.Evaluation.Report == nil || detail.Evaluation.Report.NormalizedScore == nil ||
				math.Abs(*detail.Evaluation.Report.NormalizedScore-tc.wantScore) > 1e-6 {
				t.Fatalf("unexpected score: %+v, want %v", detail.Evaluation.Report, tc.wantScore)
			}
			if tc.wantVerdict == gradereport.VerdictAccepted {
				cr, ok := findCaseRun(detail.Evaluation.Report, "1")
				if !ok {
					t.Fatalf("missing case run 1 in report: %+v", detail.Evaluation.Report)
				}
				if memKB, ok := metricInt64(cr.Metrics, "memory_peak_kb"); !ok || memKB <= 0 {
					t.Fatalf("expected real positive cgroup memory_peak_kb for case 1, got metrics=%+v", cr.Metrics)
				}
			}
			if tc.wantSignal != 0 {
				cr, ok := findCaseRun(detail.Evaluation.Report, "1")
				if !ok {
					t.Fatalf("missing case run 1 in report: %+v", detail.Evaluation.Report)
				}
				if sig, _ := metricInt64(cr.Metrics, "signal"); sig != tc.wantSignal {
					t.Fatalf("expected signal=%d for %s, got metrics=%+v", tc.wantSignal, tc.name, cr.Metrics)
				}
			}
		})
	}

	// --- 2. NOI traditional file I/O mode (sum.in -> sum.out) ---
	var fileProb struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Real Sandbox NOI File IO",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config": map[string]any{
			"judge_mode":        "standard",
			"allowed_languages": []string{"cpp", "python3"},
			"time_limit_ms":     1000,
			"memory_limit_mb":   64,
			"io_mode":           "file",
			"input_filename":    "sum.in",
			"output_filename":   "sum.out",
			"checker":           map[string]any{"kind": "token_ignore_ws"},
			"cases": []map[string]any{
				{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 50},
				{"id": "2", "input": "cases/2.in", "output": "cases/2.out", "points": 50},
			},
		},
	}), http.StatusCreated, &fileProb)
	uploadOIDataset(t, h, admin, fileProb.Problem.ID, map[string]string{
		"dataset.json": `{"cases":[{"points":50},{"points":50}]}`,
		"cases/1.in":   "100 234\n",
		"cases/1.out":  "334\n",
		"cases/2.in":   "-50 50\n",
		"cases/2.out":  "0\n",
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+fileProb.Problem.ID+"/publish", nil), http.StatusCreated, nil)

	t.Run("cpp_NOI_FileIO_Accepted", func(t *testing.T) {
		evalID, _ := submitOICode(t, admin, fileProb.Problem.ID, "cpp", `#include <cstdio>
int main() {
    std::freopen("sum.in", "r", stdin);
    std::freopen("sum.out", "w", stdout);
    long long a = 0, b = 0;
    if (std::scanf("%lld %lld", &a, &b) != 2) return 1;
    std::printf("%lld\n", a + b);
    return 0;
}
`)
		detail := waitForOIEval(t, admin, evalID, 30*time.Second)
		if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != gradereport.VerdictAccepted {
			t.Fatalf("expected FileIO Accepted, got status=%s verdict=%v report=%+v", detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report)
		}
	})

	t.Run("python3_NOI_FileIO_Accepted", func(t *testing.T) {
		evalID, _ := submitOICode(t, admin, fileProb.Problem.ID, "python3", `with open("sum.in", "r", encoding="utf-8") as fin:
    a, b = map(int, fin.read().split())
with open("sum.out", "w", encoding="utf-8") as fout:
    fout.write(f"{a + b}\n")
`)
		detail := waitForOIEval(t, admin, evalID, 30*time.Second)
		if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != gradereport.VerdictAccepted {
			t.Fatalf("expected Python FileIO Accepted, got status=%s verdict=%v report=%+v", detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report)
		}
	})
}

func TestPanel_RealGoJudge_E2E_TestlibSPJ(t *testing.T) {
	goJudgeAddr := requireRealGoJudgeAddr(t)

	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	startRealGoJudgeNode(t, h, admin, goJudgeAddr, 1)

	var spjProb struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Real Sandbox testlib.h SPJ",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config": map[string]any{
			"judge_mode":        "standard",
			"allowed_languages": []string{"cpp"},
			"time_limit_ms":     1000,
			"memory_limit_mb":   64,
			"checker":           map[string]any{"kind": "custom_testlib", "source_path": "checker.cpp"},
			"cases": []map[string]any{
				{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 100},
			},
		},
	}), http.StatusCreated, &spjProb)

	// Deliberately omit testlib.h from the dataset to prove automatic injection of bundled testlib.h.
	checkerCPP := `#include "testlib.h"
#include <cstdlib>

int main(int argc, char* argv[]) {
    registerTestlibCmd(argc, argv);
    int n = inf.readInt();
    int expected = ans.readInt();
    int got = ouf.readInt();
    ouf.readEof();
    if (got == expected) {
        quitf(_ok, "exact match for n=%d: %d", n, got);
    }
    if (std::abs(got - expected) <= 1) {
        quitp(0.6, "within 1 of expected %d (got %d)", expected, got);
    }
    quitf(_wa, "expected %d, found %d", expected, got);
}
`
	uploadOIDataset(t, h, admin, spjProb.Problem.ID, map[string]string{
		"dataset.json": `{"cases":[{"points":100}]}`,
		"cases/1.in":   "21\n",
		"cases/1.out":  "42\n",
		"checker.cpp":  checkerCPP,
	})
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+spjProb.Problem.ID+"/publish", nil), http.StatusCreated, nil)

	tests := []struct {
		name        string
		delta       int
		wantVerdict string
		wantScore   float64
	}{
		{"SPJ_Accepted", 0, gradereport.VerdictAccepted, 1.0},
		{"SPJ_Partial", 1, gradereport.VerdictPartial, 0.6},
		{"SPJ_WrongAnswer", 5, gradereport.VerdictWrongAnswer, 0.0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			code := fmt.Sprintf(`#include <iostream>
int main() {
    int n = 0;
    std::cin >> n;
    std::cout << (2 * n + %d) << '\n';
    return 0;
}
`, tc.delta)
			evalID, _ := submitOICode(t, admin, spjProb.Problem.ID, "cpp", code)
			detail := waitForOIEval(t, admin, evalID, 30*time.Second)
			if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != tc.wantVerdict {
				t.Fatalf("got status=%s verdict=%v report=%+v, want Completed/%s",
					detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report, tc.wantVerdict)
			}
			if detail.Evaluation.Report == nil || detail.Evaluation.Report.NormalizedScore == nil ||
				math.Abs(*detail.Evaluation.Report.NormalizedScore-tc.wantScore) > 1e-6 {
				t.Fatalf("unexpected SPJ score: %+v, want %v", detail.Evaluation.Report, tc.wantScore)
			}
		})
	}
}

func TestPanel_RealGoJudge_E2E_Interactive_And_Cancel(t *testing.T) {
	goJudgeAddr := requireRealGoJudgeAddr(t)

	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	// Use exactly 1 isolated_single slot so immediate follow-up execution after cancel proves
	// the node slot and go-judge worker were released without waiting for the long clock_limit.
	startRealGoJudgeNode(t, h, admin, goJudgeAddr, 1)

	// Shared testlib.h interactor (dataset deliberately omits testlib.h to verify auto-injection).
	// Modes encoded in input.in:
	//   - "normal <secret>": multi-round binary search guess-the-number in [1, 100].
	//   - "sigpipe <secret>": restores SIG_DFL on SIGPIPE, waits briefly after first guess so a
	//     crashing user closes the pipe, then writes to stdout to trigger genuine Linux SIGPIPE (13).
	//   - "hold 0": sends "HOLD\n" and blocks in a sleep loop until canceled by cgroup.kill.
	interactorCPP := `#include "testlib.h"
#include <csignal>
#include <cstdio>
#include <string>
#include <unistd.h>

int main(int argc, char* argv[]) {
    registerInteraction(argc, argv);
    std::string mode = inf.readToken();
    int secret = inf.readInt();

    if (mode == "hold") {
        std::printf("HOLD\n");
        std::fflush(stdout);
        for (int i = 0; i < 600; ++i) {
            usleep(100000);
        }
        quitf(_wa, "hold completed without cancellation");
    }

    if (mode == "sigpipe") {
        std::signal(SIGPIPE, SIG_DFL);
        std::printf("1 100\n");
        std::fflush(stdout);
        int g = ouf.readInt(1, 100, "guess");
        (void)g;
        // Give the crashing user process time to die and close its stdin pipe, then write
        // to the broken pipe so the Linux kernel delivers real SIGPIPE (signal 13).
        usleep(200000);
        for (int i = 0; i < 2048; ++i) {
            std::printf("response line %d to broken pipe\n", i);
            std::fflush(stdout);
        }
        quitf(_wa, "expected SIGPIPE after user crash");
    }

    // Default: "normal" multi-round binary search interaction.
    std::printf("1 100\n");
    std::fflush(stdout);
    for (int round = 1; round <= 15; ++round) {
        int g = ouf.readInt(1, 100, "guess");
        tout << "round=" << round << " guess=" << g << "\n";
        if (g == secret) {
            std::printf("=\n");
            std::fflush(stdout);
            tout.flush();
            quitf(_ok, "guessed %d in %d rounds", secret, round);
        } else if (g < secret) {
            std::printf("<\n");
            std::fflush(stdout);
        } else {
            std::printf(">\n");
            std::fflush(stdout);
        }
    }
    quitf(_wa, "exceeded 15 rounds");
}
`

	// --- Problem A: interactive normal / sigpipe / deadlock (2s clock_limit) ---
	createInteractiveProb := func(title string, clockLimitMs int64, cases []map[string]any, files map[string]string) string {
		var created struct {
			Problem struct {
				ID string `json:"id"`
			} `json:"problem"`
		}
		responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
			"title":          title,
			"visibility":     "public",
			"plugin_id":      oi_coding.PluginID,
			"plugin_version": oi_coding.PluginVersion,
			"draft_config": map[string]any{
				"judge_mode":        "interactive",
				"allowed_languages": []string{"cpp"},
				"time_limit_ms":     1000,
				"memory_limit_mb":   64,
				"batch_size":        len(cases),
				"interactor": map[string]any{
					"source_path":    "interactor.cpp",
					"clock_limit_ms": clockLimitMs,
					"export_log":     true,
					"log_visibility": "public",
				},
				"cases": cases,
			},
		}), http.StatusCreated, &created)
		files["interactor.cpp"] = interactorCPP
		weights := make([]map[string]any, len(cases))
		for i, tc := range cases {
			weights[i] = map[string]any{"points": tc["points"]}
		}
		files["dataset.json"] = stringMustJSON(map[string]any{"cases": weights})
		uploadOIDataset(t, h, admin, created.Problem.ID, files)
		responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+created.Problem.ID+"/publish", nil), http.StatusCreated, nil)
		return created.Problem.ID
	}

	normalProbID := createInteractiveProb(
		"Real Sandbox Interactive Normal",
		2500,
		[]map[string]any{{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 100}},
		map[string]string{"cases/1.in": "normal 73\n", "cases/1.out": "73\n"},
	)

	binarySearchCode := `#include <cstdio>
#include <cstdlib>
#include <cstring>
int main() {
    char tok[32];
    if (std::scanf("%31s", tok) != 1) return 0;
    if (std::strcmp(tok, "HOLD") == 0) {
        return 0;
    }
    int lo = std::atoi(tok), hi = 0;
    if (std::scanf("%d", &hi) != 1) return 0;
    while (lo <= hi) {
        int mid = lo + (hi - lo) / 2;
        std::printf("%d\n", mid);
        std::fflush(stdout);
        char resp[8];
        if (std::scanf("%7s", resp) != 1) return 0;
        if (resp[0] == '=') return 0;
        if (resp[0] == '<') lo = mid + 1;
        else hi = mid - 1;
    }
    return 0;
}
`

	// 1. Normal multi-round interactive Accepted + interactive log attachment.
	t.Run("Interactive_MultiRound_Accepted", func(t *testing.T) {
		evalID, _ := submitOICode(t, admin, normalProbID, "cpp", binarySearchCode)
		detail := waitForOIEval(t, admin, evalID, 30*time.Second)
		if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != gradereport.VerdictAccepted {
			t.Fatalf("expected Interactive Accepted, got status=%s verdict=%v report=%+v", detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report)
		}
		if detail.Evaluation.Report == nil || len(detail.Evaluation.Report.Artifacts) != 1 {
			t.Fatalf("expected 1 interactive log report_attachment, got %+v", detail.Evaluation.Report)
		}
	})

	// 2. User crashes early -> interactor receives real Linux SIGPIPE (13) -> RuntimeError via real exit_order (NEVER SystemError).
	sigpipeProbID := createInteractiveProb(
		"Real Sandbox Interactive SIGPIPE",
		3000,
		[]map[string]any{{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 100}},
		map[string]string{"cases/1.in": "sigpipe 42\n", "cases/1.out": "42\n"},
	)

	t.Run("Interactive_UserCrash_InteractorSIGPIPE_RuntimeError", func(t *testing.T) {
		crashCode := `#include <cstdio>
int main() {
    int lo = 0, hi = 0;
    if (std::scanf("%d %d", &lo, &hi) != 2) return 0;
    std::printf("50\n");
    std::fflush(stdout);
    volatile int *p = nullptr;
    *p = 1;
    return 0;
}
`
		evalID, _ := submitOICode(t, admin, sigpipeProbID, "cpp", crashCode)
		detail := waitForOIEval(t, admin, evalID, 30*time.Second)
		if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != gradereport.VerdictRuntimeError {
			t.Fatalf("expected Interactive user crash + interactor SIGPIPE -> Completed/RuntimeError (NEVER SystemError), got status=%s verdict=%v report=%+v",
				detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report)
		}
		cr, ok := findCaseRun(detail.Evaluation.Report, "1")
		if !ok {
			t.Fatalf("missing case run 1: %+v", detail.Evaluation.Report)
		}
		userSig, _ := metricInt64(cr.Metrics, "signal")
		interSig, _ := metricInt64(cr.Metrics, "interactor_signal")
		userOrder, _ := metricInt64(cr.Metrics, "exit_order")
		interOrder, _ := metricInt64(cr.Metrics, "interactor_exit_order")
		if userSig != 11 {
			t.Fatalf("expected user SIGSEGV (11), got metrics=%+v", cr.Metrics)
		}
		if interSig != 13 {
			t.Fatalf("expected interactor real SIGPIPE (13), got metrics=%+v", cr.Metrics)
		}
		if userOrder <= 0 || interOrder <= 0 || userOrder >= interOrder {
			t.Fatalf("expected real exit_order with user (%d) < interactor (%d), got metrics=%+v", userOrder, interOrder, cr.Metrics)
		}
	})

	// 3. User forgets to flush stdout -> mutual deadlock hitting clock_limit -> TimeLimitExceeded.
	t.Run("Interactive_NoFlushDeadlock_TimeLimitExceeded", func(t *testing.T) {
		deadlockCode := `#include <cstdio>
int main() {
    static char outbuf[8192];
    std::setvbuf(stdout, outbuf, _IOFBF, sizeof(outbuf));
    int lo = 0, hi = 0;
    if (std::scanf("%d %d", &lo, &hi) != 2) return 0;
    // Deliberately omit fflush(stdout) so output stays buffered and both sides block on read.
    std::printf("50\n");
    char resp[8];
    if (std::scanf("%7s", resp) == 1) {
        std::printf("50\n");
    }
    return 0;
}
`
		evalID, _ := submitOICode(t, admin, normalProbID, "cpp", deadlockCode)
		detail := waitForOIEval(t, admin, evalID, 30*time.Second)
		if detail.Evaluation.Status != "Completed" || detail.Evaluation.Verdict == nil || *detail.Evaluation.Verdict != gradereport.VerdictTimeLimitExceeded {
			t.Fatalf("expected Interactive deadlock -> Completed/TimeLimitExceeded, got status=%s verdict=%v report=%+v",
				detail.Evaluation.Status, detail.Evaluation.Verdict, detail.Evaluation.Report)
		}
	})

	// 4. Admin cancels in-flight interactive Evaluation -> immediate cgroup.kill cleanup with zero lingering processes.
	cancelProbID := createInteractiveProb(
		"Real Sandbox Interactive Cancel",
		20000,
		[]map[string]any{
			{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 50},
			{"id": "2", "input": "cases/2.in", "output": "cases/2.out", "points": 50},
		},
		map[string]string{
			"cases/1.in": "normal 42\n", "cases/1.out": "42\n",
			"cases/2.in": "hold 0\n", "cases/2.out": "0\n",
		},
	)

	t.Run("Interactive_AdminCancel_ImmediateCgroupKill", func(t *testing.T) {
		gjExec := dialRawGoJudgeExecutor(t, goJudgeAddr)

		holdCode := `#include <cstdio>
#include <cstdlib>
#include <cstring>
#include <unistd.h>
int main() {
    char tok[32];
    if (std::scanf("%31s", tok) != 1) return 0;
    if (std::strcmp(tok, "HOLD") == 0) {
        for (int i = 0; i < 600; ++i) {
            usleep(100000);
        }
        return 0;
    }
    int lo = std::atoi(tok), hi = 0;
    if (std::scanf("%d", &hi) != 1) return 0;
    while (lo <= hi) {
        int mid = lo + (hi - lo) / 2;
        std::printf("%d\n", mid);
        std::fflush(stdout);
        char resp[8];
        if (std::scanf("%7s", resp) != 1) return 0;
        if (resp[0] == '=') return 0;
        if (resp[0] == '<') lo = mid + 1;
        else hi = mid - 1;
    }
    return 0;
}
`
		evalID, _ := submitOICode(t, admin, cancelProbID, "cpp", holdCode)

		// Deterministically wait until case 1 completes and case 2 is actively running in go-judge.
		// ProgressCoalescer flushes every 200ms on h.Clock, so advance FakeClock while polling live_progress.
		waitEventually(t, 20*time.Second, func() bool {
			h.Clock.Advance(250 * time.Millisecond)
			resp := admin.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
			defer resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				return false
			}
			var body struct {
				Evaluation struct {
					Status       string                          `json:"status"`
					LiveProgress *stageddag.LiveProgressSnapshot `json:"live_progress"`
				} `json:"evaluation"`
			}
			if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
				return false
			}
			if body.Evaluation.LiveProgress == nil {
				return false
			}
			return body.Evaluation.LiveProgress.CompletedCases >= 1
		})

		// Let case 2 spawn both sandbox processes inside go-judge.
		time.Sleep(350 * time.Millisecond)

		cancelStart := time.Now()
		responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+evalID+"/cancel", nil), http.StatusOK, nil)

		canceled := waitForOIEval(t, admin, evalID, 10*time.Second)
		if canceled.Evaluation.Status != "Canceled" {
			t.Fatalf("expected Canceled after admin cancel, got status=%s verdict=%v", canceled.Evaluation.Status, canceled.Evaluation.Verdict)
		}
		if elapsed := time.Since(cancelStart); elapsed > 6*time.Second {
			t.Fatalf("admin cancel took %v (expected immediate cgroup.kill far below 20s clock_limit)", elapsed)
		}

		// Verify all staged FileHandles in go-judge are reclaimed on cancel (zero FileStore leaks).
		waitEventually(t, 5*time.Second, func() bool {
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			fl, err := gjExec.FileList(ctx, &emptypb.Empty{})
			if err != nil {
				return false
			}
			return len(fl.GetFileIDs()) == 0
		})

		// Immediately submit a fast interactive evaluation on the same 1-slot isolated_single node
		// to prove the canceled dual-process tree released its slot and go-judge worker immediately.
		followupStart := time.Now()
		followEvalID, _ := submitOICode(t, admin, normalProbID, "cpp", binarySearchCode)
		followDetail := waitForOIEval(t, admin, followEvalID, 15*time.Second)
		if followDetail.Evaluation.Status != "Completed" || followDetail.Evaluation.Verdict == nil || *followDetail.Evaluation.Verdict != gradereport.VerdictAccepted {
			t.Fatalf("follow-up interactive eval after cancel failed: status=%s verdict=%v report=%+v",
				followDetail.Evaluation.Status, followDetail.Evaluation.Verdict, followDetail.Evaluation.Report)
		}
		if elapsed := time.Since(followupStart); elapsed > 12*time.Second {
			t.Fatalf("follow-up eval took %v; canceled interactive task may not have released slot promptly", elapsed)
		}

		// When container name is provided (CI / local Docker E2E), inspect container process table
		// directly to prove zero lingering sandbox processes remain after cgroup.kill.
		if container := strings.TrimSpace(os.Getenv(envGoJudgeContainer)); container != "" {
			waitEventually(t, 5*time.Second, func() bool {
				out, err := exec.Command("docker", "exec", container, "ps", "-eo", "pid,comm").CombinedOutput()
				if err != nil {
					return false
				}
				lines := strings.Split(string(out), "\n")
				for _, line := range lines {
					fields := strings.Fields(line)
					if len(fields) < 2 {
						continue
					}
					comm := fields[1]
					if comm == "main" || comm == "interactor" {
						return false
					}
				}
				return true
			})
		}
	})
}
