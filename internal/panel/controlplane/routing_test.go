package controlplane_test

import (
	"testing"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/controlplane"
)

func TestSelectNode_DeterministicTieBreak_TotalCapacityGate_AndValidationParity(t *testing.T) {
	idHigh := uuid.MustParse("00000000-0000-7000-8000-000000000002")
	idLow := uuid.MustParse("00000000-0000-7000-8000-000000000001")
	idZeroCap := uuid.MustParse("00000000-0000-7000-8000-000000000000")

	plugin := []*simulsysv1.PluginInfo{
		{PluginId: "builtin.objective", Version: "1.2.0", CircuitState: "closed"},
	}
	caps := []string{"plugin:builtin.objective@^1.2"}

	// Put idHigh BEFORE idLow in input slice to prove deterministic UUID tie-breaking regardless of map iteration order.
	nodes := []controlplane.LiveNodeSnapshot{
		{
			NodeID:           idZeroCap,
			Plugins:          plugin,
			Capabilities:     caps,
			TotalCapacity:    &simulsysv1.PoolCapacity{LightweightSlots: 0}, // incompatible static capacity
			AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: 4},
		},
		{
			NodeID:           idHigh,
			Plugins:          plugin,
			Capabilities:     caps,
			TotalCapacity:    &simulsysv1.PoolCapacity{LightweightSlots: 4},
			AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: 2},
		},
		{
			NodeID:           idLow,
			Plugins:          plugin,
			Capabilities:     caps,
			TotalCapacity:    &simulsysv1.PoolCapacity{LightweightSlots: 4},
			AvailableCredits: &simulsysv1.PoolCredits{LightweightSlots: 2},
		},
	}

	req := controlplane.DispatchRequirement{
		PluginID:             "builtin.objective",
		PluginVersion:        "1.0.0",
		RequiredCapabilities: []string{"plugin:builtin.objective@^1.0"},
		ExecutionClass:       simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT,
	}

	res := controlplane.SelectNode(nodes, req, nil)
	if len(res.CompatibleNodes) != 2 {
		t.Fatalf("expected 2 compatible nodes (excluding zero TotalCapacity), got %d", len(res.CompatibleNodes))
	}
	if res.SelectedNode == nil || res.SelectedNode.NodeID != idLow {
		t.Fatalf("expected deterministic lowest UUID %s on equal credits, got %+v", idLow, res.SelectedNode)
	}

	// Reserving 1 credit on idLow shifts preference to idHigh (2 free > 1 free).
	res2 := controlplane.SelectNode(nodes, req, map[uuid.UUID]controlplane.ReservedCredits{
		idLow: {LightweightSlots: 1},
	})
	if res2.SelectedNode == nil || res2.SelectedNode.NodeID != idHigh {
		t.Fatalf("expected %s after reserving 1 credit on %s, got %+v", idHigh, idLow, res2.SelectedNode)
	}
}
