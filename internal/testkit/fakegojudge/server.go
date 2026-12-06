package fakegojudge

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/criyle/go-judge/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

// ExecHandler customizes how the fake go-judge sidecar handles an Executor.Exec RPC.
type ExecHandler func(ctx context.Context, req *pb.Request, fs *FileStore) (*pb.Response, error)

// StoredFile holds an in-memory file registered in the fake go-judge file store.
type StoredFile struct {
	Name    string
	Content []byte
}

// FileStore is a thread-safe in-memory simulation of go-judge's FileStore with delete tracking.
type FileStore struct {
	mu      sync.RWMutex
	seq     int64
	files   map[string]StoredFile
	deleted []string
}

// NewFileStore creates an empty FileStore.
func NewFileStore() *FileStore {
	return &FileStore{
		files: make(map[string]StoredFile),
	}
}

// Add inserts content into the file store and returns its generated file ID.
func (fs *FileStore) Add(name string, content []byte) string {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	fs.seq++
	id := fmt.Sprintf("gjf-%06d", fs.seq)
	fs.files[id] = StoredFile{
		Name:    name,
		Content: append([]byte(nil), content...),
	}
	return id
}

// Get retrieves a stored file by ID.
func (fs *FileStore) Get(id string) (string, []byte, bool) {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	f, ok := fs.files[id]
	if !ok {
		return "", nil, false
	}
	return f.Name, append([]byte(nil), f.Content...), true
}

// Delete removes a file ID and records it in DeletedIDs.
func (fs *FileStore) Delete(id string) bool {
	fs.mu.Lock()
	defer fs.mu.Unlock()
	if _, ok := fs.files[id]; !ok {
		return false
	}
	delete(fs.files, id)
	fs.deleted = append(fs.deleted, id)
	return true
}

// List returns a snapshot map of live fileID -> fileName.
func (fs *FileStore) List() map[string]string {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	out := make(map[string]string, len(fs.files))
	for id, f := range fs.files {
		out[id] = f.Name
	}
	return out
}

// LiveCount returns the number of currently stored files.
func (fs *FileStore) LiveCount() int {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return len(fs.files)
}

// DeletedIDs returns a copy of all deleted file IDs in deletion order.
func (fs *FileStore) DeletedIDs() []string {
	fs.mu.RLock()
	defer fs.mu.RUnlock()
	return slices.Clone(fs.deleted)
}

// Server is an in-process gRPC server implementing the real criyle/go-judge pb.Executor protocol.
// Designed for cross-platform reuse across Tickets 05, 06, 07, and 08.
type Server struct {
	pb.UnimplementedExecutorServer

	grpcServer *grpc.Server
	lis        net.Listener
	addr       string
	rawAddr    string
	udsPath    string

	fs      *FileStore
	healthy atomic.Bool

	mu          sync.Mutex
	execHandler ExecHandler
	requests    []*pb.Request
	pingCount   atomic.Int64
}

// Start launches an in-process fake go-judge gRPC server on listenAddr.
// Pass "" or "tcp://127.0.0.1:0" for an ephemeral loopback TCP listener,
// or "unix:///path/to/sock" for a Unix domain socket listener.
func Start(listenAddr string) (*Server, error) {
	network := "tcp"
	raw := "127.0.0.1:0"
	var udsPath string

	trimmed := strings.TrimSpace(listenAddr)
	switch {
	case trimmed == "":
	case strings.HasPrefix(trimmed, "unix://"):
		network = "unix"
		udsPath = strings.TrimPrefix(trimmed, "unix://")
		raw = udsPath
		if err := os.MkdirAll(filepath.Dir(udsPath), 0o700); err != nil {
			return nil, fmt.Errorf("create fake go-judge uds dir: %w", err)
		}
		_ = os.Remove(udsPath)
	case strings.HasPrefix(trimmed, "tcp://"):
		raw = strings.TrimPrefix(trimmed, "tcp://")
	default:
		raw = trimmed
	}

	lis, err := net.Listen(network, raw)
	if err != nil {
		return nil, fmt.Errorf("listen fake go-judge (%s %s): %w", network, raw, err)
	}

	srv := &Server{
		grpcServer: grpc.NewServer(
			grpc.MaxRecvMsgSize(64*1024*1024),
			grpc.MaxSendMsgSize(64*1024*1024),
		),
		lis:     lis,
		rawAddr: lis.Addr().String(),
		udsPath: udsPath,
		fs:      NewFileStore(),
	}
	if network == "unix" {
		srv.addr = "unix://" + udsPath
	} else {
		srv.addr = "tcp://" + lis.Addr().String()
	}
	srv.healthy.Store(true)

	pb.RegisterExecutorServer(srv.grpcServer, srv)
	go func() {
		_ = srv.grpcServer.Serve(lis)
	}()
	return srv, nil
}

// Addr returns the dialable address with scheme ("tcp://127.0.0.1:<port>" or "unix://<path>").
func (s *Server) Addr() string {
	return s.addr
}

// RawAddr returns the raw listener address without scheme.
func (s *Server) RawAddr() string {
	return s.rawAddr
}

// FileStore returns the in-memory file store for test inspection.
func (s *Server) FileStore() *FileStore {
	return s.fs
}

// SetHealthy toggles simulated sidecar availability.
func (s *Server) SetHealthy(healthy bool) {
	s.healthy.Store(healthy)
}

// IsHealthy reports the simulated sidecar availability.
func (s *Server) IsHealthy() bool {
	return s.healthy.Load()
}

// PingCount returns the number of FileList health probes received.
func (s *Server) PingCount() int64 {
	return s.pingCount.Load()
}

// SetExecHandler installs a custom handler for Executor.Exec calls.
func (s *Server) SetExecHandler(fn ExecHandler) {
	s.mu.Lock()
	s.execHandler = fn
	s.mu.Unlock()
}

// Requests returns cloned copies of all Exec requests received so far.
func (s *Server) Requests() []*pb.Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*pb.Request, len(s.requests))
	for i, r := range s.requests {
		out[i] = proto.Clone(r).(*pb.Request)
	}
	return out
}

// ResetRequests clears recorded Exec requests.
func (s *Server) ResetRequests() {
	s.mu.Lock()
	s.requests = nil
	s.mu.Unlock()
}

// Close shuts down the fake gRPC server and cleans up any UDS socket file.
func (s *Server) Close() error {
	if s == nil {
		return nil
	}
	s.grpcServer.Stop()
	if s.udsPath != "" {
		_ = os.Remove(s.udsPath)
	}
	return nil
}

func (s *Server) Exec(ctx context.Context, req *pb.Request) (*pb.Response, error) {
	if !s.healthy.Load() {
		return nil, status.Error(codes.Unavailable, "go-judge sidecar unavailable")
	}

	s.mu.Lock()
	s.requests = append(s.requests, proto.Clone(req).(*pb.Request))
	handler := s.execHandler
	s.mu.Unlock()

	if handler != nil {
		return handler(ctx, req, s.fs)
	}
	return s.defaultExec(ctx, req)
}

func (s *Server) FileList(ctx context.Context, _ *emptypb.Empty) (*pb.FileListType, error) {
	s.pingCount.Add(1)
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if !s.healthy.Load() {
		return nil, status.Error(codes.Unavailable, "go-judge sidecar unavailable")
	}
	return pb.FileListType_builder{
		FileIDs: s.fs.List(),
	}.Build(), nil
}

func (s *Server) FileAdd(ctx context.Context, fc *pb.FileContent) (*pb.FileID, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if !s.healthy.Load() {
		return nil, status.Error(codes.Unavailable, "go-judge sidecar unavailable")
	}
	id := s.fs.Add(fc.GetName(), fc.GetContent())
	return pb.FileID_builder{FileID: id}.Build(), nil
}

func (s *Server) FileGet(ctx context.Context, fid *pb.FileID) (*pb.FileContent, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if !s.healthy.Load() {
		return nil, status.Error(codes.Unavailable, "go-judge sidecar unavailable")
	}
	name, content, ok := s.fs.Get(fid.GetFileID())
	if !ok {
		return nil, status.Errorf(codes.NotFound, "file not found: %q", fid.GetFileID())
	}
	return pb.FileContent_builder{
		Name:    name,
		Content: content,
	}.Build(), nil
}

func (s *Server) FileDelete(ctx context.Context, fid *pb.FileID) (*emptypb.Empty, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if !s.healthy.Load() {
		return nil, status.Error(codes.Unavailable, "go-judge sidecar unavailable")
	}
	if !s.fs.Delete(fid.GetFileID()) {
		return nil, status.Errorf(codes.NotFound, "file id does not exist: %q", fid.GetFileID())
	}
	return &emptypb.Empty{}, nil
}

func (s *Server) defaultExec(ctx context.Context, req *pb.Request) (*pb.Response, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	cmds := req.GetCmd()
	results := make([]*pb.Response_Result, 0, len(cmds))
	for i, cmd := range cmds {
		// Verify all cached copy_in file IDs exist in FileStore.
		for name, f := range cmd.GetCopyIn() {
			if f.WhichFile() == pb.Request_File_Cached_case {
				fid := f.GetCached().GetFileID()
				if _, _, ok := s.fs.Get(fid); !ok {
					return nil, status.Errorf(codes.NotFound, "copy_in %q references missing cached file %q", name, fid)
				}
			}
		}

		outFiles := make(map[string][]byte)
		// Echo stdin to stdout collector if present.
		var stdinBytes []byte
		if files := cmd.GetFiles(); len(files) > 0 && files[0] != nil && files[0].WhichFile() == pb.Request_File_Memory_case {
			stdinBytes = files[0].GetMemory().GetContent()
		}
		for _, f := range cmd.GetFiles() {
			if f != nil && f.WhichFile() == pb.Request_File_Pipe_case {
				name := f.GetPipe().GetName()
				if name == "stdout" {
					outFiles[name] = append([]byte(nil), stdinBytes...)
				} else {
					outFiles[name] = nil
				}
			}
		}
		for _, co := range cmd.GetCopyOut() {
			outFiles[co.GetName()] = []byte("copied-out:" + co.GetName())
		}
		fileIDs := make(map[string]string)
		for _, coc := range cmd.GetCopyOutCached() {
			fileIDs[coc.GetName()] = s.fs.Add(coc.GetName(), []byte("cached:"+coc.GetName()))
		}

		results = append(results, pb.Response_Result_builder{
			Status:     pb.Response_Result_Accepted,
			ExitStatus: 0,
			Time:       10_000_000, // 10ms in ns
			RunTime:    15_000_000, // 15ms in ns
			Memory:     4 * 1024 * 1024,
			Files:      outFiles,
			FileIDs:    fileIDs,
			ExitOrder:  int32(i + 1),
		}.Build())
	}

	return pb.Response_builder{
		RequestID: req.GetRequestID(),
		Results:   results,
	}.Build(), nil
}
