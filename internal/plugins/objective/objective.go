package objective

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/gradereport"
)

const (
	PluginID         = "builtin.objective"
	PluginVersion    = "1.0.0"
	PluginAPIVersion = "v1"
	ExecutionMode    = "single_shot"
	BaseCapability   = "plugin:builtin.objective@^1.0"
)

const (
	KindSingleChoice = "single_choice"
	KindMultiChoice  = "multi_choice"
	KindFillBlank    = "fill_blank"
)

// Plugin implements ProblemPluginService for static built-in objective questions
// (single_choice, multi_choice, fill_blank) on Judge Node (Tier 0, single_shot).
type Plugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
}

// New creates a new builtin.objective v1.0.0 ProblemPluginService instance.
func New() *Plugin {
	return &Plugin{}
}

var _ pluginhost.BuiltinPlugin = (*Plugin)(nil)

func (p *Plugin) PluginID() string           { return PluginID }
func (p *Plugin) Version() string            { return PluginVersion }
func (p *Plugin) PluginAPIVersion() string   { return PluginAPIVersion }
func (p *Plugin) ExecutionMode() string      { return ExecutionMode }
func (p *Plugin) BaseCapabilities() []string { return []string{BaseCapability} }

// ManifestJSON returns the canonical immutable Plugin Manifest JSON for builtin.objective v1.0.0.
func ManifestJSON() []byte {
	return []byte(manifestJSONString)
}

const manifestJSONString = `{
  "plugin_id": "builtin.objective",
  "version": "1.0.0",
  "plugin_api_version": "v1",
  "execution_mode": "single_shot",
  "display_name": "Objective Questions",
  "description": "Built-in single-choice, multi-choice, and fill-in-the-blank objective question plugin",
  "base_capabilities": ["plugin:builtin.objective@^1.0"],
  "problem_config_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "required": ["items"],
    "additionalProperties": false,
    "properties": {
      "items": {
        "type": "array",
        "minItems": 1,
        "x-student-visible": true,
        "items": {
          "type": "object",
          "required": ["item_id", "kind", "prompt", "points", "answer_key"],
          "additionalProperties": false,
          "properties": {
            "item_id": {
              "type": "string",
              "minLength": 1,
              "x-student-visible": true
            },
            "kind": {
              "type": "string",
              "enum": ["single_choice", "multi_choice", "fill_blank"],
              "x-student-visible": true
            },
            "prompt": {
              "type": "string",
              "x-student-visible": true
            },
            "options": {
              "type": "array",
              "x-student-visible": true,
              "items": { "type": "string" }
            },
            "points": {
              "type": "number",
              "exclusiveMinimum": 0,
              "x-student-visible": true
            },
            "partial_credit": {
              "type": "boolean",
              "x-student-visible": true
            },
            "case_insensitive": {
              "type": "boolean",
              "x-student-visible": true
            },
            "visibility": {
              "type": "string",
              "enum": ["public", "hidden", "after_close"]
            },
            "answer_key": {
              "oneOf": [
                { "type": "string" },
                { "type": "array", "items": { "type": "string" } }
              ]
            }
          }
        }
      }
    }
  },
  "answer_payload_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "additionalProperties": {
      "oneOf": [
        { "type": "string" },
        { "type": "array", "items": { "type": "string" } }
      ]
    }
  }
}`

type problemConfig struct {
	Items []problemItem `json:"items"`
}

type problemItem struct {
	ItemID          string          `json:"item_id"`
	Kind            string          `json:"kind"`
	Prompt          string          `json:"prompt"`
	Options         []string        `json:"options,omitempty"`
	Points          float64         `json:"points"`
	PartialCredit   bool            `json:"partial_credit,omitempty"`
	CaseInsensitive bool            `json:"case_insensitive,omitempty"`
	Visibility      string          `json:"visibility,omitempty"`
	AnswerKey       json.RawMessage `json:"answer_key"`
}

type validatedItem struct {
	ItemID          string
	Kind            string
	Prompt          string
	Options         []string
	Points          float64
	PartialCredit   bool
	CaseInsensitive bool
	Visibility      string
	SingleAnswer    string
	MultiAnswers    map[string]struct{}
	FillAnswers     []string
}

type answerEnvelope struct {
	SchemaVersion string                     `json:"schema_version"`
	Content       map[string]json.RawMessage `json:"content"`
}

func (p *Plugin) GetManifest(_ context.Context, _ *simulsysv1.GetManifestRequest) (*simulsysv1.GetManifestResponse, error) {
	return &simulsysv1.GetManifestResponse{
		ManifestJson: ManifestJSON(),
	}, nil
}

func (p *Plugin) ValidateProblem(_ context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	items, totalPoints, diags := parseAndValidateConfig(req.GetProblemConfigJson())
	if len(diags) > 0 {
		return &simulsysv1.PluginValidateProblemResponse{
			Valid:       false,
			Diagnostics: diags,
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  diags[0].GetMessage(),
			},
		}, nil
	}

	summaryBytes, _ := json.Marshal(map[string]any{
		"item_count":   len(items),
		"total_points": totalPoints,
	})
	return &simulsysv1.PluginValidateProblemResponse{
		Valid:              true,
		DerivedSummaryJson: summaryBytes,
	}, nil
}

func (p *Plugin) EvaluateSingleShot(_ context.Context, req *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	items, rawMaxScore, diags := parseAndValidateConfig(req.GetProblemConfigJson())
	if len(diags) > 0 {
		return &simulsysv1.EvaluateSingleShotResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  diags[0].GetMessage(),
			},
		}, nil
	}

	answers, err := parseAnswerContent(req.GetAnswerPayloadJson())
	if err != nil {
		return &simulsysv1.EvaluateSingleShotResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "INVALID_ANSWER_PAYLOAD",
				Message:  err.Error(),
			},
		}, nil
	}

	attemptNo := req.GetAttemptNo()
	if attemptNo <= 0 {
		attemptNo = 1
	}

	var rawScore float64
	scoreItems := make([]gradereport.ScoreItemReport, 0, len(items))
	caseRuns := make([]gradereport.CaseRunReport, 0, len(items))

	for _, item := range items {
		rawAns, provided := answers[item.ItemID]
		pts, verdict, note := gradeItem(item, rawAns, provided)
		rawScore += pts

		ptsCopy := pts
		verdictCopy := verdict
		vis := gradereport.NormalizeVisibility(item.Visibility)
		label := item.Prompt
		if strings.TrimSpace(label) == "" {
			label = item.ItemID
		}

		scoreItems = append(scoreItems, gradereport.ScoreItemReport{
			ID:         item.ItemID,
			Label:      label,
			Score:      &ptsCopy,
			MaxScore:   item.Points,
			Verdict:    &verdictCopy,
			Comment:    note,
			Visibility: vis,
		})
		caseRuns = append(caseRuns, gradereport.CaseRunReport{
			CaseID:          item.ItemID,
			Verdict:         verdict,
			Visibility:      vis,
			DispatchAttempt: attemptNo,
			Note:            note,
		})
	}

	normScore := 0.0
	if rawMaxScore > 0 {
		normScore = rawScore / rawMaxScore
	}
	if normScore < 0 {
		normScore = 0
	}
	if normScore > 1 {
		normScore = 1
	}

	topVerdict := gradereport.VerdictWrongAnswer
	switch {
	case math.Abs(rawScore-rawMaxScore) <= 1e-9 && rawMaxScore > 0:
		topVerdict = gradereport.VerdictAccepted
		normScore = 1.0
	case rawScore > 1e-12:
		topVerdict = gradereport.VerdictPartial
	default:
		topVerdict = gradereport.VerdictWrongAnswer
		normScore = 0.0
	}

	rawScoreCopy := rawScore
	rawMaxCopy := rawMaxScore
	report := gradereport.GradeReport{
		Verdict:         &topVerdict,
		NormalizedScore: &normScore,
		RawScore:        &rawScoreCopy,
		RawMaxScore:     &rawMaxCopy,
		Summary:         fmt.Sprintf("%s (%.4g / %.4g)", topVerdict, rawScore, rawMaxScore),
		Stages: []gradereport.StageReport{
			{
				StageID:  "single_shot",
				Kind:     "run",
				Verdict:  topVerdict,
				CaseRuns: caseRuns,
			},
		},
		ScoreItems: scoreItems,
	}

	reportBytes, err := json.Marshal(report)
	if err != nil {
		return &simulsysv1.EvaluateSingleShotResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
				Category: "MARSHAL_ERROR",
				Message:  err.Error(),
			},
		}, nil
	}

	return &simulsysv1.EvaluateSingleShotResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: reportBytes,
	}, nil
}

func parseAndValidateConfig(raw []byte) ([]validatedItem, float64, []*simulsysv1.ValidationDiagnostic) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil, 0, []*simulsysv1.ValidationDiagnostic{
			diag("", "EMPTY_CONFIG", "problem_config_json is required"),
		}
	}
	var cfg problemConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return nil, 0, []*simulsysv1.ValidationDiagnostic{
			diag("", "INVALID_JSON", fmt.Sprintf("invalid problem_config_json: %v", err)),
		}
	}
	if len(cfg.Items) == 0 {
		return nil, 0, []*simulsysv1.ValidationDiagnostic{
			diag("/items", "EMPTY_ITEMS", "items must be a non-empty array"),
		}
	}

	var (
		diags       []*simulsysv1.ValidationDiagnostic
		out         = make([]validatedItem, 0, len(cfg.Items))
		seenIDs     = make(map[string]struct{}, len(cfg.Items))
		totalPoints float64
	)

	for idx, it := range cfg.Items {
		basePath := fmt.Sprintf("/items/%d", idx)
		itemID := strings.TrimSpace(it.ItemID)
		if itemID == "" {
			diags = append(diags, diag(basePath+"/item_id", "MISSING_ITEM_ID", "item_id must be a non-empty string"))
		} else {
			if _, dup := seenIDs[itemID]; dup {
				diags = append(diags, diag(basePath+"/item_id", "DUPLICATE_ITEM_ID", fmt.Sprintf("duplicate item_id %q", itemID)))
			}
			seenIDs[itemID] = struct{}{}
		}

		if math.IsNaN(it.Points) || math.IsInf(it.Points, 0) || it.Points <= 0 {
			diags = append(diags, diag(basePath+"/points", "INVALID_POINTS", "points must be a positive finite number"))
		}

		if !gradereport.IsValidVisibility(it.Visibility) {
			diags = append(diags, diag(basePath+"/visibility", "INVALID_VISIBILITY", fmt.Sprintf("unsupported visibility %q", it.Visibility)))
		}

		vi := validatedItem{
			ItemID:          itemID,
			Kind:            it.Kind,
			Prompt:          it.Prompt,
			Options:         it.Options,
			Points:          it.Points,
			PartialCredit:   it.PartialCredit,
			CaseInsensitive: it.CaseInsensitive,
			Visibility:      it.Visibility,
		}

		switch it.Kind {
		case KindSingleChoice:
			optSet := make(map[string]struct{}, len(it.Options))
			if len(it.Options) == 0 {
				diags = append(diags, diag(basePath+"/options", "EMPTY_OPTIONS", "single_choice item requires non-empty options"))
			}
			for _, o := range it.Options {
				optSet[o] = struct{}{}
			}
			var key string
			if err := json.Unmarshal(it.AnswerKey, &key); err != nil {
				diags = append(diags, diag(basePath+"/answer_key", "INVALID_ANSWER_KEY", "single_choice answer_key must be a string"))
			} else if _, ok := optSet[key]; !ok {
				diags = append(diags, diag(basePath+"/answer_key", "ANSWER_KEY_NOT_IN_OPTIONS", fmt.Sprintf("single_choice answer_key %q must match one of options", key)))
			} else {
				vi.SingleAnswer = key
			}

		case KindMultiChoice:
			optSet := make(map[string]struct{}, len(it.Options))
			if len(it.Options) == 0 {
				diags = append(diags, diag(basePath+"/options", "EMPTY_OPTIONS", "multi_choice item requires non-empty options"))
			}
			for _, o := range it.Options {
				optSet[o] = struct{}{}
			}
			var keys []string
			if err := json.Unmarshal(it.AnswerKey, &keys); err != nil {
				diags = append(diags, diag(basePath+"/answer_key", "INVALID_ANSWER_KEY", "multi_choice answer_key must be an array of strings"))
			} else if len(keys) == 0 {
				diags = append(diags, diag(basePath+"/answer_key", "EMPTY_ANSWER_KEY", "multi_choice answer_key must be non-empty"))
			} else {
				keySet := make(map[string]struct{}, len(keys))
				for kIdx, k := range keys {
					if _, dup := keySet[k]; dup {
						diags = append(diags, diag(fmt.Sprintf("%s/answer_key/%d", basePath, kIdx), "DUPLICATE_ANSWER_KEY", fmt.Sprintf("duplicate answer_key entry %q", k)))
						continue
					}
					if _, ok := optSet[k]; !ok {
						diags = append(diags, diag(fmt.Sprintf("%s/answer_key/%d", basePath, kIdx), "ANSWER_KEY_NOT_IN_OPTIONS", fmt.Sprintf("multi_choice answer_key %q must match one of options", k)))
						continue
					}
					keySet[k] = struct{}{}
				}
				vi.MultiAnswers = keySet
			}

		case KindFillBlank:
			var single string
			if err := json.Unmarshal(it.AnswerKey, &single); err == nil {
				trimmed := strings.TrimSpace(single)
				if trimmed == "" {
					diags = append(diags, diag(basePath+"/answer_key", "EMPTY_ANSWER_KEY", "fill_blank answer_key must be non-empty"))
				} else {
					vi.FillAnswers = []string{trimmed}
				}
			} else {
				var arr []string
				if err := json.Unmarshal(it.AnswerKey, &arr); err != nil {
					diags = append(diags, diag(basePath+"/answer_key", "INVALID_ANSWER_KEY", "fill_blank answer_key must be a non-empty string or array of non-empty strings"))
				} else if len(arr) == 0 {
					diags = append(diags, diag(basePath+"/answer_key", "EMPTY_ANSWER_KEY", "fill_blank answer_key array must be non-empty"))
				} else {
					validArr := make([]string, 0, len(arr))
					for aIdx, a := range arr {
						trimmed := strings.TrimSpace(a)
						if trimmed == "" {
							diags = append(diags, diag(fmt.Sprintf("%s/answer_key/%d", basePath, aIdx), "EMPTY_ANSWER_KEY", "fill_blank answer_key entries must be non-empty"))
							continue
						}
						validArr = append(validArr, trimmed)
					}
					vi.FillAnswers = validArr
				}
			}

		default:
			diags = append(diags, diag(basePath+"/kind", "INVALID_KIND", fmt.Sprintf("unsupported item kind %q", it.Kind)))
		}

		totalPoints += it.Points
		out = append(out, vi)
	}

	if len(diags) > 0 {
		return nil, 0, diags
	}
	return out, totalPoints, nil
}

func parseAnswerContent(raw []byte) (map[string]json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return map[string]json.RawMessage{}, nil
	}
	var env answerEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return nil, fmt.Errorf("invalid answer_payload_json: %w", err)
	}
	if env.Content != nil {
		return env.Content, nil
	}
	// If schema_version was provided with null/omitted content, treat as empty object.
	if env.SchemaVersion != "" {
		return map[string]json.RawMessage{}, nil
	}
	// Fallback: direct content map if caller passed raw content without envelope wrapper.
	var direct map[string]json.RawMessage
	if err := json.Unmarshal(trimmed, &direct); err != nil {
		return nil, fmt.Errorf("invalid answer content: %w", err)
	}
	if direct == nil {
		return map[string]json.RawMessage{}, nil
	}
	return direct, nil
}

func gradeItem(item validatedItem, rawAns json.RawMessage, provided bool) (float64, string, string) {
	if !provided || len(bytes.TrimSpace(rawAns)) == 0 || bytes.Equal(bytes.TrimSpace(rawAns), []byte("null")) {
		return 0, gradereport.VerdictWrongAnswer, "missing answer"
	}

	switch item.Kind {
	case KindSingleChoice:
		var choice string
		if err := json.Unmarshal(rawAns, &choice); err != nil {
			return 0, gradereport.VerdictWrongAnswer, "invalid single_choice answer format"
		}
		if choice == item.SingleAnswer {
			return item.Points, gradereport.VerdictAccepted, "correct"
		}
		return 0, gradereport.VerdictWrongAnswer, "incorrect choice"

	case KindMultiChoice:
		var choices []string
		if err := json.Unmarshal(rawAns, &choices); err != nil {
			return 0, gradereport.VerdictWrongAnswer, "invalid multi_choice answer format"
		}
		if len(choices) == 0 {
			return 0, gradereport.VerdictWrongAnswer, "empty selection"
		}
		dedup := make(map[string]struct{}, len(choices))
		for _, c := range choices {
			dedup[c] = struct{}{}
		}
		matched := 0
		for c := range dedup {
			if _, ok := item.MultiAnswers[c]; !ok {
				// Any wrong selection immediately scores 0 regardless of partial_credit.
				return 0, gradereport.VerdictWrongAnswer, "contains incorrect selection"
			}
			matched++
		}
		if matched == len(item.MultiAnswers) {
			return item.Points, gradereport.VerdictAccepted, "all correct"
		}
		if item.PartialCredit && matched > 0 {
			pts := item.Points * (float64(matched) / float64(len(item.MultiAnswers)))
			return pts, gradereport.VerdictPartial, fmt.Sprintf("partial credit (%d/%d)", matched, len(item.MultiAnswers))
		}
		return 0, gradereport.VerdictWrongAnswer, "incomplete selection"

	case KindFillBlank:
		var ans string
		if err := json.Unmarshal(rawAns, &ans); err != nil {
			return 0, gradereport.VerdictWrongAnswer, "invalid fill_blank answer format"
		}
		normAns := strings.TrimSpace(ans)
		for _, expected := range item.FillAnswers {
			if item.CaseInsensitive {
				if strings.EqualFold(normAns, expected) {
					return item.Points, gradereport.VerdictAccepted, "correct"
				}
			} else if normAns == expected {
				return item.Points, gradereport.VerdictAccepted, "correct"
			}
		}
		return 0, gradereport.VerdictWrongAnswer, "incorrect answer"

	default:
		return 0, gradereport.VerdictWrongAnswer, "unsupported item kind"
	}
}

func diag(path, code, msg string) *simulsysv1.ValidationDiagnostic {
	return &simulsysv1.ValidationDiagnostic{
		Path:     path,
		Code:     code,
		Message:  msg,
		Severity: "error",
	}
}
