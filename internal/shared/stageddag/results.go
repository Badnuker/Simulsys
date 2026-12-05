package stageddag

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"

	"simulsys/internal/shared/gradereport"
)

// ErrInvalidUnitResult indicates an ExecuteUnit unit_result_json failed schema/invariant validation.
var ErrInvalidUnitResult = errors.New("invalid unit result output")

// StageResultsPayload is the structured JSON passed to AggregateRequest.stage_results_json.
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
	UnitID       string                                   `json:"unit_id"`
	Status       string                                   `json:"status"`
	Outcome      string                                   `json:"outcome,omitempty"`
	AttemptNo    int32                                    `json:"attempt_no"`
	UnitResult   json.RawMessage                          `json:"unit_result,omitempty"`
	NamedOutputs map[string]gradereport.ArtifactRefReport `json:"named_outputs,omitempty"`
	UnitMetadata json.RawMessage                          `json:"unit_metadata,omitempty"`
}

// StampUnitResultAttempt validates unit_result_json as a JSON object (normalizing empty to "{}"),
// validates any case_runs[].visibility entries, stamps dispatch_attempt = attemptNo onto every
// Case Run while preserving all plugin-defined fields, and returns the canonical JSON plus parsed case_runs.
func StampUnitResultAttempt(raw []byte, attemptNo int32) ([]byte, []gradereport.CaseRunReport, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []byte(`{}`), nil, nil
	}
	var obj map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return nil, nil, fmt.Errorf("%w: unit_result_json must be a JSON object: %v", ErrInvalidUnitResult, err)
	}
	if obj == nil {
		return []byte(`{}`), nil, nil
	}

	var cases []gradereport.CaseRunReport
	if rawCases, ok := obj["case_runs"]; ok {
		trimmedCases := bytes.TrimSpace(rawCases)
		if len(trimmedCases) > 0 && !bytes.Equal(trimmedCases, []byte("null")) {
			if err := json.Unmarshal(trimmedCases, &cases); err != nil {
				return nil, nil, fmt.Errorf("%w: invalid unit_result_json.case_runs: %v", ErrInvalidUnitResult, err)
			}
			for i := range cases {
				if !gradereport.IsValidVisibility(cases[i].Visibility) {
					return nil, nil, fmt.Errorf("%w: invalid case_run visibility %q", ErrInvalidUnitResult, cases[i].Visibility)
				}
				cases[i].DispatchAttempt = attemptNo
			}
			stampedCases, err := json.Marshal(cases)
			if err != nil {
				return nil, nil, err
			}
			obj["case_runs"] = stampedCases
		}
	}

	out, err := json.Marshal(obj)
	if err != nil {
		return nil, nil, err
	}
	return out, cases, nil
}

// ExtractUnitCaseRuns extracts the CaseRunReport slice from a persisted unit_result_json blob.
func ExtractUnitCaseRuns(raw []byte) ([]gradereport.CaseRunReport, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var env struct {
		CaseRuns []gradereport.CaseRunReport `json:"case_runs"`
	}
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, err
	}
	return env.CaseRuns, nil
}
