package broker

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"

	"github.com/criyle/go-judge/pb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

const defaultMaxGRPCMessageBytes = 64 * 1024 * 1024 // 64 MiB

// SidecarClient abstracts the gRPC client talking to an independent criyle/go-judge sidecar (ADR-0004).
type SidecarClient interface {
	Exec(ctx context.Context, req *pb.Request) (*pb.Response, error)
	FileAdd(ctx context.Context, name string, content []byte) (string, error)
	FileGet(ctx context.Context, fileID string) (string, []byte, error)
	FileDelete(ctx context.Context, fileID string) error
	Ping(ctx context.Context) error
	Close() error
}

// GRPCSidecarClient is the production criyle/go-judge gRPC client supporting unix:// (default) and tcp:// targets.
type GRPCSidecarClient struct {
	addr   string
	conn   *grpc.ClientConn
	client pb.ExecutorClient
}

// NewGRPCSidecarClient dials a criyle/go-judge gRPC endpoint.
// Supported address formats:
//   - "unix:///path/to/go-judge.sock" (production default)
//   - "tcp://127.0.0.1:5051"
//   - "127.0.0.1:5051"
func NewGRPCSidecarClient(addr string) (*GRPCSidecarClient, error) {
	trimmed := strings.TrimSpace(addr)
	if trimmed == "" {
		return nil, errors.New("go-judge sidecar address is required")
	}

	dialOpts := []grpc.DialOption{
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithDefaultCallOptions(
			grpc.MaxCallRecvMsgSize(defaultMaxGRPCMessageBytes),
			grpc.MaxCallSendMsgSize(defaultMaxGRPCMessageBytes),
		),
	}

	var target string
	switch {
	case strings.HasPrefix(trimmed, "unix://"):
		sockPath := strings.TrimPrefix(trimmed, "unix://")
		if strings.TrimSpace(sockPath) == "" {
			return nil, errors.New("empty unix socket path for go-judge sidecar")
		}
		target = "passthrough:///unix"
		dialOpts = append(dialOpts, grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sockPath)
		}))
	case strings.HasPrefix(trimmed, "tcp://"):
		raw := strings.TrimSpace(strings.TrimPrefix(trimmed, "tcp://"))
		if raw == "" {
			return nil, errors.New("empty tcp address for go-judge sidecar")
		}
		target = raw
	default:
		target = trimmed
	}

	conn, err := grpc.NewClient(target, dialOpts...)
	if err != nil {
		return nil, fmt.Errorf("dial go-judge sidecar %q: %w", trimmed, err)
	}
	return &GRPCSidecarClient{
		addr:   trimmed,
		conn:   conn,
		client: pb.NewExecutorClient(conn),
	}, nil
}

// Addr returns the configured sidecar address.
func (c *GRPCSidecarClient) Addr() string {
	return c.addr
}

// Exec executes one or more sandboxed commands (and optional pipe mappings) on go-judge.
func (c *GRPCSidecarClient) Exec(ctx context.Context, req *pb.Request) (*pb.Response, error) {
	return c.client.Exec(ctx, req)
}

// FileAdd uploads content to go-judge's file store and returns its remote file ID.
func (c *GRPCSidecarClient) FileAdd(ctx context.Context, name string, content []byte) (string, error) {
	resp, err := c.client.FileAdd(ctx, pb.FileContent_builder{
		Name:    name,
		Content: content,
	}.Build())
	if err != nil {
		return "", err
	}
	return resp.GetFileID(), nil
}

// FileGet fetches a cached file from go-judge's file store.
func (c *GRPCSidecarClient) FileGet(ctx context.Context, fileID string) (string, []byte, error) {
	resp, err := c.client.FileGet(ctx, pb.FileID_builder{
		FileID: fileID,
	}.Build())
	if err != nil {
		return "", nil, err
	}
	return resp.GetName(), resp.GetContent(), nil
}

// FileDelete removes a cached file from go-judge's file store. Missing files are treated as already deleted.
func (c *GRPCSidecarClient) FileDelete(ctx context.Context, fileID string) error {
	if strings.TrimSpace(fileID) == "" {
		return nil
	}
	_, err := c.client.FileDelete(ctx, pb.FileID_builder{
		FileID: fileID,
	}.Build())
	if err != nil && status.Code(err) == codes.NotFound {
		return nil
	}
	return err
}

// Ping checks whether the go-judge sidecar is reachable and responsive using Executor.FileList.
func (c *GRPCSidecarClient) Ping(ctx context.Context) error {
	_, err := c.client.FileList(ctx, &emptypb.Empty{})
	return err
}

// Close closes the underlying gRPC client connection.
func (c *GRPCSidecarClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}
