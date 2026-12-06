package pluginsdk

import (
	"encoding/json"
	"fmt"
	"strings"
)

// Canonical visibility values for Case Runs, Score Items, and ArtifactRefs.
const (
	VisibilityPublic     = "public"
	VisibilityHidden     = "hidden"
	VisibilityAfterClose = "after_close"
)

// Canonical staged_dag gate policies and Execution Class identifiers.
const (
	GatePolicyAllUnitsPassed = "all_units_passed"
	GatePolicyAnyUnitPassed  = "any_unit_passed"
	GatePolicyAlways         = "always"

	ExecutionClassLightweight    = "lightweight"
	ExecutionClassIsolatedSingle = "isolated_single"
	ExecutionClassHeavyParallel  = "heavy_parallel"
)

// IsValidVisibility reports whether vis is empty (default public) or one of public, hidden, after_close.
func IsValidVisibility(vis string) bool {
	switch vis {
	case "", VisibilityPublic, VisibilityHidden, VisibilityAfterClose:
		return true
	default:
		return false
	}
}

// NormalizeVisibility normalizes an empty visibility tag to VisibilityPublic.
func NormalizeVisibility(vis string) string {
	switch strings.TrimSpace(vis) {
	case "", VisibilityPublic:
		return VisibilityPublic
	case VisibilityHidden:
		return VisibilityHidden
	case VisibilityAfterClose:
		return VisibilityAfterClose
	default:
		return ""
	}
}

// AnswerAttachment describes an immutable attachment included in an Answer Payload envelope.
type AnswerAttachment struct {
	ArtifactID string `json:"artifact_id,omitempty"`
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Kind       string `json:"kind,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	Label      string `json:"label,omitempty"`
}

// AnswerPayload is the canonical Answer Payload envelope delivered to Problem Plugins.
type AnswerPayload struct {
	SchemaVersion string             `json:"schema_version"`
	Content       json.RawMessage    `json:"content"`
	Attachments   []AnswerAttachment `json:"attachments,omitempty"`
}

// ParseAnswerPayload decodes raw answer_payload_json into a structured AnswerPayload envelope.
func ParseAnswerPayload(raw []byte) (AnswerPayload, error) {
	var payload AnswerPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return AnswerPayload{}, fmt.Errorf("pluginsdk: decode answer_payload_json: %w", err)
	}
	return payload, nil
}

// GradeReport is the canonical Grade Report JSON structure emitted by SingleShot or Aggregate.
type GradeReport struct {
	Verdict               *string             `json:"verdict"`
	NormalizedScore       *float64            `json:"normalized_score"`
	RawScore              *float64            `json:"raw_score,omitempty"`
	RawMaxScore           *float64            `json:"raw_max_score,omitempty"`
	Summary               string              `json:"summary,omitempty"`
	Stages                []StageReport       `json:"stages,omitempty"`
	ScoreItems            []ScoreItemReport   `json:"score_items,omitempty"`
	Metrics               map[string]any      `json:"metrics,omitempty"`
	Artifacts             []ArtifactRefReport `json:"artifacts,omitempty"`
	InternalFullReportRef *ArtifactRefReport  `json:"internal_full_report_ref,omitempty"`
	ScoreOverriddenBy     *string             `json:"score_overridden_by,omitempty"`
}

// StageReport summarizes one logical Stage inside a Grade Report.
type StageReport struct {
	StageID      string          `json:"stage_id"`
	Kind         string          `json:"kind,omitempty"`
	Verdict      string          `json:"verdict,omitempty"`
	MaxAttemptNo int32           `json:"max_attempt_no,omitempty"`
	CaseRuns     []CaseRunReport `json:"case_runs,omitempty"`
}

// CaseRunReport represents one atomic Case Run inside a StageReport.
type CaseRunReport struct {
	CaseID          string         `json:"case_id"`
	Verdict         string         `json:"verdict"`
	Visibility      string         `json:"visibility,omitempty"`
	DispatchAttempt int32          `json:"dispatch_attempt,omitempty"`
	Note            string         `json:"note,omitempty"`
	Metrics         map[string]any `json:"metrics,omitempty"`
}

// ScoreItemReport represents one logical Score Item breakdown inside a Grade Report.
type ScoreItemReport struct {
	ID         string   `json:"id"`
	Label      string   `json:"label,omitempty"`
	Score      *float64 `json:"score"`
	MaxScore   float64  `json:"max_score"`
	Verdict    *string  `json:"verdict,omitempty"`
	Comment    string   `json:"comment,omitempty"`
	Visibility string   `json:"visibility,omitempty"`
}

// ArtifactRefReport is the JSON representation of an immutable ArtifactRef inside a Grade Report.
type ArtifactRefReport struct {
	ArtifactID string `json:"artifact_id,omitempty"`
	Name       string `json:"name"`
	SHA256     string `json:"sha256"`
	SizeBytes  int64  `json:"size_bytes"`
	Kind       string `json:"kind,omitempty"`
	Purpose    string `json:"purpose,omitempty"`
	Visibility string `json:"visibility,omitempty"`
	MediaType  string `json:"media_type,omitempty"`
	Label      string `json:"label,omitempty"`
}

// ExecutionPlan is the declarative Stage DAG emitted by a staged_dag Problem Plugin's Plan RPC.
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

// ArtifactInputSpec binds a local input alias to a named output from an ancestor Stage.
type ArtifactInputSpec struct {
	FromStage  string `json:"from_stage"`
	FromUnit   string `json:"from_unit,omitempty"`
	OutputName string `json:"output_name"`
}

// StageResultsPayload is the canonical JSON envelope passed to AggregateRequest.stage_results_json.
type StageResultsPayload struct {
	Stages []StageResultSummary `json:"stages"`
}

// StageResultSummary summarizes one planned Stage for Aggregate consumption.
type StageResultSummary struct {
	StageID      string              `json:"stage_id"`
	Kind         string              `json:"kind,omitempty"`
	Status       string              `json:"status"`
	MaxAttemptNo int32               `json:"max_attempt_no"`
	Units        []UnitResultSummary `json:"units"`
}

// UnitResultSummary summarizes one Stage Unit's terminal outcome and Panel-stamped results for Aggregate.
type UnitResultSummary struct {
	UnitID       string                       `json:"unit_id"`
	Status       string                       `json:"status"`
	Outcome      string                       `json:"outcome,omitempty"`
	AttemptNo    int32                        `json:"attempt_no"`
	UnitResult   json.RawMessage              `json:"unit_result,omitempty"`
	NamedOutputs map[string]ArtifactRefReport `json:"named_outputs,omitempty"`
	UnitMetadata json.RawMessage              `json:"unit_metadata,omitempty"`
}
