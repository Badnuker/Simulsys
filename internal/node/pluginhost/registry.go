package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/semver"
)

const (
	DefaultCircuitOpenThreshold = 3
	DefaultCircuitCooldown      = 30 * time.Second

	CircuitStateClosed   = "closed"
	CircuitStateOpen     = "open"
	CircuitStateHalfOpen = "half_open"
)

// ErrPluginProcessCrashed is returned by an external plugin RPC wrapper when the backing
// subprocess exits unexpectedly mid-call. The supervisor already records the crash once
// per process generation so callers should return TRANSIENT_INFRA_ERROR without double-counting.
var ErrPluginProcessCrashed = errors.New("external plugin process exited unexpectedly")

// BuiltinPlugin defines the standard ProblemPluginService contract plus declarative metadata
// for Problem Plugins hosted by Judge Node (both statically built-in and supervised external plugins).
type BuiltinPlugin interface {
	simulsysv1.ProblemPluginServiceServer
	PluginID() string
	Version() string
	PluginAPIVersion() string
	ExecutionMode() string
	BaseCapabilities() []string
}

type pluginEntry struct {
	plugin                BuiltinPlugin
	semVer                semver.Version
	hasSemVer             bool
	enabled               bool
	ready                 bool
	processAlive          bool
	isExternal            bool
	circuitState          string // "closed", "open", "half_open"
	consecutiveInfraErrs  int
	lastErrorCode         string
	openedAt              time.Time
	halfOpenProbeInFlight bool
}

// ExecutionHandle tracks an admitted plugin call, enforcing single-probe admission during half_open
// and providing structured outcome reporting to the 3-state circuit breaker.
type ExecutionHandle struct {
	reg       *Registry
	pluginID  string
	version   string
	plugin    BuiltinPlugin
	halfOpen  bool
	mu        sync.Mutex
	completed bool
	released  bool
}

func (h *ExecutionHandle) Plugin() BuiltinPlugin { return h.plugin }
func (h *ExecutionHandle) Version() string       { return h.version }

// RecordSuccess marks the call as healthy, closing a half_open breaker or resetting failure streak.
func (h *ExecutionHandle) RecordSuccess() {
	h.mu.Lock()
	if h.completed {
		h.mu.Unlock()
		return
	}
	h.completed = true
	h.mu.Unlock()
	h.reg.RecordSuccess(h.pluginID, h.version)
}

// RecordNonInfraResponse marks a valid plugin response that is NOT an infrastructure failure
// (e.g., PROBLEM_CONFIG_INVALID): it NEVER increments the circuit breaker, and if this call
// was a half_open probe it proves plugin liveness and closes the breaker.
func (h *ExecutionHandle) RecordNonInfraResponse() {
	h.mu.Lock()
	if h.completed {
		h.mu.Unlock()
		return
	}
	h.completed = true
	wasHalfOpen := h.halfOpen
	h.mu.Unlock()
	if wasHalfOpen {
		h.reg.RecordSuccess(h.pluginID, h.version)
	}
}

// RecordInfraFailure increments circuit-breaker failure counts (or immediately re-opens from half_open).
func (h *ExecutionHandle) RecordInfraFailure(errCode string) {
	h.mu.Lock()
	if h.completed {
		h.mu.Unlock()
		return
	}
	h.completed = true
	h.mu.Unlock()
	h.reg.RecordInfraFailure(h.pluginID, h.version, errCode)
}

// RecordExternalCrash marks the handle completed for a crash already recorded by the supervisor.
// If this was a half_open probe, it ensures the breaker transitions back to open.
func (h *ExecutionHandle) RecordExternalCrash(errCode string) {
	h.mu.Lock()
	if h.completed {
		h.mu.Unlock()
		return
	}
	h.completed = true
	wasHalfOpen := h.halfOpen
	h.mu.Unlock()
	if wasHalfOpen {
		h.reg.RecordInfraFailure(h.pluginID, h.version, errCode)
	}
}

// Release releases any reserved half_open probe slot if the call ended without recording an outcome
// (for example, caller cancellation).
func (h *ExecutionHandle) Release() {
	h.mu.Lock()
	if h.released {
		h.mu.Unlock()
		return
	}
	h.released = true
	needClear := h.halfOpen && !h.completed
	h.mu.Unlock()
	if needClear {
		h.reg.releaseHalfOpenProbe(h.pluginID, h.version)
	}
}

// Registry manages both compiled-in and supervised external Problem Plugins on Judge Node under
// strict explicit-enablement semantics and a 3-state circuit breaker (closed/open/half_open).
type Registry struct {
	mu               sync.RWMutex
	entries          map[string]*pluginEntry // key: pluginID + "@" + version
	enabledSelectors []string
	circuitThreshold int
	circuitCooldown  time.Duration
	clk              clock.Clock
	logger           *slog.Logger
	onStateChange    func()
	supervisors      []*ExternalSupervisor
}

// NewRegistry creates a plugin Registry with explicit enabledSelectors (e.g. ["builtin.objective"] or ["builtin.objective@1.0.0"]).
func NewRegistry(enabledSelectors []string) *Registry {
	r := &Registry{
		entries:          make(map[string]*pluginEntry),
		circuitThreshold: DefaultCircuitOpenThreshold,
		circuitCooldown:  DefaultCircuitCooldown,
		clk:              clock.NewReal(),
		logger:           slog.Default(),
	}
	r.SetEnabledSelectors(enabledSelectors)
	return r
}

// SetClock injects a deterministic Clock for circuit breaker cooldowns, health probes, and backoff timers.
func (r *Registry) SetClock(clk clock.Clock) {
	if clk == nil {
		return
	}
	r.mu.Lock()
	r.clk = clk
	r.mu.Unlock()
}

// SetLogger injects a structured slog.Logger used by external plugin supervisors and log pumps.
func (r *Registry) SetLogger(l *slog.Logger) {
	if l == nil {
		return
	}
	r.mu.Lock()
	r.logger = l
	r.mu.Unlock()
}

// SetOnStateChange registers a callback invoked whenever plugin readiness or circuit state transitions
// (e.g., wired to Judge Node's urgent heartbeat trigger).
func (r *Registry) SetOnStateChange(fn func()) {
	r.mu.Lock()
	r.onStateChange = fn
	r.mu.Unlock()
}

// SetCircuitConfig customizes the circuit breaker failure threshold and open cooldown duration.
func (r *Registry) SetCircuitConfig(threshold int, cooldown time.Duration) {
	r.mu.Lock()
	if threshold > 0 {
		r.circuitThreshold = threshold
	}
	if cooldown > 0 {
		r.circuitCooldown = cooldown
	}
	r.mu.Unlock()
}

func (r *Registry) notifyStateChange() {
	r.mu.RLock()
	fn := r.onStateChange
	r.mu.RUnlock()
	if fn != nil {
		fn()
	}
}

// SetEnabledSelectors updates which compiled-in plugins are explicitly enabled by NodeConfig.
func (r *Registry) SetEnabledSelectors(selectors []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.enabledSelectors = make([]string, 0, len(selectors))
	for _, s := range selectors {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			r.enabledSelectors = append(r.enabledSelectors, trimmed)
		}
	}
	for _, entry := range r.entries {
		if !entry.isExternal {
			entry.enabled = matchesAnySelector(r.enabledSelectors, entry.plugin.PluginID(), entry.plugin.Version())
		}
	}
}

// RegisterAvailable registers a compiled-in plugin. It stays disabled unless matched by EnabledSelectors.
func (r *Registry) RegisterAvailable(p BuiltinPlugin) {
	if p == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	sv, err := semver.Parse(p.Version())
	key := p.PluginID() + "@" + p.Version()
	r.entries[key] = &pluginEntry{
		plugin:       p,
		semVer:       sv,
		hasSemVer:    err == nil,
		enabled:      matchesAnySelector(r.enabledSelectors, p.PluginID(), p.Version()),
		ready:        true,
		processAlive: true,
		circuitState: CircuitStateClosed,
	}
}

func (r *Registry) registerExternalEntry(p BuiltinPlugin, ready bool) {
	r.mu.Lock()
	sv, err := semver.Parse(p.Version())
	key := p.PluginID() + "@" + p.Version()
	r.entries[key] = &pluginEntry{
		plugin:       p,
		semVer:       sv,
		hasSemVer:    err == nil,
		enabled:      true,
		ready:        ready,
		processAlive: ready,
		isExternal:   true,
		circuitState: CircuitStateClosed,
	}
	r.mu.Unlock()
	if ready {
		r.notifyStateChange()
	}
}

func (r *Registry) setExternalProcessAlive(pluginID, version string, alive bool) {
	r.mu.Lock()
	e, ok := r.entries[pluginID+"@"+version]
	changed := false
	if ok && e.processAlive != alive {
		e.processAlive = alive
		changed = true
	}
	r.mu.Unlock()
	if changed {
		r.notifyStateChange()
	}
}

func (r *Registry) removeExternalEntry(pluginID, version string) {
	r.mu.Lock()
	key := pluginID + "@" + version
	_, existed := r.entries[key]
	delete(r.entries, key)
	r.mu.Unlock()
	if existed {
		r.notifyStateChange()
	}
}

// EnabledPluginInfos returns ONLY explicitly enabled, ready plugins for NodeHello and heartbeat telemetry.
func (r *Registry) EnabledPluginInfos() []*simulsysv1.PluginInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*simulsysv1.PluginInfo, 0, len(r.entries))
	for _, e := range r.entries {
		if !e.enabled || !e.ready {
			continue
		}
		out = append(out, &simulsysv1.PluginInfo{
			PluginId:         e.plugin.PluginID(),
			Version:          e.plugin.Version(),
			PluginApiVersion: e.plugin.PluginAPIVersion(),
			ExecutionMode:    e.plugin.ExecutionMode(),
			CircuitState:     e.circuitState,
			LastErrorCode:    e.lastErrorCode,
		})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].PluginId != out[j].PluginId {
			return out[i].PluginId < out[j].PluginId
		}
		return out[i].Version < out[j].Version
	})
	return out
}

// EnabledCapabilities returns the deduplicated Node Capabilities contributed ONLY by explicitly enabled,
// ready plugins whose circuit breaker is NOT open.
func (r *Registry) EnabledCapabilities() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	capSet := make(map[string]struct{})
	for _, e := range r.entries {
		if !e.enabled || !e.ready || !e.processAlive || e.circuitState == CircuitStateOpen {
			continue
		}
		caps := e.plugin.BaseCapabilities()
		if len(caps) == 0 {
			capSet[semver.PluginCapability(e.plugin.PluginID(), e.plugin.Version())] = struct{}{}
			continue
		}
		for _, c := range caps {
			if trimmed := strings.TrimSpace(c); trimmed != "" {
				capSet[trimmed] = struct{}{}
			}
		}
	}
	out := make([]string, 0, len(capSet))
	for c := range capSet {
		out = append(out, c)
	}
	sort.Strings(out)
	return out
}

func (r *Registry) selectEntryLocked(pluginID, requiredVersion string) *pluginEntry {
	constraint := strings.TrimSpace(requiredVersion)
	if caret, err := semver.CaretConstraint(constraint); err == nil {
		constraint = caret
	}

	var best *pluginEntry
	for _, e := range r.entries {
		if !e.enabled || !e.ready || !e.processAlive || e.plugin.PluginID() != pluginID {
			continue
		}
		if e.circuitState == CircuitStateOpen {
			continue
		}
		if requiredVersion == "" {
			if best == nil || compareEntries(e, best) > 0 {
				best = e
			}
			continue
		}
		if e.plugin.Version() == requiredVersion {
			return e
		}
		if ok, err := semver.Matches(constraint, e.plugin.Version()); err == nil && ok {
			if best == nil || compareEntries(e, best) > 0 {
				best = e
			}
		}
	}
	return best
}

func compareEntries(a, b *pluginEntry) int {
	if a.hasSemVer && b.hasSemVer {
		return semver.Compare(a.semVer, b.semVer)
	}
	return strings.Compare(a.plugin.Version(), b.plugin.Version())
}

// LookupEnabled finds an explicitly enabled, non-open plugin whose version satisfies ^major.minor.0
// of requiredVersion (or exact match).
func (r *Registry) LookupEnabled(pluginID, requiredVersion string) (BuiltinPlugin, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	best := r.selectEntryLocked(pluginID, requiredVersion)
	if best == nil {
		return nil, "", false
	}
	return best.plugin, best.plugin.Version(), true
}

// AcquireExecution resolves an enabled plugin and enforces single-probe admission when half_open.
func (r *Registry) AcquireExecution(pluginID, requiredVersion string) (*ExecutionHandle, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	best := r.selectEntryLocked(pluginID, requiredVersion)
	if best == nil {
		return nil, false
	}
	halfOpen := false
	if best.circuitState == CircuitStateHalfOpen {
		if best.halfOpenProbeInFlight {
			return nil, false
		}
		best.halfOpenProbeInFlight = true
		halfOpen = true
	}
	return &ExecutionHandle{
		reg:      r,
		pluginID: best.plugin.PluginID(),
		version:  best.plugin.Version(),
		plugin:   best.plugin,
		halfOpen: halfOpen,
	}, true
}

func (r *Registry) releaseHalfOpenProbe(pluginID, version string) {
	r.mu.Lock()
	if e, ok := r.entries[pluginID+"@"+version]; ok {
		e.halfOpenProbeInFlight = false
	}
	r.mu.Unlock()
}

// RecordInfraFailure increments circuit-breaker failure stats for plugin crashes/timeouts/health/infra errors.
// MUST NEVER be called for PROBLEM_CONFIG_INVALID (ADR-0005 four-layer failure semantics).
func (r *Registry) RecordInfraFailure(pluginID, version, errCode string) {
	r.mu.Lock()
	e, ok := r.entries[pluginID+"@"+version]
	if !ok {
		r.mu.Unlock()
		return
	}
	prevState := e.circuitState
	e.lastErrorCode = errCode

	if e.circuitState == CircuitStateHalfOpen {
		e.circuitState = CircuitStateOpen
		e.openedAt = r.clk.Now()
		e.halfOpenProbeInFlight = false
		e.consecutiveInfraErrs = max(e.consecutiveInfraErrs+1, r.circuitThreshold)
	} else {
		e.consecutiveInfraErrs++
		if e.consecutiveInfraErrs >= r.circuitThreshold && e.circuitState != CircuitStateOpen {
			e.circuitState = CircuitStateOpen
			e.openedAt = r.clk.Now()
		}
	}
	changed := e.circuitState != prevState
	r.mu.Unlock()

	if changed {
		r.notifyStateChange()
	}
}

// RecordSuccess resets consecutive infra failures and transitions half_open -> closed.
func (r *Registry) RecordSuccess(pluginID, version string) {
	r.mu.Lock()
	e, ok := r.entries[pluginID+"@"+version]
	if !ok {
		r.mu.Unlock()
		return
	}
	prevState := e.circuitState
	e.consecutiveInfraErrs = 0
	e.circuitState = CircuitStateClosed
	e.lastErrorCode = ""
	e.halfOpenProbeInFlight = false
	changed := prevState != CircuitStateClosed
	r.mu.Unlock()

	if changed {
		r.notifyStateChange()
	}
}

// TryEnterHalfOpen transitions an open circuit to half_open if the cooldown period has elapsed
// AND the plugin's health probe reports SERVING.
func (r *Registry) TryEnterHalfOpen(pluginID, version string, healthServing bool) bool {
	if !healthServing {
		return false
	}
	r.mu.Lock()
	e, ok := r.entries[pluginID+"@"+version]
	if !ok || e.circuitState != CircuitStateOpen {
		r.mu.Unlock()
		return false
	}
	if r.clk.Since(e.openedAt) < r.circuitCooldown {
		r.mu.Unlock()
		return false
	}
	e.circuitState = CircuitStateHalfOpen
	e.halfOpenProbeInFlight = false
	r.mu.Unlock()

	r.notifyStateChange()
	return true
}

// CircuitStats returns (circuitState, consecutiveInfraFailures) for tests and diagnostics.
func (r *Registry) CircuitStats(pluginID, version string) (string, int) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.entries[pluginID+"@"+version]
	if !ok {
		return "", 0
	}
	return e.circuitState, e.consecutiveInfraErrs
}

// CircuitCooldown returns the configured open-to-half_open cooldown duration.
func (r *Registry) CircuitCooldown() time.Duration {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.circuitCooldown
}

// ExternalSupervisorFor returns the active ExternalSupervisor for (pluginID, version), if any.
func (r *Registry) ExternalSupervisorFor(pluginID, version string) *ExternalSupervisor {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, sup := range r.supervisors {
		if sup.pkg.Manifest.PluginID == pluginID && sup.pkg.Manifest.Version == version {
			return sup
		}
	}
	return nil
}

// HandleValidateProblem executes an independent FP-1 ValidateProblem request on Judge Node:
// - Reserves 1 lightweight Credit slot and ALWAYS releases it before returning.
// - Cancels plugin Context immediately when deadline_ms expires or node shuts down.
// - Recovers plugin panics as PLUGIN_CRASH -> records circuit failure + returns TRANSIENT_INFRA_ERROR.
// - PROBLEM_CONFIG_INVALID NEVER counts toward circuit-breaker statistics.
func (r *Registry) HandleValidateProblem(
	ctx context.Context,
	req *simulsysv1.DispatchValidateProblem,
	p *pool.Pool,
	sendFn func(*simulsysv1.NodeToPanelMessage) error,
	urgentHB func(),
	datasetDirFn func(digest string) string,
	clk clock.Clock,
) {
	if req == nil || sendFn == nil {
		return
	}
	if clk == nil {
		clk = clock.NewReal()
	}

	reqID := req.GetValidationRequestId()
	leaseKey := "validate:" + reqID
	if err := p.Acquire(leaseKey, simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT, &simulsysv1.ResourceBudget{LightweightSlots: 1}); err != nil {
		_ = sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
				ValidateResp: &simulsysv1.ValidateProblemResponse{
					ValidationRequestId: reqID,
					Valid:               false,
					Error: &simulsysv1.StructuredError{
						Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
						Category: "INSUFFICIENT_CREDIT",
						Message:  err.Error(),
					},
				},
			},
		})
		return
	}
	if urgentHB != nil {
		urgentHB()
	}
	defer func() {
		p.Release(leaseKey)
		if urgentHB != nil {
			urgentHB()
		}
	}()

	execHandle, ok := r.AcquireExecution(req.GetPluginId(), req.GetPluginVersion())
	if !ok {
		_ = sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
				ValidateResp: &simulsysv1.ValidateProblemResponse{
					ValidationRequestId: reqID,
					Valid:               false,
					Error: &simulsysv1.StructuredError{
						Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
						Category: "PLUGIN_UNAVAILABLE",
						Message:  fmt.Sprintf("plugin %s@%s is not enabled or circuit-open on this node", req.GetPluginId(), req.GetPluginVersion()),
					},
				},
			},
		})
		return
	}
	defer execHandle.Release()
	plugin := execHandle.Plugin()

	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	var deadlineTimer clock.Timer
	timedOut := make(chan struct{}, 1)
	if req.GetDeadlineMs() > 0 {
		deadlineTimer = clk.NewTimer(time.Duration(req.GetDeadlineMs()) * time.Millisecond)
		defer deadlineTimer.Stop()
		go func() {
			select {
			case <-deadlineTimer.C():
				select {
				case timedOut <- struct{}{}:
				default:
				}
				cancel()
			case <-callCtx.Done():
			}
		}()
	}

	var datasetDir string
	if datasetDirFn != nil && req.GetDatasetDigest() != "" {
		datasetDir = datasetDirFn(req.GetDatasetDigest())
	}

	type callResult struct {
		resp     *simulsysv1.PluginValidateProblemResponse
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
		resp, err := plugin.ValidateProblem(callCtx, &simulsysv1.ValidateProblemRequest{
			ProblemConfigJson: req.GetProblemConfigJson(),
			DatasetDir:        datasetDir,
			DatasetDigest:     req.GetDatasetDigest(),
			TaskToken:         req.GetDataAccessToken(),
		})
		doneCh <- callResult{resp: resp, err: err}
	}()

	var res callResult
	select {
	case res = <-doneCh:
	case <-timedOut:
		cancel()
		execHandle.RecordInfraFailure("PLUGIN_TIMEOUT")
		_ = sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
				ValidateResp: &simulsysv1.ValidateProblemResponse{
					ValidationRequestId: reqID,
					Valid:               false,
					Error: &simulsysv1.StructuredError{
						Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
						Category: "PLUGIN_TIMEOUT",
						Message:  "ValidateProblem exceeded deadline_ms",
					},
				},
			},
		})
		return
	case <-ctx.Done():
		cancel()
		return
	}

	if res.panicked != nil {
		cancel()
		execHandle.RecordInfraFailure("PLUGIN_CRASH")
		_ = sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
				ValidateResp: &simulsysv1.ValidateProblemResponse{
					ValidationRequestId: reqID,
					Valid:               false,
					Error: &simulsysv1.StructuredError{
						Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
						Category: "PLUGIN_CRASH",
						Message:  fmt.Sprintf("plugin panicked during ValidateProblem: %v", res.panicked),
					},
				},
			},
		})
		return
	}

	if res.err != nil {
		if errors.Is(res.err, ErrPluginProcessCrashed) {
			execHandle.RecordExternalCrash("PLUGIN_CRASH")
			_ = sendFn(&simulsysv1.NodeToPanelMessage{
				Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
					ValidateResp: &simulsysv1.ValidateProblemResponse{
						ValidationRequestId: reqID,
						Valid:               false,
						Error: &simulsysv1.StructuredError{
							Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
							Category: "PLUGIN_CRASH",
							Message:  res.err.Error(),
						},
					},
				},
			})
			return
		}
		if callCtx.Err() != nil {
			execHandle.RecordInfraFailure("PLUGIN_TIMEOUT")
			_ = sendFn(&simulsysv1.NodeToPanelMessage{
				Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
					ValidateResp: &simulsysv1.ValidateProblemResponse{
						ValidationRequestId: reqID,
						Valid:               false,
						Error: &simulsysv1.StructuredError{
							Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
							Category: "PLUGIN_TIMEOUT",
							Message:  res.err.Error(),
						},
					},
				},
			})
			return
		}
		execHandle.RecordInfraFailure("PLUGIN_ERROR")
		_ = sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
				ValidateResp: &simulsysv1.ValidateProblemResponse{
					ValidationRequestId: reqID,
					Valid:               false,
					Error: &simulsysv1.StructuredError{
						Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
						Category: "PLUGIN_ERROR",
						Message:  res.err.Error(),
					},
				},
			},
		})
		return
	}

	if res.resp == nil {
		execHandle.RecordInfraFailure("EMPTY_RESPONSE")
		_ = sendFn(&simulsysv1.NodeToPanelMessage{
			Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
				ValidateResp: &simulsysv1.ValidateProblemResponse{
					ValidationRequestId: reqID,
					Valid:               false,
					Error: &simulsysv1.StructuredError{
						Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
						Category: "PLUGIN_ERROR",
						Message:  "plugin returned empty ValidateProblem response",
					},
				},
			},
		})
		return
	}

	if res.resp.GetError() != nil {
		switch res.resp.GetError().GetCode() {
		case simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR:
			execHandle.RecordInfraFailure("TRANSIENT_INFRA_ERROR")
		case simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID:
			// Explicitly DO NOT count PROBLEM_CONFIG_INVALID toward circuit breaker (ADR-0005)!
			execHandle.RecordNonInfraResponse()
		default:
			execHandle.RecordNonInfraResponse()
		}
	} else {
		execHandle.RecordSuccess()
	}

	_ = sendFn(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_ValidateResp{
			ValidateResp: &simulsysv1.ValidateProblemResponse{
				ValidationRequestId: reqID,
				Valid:               res.resp.GetValid(),
				Diagnostics:         res.resp.GetDiagnostics(),
				DerivedSummaryJson:  res.resp.GetDerivedSummaryJson(),
				Error:               res.resp.GetError(),
			},
		},
	})
}

func matchesAnySelector(selectors []string, pluginID, version string) bool {
	full := pluginID + "@" + version
	for _, sel := range selectors {
		if sel == pluginID || sel == full {
			return true
		}
		if strings.HasPrefix(sel, pluginID+"@") {
			constraint := strings.TrimPrefix(sel, pluginID+"@")
			if ok, err := semver.Matches(constraint, version); err == nil && ok {
				return true
			}
		}
	}
	return false
}
