package pluginsdk

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"strconv"
	"strings"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

// Canonical Verdict strings matching Panel GradeReport invariants.
const (
	VerdictAccepted            = "Accepted"
	VerdictPartial             = "Partial"
	VerdictWrongAnswer         = "WrongAnswer"
	VerdictCompileError        = "CompileError"
	VerdictTimeLimitExceeded   = "TimeLimitExceeded"
	VerdictMemoryLimitExceeded = "MemoryLimitExceeded"
	VerdictOutputLimitExceeded = "OutputLimitExceeded"
	VerdictRuntimeError        = "RuntimeError"
	VerdictSystemError         = "SystemError"
	VerdictSkipped             = "Skipped"
)

// Built-in and custom checker kinds supported by RunWithChecker.
const (
	CheckerTokenIgnoreWS  = "token_ignore_ws"
	CheckerStrictBytes    = "strict_bytes"
	CheckerFloatTolerance = "float_tolerance"
	CheckerCustomTestlib  = "custom_testlib"

	defaultFloatTolerance   = 1e-6
	defaultCheckerCPUMs     = int64(5_000)
	defaultCheckerClockMs   = int64(10_000)
	defaultCheckerMemoryMB  = int64(512)
	defaultCheckerMaxOut    = int64(64 * 1024)
	maxCheckerNoteBytes     = 2048
)

var testlibPointsRe = regexp.MustCompile(`(?i)\bpoints\s+([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)`)

// CheckerConfig configures how RunWithChecker validates user output against expected answer.
type CheckerConfig struct {
	Kind           string
	AbsTol         float64
	RelTol         float64
	BinaryPath     string
	FileHandle     string
	Argv           []string
	CPULimitMs     int64
	ClockLimitMs   int64
	MemoryLimitMB  int64
	MaxOutputBytes int64
}

// RunWithCheckerRequest bundles the user process spec, host file paths, and checker configuration.
type RunWithCheckerRequest struct {
	UserProcess       *simulsysv1.ProcessSpec
	InputPath         string
	ExpectedPath      string
	ActualOutputPath  string
	CheckerStderrPath string
	Checker           CheckerConfig
}

// CheckOutcome captures the normalized Verdict, [0,1] score, diagnostic note, and raw process results.
type CheckOutcome struct {
	Verdict              string
	Score                float64
	Note                 string
	ProblemConfigInvalid bool
	UserResult           *simulsysv1.ProcessResult
	CheckerResult        *simulsysv1.ProcessResult
}

// ClassifyUserProcess converts a sandboxed user ProcessResult into a Verdict.
// Returns ok=true only when the process exited cleanly (PROCESS_STATUS_OK).
func ClassifyUserProcess(res *simulsysv1.ProcessResult) (verdict string, note string, ok bool) {
	if res == nil {
		return VerdictSystemError, "empty process result", false
	}
	if res.GetOomKilled() || res.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED {
		return VerdictMemoryLimitExceeded, "memory limit exceeded", false
	}
	if res.GetOle() || res.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED {
		return VerdictOutputLimitExceeded, "output limit exceeded", false
	}
	switch res.GetStatus() {
	case simulsysv1.ProcessStatus_PROCESS_STATUS_OK:
		return "", "", true
	case simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED:
		return VerdictTimeLimitExceeded, "time limit exceeded", false
	case simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT:
		return VerdictRuntimeError, fmt.Sprintf("non-zero exit code %d", res.GetExitCode()), false
	case simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED:
		return VerdictRuntimeError, fmt.Sprintf("terminated by signal %d", res.GetSignal()), false
	case simulsysv1.ProcessStatus_PROCESS_STATUS_RUNTIME_ERROR:
		msg := strings.TrimSpace(res.GetErrorMessage())
		if msg == "" {
			msg = "runtime error"
		}
		return VerdictRuntimeError, msg, false
	case simulsysv1.ProcessStatus_PROCESS_STATUS_DANGEROUS_SYSCALL:
		return VerdictRuntimeError, "disallowed system call", false
	default:
		msg := strings.TrimSpace(res.GetErrorMessage())
		if msg == "" {
			msg = fmt.Sprintf("sandbox internal error (%v)", res.GetStatus())
		}
		return VerdictSystemError, msg, false
	}
}

// CheckBuiltIn executes one of the three zero-compile built-in checkers:
// token_ignore_ws, strict_bytes, or float_tolerance.
func CheckBuiltIn(cfg CheckerConfig, actual, expected []byte) CheckOutcome {
	kind := strings.TrimSpace(cfg.Kind)
	if kind == "" {
		kind = CheckerTokenIgnoreWS
	}
	switch kind {
	case CheckerTokenIgnoreWS:
		return checkTokenIgnoreWS(actual, expected)
	case CheckerStrictBytes:
		return checkStrictBytes(actual, expected)
	case CheckerFloatTolerance:
		return checkFloatTolerance(actual, expected, cfg.AbsTol, cfg.RelTol)
	default:
		return CheckOutcome{
			Verdict:              VerdictSystemError,
			Score:                0,
			Note:                 fmt.Sprintf("unsupported built-in checker kind %q", kind),
			ProblemConfigInvalid: true,
		}
	}
}

func checkTokenIgnoreWS(actual, expected []byte) CheckOutcome {
	expToks := strings.Fields(string(expected))
	actToks := strings.Fields(string(actual))
	minLen := min(len(expToks), len(actToks))
	for i := range minLen {
		if actToks[i] != expToks[i] {
			return CheckOutcome{
				Verdict: VerdictWrongAnswer,
				Score:   0,
				Note:    fmt.Sprintf("token %d mismatch: expected %q, got %q", i+1, truncateSnippet(expToks[i], 64), truncateSnippet(actToks[i], 64)),
			}
		}
	}
	if len(actToks) != len(expToks) {
		return CheckOutcome{
			Verdict: VerdictWrongAnswer,
			Score:   0,
			Note:    fmt.Sprintf("token count mismatch: expected %d, got %d", len(expToks), len(actToks)),
		}
	}
	return CheckOutcome{
		Verdict: VerdictAccepted,
		Score:   1.0,
		Note:    fmt.Sprintf("ok %d token(s)", len(expToks)),
	}
}

func checkStrictBytes(actual, expected []byte) CheckOutcome {
	if bytes.Equal(actual, expected) {
		return CheckOutcome{
			Verdict: VerdictAccepted,
			Score:   1.0,
			Note:    fmt.Sprintf("ok %d byte(s)", len(expected)),
		}
	}
	minLen := min(len(actual), len(expected))
	for i := range minLen {
		if actual[i] != expected[i] {
			return CheckOutcome{
				Verdict: VerdictWrongAnswer,
				Score:   0,
				Note:    fmt.Sprintf("byte mismatch at offset %d: expected 0x%02x, got 0x%02x", i, expected[i], actual[i]),
			}
		}
	}
	return CheckOutcome{
		Verdict: VerdictWrongAnswer,
		Score:   0,
		Note:    fmt.Sprintf("byte length mismatch: expected %d, got %d", len(expected), len(actual)),
	}
}

func checkFloatTolerance(actual, expected []byte, absTol, relTol float64) CheckOutcome {
	if absTol <= 0 && relTol <= 0 {
		absTol = defaultFloatTolerance
		relTol = defaultFloatTolerance
	}
	expToks := strings.Fields(string(expected))
	actToks := strings.Fields(string(actual))
	minLen := min(len(expToks), len(actToks))
	for i := range minLen {
		expF, expErr := strconv.ParseFloat(expToks[i], 64)
		if expErr == nil && !math.IsNaN(expF) && !math.IsInf(expF, 0) {
			actF, actErr := strconv.ParseFloat(actToks[i], 64)
			if actErr != nil || math.IsNaN(actF) || math.IsInf(actF, 0) {
				return CheckOutcome{
					Verdict: VerdictWrongAnswer,
					Score:   0,
					Note:    fmt.Sprintf("token %d: expected finite float %q, got %q", i+1, expToks[i], truncateSnippet(actToks[i], 64)),
				}
			}
			diff := math.Abs(actF - expF)
			okAbs := absTol > 0 && diff <= absTol
			okRel := relTol > 0 && diff <= relTol*math.Abs(expF)
			if !okAbs && !okRel && diff > 0 {
				return CheckOutcome{
					Verdict: VerdictWrongAnswer,
					Score:   0,
					Note:    fmt.Sprintf("token %d float mismatch: expected %s, got %s (diff=%.3e)", i+1, expToks[i], actToks[i], diff),
				}
			}
			continue
		}
		if actToks[i] != expToks[i] {
			return CheckOutcome{
				Verdict: VerdictWrongAnswer,
				Score:   0,
				Note:    fmt.Sprintf("token %d mismatch: expected %q, got %q", i+1, truncateSnippet(expToks[i], 64), truncateSnippet(actToks[i], 64)),
			}
		}
	}
	if len(actToks) != len(expToks) {
		return CheckOutcome{
			Verdict: VerdictWrongAnswer,
			Score:   0,
			Note:    fmt.Sprintf("token count mismatch: expected %d, got %d", len(expToks), len(actToks)),
		}
	}
	return CheckOutcome{
		Verdict: VerdictAccepted,
		Score:   1.0,
		Note:    fmt.Sprintf("ok %d token(s)", len(expToks)),
	}
}

// ParseTestlibResult interprets a testlib.h-compatible checker or interactor ProcessResult
// and stderr according to standard exit codes:
// 0 = Accepted, 1/2 = WrongAnswer, 7 = Partial (parsing `points <p>` in [0,1]), 3 = FAIL (PROBLEM_CONFIG_INVALID).
func ParseTestlibResult(res *simulsysv1.ProcessResult, stderr []byte) CheckOutcome {
	note := truncateSnippet(strings.TrimSpace(string(stderr)), maxCheckerNoteBytes)
	if res == nil {
		return CheckOutcome{
			Verdict:              VerdictSystemError,
			Score:                0,
			Note:                 "checker returned nil result",
			ProblemConfigInvalid: true,
		}
	}

	switch res.GetStatus() {
	case simulsysv1.ProcessStatus_PROCESS_STATUS_OK:
		return CheckOutcome{
			Verdict:       VerdictAccepted,
			Score:         1.0,
			Note:          note,
			CheckerResult: res,
		}
	case simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT:
		code := res.GetExitCode()
		switch code {
		case 0:
			return CheckOutcome{
				Verdict:       VerdictAccepted,
				Score:         1.0,
				Note:          note,
				CheckerResult: res,
			}
		case 1, 2:
			return CheckOutcome{
				Verdict:       VerdictWrongAnswer,
				Score:         0,
				Note:          note,
				CheckerResult: res,
			}
		case 7:
			p, ok := parseTestlibPoints(stderr)
			if !ok {
				msg := "testlib partial exit (7) missing valid normalized points <p> in [0, 1]"
				if note != "" {
					msg += ": " + note
				}
				return CheckOutcome{
					Verdict:              VerdictSystemError,
					Score:                0,
					Note:                 msg,
					ProblemConfigInvalid: true,
					CheckerResult:        res,
				}
			}
			return CheckOutcome{
				Verdict:       VerdictPartial,
				Score:         p,
				Note:          note,
				CheckerResult: res,
			}
		case 3:
			msg := "checker reported FAIL (exit code 3)"
			if note != "" {
				msg += ": " + note
			}
			return CheckOutcome{
				Verdict:              VerdictSystemError,
				Score:                0,
				Note:                 msg,
				ProblemConfigInvalid: true,
				CheckerResult:        res,
			}
		default:
			msg := fmt.Sprintf("checker exited with unexpected code %d", code)
			if note != "" {
				msg += ": " + note
			}
			return CheckOutcome{
				Verdict:              VerdictSystemError,
				Score:                0,
				Note:                 msg,
				ProblemConfigInvalid: true,
				CheckerResult:        res,
			}
		}
	default:
		msg := fmt.Sprintf("checker abnormal termination (%v, signal=%d)", res.GetStatus(), res.GetSignal())
		if note != "" {
			msg += ": " + note
		}
		return CheckOutcome{
			Verdict:              VerdictSystemError,
			Score:                0,
			Note:                 msg,
			ProblemConfigInvalid: true,
			CheckerResult:        res,
		}
	}
}

func parseTestlibPoints(stderr []byte) (float64, bool) {
	m := testlibPointsRe.FindSubmatch(stderr)
	if len(m) < 2 {
		return 0, false
	}
	v, err := strconv.ParseFloat(string(m[1]), 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1 {
		return 0, false
	}
	return v, true
}

// RunWithChecker executes the user process via host.RunProcess, short-circuits on user
// TLE/MLE/OLE/RE/SE, and otherwise validates user output via either a built-in checker
// or a testlib.h-compatible sandboxed SPJ checker.
func RunWithChecker(ctx context.Context, host HostClient, taskToken string, req RunWithCheckerRequest) (CheckOutcome, error) {
	if host == nil {
		return CheckOutcome{}, errors.New("pluginsdk: host client is nil")
	}
	if req.UserProcess == nil {
		return CheckOutcome{}, errors.New("pluginsdk: UserProcess is required")
	}

	userRes, err := host.RunProcess(ctx, taskToken, req.UserProcess)
	if err != nil {
		return CheckOutcome{}, err
	}

	if verdict, note, ok := ClassifyUserProcess(userRes); !ok {
		return CheckOutcome{
			Verdict:    verdict,
			Score:      0,
			Note:       note,
			UserResult: userRes,
		}, nil
	}

	kind := strings.TrimSpace(req.Checker.Kind)
	if kind == "" {
		kind = CheckerTokenIgnoreWS
	}

	if req.ActualOutputPath == "" {
		return CheckOutcome{
			Verdict:              VerdictSystemError,
			Note:                 "ActualOutputPath is required",
			ProblemConfigInvalid: true,
			UserResult:           userRes,
		}, nil
	}

	if _, statErr := os.Stat(req.ActualOutputPath); statErr != nil {
		if os.IsNotExist(statErr) {
			return CheckOutcome{
				Verdict:    VerdictWrongAnswer,
				Score:      0,
				Note:       "user output file not produced",
				UserResult: userRes,
			}, nil
		}
		return CheckOutcome{}, fmt.Errorf("stat user output %q: %w", req.ActualOutputPath, statErr)
	}

	if kind != CheckerCustomTestlib {
		actual, err := os.ReadFile(req.ActualOutputPath)
		if err != nil {
			return CheckOutcome{}, fmt.Errorf("read user output %q: %w", req.ActualOutputPath, err)
		}
		expected, err := os.ReadFile(req.ExpectedPath)
		if err != nil {
			return CheckOutcome{
				Verdict:              VerdictSystemError,
				Note:                 fmt.Sprintf("read expected answer: %v", err),
				ProblemConfigInvalid: true,
				UserResult:           userRes,
			}, nil
		}
		out := CheckBuiltIn(req.Checker, actual, expected)
		out.UserResult = userRes
		return out, nil
	}

	// Custom testlib.h SPJ in isolated precision_sandbox.
	copyIn := map[string]*simulsysv1.CopyInSource{
		"input.in": {Source: &simulsysv1.CopyInSource_HostPath{HostPath: req.InputPath}},
		"user.out": {Source: &simulsysv1.CopyInSource_HostPath{HostPath: req.ActualOutputPath}},
	}
	if req.ExpectedPath != "" {
		copyIn["answer.ans"] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_HostPath{HostPath: req.ExpectedPath}}
	} else {
		copyIn["answer.ans"] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_Content{Content: nil}}
	}

	switch {
	case req.Checker.FileHandle != "":
		copyIn["checker"] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: req.Checker.FileHandle}}
	case req.Checker.BinaryPath != "":
		copyIn["checker"] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_HostPath{HostPath: req.Checker.BinaryPath}}
	default:
		return CheckOutcome{
			Verdict:              VerdictSystemError,
			Note:                 "custom_testlib checker requires FileHandle or BinaryPath",
			ProblemConfigInvalid: true,
			UserResult:           userRes,
		}, nil
	}

	argv := append([]string(nil), req.Checker.Argv...)
	if len(argv) == 0 {
		argv = []string{"./checker"}
	}
	argv = append(argv, "input.in", "user.out", "answer.ans")

	cpuMs := req.Checker.CPULimitMs
	if cpuMs <= 0 {
		cpuMs = defaultCheckerCPUMs
	}
	clockMs := req.Checker.ClockLimitMs
	if clockMs <= 0 {
		clockMs = max(defaultCheckerClockMs, cpuMs*2)
	}
	memMB := req.Checker.MemoryLimitMB
	if memMB <= 0 {
		memMB = defaultCheckerMemoryMB
	}
	maxOut := req.Checker.MaxOutputBytes
	if maxOut <= 0 {
		maxOut = defaultCheckerMaxOut
	}

	chkSpec := &simulsysv1.ProcessSpec{
		Name:           "checker",
		SandboxProfile: "precision_sandbox",
		Argv:           argv,
		Env: map[string]string{
			"ONLINE_JUDGE": "1",
			"PATH":         "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin",
		},
		StderrPath:     req.CheckerStderrPath,
		CpuLimitMs:     cpuMs,
		ClockLimitMs:   clockMs,
		MemoryLimitMb:  memMB,
		PidsLimit:      32,
		MaxOutputBytes: maxOut,
		CopyIn:         copyIn,
	}

	chkRes, err := host.RunProcess(ctx, taskToken, chkSpec)
	if err != nil {
		return CheckOutcome{}, err
	}

	var stderrBytes []byte
	if req.CheckerStderrPath != "" {
		stderrBytes, _ = os.ReadFile(req.CheckerStderrPath)
	}
	out := ParseTestlibResult(chkRes, stderrBytes)
	out.UserResult = userRes
	return out, nil
}

func truncateSnippet(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 3 {
		return s[:maxBytes]
	}
	return s[:maxBytes-3] + "..."
}
