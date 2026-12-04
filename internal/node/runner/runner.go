package runner

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/proto"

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

// HandleWelcome cancels any leases flagged in PanelWelcome.cancel_lease_ids and retransmits
// all completed-but-unacknowledged Work Units over the newly established control stream.
func (r *Runner) HandleWelcome(welcome *simulsysv1.PanelWelcome) {
	if welcome != nil {
		for _, leaseID := range welcome.GetCancelLeaseIds() {
			r.cancelLease(leaseID)
		}
	}

	// Retransmit all unacked completed Work Units in deterministic lease order.
	r.mu.Lock()
	leaseIDs := make([]string, 0, len(r.unacked))
	for id := range r.unacked {
		leaseIDs = append(leaseIDs, id)
	}
	sort.Strings(leaseIDs)
	toResend := make([]*simulsysv1.WorkUnitCompleted, 0, len(leaseIDs))
	for _, id := range leaseIDs {
		toResend = append(toResend, proto.Clone(r.unacked[id]).(*simulsysv1.WorkUnitCompleted))
	}
	r.mu.Unlock()

	if r.sendFn == nil {
		return
	}
	for _, comp := range toResend {
		_ = r.sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Completed{
				Completed: comp,
			},
		})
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
	case simulsysv1.AckStatus_ACK_STATUS_ACCEPTED, simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE:
		r.mu.Lock()
		if cached, ok := r.unacked[ack.GetLeaseId()]; ok {
			if ack.GetSeqNo() == 0 || cached.GetSeqNo() == ack.GetSeqNo() || ack.GetStatus() == simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE {
				delete(r.unacked, ack.GetLeaseId())
			}
		}
		r.mu.Unlock()
	}
}

// HandleDispatchWork executes a dispatched Work Unit on Judge Node, validating output invariants
// before caching and sending WorkUnitCompleted.
func (r *Runner) HandleDispatchWork(ctx context.Context, dispatch *simulsysv1.DispatchWorkUnit) {
	if dispatch == nil {
		return
	}
	leaseID := dispatch.GetLeaseId()
	if leaseID == "" {
		return
	}

	// Idempotent guard: if this exact lease already completed and awaits ACK, resend cached result.
	r.mu.Lock()
	if cached, exists := r.unacked[leaseID]; exists {
		clone := proto.Clone(cached).(*simulsysv1.WorkUnitCompleted)
		r.mu.Unlock()
		r.sendCompleted(clone)
		return
	}
	r.mu.Unlock()

	if err := r.pool.Acquire(leaseID, dispatch.GetExecutionClass(), dispatch.GetBudget()); err != nil {
		r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "INSUFFICIENT_CREDIT", err.Error()))
		return
	}

	runCtx, cancel := context.WithCancel(ctx)
	r.mu.Lock()
	r.inflight[leaseID] = cancel
	r.mu.Unlock()

	if r.urgentHB != nil {
		r.urgentHB()
	}

	defer func() {
		cancel()
		r.mu.Lock()
		delete(r.inflight, leaseID)
		r.mu.Unlock()
		r.pool.Release(leaseID)
		if r.urgentHB != nil {
			r.urgentHB()
		}
	}()

	if dispatch.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT {
		r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST, "UNSUPPORTED_WORK_UNIT_KIND", fmt.Sprintf("unsupported work unit kind %v", dispatch.GetKind())))
		return
	}

	plugin, resolvedVersion, ok := r.reg.LookupEnabled(dispatch.GetPluginId(), dispatch.GetPluginVersion())
	if !ok {
		r.finishAndCache(r.buildFailedCompleted(
			dispatch,
			simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
			"PLUGIN_UNAVAILABLE",
			fmt.Sprintf("plugin %s@%s is not enabled or circuit-open on this node", dispatch.GetPluginId(), dispatch.GetPluginVersion()),
		))
		return
	}

	var timeoutTimer clock.Timer
	timedOut := make(chan struct{}, 1)
	if dispatch.GetBudget() != nil && dispatch.GetBudget().GetTimeoutMs() > 0 {
		timeoutTimer = r.clk.NewTimer(time.Duration(dispatch.GetBudget().GetTimeoutMs()) * time.Millisecond)
		defer timeoutTimer.Stop()
		go func() {
			select {
			case <-timeoutTimer.C():
				select {
				case timedOut <- struct{}{}:
				default:
				}
				cancel()
			case <-runCtx.Done():
			}
		}()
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
	doneCh := make(chan callResult, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				doneCh <- callResult{panicked: rec}
			}
		}()
		resp, err := plugin.EvaluateSingleShot(runCtx, &simulsysv1.EvaluateSingleShotRequest{
			ProblemConfigJson: dispatch.GetProblemConfigJson(),
			DatasetDir:        datasetDir,
			DatasetDigest:     dispatch.GetDatasetDigest(),
			AnswerPayloadJson: dispatch.GetAnswerPayloadJson(),
			TaskToken:         dispatch.GetDataAccessToken(),
			AttemptNo:         dispatch.GetAttemptNo(),
		})
		doneCh <- callResult{resp: resp, err: err}
	}()

	var res callResult
	select {
	case res = <-doneCh:
	case <-timedOut:
		cancel()
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), resolvedVersion, "PLUGIN_TIMEOUT")
		r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "PLUGIN_TIMEOUT", "EvaluateSingleShot exceeded resource budget timeout_ms"))
		return
	case <-runCtx.Done():
		// Explicitly canceled via CancelWorkUnit or node shutdown: do not report as completed result.
		return
	}

	if res.panicked != nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), resolvedVersion, "PLUGIN_CRASH")
		r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "PLUGIN_CRASH", fmt.Sprintf("plugin panicked during EvaluateSingleShot: %v", res.panicked)))
		return
	}
	if res.err != nil {
		if runCtx.Err() != nil {
			select {
			case <-timedOut:
				r.reg.RecordInfraFailure(dispatch.GetPluginId(), resolvedVersion, "PLUGIN_TIMEOUT")
				r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "PLUGIN_TIMEOUT", res.err.Error()))
			default:
			}
			return
		}
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), resolvedVersion, "PLUGIN_ERROR")
		r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "PLUGIN_ERROR", res.err.Error()))
		return
	}
	if res.resp == nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), resolvedVersion, "EMPTY_RESPONSE")
		r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "EMPTY_RESPONSE", "plugin returned empty EvaluateSingleShot response"))
		return
	}

	if res.resp.GetError() != nil {
		if res.resp.GetError().GetCode() == simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), resolvedVersion, "TRANSIENT_INFRA_ERROR")
		}
		r.finishAndCache(&simulsysv1.WorkUnitCompleted{
			LeaseId:     leaseID,
			SeqNo:       r.seqNo.Add(1),
			WorkUnitId:  dispatch.GetWorkUnitId(),
			AttemptNo:   dispatch.GetAttemptNo(),
			Succeeded:   false,
			UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
			Error:       proto.Clone(res.resp.GetError()).(*simulsysv1.StructuredError),
		})
		return
	}

	// Node-side dual output invariant validation (ADR-0005).
	if _, err := gradereport.ValidateAutoOutput(res.resp.GetCompletionMode(), res.resp.GetGradeReportJson()); err != nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), resolvedVersion, "INVALID_PLUGIN_OUTPUT")
		r.finishAndCache(r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "INVALID_PLUGIN_OUTPUT", err.Error()))
		return
	}

	r.reg.RecordSuccess(dispatch.GetPluginId(), resolvedVersion)

	completed := &simulsysv1.WorkUnitCompleted{
		LeaseId:           leaseID,
		SeqNo:             r.seqNo.Add(1),
		WorkUnitId:        dispatch.GetWorkUnitId(),
		AttemptNo:         dispatch.GetAttemptNo(),
		Succeeded:         true,
		CompletionMode:    res.resp.GetCompletionMode(),
		UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		GradeReportJson:   append([]byte(nil), res.resp.GetGradeReportJson()...),
		ExportedArtifacts: res.resp.GetExportedArtifacts(),
	}
	r.finishAndCache(completed)
}

func (r *Runner) finishAndCache(comp *simulsysv1.WorkUnitCompleted) {
	r.mu.Lock()
	r.unacked[comp.GetLeaseId()] = proto.Clone(comp).(*simulsysv1.WorkUnitCompleted)
	r.mu.Unlock()
	r.sendCompleted(comp)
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
	cancel, ok := r.inflight[leaseID]
	r.mu.Unlock()
	if ok && cancel != nil {
		cancel()
	}
}
