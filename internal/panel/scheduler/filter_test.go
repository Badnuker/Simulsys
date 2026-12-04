package scheduler_test

import (
	"testing"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/scheduler"
)

func TestSelectNode_TwoStepHardFilter(t *testing.T) {
	idDraining := uuid.MustParse("01950000-0000-7000-8000-000000000001")
	idRedline := uuid.MustParse("01950000-0000-7000-8000-000000000002")
	idWrongVer := uuid.MustParse("01950000-0000-7000-8000-000000000003")
	idOpenCircuit := uuid.MustParse("01950000-0000-7000-8000-000000000004")
	idBusyCompat := uuid.MustParse("01950000-0000-7000-8000-000000000005")
	idReady := uuid.MustParse("01950000-0000-7000-8000-000000000006")

	makeNode := func(id uuid.UUID, version, circuit string, draining, redline bool, totalLW, availLW int32) controlplane.LiveNodeSnapshot {
		return controlplane.LiveNodeSnapshot{
			NodeID:       id,
			Capabilities: []string{"plugin:builtin.objective@^1.0"},
			Plugins: []*simulsysv1.PluginInfo{
				{
					PluginId:         "builtin.objective",
					Version:          version,
					PluginApiVersion: "v1",
					ExecutionMode:    "single_shot",
					CircuitState:     circuit,
				},
			},
			TotalCapacity:    &simulsysv1.PoolCapacity{LightweightSlots: totalLW},
			AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: availLW},
			Draining:         draining,
			DiskRedline:      redline,
		}
	}

	req := scheduler.DispatchRequirement{
		PluginID:             "builtin.objective",
		PluginVersion:        "1.0.0",
		RequiredCapabilities: []string{"plugin:builtin.objective@^1.0"},
		ExecutionClass:       simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
		Budget:               &simulsysv1.ResourceBudget{LightweightSlots: 1},
	}

	// Step A filters out draining, redline, incompatible major version (2.0.0), and open-circuit nodes.
	// Step B separates busy-but-compatible (avail=0) from ready (avail=2).
	nodes := []controlplane.LiveNodeSnapshot{
		makeNode(idDraining, "1.0.0", "closed", true, false, 4, 4),
		makeNode(idRedline, "1.0.0", "closed", false, true, 4, 4),
		makeNode(idWrongVer, "2.0.0", "closed", false, false, 4, 4),
		makeNode(idOpenCircuit, "1.0.0", "open", false, false, 4, 4),
		makeNode(idBusyCompat, "1.2.3", "closed", false, false, 4, 0),
		makeNode(idReady, "1.1.0", "closed", false, false, 4, 2),
	}

	res := scheduler.SelectNode(nodes, req, nil)
	if len(res.CompatibleNodes) != 2 {
		t.Fatalf("expected 2 Step-A compatible nodes (busy + ready), got %d", len(res.CompatibleNodes))
	}
	if res.SelectedNode == nil || res.SelectedNode.NodeID != idReady {
		t.Fatalf("expected Step-B selected node %s, got %+v", idReady, res.SelectedNode)
	}

	// When the ready node's 2 credits are reserved in-flight by Panel, Step A still has 2 compatible nodes,
	// while Step B selects nil (queues cleanly instead of marking unmatchable).
	reserved := map[uuid.UUID]scheduler.ReservedCredits{
		idReady: {LightweightSlots: 2},
	}
	resBusy := scheduler.SelectNode(nodes, req, reserved)
	if len(resBusy.CompatibleNodes) != 2 {
		t.Fatalf("expected 2 Step-A compatible nodes when all busy, got %d", len(resBusy.CompatibleNodes))
	}
	if resBusy.SelectedNode != nil {
		t.Fatalf("expected nil Step-B selection when credits exhausted, got %s", resBusy.SelectedNode.NodeID)
	}

	// When no node satisfies Step A (e.g. total capacity < needed), CompatibleNodes is empty.
	bigReq := req
	bigReq.Budget = &simulsysv1.ResourceBudget{LightweightSlots: 10}
	resUnmatchable := scheduler.SelectNode(nodes, bigReq, nil)
	if len(resUnmatchable.CompatibleNodes) != 0 || resUnmatchable.SelectedNode != nil {
		t.Fatalf("expected 0 compatible nodes when total capacity insufficient, got %+v", resUnmatchable)
	}
}
