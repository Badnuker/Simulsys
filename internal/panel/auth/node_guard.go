package auth

import (
	"context"
	"strings"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// ValidateNodeContext enforces ADR-0007 three-principal hard isolation on the NodeControlService gRPC plane.
// HumanSession cookies and PersonalAPIToken (sim_pat_*) credentials are unconditionally rejected with
// codes.PermissionDenied. Only valid sim_node_* Node Credentials accepted by nodeAuth succeed.
func ValidateNodeContext(ctx context.Context, nodeAuth NodeAuthenticator) (*Principal, error) {
	md, ok := metadata.FromIncomingContext(ctx)
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "missing authentication metadata")
	}

	if err := rejectHumanCredentialsInGRPCMetadata(md); err != nil {
		return nil, err
	}

	authVals := md.Get("authorization")
	if len(authVals) == 0 || strings.TrimSpace(authVals[0]) == "" {
		return nil, status.Error(codes.Unauthenticated, "missing node credential")
	}

	rawToken, ok := parseGRPCBearer(authVals[0])
	if !ok {
		return nil, status.Error(codes.Unauthenticated, "invalid authorization metadata format")
	}

	if strings.HasPrefix(rawToken, PATPrefix) {
		return nil, status.Error(codes.PermissionDenied, "PRINCIPAL_ISOLATION_VIOLATION: PersonalAPIToken is not permitted on node control plane")
	}
	if !strings.HasPrefix(rawToken, NodeCredentialPrefix) {
		return nil, status.Error(codes.PermissionDenied, "PRINCIPAL_ISOLATION_VIOLATION: non-node credential is not permitted on node control plane")
	}

	if nodeAuth == nil {
		return nil, status.Error(codes.Unauthenticated, "node authenticator is not configured")
	}

	p, err := nodeAuth.AuthenticateNode(ctx, rawToken)
	if err != nil {
		return nil, status.Error(codes.Unauthenticated, "invalid or revoked node credential")
	}
	if p == nil || p.Type != PrincipalNode {
		return nil, status.Error(codes.PermissionDenied, "PRINCIPAL_ISOLATION_VIOLATION: expected NodePrincipal")
	}
	return p, nil
}

// rejectHumanCredentialsInGRPCMetadata rejects any HumanSession cookie or PAT metadata even on
// unauthenticated bootstrap methods such as Enroll.
func rejectHumanCredentialsInGRPCMetadata(md metadata.MD) error {
	for _, cookieVal := range md.Get("cookie") {
		if strings.Contains(cookieVal, "simulsys_session=") {
			return status.Error(codes.PermissionDenied, "PRINCIPAL_ISOLATION_VIOLATION: HumanSession cookie is not permitted on node control plane")
		}
	}
	for _, sessVal := range md.Get("simulsys_session") {
		if strings.TrimSpace(sessVal) != "" {
			return status.Error(codes.PermissionDenied, "PRINCIPAL_ISOLATION_VIOLATION: HumanSession credential is not permitted on node control plane")
		}
	}
	for _, authVal := range md.Get("authorization") {
		if rawToken, ok := parseGRPCBearer(authVal); ok && strings.HasPrefix(rawToken, PATPrefix) {
			return status.Error(codes.PermissionDenied, "PRINCIPAL_ISOLATION_VIOLATION: PersonalAPIToken is not permitted on node control plane")
		}
	}
	return nil
}

func parseGRPCBearer(header string) (string, bool) {
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

// NodeGRPCUnaryInterceptor enforces NodePrincipal authentication & human-credential rejection on Panel's gRPC server.
func NodeGRPCUnaryInterceptor(getNodeAuth func() NodeAuthenticator, skipAuthMethods ...string) grpc.UnaryServerInterceptor {
	skip := make(map[string]struct{}, len(skipAuthMethods))
	for _, m := range skipAuthMethods {
		skip[m] = struct{}{}
	}
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if _, isSkipped := skip[info.FullMethod]; isSkipped {
			if md, ok := metadata.FromIncomingContext(ctx); ok {
				if err := rejectHumanCredentialsInGRPCMetadata(md); err != nil {
					return nil, err
				}
			}
			return handler(ctx, req)
		}
		var na NodeAuthenticator
		if getNodeAuth != nil {
			na = getNodeAuth()
		}
		p, err := ValidateNodeContext(ctx, na)
		if err != nil {
			return nil, err
		}
		return handler(ContextWithPrincipal(ctx, p), req)
	}
}

type authenticatedServerStream struct {
	grpc.ServerStream
	ctx context.Context
}

func (s *authenticatedServerStream) Context() context.Context {
	return s.ctx
}

// NodeGRPCStreamInterceptor enforces NodePrincipal authentication & human-credential rejection on streaming gRPC RPCs.
func NodeGRPCStreamInterceptor(getNodeAuth func() NodeAuthenticator, skipAuthMethods ...string) grpc.StreamServerInterceptor {
	skip := make(map[string]struct{}, len(skipAuthMethods))
	for _, m := range skipAuthMethods {
		skip[m] = struct{}{}
	}
	return func(srv any, ss grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		ctx := ss.Context()
		if _, isSkipped := skip[info.FullMethod]; isSkipped {
			if md, ok := metadata.FromIncomingContext(ctx); ok {
				if err := rejectHumanCredentialsInGRPCMetadata(md); err != nil {
					return err
				}
			}
			return handler(srv, ss)
		}
		var na NodeAuthenticator
		if getNodeAuth != nil {
			na = getNodeAuth()
		}
		p, err := ValidateNodeContext(ctx, na)
		if err != nil {
			return err
		}
		return handler(srv, &authenticatedServerStream{
			ServerStream: ss,
			ctx:          ContextWithPrincipal(ctx, p),
		})
	}
}
