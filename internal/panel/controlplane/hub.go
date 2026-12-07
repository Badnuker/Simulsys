package controlplane

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/diskspace"
)

var (
	ErrNodeOffline     = errors.New("judge node is not currently connected")
	ErrNodeUnavailable = errors.New("judge node is not accepting Work Units")
	ErrSendQueueFull   = errors.New("judge node outbound stream queue is full")
)

// StreamHooks allows downstream control-plane modules (Tickets 05, 06, 07) to handle stream events
// cleanly without modifying core Connect stream management.
type StreamHooks struct {
	OnNodeHello               func(ctx context.Context, nodeID uuid.UUID, hello *simulsysv1.NodeHello) (keepLeaseIDs, cancelLeaseIDs []string)
	OnNodeReady               func()
	OnHeartbeat               func(nodeID uuid.UUID, hb *simulsysv1.CreditAndHeartbeat)
	OnWorkUnitProgress        func(nodeID uuid.UUID, progress *simulsysv1.WorkUnitProgress)
	OnWorkUnitCompleted       func(ctx context.Context, nodeID uuid.UUID, completed *simulsysv1.WorkUnitCompleted)
	OnValidateProblemResponse func(nodeID uuid.UUID, resp *simulsysv1.ValidateProblemResponse)
	OnNodeDisconnected        func(nodeID uuid.UUID)
}

// LiveNodeSnapshot is an immutable point-in-time view of a connected Judge Node's in-memory state.
type LiveNodeSnapshot struct {
	NodeID           uuid.UUID
	NodeName         string
	ConnectedAt      time.Time
	LastHeartbeatAt  time.Time
	HeartbeatCount   int64
	Capabilities     []string
	Plugins          []*simulsysv1.PluginInfo
	TotalCapacity    *simulsysv1.PoolCapacity
	AvailableCredits *simulsysv1.PoolCredits
	ActiveLeaseIDs   []string
	Telemetry        *simulsysv1.NodeTelemetry
	Draining         bool
	DiskRedline      bool
}

// NodeView combines persistent judge_nodes metadata with live in-memory telemetry for Admin APIs.
type NodeView struct {
	ID               uuid.UUID                `json:"id"`
	Name             string                   `json:"name"`
	Status           string                   `json:"status"`
	Online           bool                     `json:"online"`
	Draining         bool                     `json:"draining"`
	Capabilities     []string                 `json:"capabilities"`
	Plugins          []PluginInfoView         `json:"plugins"`
	TotalCapacity    PoolCapacityView         `json:"total_capacity"`
	AvailableCredits PoolCreditsView          `json:"available_credits"`
	ActiveLeaseCount int                      `json:"active_lease_count"`
	HeartbeatCount   int64                    `json:"heartbeat_count"`
	LastHeartbeatAt  *time.Time               `json:"last_heartbeat_at,omitempty"`
	LastSeenAt       *time.Time               `json:"last_seen_at,omitempty"`
	RevokedAt        *time.Time               `json:"revoked_at,omitempty"`
	Telemetry        *NodeTelemetryView       `json:"telemetry,omitempty"`
	RedFlags         []string                 `json:"red_flags"`
	CreatedAt        time.Time                `json:"created_at"`
}

type PoolCapacityView struct {
	LightweightSlots       int32 `json:"lightweight_slots"`
	IsolatedSingleSlots    int32 `json:"isolated_single_slots"`
	IsolatedSingleMemoryMB int64 `json:"isolated_single_memory_mb"`
	HeavyParallelCPUCores  int32 `json:"heavy_parallel_cpu_cores"`
	HeavyParallelMemoryMB  int64 `json:"heavy_parallel_memory_mb"`
}

type PoolCreditsView struct {
	LightweightSlots       int32 `json:"lightweight_slots"`
	IsolatedSingleSlots    int32 `json:"isolated_single_slots"`
	IsolatedSingleMemoryMB int64 `json:"isolated_single_memory_mb"`
	HeavyParallelCPUCores  int32 `json:"heavy_parallel_cpu_cores"`
	HeavyParallelMemoryMB  int64 `json:"heavy_parallel_memory_mb"`
}

type PluginInfoView struct {
	PluginID         string `json:"plugin_id"`
	Version          string `json:"version"`
	PluginAPIVersion string `json:"plugin_api_version"`
	ExecutionMode    string `json:"execution_mode"`
	CircuitState     string `json:"circuit_state"`
	LastErrorCode    string `json:"last_error_code,omitempty"`
}

type NodeTelemetryView struct {
	CPUUtilization    float64          `json:"cpu_utilization"`
	MemoryUtilization float64          `json:"memory_utilization"`
	FreeDiskBytes     int64            `json:"free_disk_bytes"`
	DiskWatermark     string           `json:"disk_watermark"`
	DiskRedline       bool             `json:"disk_redline"`
	SidecarHealthy    bool             `json:"sidecar_healthy"`
	Plugins           []PluginInfoView `json:"plugins"`
}

// QueueClassStatus reports live in-memory scheduling queue depth and oldest wait duration per Execution Class.
type QueueClassStatus struct {
	Depth             int     `json:"depth"`
	OldestWaitSeconds float64 `json:"oldest_wait_seconds"`
}

// BlobGCStatus reports recent background/manual BlobStore Mark-and-Sweep GC health telemetry.
type BlobGCStatus struct {
	LastRunAt           *time.Time `json:"last_run_at,omitempty"`
	LastOutcome         string     `json:"last_outcome"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
}

// OpsStatusSummary represents Panel's live in-memory operational overview and 5 red-flag buckets.
type OpsStatusSummary struct {
	OnlineNodes        int                         `json:"online_nodes"`
	DrainingNodes      int                         `json:"draining_nodes"`
	RevokedNodes       int                         `json:"revoked_nodes"`
	OfflineNodes       int                         `json:"offline_nodes"`
	TotalCapacity      PoolCapacityView            `json:"total_capacity"`
	AvailableCredits   PoolCreditsView             `json:"available_credits"`
	Queues             map[string]QueueClassStatus `json:"queues"`
	BlobGC             BlobGCStatus                `json:"blob_gc"`
	StorageFreeBytes   uint64                      `json:"storage_free_bytes"`
	StorageFreePercent float64                     `json:"storage_free_percent"`
	RedFlags           OpsRedFlags                 `json:"red_flags"`
}

type OpsRedFlags struct {
	DiskRedlineNodes      []string `json:"disk_redline_nodes"`
	SidecarUnhealthyNodes []string `json:"sidecar_unhealthy_nodes"`
	OpenCircuitPlugins    []string `json:"open_circuit_plugins"`
	OfflineActiveNodes    []string `json:"offline_active_nodes"`
	UnmatchableWorkUnits  int      `json:"unmatchable_work_units"`
	BlobGCFailing         bool     `json:"blob_gc_failing"`
	PanelStorageLowSpace  bool     `json:"panel_storage_low_space"`
}

// CapabilitiesSummary is the read-only capability summary exposed to Instructors and Admins.
type CapabilitiesSummary struct {
	OnlineNodeCount int              `json:"online_node_count"`
	Capabilities    []string         `json:"capabilities"`
	Plugins         []PluginInfoView `json:"plugins"`
}

type nodeSession struct {
	nodeID        uuid.UUID
	nodeName      string
	ctx           context.Context
	cancel        context.CancelFunc
	revokeReason  string
	sendCh        chan *simulsysv1.PanelToNodeMessage
	ready         bool
	connectedAt   time.Time
	lastHeartbeat time.Time
	heartbeatCnt  int64

	capabilities     []string
	plugins          []*simulsysv1.PluginInfo
	totalCapacity    *simulsysv1.PoolCapacity
	availableCredits *simulsysv1.PoolCredits
	activeLeaseIDs   []string
	telemetry        *simulsysv1.NodeTelemetry
	nodeDraining     bool
	adminDraining    bool
}

func (s *nodeSession) snapshotLocked() LiveNodeSnapshot {
	diskRedline := s.telemetry != nil && s.telemetry.GetDiskRedline()
	effectiveDraining := s.nodeDraining || s.adminDraining

	var avail *simulsysv1.PoolCredits
	if effectiveDraining || diskRedline {
		avail = &simulsysv1.PoolCredits{}
	} else if s.availableCredits != nil {
		avail = proto.Clone(s.availableCredits).(*simulsysv1.PoolCredits)
	} else {
		avail = &simulsysv1.PoolCredits{}
	}

	var totalCap *simulsysv1.PoolCapacity
	if s.totalCapacity != nil {
		totalCap = proto.Clone(s.totalCapacity).(*simulsysv1.PoolCapacity)
	} else {
		totalCap = &simulsysv1.PoolCapacity{}
	}

	var tel *simulsysv1.NodeTelemetry
	if s.telemetry != nil {
		tel = proto.Clone(s.telemetry).(*simulsysv1.NodeTelemetry)
	}

	plugins := make([]*simulsysv1.PluginInfo, 0, len(s.plugins))
	for _, p := range s.plugins {
		plugins = append(plugins, proto.Clone(p).(*simulsysv1.PluginInfo))
	}

	return LiveNodeSnapshot{
		NodeID:           s.nodeID,
		NodeName:         s.nodeName,
		ConnectedAt:      s.connectedAt,
		LastHeartbeatAt:  s.lastHeartbeat,
		HeartbeatCount:   s.heartbeatCnt,
		Capabilities:     append([]string(nil), s.capabilities...),
		Plugins:          plugins,
		TotalCapacity:    totalCap,
		AvailableCredits: avail,
		ActiveLeaseIDs:   append([]string(nil), s.activeLeaseIDs...),
		Telemetry:        tel,
		Draining:         effectiveDraining,
		DiskRedline:      diskRedline,
	}
}

type nodeHub struct {
	lifecycle          sync.Mutex // orders disconnect fencing before a subsequent Hello
	mu                 sync.RWMutex
	sessions           map[uuid.UUID]*nodeSession
	hooks              StreamHooks
	unmatchableCount   func(context.Context) (int, error)
	queueStatusFn      func() map[string]QueueClassStatus
	blobGCStatusFn     func() BlobGCStatus
	storageDir         string
	minFreeStorage     uint64
	minFreePercent     float64
	freeDiskFn         diskspace.StatFunc
	shuttingDown       bool
	pendingValidations map[string]*pendingValidation
	dataTokenIssuer    DatasetTokenIssuer
	dataBaseURLFn      func() string
}

func newNodeHub() *nodeHub {
	return &nodeHub{
		sessions:           make(map[uuid.UUID]*nodeSession),
		pendingValidations: make(map[string]*pendingValidation),
	}
}

// SetStreamHooks attaches downstream scheduler / ValidateProblem stream callbacks.
func (s *Service) SetStreamHooks(hooks StreamHooks) {
	s.hub.mu.Lock()
	s.hub.hooks = hooks
	s.hub.mu.Unlock()
}

// SetUnmatchableWorkUnitCounter plugs in Ticket 07's unmatchable work-unit red-flag count.
func (s *Service) SetUnmatchableWorkUnitCounter(fn func(context.Context) (int, error)) {
	s.hub.mu.Lock()
	s.hub.unmatchableCount = fn
	s.hub.mu.Unlock()
}

// SetQueueStatusProvider attaches Panel's real-time per-Execution-Class queue depth & oldest wait snapshot.
func (s *Service) SetQueueStatusProvider(fn func() map[string]QueueClassStatus) {
	s.hub.mu.Lock()
	s.hub.queueStatusFn = fn
	s.hub.mu.Unlock()
}

// SetBlobGCStatusProvider attaches Panel's BlobStore GC health telemetry provider for OpsStatus and 5th red flag.
func (s *Service) SetBlobGCStatusProvider(fn func() BlobGCStatus) {
	s.hub.mu.Lock()
	s.hub.blobGCStatusFn = fn
	s.hub.mu.Unlock()
}

// SetStorageSpaceProvider configures Panel storage disk space monitoring and 5th red-flag thresholds.
func (s *Service) SetStorageSpaceProvider(storageDir string, minFreeBytes uint64, minFreePercent float64, statFn diskspace.StatFunc) {
	if statFn == nil {
		statFn = diskspace.Stat
	}
	s.hub.mu.Lock()
	s.hub.storageDir = storageDir
	s.hub.minFreeStorage = minFreeBytes
	s.hub.minFreePercent = minFreePercent
	s.hub.freeDiskFn = statFn
	s.hub.mu.Unlock()
}

// CloseAllStreams cancels all active Judge Node control streams during graceful Panel shutdown.
func (s *Service) CloseAllStreams() {
	s.hub.mu.Lock()
	s.hub.shuttingDown = true
	for _, sess := range s.hub.sessions {
		sess.revokeReason = "panel shutting down"
		sess.cancel()
	}
	s.hub.mu.Unlock()
}

// OnlineNodes returns point-in-time snapshots of all currently connected Judge Nodes.
func (s *Service) OnlineNodes() []LiveNodeSnapshot {
	s.hub.mu.RLock()
	defer s.hub.mu.RUnlock()
	out := make([]LiveNodeSnapshot, 0, len(s.hub.sessions))
	for _, sess := range s.hub.sessions {
		if sess.ready && sess.ctx.Err() == nil {
			out = append(out, sess.snapshotLocked())
		}
	}
	return out
}

// NodeOnline reports live stream membership without cloning routing state.
func (s *Service) NodeOnline(nodeID uuid.UUID) bool {
	s.hub.mu.RLock()
	defer s.hub.mu.RUnlock()
	sess := s.hub.sessions[nodeID]
	return !s.hub.shuttingDown && sess != nil && sess.ready && sess.ctx.Err() == nil
}

// GetLiveNode returns the live in-memory snapshot of nodeID if connected.
func (s *Service) GetLiveNode(nodeID uuid.UUID) (LiveNodeSnapshot, bool) {
	s.hub.mu.RLock()
	defer s.hub.mu.RUnlock()
	sess, ok := s.hub.sessions[nodeID]
	if !ok || !sess.ready || sess.ctx.Err() != nil {
		return LiveNodeSnapshot{}, false
	}
	return sess.snapshotLocked(), true
}

// SendToNode pushes a PanelToNodeMessage over the active bidirectional stream of nodeID.
func (s *Service) SendToNode(nodeID uuid.UUID, msg *simulsysv1.PanelToNodeMessage) error {
	s.hub.mu.Lock()
	defer s.hub.mu.Unlock()
	sess, ok := s.hub.sessions[nodeID]
	if s.hub.shuttingDown || !ok || sess.ctx.Err() != nil {
		return ErrNodeOffline
	}
	validation := msg.GetValidateReq()
	if validation != nil {
		pending := s.hub.pendingValidations[validation.GetValidationRequestId()]
		if pending == nil || pending.session != sess {
			return ErrNodeOffline
		}
	}
	if (msg.GetDispatch() != nil || validation != nil) && (!sess.ready || sess.adminDraining || sess.nodeDraining || sess.telemetry.GetDiskRedline()) {
		return ErrNodeUnavailable
	}
	control := msg.GetCancel() != nil || msg.GetWorkUnitAck() != nil
	// Leave FIFO slots for ACK and cancellation, without letting Cancel overtake its Dispatch.
	if !control && len(sess.sendCh) >= 64 {
		return ErrSendQueueFull
	}
	select {
	case sess.sendCh <- msg:
		return nil
	default:
		// A stuck peer must reconnect to reconcile any commands it could not receive.
		sess.revokeReason = "control send queue exhausted"
		sess.cancel()
		return ErrSendQueueFull
	}
}

// Connect implements the node-initiated bidirectional gRPC control stream (ADR-0003).
func (s *Service) Connect(stream simulsysv1.NodeControlService_ConnectServer) error {
	p, ok := auth.PrincipalFromContext(stream.Context())
	if !ok || p.Type != auth.PrincipalNode {
		return status.Error(codes.PermissionDenied, "PRINCIPAL_ISOLATION_VIOLATION: expected NodePrincipal")
	}

	// 1. First message MUST be NodeHello.
	firstMsg, err := stream.Recv()
	if err != nil {
		return err
	}
	hello := firstMsg.GetHello()
	if hello == nil {
		return status.Error(codes.InvalidArgument, "first Connect message must be NodeHello")
	}
	if hello.GetNodeId() != "" && hello.GetNodeId() != p.NodeID.String() {
		return status.Error(codes.PermissionDenied, "node_id in NodeHello does not match authenticated Node Credential")
	}

	// 2. Load persistent node record and reject revoked nodes.
	dbNode, err := s.nodes.GetByID(stream.Context(), p.NodeID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return status.Error(codes.Unauthenticated, "unknown judge node")
		}
		return status.Errorf(codes.Internal, "load judge node: %v", err)
	}
	if dbNode.Status == store.NodeStatusRevoked {
		return status.Error(codes.Unauthenticated, "node credential has been revoked")
	}

	// 3. Persist static NodeHello metadata snapshot ONCE on handshake (NOT on 5s heartbeats!).
	now := s.clk.Now().UTC()
	capsJSON, _ := json.Marshal(hello.GetCapabilities())
	pluginsJSON, _ := json.Marshal(protoPluginsToViews(hello.GetPlugins()))
	poolCapJSON, _ := json.Marshal(protoPoolCapToView(hello.GetTotalCapacity()))
	// A revocation and a successful registration must have the same ordering in SQL and the hub.
	s.hub.lifecycle.Lock()
	if err := s.nodes.UpdateHelloSnapshot(stream.Context(), p.NodeID, strings.TrimSpace(hello.GetNodeName()), capsJSON, pluginsJSON, poolCapJSON, now); err != nil {
		s.hub.lifecycle.Unlock()
		if errors.Is(err, store.ErrNotFound) {
			return status.Error(codes.Unauthenticated, "node credential has been revoked")
		}
		return status.Errorf(codes.Internal, "persist node hello snapshot: %v", err)
	}

	// 4. Register live session in hub (replacing any stale stream for the same node_id).
	sessCtx, sessCancel := context.WithCancel(stream.Context())
	defer sessCancel()

	nodeName := strings.TrimSpace(hello.GetNodeName())
	if nodeName == "" {
		nodeName = dbNode.Name
	}

	var totalCap *simulsysv1.PoolCapacity
	if hello.GetTotalCapacity() != nil {
		totalCap = proto.Clone(hello.GetTotalCapacity()).(*simulsysv1.PoolCapacity)
	} else {
		totalCap = &simulsysv1.PoolCapacity{}
	}
	var availCreds *simulsysv1.PoolCredits
	if hello.GetAvailableCredits() != nil {
		availCreds = proto.Clone(hello.GetAvailableCredits()).(*simulsysv1.PoolCredits)
	} else {
		availCreds = &simulsysv1.PoolCredits{
			LightweightSlots:       totalCap.LightweightSlots,
			IsolatedSingleSlots:    totalCap.IsolatedSingleSlots,
			IsolatedSingleMemoryMb: totalCap.IsolatedSingleMemoryMb,
			HeavyParallelCpuCores:  totalCap.HeavyParallelCpuCores,
			HeavyParallelMemoryMb:  totalCap.HeavyParallelMemoryMb,
		}
	}
	pluginsCopy := make([]*simulsysv1.PluginInfo, 0, len(hello.GetPlugins()))
	for _, pi := range hello.GetPlugins() {
		pluginsCopy = append(pluginsCopy, proto.Clone(pi).(*simulsysv1.PluginInfo))
	}

	sess := &nodeSession{
		nodeID:           p.NodeID,
		nodeName:         nodeName,
		ctx:              sessCtx,
		cancel:           sessCancel,
		sendCh:           make(chan *simulsysv1.PanelToNodeMessage, 128),
		connectedAt:      now,
		lastHeartbeat:    now,
		capabilities:     append([]string(nil), hello.GetCapabilities()...),
		plugins:          pluginsCopy,
		totalCapacity:    totalCap,
		availableCredits: availCreds,
		activeLeaseIDs:   append([]string(nil), hello.GetInflightLeaseIds()...),
		nodeDraining:     hello.GetDraining(),
		adminDraining:    dbNode.Status == store.NodeStatusDraining,
	}

	s.hub.mu.Lock()
	if s.hub.shuttingDown {
		s.hub.mu.Unlock()
		s.hub.lifecycle.Unlock()
		return status.Error(codes.Unavailable, "panel shutting down")
	}
	if prev, exists := s.hub.sessions[p.NodeID]; exists {
		prev.revokeReason = "replaced by newer Connect stream"
		prev.cancel()
		s.hub.failPendingValidationsLocked(prev)
	}
	s.hub.sessions[p.NodeID] = sess
	hooks := s.hub.hooks
	s.hub.mu.Unlock()

	defer func() {
		s.hub.lifecycle.Lock()
		defer s.hub.lifecycle.Unlock()
		s.hub.mu.Lock()
		current := s.hub.sessions[p.NodeID] == sess
		if current {
			delete(s.hub.sessions, p.NodeID)
			s.hub.failPendingValidationsLocked(sess)
		}
		onDisc := s.hub.hooks.OnNodeDisconnected
		shuttingDown := s.hub.shuttingDown
		s.hub.mu.Unlock()
		if current && onDisc != nil && !shuttingDown {
			onDisc(p.NodeID)
		}
	}()

	// 5. Run optional reconciliation hook and send PanelWelcome.
	var keepIDs, cancelIDs []string
	if hooks.OnNodeHello != nil {
		keepIDs, cancelIDs = hooks.OnNodeHello(sessCtx, p.NodeID, hello)
	}
	s.hub.lifecycle.Unlock()
	welcome := &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Welcome{
			Welcome: &simulsysv1.PanelWelcome{
				KeepLeaseIds:        keepIDs,
				CancelLeaseIds:      cancelIDs,
				LeaseTtlMs:          DefaultLeaseTTL.Milliseconds(),
				HeartbeatIntervalMs: DefaultHeartbeatInterval.Milliseconds(),
			},
		},
	}
	if err := stream.Send(welcome); err != nil {
		return err
	}
	s.hub.mu.Lock()
	sess.ready = true
	s.hub.mu.Unlock()
	if hooks.OnNodeReady != nil {
		hooks.OnNodeReady()
	}

	// 6. Dedicated outbound writer goroutine (guarantees single-writer gRPC safety).
	sendErrCh := make(chan error, 1)
	go func() {
		for {
			select {
			case <-sessCtx.Done():
				return
			case msg := <-sess.sendCh:
				if err := stream.Send(msg); err != nil {
					select {
					case sendErrCh <- err:
					default:
					}
					return
				}
			}
		}
	}()

	// 7. Dedicated inbound reader goroutine so sessCtx cancellation (Revoke) unblocks Connect immediately.
	type recvItem struct {
		msg *simulsysv1.NodeToPanelMessage
		err error
	}
	recvCh := make(chan recvItem, 1)
	go func() {
		for {
			msg, err := stream.Recv()
			select {
			case recvCh <- recvItem{msg: msg, err: err}:
			case <-sessCtx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()

	// 8. Main bidirectional stream loop (zero DB writes on steady-state heartbeats!).
	for {
		select {
		case <-sessCtx.Done():
			s.hub.mu.RLock()
			reason := sess.revokeReason
			s.hub.mu.RUnlock()
			if reason == "revoked" {
				return status.Error(codes.Unauthenticated, "node credential revoked")
			}
			if stream.Context().Err() != nil {
				return stream.Context().Err()
			}
			return status.Error(codes.Aborted, reason)

		case err := <-sendErrCh:
			return err

		case item := <-recvCh:
			if item.err != nil {
				if errors.Is(item.err, io.EOF) {
					return nil
				}
				return item.err
			}
			s.handleInboundMessage(sess, item.msg)
		}
	}
}

func (s *Service) handleInboundMessage(sess *nodeSession, msg *simulsysv1.NodeToPanelMessage) {
	if msg == nil || sess.ctx.Err() != nil {
		return
	}
	switch payload := msg.Payload.(type) {
	case *simulsysv1.NodeToPanelMessage_Heartbeat:
		hb := payload.Heartbeat
		if hb == nil {
			return
		}
		now := s.clk.Now().UTC()
		s.hub.mu.Lock()
		sess.lastHeartbeat = now
		sess.heartbeatCnt++
		if hb.GetAvailableCredits() != nil {
			sess.availableCredits = proto.Clone(hb.GetAvailableCredits()).(*simulsysv1.PoolCredits)
		}
		sess.activeLeaseIDs = append([]string(nil), hb.GetActiveLeaseIds()...)
		if hb.GetTelemetry() != nil {
			sess.telemetry = proto.Clone(hb.GetTelemetry()).(*simulsysv1.NodeTelemetry)
			if hb.GetTelemetry().GetHasPluginsUpdate() || len(hb.GetTelemetry().GetPlugins()) > 0 {
				pluginsCopy := make([]*simulsysv1.PluginInfo, 0, len(hb.GetTelemetry().GetPlugins()))
				for _, pi := range hb.GetTelemetry().GetPlugins() {
					pluginsCopy = append(pluginsCopy, proto.Clone(pi).(*simulsysv1.PluginInfo))
				}
				sess.plugins = pluginsCopy
			}
			if hb.GetTelemetry().GetHasCapabilitiesUpdate() || len(hb.GetTelemetry().GetCapabilities()) > 0 {
				sess.capabilities = append([]string(nil), hb.GetTelemetry().GetCapabilities()...)
			}
		}
		onHB := s.hub.hooks.OnHeartbeat
		s.hub.mu.Unlock()
		if onHB != nil {
			onHB(sess.nodeID, hb)
		}

	case *simulsysv1.NodeToPanelMessage_Progress:
		s.hub.mu.RLock()
		onProg := s.hub.hooks.OnWorkUnitProgress
		s.hub.mu.RUnlock()
		if onProg != nil && payload.Progress != nil {
			onProg(sess.nodeID, payload.Progress)
		}

	case *simulsysv1.NodeToPanelMessage_Completed:
		s.hub.mu.RLock()
		onComp := s.hub.hooks.OnWorkUnitCompleted
		s.hub.mu.RUnlock()
		if onComp != nil && payload.Completed != nil {
			onComp(sess.ctx, sess.nodeID, payload.Completed)
		}

	case *simulsysv1.NodeToPanelMessage_ValidateResp:
		if payload.ValidateResp != nil {
			s.deliverValidateResponse(sess, payload.ValidateResp)
		}
		s.hub.mu.RLock()
		onVal := s.hub.hooks.OnValidateProblemResponse
		s.hub.mu.RUnlock()
		if onVal != nil && payload.ValidateResp != nil {
			onVal(sess.nodeID, payload.ValidateResp)
		}
	}
}

// ListNodes returns all enrolled Judge Nodes enriched with live in-memory 3-pool capacity, telemetry, and red flags.
func (s *Service) ListNodes(ctx context.Context) ([]NodeView, error) {
	dbNodes, err := s.nodes.ListAll(ctx)
	if err != nil {
		return nil, err
	}

	s.hub.mu.RLock()
	live := make(map[uuid.UUID]LiveNodeSnapshot, len(s.hub.sessions))
	for id, sess := range s.hub.sessions {
		live[id] = sess.snapshotLocked()
	}
	s.hub.mu.RUnlock()

	views := make([]NodeView, 0, len(dbNodes))
	for _, n := range dbNodes {
		views = append(views, buildNodeView(n, live))
	}
	return views, nil
}

// SetNodeDraining toggles a non-revoked Judge Node between active and draining and appends an Audit Log entry.
func (s *Service) SetNodeDraining(ctx context.Context, actor *auth.Principal, nodeID uuid.UUID, draining bool, ip string) (NodeView, error) {
	newStatus := store.NodeStatusActive
	if draining {
		newStatus = store.NodeStatusDraining
	}
	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)

	var updated store.JudgeNode
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		updated, err = s.nodes.UpdateStatusTx(ctx, tx, nodeID, newStatus, now)
		if err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionNodeDrainingSet,
			TargetType:  "judge_node",
			TargetID:    nodeID.String(),
			Metadata: map[string]any{
				"node_name": updated.Name,
				"draining":  draining,
				"status":    newStatus,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return NodeView{}, ErrNodeNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return NodeView{}, ErrNodeRevoked
		}
		return NodeView{}, err
	}

	s.hub.mu.Lock()
	live := make(map[uuid.UUID]LiveNodeSnapshot)
	if sess, ok := s.hub.sessions[nodeID]; ok {
		sess.adminDraining = draining
		live[nodeID] = sess.snapshotLocked()
	}
	s.hub.mu.Unlock()

	return buildNodeView(updated, live), nil
}

// RevokeNode revokes a Judge Node's credential in PostgreSQL, appends an Audit Log entry,
// and IMMEDIATELY disconnects any active gRPC Connect stream for that node.
func (s *Service) RevokeNode(ctx context.Context, actor *auth.Principal, nodeID uuid.UUID, ip string) (NodeView, error) {
	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)

	s.hub.lifecycle.Lock()
	defer s.hub.lifecycle.Unlock()

	var revoked store.JudgeNode
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		var err error
		revoked, err = s.nodes.RevokeTx(ctx, tx, nodeID, now)
		if err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionNodeCredentialRevoked,
			TargetType:  "judge_node",
			TargetID:    nodeID.String(),
			Metadata: map[string]any{
				"node_name": revoked.Name,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return NodeView{}, ErrNodeNotFound
		}
		return NodeView{}, err
	}

	// Detach and fence immediately; the old stream's deferred cleanup will no longer own it.
	s.hub.mu.Lock()
	sess := s.hub.sessions[nodeID]
	if sess != nil {
		sess.revokeReason = "revoked"
		sess.cancel()
		delete(s.hub.sessions, nodeID)
		s.hub.failPendingValidationsLocked(sess)
	}
	onDisc := s.hub.hooks.OnNodeDisconnected
	shuttingDown := s.hub.shuttingDown
	s.hub.mu.Unlock()
	if sess != nil && onDisc != nil && !shuttingDown {
		onDisc(nodeID)
	}

	return buildNodeView(revoked, nil), nil
}

// OpsStatus aggregates live in-memory cluster capacity and the 5 operational red-flag alerts.
func (s *Service) OpsStatus(ctx context.Context) (OpsStatusSummary, error) {
	nodes, err := s.ListNodes(ctx)
	if err != nil {
		return OpsStatusSummary{}, err
	}

	summary := OpsStatusSummary{
		Queues: map[string]QueueClassStatus{
			store.ExecutionClassLightweight:    {},
			store.ExecutionClassIsolatedSingle: {},
			store.ExecutionClassHeavyParallel:  {},
		},
		BlobGC: BlobGCStatus{
			LastOutcome: "never",
		},
		RedFlags: OpsRedFlags{
			DiskRedlineNodes:      []string{},
			SidecarUnhealthyNodes: []string{},
			OpenCircuitPlugins:    []string{},
			OfflineActiveNodes:    []string{},
		},
	}

	for _, n := range nodes {
		if n.Status == store.NodeStatusRevoked {
			summary.RevokedNodes++
			continue
		}
		if n.Draining {
			summary.DrainingNodes++
		}
		if !n.Online {
			summary.OfflineNodes++
			if n.Status == store.NodeStatusActive {
				summary.RedFlags.OfflineActiveNodes = append(summary.RedFlags.OfflineActiveNodes, n.ID.String())
			}
			continue
		}
		summary.OnlineNodes++
		summary.TotalCapacity.LightweightSlots += n.TotalCapacity.LightweightSlots
		summary.TotalCapacity.IsolatedSingleSlots += n.TotalCapacity.IsolatedSingleSlots
		summary.TotalCapacity.IsolatedSingleMemoryMB += n.TotalCapacity.IsolatedSingleMemoryMB
		summary.TotalCapacity.HeavyParallelCPUCores += n.TotalCapacity.HeavyParallelCPUCores
		summary.TotalCapacity.HeavyParallelMemoryMB += n.TotalCapacity.HeavyParallelMemoryMB

		summary.AvailableCredits.LightweightSlots += n.AvailableCredits.LightweightSlots
		summary.AvailableCredits.IsolatedSingleSlots += n.AvailableCredits.IsolatedSingleSlots
		summary.AvailableCredits.IsolatedSingleMemoryMB += n.AvailableCredits.IsolatedSingleMemoryMB
		summary.AvailableCredits.HeavyParallelCPUCores += n.AvailableCredits.HeavyParallelCPUCores
		summary.AvailableCredits.HeavyParallelMemoryMB += n.AvailableCredits.HeavyParallelMemoryMB

		if n.Telemetry != nil {
			if n.Telemetry.DiskRedline {
				summary.RedFlags.DiskRedlineNodes = append(summary.RedFlags.DiskRedlineNodes, n.ID.String())
			}
			if !n.Telemetry.SidecarHealthy {
				summary.RedFlags.SidecarUnhealthyNodes = append(summary.RedFlags.SidecarUnhealthyNodes, n.ID.String())
			}
		}
		for _, p := range n.Plugins {
			if strings.EqualFold(p.CircuitState, "open") {
				summary.RedFlags.OpenCircuitPlugins = append(summary.RedFlags.OpenCircuitPlugins, fmt.Sprintf("%s:%s@%s", n.ID.String(), p.PluginID, p.Version))
			}
		}
	}

	s.hub.mu.RLock()
	counter := s.hub.unmatchableCount
	queueFn := s.hub.queueStatusFn
	gcFn := s.hub.blobGCStatusFn
	storageDir := s.hub.storageDir
	minFreeBytes := s.hub.minFreeStorage
	minFreePct := s.hub.minFreePercent
	freeDiskFn := s.hub.freeDiskFn
	s.hub.mu.RUnlock()
	if counter != nil {
		count, err := counter(ctx)
		if err != nil {
			return OpsStatusSummary{}, err
		}
		summary.RedFlags.UnmatchableWorkUnits = count
	}
	if queueFn != nil {
		for cls, st := range queueFn() {
			summary.Queues[cls] = st
		}
	}
	if gcFn != nil {
		summary.BlobGC = gcFn()
		if summary.BlobGC.LastOutcome == "" {
			summary.BlobGC.LastOutcome = "never"
		}
		summary.RedFlags.BlobGCFailing = summary.BlobGC.ConsecutiveFailures >= 2
	}
	if freeDiskFn != nil && storageDir != "" {
		st, err := freeDiskFn(storageDir)
		if err != nil {
			summary.RedFlags.PanelStorageLowSpace = true
		} else {
			summary.StorageFreeBytes = st.FreeBytes
			summary.StorageFreePercent = st.FreePercent()
			lowBytes := minFreeBytes > 0 && st.FreeBytes < minFreeBytes
			lowPct := minFreePct > 0 && summary.StorageFreePercent < minFreePct
			summary.RedFlags.PanelStorageLowSpace = lowBytes || lowPct
		}
	}

	return summary, nil
}

// CapabilitiesSummary returns a read-only union of capabilities and plugins advertised by online non-draining nodes.
func (s *Service) CapabilitiesSummary() CapabilitiesSummary {
	snaps := s.OnlineNodes()
	capSet := make(map[string]struct{})
	pluginSet := make(map[string]PluginInfoView)
	online := 0

	for _, sn := range snaps {
		online++
		for _, c := range sn.Capabilities {
			capSet[c] = struct{}{}
		}
		for _, p := range protoPluginsToViews(sn.Plugins) {
			key := p.PluginID + "@" + p.Version
			pluginSet[key] = p
		}
	}

	caps := make([]string, 0, len(capSet))
	for c := range capSet {
		caps = append(caps, c)
	}
	sort.Strings(caps)

	plugins := make([]PluginInfoView, 0, len(pluginSet))
	for _, p := range pluginSet {
		plugins = append(plugins, p)
	}
	sort.Slice(plugins, func(i, j int) bool {
		if plugins[i].PluginID != plugins[j].PluginID {
			return plugins[i].PluginID < plugins[j].PluginID
		}
		return plugins[i].Version < plugins[j].Version
	})

	return CapabilitiesSummary{
		OnlineNodeCount: online,
		Capabilities:    caps,
		Plugins:         plugins,
	}
}

func buildNodeView(n store.JudgeNode, live map[uuid.UUID]LiveNodeSnapshot) NodeView {
	view := NodeView{
		ID:           n.ID,
		Name:         n.Name,
		Status:       n.Status,
		Draining:     n.Status == store.NodeStatusDraining,
		Capabilities: []string{},
		Plugins:      []PluginInfoView{},
		LastSeenAt:   n.LastSeenAt,
		RevokedAt:    n.RevokedAt,
		RedFlags:     []string{},
		CreatedAt:    n.CreatedAt,
	}

	_ = json.Unmarshal(n.CapabilitiesJSON, &view.Capabilities)
	_ = json.Unmarshal(n.PluginsJSON, &view.Plugins)
	_ = json.Unmarshal(n.PoolCapacityJSON, &view.TotalCapacity)

	if live != nil {
		if snap, ok := live[n.ID]; ok {
			view.Online = true
			view.Draining = snap.Draining
			view.Capabilities = append([]string(nil), snap.Capabilities...)
			view.Plugins = protoPluginsToViews(snap.Plugins)
			view.TotalCapacity = protoPoolCapToView(snap.TotalCapacity)
			view.AvailableCredits = protoPoolCreditsToView(snap.AvailableCredits)
			view.ActiveLeaseCount = len(snap.ActiveLeaseIDs)
			view.HeartbeatCount = snap.HeartbeatCount
			hbTime := snap.LastHeartbeatAt
			view.LastHeartbeatAt = &hbTime
			if snap.Telemetry != nil {
				tel := &NodeTelemetryView{
					CPUUtilization:    snap.Telemetry.GetCpuUtilization(),
					MemoryUtilization: snap.Telemetry.GetMemoryUtilization(),
					FreeDiskBytes:     snap.Telemetry.GetFreeDiskBytes(),
					DiskWatermark:     snap.Telemetry.GetDiskWatermark(),
					DiskRedline:       snap.Telemetry.GetDiskRedline(),
					SidecarHealthy:    snap.Telemetry.GetSidecarHealthy(),
					Plugins:           protoPluginsToViews(snap.Telemetry.GetPlugins()),
				}
				view.Telemetry = tel
				if tel.DiskRedline {
					view.RedFlags = append(view.RedFlags, "disk_redline")
				}
				if !tel.SidecarHealthy {
					view.RedFlags = append(view.RedFlags, "sidecar_unhealthy")
				}
			}
			for _, pi := range view.Plugins {
				if strings.EqualFold(pi.CircuitState, "open") {
					view.RedFlags = append(view.RedFlags, "plugin_circuit_open:"+pi.PluginID)
				}
			}
		}
	}

	if !view.Online && n.Status == store.NodeStatusActive {
		view.RedFlags = append(view.RedFlags, "node_offline")
	}
	return view
}

func protoPoolCapToView(c *simulsysv1.PoolCapacity) PoolCapacityView {
	if c == nil {
		return PoolCapacityView{}
	}
	return PoolCapacityView{
		LightweightSlots:       c.GetLightweightSlots(),
		IsolatedSingleSlots:    c.GetIsolatedSingleSlots(),
		IsolatedSingleMemoryMB: c.GetIsolatedSingleMemoryMb(),
		HeavyParallelCPUCores:  c.GetHeavyParallelCpuCores(),
		HeavyParallelMemoryMB:  c.GetHeavyParallelMemoryMb(),
	}
}

func protoPoolCreditsToView(c *simulsysv1.PoolCredits) PoolCreditsView {
	if c == nil {
		return PoolCreditsView{}
	}
	return PoolCreditsView{
		LightweightSlots:       c.GetLightweightSlots(),
		IsolatedSingleSlots:    c.GetIsolatedSingleSlots(),
		IsolatedSingleMemoryMB: c.GetIsolatedSingleMemoryMb(),
		HeavyParallelCPUCores:  c.GetHeavyParallelCpuCores(),
		HeavyParallelMemoryMB:  c.GetHeavyParallelMemoryMb(),
	}
}

func protoPluginsToViews(in []*simulsysv1.PluginInfo) []PluginInfoView {
	out := make([]PluginInfoView, 0, len(in))
	for _, p := range in {
		if p == nil {
			continue
		}
		out = append(out, PluginInfoView{
			PluginID:         p.GetPluginId(),
			Version:          p.GetVersion(),
			PluginAPIVersion: p.GetPluginApiVersion(),
			ExecutionMode:    p.GetExecutionMode(),
			CircuitState:     p.GetCircuitState(),
			LastErrorCode:    p.GetLastErrorCode(),
		})
	}
	return out
}
