package agent_test

import (
	"context"
	"io"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/agent"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/clock"
)

type fakeConnectStream struct {
	ctx    context.Context
	cancel context.CancelFunc
	sent   chan *simulsysv1.NodeToPanelMessage
	recv   chan recvItem
}

type recvItem struct {
	msg *simulsysv1.PanelToNodeMessage
	err error
}

func newFakeConnectStream(ctx context.Context) *fakeConnectStream {
	cctx, cancel := context.WithCancel(ctx)
	return &fakeConnectStream{
		ctx:    cctx,
		cancel: cancel,
		sent:   make(chan *simulsysv1.NodeToPanelMessage, 32),
		recv:   make(chan recvItem, 32),
	}
}

func (s *fakeConnectStream) Send(msg *simulsysv1.NodeToPanelMessage) error {
	select {
	case <-s.ctx.Done():
		return s.ctx.Err()
	case s.sent <- msg:
		return nil
	}
}

func (s *fakeConnectStream) Recv() (*simulsysv1.PanelToNodeMessage, error) {
	select {
	case <-s.ctx.Done():
		return nil, s.ctx.Err()
	case item := <-s.recv:
		return item.msg, item.err
	}
}

func (s *fakeConnectStream) Header() (metadata.MD, error) { return nil, nil }
func (s *fakeConnectStream) Trailer() metadata.MD         { return nil }
func (s *fakeConnectStream) CloseSend() error             { s.cancel(); return nil }
func (s *fakeConnectStream) Context() context.Context     { return s.ctx }
func (s *fakeConnectStream) SendMsg(any) error            { return nil }
func (s *fakeConnectStream) RecvMsg(any) error            { return nil }

func (s *fakeConnectStream) pushPanel(msg *simulsysv1.PanelToNodeMessage) {
	s.recv <- recvItem{msg: msg}
}

func (s *fakeConnectStream) failRecv(err error) {
	s.recv <- recvItem{err: err}
}

func (s *fakeConnectStream) readNodeMsg(t *testing.T) *simulsysv1.NodeToPanelMessage {
	t.Helper()
	select {
	case msg := <-s.sent:
		return msg
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for NodeToPanelMessage")
		return nil
	}
}

type fakeControlClient struct {
	mu           sync.Mutex
	connectCount int
	connectErr   error
	streams      chan *fakeConnectStream
}

func newFakeControlClient() *fakeControlClient {
	return &fakeControlClient{
		streams: make(chan *fakeConnectStream, 8),
	}
}

func (c *fakeControlClient) Enroll(_ context.Context, _ *simulsysv1.EnrollRequest, _ ...grpc.CallOption) (*simulsysv1.EnrollResponse, error) {
	return &simulsysv1.EnrollResponse{
		NodeId:         uuid.NewString(),
		NodeCredential: "cred-enrolled-1",
	}, nil
}

func (c *fakeControlClient) Connect(ctx context.Context, _ ...grpc.CallOption) (simulsysv1.NodeControlService_ConnectClient, error) {
	c.mu.Lock()
	c.connectCount++
	err := c.connectErr
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	st := newFakeConnectStream(ctx)
	c.streams <- st
	return st, nil
}

func (c *fakeControlClient) connects() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connectCount
}

func (c *fakeControlClient) awaitStream(t *testing.T) *fakeConnectStream {
	t.Helper()
	select {
	case st := <-c.streams:
		return st
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Agent.Connect stream")
		return nil
	}
}

type fakeTelemetry struct {
	mu             sync.Mutex
	sidecarHealthy bool
	caps           []string
	plugins        []*simulsysv1.PluginInfo
}

func (ft *fakeTelemetry) TelemetrySnapshot() agent.TelemetrySnapshot {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	return agent.TelemetrySnapshot{
		Plugins:        slices.Clone(ft.plugins),
		HasPlugins:     true,
		Capabilities:   slices.Clone(ft.caps),
		SidecarHealthy: ft.sidecarHealthy,
	}
}

func (ft *fakeTelemetry) setSidecarHealthy(healthy bool) {
	ft.mu.Lock()
	ft.sidecarHealthy = healthy
	ft.mu.Unlock()
}

type recordingExecutor struct {
	mu          sync.Mutex
	welcomes    []*simulsysv1.PanelWelcome
	pending     []*simulsysv1.WorkUnitCompleted
	dispatches  chan *simulsysv1.DispatchWorkUnit
	cancels     chan *simulsysv1.CancelWorkUnit
	acks        chan *simulsysv1.WorkUnitAck
	validations chan *simulsysv1.DispatchValidateProblem
}

func newRecordingExecutor() *recordingExecutor {
	return &recordingExecutor{
		dispatches:  make(chan *simulsysv1.DispatchWorkUnit, 8),
		cancels:     make(chan *simulsysv1.CancelWorkUnit, 8),
		acks:        make(chan *simulsysv1.WorkUnitAck, 8),
		validations: make(chan *simulsysv1.DispatchValidateProblem, 8),
	}
}

func (e *recordingExecutor) Reconcile(w *simulsysv1.PanelWelcome) {
	e.mu.Lock()
	e.welcomes = append(e.welcomes, w)
	e.mu.Unlock()
}

func (e *recordingExecutor) PendingCompletions() []*simulsysv1.WorkUnitCompleted {
	e.mu.Lock()
	defer e.mu.Unlock()
	return slices.Clone(e.pending)
}

func (e *recordingExecutor) StartDispatchWork(_ context.Context, d *simulsysv1.DispatchWorkUnit) {
	e.dispatches <- d
}

func (e *recordingExecutor) HandleCancelWork(c *simulsysv1.CancelWorkUnit) {
	e.cancels <- c
}

func (e *recordingExecutor) HandleWorkUnitAck(a *simulsysv1.WorkUnitAck) {
	e.acks <- a
}

func (e *recordingExecutor) HandleValidateProblem(_ context.Context, req *simulsysv1.DispatchValidateProblem) {
	e.validations <- req
}

func waitUntil(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("condition not met within timeout")
}

func TestAgent_HelloAndHeartbeat_ZeroValidationLeaseLeak_AndSingleSidecarCapabilityGate(t *testing.T) {
	fc := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 3})
	if _, err := p.Acquire("lease-real-1", simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 1}); err != nil {
		t.Fatalf("Acquire lease: %v", err)
	}
	if err := p.AcquireValidation("val-req-1"); err != nil {
		t.Fatalf("AcquireValidation: %v", err)
	}

	ctrl := newFakeControlClient()
	tel := &fakeTelemetry{
		sidecarHealthy: true,
		caps:           []string{"plugin:oi.coding@^1.0", agent.PrecisionSandboxCapability},
		plugins:        []*simulsysv1.PluginInfo{{PluginId: "oi.coding", Version: "1.0.0"}},
	}
	exec := newRecordingExecutor()

	ag, err := agent.New(agent.Config{
		Node: nodeconfig.NodeConfig{
			NodeName:       "node-unit-1",
			NodeID:         uuid.NewString(),
			NodeCredential: "cred-1",
			WorkDir:        t.TempDir(),
			Capabilities:   []string{"sandbox:tier0", agent.PrecisionSandboxCapability},
			DrainTimeout:   10 * time.Second,
		},
		Pool:          p,
		Clock:         fc,
		Executor:      exec,
		Telemetry:     tel,
		FreeDisk:      func(string) (uint64, error) { return 42_000_000, nil },
		ControlClient: ctrl,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := ag.Start(context.Background()); err != nil {
		t.Fatalf("agent.Start: %v", err)
	}
	defer func() {
		p.Release("lease-real-1")
		p.ReleaseValidation("val-req-1")
		_ = ag.Drain(context.Background())
	}()

	st := ctrl.awaitStream(t)
	helloMsg := st.readNodeMsg(t).GetHello()
	if helloMsg == nil {
		t.Fatal("expected NodeHello as first outbound message")
	}
	// Credits reflect both reservations (3 - 2 = 1), while InflightLeaseIds reports ONLY Work Unit leases.
	if helloMsg.GetAvailableCredits().GetLightweightSlots() != 1 {
		t.Fatalf("Hello lightweight credits=%d, want 1", helloMsg.GetAvailableCredits().GetLightweightSlots())
	}
	if !slices.Equal(helloMsg.GetInflightLeaseIds(), []string{"lease-real-1"}) {
		t.Fatalf("Hello InflightLeaseIds=%v, want [lease-real-1]", helloMsg.GetInflightLeaseIds())
	}
	if !slices.Contains(helloMsg.GetCapabilities(), agent.PrecisionSandboxCapability) {
		t.Fatalf("expected %s when sidecar healthy, got %v", agent.PrecisionSandboxCapability, helloMsg.GetCapabilities())
	}

	st.pushPanel(&simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Welcome{
			Welcome: &simulsysv1.PanelWelcome{HeartbeatIntervalMs: 5000},
		},
	})
	waitUntil(t, ag.IsConnected)

	// Mark sidecar unhealthy + set disk redline -> urgent heartbeat withdraws PrecisionSandboxCapability & Credits,
	// and STILL reports only real Work Unit leases (zero validation leakage).
	tel.setSidecarHealthy(false)
	p.SetDiskRedline(true)
	ag.SendUrgentHeartbeat()

	hb := st.readNodeMsg(t).GetHeartbeat()
	if hb == nil {
		t.Fatal("expected urgent CreditAndHeartbeat")
	}
	if !slices.Equal(hb.GetActiveLeaseIds(), []string{"lease-real-1"}) {
		t.Fatalf("Heartbeat ActiveLeaseIds=%v, want [lease-real-1]", hb.GetActiveLeaseIds())
	}
	if hb.GetAvailableCredits().GetLightweightSlots() != 0 {
		t.Fatalf("expected 0 credits during disk redline, got %d", hb.GetAvailableCredits().GetLightweightSlots())
	}
	if hb.GetTelemetry().GetDiskWatermark() != "hard_stop" || !hb.GetTelemetry().GetDiskRedline() {
		t.Fatalf("expected disk hard_stop telemetry, got %+v", hb.GetTelemetry())
	}
	if hb.GetTelemetry().GetSidecarHealthy() {
		t.Fatal("expected sidecar_healthy=false")
	}
	if slices.Contains(hb.GetTelemetry().GetCapabilities(), agent.PrecisionSandboxCapability) {
		t.Fatalf("expected %s withdrawn from both static and dynamic caps when unhealthy, got %v",
			agent.PrecisionSandboxCapability, hb.GetTelemetry().GetCapabilities())
	}
}

func TestAgent_ReconnectBackoff_PendingReplay_InboundRouting_AndRevokeStopsReconnect(t *testing.T) {
	fc := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 2})
	ctrl := newFakeControlClient()
	exec := newRecordingExecutor()
	exec.pending = []*simulsysv1.WorkUnitCompleted{
		{LeaseId: "lease-pending-1", SeqNo: 7, Succeeded: true},
	}

	ag, err := agent.New(agent.Config{
		Node: nodeconfig.NodeConfig{
			NodeName:       "node-unit-2",
			NodeID:         uuid.NewString(),
			NodeCredential: "cred-2",
			WorkDir:        t.TempDir(),
			DrainTimeout:   5 * time.Second,
		},
		Pool:          p,
		Clock:         fc,
		Executor:      exec,
		ControlClient: ctrl,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := ag.Start(context.Background()); err != nil {
		t.Fatalf("agent.Start: %v", err)
	}
	defer func() { _ = ag.Drain(context.Background()) }()

	// Stream 1: handshake replays PendingCompletions and routes all inbound message kinds.
	st1 := ctrl.awaitStream(t)
	_ = st1.readNodeMsg(t) // NodeHello
	st1.pushPanel(&simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Welcome{
			Welcome: &simulsysv1.PanelWelcome{HeartbeatIntervalMs: 5000, CancelLeaseIds: []string{"stale-1"}},
		},
	})
	replayed := st1.readNodeMsg(t).GetCompleted()
	if replayed == nil || replayed.GetLeaseId() != "lease-pending-1" || replayed.GetSeqNo() != 7 {
		t.Fatalf("expected PendingCompletions replay on connect, got %+v", replayed)
	}

	st1.pushPanel(&simulsysv1.PanelToNodeMessage{Payload: &simulsysv1.PanelToNodeMessage_Dispatch{Dispatch: &simulsysv1.DispatchWorkUnit{LeaseId: "l1"}}})
	st1.pushPanel(&simulsysv1.PanelToNodeMessage{Payload: &simulsysv1.PanelToNodeMessage_Cancel{Cancel: &simulsysv1.CancelWorkUnit{LeaseId: "l1"}}})
	st1.pushPanel(&simulsysv1.PanelToNodeMessage{Payload: &simulsysv1.PanelToNodeMessage_WorkUnitAck{WorkUnitAck: &simulsysv1.WorkUnitAck{LeaseId: "lease-pending-1", SeqNo: 7}}})
	st1.pushPanel(&simulsysv1.PanelToNodeMessage{Payload: &simulsysv1.PanelToNodeMessage_ValidateReq{ValidateReq: &simulsysv1.DispatchValidateProblem{ValidationRequestId: "v1"}}})

	if d := <-exec.dispatches; d.GetLeaseId() != "l1" {
		t.Fatalf("unexpected dispatch: %+v", d)
	}
	if c := <-exec.cancels; c.GetLeaseId() != "l1" {
		t.Fatalf("unexpected cancel: %+v", c)
	}
	if a := <-exec.acks; a.GetLeaseId() != "lease-pending-1" {
		t.Fatalf("unexpected ack: %+v", a)
	}
	if v := <-exec.validations; v.GetValidationRequestId() != "v1" {
		t.Fatalf("unexpected validate req: %+v", v)
	}

	// Transient disconnect -> waits 200ms backoff before reconnecting.
	st1.failRecv(io.EOF)
	waitUntil(t, func() bool { return !ag.IsConnected() })
	fc.Advance(200 * time.Millisecond)

	st2 := ctrl.awaitStream(t)
	_ = st2.readNodeMsg(t) // NodeHello on stream 2

	// Revoked credential -> permanent stop, zero further reconnects even after advancing clock 30s.
	st2.failRecv(status.Error(codes.Unauthenticated, "node credential revoked"))
	waitUntil(t, ag.IsRevoked)
	connectsAtRevoke := ctrl.connects()
	fc.Advance(30 * time.Second)
	time.Sleep(20 * time.Millisecond)
	if ctrl.connects() != connectsAtRevoke {
		t.Fatalf("revoked agent must not reconnect: before=%d after=%d", connectsAtRevoke, ctrl.connects())
	}
}

func TestAgent_Drain_WaitsForValidation_AndHonorsDrainTimeoutDeterministically(t *testing.T) {
	// Part A: Drain waits for an in-flight ValidateProblem reservation and exits when it finishes.
	fc := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	p := pool.New(pool.Capacity{LightweightSlots: 2})
	ctrl := newFakeControlClient()

	ag, err := agent.New(agent.Config{
		Node: nodeconfig.NodeConfig{
			NodeName:       "node-drain-1",
			NodeID:         uuid.NewString(),
			NodeCredential: "cred-d1",
			WorkDir:        t.TempDir(),
			DrainTimeout:   10 * time.Second,
		},
		Pool:          p,
		Clock:         fc,
		ControlClient: ctrl,
	})
	if err != nil {
		t.Fatalf("agent.New: %v", err)
	}
	if err := ag.Start(context.Background()); err != nil {
		t.Fatalf("agent.Start: %v", err)
	}
	st := ctrl.awaitStream(t)
	_ = st.readNodeMsg(t) // NodeHello
	st.pushPanel(&simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Welcome{
			Welcome: &simulsysv1.PanelWelcome{HeartbeatIntervalMs: 5000},
		},
	})
	waitUntil(t, ag.IsConnected)

	if err := p.AcquireValidation("val-inflight"); err != nil {
		t.Fatalf("AcquireValidation: %v", err)
	}

	drainDone := make(chan error, 1)
	go func() {
		drainDone <- ag.Drain(context.Background())
	}()

	hb := st.readNodeMsg(t).GetHeartbeat()
	if hb == nil || hb.GetAvailableCredits().GetLightweightSlots() != 0 {
		t.Fatalf("expected urgent drain heartbeat with 0 credits, got %+v", hb)
	}
	select {
	case err := <-drainDone:
		t.Fatalf("Drain exited early while validation slot was still active: %v", err)
	case <-time.After(30 * time.Millisecond):
	}

	p.ReleaseValidation("val-inflight")
	select {
	case err := <-drainDone:
		if err != nil {
			t.Fatalf("Drain returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Drain did not complete after validation finished")
	}

	// Part B: Hung Work Unit lease exceeds DrainTimeout -> advancing FakeClock immediately after IsDraining completes Drain.
	p2 := pool.New(pool.Capacity{LightweightSlots: 1})
	ctrl2 := newFakeControlClient()
	ag2, err := agent.New(agent.Config{
		Node: nodeconfig.NodeConfig{
			NodeName:       "node-drain-2",
			NodeID:         uuid.NewString(),
			NodeCredential: "cred-d2",
			WorkDir:        t.TempDir(),
			DrainTimeout:   10 * time.Second,
		},
		Pool:          p2,
		Clock:         fc,
		ControlClient: ctrl2,
	})
	if err != nil {
		t.Fatalf("agent.New 2: %v", err)
	}
	if err := ag2.Start(context.Background()); err != nil {
		t.Fatalf("agent.Start 2: %v", err)
	}
	st2 := ctrl2.awaitStream(t)
	_ = st2.readNodeMsg(t) // NodeHello
	st2.pushPanel(&simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Welcome{
			Welcome: &simulsysv1.PanelWelcome{HeartbeatIntervalMs: 5000},
		},
	})
	waitUntil(t, ag2.IsConnected)

	if _, err := p2.Acquire("hung-lease", simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 1}); err != nil {
		t.Fatalf("Acquire hung-lease: %v", err)
	}
	drainDone2 := make(chan error, 1)
	go func() {
		drainDone2 <- ag2.Drain(context.Background())
	}()
	waitUntil(t, p2.IsDraining)
	fc.Advance(10*time.Second + time.Millisecond)

	select {
	case err := <-drainDone2:
		if err != nil {
			t.Fatalf("Drain 2 returned error: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Drain 2 did not exit after DrainTimeout elapsed on FakeClock")
	}
}
