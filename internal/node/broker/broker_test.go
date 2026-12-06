package broker_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/artifact"
	"simulsys/internal/node/broker"
	"simulsys/internal/testkit/fakegojudge"
)

func startTestBroker(t *testing.T, mutate func(*broker.Config)) (*broker.Broker, simulsysv1.HostServiceClient, *fakegojudge.Server) {
	t.Helper()
	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })

	sidecar, err := broker.NewGRPCSidecarClient(gj.Addr())
	if err != nil {
		t.Fatalf("new sidecar client: %v", err)
	}
	t.Cleanup(func() { _ = sidecar.Close() })

	cfg := broker.Config{
		ListenAddr: "127.0.0.1:0",
		WorkDir:    t.TempDir(),
		Sidecar:    sidecar,
	}
	if mutate != nil {
		mutate(&cfg)
	}

	b, err := broker.New(cfg)
	if err != nil {
		t.Fatalf("broker.New: %v", err)
	}
	if err := b.Start(); err != nil {
		t.Fatalf("broker.Start: %v", err)
	}
	t.Cleanup(func() { _ = b.Close() })

	conn, client, err := broker.DialHostService(b.Addr())
	if err != nil {
		t.Fatalf("DialHostService(%q): %v", b.Addr(), err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return b, client, gj
}

func TestHostService_RejectsInvalidExpiredAndCanceledTaskToken(t *testing.T) {
	b, client, _ := startTestBroker(t, nil)

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	assertAllRPCsRejected := func(label, token string) {
		t.Helper()
		if _, err := client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
			TaskToken: token,
			Process:   &simulsysv1.ProcessSpec{Name: "p", Argv: []string{"/bin/true"}},
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s RunProcess: got %v, want Unauthenticated", label, err)
		}
		if _, err := client.RunProcessGroup(ctx, &simulsysv1.RunProcessGroupRequest{
			TaskToken:    token,
			ClockLimitMs: 1000,
			Processes: []*simulsysv1.ProcessSpec{
				{Name: "a", Argv: []string{"/bin/true"}},
				{Name: "b", Argv: []string{"/bin/true"}},
			},
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s RunProcessGroup: got %v, want Unauthenticated", label, err)
		}
		if _, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
			TaskToken:  token,
			SourcePath: "file.txt",
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s StageFile: got %v, want Unauthenticated", label, err)
		}
		if _, err := client.ReportProgress(ctx, &simulsysv1.ReportProgressRequest{
			TaskToken:      token,
			CompletedCases: 1,
			TotalCases:     2,
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s ReportProgress: got %v, want Unauthenticated", label, err)
		}
		if _, err := client.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
			TaskToken:  token,
			Name:       "bin",
			SourcePath: "out.bin",
			Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
			Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		}); status.Code(err) != codes.Unauthenticated {
			t.Fatalf("%s ExportArtifact: got %v, want Unauthenticated", label, err)
		}
	}

	// 1. Unknown / empty token.
	assertAllRPCsRejected("empty", "")
	assertAllRPCsRejected("unknown", "non-existent-token")

	// 2. Registered then unregistered (expired) token.
	workDir := t.TempDir()
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-expired",
		LeaseID:     "lease-1",
		TaskWorkDir: workDir,
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}
	b.UnregisterTask("tok-expired")
	assertAllRPCsRejected("unregistered", "tok-expired")

	// 3. Canceled task context token.
	taskCtx, taskCancel := context.WithCancel(context.Background())
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-canceled",
		LeaseID:     "lease-2",
		TaskWorkDir: workDir,
		Context:     taskCtx,
	}); err != nil {
		t.Fatalf("RegisterTask canceled: %v", err)
	}
	defer b.UnregisterTask("tok-canceled")
	taskCancel()
	assertAllRPCsRejected("canceled", "tok-canceled")
}

func TestHostService_StageFile_PathWhitelistSymlinkGuardAndCleanup(t *testing.T) {
	b, client, gj := startTestBroker(t, nil)

	datasetDir := t.TempDir()
	resolvedInputDir := t.TempDir()
	resolvedInputFileDir := t.TempDir()
	workDir := t.TempDir()
	outsideDir := t.TempDir()

	datasetFile := filepath.Join(datasetDir, "1.in")
	resolvedDirFile := filepath.Join(resolvedInputDir, "helper.h")
	resolvedSingleFile := filepath.Join(resolvedInputFileDir, "main.bin")
	workFile := filepath.Join(workDir, "local.txt")
	outsideFile := filepath.Join(outsideDir, "secret.txt")

	for p, content := range map[string]string{
		datasetFile:        "dataset-input",
		resolvedDirFile:    "resolved-dir-content",
		resolvedSingleFile: "resolved-single-blob",
		workFile:           "work-file-content",
		outsideFile:        "top-secret",
	} {
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", p, err)
		}
	}

	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:          "tok-stage-1",
		LeaseID:            "lease-stage-1",
		DatasetDir:         datasetDir,
		ResolvedInputPaths: []string{resolvedInputDir, resolvedSingleFile},
		TaskWorkDir:        workDir,
		Context:            context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Allowed read-only sources: dataset_dir, resolved_inputs (dir and file), task_work_dir (abs and rel).
	for _, allowed := range []string{datasetFile, resolvedDirFile, resolvedSingleFile, workFile, "local.txt"} {
		resp, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
			TaskToken:  "tok-stage-1",
			SourcePath: allowed,
		})
		if err != nil {
			t.Fatalf("StageFile(%q) expected success, got %v", allowed, err)
		}
		if resp.GetFileHandle() == "" {
			t.Fatalf("StageFile(%q) returned empty file_handle", allowed)
		}
	}
	if gj.FileStore().LiveCount() != 5 {
		t.Fatalf("expected 5 staged files in fake go-judge, got %d", gj.FileStore().LiveCount())
	}

	// Forbidden: out-of-bounds absolute path and path traversal (..).
	for _, bad := range []string{
		outsideFile,
		"../secret.txt",
		filepath.Join(workDir, "..", filepath.Base(outsideDir), "secret.txt"),
		filepath.Join(datasetDir, "..", filepath.Base(outsideDir), "secret.txt"),
	} {
		if _, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
			TaskToken:  "tok-stage-1",
			SourcePath: bad,
		}); err == nil {
			t.Fatalf("StageFile(%q) expected error, got nil", bad)
		}
	}

	// Forbidden: symlink escape inside task_work_dir pointing outside.
	symlinkFile := filepath.Join(workDir, "escape-link.txt")
	if err := os.Symlink(outsideFile, symlinkFile); err == nil {
		if _, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
			TaskToken:  "tok-stage-1",
			SourcePath: symlinkFile,
		}); err == nil {
			t.Fatal("expected StageFile to reject symlink file escape")
		}
		symlinkDir := filepath.Join(workDir, "escape-dir")
		if err := os.Symlink(outsideDir, symlinkDir); err == nil {
			if _, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
				TaskToken:  "tok-stage-1",
				SourcePath: filepath.Join(symlinkDir, "secret.txt"),
			}); err == nil {
				t.Fatal("expected StageFile to reject symlink parent directory escape")
			}
		}
	} else if runtime.GOOS != "windows" {
		t.Fatalf("create symlink: %v", err)
	}

	// UnregisterTask must DeleteFile every staged handle on go-judge (zero leaks).
	b.UnregisterTask("tok-stage-1")
	if gj.FileStore().LiveCount() != 0 {
		t.Fatalf("expected 0 live files after UnregisterTask, got %d", gj.FileStore().LiveCount())
	}
	if len(gj.FileStore().DeletedIDs()) != 5 {
		t.Fatalf("expected 5 FileDelete calls, got %d", len(gj.FileStore().DeletedIDs()))
	}
}

func TestHostService_UnixSocketTransportAndPermissions(t *testing.T) {
	// Keep UDS path short (< 100 bytes) for cross-platform AF_UNIX sun_path limits.
	sockDir, err := os.MkdirTemp("", "ss-uds-")
	if err != nil {
		t.Fatalf("mkdirtemp: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	sockPath := filepath.Join(sockDir, "host.sock")

	b, client, _ := startTestBroker(t, func(cfg *broker.Config) {
		cfg.ListenAddr = "unix://" + sockPath
	})

	if runtime.GOOS != "windows" {
		fi, err := os.Stat(sockPath)
		if err != nil {
			t.Fatalf("stat uds socket: %v", err)
		}
		if perm := fi.Mode().Perm(); perm != 0o600 {
			t.Fatalf("expected UDS socket permission 0600, got %#o", perm)
		}
	}

	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-uds",
		LeaseID:     "lease-uds",
		TaskWorkDir: t.TempDir(),
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask: %v", err)
	}
	defer b.UnregisterTask("tok-uds")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.ReportProgress(ctx, &simulsysv1.ReportProgressRequest{
		TaskToken:      "tok-uds",
		CompletedCases: 1,
		TotalCases:     1,
	}); err != nil {
		t.Fatalf("ReportProgress over UDS failed: %v", err)
	}
}

func TestHostService_ExportArtifact_PathAndCrossTaskGuard_AndCanceledHandleCleanup(t *testing.T) {
	artMgr := artifact.NewManager(artifact.Config{})
	b, client, gj := startTestBroker(t, func(cfg *broker.Config) {
		cfg.ArtifactManager = artMgr
	})

	workDir1 := t.TempDir()
	workDir2 := t.TempDir()
	outsideDir := t.TempDir()

	file1 := filepath.Join(workDir1, "a.bin")
	outsideFile := filepath.Join(outsideDir, "secret.bin")
	if err := os.WriteFile(file1, []byte("payload-1"), 0o600); err != nil {
		t.Fatalf("write file1: %v", err)
	}
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write outside: %v", err)
	}

	taskCtx1, cancelTask1 := context.WithCancel(context.Background())
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-exp-1",
		LeaseID:     "lease-exp-1",
		TaskWorkDir: workDir1,
		Context:     taskCtx1,
	}); err != nil {
		t.Fatalf("RegisterTask 1: %v", err)
	}
	if err := b.RegisterTask(broker.TaskRegistration{
		TaskToken:   "tok-exp-2",
		LeaseID:     "lease-exp-2",
		TaskWorkDir: workDir2,
		Context:     context.Background(),
	}); err != nil {
		t.Fatalf("RegisterTask 2: %v", err)
	}
	defer b.UnregisterTask("tok-exp-2")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	// Stage a handle on task 1.
	staged, err := client.StageFile(ctx, &simulsysv1.StageFileRequest{
		TaskToken:  "tok-exp-1",
		SourcePath: file1,
	})
	if err != nil {
		t.Fatalf("StageFile: %v", err)
	}

	// Cross-task ExportArtifact using task 1's file_handle from task 2 MUST fail with PermissionDenied.
	if _, err := client.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
		TaskToken:  "tok-exp-2",
		Name:       "stolen",
		FileHandle: staged.GetFileHandle(),
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
	}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied on cross-task ExportArtifact file_handle, got %v", err)
	}

	// Traversal & out-of-bounds ExportArtifact source_path MUST fail with PermissionDenied.
	for _, bad := range []string{"../secret.bin", outsideFile} {
		if _, err := client.ExportArtifact(ctx, &simulsysv1.ExportArtifactRequest{
			TaskToken:  "tok-exp-1",
			Name:       "bad",
			SourcePath: bad,
			Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
			Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		}); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("ExportArtifact(%q): got %v, want PermissionDenied", bad, err)
		}
	}

	// Cancel task 1 context BEFORE UnregisterTask -> DeleteFile must STILL clean up all handles on go-judge!
	cancelTask1()
	b.UnregisterTask("tok-exp-1")
	if gj.FileStore().LiveCount() != 0 {
		t.Fatalf("expected 0 live files after canceled task cleanup, got %d", gj.FileStore().LiveCount())
	}
	if len(gj.FileStore().DeletedIDs()) != 1 {
		t.Fatalf("expected 1 FileDelete call after canceled task cleanup, got %d", len(gj.FileStore().DeletedIDs()))
	}
}
