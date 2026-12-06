package broker_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/criyle/go-judge/pb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/broker"
	"simulsys/internal/testkit/fakegojudge"
)

func TestHostService_RunProcess_MapsLimitsCopyInCopyOutCachedAndTelemetry(t *testing.T) {
	b, client, gj := startTestBroker(t, nil)

	datasetDir := t.TempDir()
	workDir1 := t.TempDir()
	workDir2 := t.TempDir()

	inFile := filepath.Join(datasetDir, "sample.in")
	dataFile := filepath.Join(datasetDir, "extra.dat")
	if err := os.WriteFile(inFile, []byte("hello-stdin\n"), 0o600); err != nil {
		t.Fatalf("write stdin: %v", err)
	}
	if err := os.WriteFile(dataFile, []byte("extra-bytes"), 0o600); err != nil {
		t.Fatalf("write data: %v", err)
	}

	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-run-1",
		LeaseID:     "lease-run-1",
		DatasetDir:  datasetDir,
		TaskWorkDir: workDir1,
		CPUSet:      "3",
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask 1: %v", err)
	}
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-run-2",
		LeaseID:     "lease-run-2",
		DatasetDir:  datasetDir,
		TaskWorkDir: workDir2,
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask 2: %v", err)
	}
	defer b.UnregisterTask("tok-run-2")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Stage a file first.
	stagedResp, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
		TaskToken:  "tok-run-1",
		SourcePath: dataFile,
	})
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}
	stagedHandle := stagedResp.GetFileHandle()

	stdoutPath := filepath.Join(workDir1, "out", "stdout.txt")
	stderrPath := filepath.Join(workDir1, "out", "stderr.txt")
	copyOutHostPath := filepath.Join(workDir1, "artifacts", "ans.out")

	// Run 1: default strict_address_space_limit=false, copy_in all 3 forms, copy_out, copy_out_cached.
	resp, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: "tok-run-1",
		Process: &simulsysv1.ProcessSpec{
			Name:            "compile-and-run",
			Argv:            []string{"/usr/bin/g++", "main.cpp"},
			Env:             map[string]string{"ONLINE_JUDGE": "1", "PATH": "/usr/bin"},
			StdinPath:       inFile,
			StdoutPath:      stdoutPath,
			StderrPath:      stderrPath,
			CpuLimitMs:      2000,
			ClockLimitMs:    5000,
			MemoryLimitMb:   256,
			PidsLimit:       32,
			MaxOutputBytes:  65536,
			CopyOutMaxBytes: 1048576,
			CopyIn: map[string]*simulsysv1.CopyInSource{
				"main.cpp": {Source: &simulsysv1.CopyInSource_Content{Content: []byte("int main(){}")}},
				"data.in":  {Source: &simulsysv1.CopyInSource_HostPath{HostPath: dataFile}},
				"lib.dat":  {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: stagedHandle}},
			},
			CopyOut: map[string]string{
				"result.out": copyOutHostPath,
			},
			CopyOutCached: []string{"main.bin"},
		},
	})
	if err != nil {
		t.Fatalf("RunProcess 1: %v", err)
	}

	res := resp.GetResult()
	if res.GetStatus() != simulsysv1.ProcessStatus_PROCESS_STATUS_OK {
		t.Fatalf("expected PROCESS_STATUS_OK, got %v (err=%q)", res.GetStatus(), res.GetErrorMessage())
	}
	if res.GetCpuTimeMs() != 10 || res.GetClockTimeMs() != 15 || res.GetMemoryPeakKb() != 4096 {
		t.Fatalf("unexpected telemetry: cpu=%d clock=%d mem=%d", res.GetCpuTimeMs(), res.GetClockTimeMs(), res.GetMemoryPeakKb())
	}
	cachedBinHandle := res.GetCachedFileHandles()["main.bin"]
	if cachedBinHandle == "" {
		t.Fatal("expected cached_file_handles[main.bin] to be non-empty")
	}

	// Verify exact go-judge request mapping.
	reqs := gj.Requests()
	if len(reqs) != 1 || len(reqs[0].GetCmd()) != 1 {
		t.Fatalf("expected 1 recorded go-judge cmd, got %d", len(reqs))
	}
	cmd := reqs[0].GetCmd()[0]
	if cmd.GetCpuTimeLimit() != 2_000_000_000 {
		t.Fatalf("cpuTimeLimit=%d, want 2000000000", cmd.GetCpuTimeLimit())
	}
	if cmd.GetClockTimeLimit() != 5_000_000_000 {
		t.Fatalf("clockTimeLimit=%d, want 5000000000", cmd.GetClockTimeLimit())
	}
	if cmd.GetMemoryLimit() != 256*1024*1024 {
		t.Fatalf("memoryLimit=%d, want %d", cmd.GetMemoryLimit(), 256*1024*1024)
	}
	if cmd.GetAddressSpaceLimit() {
		t.Fatal("expected AddressSpaceLimit=false by default (ADR-0004)")
	}
	if cmd.GetProcLimit() != 32 {
		t.Fatalf("procLimit=%d, want 32", cmd.GetProcLimit())
	}
	if cmd.GetCopyOutMax() != 1048576 {
		t.Fatalf("copyOutMax=%d, want 1048576", cmd.GetCopyOutMax())
	}
	if cmd.GetCpuSetLimit() != "3" {
		t.Fatalf("cpuSetLimit=%q, want 3", cmd.GetCpuSetLimit())
	}
	if len(cmd.GetFiles()) < 3 || cmd.GetFiles()[1].GetPipe().GetMax() != 65536 {
		t.Fatalf("expected stdout PipeCollector max=65536, got %+v", cmd.GetFiles())
	}

	// Verify stdout & copy_out files written inside task_work_dir.
	gotStdout, err := os.ReadFile(stdoutPath)
	if err != nil || string(gotStdout) != "hello-stdin\n" {
		t.Fatalf("stdout file mismatch: err=%v content=%q", err, gotStdout)
	}
	gotCopyOut, err := os.ReadFile(copyOutHostPath)
	if err != nil || string(gotCopyOut) != "copied-out:result.out" {
		t.Fatalf("copy_out file mismatch: err=%v content=%q", err, gotCopyOut)
	}

	// Run 2: Reuse cached handle in SAME task AND explicitly enable strict_address_space_limit=true.
	if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: "tok-run-1",
		Process: &simulsysv1.ProcessSpec{
			Name:                    "exec-cached",
			Argv:                    []string{"./main.bin"},
			StrictAddressSpaceLimit: true,
			CopyIn: map[string]*simulsysv1.CopyInSource{
				"main.bin": {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: cachedBinHandle}},
			},
		},
	}); err != nil {
		t.Fatalf("RunProcess 2 reusing cached handle: %v", err)
	}
	reqs = gj.Requests()
	if !reqs[1].GetCmd()[0].GetAddressSpaceLimit() {
		t.Fatal("expected AddressSpaceLimit=true when strict_address_space_limit=true")
	}

	// Cross-task reuse of cachedBinHandle or stagedHandle MUST be rejected!
	if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: "tok-run-2",
		Process: &simulsysv1.ProcessSpec{
			Name: "steal-handle",
			Argv: []string{"./main.bin"},
			CopyIn: map[string]*simulsysv1.CopyInSource{
				"main.bin": {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: cachedBinHandle}},
			},
		},
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on cross-task file_handle reuse, got %v", err)
	}

	// Unregister task 1 -> both stagedHandle and cachedBinHandle must be deleted from go-judge.
	b.UnregisterTask("tok-run-1")
	if gj.FileStore().LiveCount() != 0 {
		t.Fatalf("expected 0 live files after UnregisterTask, got %d", gj.FileStore().LiveCount())
	}
	if len(gj.FileStore().DeletedIDs()) != 2 {
		t.Fatalf("expected 2 FileDelete calls (StageFile + copy_out_cached), got %d", len(gj.FileStore().DeletedIDs()))
	}
}

func TestHostService_RunProcess_PathWhitelistAndSymlinkHardBoundary(t *testing.T) {
	b, client, _ := startTestBroker(t, nil)

	datasetDir := t.TempDir()
	resolvedDir := t.TempDir()
	workDir := t.TempDir()
	outsideDir := t.TempDir()

	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}

	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:          "tok-sec",
		LeaseID:            "lease-sec",
		DatasetDir:         datasetDir,
		ResolvedInputPaths: []string{resolvedDir},
		TaskWorkDir:        workDir,
		Context:            context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}
	defer b.UnregisterTask("tok-sec")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Write targets MUST be strictly inside task_work_dir (cannot write into dataset_dir, resolved_inputs, or outside).
	badSpecs := []struct {
		name string
		spec *simulsysv1.ProcessSpec
	}{
		{
			name: "stdin_outside",
			spec: &simulsysv1.ProcessSpec{Argv: []string{"/bin/true"}, StdinPath: outsideFile},
		},
		{
			name: "stdin_traversal",
			spec: &simulsysv1.ProcessSpec{Argv: []string{"/bin/true"}, StdinPath: "../secret.txt"},
		},
		{
			name: "stdout_into_dataset_dir",
			spec: &simulsysv1.ProcessSpec{Argv: []string{"/bin/true"}, StdoutPath: filepath.Join(datasetDir, "pwn.txt")},
		},
		{
			name: "stderr_into_resolved_inputs",
			spec: &simulsysv1.ProcessSpec{Argv: []string{"/bin/true"}, StderrPath: filepath.Join(resolvedDir, "pwn.txt")},
		},
		{
			name: "copy_out_into_outside",
			spec: &simulsysv1.ProcessSpec{Argv: []string{"/bin/true"}, CopyOut: map[string]string{"a.out": filepath.Join(outsideDir, "a.out")}},
		},
		{
			name: "copy_out_traversal",
			spec: &simulsysv1.ProcessSpec{Argv: []string{"/bin/true"}, CopyOut: map[string]string{"a.out": "../escape.out"}},
		},
		{
			name: "copy_in_outside",
			spec: &simulsysv1.ProcessSpec{
				Argv: []string{"/bin/true"},
				CopyIn: map[string]*simulsysv1.CopyInSource{
					"x": {Source: &simulsysv1.CopyInSource_HostPath{HostPath: outsideFile}},
				},
			},
		},
		{
			name: "copy_in_illegal_sandbox_path",
			spec: &simulsysv1.ProcessSpec{
				Argv: []string{"/bin/true"},
				CopyIn: map[string]*simulsysv1.CopyInSource{
					"../escape": {Source: &simulsysv1.CopyInSource_Content{Content: []byte("x")}},
				},
			},
		},
	}

	for _, tc := range badSpecs {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
				TaskToken: "tok-sec",
				Process:   tc.spec,
			}); err == nil {
				t.Fatalf("expected RunProcess(%s) to fail", tc.name)
			}
		})
	}

	// Symlink escape on stdout_path and copy_in.
	symTarget := filepath.Join(workDir, "sym-out.txt")
	if err := os.Symlink(outsideFile, symTarget); err == nil {
		if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
			TaskToken: "tok-sec",
			Process:   &simulsysv1.ProcessSpec{Argv: []string{"/bin/true"}, StdoutPath: symTarget},
		}); err == nil {
			t.Fatal("expected symlink stdout_path to be rejected")
		}
		if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
			TaskToken: "tok-sec",
			Process: &simulsysv1.ProcessSpec{
				Argv: []string{"/bin/true"},
				CopyIn: map[string]*simulsysv1.CopyInSource{
					"in.txt": {Source: &simulsysv1.CopyInSource_HostPath{HostPath: symTarget}},
				},
			},
		}); err == nil {
			t.Fatal("expected symlink copy_in host_path to be rejected")
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("create symlink: %v", err)
	}
}

func TestHostService_RunProcess_StatusNormalizationAndOLE(t *testing.T) {
	b, client, gj := startTestBroker(t, nil)

	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-status",
		LeaseID:     "lease-status",
		TaskWorkDir: t.TempDir(),
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}
	defer b.UnregisterTask("tok-status")

	cases := []struct {
		name      string
		gjResult  *pb.Response_Result
		wantStat  simulsysv1.ProcessStatus
		wantOOM   bool
		wantOLE   bool
		wantExit  int32
		wantSig   int32
	}{
		{
			name:     "TLE",
			gjResult: pb.Response_Result_builder{Status: pb.Response_Result_TimeLimitExceeded, Time: 1005_000_000, RunTime: 1010_000_000}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
		},
		{
			name:     "MLE",
			gjResult: pb.Response_Result_builder{Status: pb.Response_Result_MemoryLimitExceeded, Memory: 268435456}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED,
			wantOOM:  true,
		},
		{
			name:     "OLE_direct",
			gjResult: pb.Response_Result_builder{Status: pb.Response_Result_OutputLimitExceeded}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED,
			wantOLE:  true,
		},
		{
			name: "OLE_via_CollectSizeExceeded",
			gjResult: pb.Response_Result_builder{
				Status: pb.Response_Result_FileError,
				FileError: []*pb.Response_FileError{
					pb.Response_FileError_builder{Name: "stdout", Type: pb.Response_FileError_CollectSizeExceeded, Message: "size exceeded"}.Build(),
				},
			}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED,
			wantOLE:  true,
		},
		{
			name:     "NonZeroExit",
			gjResult: pb.Response_Result_builder{Status: pb.Response_Result_NonZeroExitStatus, ExitStatus: 7}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT,
			wantExit: 7,
		},
		{
			name:     "Signalled",
			gjResult: pb.Response_Result_builder{Status: pb.Response_Result_Signalled, ExitStatus: 11}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED,
			wantSig:  11,
		},
		{
			name:     "DangerousSyscall",
			gjResult: pb.Response_Result_builder{Status: pb.Response_Result_DangerousSyscall}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_DANGEROUS_SYSCALL,
		},
		{
			name:     "InternalError",
			gjResult: pb.Response_Result_builder{Status: pb.Response_Result_InternalError, Error: "cgroup init failed"}.Build(),
			wantStat: simulsysv1.ProcessStatus_PROCESS_STATUS_INTERNAL_ERROR,
		},
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gj.SetExecHandler(func(_ context.Context, req *pb.Request, _ *fakegojudge.FileStore) (*pb.Response, error) {
				return pb.Response_builder{
					RequestID: req.GetRequestID(),
					Results:   []*pb.Response_Result{tc.gjResult},
				}.Build(), nil
			})
			resp, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
				TaskToken: "tok-status",
				Process:   &simulsysv1.ProcessSpec{Name: tc.name, Argv: []string{"./prog"}},
			})
			if err != nil {
				t.Fatalf("RunProcess(%s): %v", tc.name, err)
			}
			got := resp.GetResult()
			if got.GetStatus() != tc.wantStat || got.GetOomKilled() != tc.wantOOM || got.GetOle() != tc.wantOLE ||
				got.GetExitCode() != tc.wantExit || got.GetSignal() != tc.wantSig {
				t.Fatalf("mismatch for %s: got status=%v oom=%v ole=%v exit=%d sig=%d",
					tc.name, got.GetStatus(), got.GetOomKilled(), got.GetOle(), got.GetExitCode(), got.GetSignal())
			}
		})
	}
}

func TestHostService_SingleConcurrencySource_RejectsReentryAllowsReportProgress(t *testing.T) {
	b, client, gj := startTestBroker(t, nil)

	startedCh := make(chan struct{})
	releaseCh := make(chan struct{})
	var once sync.Once
	gj.SetExecHandler(func(ctx context.Context, req *pb.Request, _ *fakegojudge.FileStore) (*pb.Response, error) {
		if req.GetCmd()[0].GetArgs()[0] == "slow" {
			once.Do(func() { close(startedCh) })
			select {
			case <-releaseCh:
			case <-ctx.Done():
				return nil, status.FromContextError(ctx.Err()).Err()
			}
		}
		return pb.Response_builder{
			RequestID: req.GetRequestID(),
			Results: []*pb.Response_Result{
				pb.Response_Result_builder{Status: pb.Response_Result_Accepted}.Build(),
			},
		}.Build(), nil
	})

	var progressCalls int
	var progMu sync.Mutex
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-conc-1",
		LeaseID:     "lease-conc-1",
		TaskWorkDir: t.TempDir(),
		Context:     context.Background(),
		OnProgress: func(completed, total int32, _ []byte) {
			progMu.Lock()
			progressCalls++
			progMu.Unlock()
		},
	}); err != nil {
		t.Fatalf("RegisterTask 1: %v", err)
	}
	defer b.UnregisterTask("tok-conc-1")

	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-conc-2",
		LeaseID:     "lease-conc-2",
		TaskWorkDir: t.TempDir(),
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask 2: %v", err)
	}
	defer b.UnregisterTask("tok-conc-2")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Start first RunProcess in background.
	firstDone := make(chan error, 1)
	go func() {
		_, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
			TaskToken: "tok-conc-1",
			Process:   &simulsysv1.ProcessSpec{Name: "p1", Argv: []string{"slow"}},
		})
		firstDone <- err
	}()
	<-startedCh

	// 1. Concurrent second RunProcess on SAME task_token -> immediate FAILED_PRECONDITION!
	_, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: "tok-conc-1",
		Process:   &simulsysv1.ProcessSpec{Name: "p2", Argv: []string{"fast"}},
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition on concurrent RunProcess reentry, got %v", err)
	}

	// 2. Concurrent ReportProgress on SAME task_token -> MUST succeed!
	if _, err := client.ReportProgress(ctx, &simulsysv1.ReportProgressRequest{
		TaskToken:      "tok-conc-1",
		CompletedCases: 2,
		TotalCases:     10,
		LogChunk:       []byte("running case 3"),
	}); err != nil {
		t.Fatalf("expected ReportProgress to succeed during in-flight RunProcess, got %v", err)
	}
	progMu.Lock()
	if progressCalls != 1 {
		t.Fatalf("expected 1 progress callback, got %d", progressCalls)
	}
	progMu.Unlock()

	// 3. Concurrent RunProcess on DIFFERENT task_token -> MUST succeed!
	if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: "tok-conc-2",
		Process:   &simulsysv1.ProcessSpec{Name: "other", Argv: []string{"fast"}},
	}); err != nil {
		t.Fatalf("expected RunProcess on independent task_token to succeed, got %v", err)
	}

	// Release first RunProcess -> completes cleanly and frees slot for next sequential RunProcess.
	close(releaseCh)
	if err := <-firstDone; err != nil {
		t.Fatalf("first RunProcess failed: %v", err)
	}
	if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: "tok-conc-1",
		Process:   &simulsysv1.ProcessSpec{Name: "p3", Argv: []string{"fast"}},
	}); err != nil {
		t.Fatalf("sequential RunProcess after release failed: %v", err)
	}
}
