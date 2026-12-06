package pluginsdk

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

type sdkConformanceSuite struct {
	BuiltInCheckerCases []struct {
		Name            string  `json:"name"`
		Mode            string  `json:"mode"`
		AbsTol          float64 `json:"abs_tol"`
		RelTol          float64 `json:"rel_tol"`
		Actual          string  `json:"actual"`
		Expected        string  `json:"expected"`
		ExpectedVerdict string  `json:"expected_verdict"`
	} `json:"builtin_checker_cases"`
	InteractiveCases []struct {
		Name                         string              `json:"name"`
		ClockLimitMs                 int64               `json:"clock_limit_ms"`
		User                         conformanceProcSpec `json:"user"`
		Interactor                   conformanceProcSpec `json:"interactor"`
		InteractorStderr             string              `json:"interactor_stderr"`
		ExpectedVerdict              string              `json:"expected_verdict"`
		ExpectedScore                float64             `json:"expected_score"`
		ExpectedProblemConfigInvalid bool                `json:"expected_problem_config_invalid"`
	} `json:"interactive_cases"`
}

type conformanceProcSpec struct {
	Status      string `json:"status"`
	ExitCode    int32  `json:"exit_code"`
	Signal      int32  `json:"signal"`
	OOMKilled   bool   `json:"oom_killed"`
	OLE         bool   `json:"ole"`
	ExitOrder   int32  `json:"exit_order"`
	ClockTimeMs int64  `json:"clock_time_ms"`
}

func (p conformanceProcSpec) toProto(name string) *simulsysv1.ProcessResult {
	statusMap := map[string]simulsysv1.ProcessStatus{
		"OK":                    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
		"TIME_LIMIT_EXCEEDED":   simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
		"MEMORY_LIMIT_EXCEEDED": simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED,
		"OUTPUT_LIMIT_EXCEEDED": simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED,
		"RUNTIME_ERROR":         simulsysv1.ProcessStatus_PROCESS_STATUS_RUNTIME_ERROR,
		"NONZERO_EXIT":          simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
		"SIGNALED":              simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
		"DANGEROUS_SYSCALL":     simulsysv1.ProcessStatus_PROCESS_STATUS_DANGEROUS_SYSCALL,
		"INTERNAL_ERROR":        simulsysv1.ProcessStatus_PROCESS_STATUS_INTERNAL_ERROR,
	}
	return &simulsysv1.ProcessResult{
		Name:        name,
		Status:      statusMap[p.Status],
		ExitCode:    p.ExitCode,
		Signal:      p.Signal,
		OomKilled:   p.OOMKilled,
		Ole:         p.OLE,
		ExitOrder:   p.ExitOrder,
		ClockTimeMs: p.ClockTimeMs,
	}
}

func loadSDKConformanceSuite(t *testing.T) sdkConformanceSuite {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("unable to resolve conformance_test.go path")
	}
	fixturePath := filepath.Join(filepath.Dir(thisFile), "..", "..", "..", "testdata", "sdk_conformance", "interactive_and_checker.json")
	raw, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatalf("read conformance fixture %s: %v", fixturePath, err)
	}
	var suite sdkConformanceSuite
	if err := json.Unmarshal(raw, &suite); err != nil {
		t.Fatalf("unmarshal conformance fixture: %v", err)
	}
	return suite
}

func TestSDKConformance_BuiltInCheckerAndInteractive(t *testing.T) {
	suite := loadSDKConformanceSuite(t)

	for _, tc := range suite.BuiltInCheckerCases {
		t.Run("checker/"+tc.Name, func(t *testing.T) {
			out := CheckBuiltIn(CheckerConfig{
				Kind:   tc.Mode,
				AbsTol: tc.AbsTol,
				RelTol: tc.RelTol,
			}, []byte(tc.Actual), []byte(tc.Expected))
			if out.Verdict != tc.ExpectedVerdict {
				t.Fatalf("verdict=%q, want %q (note=%q)", out.Verdict, tc.ExpectedVerdict, out.Note)
			}
		})
	}

	for _, tc := range suite.InteractiveCases {
		t.Run("interactive/"+tc.Name, func(t *testing.T) {
			tmpDir := t.TempDir()
			stderrPath := filepath.Join(tmpDir, "interactor.stderr")
			if err := os.WriteFile(stderrPath, []byte(tc.InteractorStderr), 0o600); err != nil {
				t.Fatalf("write interactor stderr: %v", err)
			}

			fake := NewFakeHostService()
			fake.OnRunProcessGroup = func(_ context.Context, _ string, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
				for _, proc := range req.GetProcesses() {
					if proc.GetStdinPath() != "" || proc.GetStdoutPath() != "" {
						t.Errorf("piped process %q kept stdin_path=%q or stdout_path=%q", proc.GetName(), proc.GetStdinPath(), proc.GetStdoutPath())
					}
				}
				return &simulsysv1.RunProcessGroupResponse{
					Results: []*simulsysv1.ProcessResult{
						tc.User.toProto("user"),
						tc.Interactor.toProto("interactor"),
					},
				}, nil
			}

			out, err := RunInteractive(context.Background(), fake, "tok-conformance", RunInteractiveRequest{
				UserProcess: &simulsysv1.ProcessSpec{
					Name:       "user",
					Argv:       []string{"./sol"},
					StdinPath:  "/should/be/cleared.in",
					StdoutPath: "/should/be/cleared.out",
				},
				InteractorProcess: &simulsysv1.ProcessSpec{
					Name:       "interactor",
					Argv:       []string{"./interactor"},
					StdinPath:  "/should/be/cleared.in",
					StdoutPath: "/should/be/cleared.out",
					StderrPath: stderrPath,
				},
				ClockLimitMs: tc.ClockLimitMs,
			})
			if err != nil {
				t.Fatalf("RunInteractive returned error: %v", err)
			}
			if out.Verdict != tc.ExpectedVerdict {
				t.Fatalf("verdict=%q, want %q (note=%q)", out.Verdict, tc.ExpectedVerdict, out.Note)
			}
			if math.Abs(out.Score-tc.ExpectedScore) > 1e-9 {
				t.Fatalf("score=%v, want %v", out.Score, tc.ExpectedScore)
			}
			if out.ProblemConfigInvalid != tc.ExpectedProblemConfigInvalid {
				t.Fatalf("problem_config_invalid=%v, want %v", out.ProblemConfigInvalid, tc.ExpectedProblemConfigInvalid)
			}
		})
	}
}
