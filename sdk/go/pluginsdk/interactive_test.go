package pluginsdk_test

import (
	"context"
	"math"
	"os"
	"path/filepath"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/sdk/go/pluginsdk"
)

func TestRunInteractive_PipeWiringAndExitOrderPrecedence_ViaFakeHostService(t *testing.T) {
	tests := []struct {
		name              string
		userRes           *simulsysv1.ProcessResult
		interactorRes     *simulsysv1.ProcessResult
		interactorStderr  string
		wantVerdict       string
		wantScore         float64
		wantConfigInvalid bool
	}{
		{
			name: "normal AC when interactor exits 0",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 1,
				CpuTimeMs: 12,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 2,
			},
			interactorStderr: "ok 5 queries\n",
			wantVerdict:      pluginsdk.VerdictAccepted,
			wantScore:        1.0,
		},
		{
			name: "normal AC when interactor exits 0 first and user subsequently gets SIGPIPE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal:    13,
				ExitOrder: 2,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 1,
			},
			interactorStderr: "ok guessed secret\n",
			wantVerdict:      pluginsdk.VerdictAccepted,
			wantScore:        1.0,
		},
		{
			name: "user OOM takes highest precedence -> MLE even if interactor gets SIGPIPE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED,
				OomKilled: true,
				ExitOrder: 1,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal:    13,
				ExitOrder: 2,
			},
			wantVerdict: pluginsdk.VerdictMemoryLimitExceeded,
			wantScore:   0.0,
		},
		{
			name: "user timeout -> TLE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
				ExitOrder: 1,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
				ExitOrder: 2,
			},
			wantVerdict: pluginsdk.VerdictTimeLimitExceeded,
			wantScore:   0.0,
		},
		{
			name: "both deadlock hitting clock_limit -> TLE",
			userRes: &simulsysv1.ProcessResult{
				Name:        "user",
				Status:      simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
				ClockTimeMs: 5000,
				ExitOrder:   2,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:        "interactor",
				Status:      simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
				ClockTimeMs: 5000,
				ExitOrder:   1,
			},
			wantVerdict: pluginsdk.VerdictTimeLimitExceeded,
			wantScore:   0.0,
		},
		{
			name: "user crashes before interactor while interactor gets SIGPIPE -> RE NEVER SE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal:    11,
				ExitOrder: 1,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal:    13,
				ExitOrder: 2,
			},
			wantVerdict: pluginsdk.VerdictRuntimeError,
			wantScore:   0.0,
		},
		{
			name: "user non-zero exit before interactor reports WA -> RE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode:  1,
				ExitOrder: 1,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode:  1,
				ExitOrder: 2,
			},
			interactorStderr: "wrong answer unexpected eof\n",
			wantVerdict:      pluginsdk.VerdictRuntimeError,
			wantScore:        0.0,
		},
		{
			name: "user exits 0 early before interactor gets SIGPIPE -> WA not SE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 1,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal:    13,
				ExitOrder: 2,
			},
			wantVerdict: pluginsdk.VerdictWrongAnswer,
			wantScore:   0.0,
		},
		{
			name: "interactor testlib WA exit 1",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 2,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode:  1,
				ExitOrder: 1,
			},
			interactorStderr: "wrong answer too many queries\n",
			wantVerdict:      pluginsdk.VerdictWrongAnswer,
			wantScore:        0.0,
		},
		{
			name: "interactor testlib partial exit 7",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 2,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode:  7,
				ExitOrder: 1,
			},
			interactorStderr: "points 0.40 20 queries used\n",
			wantVerdict:      pluginsdk.VerdictPartial,
			wantScore:        0.40,
		},
		{
			name: "interactor testlib FAIL exit 3 -> ProblemConfigInvalid",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 2,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode:  3,
				ExitOrder: 1,
			},
			interactorStderr:  "FAIL corrupted test input\n",
			wantVerdict:       pluginsdk.VerdictSystemError,
			wantScore:         0.0,
			wantConfigInvalid: true,
		},
		{
			name: "unexpected interactor crash (SIGSEGV before user) -> SE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 2,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal:    11,
				ExitOrder: 1,
			},
			wantVerdict: pluginsdk.VerdictSystemError,
			wantScore:   0.0,
		},
		{
			name: "interactor crashes with SIGSEGV even after user exited 0 -> SE",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitOrder: 1,
			},
			interactorRes: &simulsysv1.ProcessResult{
				Name:      "interactor",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal:    11,
				ExitOrder: 2,
			},
			wantVerdict: pluginsdk.VerdictSystemError,
			wantScore:   0.0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			interErrPath := filepath.Join(dir, "interactor.err")

			fake := pluginsdk.NewFakeHostService()
			fake.OnRunProcessGroup = func(_ context.Context, _ string, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
				// Verify bidirectional pipe wiring: user:1->interactor:0 and interactor:1->user:0.
				if len(req.GetProcesses()) != 2 {
					t.Errorf("expected 2 processes, got %d", len(req.GetProcesses()))
				}
				if len(req.GetPipeMappings()) != 2 {
					t.Fatalf("expected 2 pipe mappings, got %d", len(req.GetPipeMappings()))
				}
				p0, p1 := req.GetPipeMappings()[0], req.GetPipeMappings()[1]
				if p0.GetFromProcess() != "user" || p0.GetFromFd() != 1 || p0.GetToProcess() != "interactor" || p0.GetToFd() != 0 {
					t.Errorf("unexpected pipe[0]: %+v", p0)
				}
				if p1.GetFromProcess() != "interactor" || p1.GetFromFd() != 1 || p1.GetToProcess() != "user" || p1.GetToFd() != 0 {
					t.Errorf("unexpected pipe[1]: %+v", p1)
				}
				if req.GetClockLimitMs() != 5000 {
					t.Errorf("expected clock_limit_ms=5000, got %d", req.GetClockLimitMs())
				}
				if interErrPath != "" {
					_ = os.WriteFile(interErrPath, []byte(tc.interactorStderr), 0o600)
				}
				return &simulsysv1.RunProcessGroupResponse{
					Results: []*simulsysv1.ProcessResult{tc.userRes, tc.interactorRes},
				}, nil
			}

			out, err := pluginsdk.RunInteractive(context.Background(), fake, "tok-int", pluginsdk.RunInteractiveRequest{
				UserProcess: &simulsysv1.ProcessSpec{
					Name:       "user",
					Argv:       []string{"./main"},
					CpuLimitMs: 1000,
				},
				InteractorProcess: &simulsysv1.ProcessSpec{
					Name:       "interactor",
					Argv:       []string{"./interactor", "input.in", "tout.txt"},
					StderrPath: interErrPath,
					CpuLimitMs: 3000,
				},
				ClockLimitMs:  5000,
				GracePeriodMs: 2000,
			})
			if err != nil {
				t.Fatalf("RunInteractive failed: %v", err)
			}
			if out.Verdict != tc.wantVerdict {
				t.Fatalf("verdict=%q, want %q (note=%q)", out.Verdict, tc.wantVerdict, out.Note)
			}
			if math.Abs(out.Score-tc.wantScore) > 1e-9 {
				t.Fatalf("score=%v, want %v", out.Score, tc.wantScore)
			}
			if out.ProblemConfigInvalid != tc.wantConfigInvalid {
				t.Fatalf("ProblemConfigInvalid=%v, want %v", out.ProblemConfigInvalid, tc.wantConfigInvalid)
			}
		})
	}
}
