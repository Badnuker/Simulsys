package pluginsdk

import (
	"context"
	"errors"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

// HostClient is the typed Go SDK interface for Judge Node's HostService callback surface.
// Implemented by both GRPCHostClient (production) and FakeHostService (offline unit tests).
type HostClient interface {
	RunProcess(ctx context.Context, taskToken string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error)
	RunProcessGroup(ctx context.Context, taskToken string, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error)
	StageFile(ctx context.Context, taskToken string, sourcePath string) (string, error)
	ReportProgress(ctx context.Context, taskToken string, completedCases, totalCases int32, logChunk []byte) error
	ExportArtifact(ctx context.Context, taskToken string, req *simulsysv1.ExportArtifactRequest) (*simulsysv1.ArtifactRef, error)
}

// GRPCHostClient wraps simulsysv1.HostServiceClient over a local UDS or loopback gRPC connection.
type GRPCHostClient struct {
	conn   *grpc.ClientConn
	client simulsysv1.HostServiceClient
}

// DialHostService dials Judge Node's HostService endpoint and returns a typed GRPCHostClient.
func DialHostService(addr string, opts ...grpc.DialOption) (*GRPCHostClient, error) {
	conn, err := DialLocalGRPC(addr, opts...)
	if err != nil {
		return nil, err
	}
	return &GRPCHostClient{
		conn:   conn,
		client: simulsysv1.NewHostServiceClient(conn),
	}, nil
}

// Close closes the underlying gRPC connection.
func (c *GRPCHostClient) Close() error {
	if c == nil || c.conn == nil {
		return nil
	}
	return c.conn.Close()
}

// RawClient exposes the generated HostServiceClient for advanced callers.
func (c *GRPCHostClient) RawClient() simulsysv1.HostServiceClient {
	return c.client
}

func (c *GRPCHostClient) RunProcess(ctx context.Context, taskToken string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("pluginsdk: host client is nil")
	}
	resp, err := c.client.RunProcess(ctx, &simulsysv1.RunProcessRequest{
		TaskToken: taskToken,
		Process:   spec,
	})
	if err != nil {
		return nil, err
	}
	return resp.GetResult(), nil
}

func (c *GRPCHostClient) RunProcessGroup(ctx context.Context, taskToken string, req *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("pluginsdk: host client is nil")
	}
	if req == nil {
		return nil, errors.New("pluginsdk: RunProcessGroupRequest is nil")
	}
	cloned := proto.Clone(req).(*simulsysv1.RunProcessGroupRequest)
	cloned.TaskToken = taskToken
	return c.client.RunProcessGroup(ctx, cloned)
}

func (c *GRPCHostClient) StageFile(ctx context.Context, taskToken string, sourcePath string) (string, error) {
	if c == nil || c.client == nil {
		return "", errors.New("pluginsdk: host client is nil")
	}
	resp, err := c.client.StageFile(ctx, &simulsysv1.StageFileRequest{
		TaskToken:  taskToken,
		SourcePath: sourcePath,
	})
	if err != nil {
		return "", err
	}
	return resp.GetFileHandle(), nil
}

func (c *GRPCHostClient) ReportProgress(ctx context.Context, taskToken string, completedCases, totalCases int32, logChunk []byte) error {
	if c == nil || c.client == nil {
		return errors.New("pluginsdk: host client is nil")
	}
	_, err := c.client.ReportProgress(ctx, &simulsysv1.ReportProgressRequest{
		TaskToken:      taskToken,
		CompletedCases: completedCases,
		TotalCases:     totalCases,
		LogChunk:       logChunk,
	})
	return err
}

func (c *GRPCHostClient) ExportArtifact(ctx context.Context, taskToken string, req *simulsysv1.ExportArtifactRequest) (*simulsysv1.ArtifactRef, error) {
	if c == nil || c.client == nil {
		return nil, errors.New("pluginsdk: host client is nil")
	}
	if req == nil {
		return nil, errors.New("pluginsdk: ExportArtifactRequest is nil")
	}
	cloned := proto.Clone(req).(*simulsysv1.ExportArtifactRequest)
	cloned.TaskToken = taskToken
	resp, err := c.client.ExportArtifact(ctx, cloned)
	if err != nil {
		return nil, err
	}
	return resp.GetArtifact(), nil
}
