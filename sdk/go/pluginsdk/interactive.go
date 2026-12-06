package pluginsdk

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"google.golang.org/protobuf/proto"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

const (
	defaultInteractiveUserName       = "user"
	defaultInteractiveInteractorName = "interactor"
	defaultInteractiveGraceMs        = int64(2_000)
	sigPipeNum                       = int32(13)
)

// RunInteractiveRequest describes a dual-process interactive judging run wired via bidirectional pipes.
type RunInteractiveRequest struct {
	UserProcess       *simulsysv1.ProcessSpec
	InteractorProcess *simulsysv1.ProcessSpec
	ClockLimitMs      int64
	GracePeriodMs     int64
}

// InteractiveOutcome captures the canonical exit_order-based verdict, normalized [0,1] score,
// diagnostic message, and both raw ProcessResults.
type InteractiveOutcome struct {
	Verdict              string
	Score                float64
	Note                 string
	ProblemConfigInvalid bool
	InteractorCrashed    bool
	UserResult           *simulsysv1.ProcessResult
	InteractorResult     *simulsysv1.ProcessResult
	InteractorStderr     []byte
}

// RunInteractive executes user and interactor processes inside HostService.RunProcessGroup
// connected with bidirectional pipes (user:1 -> interactor:0, interactor:1 -> user:0) and
// enforces canonical exit_order verdict precedence:
//  1. User OOM -> MemoryLimitExceeded
//  2. User OLE -> OutputLimitExceeded
//  3. User timeout or mutual deadlock hitting clock_limit -> TimeLimitExceeded
//  4. User abnormal exit before interactor (even if interactor receives SIGPIPE) -> RuntimeError (NEVER SystemError)
//  5. User normal early exit before interactor receives SIGPIPE -> WrongAnswer (NEVER SystemError)
//  6. Otherwise, interactor testlib exit code (0=AC, 1/2=WA, 7=Partial points <p>, 3=FAIL -> PROBLEM_CONFIG_INVALID);
//     unexpected interactor crash not caused by user early exit -> SystemError.
func RunInteractive(ctx context.Context, host HostClient, taskToken string, req RunInteractiveRequest) (InteractiveOutcome, error) {
	if host == nil {
		return InteractiveOutcome{}, errors.New("pluginsdk: host client is nil")
	}
	if req.UserProcess == nil || req.InteractorProcess == nil {
		return InteractiveOutcome{}, errors.New("pluginsdk: both UserProcess and InteractorProcess are required")
	}

	userSpec := proto.Clone(req.UserProcess).(*simulsysv1.ProcessSpec)
	interSpec := proto.Clone(req.InteractorProcess).(*simulsysv1.ProcessSpec)

	if strings.TrimSpace(userSpec.Name) == "" {
		userSpec.Name = defaultInteractiveUserName
	}
	if strings.TrimSpace(interSpec.Name) == "" {
		interSpec.Name = defaultInteractiveInteractorName
	}
	if userSpec.Name == interSpec.Name {
		return InteractiveOutcome{}, fmt.Errorf("pluginsdk: user and interactor process names must differ (%q)", userSpec.Name)
	}

	// Piped FDs (0 and 1) must not conflict with stdin_path / stdout_path.
	userSpec.StdinPath = ""
	userSpec.StdoutPath = ""
	interSpec.StdinPath = ""
	interSpec.StdoutPath = ""

	clockLimitMs := req.ClockLimitMs
	if clockLimitMs <= 0 {
		clockLimitMs = max(userSpec.GetClockLimitMs(), userSpec.GetCpuLimitMs()*2+2000)
	}
	if clockLimitMs <= 0 {
		return InteractiveOutcome{}, errors.New("pluginsdk: RunInteractive requires clock_limit_ms > 0")
	}

	graceMs := req.GracePeriodMs
	if graceMs <= 0 {
		graceMs = defaultInteractiveGraceMs
	}

	grpResp, err := host.RunProcessGroup(ctx, taskToken, &simulsysv1.RunProcessGroupRequest{
		Processes: []*simulsysv1.ProcessSpec{userSpec, interSpec},
		PipeMappings: []*simulsysv1.PipeMapping{
			{FromProcess: userSpec.Name, FromFd: 1, ToProcess: interSpec.Name, ToFd: 0},
			{FromProcess: interSpec.Name, FromFd: 1, ToProcess: userSpec.Name, ToFd: 0},
		},
		ClockLimitMs:  clockLimitMs,
		GracePeriodMs: graceMs,
	})
	if err != nil {
		return InteractiveOutcome{}, err
	}

	var userRes, interRes *simulsysv1.ProcessResult
	for _, r := range grpResp.GetResults() {
		switch r.GetName() {
		case userSpec.Name:
			userRes = r
		case interSpec.Name:
			interRes = r
		}
	}
	if userRes == nil && len(grpResp.GetResults()) >= 1 {
		userRes = grpResp.GetResults()[0]
	}
	if interRes == nil && len(grpResp.GetResults()) >= 2 {
		interRes = grpResp.GetResults()[1]
	}

	var interStderr []byte
	if interSpec.GetStderrPath() != "" {
		interStderr, _ = os.ReadFile(interSpec.GetStderrPath())
	}

	return ClassifyInteractiveResult(userRes, interRes, interStderr, clockLimitMs), nil
}

// ClassifyInteractiveResult applies canonical exit_order precedence to user and interactor ProcessResults.
func ClassifyInteractiveResult(userRes, interRes *simulsysv1.ProcessResult, interStderr []byte, clockLimitMs int64) InteractiveOutcome {
	out := InteractiveOutcome{
		UserResult:       userRes,
		InteractorResult: interRes,
		InteractorStderr: append([]byte(nil), interStderr...),
	}
	if userRes == nil || interRes == nil {
		out.Verdict = VerdictSystemError
		out.Note = "incomplete process group results"
		out.InteractorCrashed = true
		return out
	}

	// 0. Sandbox internal error on either process takes highest precedence -> SystemError (NEVER Accepted).
	if userRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_INTERNAL_ERROR ||
		interRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_INTERNAL_ERROR {
		msg := strings.TrimSpace(userRes.GetErrorMessage())
		if msg == "" {
			msg = strings.TrimSpace(interRes.GetErrorMessage())
		}
		if msg == "" {
			msg = "sandbox internal error"
		}
		out.Verdict = VerdictSystemError
		out.Note = msg
		out.InteractorCrashed = true
		return out
	}

	// 1. User OOM -> MLE.
	if userRes.GetOomKilled() || userRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED {
		out.Verdict = VerdictMemoryLimitExceeded
		out.Note = "memory limit exceeded"
		return out
	}

	// 2. User OLE -> OLE.
	if userRes.GetOle() || userRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED {
		out.Verdict = VerdictOutputLimitExceeded
		out.Note = "output limit exceeded"
		return out
	}

	// 3. User timeout or mutual deadlock hitting clock_limit -> TLE.
	if userRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED {
		out.Verdict = VerdictTimeLimitExceeded
		out.Note = "time limit exceeded"
		return out
	}
	if interRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED &&
		clockLimitMs > 0 && userRes.GetClockTimeMs() >= clockLimitMs {
		out.Verdict = VerdictTimeLimitExceeded
		out.Note = "interactive clock limit exceeded (deadlock)"
		return out
	}

	userAbnormal := isUserAbnormalStatus(userRes.GetStatus())
	userExitedFirst := userRes.GetExitOrder() > 0 &&
		(interRes.GetExitOrder() == 0 || userRes.GetExitOrder() < interRes.GetExitOrder())
	interGotSigPipe := interRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED &&
		interRes.GetSignal() == sigPipeNum

	// 4. User crashed / exited abnormally before interactor (even if interactor gets SIGPIPE) -> RE, NEVER SE.
	if userAbnormal && (userExitedFirst || (userRes.GetExitOrder() == 0 && interGotSigPipe)) {
		_, note, _ := ClassifyUserProcess(userRes)
		out.Verdict = VerdictRuntimeError
		out.Note = note
		return out
	}

	// 5. User exited 0 early before interactor, causing interactor to receive SIGPIPE -> WA, NEVER SE.
	if userRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_OK && userExitedFirst && interGotSigPipe {
		out.Verdict = VerdictWrongAnswer
		out.Note = "solution exited prematurely before completing interaction protocol"
		return out
	}

	// 6. Otherwise judge by interactor's testlib result; unexpected interactor crash -> SE.
	note := truncateSnippet(strings.TrimSpace(string(interStderr)), maxCheckerNoteBytes)
	switch interRes.GetStatus() {
	case simulsysv1.ProcessStatus_PROCESS_STATUS_OK:
		out.Verdict = VerdictAccepted
		out.Score = 1.0
		out.Note = note
		return out
	case simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT:
		parsed := ParseTestlibResult(interRes, interStderr)
		out.Verdict = parsed.Verdict
		out.Score = parsed.Score
		out.Note = parsed.Note
		out.ProblemConfigInvalid = parsed.ProblemConfigInvalid
		if out.Verdict == VerdictSystemError && !out.ProblemConfigInvalid {
			out.InteractorCrashed = true
		}
		return out
	default:
		msg := fmt.Sprintf("interactor crashed unexpectedly (%v, signal=%d)", interRes.GetStatus(), interRes.GetSignal())
		if note != "" {
			msg += ": " + note
		}
		out.Verdict = VerdictSystemError
		out.Note = msg
		out.InteractorCrashed = true
		return out
	}
}

func isUserAbnormalStatus(st simulsysv1.ProcessStatus) bool {
	switch st {
	case simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
		simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
		simulsysv1.ProcessStatus_PROCESS_STATUS_RUNTIME_ERROR,
		simulsysv1.ProcessStatus_PROCESS_STATUS_DANGEROUS_SYSCALL:
		return true
	default:
		return false
	}
}
