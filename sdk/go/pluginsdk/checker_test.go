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

func TestCheckBuiltIn_TableDriven(t *testing.T) {
	tests := []struct {
		name        string
		cfg         pluginsdk.CheckerConfig
		actual      string
		expected    string
		wantVerdict string
		wantScore   float64
	}{
		// token_ignore_ws
		{
			name:        "token_ignore_ws exact match",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerTokenIgnoreWS},
			actual:      "1 2 3\n",
			expected:    "1 2 3\n",
			wantVerdict: pluginsdk.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name:        "token_ignore_ws ignores trailing spaces CRLF and trailing blank lines",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerTokenIgnoreWS},
			actual:      "1   2 \r\n3\t \n\n\n",
			expected:    "1 2\n3\n",
			wantVerdict: pluginsdk.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name:        "token_ignore_ws empty and whitespace only",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerTokenIgnoreWS},
			actual:      "   \r\n\t\n",
			expected:    "",
			wantVerdict: pluginsdk.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name:        "token_ignore_ws token mismatch",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerTokenIgnoreWS},
			actual:      "1 2 4\n",
			expected:    "1 2 3\n",
			wantVerdict: pluginsdk.VerdictWrongAnswer,
			wantScore:   0.0,
		},
		{
			name:        "token_ignore_ws extra token",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerTokenIgnoreWS},
			actual:      "1 2 3 4\n",
			expected:    "1 2 3\n",
			wantVerdict: pluginsdk.VerdictWrongAnswer,
			wantScore:   0.0,
		},

		// strict_bytes
		{
			name:        "strict_bytes exact match",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerStrictBytes},
			actual:      "hello\nworld\n",
			expected:    "hello\nworld\n",
			wantVerdict: pluginsdk.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name:        "strict_bytes rejects trailing space",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerStrictBytes},
			actual:      "hello \nworld\n",
			expected:    "hello\nworld\n",
			wantVerdict: pluginsdk.VerdictWrongAnswer,
			wantScore:   0.0,
		},
		{
			name:        "strict_bytes rejects CRLF vs LF",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerStrictBytes},
			actual:      "hello\r\n",
			expected:    "hello\n",
			wantVerdict: pluginsdk.VerdictWrongAnswer,
			wantScore:   0.0,
		},

		// float_tolerance
		{
			name:        "float_tolerance within absolute error",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerFloatTolerance, AbsTol: 1e-6, RelTol: 1e-6},
			actual:      "0.0000005 3.1415926\n",
			expected:    "0.0 3.1415920\n",
			wantVerdict: pluginsdk.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name:        "float_tolerance within relative error for large numbers",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerFloatTolerance, AbsTol: 1e-6, RelTol: 1e-4},
			actual:      "1000000.5\n",
			expected:    "1000000.0\n",
			wantVerdict: pluginsdk.VerdictAccepted,
			wantScore:   1.0,
		},
		{
			name:        "float_tolerance exceeds both abs and rel error",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerFloatTolerance, AbsTol: 1e-6, RelTol: 1e-6},
			actual:      "1.001\n",
			expected:    "1.000\n",
			wantVerdict: pluginsdk.VerdictWrongAnswer,
			wantScore:   0.0,
		},
		{
			name:        "float_tolerance rejects NaN and Inf",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerFloatTolerance, AbsTol: 1e-6, RelTol: 1e-6},
			actual:      "NaN\n",
			expected:    "1.0\n",
			wantVerdict: pluginsdk.VerdictWrongAnswer,
			wantScore:   0.0,
		},
		{
			name:        "float_tolerance mixed text and numbers",
			cfg:         pluginsdk.CheckerConfig{Kind: pluginsdk.CheckerFloatTolerance, AbsTol: 1e-4},
			actual:      "YES 2.71825\n",
			expected:    "YES 2.71828\n",
			wantVerdict: pluginsdk.VerdictAccepted,
			wantScore:   1.0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := pluginsdk.CheckBuiltIn(tc.cfg, []byte(tc.actual), []byte(tc.expected))
			if got.Verdict != tc.wantVerdict {
				t.Fatalf("verdict=%q, want %q (note=%q)", got.Verdict, tc.wantVerdict, got.Note)
			}
			if math.Abs(got.Score-tc.wantScore) > 1e-9 {
				t.Fatalf("score=%v, want %v", got.Score, tc.wantScore)
			}
		})
	}
}

func TestRunWithChecker_UserVerdictsAndTestlibSPJ_ViaFakeHostService(t *testing.T) {
	tests := []struct {
		name              string
		userRes           *simulsysv1.ProcessResult
		userOut           string
		checkerKind       string
		checkerRes        *simulsysv1.ProcessResult
		checkerStderr     string
		wantVerdict       string
		wantScore         float64
		wantConfigInvalid bool
		wantCheckerCalls  int
	}{
		{
			name: "user TLE short-circuits without invoking checker",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
			},
			checkerKind:      pluginsdk.CheckerCustomTestlib,
			wantVerdict:      pluginsdk.VerdictTimeLimitExceeded,
			wantScore:        0.0,
			wantCheckerCalls: 0,
		},
		{
			name: "user MLE short-circuits without invoking checker",
			userRes: &simulsysv1.ProcessResult{
				Name:      "user",
				Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED,
				OomKilled: true,
			},
			checkerKind:      pluginsdk.CheckerCustomTestlib,
			wantVerdict:      pluginsdk.VerdictMemoryLimitExceeded,
			wantScore:        0.0,
			wantCheckerCalls: 0,
		},
		{
			name: "user OLE short-circuits without invoking checker",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED,
				Ole:    true,
			},
			checkerKind:      pluginsdk.CheckerCustomTestlib,
			wantVerdict:      pluginsdk.VerdictOutputLimitExceeded,
			wantScore:        0.0,
			wantCheckerCalls: 0,
		},
		{
			name: "user RE short-circuits without invoking checker",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
				Signal: 11,
			},
			checkerKind:      pluginsdk.CheckerCustomTestlib,
			wantVerdict:      pluginsdk.VerdictRuntimeError,
			wantScore:        0.0,
			wantCheckerCalls: 0,
		},
		{
			name: "testlib SPJ exit 0 is Accepted",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			},
			userOut:     "42\n",
			checkerKind: pluginsdk.CheckerCustomTestlib,
			checkerRes: &simulsysv1.ProcessResult{
				Name:     "checker",
				Status:   simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
				ExitCode: 0,
			},
			checkerStderr:    "ok 1 number\n",
			wantVerdict:      pluginsdk.VerdictAccepted,
			wantScore:        1.0,
			wantCheckerCalls: 1,
		},
		{
			name: "testlib SPJ exit 1 is WrongAnswer",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			},
			userOut:     "41\n",
			checkerKind: pluginsdk.CheckerCustomTestlib,
			checkerRes: &simulsysv1.ProcessResult{
				Name:     "checker",
				Status:   simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode: 1,
			},
			checkerStderr:    "wrong answer expected 42 found 41\n",
			wantVerdict:      pluginsdk.VerdictWrongAnswer,
			wantScore:        0.0,
			wantCheckerCalls: 1,
		},
		{
			name: "testlib SPJ exit 2 (PE) is WrongAnswer",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			},
			userOut:     "abc\n",
			checkerKind: pluginsdk.CheckerCustomTestlib,
			checkerRes: &simulsysv1.ProcessResult{
				Name:     "checker",
				Status:   simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode: 2,
			},
			checkerStderr:    "wrong output format expected integer\n",
			wantVerdict:      pluginsdk.VerdictWrongAnswer,
			wantScore:        0.0,
			wantCheckerCalls: 1,
		},
		{
			name: "testlib SPJ exit 7 parses normalized points",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			},
			userOut:     "partial\n",
			checkerKind: pluginsdk.CheckerCustomTestlib,
			checkerRes: &simulsysv1.ProcessResult{
				Name:     "checker",
				Status:   simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode: 7,
			},
			checkerStderr:    "points 0.65 good approximation\n",
			wantVerdict:      pluginsdk.VerdictPartial,
			wantScore:        0.65,
			wantCheckerCalls: 1,
		},
		{
			name: "testlib SPJ exit 7 with malformed points triggers ProblemConfigInvalid",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			},
			userOut:     "partial\n",
			checkerKind: pluginsdk.CheckerCustomTestlib,
			checkerRes: &simulsysv1.ProcessResult{
				Name:     "checker",
				Status:   simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode: 7,
			},
			checkerStderr:     "no points keyword here\n",
			wantVerdict:       pluginsdk.VerdictSystemError,
			wantScore:         0.0,
			wantConfigInvalid: true,
			wantCheckerCalls:  1,
		},
		{
			name: "testlib SPJ exit 3 (FAIL) triggers ProblemConfigInvalid",
			userRes: &simulsysv1.ProcessResult{
				Name:   "user",
				Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			},
			userOut:     "42\n",
			checkerKind: pluginsdk.CheckerCustomTestlib,
			checkerRes: &simulsysv1.ProcessResult{
				Name:     "checker",
				Status:   simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
				ExitCode: 3,
			},
			checkerStderr:     "FAIL jury answer is invalid\n",
			wantVerdict:       pluginsdk.VerdictSystemError,
			wantScore:         0.0,
			wantConfigInvalid: true,
			wantCheckerCalls:  1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			inPath := filepath.Join(dir, "1.in")
			ansPath := filepath.Join(dir, "1.ans")
			outPath := filepath.Join(dir, "user.out")
			chkErrPath := filepath.Join(dir, "checker.err")
			chkBinPath := filepath.Join(dir, "checker")

			_ = os.WriteFile(inPath, []byte("10 32\n"), 0o600)
			_ = os.WriteFile(ansPath, []byte("42\n"), 0o600)
			_ = os.WriteFile(chkBinPath, []byte("fake-checker-bin"), 0o600)

			fake := pluginsdk.NewFakeHostService()
			fh, err := fake.StageFile(context.Background(), "tok-1", chkBinPath)
			if err != nil {
				t.Fatalf("StageFile: %v", err)
			}

			checkerCalls := 0
			fake.OnRunProcess = func(_ context.Context, _ string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
				if spec.GetName() == "user" {
					if tc.userRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_OK {
						_ = os.WriteFile(outPath, []byte(tc.userOut), 0o600)
					}
					return tc.userRes, nil
				}
				checkerCalls++
				if spec.GetStderrPath() != "" {
					_ = os.WriteFile(spec.GetStderrPath(), []byte(tc.checkerStderr), 0o600)
				}
				// Verify standard testlib argv: ./checker input.in user.out answer.ans
				if len(spec.GetArgv()) != 4 || spec.GetArgv()[1] != "input.in" || spec.GetArgv()[2] != "user.out" || spec.GetArgv()[3] != "answer.ans" {
					t.Errorf("unexpected checker argv: %v", spec.GetArgv())
				}
				return tc.checkerRes, nil
			}

			outcome, err := pluginsdk.RunWithChecker(context.Background(), fake, "tok-1", pluginsdk.RunWithCheckerRequest{
				UserProcess: &simulsysv1.ProcessSpec{
					Name:       "user",
					Argv:       []string{"./main"},
					StdinPath:  inPath,
					StdoutPath: outPath,
				},
				InputPath:         inPath,
				ExpectedPath:      ansPath,
				ActualOutputPath:  outPath,
				CheckerStderrPath: chkErrPath,
				Checker: pluginsdk.CheckerConfig{
					Kind:       tc.checkerKind,
					FileHandle: fh,
				},
			})
			if err != nil {
				t.Fatalf("RunWithChecker returned unexpected error: %v", err)
			}
			if checkerCalls != tc.wantCheckerCalls {
				t.Fatalf("checkerCalls=%d, want %d", checkerCalls, tc.wantCheckerCalls)
			}
			if outcome.Verdict != tc.wantVerdict {
				t.Fatalf("verdict=%q, want %q (note=%q)", outcome.Verdict, tc.wantVerdict, outcome.Note)
			}
			if math.Abs(outcome.Score-tc.wantScore) > 1e-9 {
				t.Fatalf("score=%v, want %v", outcome.Score, tc.wantScore)
			}
			if outcome.ProblemConfigInvalid != tc.wantConfigInvalid {
				t.Fatalf("ProblemConfigInvalid=%v, want %v", outcome.ProblemConfigInvalid, tc.wantConfigInvalid)
			}
			if fake.ConcurrencyViolations() != 0 {
				t.Fatalf("unexpected concurrency violations: %d", fake.ConcurrencyViolations())
			}
		})
	}
}
