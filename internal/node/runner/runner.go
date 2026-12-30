package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/artifact"
	"simulsys/internal/node/broker"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/shared/uuidv7"
)

// Config configures the Judge Node execution module for both Work Units and ValidateProblem requests.
type Config struct {
	Pool        *pool.Pool
	Registry    *pluginhost.Registry
	Send        func(*simulsysv1.NodeToPanelMessage) error
	UrgentHB    func()
	DatasetDir  func(digest string) string
	ArtifactMgr *artifact.Manager
	HostBroker  *broker.Broker
	NodeID      func() string
	WorkDir     string
	Clock       clock.Clock
}

// Runner executes dispatched Work Units and ValidateProblem requests on Judge Node via
// pluginhost.Registry, manages Execution Class Credit and exclusive CPU reservations via pool.Pool,
// enforces node-side output invariants, supports Credit-free cancellation, and retains terminal
// WorkUnitCompleted results in a local retransmit cache until Panel acknowledges with ACCEPTED or STALE_LEASE.
type Runner struct {
	pool         *pool.Pool
	reg          *pluginhost.Registry
	sendFn       func(*simulsysv1.NodeToPanelMessage) error
	urgentHB     func()
	datasetDirFn func(digest string) string
	artifactMgr  *artifact.Manager
	broker       *broker.Broker
	nodeIDFn     func() string
	workDir      string
	clk          clock.Clock

	seqNo atomic.Int64

	mu       sync.Mutex
	inflight map[string]context.CancelFunc
	unacked  map[string]*simulsysv1.WorkUnitCompleted
}

func New(cfg Config) *Runner {
	clk := cfg.Clock
	if clk == nil {
		clk = clock.NewReal()
	}
	return &Runner{
		pool:         cfg.Pool,
		reg:          cfg.Registry,
		sendFn:       cfg.Send,
		urgentHB:     cfg.UrgentHB,
		datasetDirFn: cfg.DatasetDir,
		artifactMgr:  cfg.ArtifactMgr,
		broker:       cfg.HostBroker,
		nodeIDFn:     cfg.NodeID,
		workDir:      strings.TrimSpace(cfg.WorkDir),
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
	if run, grant, ok := r.acceptDispatch(ctx, dispatch); ok {
		r.runDispatch(run, grant, dispatch)
	}
}

// StartDispatchWork registers the cancellable execution in stream order before starting the plugin.
func (r *Runner) StartDispatchWork(ctx context.Context, dispatch *simulsysv1.DispatchWorkUnit) {
	if run, grant, ok := r.acceptDispatch(ctx, dispatch); ok {
		go r.runDispatch(run, grant, dispatch)
	}
}

// HandleValidateProblem executes a Panel-dispatched ValidateProblem request on Judge Node.
// It reserves a non-lease lightweight validation slot, issues an opaque UUIDv7 task_token without
// registering a Host Sandbox Broker or artifact session (fail-closed on any HostService callback),
// and shares the unified plugin invocation, timeout, panic trap, and circuit-breaker classification.
func (r *Runner) HandleValidateProblem(ctx context.Context, req *simulsysv1.DispatchValidateProblem) {
	if req == nil || r.sendFn == nil {
		return
	}

	reqID := req.GetValidationRequestId()
	if err := r.pool.AcquireValidation(reqID); err != nil {
		r.sendValidateError(reqID, "INSUFFICIENT_CREDIT", err.Error())
		return
	}
	r.triggerUrgentHB()
	defer func() {
		r.pool.ReleaseValidation(reqID)
		r.triggerUrgentHB()
	}()

	execHandle, ok := r.reg.AcquireExecution(req.GetPluginId(), req.GetPluginVersion())
	if !ok {
		r.sendValidateError(reqID, "PLUGIN_UNAVAILABLE",
			fmt.Sprintf("plugin %s@%s is not enabled or circuit-open on this node", req.GetPluginId(), req.GetPluginVersion()))
		return
	}
	defer execHandle.Release()

	taskToken := uuidv7.NewAt(r.clk.Now().UTC()).String()
	if req.GetDeadlineMs() > 0 && req.GetDatasetDigest() != "" {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(req.GetDeadlineMs())*time.Millisecond)
		defer cancel()
	}
	datasetDir, release, err := r.resolveDatasetDir(ctx, req.GetDatasetDigest(), req.GetDataBaseUrl(), req.GetDataAccessToken())
	if err != nil {
		r.sendValidateError(reqID, "DATASET_TRANSFER_ERROR", err.Error())
		return
	}
	if release != nil {
		defer release()
	}

	resp, callErr, canceled := invokePlugin(ctx, r.clk, execHandle, req.GetDeadlineMs(), "ValidateProblem",
		func(callCtx context.Context, plugin pluginhost.BuiltinPlugin) (*simulsysv1.PluginValidateProblemResponse, error) {
			return plugin.ValidateProblem(callCtx, &simulsysv1.ValidateProblemRequest{
				ProblemConfigJson: req.GetProblemConfigJson(),
				DatasetDir:        datasetDir,
				DatasetDigest:     req.GetDatasetDigest(),
				TaskToken:         taskToken,
			})
		},
	)
	if canceled {
		return
	}
	if callErr != nil {
		r.sendValidateResp(&simulsysv1.ValidateProblemResponse{
			ValidationRequestId: reqID,
			Valid:               false,
			Error:               callErr,
		})
		return
	}
	if resp == nil {
		execHandle.RecordInfraFailure("EMPTY_RESPONSE")
		r.sendValidateError(reqID, "EMPTY_RESPONSE", "plugin returned empty ValidateProblem response")
		return
	}

	if plugErr := resp.GetError(); plugErr != nil {
		recordStructuredError(execHandle, plugErr)
	} else {
		execHandle.RecordSuccess()
	}

	r.sendValidateResp(&simulsysv1.ValidateProblemResponse{
		ValidationRequestId: reqID,
		Valid:               resp.GetValid(),
		Diagnostics:         resp.GetDiagnostics(),
		DerivedSummaryJson:  resp.GetDerivedSummaryJson(),
		Error:               resp.GetError(),
	})
}

func (r *Runner) acceptDispatch(ctx context.Context, dispatch *simulsysv1.DispatchWorkUnit) (context.Context, pool.Grant, bool) {
	leaseID := dispatch.GetLeaseId()
	if leaseID == "" {
		return nil, pool.Grant{}, false
	}
	r.mu.Lock()
	if _, exists := r.inflight[leaseID]; exists {
		r.mu.Unlock()
		return nil, pool.Grant{}, false
	}
	if cached, exists := r.unacked[leaseID]; exists {
		r.mu.Unlock()
		r.sendCompleted(cached)
		return nil, pool.Grant{}, false
	}
	grant, err := r.pool.Acquire(leaseID, dispatch.GetExecutionClass(), dispatch.GetBudget())
	if err != nil {
		comp := r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, "INSUFFICIENT_CREDIT", err.Error())
		r.unacked[leaseID] = comp
		r.mu.Unlock()
		r.sendCompleted(comp)
		return nil, pool.Grant{}, false
	}
	runCtx, cancel := context.WithCancel(ctx)
	r.inflight[leaseID] = cancel
	r.mu.Unlock()
	r.triggerUrgentHB()
	return runCtx, grant, true
}

func (r *Runner) runDispatch(runCtx context.Context, grant pool.Grant, dispatch *simulsysv1.DispatchWorkUnit) {
	comp := r.execute(runCtx, grant.CPUSet, dispatch)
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
	if comp != nil {
		r.sendCompleted(comp)
	}
	r.triggerUrgentHB()
}

type workUnitCallOutput struct {
	singleResp *simulsysv1.EvaluateSingleShotResponse
	planResp   *simulsysv1.PlanResponse
	execResp   *simulsysv1.ExecuteUnitResponse
	aggResp    *simulsysv1.AggregateResponse
}

func (r *Runner) execute(runCtx context.Context, assignedCPU string, dispatch *simulsysv1.DispatchWorkUnit) *simulsysv1.WorkUnitCompleted {
	if runCtx.Err() != nil {
		return nil
	}
	const (
		invalid   = simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST
		transient = simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR
	)
	kind := dispatch.GetKind()
	switch kind {
	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT,
		simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN,
		simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT,
		simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE:
	default:
		return r.buildFailedCompleted(dispatch, invalid, "UNSUPPORTED_WORK_UNIT_KIND", fmt.Sprintf("unsupported work unit kind %v", kind))
	}

	execHandle, ok := r.reg.AcquireExecution(dispatch.GetPluginId(), dispatch.GetPluginVersion())
	if !ok {
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_UNAVAILABLE",
			fmt.Sprintf("plugin %s@%s is not enabled or circuit-open on this node", dispatch.GetPluginId(), dispatch.GetPluginVersion()))
	}
	defer execHandle.Release()

	taskWorkDir, err := r.createTaskWorkDir(dispatch.GetLeaseId())
	if err != nil {
		return r.buildFailedCompleted(dispatch, transient, "TASK_WORKDIR_ERROR", err.Error())
	}
	defer func() {
		_ = artifact.RemoveTree(taskWorkDir)
	}()

	datasetDir, release, err := r.resolveDatasetDir(runCtx, dispatch.GetDatasetDigest(), dispatch.GetDataBaseUrl(), dispatch.GetDataAccessToken())
	if err != nil {
		return r.buildFailedCompleted(dispatch, transient, "DATASET_TRANSFER_ERROR", err.Error())
	}
	if release != nil {
		defer release()
	}
	taskToken := uuidv7.NewAt(r.clk.Now().UTC()).String()

	var nodeID string
	if r.nodeIDFn != nil {
		nodeID = r.nodeIDFn()
	}
	taskSession := artifact.TaskSession{
		TaskToken:       taskToken,
		NodeID:          nodeID,
		EvaluationID:    dispatch.GetEvaluationId(),
		TaskWorkDir:     taskWorkDir,
		DataBaseURL:     dispatch.GetDataBaseUrl(),
		DataAccessToken: dispatch.GetDataAccessToken(),
	}

	var resolvedInputPaths map[string]string
	if kind == simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT && len(dispatch.GetResolvedInputs()) > 0 {
		if r.artifactMgr == nil {
			return r.buildFailedCompleted(dispatch, transient, "ARTIFACT_MATERIALIZE_ERROR", "node artifact manager is not configured")
		}
		matRes, matErr := r.artifactMgr.MaterializeInputs(runCtx, taskSession, dispatch.GetResolvedInputs())
		if matErr != nil {
			if runCtx.Err() != nil {
				return nil
			}
			if isInvalidInputArtifactErr(matErr) {
				return r.buildFailedCompleted(dispatch, invalid, "INVALID_INPUT_ARTIFACT", matErr.Error())
			}
			return r.buildFailedCompleted(dispatch, transient, "ARTIFACT_MATERIALIZE_ERROR", matErr.Error())
		}
		resolvedInputPaths = matRes.Paths
	} else {
		resolvedInputPaths = map[string]string{}
	}

	coalescer := NewProgressCoalescer(dispatch.GetLeaseId(), r.clk, func(p *simulsysv1.WorkUnitProgress) {
		if r.sendFn == nil || p == nil {
			return
		}
		_ = r.sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Progress{
				Progress: p,
			},
		})
	})

	callParentCtx, cancelTask := context.WithCancel(runCtx)
	defer cancelTask()

	if r.broker != nil {
		resolvedList := make([]string, 0, len(resolvedInputPaths))
		for _, p := range resolvedInputPaths {
			resolvedList = append(resolvedList, p)
		}
		if regErr := r.broker.RegisterTask(broker.TaskRegistration{
			TaskToken:          taskToken,
			LeaseID:            dispatch.GetLeaseId(),
			EvaluationID:       dispatch.GetEvaluationId(),
			DatasetDir:         datasetDir,
			ResolvedInputPaths: resolvedList,
			TaskWorkDir:        taskWorkDir,
			ArtifactSession:    taskSession,
			CPUSet:             assignedCPU,
			Context:            callParentCtx,
			OnProgress:         coalescer.Record,
		}); regErr != nil {
			coalescer.Close()
			return r.buildFailedCompleted(dispatch, transient, "HOST_BROKER_REGISTER_ERROR", regErr.Error())
		}
		defer r.broker.UnregisterTask(taskToken)
	}
	defer coalescer.Close()

	res, callErr, canceled := invokePlugin(callParentCtx, r.clk, execHandle, dispatch.GetBudget().GetTimeoutMs(), kind.String(),
		func(pluginCtx context.Context, plugin pluginhost.BuiltinPlugin) (workUnitCallOutput, error) {
			switch kind {
			case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT:
				resp, err := plugin.EvaluateSingleShot(pluginCtx, &simulsysv1.EvaluateSingleShotRequest{
					ProblemConfigJson: dispatch.GetProblemConfigJson(),
					DatasetDir:        datasetDir,
					DatasetDigest:     dispatch.GetDatasetDigest(),
					AnswerPayloadJson: dispatch.GetAnswerPayloadJson(),
					TaskToken:         taskToken,
					AttemptNo:         dispatch.GetAttemptNo(),
					TaskWorkDir:       taskWorkDir,
				})
				return workUnitCallOutput{singleResp: resp}, err

			case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN:
				resp, err := plugin.Plan(pluginCtx, &simulsysv1.PlanRequest{
					ProblemConfigJson: dispatch.GetProblemConfigJson(),
					DatasetDir:        datasetDir,
					DatasetDigest:     dispatch.GetDatasetDigest(),
					AnswerPayloadJson: dispatch.GetAnswerPayloadJson(),
					TaskToken:         taskToken,
					TaskWorkDir:       taskWorkDir,
				})
				return workUnitCallOutput{planResp: resp}, err

			case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT:
				resp, err := plugin.ExecuteUnit(pluginCtx, &simulsysv1.ExecuteUnitRequest{
					StageId:            dispatch.GetStageId(),
					UnitId:             dispatch.GetUnitId(),
					ProblemConfigJson:  dispatch.GetProblemConfigJson(),
					UnitPayloadJson:    dispatch.GetUnitPayloadJson(),
					ResolvedInputs:     dispatch.GetResolvedInputs(),
					DatasetDir:         datasetDir,
					DatasetDigest:      dispatch.GetDatasetDigest(),
					AnswerPayloadJson:  dispatch.GetAnswerPayloadJson(),
					TaskToken:          taskToken,
					AttemptNo:          dispatch.GetAttemptNo(),
					TaskWorkDir:        taskWorkDir,
					ResolvedInputPaths: resolvedInputPaths,
				})
				return workUnitCallOutput{execResp: resp}, err

			case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE:
				// Aggregate receives only stage results and ArtifactRef metadata descriptors (zero large downloads).
				resp, err := plugin.Aggregate(pluginCtx, &simulsysv1.AggregateRequest{
					ProblemConfigJson: dispatch.GetProblemConfigJson(),
					StageResultsJson:  dispatch.GetStageResultsJson(),
					ArtifactRefs:      dispatch.GetArtifactRefs(),
					TaskToken:         taskToken,
					TaskWorkDir:       taskWorkDir,
				})
				return workUnitCallOutput{aggResp: resp}, err
			default:
				return workUnitCallOutput{}, fmt.Errorf("unsupported work unit kind %v", kind)
			}
		},
	)
	if canceled {
		return nil
	}
	if callErr != nil {
		// Ensure broker-scoped child sandboxes observe cancellation immediately on timeout/crash.
		cancelTask()
		return r.buildFailedCompleted(dispatch, callErr.GetCode(), callErr.GetCategory(), callErr.GetMessage())
	}

	switch kind {
	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT:
		if res.singleResp == nil {
			execHandle.RecordInfraFailure("EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty EvaluateSingleShot response")
		}
		if plugErr := res.singleResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, execHandle, plugErr)
		}
		if _, err := gradereport.ValidateAutoOutput(res.singleResp.GetCompletionMode(), res.singleResp.GetGradeReportJson()); err != nil {
			return r.invalidReportOutput(dispatch, execHandle, err)
		}
		execHandle.RecordSuccess()
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), Succeeded: true, CompletionMode: res.singleResp.GetCompletionMode(),
			UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			GradeReportJson: res.singleResp.GetGradeReportJson(), ExportedArtifacts: res.singleResp.GetExportedArtifacts(),
		}

	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN:
		if res.planResp == nil {
			execHandle.RecordInfraFailure("EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty Plan response")
		}
		if plugErr := res.planResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, execHandle, plugErr)
		}
		if _, err := stageddag.ValidateExecutionPlan(res.planResp.GetExecutionPlanJson()); err != nil {
			execHandle.RecordInfraFailure("INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", err.Error())
		}
		execHandle.RecordSuccess()
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), Succeeded: true,
			UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			ExecutionPlanJson: res.planResp.GetExecutionPlanJson(),
		}

	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT:
		if res.execResp == nil {
			execHandle.RecordInfraFailure("EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty ExecuteUnit response")
		}
		if plugErr := res.execResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, execHandle, plugErr)
		}
		outcome := res.execResp.GetUnitOutcome()
		if outcome != simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED && outcome != simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED {
			execHandle.RecordInfraFailure("INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", fmt.Sprintf("invalid ExecuteUnit unit_outcome %v", outcome))
		}
		if _, _, err := stageddag.StampUnitResultAttempt(res.execResp.GetUnitResultJson(), dispatch.GetAttemptNo()); err != nil {
			execHandle.RecordInfraFailure("INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", err.Error())
		}
		if meta := res.execResp.GetUnitMetadataJson(); len(meta) > 0 && !json.Valid(meta) {
			execHandle.RecordInfraFailure("INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", "unit_metadata_json is not valid JSON")
		}
		// Both PASSED and FAILED (user answer failure) are healthy plugin executions.
		execHandle.RecordSuccess()
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), Succeeded: true,
			UnitOutcome:       outcome,
			UnitResultJson:    res.execResp.GetUnitResultJson(),
			NamedOutputs:      res.execResp.GetNamedOutputs(),
			UnitMetadataJson:  res.execResp.GetUnitMetadataJson(),
			ExportedArtifacts: res.execResp.GetExportedArtifacts(),
		}

	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE:
		if res.aggResp == nil {
			execHandle.RecordInfraFailure("EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty Aggregate response")
		}
		if plugErr := res.aggResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, execHandle, plugErr)
		}
		if _, err := gradereport.ValidateAutoOutput(res.aggResp.GetCompletionMode(), res.aggResp.GetGradeReportJson()); err != nil {
			return r.invalidReportOutput(dispatch, execHandle, err)
		}
		execHandle.RecordSuccess()
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), Succeeded: true, CompletionMode: res.aggResp.GetCompletionMode(),
			UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			GradeReportJson: res.aggResp.GetGradeReportJson(), ExportedArtifacts: res.aggResp.GetExportedArtifacts(),
		}
	}
	return r.buildFailedCompleted(dispatch, invalid, "UNSUPPORTED_WORK_UNIT_KIND", fmt.Sprintf("unsupported work unit kind %v", kind))
}

// invokePlugin is the single Judge Node invocation harness for both Work Units and ValidateProblem:
// enforces clock-driven deadlines, traps panics, maps external process crashes vs infra errors,
// and short-circuits cleanly when parentCtx is canceled.
func invokePlugin[Resp any](
	parentCtx context.Context,
	clk clock.Clock,
	execHandle *pluginhost.ExecutionHandle,
	timeoutMs int64,
	opName string,
	call func(context.Context, pluginhost.BuiltinPlugin) (Resp, error),
) (Resp, *simulsysv1.StructuredError, bool) {
	var zero Resp
	if parentCtx.Err() != nil {
		return zero, nil, true
	}

	callCtx, cancel := context.WithCancel(parentCtx)
	defer cancel()

	var timeout <-chan time.Time
	if timeoutMs > 0 {
		timer := clk.NewTimer(time.Duration(timeoutMs) * time.Millisecond)
		defer timer.Stop()
		timeout = timer.C()
	}
	timeoutError := func() (Resp, *simulsysv1.StructuredError, bool) {
		cancel()
		execHandle.RecordInfraFailure("PLUGIN_TIMEOUT")
		return zero, &simulsysv1.StructuredError{
			Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
			Category: "PLUGIN_TIMEOUT",
			Message:  fmt.Sprintf("%s exceeded deadline", opName),
		}, false
	}

	type callResult struct {
		resp     Resp
		err      error
		panicked any
	}
	done := make(chan callResult, 1)
	plugin := execHandle.Plugin()
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				done <- callResult{panicked: rec}
			}
		}()
		resp, err := call(callCtx, plugin)
		done <- callResult{resp: resp, err: err}
	}()

	var res callResult
	select {
	case res = <-done:
		select {
		case <-timeout:
			return timeoutError()
		default:
		}
	case <-timeout:
		return timeoutError()
	case <-parentCtx.Done():
		cancel()
		return zero, nil, true
	}
	if parentCtx.Err() != nil {
		return zero, nil, true
	}
	if res.panicked != nil {
		execHandle.RecordInfraFailure("PLUGIN_CRASH")
		return zero, &simulsysv1.StructuredError{
			Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
			Category: "PLUGIN_CRASH",
			Message:  fmt.Sprintf("plugin panicked during %s: %v", opName, res.panicked),
		}, false
	}
	if res.err != nil {
		category := execHandle.RecordRPCError(res.err)
		return zero, &simulsysv1.StructuredError{
			Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
			Category: category,
			Message:  res.err.Error(),
		}, false
	}
	return res.resp, nil, false
}

func recordStructuredError(execHandle *pluginhost.ExecutionHandle, plugErr *simulsysv1.StructuredError) {
	if plugErr.GetCode() == simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR {
		execHandle.RecordInfraFailure("TRANSIENT_INFRA_ERROR")
		return
	}
	// PROBLEM_CONFIG_INVALID and other non-infra responses NEVER count toward circuit breaker.
	execHandle.RecordNonInfraResponse()
}

func (r *Runner) structuredPluginError(dispatch *simulsysv1.DispatchWorkUnit, execHandle *pluginhost.ExecutionHandle, plugErr *simulsysv1.StructuredError) *simulsysv1.WorkUnitCompleted {
	recordStructuredError(execHandle, plugErr)
	return &simulsysv1.WorkUnitCompleted{
		LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
		AttemptNo: dispatch.GetAttemptNo(), UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED, Error: plugErr,
	}
}

func (r *Runner) invalidReportOutput(dispatch *simulsysv1.DispatchWorkUnit, execHandle *pluginhost.ExecutionHandle, err error) *simulsysv1.WorkUnitCompleted {
	category := "INVALID_PLUGIN_OUTPUT"
	if errors.Is(err, gradereport.ErrReportTooLarge) {
		category = "REPORT_SIZE_EXCEEDED"
	}
	execHandle.RecordInfraFailure(category)
	return r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST, category, err.Error())
}

func (r *Runner) resolveDatasetDir(ctx context.Context, digest, baseURL, token string) (string, func(), error) {
	if digest == "" {
		return "", nil, nil
	}
	if r.datasetDirFn != nil {
		if local := r.datasetDirFn(digest); local != "" {
			return local, nil, nil
		}
	}
	if r.artifactMgr == nil {
		return "", nil, errors.New("no remote dataset manager configured")
	}
	return r.artifactMgr.AcquireDataset(ctx, r.workDir, digest, baseURL, token)
}

func (r *Runner) triggerUrgentHB() {
	if r.urgentHB != nil {
		r.urgentHB()
	}
}

func (r *Runner) createTaskWorkDir(leaseID string) (string, error) {
	if r.workDir != "" {
		tasksRoot := filepath.Join(r.workDir, "tasks")
		if err := os.MkdirAll(tasksRoot, 0o700); err != nil {
			return "", fmt.Errorf("create tasks root: %w", err)
		}
		prefix := sanitizeDirToken(leaseID) + "-"
		dir, err := os.MkdirTemp(tasksRoot, prefix)
		if err != nil {
			return "", fmt.Errorf("create task_work_dir: %w", err)
		}
		return dir, nil
	}
	dir, err := os.MkdirTemp("", "simulsys-task-*")
	if err != nil {
		return "", fmt.Errorf("create temp task_work_dir: %w", err)
	}
	return dir, nil
}

func sanitizeDirToken(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		}
	}
	if b.Len() == 0 {
		return "task"
	}
	if b.Len() > 40 {
		return b.String()[:40]
	}
	return b.String()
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

func (r *Runner) sendValidateResp(resp *simulsysv1.ValidateProblemResponse) {
	if r.sendFn == nil {
		return
	}
	_ = r.sendFn(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
			ValidateResp: resp,
		},
	})
}

func (r *Runner) sendValidateError(reqID, category, msg string) {
	r.sendValidateResp(&simulsysv1.ValidateProblemResponse{
		ValidationRequestId: reqID,
		Valid:               false,
		Error: &simulsysv1.StructuredError{
			Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
			Category: category,
			Message:  msg,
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

func isInvalidInputArtifactErr(err error) bool {
	return errors.Is(err, artifact.ErrInvalidArchive) ||
		errors.Is(err, artifact.ErrInvalidPath) ||
		errors.Is(err, artifact.ErrUnsupportedFileType) ||
		errors.Is(err, artifact.ErrQuotaExceeded) ||
		errors.Is(err, artifact.ErrDigestMismatch) ||
		errors.Is(err, artifact.ErrSizeMismatch)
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
