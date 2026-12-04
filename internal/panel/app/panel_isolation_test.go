package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/shared/uuidv7"
	"simulsys/internal/testkit"
)

// stubNodeAuthenticator simulates Ticket 04's Node Credential verification seam.
type stubNodeAuthenticator struct {
	validToken string
	nodeID     uuid.UUID
	nodeName   string
}

func (s *stubNodeAuthenticator) AuthenticateNode(_ context.Context, rawCredential string) (*auth.Principal, error) {
	if rawCredential != s.validToken {
		return nil, errors.New("invalid node credential")
	}
	return &auth.Principal{
		Type:     auth.PrincipalNode,
		NodeID:   s.nodeID,
		NodeName: s.nodeName,
	}, nil
}

type nodeProbeService interface {
	Ping(context.Context, *emptypb.Empty) (*emptypb.Empty, error)
	StreamPing(grpc.ServerStream) error
}

type nodeProbeServer struct {
	lastUnaryPrincipal  *auth.Principal
	lastStreamPrincipal *auth.Principal
}

func (s *nodeProbeServer) Ping(ctx context.Context, _ *emptypb.Empty) (*emptypb.Empty, error) {
	p, ok := auth.PrincipalFromContext(ctx)
	if !ok || p.Type != auth.PrincipalNode {
		return nil, status.Error(codes.PermissionDenied, "missing NodePrincipal")
	}
	s.lastUnaryPrincipal = p
	return &emptypb.Empty{}, nil
}

func (s *nodeProbeServer) StreamPing(ss grpc.ServerStream) error {
	p, ok := auth.PrincipalFromContext(ss.Context())
	if !ok || p.Type != auth.PrincipalNode {
		return status.Error(codes.PermissionDenied, "missing NodePrincipal")
	}
	s.lastStreamPrincipal = p
	return ss.SendMsg(&emptypb.Empty{})
}

func registerNodeProbeService(gs *grpc.Server, srv nodeProbeService) {
	gs.RegisterService(&grpc.ServiceDesc{
		ServiceName: "simulsys.test.NodeProbeService",
		HandlerType: (*nodeProbeService)(nil),
		Methods: []grpc.MethodDesc{
			{
				MethodName: "Ping",
				Handler: func(srv any, ctx context.Context, dec func(any) error, interceptor grpc.UnaryServerInterceptor) (any, error) {
					in := new(emptypb.Empty)
					if err := dec(in); err != nil {
						return nil, err
					}
					if interceptor == nil {
						return srv.(nodeProbeService).Ping(ctx, in)
					}
					info := &grpc.UnaryServerInfo{
						Server:     srv,
						FullMethod: "/simulsys.test.NodeProbeService/Ping",
					}
					handler := func(ctx context.Context, req any) (any, error) {
						return srv.(nodeProbeService).Ping(ctx, req.(*emptypb.Empty))
					}
					return interceptor(ctx, in, info, handler)
				},
			},
		},
		Streams: []grpc.StreamDesc{
			{
				StreamName:    "StreamPing",
				ServerStreams: true,
				ClientStreams: true,
				Handler: func(srv any, stream grpc.ServerStream) error {
					return srv.(nodeProbeService).StreamPing(stream)
				},
			},
		},
		Metadata: "node_probe_test.proto",
	}, srv)
}

func TestPanel_ThreePrincipalHardIsolation_HTTPAndGRPCControlPlane(t *testing.T) {
	nodeID := uuidv7.New()
	validNodeCred := "sim_node_valid_machine_credential_001"
	probeSrv := &nodeProbeServer{}

	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(
		app.WithNodeAuthenticator(&stubNodeAuthenticator{
			validToken: validNodeCred,
			nodeID:     nodeID,
			nodeName:   "local-node-1",
		}),
		app.WithGRPCRegistrar(func(s *grpc.Server) {
			registerNodeProbeService(s, probeSrv)
		}),
	))

	// Obtain real HumanSession cookie and real PersonalAPIToken for Admin.
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	patResp := admin.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name":               "admin-pat",
		"scopes":             []string{rbac.ScopeAdmin},
		"expires_in_seconds": 3600,
	})
	var patBody struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(patResp.Body).Decode(&patBody)
	patResp.Body.Close()
	if patResp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin PAT failed: %d", patResp.StatusCode)
	}

	// === Part A: HTTP Business & Admin APIs MUST reject NodePrincipal credentials ===
	for _, path := range []string{"/api/v1/auth/me", "/api/v1/admin/users"} {
		// 1. Node Credential in Authorization header.
		r1 := h.RawRequest(t, http.MethodGet, path, nil, map[string]string{
			"Authorization": "Bearer " + validNodeCred,
		}, nil)
		var env1 httpapi.ErrorEnvelope
		_ = json.NewDecoder(r1.Body).Decode(&env1)
		r1.Body.Close()
		if r1.StatusCode != http.StatusUnauthorized || env1.Error.Code != httpapi.CodePrincipalIsolation {
			t.Fatalf("HTTP %s with Node Bearer: expected 401 PRINCIPAL_ISOLATION_VIOLATION, got status=%d env=%+v", path, r1.StatusCode, env1)
		}

		// 2. Node Credential in Authorization header EVEN alongside a valid HumanSession cookie.
		r2 := h.RawRequest(t, http.MethodGet, path, nil, map[string]string{
			"Authorization": "Bearer " + validNodeCred,
		}, []*http.Cookie{admin.SessionCookie})
		var env2 httpapi.ErrorEnvelope
		_ = json.NewDecoder(r2.Body).Decode(&env2)
		r2.Body.Close()
		if r2.StatusCode != http.StatusUnauthorized || env2.Error.Code != httpapi.CodePrincipalIsolation {
			t.Fatalf("HTTP %s with Node Bearer + valid Cookie: expected 401 PRINCIPAL_ISOLATION_VIOLATION, got status=%d env=%+v", path, r2.StatusCode, env2)
		}

		// 3. Node Credential smuggled into simulsys_session Cookie.
		r3 := h.RawRequest(t, http.MethodGet, path, nil, nil, []*http.Cookie{
			{Name: httpapi.SessionCookieName, Value: validNodeCred},
		})
		var env3 httpapi.ErrorEnvelope
		_ = json.NewDecoder(r3.Body).Decode(&env3)
		r3.Body.Close()
		if r3.StatusCode != http.StatusUnauthorized || env3.Error.Code != httpapi.CodePrincipalIsolation {
			t.Fatalf("HTTP %s with Node Credential in Cookie: expected 401 PRINCIPAL_ISOLATION_VIOLATION, got status=%d env=%+v", path, r3.StatusCode, env3)
		}

		// 4. PAT smuggled into simulsys_session Cookie.
		r4 := h.RawRequest(t, http.MethodGet, path, nil, nil, []*http.Cookie{
			{Name: httpapi.SessionCookieName, Value: patBody.Token},
		})
		var env4 httpapi.ErrorEnvelope
		_ = json.NewDecoder(r4.Body).Decode(&env4)
		r4.Body.Close()
		if r4.StatusCode != http.StatusUnauthorized || env4.Error.Code != httpapi.CodePrincipalIsolation {
			t.Fatalf("HTTP %s with PAT in Cookie: expected 401 PRINCIPAL_ISOLATION_VIOLATION, got status=%d env=%+v", path, r4.StatusCode, env4)
		}
	}

	// === Part B: Node Control Plane gRPC (:2078) MUST reject HumanSession and PAT credentials ===
	conn, err := grpc.NewClient(h.ControlAddr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial panel control plane gRPC: %v", err)
	}
	defer conn.Close()

	invokeUnary := func(ctx context.Context) error {
		out := new(emptypb.Empty)
		return conn.Invoke(ctx, "/simulsys.test.NodeProbeService/Ping", &emptypb.Empty{}, out)
	}
	invokeStream := func(ctx context.Context) error {
		st, err := conn.NewStream(ctx, &grpc.StreamDesc{ServerStreams: true, ClientStreams: true}, "/simulsys.test.NodeProbeService/StreamPing")
		if err != nil {
			return err
		}
		out := new(emptypb.Empty)
		return st.RecvMsg(out)
	}

	// 1. Missing credentials -> codes.Unauthenticated.
	if err := invokeUnary(context.Background()); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unary without credentials: expected Unauthenticated, got %v", err)
	}

	// 2. PersonalAPIToken on gRPC Control Plane -> codes.PermissionDenied (PRINCIPAL_ISOLATION_VIOLATION).
	patCtx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
		"authorization", "Bearer "+patBody.Token,
	))
	if err := invokeUnary(patCtx); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "PRINCIPAL_ISOLATION_VIOLATION") {
		t.Fatalf("unary with PAT: expected PermissionDenied PRINCIPAL_ISOLATION_VIOLATION, got %v", err)
	}
	if err := invokeStream(patCtx); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "PRINCIPAL_ISOLATION_VIOLATION") {
		t.Fatalf("stream with PAT: expected PermissionDenied PRINCIPAL_ISOLATION_VIOLATION, got %v", err)
	}

	// 3. HumanSession Cookie metadata on gRPC Control Plane -> codes.PermissionDenied (PRINCIPAL_ISOLATION_VIOLATION).
	cookieCtx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
		"cookie", httpapi.SessionCookieName+"="+admin.SessionCookie.Value,
	))
	if err := invokeUnary(cookieCtx); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "PRINCIPAL_ISOLATION_VIOLATION") {
		t.Fatalf("unary with HumanSession cookie: expected PermissionDenied PRINCIPAL_ISOLATION_VIOLATION, got %v", err)
	}
	if err := invokeStream(cookieCtx); status.Code(err) != codes.PermissionDenied || !strings.Contains(err.Error(), "PRINCIPAL_ISOLATION_VIOLATION") {
		t.Fatalf("stream with HumanSession cookie: expected PermissionDenied PRINCIPAL_ISOLATION_VIOLATION, got %v", err)
	}

	// 4. Raw HumanSession token in Authorization Bearer -> codes.PermissionDenied.
	sessBearerCtx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
		"authorization", "Bearer "+admin.SessionCookie.Value,
	))
	if err := invokeUnary(sessBearerCtx); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("unary with raw session bearer: expected PermissionDenied, got %v", err)
	}

	// 5. Valid Node Credential passes both Unary and Stream RPCs with PrincipalNode attached.
	nodeCtx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
		"authorization", "Bearer "+validNodeCred,
	))
	if err := invokeUnary(nodeCtx); err != nil {
		t.Fatalf("unary with valid Node Credential failed: %v", err)
	}
	if probeSrv.lastUnaryPrincipal == nil || probeSrv.lastUnaryPrincipal.NodeID != nodeID || probeSrv.lastUnaryPrincipal.Type != auth.PrincipalNode {
		t.Fatalf("unexpected unary NodePrincipal: %+v", probeSrv.lastUnaryPrincipal)
	}

	if err := invokeStream(nodeCtx); err != nil {
		t.Fatalf("stream with valid Node Credential failed: %v", err)
	}
	if probeSrv.lastStreamPrincipal == nil || probeSrv.lastStreamPrincipal.NodeID != nodeID || probeSrv.lastStreamPrincipal.Type != auth.PrincipalNode {
		t.Fatalf("unexpected stream NodePrincipal: %+v", probeSrv.lastStreamPrincipal)
	}
}
