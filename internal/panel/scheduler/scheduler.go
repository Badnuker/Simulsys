package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/dataplane"
	"simulsys/internal/panel/evaluation"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/shared/uuidv7"
)

const (
	// MaxInlineReportBytes is the hard inline JSONB cap for evaluation_reports.report_json (4 MiB).
	MaxInlineReportBytes = 4 * 1024 * 1024
	// MaxDiagnosticSummaryBytes is the hard JSONB cap for work_units.diagnostic_summary_json (16 KiB).
	MaxDiagnosticSummaryBytes = 16 * 1024
	// DefaultWorkUnitDataTokenTTL is the short-lived scoped data-plane token lifetime for a dispatched Work Unit.
	DefaultWorkUnitDataTokenTTL = 10 * time.Minute
	// DefaultSingleShotTimeoutMs is the default lightweight single-shot execution timeout budget.
	DefaultSingleShotTimeoutMs = int64(30_000)
	// MaxReportArtifactUploadBytes is the upper bound for node artifact uploads per Work Unit.
	MaxReportArtifactUploadBytes = 64 * 1024 * 1024
)

// DiagnosticSummary is the structured sanitized failure summary persisted on work_units (<= 16KB).
type DiagnosticSummary struct {
	EvaluationID  string              `json:"evaluation_id"`
	ErrorCategory string              `json:"error_category"`
	Message       string              `json:"message"`
	Details       any                 `json:"details,omitempty"`
	NodeID        string              `json:"node_id,omitempty"`
	LeaseID       string              `json:"lease_id,omitempty"`
	AttemptNo     int                 `json:"attempt_no,omitempty"`
	Overflow      bool                `json:"overflow,omitempty"`
	StderrTail    string              `json:"stderr_tail,omitempty"`
	Attempts      []DiagnosticAttempt `json:"attempts,omitempty"`
}

// DiagnosticAttempt records a single Work Unit dispatch attempt inside DiagnosticSummary.
type DiagnosticAttempt struct {
	AttemptNo     int       `json:"attempt_no"`
	NodeID        string    `json:"node_id,omitempty"`
	LeaseID       string    `json:"lease_id,omitempty"`
	ErrorCategory string    `json:"error_category,omitempty"`
	Message       string    `json:"message,omitempty"`
	RecordedAt    time.Time `json:"recorded_at"`
}

type workLease struct {
	workUnitID   uuid.UUID
	evaluationID uuid.UUID
	parentEvalID *uuid.UUID
	nodeID       uuid.UUID
	pluginID     string
	stageID      string
	unitID       string
	kind         string
	deadline     time.Time
	reconciling  bool
	expiryCause  string
	class        simulsysv1.ExecutionClass
	reserved     *simulsysv1.ResourceBudget
}

// QueueClassStats summarizes in-memory queued Work Units for one Execution Class.
type QueueClassStats struct {
	Depth             int
	OldestWaitSeconds float64
}

// MetricsObserver receives low-cardinality scheduling and evaluation completion observations.
type MetricsObserver interface {
	ObserveQueueWait(executionClass string, wait time.Duration)
	RecordEvaluation(pluginID, verdict string, duration time.Duration)
}

type queuedWorkMeta struct {
	evaluationID     uuid.UUID
	executionClass   string
	queuedAt         time.Time
	unmatchableSince *time.Time
}

// NodeControl is the narrow seam between Scheduler and Judge Node control-plane transport.
// Production binds *controlplane.Service; tests can inject an in-memory fake adapter.
type NodeControl interface {
	OnlineNodes() []controlplane.LiveNodeSnapshot
	GetLiveNode(nodeID uuid.UUID) (controlplane.LiveNodeSnapshot, bool)
	NodeOnline(nodeID uuid.UUID) bool
	SendToNode(nodeID uuid.UUID, msg *simulsysv1.PanelToNodeMessage) error
}

// Scheduler coordinates two-step hard-filtered Work Unit dispatch, Write-Ahead Lease persistence,
// scoped sim_data_* token minting, dual-side output invariant validation, and Commit-Before-ACK
// terminal persistence over NodeControlService.
type Scheduler struct {
	pool               *pgxpool.Pool
	lifecycle          *evaluation.Lifecycle
	audit              *auth.AuditService
	events             auth.EventBroker
	nodeControl        NodeControl
	dataTokens         *dataplane.TokenEngine
	dataBaseURLFn      func() string
	blobService        *blobstore.Service
	unmatchableTimeout time.Duration
	evaluations        *store.EvaluationStore
	workUnits          *store.WorkUnitStore
	problems           *store.ProblemStore
	plugins            *store.PluginStore
	clk                clock.Clock
	logger             *slog.Logger

	mu              sync.Mutex
	leases          *leaseBook
	pendingEnqueues map[uuid.UUID]struct{} // committed IDs not yet loaded
	liveProgress    *liveProgressTracker
	wakeCh          chan struct{}
	queueMetaMu     sync.RWMutex
	queueMeta       map[uuid.UUID]queuedWorkMeta
	metricsObs      MetricsObserver
	dispatchMu      sync.Mutex
	queue           map[uuid.UUID]*queuedWork // owned by dispatchMu
	dispatchOrder   []*queuedWork
	fairness        FairnessCursor
	nextPrune       time.Time
}

// New constructs a core Panel Scheduler.
func New(
	pool *pgxpool.Pool,
	lifecycle *evaluation.Lifecycle,
	audit *auth.AuditService,
	nodeControl NodeControl,
	dataTokens *dataplane.TokenEngine,
	dataBaseURLFn func() string,
	clk clock.Clock,
	logger *slog.Logger,
) *Scheduler {
	if clk == nil {
		clk = clock.NewReal()
	}
	if logger == nil {
		logger = slog.Default()
	}
	if lifecycle == nil {
		lifecycle = evaluation.NewLifecycle(pool, nil)
	}
	return &Scheduler{
		pool:               pool,
		lifecycle:          lifecycle,
		audit:              audit,
		nodeControl:        nodeControl,
		dataTokens:         dataTokens,
		dataBaseURLFn:      dataBaseURLFn,
		evaluations:        store.NewEvaluationStore(pool),
		workUnits:          store.NewWorkUnitStore(pool),
		problems:           store.NewProblemStore(pool),
		plugins:            store.NewPluginStore(pool),
		clk:                clk,
		logger:             logger,
		leases:             newLeaseBook(),
		pendingEnqueues:    make(map[uuid.UUID]struct{}),
		liveProgress:       newLiveProgressTracker(),
		queueMeta:          make(map[uuid.UUID]queuedWorkMeta),
		queue:              make(map[uuid.UUID]*queuedWork),
		unmatchableTimeout: 10 * time.Minute,
		wakeCh:             make(chan struct{}, 1),
	}
}

// SetEventBroker wires the in-memory live EventBroker for zero-DB-write Evaluation progress/state notifications.
func (s *Scheduler) SetEventBroker(broker auth.EventBroker) {
	s.mu.Lock()
	s.events = broker
	s.mu.Unlock()
}

func (s *Scheduler) publishEvaluationEvent(evalID uuid.UUID, kind string) {
	if s == nil || evalID == uuid.Nil {
		return
	}
	s.mu.Lock()
	broker := s.events
	s.mu.Unlock()
	if broker == nil {
		return
	}
	broker.Publish(auth.EvaluationEventTopic(evalID), []byte(kind))
}

// SetMetricsObserver attaches a low-cardinality metrics sink for queue wait and evaluation completion.
func (s *Scheduler) SetMetricsObserver(obs MetricsObserver) {
	s.queueMetaMu.Lock()
	s.metricsObs = obs
	s.queueMetaMu.Unlock()
}

func (s *Scheduler) metricsObserver() MetricsObserver {
	s.queueMetaMu.RLock()
	obs := s.metricsObs
	s.queueMetaMu.RUnlock()
	return obs
}

func (s *Scheduler) setQueuedWork(candidate store.DispatchCandidate) {
	s.queue[candidate.ID] = &queuedWork{DispatchCandidate: candidate}
	var unmatchable *time.Time
	if candidate.UnmatchableSince != nil {
		t := *candidate.UnmatchableSince
		unmatchable = &t
	}
	s.queueMetaMu.Lock()
	s.queueMeta[candidate.ID] = queuedWorkMeta{
		evaluationID:     candidate.EvaluationID,
		executionClass:   candidate.ExecutionClass,
		queuedAt:         candidate.UpdatedAt,
		unmatchableSince: unmatchable,
	}
	s.queueMetaMu.Unlock()
}

func (s *Scheduler) deleteQueuedWork(id uuid.UUID) {
	delete(s.queue, id)
	s.queueMetaMu.Lock()
	delete(s.queueMeta, id)
	s.queueMetaMu.Unlock()
}

func (s *Scheduler) updateQueuedUnmatchable(id uuid.UUID, since *time.Time) {
	s.queueMetaMu.Lock()
	if meta, ok := s.queueMeta[id]; ok {
		if since != nil {
			t := *since
			meta.unmatchableSince = &t
		} else {
			meta.unmatchableSince = nil
		}
		s.queueMeta[id] = meta
	}
	s.queueMetaMu.Unlock()
}

// QueueSnapshot returns real-time in-memory queue depth and oldest wait seconds for all 3 Execution Classes.
func (s *Scheduler) QueueSnapshot() map[string]QueueClassStats {
	now := s.clk.Now().UTC()
	out := map[string]QueueClassStats{
		store.ExecutionClassLightweight:    {},
		store.ExecutionClassIsolatedSingle: {},
		store.ExecutionClassHeavyParallel:  {},
	}
	s.queueMetaMu.RLock()
	for _, meta := range s.queueMeta {
		cls := meta.executionClass
		if _, ok := out[cls]; !ok {
			cls = store.ExecutionClassLightweight
		}
		st := out[cls]
		st.Depth++
		waitSec := now.Sub(meta.queuedAt).Seconds()
		if waitSec < 0 {
			waitSec = 0
		}
		if waitSec > st.OldestWaitSeconds {
			st.OldestWaitSeconds = waitSec
		}
		out[cls] = st
	}
	s.queueMetaMu.RUnlock()
	return out
}

// PendingUnmatchableEvaluations returns the number of distinct Evaluations currently queued with no compatible online Judge Node.
func (s *Scheduler) PendingUnmatchableEvaluations() int {
	s.queueMetaMu.RLock()
	defer s.queueMetaMu.RUnlock()
	seen := make(map[uuid.UUID]struct{})
	for _, meta := range s.queueMeta {
		if meta.unmatchableSince != nil {
			seen[meta.evaluationID] = struct{}{}
		}
	}
	return len(seen)
}

// StreamHooks returns controlplane.StreamHooks wiring node connect, heartbeat, completion, and disconnect
// events into the Scheduler.
func (s *Scheduler) StreamHooks() controlplane.StreamHooks {
	return controlplane.StreamHooks{
		OnNodeHello:         s.reconcileHello,
		OnNodeReady:         s.Wake,
		OnHeartbeat:         s.renewNodeLeases,
		OnWorkUnitProgress:  s.fenceProgress,
		OnWorkUnitCompleted: s.HandleWorkUnitCompleted,
		OnNodeDisconnected:  s.expireNodeLeases,
	}
}

// Enqueue records the ID of a committed Queued Work Unit and wakes dispatch.
func (s *Scheduler) Enqueue(id uuid.UUID) {
	s.mu.Lock()
	s.pendingEnqueues[id] = struct{}{}
	s.mu.Unlock()
	s.Wake()
}

// Wake schedules a non-blocking dispatch pass.
func (s *Scheduler) Wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// Run runs the background dispatch loop until ctx is canceled.
func (s *Scheduler) Run(ctx context.Context) {
	// Restore loaded the durable backlog before startup accepted requests.
	s.DispatchOnce(ctx)

	ticker := s.clk.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wakeCh:
			s.DispatchOnce(ctx)
		case <-ticker.C():
			s.DispatchOnce(ctx)
		}
	}
}

// DispatchOnce processes changed IDs and the resident queue, writing each lease before sending it.
func (s *Scheduler) DispatchOnce(ctx context.Context) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()

	now := s.clk.Now().UTC()
	s.recoverExpired(ctx, now)
	if !now.Before(s.nextPrune) {
		if err := s.workUnits.PruneFinishedBefore(ctx, now.Add(-90*24*time.Hour)); err != nil {
			if ctx.Err() == nil {
				s.logger.Error("scheduler prune finished work units failed", "err", err)
			}
		} else {
			s.nextPrune = now.Add(24 * time.Hour)
		}
	}
	if !s.loadEnqueued(ctx) || len(s.queue) == 0 || ctx.Err() != nil {
		return
	}
	for _, candidate := range s.queue {
		s.dispatchOrder = append(s.dispatchOrder, candidate)
	}
	s.dispatchFairly(ctx, s.dispatchOrder, s.routingSnapshot(), now)
	clear(s.dispatchOrder)
	s.dispatchOrder = s.dispatchOrder[:0]
}

type queuedWork struct {
	store.DispatchCandidate
	route *revisionRoute
}

func (s *Scheduler) loadEnqueued(ctx context.Context) bool {
	const pageSize = 256
	s.mu.Lock()
	if len(s.pendingEnqueues) == 0 {
		s.mu.Unlock()
		return true
	}
	ids := make([]uuid.UUID, 0, len(s.pendingEnqueues))
	for id := range s.pendingEnqueues {
		ids = append(ids, id)
	}
	clear(s.pendingEnqueues)
	s.mu.Unlock()
	for len(ids) != 0 {
		n := min(pageSize, len(ids))
		candidates, err := s.workUnits.GetDispatchCandidates(ctx, ids[:n])
		if err != nil {
			s.mu.Lock()
			for _, id := range ids {
				s.pendingEnqueues[id] = struct{}{}
			}
			s.mu.Unlock()
			if ctx.Err() == nil {
				s.logger.Error("scheduler load enqueued Work Units", "err", err)
			}
			return false
		}
		for _, candidate := range candidates {
			s.setQueuedWork(candidate)
		}
		ids = ids[n:]
	}
	return true
}

func (s *Scheduler) tryDispatchWorkUnit(ctx context.Context, wu *queuedWork, routing *dispatchRouting, now time.Time) (bool, error) {
	if !isValidWorkUnitKind(wu.Kind) {
		return false, s.failQueuedWorkUnit(ctx, wu, now, failure{
			category: "UNSUPPORTED_EXECUTION_MODE", message: "The Work Unit execution mode is not activated.",
		})
	}
	route := wu.route
	if route == nil {
		route = routing.revisions[wu.RevisionID]
		if route == nil {
			rev, err := s.problems.GetRevision(ctx, wu.RevisionID)
			if err != nil {
				return false, fmt.Errorf("load problem revision %s: %w", wu.RevisionID, err)
			}
			caps, err := s.loadRequiredCapabilities(ctx, rev.PluginID, rev.PluginVersion)
			if err != nil {
				return false, err
			}
			route = &revisionRoute{revision: rev, capabilities: caps}
			routing.revisions[wu.RevisionID] = route
		}
		wu.route = route
	}
	rev := route.revision
	enabled, err := s.isPluginEnabled(ctx, routing, rev.PluginID, rev.PluginVersion)
	if err != nil {
		return false, err
	}
	if !enabled {
		return false, s.handleUnmatchable(ctx, wu, now)
	}
	execClass := executionClassToProto(wu.ExecutionClass)
	budget := defaultBudgetForClass(execClass)
	requiredCaps := route.capabilities
	var unitSpec stageddag.StageUnitSpec
	if wu.Kind == store.WorkUnitKindExecuteUnit {
		plan, err := s.loadEvaluationPlan(ctx, routing, wu.EvaluationID)
		if err != nil {
			return false, fmt.Errorf("load evaluation plan %s for %s/%s: %w", wu.EvaluationID, wu.StageID, wu.UnitID, err)
		}
		stageSpec, foundUnit, ok := plan.FindUnit(wu.StageID, wu.UnitID)
		if !ok {
			return false, s.failQueuedWorkUnit(ctx, wu, now, failure{
				category: "INVALID_PLUGIN_OUTPUT",
				message:  fmt.Sprintf("work unit %s/%s not found in persisted execution plan", wu.StageID, wu.UnitID),
			})
		}
		unitSpec = foundUnit
		budget = mergeUnitBudget(execClass, unitSpec.ResourceBudget)
		requiredCaps = mergeCapabilities(route.capabilities, stageSpec.RequiredCapabilities, unitSpec.RequiredCapabilities)
	}

	requirement := controlplane.DispatchRequirement{
		PluginID:             rev.PluginID,
		PluginVersion:        rev.PluginVersion,
		RequiredCapabilities: requiredCaps,
		ExecutionClass:       execClass,
		Budget:               budget,
	}
	filterRes := controlplane.SelectNode(routing.nodes, requirement, routing.reserved)
	if len(filterRes.CompatibleNodes) == 0 {
		return false, s.handleUnmatchable(ctx, wu, now)
	}
	if filterRes.SelectedNode == nil {
		if wu.UnmatchableSince != nil {
			return false, s.setUnmatchable(ctx, wu, nil)
		}
		return false, nil
	}

	targetNodeID := filterRes.SelectedNode.NodeID
	// A pass has stable queue and credit ordering; a newer hard stop must still prevent dispatch.
	if node, ok := s.nodeControl.GetLiveNode(targetNodeID); !ok ||
		controlplane.SelectNode([]controlplane.LiveNodeSnapshot{node}, requirement, routing.reserved).SelectedNode == nil {
		return false, nil
	}
	leaseID := uuidv7.NewAt(now)
	attemptNo := wu.AttemptNo + 1

	// Prepare kind-specific payload metadata before persisting the dispatch lease.
	var (
		resolvedInputs   map[string]*simulsysv1.ArtifactRef
		inputAllowedSHAs []string
		stageResultsJSON []byte
		artifactRefs     []*simulsysv1.ArtifactRef
	)
	switch wu.Kind {
	case store.WorkUnitKindExecuteUnit:
		resolvedInputs, inputAllowedSHAs, err = s.resolveUnitInputs(ctx, wu.EvaluationID, unitSpec)
		if err != nil {
			return false, fmt.Errorf("resolve input_artifacts for %s/%s: %w", wu.StageID, wu.UnitID, err)
		}
	case store.WorkUnitKindAggregate:
		stageResultsJSON, artifactRefs, err = s.buildAggregateDispatchPayload(ctx, routing, wu.EvaluationID)
		if err != nil {
			return false, fmt.Errorf("build aggregate payload for %s: %w", wu.EvaluationID, err)
		}
	}

	// Write-Ahead Lease persistence BEFORE sending DispatchWorkUnit!
	var sub store.Submission
	var lockedEval store.Evaluation
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		lockedSub, ev, err := s.lifecycle.LockTx(ctx, tx, wu.SubmissionID, wu.EvaluationID)
		if err != nil {
			return err
		}
		if !evaluation.ExecutionOpen(ev.Status) {
			return store.ErrConflict
		}
		enabled, err := s.plugins.LockDispatchableTx(ctx, tx, rev.PluginID, rev.PluginVersion)
		if err != nil || !enabled {
			return err
		}
		sub = lockedSub
		lockedEval = ev
		if err := s.workUnits.MarkDispatchedTx(ctx, tx, wu.ID, targetNodeID, attemptNo, leaseID, now); err != nil {
			return err
		}
		return s.lifecycle.MarkRunningTx(ctx, tx, lockedSub, ev, now)
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			s.deleteQueuedWork(wu.ID)
			return false, nil
		}
		return false, fmt.Errorf("write-ahead persist dispatch: %w", err)
	}
	if sub.ID == uuid.Nil {
		routing.pluginEnabled[pluginKey(rev.PluginID, rev.PluginVersion)] = false
		return false, s.handleUnmatchable(ctx, wu, now)
	}
	s.deleteQueuedWork(wu.ID)
	if obs := s.metricsObserver(); obs != nil {
		obs.ObserveQueueWait(wu.ExecutionClass, now.Sub(wu.UpdatedAt))
	}
	s.publishEvaluationEvent(wu.EvaluationID, "running")
	if lockedEval.ParentEvaluationID != nil {
		s.publishEvaluationEvent(*lockedEval.ParentEvaluationID, "state")
	}

	lease := workLease{
		workUnitID: wu.ID, evaluationID: wu.EvaluationID, parentEvalID: lockedEval.ParentEvaluationID, nodeID: targetNodeID,
		pluginID: rev.PluginID,
		stageID:  wu.StageID, unitID: wu.UnitID, kind: wu.Kind,
		deadline: s.clk.Now().Add(controlplane.DefaultLeaseTTL), class: execClass, reserved: budget,
	}
	s.leases.Register(leaseID.String(), lease)
	routing.reserve(lease)
	// Mint short-lived scoped sim_data_* token strictly bound to this node, dataset_digest, and unit attachments/inputs.
	var datasetDigest string
	if rev.DatasetDigest != nil {
		datasetDigest = *rev.DatasetDigest
	}
	effectiveAnswerPayload := sub.AnswerPayloadJSON
	if len(lockedEval.MemberAnswerPayloadJSON) > 0 {
		effectiveAnswerPayload = lockedEval.MemberAnswerPayloadJSON
	}
	allowedSHAs := mergeCapabilities(
		extractAnswerAttachmentSHA256s(sub.AnswerPayloadJSON),
		extractAnswerAttachmentSHA256s(effectiveAnswerPayload),
		inputAllowedSHAs,
	)
	var dataToken, dataBaseURL string
	if s.dataBaseURLFn != nil {
		dataBaseURL = s.dataBaseURLFn()
	}
	if s.dataTokens != nil {
		maxUploadBytes := int64(MaxReportArtifactUploadBytes)
		if s.blobService != nil {
			q := s.blobService.Quotas()
			if wu.Kind == store.WorkUnitKindExecuteUnit {
				maxUploadBytes = max(q.MaxIntermediateArtifact, q.MaxReportAttachment)
			} else {
				maxUploadBytes = q.MaxReportAttachment
			}
		} else if wu.Kind == store.WorkUnitKindExecuteUnit {
			maxUploadBytes = blobstore.DefaultMaxIntermediateArtifact
		}
		tok, tokErr := s.dataTokens.Issue(dataplane.TokenClaims{
			NodeID:               targetNodeID.String(),
			WorkUnitID:           wu.ID.String(),
			LeaseID:              leaseID.String(),
			AllowedDatasetDigest: datasetDigest,
			AllowedBlobSHA256s:   allowedSHAs,
			AllowStagingCommit:   true,
			AllowBlobUpload:      true,
			MaxUploadBytes:       maxUploadBytes,
		}, DefaultWorkUnitDataTokenTTL)
		if tokErr != nil {
			s.expireLease(leaseID.String(), "DISPATCH_FAILED")
			return false, tokErr
		}
		dataToken = tok
	}

	msg := &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Dispatch{
			Dispatch: &simulsysv1.DispatchWorkUnit{
				WorkUnitId:        wu.ID.String(),
				EvaluationId:      wu.EvaluationID.String(),
				SubmissionId:      sub.ID.String(),
				LeaseId:           leaseID.String(),
				AttemptNo:         int32(attemptNo),
				Kind:              workUnitKindToProto(wu.Kind),
				ExecutionClass:    execClass,
				PluginId:          rev.PluginID,
				PluginVersion:     rev.PluginVersion,
				ProblemConfigJson: rev.ProblemConfigJSON,
				DatasetDigest:     datasetDigest,
				AnswerPayloadJson: effectiveAnswerPayload,
				UnitPayloadJson:   wu.UnitPayloadJSON,
				Budget:            budget,
				DataAccessToken:   dataToken,
				DataBaseUrl:       dataBaseURL,
				StageId:           wu.StageID,
				UnitId:            wu.UnitID,
				ResolvedInputs:    resolvedInputs,
				StageResultsJson:  stageResultsJSON,
				ArtifactRefs:      artifactRefs,
			},
		},
	}

	if err := s.nodeControl.SendToNode(targetNodeID, msg); err != nil {
		s.expireLease(leaseID.String(), "DISPATCH_FAILED")
		return false, fmt.Errorf("send DispatchWorkUnit to node %s: %w", targetNodeID, err)
	}
	return true, nil
}

// WorkUnitDataActive checks the exact lease tuple, excluding unreconciled leases and offline nodes.
func (s *Scheduler) WorkUnitDataActive(nodeID, workUnitID, leaseID uuid.UUID) bool {
	lease, live := s.liveLease(nodeID, leaseID.String())
	return live && lease.workUnitID == workUnitID && !lease.reconciling && s.nodeControl.NodeOnline(nodeID)
}

// LiveProgress returns a deep copy of the zero-DB-write in-memory progress snapshot for an active Evaluation,
// or nil if no live progress has been reported or the Evaluation has already reached a terminal state.
func (s *Scheduler) LiveProgress(evaluationID uuid.UUID) *stageddag.LiveProgressSnapshot {
	if s == nil || s.liveProgress == nil {
		return nil
	}
	return s.liveProgress.Snapshot(evaluationID)
}

func (s *Scheduler) loadRequiredCapabilities(ctx context.Context, pluginID, version string) ([]string, error) {
	rec, err := s.plugins.GetByIDVersion(ctx, pluginID, version)
	if err != nil {
		return nil, err
	}
	var m struct {
		BaseCapabilities     []string `json:"base_capabilities"`
		RequiredCapabilities []string `json:"required_capabilities"`
	}
	if err := json.Unmarshal(rec.ManifestJSON, &m); err != nil {
		return nil, err
	}
	seen := make(map[string]struct{})
	var out []string
	for _, list := range [][]string{m.BaseCapabilities, m.RequiredCapabilities} {
		for _, c := range list {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if _, ok := seen[c]; !ok {
				seen[c] = struct{}{}
				out = append(out, c)
			}
		}
	}
	return out, nil
}

func (s *Scheduler) sendAck(nodeID uuid.UUID, leaseID string, seqNo int64, st simulsysv1.AckStatus) {
	_ = s.nodeControl.SendToNode(nodeID, &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_WorkUnitAck{
			WorkUnitAck: &simulsysv1.WorkUnitAck{
				LeaseId: leaseID,
				SeqNo:   seqNo,
				Status:  st,
			},
		},
	})
}

func (s *Scheduler) sendCancel(nodeID uuid.UUID, leaseID, reason string) {
	_ = s.nodeControl.SendToNode(nodeID, &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Cancel{
			Cancel: &simulsysv1.CancelWorkUnit{
				LeaseId: leaseID,
				Reason:  reason,
			},
		},
	})
}

type revisionRoute struct {
	revision     store.ProblemRevision
	capabilities []string
}

type dispatchRouting struct {
	nodes         []controlplane.LiveNodeSnapshot
	reserved      map[uuid.UUID]controlplane.ReservedCredits
	revisions     map[uuid.UUID]*revisionRoute
	pluginEnabled map[string]bool
	plans         map[uuid.UUID]*stageddag.ExecutionPlan
}

func pluginKey(pluginID, version string) string {
	return pluginID + "\x00" + version
}

func (s *Scheduler) isPluginEnabled(ctx context.Context, routing *dispatchRouting, pluginID, version string) (bool, error) {
	key := pluginKey(pluginID, version)
	if enabled, ok := routing.pluginEnabled[key]; ok {
		return enabled, nil
	}
	rec, err := s.plugins.GetByIDVersion(ctx, pluginID, version)
	if errors.Is(err, store.ErrNotFound) {
		routing.pluginEnabled[key] = false
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("check plugin %s@%s enabled: %w", pluginID, version, err)
	}
	routing.pluginEnabled[key] = rec.Enabled
	return rec.Enabled, nil
}

func (s *Scheduler) routingSnapshot() dispatchRouting {
	return dispatchRouting{
		nodes:         s.nodeControl.OnlineNodes(),
		reserved:      s.leases.ReservedCredits(),
		revisions:     make(map[uuid.UUID]*revisionRoute),
		pluginEnabled: make(map[string]bool),
		plans:         make(map[uuid.UUID]*stageddag.ExecutionPlan),
	}
}

func (r *dispatchRouting) reserve(lease workLease) {
	if r.reserved == nil {
		r.reserved = make(map[uuid.UUID]controlplane.ReservedCredits)
	}
	cur := r.reserved[lease.nodeID]
	cur.Add(lease.class, lease.reserved)
	r.reserved[lease.nodeID] = cur
}

func executionClassToProto(c string) simulsysv1.ExecutionClass {
	switch c {
	case store.ExecutionClassLightweight:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT
	case store.ExecutionClassIsolatedSingle:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE
	case store.ExecutionClassHeavyParallel:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL
	default:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT
	}
}

func defaultBudgetForClass(c simulsysv1.ExecutionClass) *simulsysv1.ResourceBudget {
	switch c {
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT:
		return &simulsysv1.ResourceBudget{
			LightweightSlots: 1,
			TimeoutMs:        DefaultSingleShotTimeoutMs,
		}
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
		return &simulsysv1.ResourceBudget{
			CpuCores:  1,
			MemoryMb:  256,
			TimeoutMs: DefaultSingleShotTimeoutMs,
		}
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL:
		return &simulsysv1.ResourceBudget{
			CpuCores:  1,
			MemoryMb:  512,
			TimeoutMs: DefaultSingleShotTimeoutMs,
		}
	default:
		return &simulsysv1.ResourceBudget{
			LightweightSlots: 1,
			TimeoutMs:        DefaultSingleShotTimeoutMs,
		}
	}
}

func protoVisibilityToStore(v simulsysv1.Visibility) string {
	switch v {
	case simulsysv1.Visibility_VISIBILITY_PUBLIC:
		return store.BlobVisibilityPublic
	case simulsysv1.Visibility_VISIBILITY_AFTER_CLOSE:
		return store.BlobVisibilityAfterClose
	case simulsysv1.Visibility_VISIBILITY_UNSPECIFIED, simulsysv1.Visibility_VISIBILITY_HIDDEN:
		return store.BlobVisibilityHidden
	default:
		return ""
	}
}

func extractAnswerAttachmentSHA256s(answerPayloadJSON []byte) []string {
	var env struct {
		Attachments []struct {
			SHA256 string `json:"sha256"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(answerPayloadJSON, &env); err != nil || len(env.Attachments) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(env.Attachments))
	out := make([]string, 0, len(env.Attachments))
	for _, a := range env.Attachments {
		if norm, err := blobstore.NormalizeSHA256(a.SHA256); err == nil {
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
	}
	return out
}
