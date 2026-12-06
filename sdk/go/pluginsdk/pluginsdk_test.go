package pluginsdk_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/sdk/go/pluginsdk"
)

type echoPlugin struct {
	pluginsdk.BasePlugin
	host pluginsdk.HostClient
}

func (p *echoPlugin) ValidateProblem(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}

func (p *echoPlugin) EvaluateSingleShot(ctx context.Context, req *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	if p.host != nil {
		if err := p.host.ReportProgress(ctx, req.GetTaskToken(), 1, 1, []byte("done")); err != nil {
			return nil, err
		}
	}
	return &simulsysv1.EvaluateSingleShotResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: []byte(`{"verdict":"Accepted","normalized_score":1}`),
	}, nil
}

func TestParseConfig_FlagsOverrideEnv(t *testing.T) {
	t.Setenv(pluginsdk.EnvListenAddr, "127.0.0.1:41000")
	t.Setenv(pluginsdk.EnvHostServiceAddr, "127.0.0.1:41001")

	cfg, err := pluginsdk.ParseConfig(nil)
	if err != nil {
		t.Fatalf("ParseConfig(nil) failed: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:41000" || cfg.HostAddr != "127.0.0.1:41001" {
		t.Fatalf("unexpected env config: %+v", cfg)
	}

	cfg, err = pluginsdk.ParseConfig([]string{"--listen-addr=127.0.0.1:42000", "--host-addr=127.0.0.1:42001"})
	if err != nil {
		t.Fatalf("ParseConfig(flags) failed: %v", err)
	}
	if cfg.ListenAddr != "127.0.0.1:42000" || cfg.HostAddr != "127.0.0.1:42001" {
		t.Fatalf("expected flags to override env, got %+v", cfg)
	}
}

func TestFakeHostService_ProcessStubbing_FileHandles_Artifacts_AndSingleConcurrency(t *testing.T) {
	fake := pluginsdk.NewFakeHostService()

	// 1. StageFile + FileHandle lifecycle & cross-task isolation.
	dir := t.TempDir()
	srcFile := filepath.Join(dir, "solution.bin")
	payload := []byte("compiled-binary-bytes")
	if err := os.WriteFile(srcFile, payload, 0o600); err != nil {
		t.Fatal(err)
	}

	fh, err := fake.StageFile(context.Background(), "task-1", srcFile)
	if err != nil {
		t.Fatalf("StageFile failed: %v", err)
	}
	if fh == "" {
		t.Fatal("expected non-empty file handle")
	}
	if handles := fake.ActiveFileHandles("task-1"); len(handles) != 1 || handles[0] != fh {
		t.Fatalf("unexpected active handles: %v", handles)
	}

	// Using task-1's handle from task-2 MUST fail with PermissionDenied.
	_, err = fake.RunProcess(context.Background(), "task-2", &simulsysv1.ProcessSpec{
		Name:        "run",
		Argv:        []string{"./a.out"},
		FileHandles: map[string]string{"a.out": fh},
	})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for cross-task file handle, got %v", err)
	}

	// 2. Process stubbing + copy_out_cached handle registration.
	fake.OnRunProcess = func(_ context.Context, _ string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
		return &simulsysv1.ProcessResult{
			Name:         spec.GetName(),
			Status:       simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			ExitCode:     0,
			CpuTimeMs:    42,
			ClockTimeMs:  55,
			MemoryPeakKb: 16384,
		}, nil
	}
	res, err := fake.RunProcess(context.Background(), "task-1", &simulsysv1.ProcessSpec{
		Name:          "compile",
		Argv:          []string{"g++", "main.cpp"},
		CopyOutCached: []string{"a.out"},
		CopyIn: map[string]*simulsysv1.CopyInSource{
			"prev.bin": {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: fh}},
		},
	})
	if err != nil {
		t.Fatalf("RunProcess failed: %v", err)
	}
	if res.GetCpuTimeMs() != 42 || res.GetMemoryPeakKb() != 16384 {
		t.Fatalf("unexpected process result: %+v", res)
	}
	cachedHandle := res.GetCachedFileHandles()["a.out"]
	if cachedHandle == "" {
		t.Fatalf("expected copy_out_cached handle for a.out, got %+v", res.GetCachedFileHandles())
	}
	if len(fake.ActiveFileHandles("task-1")) != 2 {
		t.Fatalf("expected 2 active handles for task-1, got %v", fake.ActiveFileHandles("task-1"))
	}

	// 3. RunProcessGroup stubbing with exit_order.
	fake.OnRunProcessGroup = func(_ context.Context, _ string, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
		return &simulsysv1.RunProcessGroupResponse{
			Results: []*simulsysv1.ProcessResult{
				{Name: "solution", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK, ExitOrder: 1, CpuTimeMs: 10},
				{Name: "interactor", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK, ExitOrder: 2, CpuTimeMs: 8},
			},
		}, nil
	}
	grpResp, err := fake.RunProcessGroup(context.Background(), "task-1", &simulsysv1.RunProcessGroupRequest{
		Processes: []*simulsysv1.ProcessSpec{
			{Name: "solution", Argv: []string{"./sol"}},
			{Name: "interactor", Argv: []string{"./interactor"}},
		},
		PipeMappings: []*simulsysv1.PipeMapping{
			{FromProcess: "solution", FromFd: 1, ToProcess: "interactor", ToFd: 0},
			{FromProcess: "interactor", FromFd: 1, ToProcess: "solution", ToFd: 0},
		},
		ClockLimitMs: 5000,
	})
	if err != nil {
		t.Fatalf("RunProcessGroup failed: %v", err)
	}
	if len(grpResp.GetResults()) != 2 || grpResp.GetResults()[0].GetExitOrder() != 1 || grpResp.GetResults()[1].GetExitOrder() != 2 {
		t.Fatalf("unexpected group results: %+v", grpResp.GetResults())
	}

	// 4. ExportArtifact captures exact SHA-256 from source_path and from file_handle.
	artRef, err := fake.ExportArtifact(context.Background(), "task-1", &simulsysv1.ExportArtifactRequest{
		Name:       "binary",
		SourcePath: srcFile,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		MediaType:  "application/octet-stream",
	})
	if err != nil {
		t.Fatalf("ExportArtifact failed: %v", err)
	}
	wantSum := sha256.Sum256(payload)
	if artRef.GetSha256() != hex.EncodeToString(wantSum[:]) || artRef.GetSizeBytes() != int64(len(payload)) {
		t.Fatalf("unexpected artifact ref: %+v", artRef)
	}
	if captured := fake.ExportedArtifacts("task-1"); len(captured) != 1 || string(captured[0].Content) != string(payload) {
		t.Fatalf("unexpected captured artifacts: %+v", captured)
	}

	// 5. Single-concurrency-source violation assertion + concurrent ReportProgress allowed + distinct task_token allowed.
	started := make(chan struct{})
	release := make(chan struct{})
	fake.OnRunProcess = func(_ context.Context, taskToken string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
		if taskToken == "task-1" && spec.GetName() == "first" {
			close(started)
			<-release
		}
		return &simulsysv1.ProcessResult{Name: spec.GetName(), Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK}, nil
	}

	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := fake.RunProcess(context.Background(), "task-1", &simulsysv1.ProcessSpec{Name: "first"}); err != nil {
			t.Errorf("first RunProcess failed: %v", err)
		}
	}()

	<-started

	// ReportProgress on same task-1 MUST succeed concurrently!
	if err := fake.ReportProgress(context.Background(), "task-1", 1, 5, []byte("running")); err != nil {
		t.Fatalf("concurrent ReportProgress should succeed, got %v", err)
	}

	// Second RunProcess on DIFFERENT task-2 MUST succeed concurrently!
	if _, err := fake.RunProcess(context.Background(), "task-2", &simulsysv1.ProcessSpec{Name: "other"}); err != nil {
		t.Fatalf("concurrent RunProcess on distinct task_token should succeed, got %v", err)
	}

	// Second RunProcess on SAME task-1 MUST fail with FAILED_PRECONDITION and record violation!
	_, err = fake.RunProcess(context.Background(), "task-1", &simulsysv1.ProcessSpec{Name: "second"})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("expected FailedPrecondition for same task_token concurrency violation, got %v", err)
	}
	if fake.ConcurrencyViolations() != 1 {
		t.Fatalf("expected 1 concurrency violation, got %d", fake.ConcurrencyViolations())
	}

	close(release)
	wg.Wait()

	// 6. ReleaseTask cleans up handles and invalidates further use.
	fake.ReleaseTask("task-1")
	if len(fake.ActiveFileHandles("task-1")) != 0 {
		t.Fatalf("expected 0 active handles after ReleaseTask, got %v", fake.ActiveFileHandles("task-1"))
	}
	_, err = fake.RunProcess(context.Background(), "task-1", &simulsysv1.ProcessSpec{
		Name:        "after-release",
		FileHandles: map[string]string{"a.out": fh},
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("expected NotFound for released file handle, got %v", err)
	}
}

func TestServer_And_GRPCHostClient_ServeHealthAndGracefulShutdown(t *testing.T) {
	// Mount FakeHostService as a real gRPC HostService server.
	fakeHost := pluginsdk.NewFakeHostService()
	hostLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	hostSrv := grpc.NewServer()
	simulsysv1.RegisterHostServiceServer(hostSrv, fakeHost.GRPCServer())
	go func() { _ = hostSrv.Serve(hostLn) }()
	defer hostSrv.Stop()

	hostClient, err := pluginsdk.DialHostService(hostLn.Addr().String())
	if err != nil {
		t.Fatalf("DialHostService failed: %v", err)
	}
	defer hostClient.Close()

	manifest := []byte(`{"plugin_id":"ext.echo","version":"1.0.0","plugin_api_version":"v1","execution_mode":"single_shot"}`)
	plugin := &echoPlugin{
		BasePlugin: pluginsdk.NewBasePlugin(manifest),
		host:       hostClient,
	}

	listenAddr := "127.0.0.1:0"
	var sockPath string
	if runtime.GOOS != "windows" {
		sockPath = filepath.Join(t.TempDir(), "plugin.sock")
		listenAddr = "unix://" + sockPath
	}

	srv := pluginsdk.NewServer(pluginsdk.Config{
		ListenAddr:    listenAddr,
		HostAddr:      hostLn.Addr().String(),
		ShutdownGrace: 2 * time.Second,
	}, plugin)

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() {
		errCh <- srv.Serve(ctx)
	}()

	select {
	case <-srv.Ready():
	case err := <-errCh:
		t.Fatalf("server exited early: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for plugin server ready")
	}

	if sockPath != "" {
		info, err := os.Stat(sockPath)
		if err != nil {
			t.Fatalf("stat unix socket: %v", err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected unix socket permissions 0600, got %#o", info.Mode().Perm())
		}
	}

	conn, err := pluginsdk.DialLocalGRPC(srv.Addr())
	if err != nil {
		t.Fatalf("DialLocalGRPC(%s) failed: %v", srv.Addr(), err)
	}
	defer conn.Close()

	// Check standard grpc.health.v1.Health returns SERVING.
	healthClient := grpc_health_v1.NewHealthClient(conn)
	hResp, err := healthClient.Check(context.Background(), &grpc_health_v1.HealthCheckRequest{})
	if err != nil {
		t.Fatalf("Health.Check failed: %v", err)
	}
	if hResp.GetStatus() != grpc_health_v1.HealthCheckResponse_SERVING {
		t.Fatalf("expected SERVING, got %v", hResp.GetStatus())
	}

	// Check GetManifest and EvaluateSingleShot (which calls back to HostService.ReportProgress!).
	pluginClient := simulsysv1.NewProblemPluginServiceClient(conn)
	mResp, err := pluginClient.GetManifest(context.Background(), &simulsysv1.GetManifestRequest{})
	if err != nil {
		t.Fatalf("GetManifest failed: %v", err)
	}
	if string(mResp.GetManifestJson()) != string(manifest) {
		t.Fatalf("manifest mismatch: got %s", string(mResp.GetManifestJson()))
	}

	evalResp, err := pluginClient.EvaluateSingleShot(context.Background(), &simulsysv1.EvaluateSingleShotRequest{
		TaskToken: "tok-e2e",
	})
	if err != nil {
		t.Fatalf("EvaluateSingleShot failed: %v", err)
	}
	if evalResp.GetCompletionMode() != simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED {
		t.Fatalf("unexpected completion mode: %v", evalResp.GetCompletionMode())
	}
	if reports := fakeHost.ProgressReports("tok-e2e"); len(reports) != 1 || string(reports[0].GetLogChunk()) != "done" {
		t.Fatalf("expected 1 progress report over gRPC HostService, got %+v", reports)
	}

	// Graceful shutdown on context cancel.
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("Serve returned error on graceful shutdown: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for graceful shutdown")
	}

	if sockPath != "" {
		if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
			t.Fatalf("expected unix socket %s removed after shutdown, stat err=%v", sockPath, err)
		}
	}
}
