package scheduler

import (
	"sort"
	"strings"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/shared/semver"
)

// DispatchRequirement describes the capability, plugin version, Execution Class, and ResourceBudget
// required to schedule a single Work Unit.
type DispatchRequirement struct {
	PluginID             string
	PluginVersion        string
	RequiredCapabilities []string
	ExecutionClass       simulsysv1.ExecutionClass
	Budget               *simulsysv1.ResourceBudget
}

// ReservedCredits tracks in-flight Panel-side dispatched credits not yet reflected in a Judge Node's heartbeat.
type ReservedCredits struct {
	LightweightSlots       int32
	IsolatedSingleSlots    int32
	IsolatedSingleMemoryMB int64
	HeavyParallelCPUCores  int32
	HeavyParallelMemoryMB  int64
}

// FilterResult captures both phases of the two-step hard filter (ADR-0003):
// - CompatibleNodes (Step A): online, non-Draining, non-redline nodes whose plugins, capabilities,
//   and static TotalCapacity can execute the Work Unit (empty => unmatchable).
// - SelectedNode (Step B): best node from CompatibleNodes with sufficient real-time AvailableCredits
//   (nil when CompatibleNodes is non-empty => normal queueing under load, NOT unmatchable).
type FilterResult struct {
	CompatibleNodes []controlplane.LiveNodeSnapshot
	SelectedNode    *controlplane.LiveNodeSnapshot
}

// SelectNode executes the two-step hard filter deterministically over live Judge Node snapshots.
func SelectNode(nodes []controlplane.LiveNodeSnapshot, req DispatchRequirement, reserved map[uuid.UUID]ReservedCredits) FilterResult {
	constraint := strings.TrimSpace(req.PluginVersion)
	if caret, err := semver.CaretConstraint(constraint); err == nil {
		constraint = caret
	}

	var compatible []controlplane.LiveNodeSnapshot
	for _, sn := range nodes {
		if sn.Draining || sn.DiskRedline {
			continue
		}
		if !nodeHasHealthyPlugin(sn.Plugins, req.PluginID, constraint) {
			continue
		}
		if !nodeSatisfiesAllCapabilities(sn.Capabilities, req.RequiredCapabilities) {
			continue
		}
		if !totalCapacityFits(sn.TotalCapacity, req.ExecutionClass, req.Budget) {
			continue
		}
		compatible = append(compatible, sn)
	}

	if len(compatible) == 0 {
		return FilterResult{}
	}

	// Deterministic ordering before Step B tie-breaking.
	sort.Slice(compatible, func(i, j int) bool {
		return compatible[i].NodeID.String() < compatible[j].NodeID.String()
	})

	var (
		bestIdx   = -1
		bestScore int64
	)
	for i, sn := range compatible {
		var res ReservedCredits
		if reserved != nil {
			res = reserved[sn.NodeID]
		}
		fits, score := availableCreditsFit(sn.AvailableCredits, res, req.ExecutionClass, req.Budget)
		if !fits {
			continue
		}
		if bestIdx == -1 || score > bestScore {
			bestIdx = i
			bestScore = score
		}
	}

	out := FilterResult{CompatibleNodes: compatible}
	if bestIdx >= 0 {
		chosen := compatible[bestIdx]
		out.SelectedNode = &chosen
	}
	return out
}

func nodeHasHealthyPlugin(plugins []*simulsysv1.PluginInfo, pluginID, constraint string) bool {
	for _, p := range plugins {
		if p.GetPluginId() != pluginID {
			continue
		}
		if strings.EqualFold(p.GetCircuitState(), "open") {
			continue
		}
		if ok, err := semver.Matches(constraint, p.GetVersion()); err == nil && ok {
			return true
		}
	}
	return false
}

func nodeSatisfiesAllCapabilities(nodeCaps, required []string) bool {
	for _, req := range required {
		if !semver.NodeSatisfiesCapability(nodeCaps, req) {
			return false
		}
	}
	return true
}

func totalCapacityFits(cap *simulsysv1.PoolCapacity, class simulsysv1.ExecutionClass, budget *simulsysv1.ResourceBudget) bool {
	if cap == nil {
		return false
	}
	switch class {
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT:
		need := int32(1)
		if budget != nil && budget.GetLightweightSlots() > 0 {
			need = budget.GetLightweightSlots()
		}
		return cap.GetLightweightSlots() >= need

	case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
		mem := int64(0)
		if budget != nil && budget.GetMemoryMb() > 0 {
			mem = budget.GetMemoryMb()
		}
		return cap.GetIsolatedSingleSlots() >= 1 && cap.GetIsolatedSingleMemoryMb() >= mem

	case simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL:
		cores := int32(1)
		mem := int64(0)
		if budget != nil {
			if budget.GetCpuCores() > 0 {
				cores = budget.GetCpuCores()
			}
			if budget.GetMemoryMb() > 0 {
				mem = budget.GetMemoryMb()
			}
		}
		return cap.GetHeavyParallelCpuCores() >= cores && cap.GetHeavyParallelMemoryMb() >= mem

	default:
		return false
	}
}

func availableCreditsFit(avail *simulsysv1.PoolCredits, res ReservedCredits, class simulsysv1.ExecutionClass, budget *simulsysv1.ResourceBudget) (bool, int64) {
	if avail == nil {
		return false, 0
	}
	switch class {
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT:
		need := int32(1)
		if budget != nil && budget.GetLightweightSlots() > 0 {
			need = budget.GetLightweightSlots()
		}
		free := avail.GetLightweightSlots() - res.LightweightSlots
		return free >= need, int64(free)

	case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
		mem := int64(0)
		if budget != nil && budget.GetMemoryMb() > 0 {
			mem = budget.GetMemoryMb()
		}
		freeSlots := avail.GetIsolatedSingleSlots() - res.IsolatedSingleSlots
		freeMem := avail.GetIsolatedSingleMemoryMb() - res.IsolatedSingleMemoryMB
		return freeSlots >= 1 && freeMem >= mem, int64(freeSlots)*100000 + freeMem

	case simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL:
		cores := int32(1)
		mem := int64(0)
		if budget != nil {
			if budget.GetCpuCores() > 0 {
				cores = budget.GetCpuCores()
			}
			if budget.GetMemoryMb() > 0 {
				mem = budget.GetMemoryMb()
			}
		}
		freeCores := avail.GetHeavyParallelCpuCores() - res.HeavyParallelCPUCores
		freeMem := avail.GetHeavyParallelMemoryMb() - res.HeavyParallelMemoryMB
		return freeCores >= cores && freeMem >= mem, int64(freeCores)*100000 + freeMem

	default:
		return false, 0
	}
}
