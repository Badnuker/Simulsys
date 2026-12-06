package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/ops"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/clock"
)

// PrecisionSandboxCapability is dynamically withdrawn whenever the Tier 1 go-judge sidecar is unhealthy.
const PrecisionSandboxCapability = "sandbox:precision_sandbox"

// WorkExecutor is the Judge Node execution seam driven by Panel-initiated stream messages.
type WorkExecutor interface {
	Reconcile(welcome *simulsysv1.PanelWelcome)
	PendingCompletions() []*simulsysv1.WorkUnitCompleted
	// StartDispatchWork reserves the execution in stream order; it must not block on plugin execution.
	StartDispatchWork(ctx context.Context, dispatch *simulsysv1.DispatchWorkUnit)
	HandleCancelWork(cancel *simulsysv1.CancelWorkUnit)
	HandleWorkUnitAck(ack *simulsysv1.WorkUnitAck)
	HandleValidateProblem(ctx context.Context, req *simulsysv1.DispatchValidateProblem)
}

// TelemetrySnapshot captures live Judge Node plugin, capability, and sidecar status for NodeHello
// and CreditAndHeartbeat reporting.
type TelemetrySnapshot struct {
	Plugins        []*simulsysv1.PluginInfo
	HasPlugins     bool
	Capabilities   []string
	SidecarHealthy bool
}

// TelemetryProvider supplies live Judge Node capabilities, plugin status, and Tier 1 sidecar health.
type TelemetryProvider interface {
	TelemetrySnapshot() TelemetrySnapshot
}

// Config configures a Judge Node Agent.
type Config struct {
	Node          nodeconfig.NodeConfig
	Pool          *pool.Pool
	Clock         clock.Clock
	Logger        *slog.Logger
	Executor      WorkExecutor
	Telemetry     TelemetryProvider
	FreeDisk      func(string) (uint64, error)
	ControlClient simulsysv1.NodeControlServiceClient // Optional; nil dials Panel over gRPC.
}

type persistedCredential struct {
	NodeID         string `json:"node_id"`
	NodeCredential string `json:"node_credential"`
}

// Agent manages Judge Node's Enroll lifecycle, bidirectional Connect control stream,
// 5s CreditAndHeartbeat telemetry loop, and SIGTERM graceful drain.
type Agent struct {
	cfg       nodeconfig.NodeConfig
	pool      *pool.Pool
	clk       clock.Clock
	logger    *slog.Logger
	telemetry TelemetryProvider
	freeDisk  func(string) (uint64, error)

	mu             sync.RWMutex
	executor       WorkExecutor
	nodeID         uuid.UUID
	nodeCredential string
	conn           *grpc.ClientConn
	client         simulsysv1.NodeControlServiceClient
	sendCh         chan *simulsysv1.NodeToPanelMessage
	streamCancel   context.CancelFunc
	urgentHBCh     chan struct{}
	revoked        bool

	connected atomic.Bool

	runCtx     context.Context
	runCancel  context.CancelFunc
	workCtx    context.Context
	workCancel context.CancelFunc
	wg         sync.WaitGroup
}

func New(cfg Config) (*Agent, error) {
	nodeCfg := cfg.Node
	p := cfg.Pool
	if p == nil {
		p = pool.New(nodeCfg.PoolCapacity)
	}
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	if nodeCfg.DrainTimeout <= 0 {
		nodeCfg.DrainTimeout = nodeconfig.DefaultDrainTimeout
	}
	freeDisk := cfg.FreeDisk
	if freeDisk == nil {
		freeDisk = ops.FreeDiskBytes
	}

	return &Agent{
		cfg:        nodeCfg,
		pool:       p,
		clk:        clk,
		logger:     logger,
		executor:   cfg.Executor,
		telemetry:  cfg.Telemetry,
		freeDisk:   freeDisk,
		client:     cfg.ControlClient,
		urgentHBCh: make(chan struct{}, 1),
	}, nil
}

// SetExecutor attaches the WorkExecutor before Start when Agent and Runner cross-wire outbound sends.
func (a *Agent) SetExecutor(exec WorkExecutor) {
	a.mu.Lock()
	a.executor = exec
	a.mu.Unlock()
}

// NodeID returns the enrolled Judge Node UUID.
func (a *Agent) NodeID() uuid.UUID {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.nodeID
}

// NodeCredential returns the active Node Credential (for test verification; never log this!).
func (a *Agent) NodeCredential() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.nodeCredential
}

// IsConnected reports whether the bidirectional Connect stream has completed handshake and is live.
func (a *Agent) IsConnected() bool {
	return a.connected.Load()
}

// IsRevoked reports whether Panel permanently rejected this node's credential.
func (a *Agent) IsRevoked() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.revoked
}

// Send queues an outbound NodeToPanelMessage on the currently active Connect stream.
func (a *Agent) Send(msg *simulsysv1.NodeToPanelMessage) error {
	a.mu.RLock()
	ch := a.sendCh
	a.mu.RUnlock()
	if ch == nil || !a.connected.Load() {
		return errors.New("node control stream is not connected")
	}
	select {
	case ch <- msg:
		return nil
	default:
		return errors.New("node outbound message queue is full")
	}
}

// SendUrgentHeartbeat triggers an immediate CreditAndHeartbeat send (e.g., on drain or credit change).
func (a *Agent) SendUrgentHeartbeat() {
	select {
	case a.urgentHBCh <- struct{}{}:
	default:
	}
}

// Start dials Panel (enforcing TLS / local_insecure_transport unless a ControlClient adapter was injected),
// loads or obtains a Node Credential via Enroll, and starts the persistent Connect bidirectional stream loop.
func (a *Agent) Start(ctx context.Context) error {
	if a.cfg.WorkDir != "" {
		if err := os.MkdirAll(a.cfg.WorkDir, 0o750); err != nil {
			return fmt.Errorf("create node work_dir %q: %w", a.cfg.WorkDir, err)
		}
	}

	if a.client == nil {
		creds, err := nodeconfig.BuildDialCredentials(a.cfg)
		if err != nil {
			return err
		}

		target := a.cfg.PanelAddr
		conn, err := grpc.NewClient(target, grpc.WithTransportCredentials(creds))
		if err != nil {
			return fmt.Errorf("create panel grpc client (%s): %w", target, err)
		}
		a.conn = conn
		a.client = simulsysv1.NewNodeControlServiceClient(conn)
	}

	if err := a.ensureEnrolled(ctx); err != nil {
		if a.conn != nil {
			_ = a.conn.Close()
			a.conn = nil
			a.client = nil
		}
		return err
	}

	a.runCtx, a.runCancel = context.WithCancel(context.Background())
	a.workCtx, a.workCancel = context.WithCancel(context.Background())

	a.wg.Add(1)
	go func() {
		defer a.wg.Done()
		a.connectLoop()
	}()
	return nil
}

// Drain executes SIGTERM graceful shutdown:
// 1. Immediately sets Pool draining=true (Credit=0) and sends an urgent CreditAndHeartbeat(Credit=0).
// 2. Waits up to drain_timeout (via injected Clock) for all in-flight Work Units and validations to finish.
// 3. Cancels any remaining work contexts, closes the Connect stream, and closes the gRPC connection.
func (a *Agent) Drain(ctx context.Context) error {
	// Arm the drain timer before exposing draining=true so deterministic clock tests
	// advancing immediately after observing IsDraining() cannot race timer creation.
	timer := a.clk.NewTimer(a.cfg.DrainTimeout)
	defer timer.Stop()

	a.pool.SetDraining(true)
	a.SendUrgentHeartbeat()

	// Wait for in-flight Work Units and active validations to finish within drain_timeout (driven by injected Clock).
	if a.pool.InflightCount() > 0 {
		waitCtx, cancelWait := context.WithCancel(ctx)
		go func() {
			select {
			case <-timer.C():
				cancelWait()
			case <-waitCtx.Done():
			}
		}()
		_ = a.pool.WaitIdle(waitCtx)
		cancelWait()
	}

	if a.workCancel != nil {
		a.workCancel()
	}
	if a.runCancel != nil {
		a.runCancel()
	}
	a.wg.Wait()
	a.connected.Store(false)

	if a.conn != nil {
		err := a.conn.Close()
		a.conn = nil
		return err
	}
	return nil
}

func (a *Agent) ensureEnrolled(ctx context.Context) error {
	// 1. Explicit credential in config.
	if strings.TrimSpace(a.cfg.NodeCredential) != "" && strings.TrimSpace(a.cfg.NodeID) != "" {
		uid, err := uuid.Parse(strings.TrimSpace(a.cfg.NodeID))
		if err != nil {
			return fmt.Errorf("invalid configured node_id: %w", err)
		}
		a.mu.Lock()
		a.nodeID = uid
		a.nodeCredential = strings.TrimSpace(a.cfg.NodeCredential)
		a.mu.Unlock()
		return nil
	}

	// 2. Existing persisted credential file on disk.
	credFile := a.cfg.EffectiveCredentialFile()
	if raw, err := os.ReadFile(credFile); err == nil {
		var pc persistedCredential
		if err := json.Unmarshal(raw, &pc); err == nil && pc.NodeID != "" && pc.NodeCredential != "" {
			uid, parseErr := uuid.Parse(pc.NodeID)
			if parseErr == nil {
				a.mu.Lock()
				a.nodeID = uid
				a.nodeCredential = pc.NodeCredential
				a.mu.Unlock()
				return nil
			}
		}
	}

	// 3. Exchange Enrollment Token via NodeControlService.Enroll and persist Node Credential (0600).
	enrollTok := strings.TrimSpace(a.cfg.EnrollmentToken)
	if enrollTok == "" {
		return errors.New("node has no persisted credential and no enrollment_token configured")
	}
	hostname, _ := os.Hostname()
	nodeName := strings.TrimSpace(a.cfg.NodeName)
	if nodeName == "" {
		nodeName = hostname
	}
	resp, err := a.client.Enroll(ctx, &simulsysv1.EnrollRequest{
		EnrollmentToken: enrollTok,
		NodeName:        nodeName,
		HostArch:        runtime.GOARCH,
		Hostname:        hostname,
	})
	if err != nil {
		return fmt.Errorf("enroll with panel: %w", err)
	}
	uid, err := uuid.Parse(resp.GetNodeId())
	if err != nil {
		return fmt.Errorf("invalid node_id from panel Enroll: %w", err)
	}

	if err := persistCredentialFile(credFile, persistedCredential{
		NodeID:         uid.String(),
		NodeCredential: resp.GetNodeCredential(),
	}); err != nil {
		return fmt.Errorf("persist node credential: %w", err)
	}

	a.mu.Lock()
	a.nodeID = uid
	a.nodeCredential = resp.GetNodeCredential()
	a.mu.Unlock()
	return nil
}

func persistCredentialFile(path string, pc persistedCredential) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(pc, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (a *Agent) connectLoop() {
	backoff := 200 * time.Millisecond
	const maxBackoff = 5 * time.Second

	for {
		if a.runCtx.Err() != nil {
			return
		}
		err := a.runSingleStream()
		a.connected.Store(false)

		if a.runCtx.Err() != nil {
			return
		}

		// Permanent auth rejection (revoked credential) -> stop reconnecting immediately!
		code := status.Code(err)
		if code == codes.Unauthenticated || code == codes.PermissionDenied {
			a.mu.Lock()
			a.revoked = true
			a.mu.Unlock()
			a.logger.Error("node control stream permanently rejected by panel", "code", code.String(), "err", err)
			return
		}

		if err != nil && !errors.Is(err, io.EOF) {
			a.logger.Warn("node control stream disconnected, retrying", "err", err, "backoff", backoff)
		}

		timer := a.clk.NewTimer(backoff)
		select {
		case <-a.runCtx.Done():
			timer.Stop()
			return
		case <-timer.C():
		}
		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (a *Agent) runSingleStream() error {
	a.mu.RLock()
	nodeID := a.nodeID
	cred := a.nodeCredential
	executor := a.executor
	a.mu.RUnlock()

	streamCtx, cancel := context.WithCancel(a.runCtx)
	defer cancel()
	streamCtx = metadata.NewOutgoingContext(streamCtx, metadata.Pairs(
		"authorization", "Bearer "+cred,
	))

	stream, err := a.client.Connect(streamCtx)
	if err != nil {
		return err
	}

	// 1. Send NodeHello. Pool.CreditSnapshot returns only Work Unit leases (never validation slots).
	snap := a.telemetrySnapshot()
	credits, leases, draining, _ := a.pool.CreditSnapshot()
	hello := &simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Hello{
			Hello: &simulsysv1.NodeHello{
				NodeId:           nodeID.String(),
				NodeName:         a.cfg.NodeName,
				Capabilities:     snap.Capabilities,
				Plugins:          snap.Plugins,
				TotalCapacity:    a.pool.TotalCapacity(),
				AvailableCredits: credits,
				InflightLeaseIds: leases,
				Draining:         draining,
			},
		},
	}
	if err := stream.Send(hello); err != nil {
		return err
	}

	// 2. Wait for PanelWelcome.
	firstResp, err := stream.Recv()
	if err != nil {
		return err
	}
	welcome := firstResp.GetWelcome()
	if welcome == nil {
		return errors.New("expected PanelWelcome as first message from panel")
	}

	hbInterval := time.Duration(welcome.GetHeartbeatIntervalMs()) * time.Millisecond
	if hbInterval <= 0 {
		hbInterval = 5 * time.Second
	}

	sendCh := make(chan *simulsysv1.NodeToPanelMessage, 64)
	a.mu.Lock()
	a.sendCh = sendCh
	a.streamCancel = cancel
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		if a.sendCh == sendCh {
			a.sendCh = nil
			a.streamCancel = nil
		}
		a.mu.Unlock()
	}()

	a.connected.Store(true)
	if executor != nil {
		executor.Reconcile(welcome)
	}

	// 3. Dedicated outbound sender + 5s heartbeat goroutine.
	sendErrCh := make(chan error, 1)
	go func() {
		ticker := a.clk.NewTicker(hbInterval)
		defer ticker.Stop()
		sendPending := func() error {
			if executor != nil {
				for _, comp := range executor.PendingCompletions() {
					if err := stream.Send(&simulsysv1.NodeToPanelMessage{
						Payload: &simulsysv1.NodeToPanelMessage_Completed{Completed: comp},
					}); err != nil {
						return err
					}
				}
			}
			return nil
		}
		err := sendPending()
		for err == nil {
			select {
			case <-streamCtx.Done():
				return
			case msg := <-sendCh:
				err = stream.Send(msg)
			case <-ticker.C():
				if err = stream.Send(a.buildHeartbeatMessage()); err == nil {
					err = sendPending()
				}
			case <-a.urgentHBCh:
				// Flush queued completions/progress before advertising freed credits so Panel commits
				// terminal outcomes (e.g., fail_fast_group skips) prior to dispatching queued peers.
				for err == nil {
					select {
					case msg := <-sendCh:
						err = stream.Send(msg)
					default:
						goto sendUrgentHB
					}
				}
			sendUrgentHB:
				if err == nil {
					err = stream.Send(a.buildHeartbeatMessage())
				}
			}
		}
		sendErrCh <- err
	}()

	// 4. Inbound receiver loop.
	type recvResult struct {
		msg *simulsysv1.PanelToNodeMessage
		err error
	}
	recvCh := make(chan recvResult, 1)
	go func() {
		for {
			msg, err := stream.Recv()
			select {
			case recvCh <- recvResult{msg: msg, err: err}:
			case <-streamCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	for {
		select {
		case <-streamCtx.Done():
			return streamCtx.Err()
		case err := <-sendErrCh:
			return err
		case res := <-recvCh:
			if res.err != nil {
				return res.err
			}
			a.dispatchInbound(streamCtx, res.msg)
		}
	}
}

func (a *Agent) telemetrySnapshot() TelemetrySnapshot {
	snap := TelemetrySnapshot{SidecarHealthy: true}
	if a.telemetry != nil {
		snap = a.telemetry.TelemetrySnapshot()
	}
	snap.Capabilities = mergeCapabilities(a.cfg.Capabilities, snap.Capabilities, snap.SidecarHealthy)
	return snap
}

func (a *Agent) buildHeartbeatMessage() *simulsysv1.NodeToPanelMessage {
	var freeDisk int64
	if a.freeDisk != nil && a.cfg.WorkDir != "" {
		if b, err := a.freeDisk(a.cfg.WorkDir); err == nil {
			freeDisk = int64(b)
		}
	}
	credits, leases, _, diskRedline := a.pool.CreditSnapshot()
	watermark := "ok"
	if diskRedline {
		watermark = "hard_stop"
	}
	snap := a.telemetrySnapshot()

	return &simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Heartbeat{
			Heartbeat: &simulsysv1.CreditAndHeartbeat{
				AvailableCredits: credits,
				ActiveLeaseIds:   leases,
				Telemetry: &simulsysv1.NodeTelemetry{
					FreeDiskBytes:         freeDisk,
					DiskWatermark:         watermark,
					DiskRedline:           diskRedline,
					SidecarHealthy:        snap.SidecarHealthy,
					Plugins:               snap.Plugins,
					Capabilities:          snap.Capabilities,
					HasCapabilitiesUpdate: true,
					HasPluginsUpdate:      snap.HasPlugins,
				},
				TimestampUnixMs: a.clk.Now().UTC().UnixMilli(),
			},
		},
	}
}

func (a *Agent) dispatchInbound(streamCtx context.Context, msg *simulsysv1.PanelToNodeMessage) {
	if msg == nil {
		return
	}
	a.mu.RLock()
	executor := a.executor
	a.mu.RUnlock()
	if executor == nil {
		return
	}

	switch payload := msg.Payload.(type) {
	case *simulsysv1.PanelToNodeMessage_Dispatch:
		if payload.Dispatch != nil {
			executor.StartDispatchWork(a.workCtx, payload.Dispatch)
		}
	case *simulsysv1.PanelToNodeMessage_Cancel:
		if payload.Cancel != nil {
			executor.HandleCancelWork(payload.Cancel)
		}
	case *simulsysv1.PanelToNodeMessage_WorkUnitAck:
		if payload.WorkUnitAck != nil {
			executor.HandleWorkUnitAck(payload.WorkUnitAck)
		}
	case *simulsysv1.PanelToNodeMessage_ValidateReq:
		if payload.ValidateReq != nil {
			go executor.HandleValidateProblem(streamCtx, payload.ValidateReq)
		}
	}
}

// mergeCapabilities merges static and dynamic capabilities and acts as the single health gate
// for PrecisionSandboxCapability.
func mergeCapabilities(staticCaps, dynamicCaps []string, sidecarHealthy bool) []string {
	seen := make(map[string]struct{}, len(staticCaps)+len(dynamicCaps))
	var out []string
	add := func(list []string) {
		for _, c := range list {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if !sidecarHealthy && c == PrecisionSandboxCapability {
				continue
			}
			if _, ok := seen[c]; !ok {
				seen[c] = struct{}{}
				out = append(out, c)
			}
		}
	}
	add(staticCaps)
	add(dynamicCaps)
	sort.Strings(out)
	return out
}
