package broker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/artifact"
	"simulsys/internal/node/fsguard"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/uuidv7"
)

const (
	// DefaultMaxStageFileBytes caps a single StageFile upload (256 MiB).
	DefaultMaxStageFileBytes int64 = 256 * 1024 * 1024
	// DefaultMaxOutputBytes caps stdout/stderr PipeCollector when ProcessSpec omits max_output_bytes (16 MiB).
	DefaultMaxOutputBytes int64 = 16 * 1024 * 1024
	// DefaultCopyOutMaxBytes caps copy_out when ProcessSpec omits copy_out_max_bytes (64 MiB).
	DefaultCopyOutMaxBytes int64 = 64 * 1024 * 1024
	// DefaultPidsLimit bounds spawned processes/threads when ProcessSpec omits pids_limit.
	DefaultPidsLimit int32 = 64
	// DefaultMaxProcessGroupClockLimitMs is the node hard ceiling for RunProcessGroup clock_limit_ms.
	DefaultMaxProcessGroupClockLimitMs int64 = 60_000
	// DefaultProcessGroupGracePeriodMs is the default grace period for RunProcessGroup cleanup.
	DefaultProcessGroupGracePeriodMs int64 = 2_000
	// MaxProcessGroupGracePeriodMs is the hard ceiling for RunProcessGroup grace_period_ms.
	MaxProcessGroupGracePeriodMs int64 = 5_000

	handleCleanupTimeout = 5 * time.Second
)

// Config configures the Judge Node Host Sandbox Broker and its local HostService gRPC server.
type Config struct {
	ListenAddr                 string
	WorkDir                    string
	Sidecar                    SidecarClient
	ArtifactManager            *artifact.Manager
	PipeProxyCPU               string
	MaxProcessGroupClockLimitMs int64
	MaxStageFileBytes          int64
	Clock                      clock.Clock
}

// TaskRegistration binds an active Work Unit's opaque task_token to its filesystem whitelist,
// artifact data-plane session, optional exclusive CPU core, cancellation context, and progress callback.
type TaskRegistration struct {
	TaskToken          string
	LeaseID            string
	EvaluationID       string
	DatasetDir         string
	ResolvedInputPaths []string
	TaskWorkDir        string
	ArtifactSession    artifact.TaskSession
	CPUSet             string
	Context            context.Context
	OnProgress         func(completedCases, totalCases int32, logChunk []byte)
}

type taskState struct {
	reg       TaskRegistration
	guard     *fsguard.PathGuard
	ctx       context.Context
	cancel    context.CancelFunc

	mu         sync.Mutex
	closed     bool
	execActive bool              // ADR-0005 single source of concurrency guard
	handles    map[string]string // opaque task-scoped file_handle -> go-judge remote fileID
}

// Broker implements Judge Node's Host Sandbox Broker (ADR-0004, ADR-0005), exposing the unified
// local HostService gRPC callback surface to Problem Plugins.
type Broker struct {
	simulsysv1.UnimplementedHostServiceServer

	cfg        Config
	clk        clock.Clock
	grpcServer *grpc.Server

	mu      sync.Mutex
	started bool
	lis     net.Listener
	addr    string
	udsPath string
	tasks   map[string]*taskState
}

// New constructs a Host Sandbox Broker.
func New(cfg Config) (*Broker, error) {
	if cfg.Clock == nil {
		cfg.Clock = clock.NewReal()
	}
	if cfg.MaxProcessGroupClockLimitMs <= 0 {
		cfg.MaxProcessGroupClockLimitMs = DefaultMaxProcessGroupClockLimitMs
	}
	if cfg.MaxStageFileBytes <= 0 {
		cfg.MaxStageFileBytes = DefaultMaxStageFileBytes
	}
	return &Broker{
		cfg:   cfg,
		clk:   cfg.Clock,
		tasks: make(map[string]*taskState),
	}, nil
}

// Start opens the local HostService gRPC listener (Linux UDS 0600; Windows loopback or UDS) and starts serving.
func (b *Broker) Start() error {
	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return errors.New("host sandbox broker already started")
	}

	network, rawAddr, udsPath, err := resolveHostListenAddr(b.cfg.ListenAddr, b.cfg.WorkDir)
	if err != nil {
		b.mu.Unlock()
		return err
	}

	if network == "unix" {
		if err := os.MkdirAll(filepath.Dir(udsPath), 0o700); err != nil {
			b.mu.Unlock()
			return fmt.Errorf("create host service uds dir: %w", err)
		}
		_ = os.Remove(udsPath)
	}

	lis, err := net.Listen(network, rawAddr)
	if err != nil {
		b.mu.Unlock()
		return fmt.Errorf("listen host service (%s %s): %w", network, rawAddr, err)
	}

	if network == "unix" && runtime.GOOS != "windows" {
		if err := os.Chmod(udsPath, 0o600); err != nil {
			_ = lis.Close()
			_ = os.Remove(udsPath)
			b.mu.Unlock()
			return fmt.Errorf("chmod host service uds 0600: %w", err)
		}
	}

	srv := grpc.NewServer(
		grpc.MaxRecvMsgSize(defaultMaxGRPCMessageBytes),
		grpc.MaxSendMsgSize(defaultMaxGRPCMessageBytes),
	)
	simulsysv1.RegisterHostServiceServer(srv, b)

	b.lis = lis
	b.grpcServer = srv
	b.udsPath = udsPath
	if network == "unix" {
		b.addr = "unix://" + udsPath
	} else {
		b.addr = lis.Addr().String()
	}
	b.started = true
	b.mu.Unlock()

	go func() {
		_ = srv.Serve(lis)
	}()
	return nil
}

// Addr returns the dialable local HostService address ("unix://<path>" or "127.0.0.1:<port>").
func (b *Broker) Addr() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.addr
}

// Close stops the HostService gRPC server, cleans up all remaining task FileHandles, and removes any UDS file.
func (b *Broker) Close() error {
	b.mu.Lock()
	srv := b.grpcServer
	udsPath := b.udsPath
	started := b.started
	b.started = false
	tokens := make([]string, 0, len(b.tasks))
	for tok := range b.tasks {
		tokens = append(tokens, tok)
	}
	b.mu.Unlock()

	for _, tok := range tokens {
		b.UnregisterTask(tok)
	}
	if started && srv != nil {
		srv.Stop()
	}
	if udsPath != "" {
		_ = os.Remove(udsPath)
	}
	return nil
}

// RegisterTask activates a Work Unit's task_token on the Host Sandbox Broker.
func (b *Broker) RegisterTask(reg TaskRegistration) error {
	tok := strings.TrimSpace(reg.TaskToken)
	if tok == "" {
		return errors.New("task_token is required")
	}
	guard, err := fsguard.NewPathGuard(reg.TaskWorkDir, reg.DatasetDir, reg.ResolvedInputPaths)
	if err != nil {
		return err
	}
	if strings.TrimSpace(reg.ArtifactSession.TaskToken) == "" {
		reg.ArtifactSession.TaskToken = tok
	}
	if strings.TrimSpace(reg.ArtifactSession.TaskWorkDir) == "" {
		reg.ArtifactSession.TaskWorkDir = guard.TaskWorkDir()
	}
	if strings.TrimSpace(reg.ArtifactSession.EvaluationID) == "" {
		reg.ArtifactSession.EvaluationID = reg.EvaluationID
	}
	parentCtx := reg.Context
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	taskCtx, cancel := context.WithCancel(parentCtx)

	st := &taskState{
		reg:     reg,
		guard:   guard,
		ctx:     taskCtx,
		cancel:  cancel,
		handles: make(map[string]string),
	}

	b.mu.Lock()
	if _, exists := b.tasks[tok]; exists {
		b.mu.Unlock()
		cancel()
		return fmt.Errorf("task_token %q is already registered", tok)
	}
	b.tasks[tok] = st
	b.mu.Unlock()
	return nil
}

// UnregisterTask invalidates task_token, cancels any in-flight sidecar execution for it,
// and synchronously calls FileDelete on go-judge for every FileHandle owned by this task.
func (b *Broker) UnregisterTask(taskToken string) {
	tok := strings.TrimSpace(taskToken)
	if tok == "" {
		return
	}
	b.mu.Lock()
	st, ok := b.tasks[tok]
	if ok {
		delete(b.tasks, tok)
	}
	b.mu.Unlock()
	if !ok {
		return
	}

	st.mu.Lock()
	st.closed = true
	remoteIDs := make([]string, 0, len(st.handles))
	for _, rid := range st.handles {
		remoteIDs = append(remoteIDs, rid)
	}
	st.handles = make(map[string]string)
	st.mu.Unlock()

	st.cancel()
	b.deleteRemoteFiles(remoteIDs)
}

// LookupArtifactSession returns the active Work Unit's artifact TaskSession for taskToken, if active.
func (b *Broker) LookupArtifactSession(taskToken string) (artifact.TaskSession, bool) {
	st, err := b.lookupActiveTask(taskToken)
	if err != nil {
		return artifact.TaskSession{}, false
	}
	return st.reg.ArtifactSession, true
}

// DialHostService dials a local HostService gRPC server (supports unix:// and loopback TCP).
func DialHostService(addr string) (*grpc.ClientConn, simulsysv1.HostServiceClient, error) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return nil, nil, errors.New("host service address is required")
	}
	dialOpts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(defaultMaxGRPCMessageBytes),
			grpc.MaxCallSendMsgSize(defaultMaxGRPCMessageBytes),
		),
	}
	var target string
	if strings.HasPrefix(trimmed, "unix://") {
		sockPath := strings.TrimPrefix(trimmed, "unix://")
		target = "passthrough:///unix"
		dialOpts = append(dialOpts, grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sockPath)
		}))
	} else {
		target = strings.TrimPrefix(trimmed, "tcp://")
	}
	conn, err := grpc.NewClient(target, dialOpts...)
	if err != nil {
		return nil, nil, fmt.Errorf("dial host service %q: %w", trimmed, err)
	}
	return conn, simulsysv1.NewHostServiceClient(conn), nil
}

// StageFile uploads a whitelisted read-only host file to go-judge's file store and returns
// an opaque task-scoped file_handle that is automatically deleted when the Work Unit finishes or cancels.
func (b *Broker) StageFile(ctx context.Context, req *simulsysv1.StageFileRequest) (*simulsysv1.StageFileResponse, error) {
	st, err := b.lookupActiveTask(req.GetTaskToken())
	if err != nil {
		return nil, err
	}
	if b.cfg.Sidecar == nil {
		return nil, status.Error(codes.FailedPrecondition, "tier 1 go-judge sidecar is not configured")
	}

	resolvedPath, err := st.guard.ResolveReadFile(req.GetSourcePath())
	if err != nil {
		return nil, mapPathError(err)
	}
	content, err := fsguard.ReadBoundedRegularFile(resolvedPath, b.cfg.MaxStageFileBytes)
	if err != nil {
		if errors.Is(err, fsguard.ErrFileSizeLimit) {
			return nil, status.Errorf(codes.ResourceExhausted, "read stage file: %v", err)
		}
		return nil, mapPathError(err)
	}

	callCtx, cancel := mergeContext(ctx, st.ctx)
	defer cancel()

	remoteID, err := b.cfg.Sidecar.FileAdd(callCtx, filepath.Base(resolvedPath), content)
	if err != nil {
		return nil, mapSidecarError("stage file", err)
	}

	handle, ok := b.registerHandle(st, remoteID)
	if !ok {
		b.deleteRemoteFiles([]string{remoteID})
		return nil, status.Error(codes.Unauthenticated, "task_token expired or canceled during StageFile")
	}
	return &simulsysv1.StageFileResponse{
		FileHandle: handle,
	}, nil
}

// ReportProgress forwards progress and log chunks into the Work Unit's 200ms / 64KB coalescer.
// Intentionally does NOT acquire the sandbox execution mutex so plugins can report progress concurrently.
func (b *Broker) ReportProgress(_ context.Context, req *simulsysv1.ReportProgressRequest) (*simulsysv1.ReportProgressResponse, error) {
	st, err := b.lookupActiveTask(req.GetTaskToken())
	if err != nil {
		return nil, err
	}
	if st.reg.OnProgress != nil {
		st.reg.OnProgress(req.GetCompletedCases(), req.GetTotalCases(), req.GetLogChunk())
	}
	return &simulsysv1.ReportProgressResponse{}, nil
}

// ExportArtifact validates path boundaries and delegates artifact export to Judge Node's artifact.Manager.
// Supports both source_path (inside task_work_dir) and task-scoped file_handle (fetched from go-judge).
func (b *Broker) ExportArtifact(ctx context.Context, req *simulsysv1.ExportArtifactRequest) (*simulsysv1.ExportArtifactResponse, error) {
	st, err := b.lookupActiveTask(req.GetTaskToken())
	if err != nil {
		return nil, err
	}
	if b.cfg.ArtifactManager == nil {
		return nil, status.Error(codes.FailedPrecondition, "artifact manager is not configured")
	}

	hasSource := strings.TrimSpace(req.GetSourcePath()) != ""
	hasHandle := strings.TrimSpace(req.GetFileHandle()) != ""
	if hasSource == hasHandle {
		return nil, status.Error(codes.InvalidArgument, "exactly one of source_path or file_handle must be set")
	}

	callCtx, cancel := mergeContext(ctx, st.ctx)
	defer cancel()

	if hasSource {
		expectDir := req.GetKind() == simulsysv1.ArtifactKind_ARTIFACT_KIND_DIR_ARCHIVE
		resolvedPath, err := st.guard.ResolveExportSource(req.GetSourcePath(), expectDir)
		if err != nil {
			return nil, mapPathError(err)
		}
		ref, err := b.cfg.ArtifactManager.Export(callCtx, st.reg.ArtifactSession, artifact.ExportSpec{
			Name:           req.GetName(),
			SourcePath:     resolvedPath,
			SourceVerified: true,
			Kind:           req.GetKind(),
			Purpose:        req.GetPurpose(),
			Visibility:     req.GetVisibility(),
			MediaType:      req.GetMediaType(),
			Label:          req.GetLabel(),
		})
		if err != nil {
			return nil, mapArtifactError(err)
		}
		return &simulsysv1.ExportArtifactResponse{Artifact: ref}, nil
	}

	// Export from task-scoped file_handle stored in go-judge directly from memory (no temp file).
	if req.GetKind() != simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB {
		return nil, status.Error(codes.InvalidArgument, "file_handle export only supports ARTIFACT_KIND_BLOB")
	}
	if b.cfg.Sidecar == nil {
		return nil, status.Error(codes.FailedPrecondition, "tier 1 go-judge sidecar is not configured")
	}
	remoteID, ok := st.lookupHandle(req.GetFileHandle())
	if !ok {
		return nil, status.Errorf(codes.PermissionDenied, "file_handle %q does not belong to this task_token", req.GetFileHandle())
	}
	_, content, err := b.cfg.Sidecar.FileGet(callCtx, remoteID)
	if err != nil {
		return nil, mapSidecarError("fetch cached file_handle for ExportArtifact", err)
	}

	ref, err := b.cfg.ArtifactManager.Export(callCtx, st.reg.ArtifactSession, artifact.ExportSpec{
		Name:       req.GetName(),
		Content:    content,
		HasContent: true,
		Kind:       req.GetKind(),
		Purpose:    req.GetPurpose(),
		Visibility: req.GetVisibility(),
		MediaType:  req.GetMediaType(),
		Label:      req.GetLabel(),
	})
	if err != nil {
		return nil, mapArtifactError(err)
	}
	return &simulsysv1.ExportArtifactResponse{Artifact: ref}, nil
}

// RunProcess executes a single sandboxed process via go-judge (implemented in process.go).
func (b *Broker) RunProcess(ctx context.Context, req *simulsysv1.RunProcessRequest) (*simulsysv1.RunProcessResponse, error) {
	return b.runProcess(ctx, req)
}

// RunProcessGroup executes >= 2 sandboxed processes connected by pipes via go-judge (implemented in process.go).
func (b *Broker) RunProcessGroup(ctx context.Context, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
	return b.runProcessGroup(ctx, req)
}

func (b *Broker) lookupActiveTask(taskToken string) (*taskState, error) {
	tok := strings.TrimSpace(taskToken)
	if tok == "" {
		return nil, status.Error(codes.Unauthenticated, "task_token is required")
	}
	b.mu.Lock()
	st, ok := b.tasks[tok]
	b.mu.Unlock()
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "unknown or expired task_token")
	}
	st.mu.Lock()
	closed := st.closed
	st.mu.Unlock()
	if closed || st.ctx.Err() != nil {
		return nil, status.Error(codes.Unauthenticated, "task_token is canceled or inactive")
	}
	return st, nil
}

func (b *Broker) registerHandle(st *taskState, remoteID string) (string, bool) {
	handle := "fh_" + uuidv7.NewAt(b.clk.Now().UTC()).String()
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed || st.ctx.Err() != nil {
		return "", false
	}
	st.handles[handle] = remoteID
	return handle, true
}

func (st *taskState) lookupHandle(handle string) (string, bool) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return "", false
	}
	rid, ok := st.handles[handle]
	return rid, ok
}

func (st *taskState) acquireExecSlot() bool {
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed || st.execActive {
		return false
	}
	st.execActive = true
	return true
}

func (st *taskState) releaseExecSlot() {
	st.mu.Lock()
	st.execActive = false
	st.mu.Unlock()
}

func (b *Broker) deleteRemoteFiles(remoteIDs []string) {
	if b.cfg.Sidecar == nil || len(remoteIDs) == 0 {
		return
	}
	cleanCtx, cancel := context.WithTimeout(context.Background(), handleCleanupTimeout)
	defer cancel()
	for _, rid := range remoteIDs {
		_ = b.cfg.Sidecar.FileDelete(cleanCtx, rid)
	}
}

func resolveHostListenAddr(configured, workDir string) (network, rawAddr, udsPath string, err error) {
	trimmed := strings.TrimSpace(configured)
	if trimmed != "" {
		if strings.HasPrefix(trimmed, "unix://") {
			p := strings.TrimSpace(strings.TrimPrefix(trimmed, "unix://"))
			if p == "" {
				return "", "", "", errors.New("empty unix socket path for HostService")
			}
			return "unix", p, p, nil
		}
		raw := strings.TrimPrefix(trimmed, "tcp://")
		return "tcp", raw, "", nil
	}

	if runtime.GOOS == "windows" {
		return "tcp", "127.0.0.1:0", "", nil
	}
	base := strings.TrimSpace(workDir)
	if base == "" {
		base = os.TempDir()
	}
	sock := filepath.Join(base, "host.sock")
	if len(sock) > 96 {
		// Linux AF_UNIX sun_path max is 108 bytes; fall back to short temp path when workDir is deeply nested.
		sock = filepath.Join(os.TempDir(), "simulsys-host-"+uuidv7.NewAt(time.Now().UTC()).String()[:12]+".sock")
	}
	return "unix", sock, sock, nil
}

func mergeContext(rpcCtx, taskCtx context.Context) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(rpcCtx)
	stop := context.AfterFunc(taskCtx, cancel)
	return ctx, func() {
		stop()
		cancel()
	}
}

func mapPathError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, fsguard.ErrInvalidPathSyntax) {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	if errors.Is(err, fsguard.ErrFileSizeLimit) {
		return status.Error(codes.ResourceExhausted, err.Error())
	}
	if errors.Is(err, fsguard.ErrPathViolation) {
		return status.Error(codes.PermissionDenied, err.Error())
	}
	return status.Error(codes.PermissionDenied, err.Error())
}

func mapArtifactError(err error) error {
	switch {
	case errors.Is(err, artifact.ErrQuotaExceeded):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, artifact.ErrInvalidPath), errors.Is(err, artifact.ErrUnsupportedFileType):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, artifact.ErrTransferFailed):
		return status.Error(codes.Unavailable, err.Error())
	default:
		return status.Error(codes.Internal, err.Error())
	}
}

func mapSidecarError(op string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) {
		return status.Errorf(codes.Canceled, "%s canceled", op)
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return status.Errorf(codes.DeadlineExceeded, "%s timed out", op)
	}
	if st, ok := status.FromError(err); ok {
		return status.Errorf(st.Code(), "%s: %s", op, st.Message())
	}
	return status.Errorf(codes.Unavailable, "%s: %v", op, err)
}
