package pluginhost

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/semver"
)

const DefaultCircuitOpenThreshold = 3

// BuiltinPlugin defines the standard ProblemPluginService contract plus declarative metadata
// for plugins compiled into simulsys-node (Tickets 05, 06, 09).
type BuiltinPlugin interface {
	simulsysv1.ProblemPluginServiceServer
	PluginID() string
	Version() string
	PluginAPIVersion() string
	ExecutionMode() string
	BaseCapabilities() []string
}

type pluginEntry struct {
	plugin               BuiltinPlugin
	enabled              bool
	circuitState         string // "closed", "open", "half_open"
	consecutiveInfraErrs int
	lastErrorCode        string
}

// Registry manages compiled-in Problem Plugins on Judge Node under strict explicit-enablement semantics:
// registering a plugin as available (compiled into the binary) NEVER enables or advertises it until
// explicitly matched by NodeConfig.EnabledPlugins.
type Registry struct {
	mu               sync.RWMutex
	entries          map[string]*pluginEntry // key: pluginID + "@" + version
	enabledSelectors []string
	circuitThreshold int
}

// NewRegistry creates a plugin Registry with explicit enabledSelectors (e.g. ["builtin.objective"] or ["builtin.objective@1.0.0"]).
func NewRegistry(enabledSelectors []string) *Registry {
	r := &Registry{
		entries:          make(map[string]*pluginEntry),
		circuitThreshold: DefaultCircuitOpenThreshold,
	}
	r.SetEnabledSelectors(enabledSelectors)
	return r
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
		entry.enabled = matchesAnySelector(r.enabledSelectors, entry.plugin.PluginID(), entry.plugin.Version())
	}
}

// RegisterAvailable registers a compiled-in plugin. It stays disabled unless matched by EnabledSelectors.
func (r *Registry) RegisterAvailable(p BuiltinPlugin) {
	if p == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	key := p.PluginID() + "@" + p.Version()
	r.entries[key] = &pluginEntry{
		plugin:       p,
		enabled:      matchesAnySelector(r.enabledSelectors, p.PluginID(), p.Version()),
		circuitState: "closed",
	}
}

// EnabledPluginInfos returns ONLY explicitly enabled plugins for NodeHello and heartbeat telemetry.
func (r *Registry) EnabledPluginInfos() []*simulsysv1.PluginInfo {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]*simulsysv1.PluginInfo, 0, len(r.entries))
	for _, e := range r.entries {
		if !e.enabled {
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

// EnabledCapabilities returns the deduplicated Node Capabilities contributed ONLY by explicitly enabled plugins.
func (r *Registry) EnabledCapabilities() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	capSet := make(map[string]struct{})
	for _, e := range r.entries {
		if !e.enabled {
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

// LookupEnabled finds an explicitly enabled plugin whose version satisfies ^major.minor.0 of requiredVersion (or exact match).
func (r *Registry) LookupEnabled(pluginID, requiredVersion string) (BuiltinPlugin, string, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()

	constraint := strings.TrimSpace(requiredVersion)
	if caret, err := semver.CaretConstraint(constraint); err == nil {
		constraint = caret
	}

	var best *pluginEntry
	for _, e := range r.entries {
		if !e.enabled || e.plugin.PluginID() != pluginID {
			continue
		}
		if e.circuitState == "open" {
			continue
		}
		if requiredVersion == "" || e.plugin.Version() == requiredVersion {
			return e.plugin, e.plugin.Version(), true
		}
		if ok, err := semver.Matches(constraint, e.plugin.Version()); err == nil && ok {
			if best == nil || e.plugin.Version() > best.plugin.Version() {
				best = e
			}
		}
	}
	if best != nil {
		return best.plugin, best.plugin.Version(), true
	}
	return nil, "", false
}

// RecordInfraFailure increments circuit-breaker failure stats for plugin crashes/timeouts/infra errors.
// MUST NEVER be called for PROBLEM_CONFIG_INVALID (ADR-0005 four-layer failure semantics).
func (r *Registry) RecordInfraFailure(pluginID, version, errCode string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[pluginID+"@"+version]
	if !ok {
		return
	}
	e.consecutiveInfraErrs++
	e.lastErrorCode = errCode
	if e.consecutiveInfraErrs >= r.circuitThreshold {
		e.circuitState = "open"
	}
}

// RecordSuccess resets consecutive infra failures on healthy execution.
func (r *Registry) RecordSuccess(pluginID, version string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[pluginID+"@"+version]
	if !ok {
		return
	}
	e.consecutiveInfraErrs = 0
	e.circuitState = "closed"
	e.lastErrorCode = ""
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

	plugin, resolvedVersion, ok := r.LookupEnabled(req.GetPluginId(), req.GetPluginVersion())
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
		resp    *simulsysv1.PluginValidateProblemResponse
		err     error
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
		r.RecordInfraFailure(req.GetPluginId(), resolvedVersion, "PLUGIN_TIMEOUT")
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
		r.RecordInfraFailure(req.GetPluginId(), resolvedVersion, "PLUGIN_CRASH")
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
		if callCtx.Err() != nil {
			r.RecordInfraFailure(req.GetPluginId(), resolvedVersion, "PLUGIN_TIMEOUT")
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
		r.RecordInfraFailure(req.GetPluginId(), resolvedVersion, "PLUGIN_ERROR")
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
		r.RecordInfraFailure(req.GetPluginId(), resolvedVersion, "EMPTY_RESPONSE")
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
			r.RecordInfraFailure(req.GetPluginId(), resolvedVersion, "TRANSIENT_INFRA_ERROR")
		case simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID:
			// Explicitly DO NOT count PROBLEM_CONFIG_INVALID toward circuit breaker (ADR-0005)!
		}
	} else if res.resp.GetValid() {
		r.RecordSuccess(req.GetPluginId(), resolvedVersion)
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
