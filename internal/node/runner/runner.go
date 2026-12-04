package runner

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/gradereport"
)

// Runner executes dispatched Work Units on Judge Node via pluginhost.Registry,
// manages Execution Class Credit acquisition/release, enforces node-side output invariants,
// supports Credit-free cancellation, and retains terminal WorkUnitCompleted results in a
// local retransmit cache until Panel acknowledges with ACCEPTED or STALE_LEASE.
type Runner struct {
	pool         *pool.Pool
	reg          *pluginhost.Registry
	sendFn       func(*simulsysv1.NodeToPanelMessage) error
	urgentHB     func()
	datasetDirFn func(digest string) string
	clk          clock.Clock

	seqNo atomic.Int64

	mu       sync.Mutex
	inflight map[string]context.CancelFunc
	unacked  map[string]*simulsysv1.WorkUnitCompleted
}

func New(
	p *pool.Pool,
	reg *pluginhost.Registry,
	sendFn func(*simulsysv1.NodeToPanelMessage) error,
	urgentHB func(),
	datasetDirFn func(digest string) string,
	clk clock.Clock,
) *Runner {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &Runner{
		pool:         p,
		reg:          reg,
		sendFn:       sendFn,
		urgentHB:     urgentHB,
		datasetDirFn: datasetDirFn,
		clk:          clk,
		inflight:     make(map[string]context.CancelFunc),
		unacked:      make(map[string]*simulsysv1.WorkUnitCompleted),
	}
}

// UnackedCount returns the number of completed Work Units awaiting Panel WorkUnitAck.
func (r *Runner) UnackedCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.unacked)
}

// HasUnackedLease reports whether leaseID is currently retained in the retransmit cache.
func (r *Runner) HasUnackedLease(leaseID string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.unacked[leaseID]
	return ok
}

// Reconcile cancels executions rejected by Panel during the reconnect handshake.
func (r *Runner) Reconcile(welcome *simulsysv1.PanelWelcome) {
	for _, id := range welcome.GetCancelLeaseIds() {
		r.cancelLease(id)
	}
}

// PendingCompletions returns immutable terminal messages awaiting a Panel receipt.
func (r *Runner) PendingCompletions() []*simulsysv1.WorkUnitCompleted {
	r.mu.Lock()
	var pending []*simulsysv1.WorkUnitCompleted
	if len(r.unacked) > 0 {
		pending = make([]*simulsysv1.WorkUnitCompleted, 0, len(r.unacked))
		for _, comp := range r.unacked {
			pending = append(pending, comp)
		}
	}
	r.mu.Unlock()
	sort.Slice(pending, func(i, j int) bool { return pending[i].GetSeqNo() < pending[j].GetSeqNo() })
	return pending
}

// HandleWelcome reconciles in-flight work and replays reports for standalone Runner consumers.
func (r *Runner) HandleWelcome(welcome *simulsysv1.PanelWelcome) {
	r.Reconcile(welcome)
	for _, comp := range r.PendingCompletions() {
		r.sendCompleted(comp)
	}
}

// HandleCancelWork immediately cancels an in-flight Work Unit execution (bypasses Credit limits).
func (r *Runner) HandleCancelWork(cancel *simulsysv1.CancelWorkUnit) {
	if cancel == nil {
		return
	}
	r.cancelLease(cancel.GetLeaseId())
}

// HandleWorkUnitAck releases the local retransmit cache entry upon ACCEPTED or STALE_LEASE.
func (r *Runner) HandleWorkUnitAck(ack *simulsysv1.WorkUnitAck) {
	if ack == nil {
		return
	}
	switch ack.GetStatus() {
	case simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE:
		r.mu.Lock()
		if cancel, ok := r.inflight[ack.GetLeaseId()]; ok {
			cancel()
		}
		delete(r.unacked, ack.GetLeaseId())
		r.mu.Unlock()
	case simulsysv1.AckStatus_ACK_STATUS_ACCEPTED:
		r.mu.Lock()
		if cached, ok := r.unacked[ack.GetLeaseId()]; ok && cached.GetSeqNo() == ack.GetSeqNo() {
			delete(r.unacked, ack.GetLeaseId())
		}
		r.mu.Unlock()
	}
}

// HandleDispatchWork executes a dispatched Work Unit to completion.
func (r *Runner) HandleDispatchWork(ctx context.Context, dispatch *simulsysv1.DispatchWorkUnit) {
	if run, ok := r.acceptDispatch(ctx, dispatch); ok {
		r.runDispatch(run, dispatch)
	}
}

// StartDispatchWork registers the cancellable execution in stream order before starting the plugin.
func (r *Runner) StartDispatchWork(ctx context.Context, dispatch *simulsysv1.DispatchWorkUnit) {
	if run, ok := r.acceptDispatch(ctx, dispatch); ok {
		go r.runDispatch(run, dispatch)
	}
}

func (r *Runner) acceptDispatch(ctx context.Context, dispatch *simulsysv1.DispatchWorkUnit) (context.Context, bool) {
	leaseID := dispatch.GetLeaseId()
	if leaseID == "" {
		return nil, false
	}
	r.mu.Lock()
	if _, exists := r.inflight[leaseID]; exists {
		r.mu.Unlock()
		return nil, false
	}
	if cached, exists := r.unacked[leaseID]; exists {
		r.mu.Unlock()
		r.sendCompleted(cached)
		return nil, false
	}
	if err := r.pool.Acquire(leaseID, dispatch.GetExecutionClass(), dispatch.GetBudget()); err != nil {
		comp := r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "INSUFFICIENT_CREDIT", err.Error())
		r.unacked[leaseID] = comp
		r.mu.Unlock()
		r.sendCompleted(comp)
		return nil, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.inflight[leaseID] = cancel
	r.mu.Unlock()
	if r.urgentHB != nil {
		r.urgentHB()
	}
	return runCtx, true
}

func (r *Runner) runDispatch(runCtx context.Context, dispatch *simulsysv1.DispatchWorkUnit) {
	comp := r.execute(runCtx, dispatch)
	leaseID := dispatch.GetLeaseId()
	r.mu.Lock()
	if runCtx.Err() != nil {
		comp = nil
	}
	r.inflight[leaseID]()
	delete(r.inflight, leaseID)
	// Release before making the report visible to the cache or the wire: Hello only lists executing leases.
	r.pool.Release(leaseID)
	if comp != nil {
		r.unacked[leaseID] = comp
	}
	r.mu.Unlock()
	if r.urgentHB != nil {
		r.urgentHB()
	}
	if comp != nil {
		r.sendCompleted(comp)
	}
}

func (r *Runner) execute(runCtx context.Context, dispatch *simulsysv1.DispatchWorkUnit) *simulsysv1.WorkUnitCompleted {
	if runCtx.Err() != nil {
		return nil
	}
	const (
		invalid   = simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST
		transient = simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR
	)
	if dispatch.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT {
		return r.buildFailedCompleted(dispatch, invalid, "UNSUPPORTED_WORK_UNIT_KIND", fmt.Sprintf("unsupported work unit kind %v", dispatch.GetKind()))
	}
	plugin, version, ok := r.reg.LookupEnabled(dispatch.GetPluginId(), dispatch.GetPluginVersion())
	if !ok {
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_UNAVAILABLE",
			fmt.Sprintf("plugin %s@%s is not enabled or circuit-open on this node", dispatch.GetPluginId(), dispatch.GetPluginVersion()))
	}

	pluginCtx, cancel := context.WithCancel(runCtx)
	defer cancel()
	var timeout <-chan time.Time
	if ms := dispatch.GetBudget().GetTimeoutMs(); ms > 0 {
		timer := r.clk.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		timeout = timer.C()
	}
	timeoutResult := func() *simulsysv1.WorkUnitCompleted {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "PLUGIN_TIMEOUT")
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_TIMEOUT", "EvaluateSingleShot exceeded resource budget timeout_ms")
	}

	var datasetDir string
	if r.datasetDirFn != nil && dispatch.GetDatasetDigest() != "" {
		datasetDir = r.datasetDirFn(dispatch.GetDatasetDigest())
	}
	type callResult struct {
		resp     *simulsysv1.EvaluateSingleShotResponse
		err      error
		panicked any
	}
	done := make(chan callResult, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				done <- callResult{panicked: rec}
			}
		}()
		resp, err := plugin.EvaluateSingleShot(pluginCtx, &simulsysv1.EvaluateSingleShotRequest{
			ProblemConfigJson: dispatch.GetProblemConfigJson(),
			DatasetDir:        datasetDir,
			DatasetDigest:     dispatch.GetDatasetDigest(),
			AnswerPayloadJson: dispatch.GetAnswerPayloadJson(),
			TaskToken:         dispatch.GetDataAccessToken(),
			AttemptNo:         dispatch.GetAttemptNo(),
		})
		done <- callResult{resp: resp, err: err}
	}()

	var res callResult
	select {
	case res = <-done:
		select {
		case <-timeout:
			return timeoutResult()
		default:
		}
	case <-timeout:
		return timeoutResult()
	case <-runCtx.Done():
		return nil
	}
	if runCtx.Err() != nil {
		return nil
	}
	if res.panicked != nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "PLUGIN_CRASH")
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_CRASH", fmt.Sprintf("plugin panicked during EvaluateSingleShot: %v", res.panicked))
	}
	if res.err != nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "PLUGIN_ERROR")
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_ERROR", res.err.Error())
	}
	if res.resp == nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "EMPTY_RESPONSE")
		return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty EvaluateSingleShot response")
	}
	if plugErr := res.resp.GetError(); plugErr != nil {
		if plugErr.GetCode() == transient {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "TRANSIENT_INFRA_ERROR")
		}
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED, Error: plugErr,
		}
	}
	if _, err := gradereport.ValidateAutoOutput(res.resp.GetCompletionMode(), res.resp.GetGradeReportJson()); err != nil {
		category := "INVALID_PLUGIN_OUTPUT"
		if errors.Is(err, gradereport.ErrReportTooLarge) {
			category = "REPORT_SIZE_EXCEEDED"
		}
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, category)
		return r.buildFailedCompleted(dispatch, invalid, category, err.Error())
	}
	r.reg.RecordSuccess(dispatch.GetPluginId(), version)
	return &simulsysv1.WorkUnitCompleted{
		LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
		AttemptNo: dispatch.GetAttemptNo(), Succeeded: true, CompletionMode: res.resp.GetCompletionMode(),
		UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		GradeReportJson: res.resp.GetGradeReportJson(), ExportedArtifacts: res.resp.GetExportedArtifacts(),
	}
}

func (r *Runner) sendCompleted(comp *simulsysv1.WorkUnitCompleted) {
	if r.sendFn == nil {
		return
	}
	_ = r.sendFn(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Completed{
			Completed: comp,
		},
	})
}

func (r *Runner) buildFailedCompleted(dispatch *simulsysv1.DispatchWorkUnit, code simulsysv1.PluginErrorCode, category, msg string) *simulsysv1.WorkUnitCompleted {
	return &simulsysv1.WorkUnitCompleted{
		LeaseId:     dispatch.GetLeaseId(),
		SeqNo:       r.seqNo.Add(1),
		WorkUnitId:  dispatch.GetWorkUnitId(),
		AttemptNo:   dispatch.GetAttemptNo(),
		Succeeded:   false,
		UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		Error: &simulsysv1.StructuredError{
			Code:     code,
			Category: category,
			Message:  msg,
		},
	}
}

func (r *Runner) cancelLease(leaseID string) {
	if leaseID == "" {
		return
	}
	r.mu.Lock()
	if cancel, ok := r.inflight[leaseID]; ok {
		cancel()
	}
	r.mu.Unlock()
}
