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
	"simulsys/internal/node/agent"
	"simulsys/internal/node/artifact"
	"simulsys/internal/node/broker"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/shared/uuidv7"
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
	artifactMgr  *artifact.Manager
	broker       *broker.Broker
	cpuPool      *broker.CPUSetPool
	nodeIDFn     func() string
	workDir      string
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

// SetWorkDir configures the root directory under which per-dispatch isolated task_work_dir
// directories are created and automatically cleaned up on lease end or cancellation.
func (r *Runner) SetWorkDir(dir string) {
	r.mu.Lock()
	r.workDir = strings.TrimSpace(dir)
	r.mu.Unlock()
}

// SetArtifactManager attaches the Judge Node artifact Manager used to register per-task
// ExportArtifact sessions and materialize downstream ExecuteUnit input_artifacts.
func (r *Runner) SetArtifactManager(mgr *artifact.Manager, nodeIDFn func() string) {
	r.mu.Lock()
	r.artifactMgr = mgr
	r.nodeIDFn = nodeIDFn
	r.mu.Unlock()
}

// SetHostBroker attaches the Judge Node Host Sandbox Broker and optional exclusive CPUSetPool.
func (r *Runner) SetHostBroker(b *broker.Broker, cpuPool *broker.CPUSetPool) {
	r.mu.Lock()
	r.broker = b
	r.cpuPool = cpuPool
	r.mu.Unlock()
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
	if comp != nil {
		r.sendCompleted(comp)
	}
	if r.urgentHB != nil {
		r.urgentHB()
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
	kind := dispatch.GetKind()
	switch kind {
	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT,
		simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN,
		simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT,
		simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE:
	default:
		return r.buildFailedCompleted(dispatch, invalid, "UNSUPPORTED_WORK_UNIT_KIND", fmt.Sprintf("unsupported work unit kind %v", kind))
	}

	plugin, version, ok := r.reg.LookupEnabled(dispatch.GetPluginId(), dispatch.GetPluginVersion())
	if !ok {
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_UNAVAILABLE",
			fmt.Sprintf("plugin %s@%s is not enabled or circuit-open on this node", dispatch.GetPluginId(), dispatch.GetPluginVersion()))
	}

	taskWorkDir, err := r.createTaskWorkDir(dispatch.GetLeaseId())
	if err != nil {
		return r.buildFailedCompleted(dispatch, transient, "TASK_WORKDIR_ERROR", err.Error())
	}
	defer func() {
		_ = artifact.RemoveTree(taskWorkDir)
	}()

	pluginCtx, cancel := context.WithCancel(runCtx)
	defer cancel()

	var timeout <-chan time.Time
	if ms := dispatch.GetBudget().GetTimeoutMs(); ms > 0 {
		timer := r.clk.NewTimer(time.Duration(ms) * time.Millisecond)
		defer timer.Stop()
		timeout = timer.C()
	}
	timeoutResult := func() *simulsysv1.WorkUnitCompleted {
		cancel()
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "PLUGIN_TIMEOUT")
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_TIMEOUT", fmt.Sprintf("%s exceeded resource budget timeout_ms", kind.String()))
	}

	var datasetDir string
	if r.datasetDirFn != nil && dispatch.GetDatasetDigest() != "" {
		datasetDir = r.datasetDirFn(dispatch.GetDatasetDigest())
	}
	taskToken := uuidv7.NewAt(r.clk.Now().UTC()).String()

	r.mu.Lock()
	artMgr := r.artifactMgr
	hostBroker := r.broker
	cpuPool := r.cpuPool
	nodeIDFn := r.nodeIDFn
	r.mu.Unlock()

	var assignedCPU string
	if dispatch.GetExecutionClass() == simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE && cpuPool != nil && cpuPool.Enabled() {
		var cpuErr error
		assignedCPU, cpuErr = cpuPool.Acquire(dispatch.GetLeaseId())
		if cpuErr != nil {
			return r.buildFailedCompleted(dispatch, transient, "CPUSET_EXHAUSTED", cpuErr.Error())
		}
		defer cpuPool.Release(dispatch.GetLeaseId())
	}

	var nodeID string
	if nodeIDFn != nil {
		nodeID = nodeIDFn()
	}
	taskSession := artifact.TaskSession{
		TaskToken:       taskToken,
		NodeID:          nodeID,
		EvaluationID:    dispatch.GetEvaluationId(),
		TaskWorkDir:     taskWorkDir,
		DataBaseURL:     dispatch.GetDataBaseUrl(),
		DataAccessToken: dispatch.GetDataAccessToken(),
	}
	if artMgr != nil {
		artMgr.RegisterTask(taskSession)
		defer artMgr.UnregisterTask(taskToken)
	}

	var resolvedInputPaths map[string]string
	if kind == simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT && len(dispatch.GetResolvedInputs()) > 0 {
		if artMgr == nil {
			return r.buildFailedCompleted(dispatch, transient, "ARTIFACT_MATERIALIZE_ERROR", "node artifact manager is not configured")
		}
		matRes, matErr := artMgr.MaterializeInputs(pluginCtx, taskSession, dispatch.GetResolvedInputs())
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

	coalescer := agent.NewProgressCoalescer(dispatch.GetLeaseId(), r.clk, func(p *simulsysv1.WorkUnitProgress) {
		if r.sendFn == nil || p == nil {
			return
		}
		_ = r.sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_Progress{
				Progress: p,
			},
		})
	})

	if hostBroker != nil {
		resolvedList := make([]string, 0, len(resolvedInputPaths))
		for _, p := range resolvedInputPaths {
			resolvedList = append(resolvedList, p)
		}
		if regErr := hostBroker.RegisterTask(broker.TaskRegistration{
			TaskToken:          taskToken,
			LeaseID:            dispatch.GetLeaseId(),
			EvaluationID:       dispatch.GetEvaluationId(),
			DatasetDir:         datasetDir,
			ResolvedInputPaths: resolvedList,
			TaskWorkDir:        taskWorkDir,
			CPUSet:             assignedCPU,
			Context:            pluginCtx,
			OnProgress:         coalescer.Record,
		}); regErr != nil {
			coalescer.Close()
			return r.buildFailedCompleted(dispatch, transient, "HOST_BROKER_REGISTER_ERROR", regErr.Error())
		}
		defer hostBroker.UnregisterTask(taskToken)
	}
	defer coalescer.Close()

	type callResult struct {
		singleResp *simulsysv1.EvaluateSingleShotResponse
		planResp   *simulsysv1.PlanResponse
		execResp   *simulsysv1.ExecuteUnitResponse
		aggResp    *simulsysv1.AggregateResponse
		err        error
		panicked   any
	}
	done := make(chan callResult, 1)
	go func() {
		defer func() {
			if rec := recover(); rec != nil {
				done <- callResult{panicked: rec}
			}
		}()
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
			done <- callResult{singleResp: resp, err: err}

		case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN:
			resp, err := plugin.Plan(pluginCtx, &simulsysv1.PlanRequest{
				ProblemConfigJson: dispatch.GetProblemConfigJson(),
				DatasetDir:        datasetDir,
				DatasetDigest:     dispatch.GetDatasetDigest(),
				AnswerPayloadJson: dispatch.GetAnswerPayloadJson(),
				TaskToken:         taskToken,
				TaskWorkDir:       taskWorkDir,
			})
			done <- callResult{planResp: resp, err: err}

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
			done <- callResult{execResp: resp, err: err}

		case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE:
			// FP-2: Aggregate receives only stage results and ArtifactRef metadata descriptors (zero large downloads).
			resp, err := plugin.Aggregate(pluginCtx, &simulsysv1.AggregateRequest{
				ProblemConfigJson: dispatch.GetProblemConfigJson(),
				StageResultsJson:  dispatch.GetStageResultsJson(),
				ArtifactRefs:      dispatch.GetArtifactRefs(),
				TaskToken:         taskToken,
				TaskWorkDir:       taskWorkDir,
			})
			done <- callResult{aggResp: resp, err: err}
		}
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
		cancel()
		return nil
	}
	if runCtx.Err() != nil {
		return nil
	}
	if res.panicked != nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "PLUGIN_CRASH")
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_CRASH", fmt.Sprintf("plugin panicked during %s: %v", kind.String(), res.panicked))
	}
	if res.err != nil {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "PLUGIN_ERROR")
		return r.buildFailedCompleted(dispatch, transient, "PLUGIN_ERROR", res.err.Error())
	}

	switch kind {
	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT:
		if res.singleResp == nil {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty EvaluateSingleShot response")
		}
		if plugErr := res.singleResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, version, plugErr)
		}
		if _, err := gradereport.ValidateAutoOutput(res.singleResp.GetCompletionMode(), res.singleResp.GetGradeReportJson()); err != nil {
			return r.invalidReportOutput(dispatch, version, err)
		}
		r.reg.RecordSuccess(dispatch.GetPluginId(), version)
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), Succeeded: true, CompletionMode: res.singleResp.GetCompletionMode(),
			UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			GradeReportJson: res.singleResp.GetGradeReportJson(), ExportedArtifacts: res.singleResp.GetExportedArtifacts(),
		}

	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN:
		if res.planResp == nil {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty Plan response")
		}
		if plugErr := res.planResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, version, plugErr)
		}
		if _, err := stageddag.ValidateExecutionPlan(res.planResp.GetExecutionPlanJson()); err != nil {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", err.Error())
		}
		r.reg.RecordSuccess(dispatch.GetPluginId(), version)
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), Succeeded: true,
			UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			ExecutionPlanJson: res.planResp.GetExecutionPlanJson(),
		}

	case simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT:
		if res.execResp == nil {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty ExecuteUnit response")
		}
		if plugErr := res.execResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, version, plugErr)
		}
		outcome := res.execResp.GetUnitOutcome()
		if outcome != simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED && outcome != simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", fmt.Sprintf("invalid ExecuteUnit unit_outcome %v", outcome))
		}
		if _, _, err := stageddag.StampUnitResultAttempt(res.execResp.GetUnitResultJson(), dispatch.GetAttemptNo()); err != nil {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", err.Error())
		}
		if meta := res.execResp.GetUnitMetadataJson(); len(meta) > 0 && !json.Valid(meta) {
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "INVALID_PLUGIN_OUTPUT")
			return r.buildFailedCompleted(dispatch, invalid, "INVALID_PLUGIN_OUTPUT", "unit_metadata_json is not valid JSON")
		}
		// Both PASSED and FAILED (user answer failure) are healthy plugin executions (ADR-0005).
		r.reg.RecordSuccess(dispatch.GetPluginId(), version)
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
			r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "EMPTY_RESPONSE")
			return r.buildFailedCompleted(dispatch, transient, "EMPTY_RESPONSE", "plugin returned empty Aggregate response")
		}
		if plugErr := res.aggResp.GetError(); plugErr != nil {
			return r.structuredPluginError(dispatch, version, plugErr)
		}
		if _, err := gradereport.ValidateAutoOutput(res.aggResp.GetCompletionMode(), res.aggResp.GetGradeReportJson()); err != nil {
			return r.invalidReportOutput(dispatch, version, err)
		}
		r.reg.RecordSuccess(dispatch.GetPluginId(), version)
		return &simulsysv1.WorkUnitCompleted{
			LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
			AttemptNo: dispatch.GetAttemptNo(), Succeeded: true, CompletionMode: res.aggResp.GetCompletionMode(),
			UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			GradeReportJson: res.aggResp.GetGradeReportJson(), ExportedArtifacts: res.aggResp.GetExportedArtifacts(),
		}
	}
	return r.buildFailedCompleted(dispatch, invalid, "UNSUPPORTED_WORK_UNIT_KIND", fmt.Sprintf("unsupported work unit kind %v", kind))
}

func (r *Runner) structuredPluginError(dispatch *simulsysv1.DispatchWorkUnit, version string, plugErr *simulsysv1.StructuredError) *simulsysv1.WorkUnitCompleted {
	if plugErr.GetCode() == simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR {
		r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, "TRANSIENT_INFRA_ERROR")
	}
	return &simulsysv1.WorkUnitCompleted{
		LeaseId: dispatch.GetLeaseId(), SeqNo: r.seqNo.Add(1), WorkUnitId: dispatch.GetWorkUnitId(),
		AttemptNo: dispatch.GetAttemptNo(), UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED, Error: plugErr,
	}
}

func (r *Runner) invalidReportOutput(dispatch *simulsysv1.DispatchWorkUnit, version string, err error) *simulsysv1.WorkUnitCompleted {
	category := "INVALID_PLUGIN_OUTPUT"
	if errors.Is(err, gradereport.ErrReportTooLarge) {
		category = "REPORT_SIZE_EXCEEDED"
	}
	r.reg.RecordInfraFailure(dispatch.GetPluginId(), version, category)
	return r.buildFailedCompleted(dispatch, simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST, category, err.Error())
}

func (r *Runner) createTaskWorkDir(leaseID string) (string, error) {
	r.mu.Lock()
	root := r.workDir
	r.mu.Unlock()

	if root != "" {
		tasksRoot := filepath.Join(root, "tasks")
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
