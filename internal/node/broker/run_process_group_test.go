package broker_test

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/criyle/go-judge/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/broker"
	"simulsys/internal/testkit/fakegojudge"
)

func TestHostService_RunProcessGroup_ValidationAndLimits(t *testing.T) {
	b, client, gj := startTestBroker(t, func(cfg *broker.Config) {
		cfg.MaxProcessGroupClockLimitMs = 10_000
	})

	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-grp-val",
		LeaseID:     "lease-grp-val",
		TaskWorkDir: t.TempDir(),
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}
	defer b.UnregisterTask("tok-grp-val")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	invalidReqs := []struct {
		name string
		req  *simulsysv1.RunProcessGroupRequest
	}{
		{
			name: "fewer_than_two_processes",
			req: &simulsysv1.RunProcessGroupRequest{
				TaskToken:    "tok-grp-val",
				ClockLimitMs: 3000,
				Processes:    []*simulsysv1.ProcessSpec{{Name: "only", Argv: []string{"./only"}}},
			},
		},
		{
			name: "duplicate_process_names",
			req: &simulsysv1.RunProcessGroupRequest{
				TaskToken:    "tok-grp-val",
				ClockLimitMs: 3000,
				Processes: []*simulsysv1.ProcessSpec{
					{Name: "dup", Argv: []string{"./a"}},
					{Name: "dup", Argv: []string{"./b"}},
				},
			},
		},
		{
			name: "zero_clock_limit",
			req: &simulsysv1.RunProcessGroupRequest{
				TaskToken:    "tok-grp-val",
				ClockLimitMs: 0,
				Processes: []*simulsysv1.ProcessSpec{
					{Name: "a", Argv: []string{"./a"}},
					{Name: "b", Argv: []string{"./b"}},
				},
			},
		},
		{
			name: "self_loop_pipe",
			req: &simulsysv1.RunProcessGroupRequest{
				TaskToken:    "tok-grp-val",
				ClockLimitMs: 3000,
				Processes: []*simulsysv1.ProcessSpec{
					{Name: "a", Argv: []string{"./a"}},
					{Name: "b", Argv: []string{"./b"}},
				},
				PipeMappings: []*simulsysv1.PipeMapping{
					{FromProcess: "a", FromFd: 1, ToProcess: "a", ToFd: 0},
				},
			},
		},
		{
			name: "unknown_process_in_pipe",
			req: &simulsysv1.RunProcessGroupRequest{
				TaskToken:    "tok-grp-val",
				ClockLimitMs: 3000,
				Processes: []*simulsysv1.ProcessSpec{
					{Name: "a", Argv: []string{"./a"}},
					{Name: "b", Argv: []string{"./b"}},
				},
				PipeMappings: []*simulsysv1.PipeMapping{
					{FromProcess: "a", FromFd: 1, ToProcess: "ghost", ToFd: 0},
				},
			},
		},
		{
			name: "negative_fd_in_pipe",
			req: &simulsysv1.RunProcessGroupRequest{
				TaskToken:    "tok-grp-val",
				ClockLimitMs: 3000,
				Processes: []*simulsysv1.ProcessSpec{
					{Name: "a", Argv: []string{"./a"}},
					{Name: "b", Argv: []string{"./b"}},
				},
				PipeMappings: []*simulsysv1.PipeMapping{
					{FromProcess: "a", FromFd: -1, ToProcess: "b", ToFd: 0},
				},
			},
		},
		{
			name: "duplicate_fd_binding",
			req: &simulsysv1.RunProcessGroupRequest{
				TaskToken:    "tok-grp-val",
				ClockLimitMs: 3000,
				Processes: []*simulsysv1.ProcessSpec{
					{Name: "a", Argv: []string{"./a"}},
					{Name: "b", Argv: []string{"./b"}},
				},
				PipeMappings: []*simulsysv1.PipeMapping{
					{FromProcess: "a", FromFd: 1, ToProcess: "b", ToFd: 0},
					{FromProcess: "a", FromFd: 1, ToProcess: "b", ToFd: 3},
				},
			},
		},
	}

	for _, tc := range invalidReqs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.RunProcessGroup(ctx, tc.req); status.Code(err) != codes.InvalidArgument {
				t.Fatalf("%s: got %v, want InvalidArgument", tc.name, err)
			}
		})
	}

	// Verify clock_limit_ms capping at node max (10_000ms) and grace_period_ms default (2000ms) & ceiling (5000ms).
	var seenGrace []string
	gj.SetExecHandler(func(execCtx context.Context, req *pb.Request, _ *fakegojudge.FileStore) (*pb.Response, error) {
		if md, ok := metadata.FromIncomingContext(execCtx); ok {
			if vals := md.Get("x-simulsys-grace-period-ms"); len(vals) > 0 {
				seenGrace = append(seenGrace, vals[0])
			}
		}
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{Status: pb.Response_Result_Accepted, ExitOrder: 1}.Build(),
				pb.Response_Result_builder{Status: pb.Response_Result_Accepted, ExitOrder: 2}.Build(),
			},
		}.Build(), nil
	})

	// Default grace (0 -> 2000ms) and clock_limit capped (99999 -> 10000ms).
	if _, err := client.RunProcessGroup(ctx, &simulsysv1.RunProcessGroupRequest{
		TaskToken:     "tok-grp-val",
		ClockLimitMs:  99_999,
		GracePeriodMs: 0,
		Processes: []*simulsysv1.ProcessSpec{
			{Name: "sol", Argv: []string{"./sol"}, ClockLimitMs: 50_000},
			{Name: "inter", Argv: []string{"./inter"}},
		},
	}); err != nil {
		t.Fatalf("RunProcessGroup default grace: %v", err)
	}

	// Clamped grace (99_000 -> 5000ms).
	if _, err := client.RunProcessGroup(ctx, &simulsysv1.RunProcessGroupRequest{
		TaskToken:     "tok-grp-val",
		ClockLimitMs:  4000,
		GracePeriodMs: 99_000,
		Processes: []*simulsysv1.ProcessSpec{
			{Name: "sol", Argv: []string{"./sol"}},
			{Name: "inter", Argv: []string{"./inter"}},
		},
	}); err != nil {
		t.Fatalf("RunProcessGroup clamped grace: %v", err)
	}

	reqs := gj.Requests()
	if len(reqs) != 2 {
		t.Fatalf("expected 2 go-judge requests, got %d", len(reqs))
	}
	for i, cmd := range reqs[0].GetCmd() {
		if cmd.GetClockTimeLimit() != 10_000*1_000_000 {
			t.Fatalf("cmd[%d] clockTimeLimit=%d, want capped 10000ms", i, cmd.GetClockTimeLimit())
		}
	}
	if len(seenGrace) != 2 || seenGrace[0] != "2000" || seenGrace[1] != "5000" {
		t.Fatalf("expected grace periods [2000 5000], got %v", seenGrace)
	}
}

func TestHostService_RunProcessGroup_InteractivePipesExitOrderAndCancel(t *testing.T) {
	b, client, gj := startTestBroker(t, nil)

	workDir := t.TempDir()
	taskCtx, taskCancel := context.WithCancel(context.Background())
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-inter",
		LeaseID:     "lease-inter",
		TaskWorkDir: workDir,
		CPUSet:      "2",
		Context:     taskCtx,
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}
	defer b.UnregisterTask("tok-inter")

	// 1. Bidirectional interactive pipe mapping + strictly monotonic exit_order (user crashes first -> interactor gets SIGPIPE second).
	gj.SetExecHandler(func(_ context.Context, req *pb.Request, _ *fakegojudge.FileStore) (*pb.Response, error) {
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Signalled,
					ExitStatus: 11, // SIGSEGV
					ExitOrder:  1,
					Time:       5_000_000,
					RunTime:    8_000_000,
					Memory:     2 * 1024 * 1024,
					Files:      map[string][]byte{"stderr": []byte("user segfault")},
				}.Build(),
				pb.Response_Result_builder{
					Status:     pb.Response_Result_Signalled,
					ExitStatus: 13, // SIGPIPE
					ExitOrder:  2,
					Time:       3_000_000,
					RunTime:    9_000_000,
					Memory:     3 * 1024 * 1024,
					Files:      map[string][]byte{"stderr": []byte("interactor pipe closed")},
				}.Build(),
			},
		}.Build(), nil
	})

	solStderr := filepath.Join(workDir, "sol.err")
	interStderr := filepath.Join(workDir, "inter.err")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	resp, err := client.RunProcessGroup(ctx, &simulsysv1.RunProcessGroupRequest{
		TaskToken:     "tok-inter",
		ClockLimitMs:  4000,
		GracePeriodMs: 2000,
		Processes: []*simulsysv1.ProcessSpec{
			{Name: "solution", Argv: []string{"./sol"}, CpuLimitMs: 1000, MemoryLimitMb: 256, StderrPath: solStderr},
			{Name: "interactor", Argv: []string{"./inter"}, CpuLimitMs: 2000, MemoryLimitMb: 256, StderrPath: interStderr},
		},
		PipeMappings: []*simulsysv1.PipeMapping{
			{FromProcess: "solution", FromFd: 1, ToProcess: "interactor", ToFd: 0},
			{FromProcess: "interactor", FromFd: 1, ToProcess: "solution", ToFd: 0},
		},
	})
	if err != nil {
		t.Fatalf("RunProcessGroup interactive: %v", err)
	}
	if len(resp.GetResults()) != 2 {
		t.Fatalf("expected 2 results, got %d", len(resp.GetResults()))
	}
	rSol, rInter := resp.GetResults()[0], resp.GetResults()[1]
	if rSol.GetName() != "solution" || rSol.GetSignal() != 11 || rSol.GetExitOrder() != 1 {
		t.Fatalf("unexpected solution result: %+v", rSol)
	}
	if rInter.GetName() != "interactor" || rInter.GetSignal() != 13 || rInter.GetExitOrder() != 2 {
		t.Fatalf("unexpected interactor result: %+v", rInter)
	}
	if rSol.GetExitOrder() >= rInter.GetExitOrder() {
		t.Fatalf("expected strictly monotonic exit_order, got %d and %d", rSol.GetExitOrder(), rInter.GetExitOrder())
	}

	// Verify PipeMapping and placeholder FDs sent to go-judge.
	reqs := gj.Requests()
	pm := reqs[0].GetPipeMapping()
	if len(pm) != 2 {
		t.Fatalf("expected 2 pipeMappings, got %d", len(pm))
	}
	if pm[0].GetIn().GetIndex() != 0 || pm[0].GetIn().GetFd() != 1 || pm[0].GetOut().GetIndex() != 1 || pm[0].GetOut().GetFd() != 0 {
		t.Fatalf("unexpected pipeMapping[0]: %+v", pm[0])
	}
	if pm[1].GetIn().GetIndex() != 1 || pm[1].GetIn().GetFd() != 1 || pm[1].GetOut().GetIndex() != 0 || pm[1].GetOut().GetFd() != 0 {
		t.Fatalf("unexpected pipeMapping[1]: %+v", pm[1])
	}
	for i, cmd := range reqs[0].GetCmd() {
		if cmd.GetFiles()[0].WhichFile() != 0 || cmd.GetFiles()[1].WhichFile() != 0 {
			t.Fatalf("cmd[%d] piped fds 0 and 1 must be nil placeholders, got %v / %v", i, cmd.GetFiles()[0].WhichFile(), cmd.GetFiles()[1].WhichFile())
		}
		if cmd.GetCpuSetLimit() != "2" {
			t.Fatalf("cmd[%d] cpuSetLimit=%q, want 2", i, cmd.GetCpuSetLimit())
		}
	}
	if data, err := os.ReadFile(solStderr); err != nil || string(data) != "user segfault" {
		t.Fatalf("sol stderr mismatch: err=%v data=%q", err, data)
	}
	if data, err := os.ReadFile(interStderr); err != nil || string(data) != "interactor pipe closed" {
		t.Fatalf("inter stderr mismatch: err=%v data=%q", err, data)
	}

	// 2. Context cancellation immediately aborts in-flight sidecar Exec + concurrent reentry rejected.
	startedCh := make(chan struct{})
	canceledCh := make(chan struct{})
	var startOnce, cancelOnce sync.Once
	gj.SetExecHandler(func(execCtx context.Context, req *pb.Request, _ *fakegojudge.FileStore) (*pb.Response, error) {
		startOnce.Do(func() { close(startedCh) })
		<-execCtx.Done()
		cancelOnce.Do(func() { close(canceledCh) })
		return nil, status.FromContextError(execCtx.Err()).Err()
	})

	grpDone := make(chan error, 1)
	go func() {
		_, err := client.RunProcessGroup(ctx, &simulsysv1.RunProcessGroupRequest{
			TaskToken:    "tok-inter",
			ClockLimitMs: 10_000,
			Processes: []*simulsysv1.ProcessSpec{
				{Name: "solution", Argv: []string{"./sol"}},
				{Name: "interactor", Argv: []string{"./inter"}},
			},
		})
		grpDone <- err
	}()
	<-startedCh

	// Concurrent RunProcess while RunProcessGroup is in flight -> FailedPrecondition.
	if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: "tok-inter",
		Process:   &simulsysv1.ProcessSpec{Name: "reenter", Argv: []string{"./x"}},
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition on RunProcess during RunProcessGroup, got %v", err)
	}

	// Cancel task context -> sidecar Exec context must cancel immediately!
	taskCancel()
	select {
	case <-canceledCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for sidecar Exec to observe task context cancellation")
	}
	if err := <-grpDone; err == nil {
		t.Fatal("expected RunProcessGroup to fail after task context cancellation")
	}
}
