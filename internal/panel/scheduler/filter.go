package scheduler

import (
	"github.com/google/uuid"

	"simulsys/internal/panel/controlplane"
)

// DispatchRequirement aliases the shared two-step hard-filter requirement in controlplane.
type DispatchRequirement = controlplane.DispatchRequirement

// ReservedCredits aliases in-flight Panel-side reserved credits in controlplane.
type ReservedCredits = controlplane.ReservedCredits

// FilterResult aliases the two-step hard-filter result in controlplane.
type FilterResult = controlplane.FilterResult

// SelectNode delegates to controlplane.SelectNode so FP-1 ValidateProblem and Work Unit
// scheduling share a single deterministic routing implementation.
func SelectNode(nodes []controlplane.LiveNodeSnapshot, req DispatchRequirement, reserved map[uuid.UUID]ReservedCredits) FilterResult {
	return controlplane.SelectNode(nodes, req, reserved)
}
