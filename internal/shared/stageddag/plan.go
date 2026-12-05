package stageddag

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

const (
	// MaxStages is the hard upper bound on declared stages in an Execution Plan.
	MaxStages = 64
	// MaxTotalUnits is the hard upper bound on total Stage Units across all stages.
	MaxTotalUnits = 2048
	// MaxUnitPayloadBytes is the hard upper bound on a single Stage Unit's unit_payload JSON.
	MaxUnitPayloadBytes = 64 * 1024

	// Reserved internal Stage/Unit IDs for Plan and implicit Aggregate Work Units.
	PlanStageID      = "__plan"
	PlanUnitID       = "__plan"
	AggregateStageID = "__aggregate"
	AggregateUnitID  = "__aggregate"

	// Canonical gate_policy values.
	GatePolicyAllUnitsPassed = "all_units_passed"
	GatePolicyAnyUnitPassed  = "any_unit_passed"
	GatePolicyAlways         = "always"

	// Execution Class labels matching work_units.execution_class.
	ExecutionClassLightweight    = "lightweight"
	ExecutionClassIsolatedSingle = "isolated_single"
	ExecutionClassHeavyParallel  = "heavy_parallel"
)

// ErrInvalidPlan indicates an Execution Plan failed static validation.
var ErrInvalidPlan = errors.New("invalid execution plan")

// ExecutionPlan is the declarative Stage DAG produced by a staged_dag plugin's Plan RPC.
type ExecutionPlan struct {
	Stages []StageSpec `json:"stages"`
}

// StageSpec declares one logical Stage in an Execution Plan.
type StageSpec struct {
	StageID              string          `json:"stage_id"`
	Kind                 string          `json:"kind,omitempty"`
	DependsOn            []string        `json:"depends_on,omitempty"`
	GatePolicy           string          `json:"gate_policy,omitempty"`
	RequiredCapabilities []string        `json:"required_capabilities,omitempty"`
	ToolchainImage       string          `json:"toolchain_image,omitempty"`
	OutputSlots          []string        `json:"output_slots,omitempty"`
	Units                []StageUnitSpec `json:"units"`
}

// StageUnitSpec declares one independently schedulable Stage Unit within a Stage.
type StageUnitSpec struct {
	UnitID               string                       `json:"unit_id"`
	ExecutionClass       string                       `json:"execution_class"`
	ResourceBudget       *ResourceBudgetSpec          `json:"resource_budget,omitempty"`
	RequiredCapabilities []string                     `json:"required_capabilities,omitempty"`
	ToolchainImage       string                       `json:"toolchain_image,omitempty"`
	InputArtifacts       map[string]ArtifactInputSpec `json:"input_artifacts,omitempty"`
	OutputSlots          []string                     `json:"output_slots,omitempty"`
	FailFastGroup        string                       `json:"fail_fast_group,omitempty"`
	UnitPayload          json.RawMessage              `json:"unit_payload,omitempty"`
}

// ResourceBudgetSpec specifies the resource capacity requested by a Stage Unit.
type ResourceBudgetSpec struct {
	LightweightSlots int32 `json:"lightweight_slots,omitempty"`
	CPUCores         int32 `json:"cpu_cores,omitempty"`
	MemoryMB         int64 `json:"memory_mb,omitempty"`
	TimeoutMS        int64 `json:"timeout_ms,omitempty"`
}

// ArtifactInputSpec binds a local input alias to a named output from a strict topological ancestor Stage.
type ArtifactInputSpec struct {
	FromStage  string `json:"from_stage"`
	FromUnit   string `json:"from_unit,omitempty"`
	OutputName string `json:"output_name"`
}

// ToProto converts a ResourceBudgetSpec to the control-plane protobuf ResourceBudget.
func (b *ResourceBudgetSpec) ToProto() *simulsysv1.ResourceBudget {
	if b == nil {
		return nil
	}
	return &simulsysv1.ResourceBudget{
		LightweightSlots: b.LightweightSlots,
		CpuCores:         b.CPUCores,
		MemoryMb:         b.MemoryMB,
		TimeoutMs:        b.TimeoutMS,
	}
}

// RootStages returns all stages in plan order that have no dependencies.
func (p *ExecutionPlan) RootStages() []StageSpec {
	var roots []StageSpec
	for _, st := range p.Stages {
		if len(st.DependsOn) == 0 {
			roots = append(roots, st)
		}
	}
	return roots
}

// FindUnit locates the StageSpec and StageUnitSpec for (stageID, unitID).
func (p *ExecutionPlan) FindUnit(stageID, unitID string) (StageSpec, StageUnitSpec, bool) {
	for _, st := range p.Stages {
		if st.StageID != stageID {
			continue
		}
		for _, u := range st.Units {
			if u.UnitID == unitID {
				return st, u, true
			}
		}
	}
	return StageSpec{}, StageUnitSpec{}, false
}

// ValidateExecutionPlan parses, normalizes, and strictly validates an Execution Plan JSON document.
func ValidateExecutionPlan(raw []byte) (*ExecutionPlan, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, fmt.Errorf("%w: empty execution_plan_json", ErrInvalidPlan)
	}
	var plan ExecutionPlan
	if err := json.Unmarshal(trimmed, &plan); err != nil {
		return nil, fmt.Errorf("%w: malformed execution_plan_json: %v", ErrInvalidPlan, err)
	}
	if len(plan.Stages) == 0 {
		return nil, fmt.Errorf("%w: stages must be non-empty", ErrInvalidPlan)
	}
	if len(plan.Stages) > MaxStages {
		return nil, fmt.Errorf("%w: stages count %d exceeds limit %d", ErrInvalidPlan, len(plan.Stages), MaxStages)
	}

	stageByID := make(map[string]*StageSpec, len(plan.Stages))
	unitsByStage := make(map[string]map[string]*StageUnitSpec, len(plan.Stages))
	totalUnits := 0

	for i := range plan.Stages {
		st := &plan.Stages[i]
		st.StageID = strings.TrimSpace(st.StageID)
		if st.StageID == "" {
			return nil, fmt.Errorf("%w: stages[%d].stage_id is required", ErrInvalidPlan, i)
		}
		if st.StageID == PlanStageID || st.StageID == AggregateStageID {
			return nil, fmt.Errorf("%w: stage_id %q is reserved", ErrInvalidPlan, st.StageID)
		}
		if _, dup := stageByID[st.StageID]; dup {
			return nil, fmt.Errorf("%w: duplicate stage_id %q", ErrInvalidPlan, st.StageID)
		}

		st.Kind = strings.TrimSpace(st.Kind)
		if strings.EqualFold(st.Kind, "aggregate") || strings.EqualFold(st.Kind, "plan") {
			return nil, fmt.Errorf("%w: stage %q must not declare reserved kind %q", ErrInvalidPlan, st.StageID, st.Kind)
		}

		st.GatePolicy = strings.TrimSpace(st.GatePolicy)
		if st.GatePolicy == "" {
			st.GatePolicy = GatePolicyAllUnitsPassed
		}
		switch st.GatePolicy {
		case GatePolicyAllUnitsPassed, GatePolicyAnyUnitPassed, GatePolicyAlways:
		default:
			return nil, fmt.Errorf("%w: stage %q has invalid gate_policy %q", ErrInvalidPlan, st.StageID, st.GatePolicy)
		}

		if err := validateCapabilities(st.RequiredCapabilities, fmt.Sprintf("stage %q", st.StageID)); err != nil {
			return nil, err
		}

		if len(st.Units) == 0 {
			return nil, fmt.Errorf("%w: stage %q must contain at least one unit", ErrInvalidPlan, st.StageID)
		}
		totalUnits += len(st.Units)
		if totalUnits > MaxTotalUnits {
			return nil, fmt.Errorf("%w: total stage units %d exceeds limit %d", ErrInvalidPlan, totalUnits, MaxTotalUnits)
		}

		unitMap := make(map[string]*StageUnitSpec, len(st.Units))
		for j := range st.Units {
			u := &st.Units[j]
			u.UnitID = strings.TrimSpace(u.UnitID)
			if u.UnitID == "" {
				return nil, fmt.Errorf("%w: stage %q units[%d].unit_id is required", ErrInvalidPlan, st.StageID, j)
			}
			if _, dup := unitMap[u.UnitID]; dup {
				return nil, fmt.Errorf("%w: duplicate unit_id %q in stage %q", ErrInvalidPlan, u.UnitID, st.StageID)
			}

			u.ExecutionClass = strings.TrimSpace(u.ExecutionClass)
			if err := validateExecutionClassAndBudget(st.StageID, u.UnitID, u.ExecutionClass, u.ResourceBudget); err != nil {
				return nil, err
			}
			if err := validateCapabilities(u.RequiredCapabilities, fmt.Sprintf("unit %q/%q", st.StageID, u.UnitID)); err != nil {
				return nil, err
			}

			payload := bytes.TrimSpace(u.UnitPayload)
			if len(payload) == 0 || bytes.Equal(payload, []byte("null")) {
				u.UnitPayload = json.RawMessage(`{}`)
			} else {
				if len(payload) > MaxUnitPayloadBytes {
					return nil, fmt.Errorf("%w: unit %q/%q unit_payload (%d bytes) exceeds limit %d", ErrInvalidPlan, st.StageID, u.UnitID, len(payload), MaxUnitPayloadBytes)
				}
				if !json.Valid(payload) {
					return nil, fmt.Errorf("%w: unit %q/%q unit_payload is not valid JSON", ErrInvalidPlan, st.StageID, u.UnitID)
				}
				u.UnitPayload = payload
			}

			u.FailFastGroup = strings.TrimSpace(u.FailFastGroup)
			unitMap[u.UnitID] = u
		}

		stageByID[st.StageID] = st
		unitsByStage[st.StageID] = unitMap
	}

	// Validate depends_on references and check DAG acyclicity via Kahn's algorithm.
	inDegree := make(map[string]int, len(plan.Stages))
	dependents := make(map[string][]string, len(plan.Stages))
	for i := range plan.Stages {
		st := &plan.Stages[i]
		seenDep := make(map[string]struct{}, len(st.DependsOn))
		dedup := make([]string, 0, len(st.DependsOn))
		for _, dep := range st.DependsOn {
			dep = strings.TrimSpace(dep)
			if dep == "" {
				return nil, fmt.Errorf("%w: stage %q has empty depends_on entry", ErrInvalidPlan, st.StageID)
			}
			if dep == st.StageID {
				return nil, fmt.Errorf("%w: stage %q cannot depend on itself", ErrInvalidPlan, st.StageID)
			}
			if _, ok := stageByID[dep]; !ok {
				return nil, fmt.Errorf("%w: stage %q depends on unknown stage %q", ErrInvalidPlan, st.StageID, dep)
			}
			if _, dup := seenDep[dep]; dup {
				continue
			}
			seenDep[dep] = struct{}{}
			dedup = append(dedup, dep)
			dependents[dep] = append(dependents[dep], st.StageID)
			inDegree[st.StageID]++
		}
		st.DependsOn = dedup
	}

	queue := make([]string, 0, len(plan.Stages))
	for _, st := range plan.Stages {
		if inDegree[st.StageID] == 0 {
			queue = append(queue, st.StageID)
		}
	}
	topoOrder := make([]string, 0, len(plan.Stages))
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		topoOrder = append(topoOrder, cur)
		for _, next := range dependents[cur] {
			inDegree[next]--
			if inDegree[next] == 0 {
				queue = append(queue, next)
			}
		}
	}
	if len(topoOrder) != len(plan.Stages) {
		return nil, fmt.Errorf("%w: depends_on graph contains a cycle", ErrInvalidPlan)
	}

	// Compute strict topological ancestors for every stage.
	ancestors := make(map[string]map[string]struct{}, len(plan.Stages))
	for _, id := range topoOrder {
		anc := make(map[string]struct{})
		for _, dep := range stageByID[id].DependsOn {
			anc[dep] = struct{}{}
			for grand := range ancestors[dep] {
				anc[grand] = struct{}{}
			}
		}
		ancestors[id] = anc
	}

	// Validate input_artifacts strictly reference topological ancestors and declared slots.
	for i := range plan.Stages {
		st := &plan.Stages[i]
		anc := ancestors[st.StageID]
		for j := range st.Units {
			u := &st.Units[j]
			for alias, spec := range u.InputArtifacts {
				if err := validateArtifactAlias(alias); err != nil {
					return nil, fmt.Errorf("%w: unit %q/%q input_artifacts alias %q: %v", ErrInvalidPlan, st.StageID, u.UnitID, alias, err)
				}
				spec.FromStage = strings.TrimSpace(spec.FromStage)
				spec.FromUnit = strings.TrimSpace(spec.FromUnit)
				spec.OutputName = strings.TrimSpace(spec.OutputName)
				if spec.FromStage == "" || spec.OutputName == "" {
					return nil, fmt.Errorf("%w: unit %q/%q input_artifacts[%q] requires from_stage and output_name", ErrInvalidPlan, st.StageID, u.UnitID, alias)
				}
				if _, isAnc := anc[spec.FromStage]; !isAnc {
					return nil, fmt.Errorf("%w: unit %q/%q input_artifacts[%q] references stage %q which is not a strict topological ancestor", ErrInvalidPlan, st.StageID, u.UnitID, alias, spec.FromStage)
				}
				if spec.FromUnit != "" {
					upUnit, ok := unitsByStage[spec.FromStage][spec.FromUnit]
					if !ok {
						return nil, fmt.Errorf("%w: unit %q/%q input_artifacts[%q] references unknown unit %q in stage %q", ErrInvalidPlan, st.StageID, u.UnitID, alias, spec.FromUnit, spec.FromStage)
					}
					if len(upUnit.OutputSlots) > 0 && !containsString(upUnit.OutputSlots, spec.OutputName) {
						return nil, fmt.Errorf("%w: unit %q/%q input_artifacts[%q] references undeclared output_slot %q on %q/%q", ErrInvalidPlan, st.StageID, u.UnitID, alias, spec.OutputName, spec.FromStage, spec.FromUnit)
					}
				} else {
					upStage := stageByID[spec.FromStage]
					if err := checkStageOutputSlot(upStage, spec.OutputName); err != nil {
						return nil, fmt.Errorf("%w: unit %q/%q input_artifacts[%q]: %v", ErrInvalidPlan, st.StageID, u.UnitID, alias, err)
					}
				}
				u.InputArtifacts[alias] = spec
			}
		}
	}

	return &plan, nil
}

func validateExecutionClassAndBudget(stageID, unitID, class string, b *ResourceBudgetSpec) error {
	switch class {
	case ExecutionClassLightweight, ExecutionClassIsolatedSingle, ExecutionClassHeavyParallel:
	default:
		return fmt.Errorf("%w: unit %q/%q has invalid execution_class %q", ErrInvalidPlan, stageID, unitID, class)
	}
	if b == nil {
		return nil
	}
	if b.LightweightSlots < 0 || b.CPUCores < 0 || b.MemoryMB < 0 || b.TimeoutMS < 0 {
		return fmt.Errorf("%w: unit %q/%q resource_budget values must be non-negative", ErrInvalidPlan, stageID, unitID)
	}
	switch class {
	case ExecutionClassLightweight:
		if b.CPUCores > 0 {
			return fmt.Errorf("%w: lightweight unit %q/%q cannot declare cpu_cores", ErrInvalidPlan, stageID, unitID)
		}
	case ExecutionClassIsolatedSingle:
		if b.LightweightSlots > 0 {
			return fmt.Errorf("%w: isolated_single unit %q/%q cannot declare lightweight_slots", ErrInvalidPlan, stageID, unitID)
		}
		if b.CPUCores > 1 {
			return fmt.Errorf("%w: isolated_single unit %q/%q cannot request cpu_cores > 1", ErrInvalidPlan, stageID, unitID)
		}
	case ExecutionClassHeavyParallel:
		if b.LightweightSlots > 0 {
			return fmt.Errorf("%w: heavy_parallel unit %q/%q cannot declare lightweight_slots", ErrInvalidPlan, stageID, unitID)
		}
	}
	return nil
}

func validateCapabilities(caps []string, owner string) error {
	for i, c := range caps {
		if strings.TrimSpace(c) == "" {
			return fmt.Errorf("%w: %s required_capabilities[%d] must not be blank", ErrInvalidPlan, owner, i)
		}
		caps[i] = strings.TrimSpace(c)
	}
	return nil
}

func validateArtifactAlias(alias string) error {
	if alias == "" || strings.TrimSpace(alias) != alias {
		return errors.New("alias must be non-empty without surrounding whitespace")
	}
	if strings.Contains(alias, "/") || strings.Contains(alias, `\`) || strings.Contains(alias, "..") {
		return errors.New("alias must not contain path separators or traversal")
	}
	return nil
}

func checkStageOutputSlot(upStage *StageSpec, outputName string) error {
	if len(upStage.OutputSlots) > 0 {
		if !containsString(upStage.OutputSlots, outputName) {
			return fmt.Errorf("stage %q does not declare output_slot %q", upStage.StageID, outputName)
		}
		return nil
	}
	// If any unit in upStage declares output_slots, require at least one unit to declare outputName.
	anyDeclared := false
	for _, u := range upStage.Units {
		if len(u.OutputSlots) > 0 {
			anyDeclared = true
			if containsString(u.OutputSlots, outputName) {
				return nil
			}
		}
	}
	if anyDeclared {
		return fmt.Errorf("no unit in stage %q declares output_slot %q", upStage.StageID, outputName)
	}
	return nil
}

func containsString(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}
