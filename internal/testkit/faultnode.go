package testkit

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

// FaultNodeConfig configures the programmable FaultInjectingNode speaking real NodeControlService gRPC.
type FaultNodeConfig struct {
	NodeName         string
	Capabilities     []string
	Plugins          []*simulsysv1.PluginInfo
	TotalCapacity    *simulsysv1.PoolCapacity
	AvailableCredits *simulsysv1.PoolCredits
	InflightLeaseIDs []string
	Draining         bool

	// OnValidateProblem handles incoming DispatchValidateProblem.
	// Return (resp, true) to send resp immediately, or (nil, false) to withhold response (for timeout/drop/late-send tests).
	OnValidateProblem func(ctx context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool)
	OnDispatchWork    func(ctx context.Context, req *simulsysv1.DispatchWorkUnit)
	OnCancelWork      func(cancel *simulsysv1.CancelWorkUnit)
	OnWorkUnitAck     func(ack *simulsysv1.WorkUnitAck)
}

// FaultInjectingNode is a reusable protocol-level test Judge Node speaking real NodeControlService gRPC
// (Enroll + Connect) for deterministic FP-1 (Ticket 05) and Scheduler/Fencing (Ticket 07) fault injection.
type FaultInjectingNode struct {
	harness        *PanelHarness
	nodeID         uuid.UUID
	nodeCredential string
	conn           *grpc.ClientConn
	client         simulsysv1.NodeControlServiceClient

	mu                 sync.Mutex
	cfg                FaultNodeConfig
	streamCancel       context.CancelFunc
	sendCh             chan *simulsysv1.NodeToPanelMessage
	welcome            *simulsysv1.PanelWelcome
	validateReqs       []*simulsysv1.DispatchValidateProblem
	dispatchReqs       []*simulsysv1.DispatchWorkUnit
	cancelReqs         []*simulsysv1.CancelWorkUnit
	workUnitAcks       []*simulsysv1.WorkUnitAck
	validateSignalCh   chan *simulsysv1.DispatchValidateProblem
	streamDoneCh       chan struct{}
}

// StartFaultInjectingNode enrolls a FaultInjectingNode via real Panel APIs and connects its bidirectional
// NodeControlService.Connect stream, waiting until PanelWelcome completes.
func (h *PanelHarness) StartFaultInjectingNode(t testing.TB, cfg FaultNodeConfig) *FaultInjectingNode {
	t.Helper()

	if cfg.NodeName == "" {
		cfg.NodeName = "fault-node"
	}
	if cfg.TotalCapacity == nil {
		cfg.TotalCapacity = &simulsysv1.PoolCapacity{
			LightweightSlots:       4,
			IsolatedSingleSlots:    1,
			IsolatedSingleMemoryMb: 1024,
			HeavyParallelCpuCores:  2,
			HeavyParallelMemoryMb:  4096,
		}
	}
	if cfg.AvailableCredits == nil {
		cfg.AvailableCredits = &simulsysv1.PoolCredits{
			LightweightSlots:       cfg.TotalCapacity.LightweightSlots,
			IsolatedSingleSlots:    cfg.TotalCapacity.IsolatedSingleSlots,
			IsolatedSingleMemoryMb: cfg.TotalCapacity.IsolatedSingleMemoryMb,
			HeavyParallelCpuCores:  cfg.TotalCapacity.HeavyParallelCpuCores,
			HeavyParallelMemoryMb:  cfg.TotalCapacity.HeavyParallelMemoryMb,
		}
	}

	// 1. Issue real Enrollment Token as Admin.
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	tokResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{
		"note": "fault-injecting-node",
	})
	var issued struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&issued); err != nil {
		tokResp.Body.Close()
		t.Fatalf("faultnode: decode enrollment token: %v", err)
	}
	tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusCreated {
		t.Fatalf("faultnode: issue enrollment token failed: %d", tokResp.StatusCode)
	}

	// 2. Dial Panel gRPC Control Plane and call real Enroll RPC.
	conn, err := grpc.NewClient(h.ControlAddr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("faultnode: grpc dial failed: %v", err)
	}
	client := simulsysv1.NewNodeControlServiceClient(conn)

	enrollCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	enrollResp, err := client.Enroll(enrollCtx, &simulsysv1.EnrollRequest{
		EnrollmentToken: issued.EnrollmentToken,
		NodeName:        cfg.NodeName,
		HostArch:        "amd64",
		Hostname:        cfg.NodeName,
	})
	cancel()
	if err != nil {
		_ = conn.Close()
		t.Fatalf("faultnode: Enroll RPC failed: %v", err)
	}

	nodeID, err := uuid.Parse(enrollResp.GetNodeId())
	if err != nil {
		_ = conn.Close()
		t.Fatalf("faultnode: invalid node_id: %v", err)
	}

	fn := &FaultInjectingNode{
		harness:          h,
		nodeID:           nodeID,
		nodeCredential:   enrollResp.GetNodeCredential(),
		conn:             conn,
		client:           client,
		cfg:              cfg,
		validateSignalCh: make(chan *simulsysv1.DispatchValidateProblem, 32),
	}

	fn.connectLocked(t, nil)

	t.Cleanup(func() {
		fn.Close()
	})
	return fn
}

func (f *FaultInjectingNode) NodeID() uuid.UUID {
	return f.nodeID
}

func (f *FaultInjectingNode) NodeCredential() string {
	return f.nodeCredential
}

// SetValidateHandler swaps the ValidateProblem handler dynamically between test scenarios
// and drains any stale buffered request signals from prior scenarios.
func (f *FaultInjectingNode) SetValidateHandler(fn func(ctx context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool)) {
	f.mu.Lock()
	f.cfg.OnValidateProblem = fn
	f.mu.Unlock()
	for {
		select {
		case <-f.validateSignalCh:
		default:
			return
		}
	}
}

// WaitValidateRequest blocks until Panel dispatches a DispatchValidateProblem over the gRPC stream.
func (f *FaultInjectingNode) WaitValidateRequest(t testing.TB, timeout time.Duration) *simulsysv1.DispatchValidateProblem {
	t.Helper()
	select {
	case req := <-f.validateSignalCh:
		return req
	case <-time.After(timeout):
		t.Fatalf("faultnode: timed out waiting for DispatchValidateProblem after %s", timeout)
		return nil
	}
}

// ReceivedValidateRequests returns a snapshot of all DispatchValidateProblem messages received so far.
func (f *FaultInjectingNode) ReceivedValidateRequests() []*simulsysv1.DispatchValidateProblem {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]*simulsysv1.DispatchValidateProblem, len(f.validateReqs))
	for i, r := range f.validateReqs {
		out[i] = proto.Clone(r).(*simulsysv1.DispatchValidateProblem)
	}
	return out
}

// Send queues an arbitrary NodeToPanelMessage (e.g., late ValidateProblemResponse or custom heartbeat) onto the active stream.
func (f *FaultInjectingNode) Send(msg *simulsysv1.NodeToPanelMessage) error {
	f.mu.Lock()
	ch := f.sendCh
	f.mu.Unlock()
	if ch == nil {
		return context.Canceled
	}
	select {
	case ch <- msg:
		return nil
	case <-time.After(2 * time.Second):
		return context.DeadlineExceeded
	}
}

// SendHeartbeat pushes a CreditAndHeartbeat over the active stream.
func (f *FaultInjectingNode) SendHeartbeat(hb *simulsysv1.CreditAndHeartbeat) error {
	return f.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Heartbeat{
			Heartbeat: hb,
		},
	})
}

// DropStream abruptly cancels the active gRPC Connect stream (simulating node crash or network cut).
func (f *FaultInjectingNode) DropStream() {
	f.mu.Lock()
	cancel := f.streamCancel
	done := f.streamDoneCh
	f.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
	}
}

// Reconnect closes any existing stream and opens a fresh bidirectional Connect stream with the same Node Credential.
func (f *FaultInjectingNode) Reconnect(t testing.TB, mutateHello func(*simulsysv1.NodeHello)) {
	t.Helper()
	f.DropStream()
	f.connectLocked(t, mutateHello)
}

// Welcome returns the most recent handshake response.
func (f *FaultInjectingNode) Welcome() *simulsysv1.PanelWelcome {
	f.mu.Lock()
	defer f.mu.Unlock()
	return proto.Clone(f.welcome).(*simulsysv1.PanelWelcome)
}

// Close terminates any active stream and closes the underlying gRPC ClientConn.
func (f *FaultInjectingNode) Close() {
	f.DropStream()
	if f.conn != nil {
		_ = f.conn.Close()
		f.conn = nil
	}
}

func (f *FaultInjectingNode) connectLocked(t testing.TB, mutateHello func(*simulsysv1.NodeHello)) {
	t.Helper()

	// PanelHarness may have restarted on a new ephemeral port; keep the credential, not the connection.
	if target := f.harness.ControlAddr(); f.conn.Target() != target {
		conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(insecure.NewCredentials()))
		if err != nil {
			t.Fatalf("faultnode: dial restarted Panel: %v", err)
		}
		_ = f.conn.Close()
		f.conn = conn
		f.client = simulsysv1.NewNodeControlServiceClient(conn)
	}
	streamCtx, streamCancel := context.WithCancel(context.Background())
	outCtx := metadata.NewOutgoingContext(streamCtx, metadata.Pairs(
		"authorization", "Bearer "+f.nodeCredential,
	))
	stream, err := f.client.Connect(outCtx)
	if err != nil {
		streamCancel()
		t.Fatalf("faultnode: Connect stream failed: %v", err)
	}

	f.mu.Lock()
	cfg := f.cfg
	f.mu.Unlock()

	hello := &simulsysv1.NodeHello{
		NodeId:           f.nodeID.String(),
		NodeName:         cfg.NodeName,
		Capabilities:     append([]string(nil), cfg.Capabilities...),
		Plugins:          cfg.Plugins,
		TotalCapacity:    cfg.TotalCapacity,
		AvailableCredits: cfg.AvailableCredits,
		InflightLeaseIds: append([]string(nil), cfg.InflightLeaseIDs...),
		Draining:         cfg.Draining,
	}
	if mutateHello != nil {
		mutateHello(hello)
	}

	if err := stream.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Hello{Hello: hello},
	}); err != nil {
		streamCancel()
		t.Fatalf("faultnode: send NodeHello failed: %v", err)
	}

	first, err := stream.Recv()
	if err != nil {
		streamCancel()
		t.Fatalf("faultnode: recv PanelWelcome failed: %v", err)
	}
	welcome := first.GetWelcome()
	if welcome == nil {
		streamCancel()
		t.Fatal("faultnode: expected PanelWelcome as first message")
	}

	sendCh := make(chan *simulsysv1.NodeToPanelMessage, 64)
	doneCh := make(chan struct{})

	f.mu.Lock()
	f.streamCancel = streamCancel
	f.sendCh = sendCh
	f.welcome = welcome
	f.streamDoneCh = doneCh
	f.mu.Unlock()

	// Outbound writer goroutine.
	go func() {
		for {
			select {
			case <-streamCtx.Done():
				return
			case msg := <-sendCh:
				if err := stream.Send(msg); err != nil {
					return
				}
			}
		}
	}()

	// Inbound reader goroutine.
	go func() {
		defer close(doneCh)
		for {
			msg, err := stream.Recv()
			if err != nil {
				return
			}
			f.handleInbound(streamCtx, msg)
		}
	}()
}

func (f *FaultInjectingNode) handleInbound(ctx context.Context, msg *simulsysv1.PanelToNodeMessage) {
	if msg == nil {
		return
	}
	f.mu.Lock()
	cfg := f.cfg
	f.mu.Unlock()

	switch p := msg.Payload.(type) {
	case *simulsysv1.PanelToNodeMessage_ValidateReq:
		if p.ValidateReq == nil {
			return
		}
		cloned := proto.Clone(p.ValidateReq).(*simulsysv1.DispatchValidateProblem)
		f.mu.Lock()
		f.validateReqs = append(f.validateReqs, cloned)
		f.mu.Unlock()
		select {
		case f.validateSignalCh <- cloned:
		default:
		}
		if cfg.OnValidateProblem != nil {
			go func() {
				resp, shouldSend := cfg.OnValidateProblem(ctx, cloned)
				if shouldSend && resp != nil {
					if resp.ValidationRequestId == "" {
						resp.ValidationRequestId = cloned.GetValidationRequestId()
					}
					_ = f.Send(&simulsysv1.NodeToPanelMessage{
						Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{ValidateResp: resp},
					})
				}
			}()
		}

	case *simulsysv1.PanelToNodeMessage_Dispatch:
		if p.Dispatch == nil {
			return
		}
		cloned := proto.Clone(p.Dispatch).(*simulsysv1.DispatchWorkUnit)
		f.mu.Lock()
		f.dispatchReqs = append(f.dispatchReqs, cloned)
		f.mu.Unlock()
		if cfg.OnDispatchWork != nil {
			go cfg.OnDispatchWork(ctx, cloned)
		}

	case *simulsysv1.PanelToNodeMessage_Cancel:
		if p.Cancel == nil {
			return
		}
		cloned := proto.Clone(p.Cancel).(*simulsysv1.CancelWorkUnit)
		f.mu.Lock()
		f.cancelReqs = append(f.cancelReqs, cloned)
		f.mu.Unlock()
		if cfg.OnCancelWork != nil {
			cfg.OnCancelWork(cloned)
		}

	case *simulsysv1.PanelToNodeMessage_WorkUnitAck:
		if p.WorkUnitAck == nil {
			return
		}
		cloned := proto.Clone(p.WorkUnitAck).(*simulsysv1.WorkUnitAck)
		f.mu.Lock()
		f.workUnitAcks = append(f.workUnitAcks, cloned)
		f.mu.Unlock()
		if cfg.OnWorkUnitAck != nil {
			cfg.OnWorkUnitAck(cloned)
		}
	}
}
