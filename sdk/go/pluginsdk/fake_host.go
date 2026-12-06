package pluginsdk

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"sort"
	"sync"
	"sync/atomic"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

// CapturedArtifact records an artifact exported through FakeHostService.
type CapturedArtifact struct {
	TaskToken string
	Ref       *simulsysv1.ArtifactRef
	Content   []byte
	Request   *simulsysv1.ExportArtifactRequest
}

type fakeHandle struct {
	taskToken  string
	sourcePath string
	content    []byte
}

// FakeHostService is an offline in-memory implementation of both HostClient and
// simulsysv1.HostServiceServer for fast, sandbox-free Problem Plugin unit testing.
//
// It supports process/process-group stubbing with arbitrary resource & exit_order injection,
// FileHandle lifecycle & cross-task isolation tracking, artifact capture, progress recording,
// and ADR-0005 single-concurrency-source enforcement per task_token.
type FakeHostService struct {
	// Optional test stubs.
	OnRunProcess      func(ctx context.Context, taskToken string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error)
	OnRunProcessGroup func(ctx context.Context, taskToken string, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error)

	seq atomic.Int64

	mu                    sync.Mutex
	activeExecByTask      map[string]int
	concurrencyViolations int
	handles               map[string]*fakeHandle
	releasedHandles       map[string]string // handle -> taskToken
	processCalls          []*simulsysv1.RunProcessRequest
	processGroupCalls     []*simulsysv1.RunProcessGroupRequest
	progressByTask        map[string][]*simulsysv1.ReportProgressRequest
	artifactsByTask       map[string][]CapturedArtifact
}

// NewFakeHostService constructs a ready-to-use offline FakeHostService.
func NewFakeHostService() *FakeHostService {
	return &FakeHostService{
		activeExecByTask: make(map[string]int),
		handles:          make(map[string]*fakeHandle),
		releasedHandles:  make(map[string]string),
		progressByTask:   make(map[string][]*simulsysv1.ReportProgressRequest),
		artifactsByTask:  make(map[string][]CapturedArtifact),
	}
}

// --- HostClient interface implementation ---

func (f *FakeHostService) RunProcess(ctx context.Context, taskToken string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
	resp, err := f.runProcessInternal(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: taskToken,
		Process:   spec,
	})
	if err != nil {
		return nil, err
	}
	return resp.GetResult(), nil
}

func (f *FakeHostService) RunProcessGroup(ctx context.Context, taskToken string, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "RunProcessGroupRequest is required")
	}
	cloned := proto.Clone(req).(*simulsysv1.RunProcessGroupRequest)
	cloned.TaskToken = taskToken
	return f.runProcessGroupInternal(ctx, cloned)
}

func (f *FakeHostService) StageFile(ctx context.Context, taskToken string, sourcePath string) (string, error) {
	resp, err := f.stageFileInternal(ctx, &simulsysv1.StageFileRequest{
		TaskToken:  taskToken,
		SourcePath: sourcePath,
	})
	if err != nil {
		return "", err
	}
	return resp.GetFileHandle(), nil
}

func (f *FakeHostService) ReportProgress(ctx context.Context, taskToken string, completedCases, totalCases int32, logChunk []byte) error {
	_, err := f.reportProgressInternal(ctx, &simulsysv1.ReportProgressRequest{
		TaskToken:      taskToken,
		CompletedCases: completedCases,
		TotalCases:     totalCases,
		LogChunk:       append([]byte(nil), logChunk...),
	})
	return err
}

func (f *FakeHostService) ExportArtifact(ctx context.Context, taskToken string, req *simulsysv1.ExportArtifactRequest) (*simulsysv1.ArtifactRef, error) {
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "ExportArtifactRequest is required")
	}
	cloned := proto.Clone(req).(*simulsysv1.ExportArtifactRequest)
	cloned.TaskToken = taskToken
	resp, err := f.exportArtifactInternal(ctx, cloned)
	if err != nil {
		return nil, err
	}
	return resp.GetArtifact(), nil
}

// --- simulsysv1.HostServiceServer gRPC implementation ---

// ServeGRPC adapts FakeHostService to simulsysv1.HostServiceServer when mounted on a grpc.Server.
type fakeHostGRPCServer struct {
	simulsysv1.UnimplementedHostServiceServer
	f *FakeHostService
}

// GRPCServer returns a simulsysv1.HostServiceServer backed by this FakeHostService.
func (f *FakeHostService) GRPCServer() simulsysv1.HostServiceServer {
	return &fakeHostGRPCServer{f: f}
}

func (s *fakeHostGRPCServer) RunProcess(ctx context.Context, req *simulsysv1.RunProcessRequest) (*simulsysv1.RunProcessResponse, error) {
	return s.f.runProcessInternal(ctx, req)
}

func (s *fakeHostGRPCServer) RunProcessGroup(ctx context.Context, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
	return s.f.runProcessGroupInternal(ctx, req)
}

func (s *fakeHostGRPCServer) StageFile(ctx context.Context, req *simulsysv1.StageFileRequest) (*simulsysv1.StageFileResponse, error) {
	return s.f.stageFileInternal(ctx, req)
}

func (s *fakeHostGRPCServer) ReportProgress(ctx context.Context, req *simulsysv1.ReportProgressRequest) (*simulsysv1.ReportProgressResponse, error) {
	return s.f.reportProgressInternal(ctx, req)
}

func (s *fakeHostGRPCServer) ExportArtifact(ctx context.Context, req *simulsysv1.ExportArtifactRequest) (*simulsysv1.ExportArtifactResponse, error) {
	return s.f.exportArtifactInternal(ctx, req)
}

// --- Internal implementations ---

func (f *FakeHostService) acquireExecSlot(taskToken string) error {
	if taskToken == "" {
		return status.Error(codes.InvalidArgument, "task_token is required")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.activeExecByTask[taskToken] > 0 {
		f.concurrencyViolations++
		return status.Errorf(codes.FailedPrecondition, "concurrent RunProcess/RunProcessGroup on task_token %q violates single-concurrency-source invariant", taskToken)
	}
	f.activeExecByTask[taskToken] = 1
	return nil
}

func (f *FakeHostService) releaseExecSlot(taskToken string) {
	f.mu.Lock()
	if f.activeExecByTask[taskToken] > 0 {
		f.activeExecByTask[taskToken]--
		if f.activeExecByTask[taskToken] == 0 {
			delete(f.activeExecByTask, taskToken)
		}
	}
	f.mu.Unlock()
}

func (f *FakeHostService) validateSpecHandlesLocked(taskToken string, spec *simulsysv1.ProcessSpec) error {
	if spec == nil {
		return nil
	}
	checkHandle := func(h string) error {
		if h == "" {
			return status.Error(codes.InvalidArgument, "empty file_handle")
		}
		rec, ok := f.handles[h]
		if !ok {
			if _, wasReleased := f.releasedHandles[h]; wasReleased {
				return status.Errorf(codes.NotFound, "file_handle %q was already released", h)
			}
			return status.Errorf(codes.NotFound, "unknown file_handle %q", h)
		}
		if rec.taskToken != taskToken {
			return status.Errorf(codes.PermissionDenied, "file_handle %q does not belong to task_token %q", h, taskToken)
		}
		return nil
	}
	for _, h := range spec.GetFileHandles() {
		if err := checkHandle(h); err != nil {
			return err
		}
	}
	for _, src := range spec.GetCopyIn() {
		if fh := src.GetFileHandle(); fh != "" {
			if err := checkHandle(fh); err != nil {
				return err
			}
		}
	}
	return nil
}

func (f *FakeHostService) runProcessInternal(ctx context.Context, req *simulsysv1.RunProcessRequest) (*simulsysv1.RunProcessResponse, error) {
	if req == nil || req.GetProcess() == nil {
		return nil, status.Error(codes.InvalidArgument, "process spec is required")
	}
	taskToken := req.GetTaskToken()
	if err := f.acquireExecSlot(taskToken); err != nil {
		return nil, err
	}
	defer f.releaseExecSlot(taskToken)

	f.mu.Lock()
	if err := f.validateSpecHandlesLocked(taskToken, req.GetProcess()); err != nil {
		f.mu.Unlock()
		return nil, err
	}
	f.processCalls = append(f.processCalls, proto.Clone(req).(*simulsysv1.RunProcessRequest))
	stub := f.OnRunProcess
	f.mu.Unlock()

	var (
		res *simulsysv1.ProcessResult
		err error
	)
	if stub != nil {
		res, err = stub(ctx, taskToken, proto.Clone(req.GetProcess()).(*simulsysv1.ProcessSpec))
		if err != nil {
			return nil, err
		}
	}
	if res == nil {
		res = &simulsysv1.ProcessResult{
			Name:   req.GetProcess().GetName(),
			Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
		}
	} else {
		res = proto.Clone(res).(*simulsysv1.ProcessResult)
	}

	// Register copy_out_cached handles if requested and not already populated by stub.
	if cached := req.GetProcess().GetCopyOutCached(); len(cached) > 0 {
		if res.CachedFileHandles == nil {
			res.CachedFileHandles = make(map[string]string, len(cached))
		}
		f.mu.Lock()
		for _, name := range cached {
			handle := res.CachedFileHandles[name]
			if handle == "" {
				handle = fmt.Sprintf("fh-cached-%d", f.seq.Add(1))
				res.CachedFileHandles[name] = handle
			}
			if _, exists := f.handles[handle]; !exists {
				f.handles[handle] = &fakeHandle{
					taskToken:  taskToken,
					sourcePath: name,
					content:    []byte("cached:" + name),
				}
			}
		}
		f.mu.Unlock()
	}

	return &simulsysv1.RunProcessResponse{Result: res}, nil
}

func (f *FakeHostService) runProcessGroupInternal(ctx context.Context, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
	if req == nil || len(req.GetProcesses()) < 2 {
		return nil, status.Error(codes.InvalidArgument, "RunProcessGroup requires at least 2 processes")
	}
	taskToken := req.GetTaskToken()
	if err := f.acquireExecSlot(taskToken); err != nil {
		return nil, err
	}
	defer f.releaseExecSlot(taskToken)

	f.mu.Lock()
	for _, proc := range req.GetProcesses() {
		if err := f.validateSpecHandlesLocked(taskToken, proc); err != nil {
			f.mu.Unlock()
			return nil, err
		}
	}
	f.processGroupCalls = append(f.processGroupCalls, proto.Clone(req).(*simulsysv1.RunProcessGroupRequest))
	stub := f.OnRunProcessGroup
	f.mu.Unlock()

	if stub != nil {
		return stub(ctx, taskToken, proto.Clone(req).(*simulsysv1.RunProcessGroupRequest))
	}

	results := make([]*simulsysv1.ProcessResult, 0, len(req.GetProcesses()))
	for i, p := range req.GetProcesses() {
		results = append(results, &simulsysv1.ProcessResult{
			Name:      p.GetName(),
			Status:    simulsysv1.ProcessStatus_PROCESS_STATUS_OK,
			ExitOrder: int32(i + 1),
		})
	}
	return &simulsysv1.RunProcessGroupResponse{Results: results}, nil
}

func (f *FakeHostService) stageFileInternal(_ context.Context, req *simulsysv1.StageFileRequest) (*simulsysv1.StageFileResponse, error) {
	if req == nil || req.GetTaskToken() == "" || req.GetSourcePath() == "" {
		return nil, status.Error(codes.InvalidArgument, "task_token and source_path are required")
	}
	var content []byte
	if data, err := os.ReadFile(req.GetSourcePath()); err == nil {
		content = data
	} else if !os.IsNotExist(err) {
		return nil, status.Errorf(codes.Internal, "read stage file: %v", err)
	}
	handle := fmt.Sprintf("fh-%d", f.seq.Add(1))
	f.mu.Lock()
	f.handles[handle] = &fakeHandle{
		taskToken:  req.GetTaskToken(),
		sourcePath: req.GetSourcePath(),
		content:    content,
	}
	f.mu.Unlock()
	return &simulsysv1.StageFileResponse{FileHandle: handle}, nil
}

func (f *FakeHostService) reportProgressInternal(_ context.Context, req *simulsysv1.ReportProgressRequest) (*simulsysv1.ReportProgressResponse, error) {
	if req == nil || req.GetTaskToken() == "" {
		return nil, status.Error(codes.InvalidArgument, "task_token is required")
	}
	f.mu.Lock()
	f.progressByTask[req.GetTaskToken()] = append(f.progressByTask[req.GetTaskToken()], proto.Clone(req).(*simulsysv1.ReportProgressRequest))
	f.mu.Unlock()
	return &simulsysv1.ReportProgressResponse{}, nil
}

func (f *FakeHostService) exportArtifactInternal(_ context.Context, req *simulsysv1.ExportArtifactRequest) (*simulsysv1.ExportArtifactResponse, error) {
	if req == nil || req.GetTaskToken() == "" || req.GetName() == "" {
		return nil, status.Error(codes.InvalidArgument, "task_token and name are required")
	}
	var content []byte
	if fh := req.GetFileHandle(); fh != "" {
		f.mu.Lock()
		rec, ok := f.handles[fh]
		if !ok {
			f.mu.Unlock()
			return nil, status.Errorf(codes.NotFound, "unknown file_handle %q", fh)
		}
		if rec.taskToken != req.GetTaskToken() {
			f.mu.Unlock()
			return nil, status.Errorf(codes.PermissionDenied, "file_handle %q does not belong to task_token %q", fh, req.GetTaskToken())
		}
		content = append([]byte(nil), rec.content...)
		f.mu.Unlock()
	} else if req.GetSourcePath() != "" {
		info, err := os.Stat(req.GetSourcePath())
		if err != nil {
			return nil, status.Errorf(codes.NotFound, "stat artifact source_path %q: %v", req.GetSourcePath(), err)
		}
		if info.IsDir() {
			content = []byte("dir:" + req.GetSourcePath())
		} else {
			data, err := os.ReadFile(req.GetSourcePath())
			if err != nil {
				return nil, status.Errorf(codes.Internal, "read artifact source_path %q: %v", req.GetSourcePath(), err)
			}
			content = data
		}
	} else {
		return nil, status.Error(codes.InvalidArgument, "either source_path or file_handle is required")
	}

	sum := sha256.Sum256(content)
	ref := &simulsysv1.ArtifactRef{
		ArtifactId: fmt.Sprintf("art-%d", f.seq.Add(1)),
		Name:       req.GetName(),
		Sha256:     hex.EncodeToString(sum[:]),
		SizeBytes:  int64(len(content)),
		Kind:       req.GetKind(),
		Purpose:    req.GetPurpose(),
		Visibility: req.GetVisibility(),
		MediaType:  req.GetMediaType(),
		Label:      req.GetLabel(),
	}

	f.mu.Lock()
	f.artifactsByTask[req.GetTaskToken()] = append(f.artifactsByTask[req.GetTaskToken()], CapturedArtifact{
		TaskToken: req.GetTaskToken(),
		Ref:       proto.Clone(ref).(*simulsysv1.ArtifactRef),
		Content:   content,
		Request:   proto.Clone(req).(*simulsysv1.ExportArtifactRequest),
	})
	f.mu.Unlock()

	return &simulsysv1.ExportArtifactResponse{Artifact: ref}, nil
}

// --- Inspection & Lifecycle Helpers ---

// ReleaseTask releases all active FileHandles owned by taskToken (mirroring Judge Node lease cleanup).
func (f *FakeHostService) ReleaseTask(taskToken string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for h, rec := range f.handles {
		if rec.taskToken == taskToken {
			delete(f.handles, h)
			f.releasedHandles[h] = taskToken
		}
	}
}

// ActiveFileHandles returns sorted active file handles currently retained for taskToken.
func (f *FakeHostService) ActiveFileHandles(taskToken string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for h, rec := range f.handles {
		if rec.taskToken == taskToken {
			out = append(out, h)
		}
	}
	sort.Strings(out)
	return out
}

// ConcurrencyViolations returns how many times a plugin attempted concurrent RunProcess/RunProcessGroup
// calls under the same task_token.
func (f *FakeHostService) ConcurrencyViolations() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.concurrencyViolations
}

// ProgressReports returns all progress reports recorded for taskToken.
func (f *FakeHostService) ProgressReports(taskToken string) []*simulsysv1.ReportProgressRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := f.progressByTask[taskToken]
	out := make([]*simulsysv1.ReportProgressRequest, len(src))
	for i, r := range src {
		out[i] = proto.Clone(r).(*simulsysv1.ReportProgressRequest)
	}
	return out
}

// ExportedArtifacts returns all captured artifacts exported under taskToken.
func (f *FakeHostService) ExportedArtifacts(taskToken string) []CapturedArtifact {
	f.mu.Lock()
	defer f.mu.Unlock()
	src := f.artifactsByTask[taskToken]
	out := make([]CapturedArtifact, len(src))
	copy(out, src)
	return out
}

// ProcessCalls returns a copy of all RunProcess requests seen by FakeHostService.
func (f *FakeHostService) ProcessCalls() []*simulsysv1.RunProcessRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*simulsysv1.RunProcessRequest, len(f.processCalls))
	for i, r := range f.processCalls {
		out[i] = proto.Clone(r).(*simulsysv1.RunProcessRequest)
	}
	return out
}

// ProcessGroupCalls returns a copy of all RunProcessGroup requests seen by FakeHostService.
func (f *FakeHostService) ProcessGroupCalls() []*simulsysv1.RunProcessGroupRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*simulsysv1.RunProcessGroupRequest, len(f.processGroupCalls))
	for i, r := range f.processGroupCalls {
		out[i] = proto.Clone(r).(*simulsysv1.RunProcessGroupRequest)
	}
	return out
}
