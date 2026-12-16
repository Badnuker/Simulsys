package objective

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strings"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/builtinmanifests"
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
	KindTrueFalse    = "true_false"
	KindFillBlank    = "fill_blank"
)

const (
	PartialCreditNone         = "none"
	PartialCreditProportional = "proportional"
	PartialCreditHalfCredit   = "half_credit"
)

// Plugin implements ProblemPluginService for static built-in single-item objective questions
// (single_choice, multi_choice, true_false, fill_blank) on Judge Node (Tier 0, single_shot).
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
	return builtinmanifests.ObjectiveJSON()
}

type problemConfig struct {
	Kind                      string          `json:"kind"`
	Points                    *float64        `json:"points,omitempty"`
	Options                   []choiceOption  `json:"options,omitempty"`
	PartialCreditMode         string          `json:"partial_credit_mode,omitempty"`
	Blanks                    []blankConfig   `json:"blanks,omitempty"`
	AnswerKey                 json.RawMessage `json:"answer_key,omitempty"`
	ExplanationMD             string          `json:"explanation_md,omitempty"`
	ShowExplanationInPractice bool            `json:"show_explanation_in_practice,omitempty"`
}

type choiceOption struct {
	OptionID  string `json:"option_id"`
	ContentMD string `json:"content_md"`
}

type blankConfig struct {
	BlankID         string   `json:"blank_id"`
	Label           string   `json:"label,omitempty"`
	Weight          *float64 `json:"weight,omitempty"`
	CaseInsensitive bool     `json:"case_insensitive,omitempty"`
	TrimWhitespace  *bool    `json:"trim_whitespace,omitempty"`
	AcceptedAnswers []string `json:"accepted_answers"`
}

type validatedBlank struct {
	BlankID         string
	Label           string
	Weight          float64
	MaxScore        float64
	CaseInsensitive bool
	TrimWhitespace  bool
	AcceptedAnswers []string
}

type validatedConfig struct {
	Kind              string
	Points            float64
	Options           []choiceOption
	PartialCreditMode string
	SingleAnswer      string
	MultiAnswers      map[string]struct{}
	BoolAnswer        bool
	Blanks            []validatedBlank
}

type answerEnvelope struct {
	SchemaVersion string          `json:"schema_version"`
	Content       json.RawMessage `json:"content"`
}

type objectiveAnswerContent struct {
	SelectedOptionID  *string           `json:"selected_option_id,omitempty"`
	SelectedOptionIDs []string          `json:"selected_option_ids,omitempty"`
	BooleanAnswer     *bool             `json:"boolean_answer,omitempty"`
	BlankAnswers      map[string]string `json:"blank_answers,omitempty"`
}

func (p *Plugin) GetManifest(_ context.Context, _ *simulsysv1.GetManifestRequest) (*simulsysv1.GetManifestResponse, error) {
	return &simulsysv1.GetManifestResponse{
		ManifestJson: ManifestJSON(),
	}, nil
}

func (p *Plugin) ValidateProblem(_ context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	cfg, diags := parseAndValidateConfig(req.GetProblemConfigJson())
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

	summary := map[string]any{
		"kind":         cfg.Kind,
		"total_points": cfg.Points,
	}
	if cfg.Kind == KindFillBlank {
		summary["blank_count"] = len(cfg.Blanks)
	} else if cfg.Kind == KindSingleChoice || cfg.Kind == KindMultiChoice {
		summary["option_count"] = len(cfg.Options)
	}
	summaryBytes, _ := json.Marshal(summary)
	return &simulsysv1.PluginValidateProblemResponse{
		Valid:              true,
		DerivedSummaryJson: summaryBytes,
	}, nil
}

func (p *Plugin) EvaluateSingleShot(_ context.Context, req *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	cfg, diags := parseAndValidateConfig(req.GetProblemConfigJson())
	if len(diags) > 0 {
		return &simulsysv1.EvaluateSingleShotResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  diags[0].GetMessage(),
			},
		}, nil
	}

	ans, err := parseAnswerContent(req.GetAnswerPayloadJson())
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

	rawMaxScore := cfg.Points
	var (
		rawScore   float64
		topVerdict string
		scoreItems []gradereport.ScoreItemReport
		caseRuns   []gradereport.CaseRunReport
		objMetrics map[string]any
	)

	switch cfg.Kind {
	case KindSingleChoice:
		rawScore, topVerdict, scoreItems, caseRuns, objMetrics = evaluateSingleChoice(cfg, ans, attemptNo)
	case KindMultiChoice:
		rawScore, topVerdict, scoreItems, caseRuns, objMetrics = evaluateMultiChoice(cfg, ans, attemptNo)
	case KindTrueFalse:
		rawScore, topVerdict, scoreItems, caseRuns, objMetrics = evaluateTrueFalse(cfg, ans, attemptNo)
	case KindFillBlank:
		rawScore, topVerdict, scoreItems, caseRuns, objMetrics = evaluateFillBlank(cfg, ans, attemptNo)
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
	if topVerdict == gradereport.VerdictAccepted {
		normScore = 1.0
	} else if topVerdict == gradereport.VerdictWrongAnswer {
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
		Metrics: map[string]any{
			"objective": objMetrics,
		},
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

func evaluateSingleChoice(cfg validatedConfig, ans objectiveAnswerContent, attemptNo int32) (float64, string, []gradereport.ScoreItemReport, []gradereport.CaseRunReport, map[string]any) {
	selected := ""
	if ans.SelectedOptionID != nil {
		selected = strings.TrimSpace(*ans.SelectedOptionID)
	}
	var (
		pts     float64
		verdict = gradereport.VerdictWrongAnswer
		note    = "incorrect choice"
	)
	if selected == "" {
		note = "missing answer"
	} else if selected == cfg.SingleAnswer {
		pts = cfg.Points
		verdict = gradereport.VerdictAccepted
		note = "correct"
	}

	ptsCopy := pts
	verdictCopy := verdict
	scoreItems := []gradereport.ScoreItemReport{{
		ID:         "answer",
		Label:      KindSingleChoice,
		Score:      &ptsCopy,
		MaxScore:   cfg.Points,
		Verdict:    &verdictCopy,
		Comment:    note,
		Visibility: gradereport.VisibilityPublic,
	}}
	caseRuns := []gradereport.CaseRunReport{{
		CaseID:          "answer",
		Verdict:         verdict,
		Visibility:      gradereport.VisibilityPublic,
		DispatchAttempt: attemptNo,
		Note:            note,
	}}
	studentAnswer := map[string]any{}
	if selected != "" {
		studentAnswer["selected_option_id"] = selected
	}
	metrics := map[string]any{
		"kind":           KindSingleChoice,
		"options":        cfg.Options,
		"student_answer": studentAnswer,
	}
	return pts, verdict, scoreItems, caseRuns, metrics
}

func evaluateMultiChoice(cfg validatedConfig, ans objectiveAnswerContent, attemptNo int32) (float64, string, []gradereport.ScoreItemReport, []gradereport.CaseRunReport, map[string]any) {
	dedup := make(map[string]struct{}, len(ans.SelectedOptionIDs))
	uniqueOrdered := make([]string, 0, len(ans.SelectedOptionIDs))
	for _, rawID := range ans.SelectedOptionIDs {
		id := strings.TrimSpace(rawID)
		if id == "" {
			continue
		}
		if _, seen := dedup[id]; !seen {
			dedup[id] = struct{}{}
			uniqueOrdered = append(uniqueOrdered, id)
		}
	}

	var (
		pts     float64
		verdict = gradereport.VerdictWrongAnswer
		note    string
	)
	if len(uniqueOrdered) == 0 {
		note = "empty selection"
	} else {
		hasWrong := false
		matched := 0
		for _, id := range uniqueOrdered {
			if _, ok := cfg.MultiAnswers[id]; !ok {
				hasWrong = true
				break
			}
			matched++
		}
		switch {
		case hasWrong:
			// Any wrong selection always scores 0 regardless of partial_credit_mode.
			pts = 0
			verdict = gradereport.VerdictWrongAnswer
			note = "contains incorrect selection"
		case matched == len(cfg.MultiAnswers):
			pts = cfg.Points
			verdict = gradereport.VerdictAccepted
			note = "all correct"
		case matched > 0 && cfg.PartialCreditMode == PartialCreditProportional:
			pts = cfg.Points * (float64(matched) / float64(len(cfg.MultiAnswers)))
			verdict = gradereport.VerdictPartial
			note = fmt.Sprintf("partial credit (%d/%d)", matched, len(cfg.MultiAnswers))
		case matched > 0 && cfg.PartialCreditMode == PartialCreditHalfCredit:
			pts = cfg.Points * 0.5
			verdict = gradereport.VerdictPartial
			note = fmt.Sprintf("half credit (%d/%d)", matched, len(cfg.MultiAnswers))
		default:
			pts = 0
			verdict = gradereport.VerdictWrongAnswer
			note = "incomplete selection"
		}
	}

	ptsCopy := pts
	verdictCopy := verdict
	scoreItems := []gradereport.ScoreItemReport{{
		ID:         "answer",
		Label:      KindMultiChoice,
		Score:      &ptsCopy,
		MaxScore:   cfg.Points,
		Verdict:    &verdictCopy,
		Comment:    note,
		Visibility: gradereport.VisibilityPublic,
	}}
	caseRuns := []gradereport.CaseRunReport{{
		CaseID:          "answer",
		Verdict:         verdict,
		Visibility:      gradereport.VisibilityPublic,
		DispatchAttempt: attemptNo,
		Note:            note,
	}}
	metrics := map[string]any{
		"kind":                KindMultiChoice,
		"partial_credit_mode": cfg.PartialCreditMode,
		"options":             cfg.Options,
		"student_answer": map[string]any{
			"selected_option_ids": uniqueOrdered,
		},
	}
	return pts, verdict, scoreItems, caseRuns, metrics
}

func evaluateTrueFalse(cfg validatedConfig, ans objectiveAnswerContent, attemptNo int32) (float64, string, []gradereport.ScoreItemReport, []gradereport.CaseRunReport, map[string]any) {
	var (
		pts     float64
		verdict = gradereport.VerdictWrongAnswer
		note    = "incorrect choice"
	)
	studentAnswer := map[string]any{}
	if ans.BooleanAnswer == nil {
		note = "missing answer"
	} else {
		studentAnswer["boolean_answer"] = *ans.BooleanAnswer
		if *ans.BooleanAnswer == cfg.BoolAnswer {
			pts = cfg.Points
			verdict = gradereport.VerdictAccepted
			note = "correct"
		}
	}

	ptsCopy := pts
	verdictCopy := verdict
	scoreItems := []gradereport.ScoreItemReport{{
		ID:         "answer",
		Label:      KindTrueFalse,
		Score:      &ptsCopy,
		MaxScore:   cfg.Points,
		Verdict:    &verdictCopy,
		Comment:    note,
		Visibility: gradereport.VisibilityPublic,
	}}
	caseRuns := []gradereport.CaseRunReport{{
		CaseID:          "answer",
		Verdict:         verdict,
		Visibility:      gradereport.VisibilityPublic,
		DispatchAttempt: attemptNo,
		Note:            note,
	}}
	metrics := map[string]any{
		"kind":           KindTrueFalse,
		"student_answer": studentAnswer,
	}
	return pts, verdict, scoreItems, caseRuns, metrics
}

func evaluateFillBlank(cfg validatedConfig, ans objectiveAnswerContent, attemptNo int32) (float64, string, []gradereport.ScoreItemReport, []gradereport.CaseRunReport, map[string]any) {
	var (
		rawScore     float64
		scoreItems   = make([]gradereport.ScoreItemReport, 0, len(cfg.Blanks))
		caseRuns     = make([]gradereport.CaseRunReport, 0, len(cfg.Blanks))
		blankDetails = make([]map[string]any, 0, len(cfg.Blanks))
		studentMap   = make(map[string]string, len(cfg.Blanks))
	)

	for _, b := range cfg.Blanks {
		submitted, provided := ans.BlankAnswers[b.BlankID]
		if provided {
			studentMap[b.BlankID] = submitted
		}

		matched := false
		note := "missing answer"
		if provided {
			normSub := submitted
			if b.TrimWhitespace {
				normSub = strings.TrimSpace(normSub)
			}
			if normSub != "" || !b.TrimWhitespace {
				for _, exp := range b.AcceptedAnswers {
					normExp := exp
					if b.TrimWhitespace {
						normExp = strings.TrimSpace(normExp)
					}
					if b.CaseInsensitive {
						if strings.EqualFold(normSub, normExp) {
							matched = true
							break
						}
					} else if normSub == normExp {
						matched = true
						break
					}
				}
			}
			if matched {
				note = "correct"
			} else if normSub == "" {
				note = "missing answer"
			} else {
				note = "incorrect answer"
			}
		}

		pts := 0.0
		verdict := gradereport.VerdictWrongAnswer
		if matched {
			pts = b.MaxScore
			verdict = gradereport.VerdictAccepted
			rawScore += pts
		}

		ptsCopy := pts
		verdictCopy := verdict
		label := b.Label
		if strings.TrimSpace(label) == "" {
			label = b.BlankID
		}

		scoreItems = append(scoreItems, gradereport.ScoreItemReport{
			ID:         b.BlankID,
			Label:      label,
			Score:      &ptsCopy,
			MaxScore:   b.MaxScore,
			Verdict:    &verdictCopy,
			Comment:    note,
			Visibility: gradereport.VisibilityPublic,
		})
		caseRuns = append(caseRuns, gradereport.CaseRunReport{
			CaseID:          b.BlankID,
			Verdict:         verdict,
			Visibility:      gradereport.VisibilityPublic,
			DispatchAttempt: attemptNo,
			Note:            note,
		})
		blankDetails = append(blankDetails, map[string]any{
			"blank_id":       b.BlankID,
			"label":          label,
			"student_answer": submitted,
			"verdict":        verdict,
			"score":          pts,
			"max_score":      b.MaxScore,
		})
	}

	topVerdict := gradereport.VerdictWrongAnswer
	switch {
	case math.Abs(rawScore-cfg.Points) <= 1e-9 && cfg.Points > 0:
		topVerdict = gradereport.VerdictAccepted
		rawScore = cfg.Points
	case rawScore > 1e-12:
		topVerdict = gradereport.VerdictPartial
	default:
		topVerdict = gradereport.VerdictWrongAnswer
		rawScore = 0
	}

	metrics := map[string]any{
		"kind":   KindFillBlank,
		"blanks": blankDetails,
		"student_answer": map[string]any{
			"blank_answers": studentMap,
		},
	}
	return rawScore, topVerdict, scoreItems, caseRuns, metrics
}

func parseAndValidateConfig(raw []byte) (validatedConfig, []*simulsysv1.ValidationDiagnostic) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return validatedConfig{}, []*simulsysv1.ValidationDiagnostic{
			diag("", "EMPTY_CONFIG", "problem_config_json is required"),
		}
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var cfg problemConfig
	if err := dec.Decode(&cfg); err != nil {
		return validatedConfig{}, []*simulsysv1.ValidationDiagnostic{
			diag("", "INVALID_JSON", fmt.Sprintf("invalid problem_config_json: %v", err)),
		}
	}
	if err := dec.Decode(&struct{}{}); err != io.EOF {
		return validatedConfig{}, []*simulsysv1.ValidationDiagnostic{
			diag("", "INVALID_JSON", "problem_config_json must contain a single JSON object"),
		}
	}

	var diags []*simulsysv1.ValidationDiagnostic
	points := 1.0
	if cfg.Points != nil {
		p := *cfg.Points
		if math.IsNaN(p) || math.IsInf(p, 0) || p <= 0 {
			diags = append(diags, diag("/points", "INVALID_POINTS", "points must be a positive finite number"))
		} else {
			points = p
		}
	}

	out := validatedConfig{
		Kind:   cfg.Kind,
		Points: points,
	}

	switch cfg.Kind {
	case KindSingleChoice:
		optSet, optDiags := validateOptions(cfg.Options)
		diags = append(diags, optDiags...)
		out.Options = cfg.Options

		var key string
		if len(bytes.TrimSpace(cfg.AnswerKey)) == 0 {
			diags = append(diags, diag("/answer_key", "MISSING_ANSWER_KEY", "single_choice answer_key is required"))
		} else if err := json.Unmarshal(cfg.AnswerKey, &key); err != nil {
			diags = append(diags, diag("/answer_key", "INVALID_ANSWER_KEY", "single_choice answer_key must be an option_id string"))
		} else if _, ok := optSet[key]; !ok {
			diags = append(diags, diag("/answer_key", "ANSWER_KEY_NOT_IN_OPTIONS", fmt.Sprintf("single_choice answer_key %q must match one of options[].option_id", key)))
		} else {
			out.SingleAnswer = key
		}

	case KindMultiChoice:
		optSet, optDiags := validateOptions(cfg.Options)
		diags = append(diags, optDiags...)
		out.Options = cfg.Options

		mode := cfg.PartialCreditMode
		if mode == "" {
			mode = PartialCreditNone
		}
		if mode != PartialCreditNone && mode != PartialCreditProportional && mode != PartialCreditHalfCredit {
			diags = append(diags, diag("/partial_credit_mode", "INVALID_PARTIAL_CREDIT_MODE", fmt.Sprintf("unsupported partial_credit_mode %q", mode)))
		}
		out.PartialCreditMode = mode

		var keys []string
		if len(bytes.TrimSpace(cfg.AnswerKey)) == 0 {
			diags = append(diags, diag("/answer_key", "MISSING_ANSWER_KEY", "multi_choice answer_key is required"))
		} else if err := json.Unmarshal(cfg.AnswerKey, &keys); err != nil {
			diags = append(diags, diag("/answer_key", "INVALID_ANSWER_KEY", "multi_choice answer_key must be an array of option_id strings"))
		} else if len(keys) == 0 {
			diags = append(diags, diag("/answer_key", "EMPTY_ANSWER_KEY", "multi_choice answer_key must be non-empty"))
		} else {
			keySet := make(map[string]struct{}, len(keys))
			for idx, k := range keys {
				if _, dup := keySet[k]; dup {
					diags = append(diags, diag(fmt.Sprintf("/answer_key/%d", idx), "DUPLICATE_ANSWER_KEY", fmt.Sprintf("duplicate answer_key entry %q", k)))
					continue
				}
				if _, ok := optSet[k]; !ok {
					diags = append(diags, diag(fmt.Sprintf("/answer_key/%d", idx), "ANSWER_KEY_NOT_IN_OPTIONS", fmt.Sprintf("multi_choice answer_key %q must match one of options[].option_id", k)))
					continue
				}
				keySet[k] = struct{}{}
			}
			out.MultiAnswers = keySet
		}

	case KindTrueFalse:
		var key bool
		if len(bytes.TrimSpace(cfg.AnswerKey)) == 0 {
			diags = append(diags, diag("/answer_key", "MISSING_ANSWER_KEY", "true_false answer_key is required"))
		} else if err := json.Unmarshal(cfg.AnswerKey, &key); err != nil {
			diags = append(diags, diag("/answer_key", "INVALID_ANSWER_KEY", "true_false answer_key must be a boolean"))
		} else {
			out.BoolAnswer = key
		}

	case KindFillBlank:
		if len(cfg.Blanks) == 0 {
			diags = append(diags, diag("/blanks", "EMPTY_BLANKS", "fill_blank requires at least one blank"))
		} else {
			seenBlanks := make(map[string]struct{}, len(cfg.Blanks))
			validated := make([]validatedBlank, 0, len(cfg.Blanks))
			var totalWeight float64

			for idx, b := range cfg.Blanks {
				basePath := fmt.Sprintf("/blanks/%d", idx)
				bid := strings.TrimSpace(b.BlankID)
				if bid == "" {
					diags = append(diags, diag(basePath+"/blank_id", "MISSING_BLANK_ID", "blank_id must be a non-empty string"))
				} else {
					if _, dup := seenBlanks[bid]; dup {
						diags = append(diags, diag(basePath+"/blank_id", "DUPLICATE_BLANK_ID", fmt.Sprintf("duplicate blank_id %q", bid)))
					}
					seenBlanks[bid] = struct{}{}
				}

				w := 1.0
				if b.Weight != nil {
					if math.IsNaN(*b.Weight) || math.IsInf(*b.Weight, 0) || *b.Weight <= 0 {
						diags = append(diags, diag(basePath+"/weight", "INVALID_WEIGHT", "blank weight must be a positive finite number"))
					} else {
						w = *b.Weight
					}
				}
				totalWeight += w

				trimWS := true
				if b.TrimWhitespace != nil {
					trimWS = *b.TrimWhitespace
				}

				if len(b.AcceptedAnswers) == 0 {
					diags = append(diags, diag(basePath+"/accepted_answers", "EMPTY_ACCEPTED_ANSWERS", "accepted_answers must be a non-empty array"))
				} else {
					for aIdx, a := range b.AcceptedAnswers {
						if strings.TrimSpace(a) == "" {
							diags = append(diags, diag(fmt.Sprintf("%s/accepted_answers/%d", basePath, aIdx), "EMPTY_ACCEPTED_ANSWER", "accepted_answers entries must be non-empty"))
						}
					}
				}

				validated = append(validated, validatedBlank{
					BlankID:         bid,
					Label:           b.Label,
					Weight:          w,
					CaseInsensitive: b.CaseInsensitive,
					TrimWhitespace:  trimWS,
					AcceptedAnswers: b.AcceptedAnswers,
				})
			}

			if cfg.Points == nil && totalWeight > 0 {
				out.Points = totalWeight
			}
			if totalWeight > 0 {
				for i := range validated {
					validated[i].MaxScore = out.Points * (validated[i].Weight / totalWeight)
				}
			}
			out.Blanks = validated
		}

	default:
		diags = append(diags, diag("/kind", "INVALID_KIND", fmt.Sprintf("unsupported objective kind %q", cfg.Kind)))
	}

	if len(diags) > 0 {
		return validatedConfig{}, diags
	}
	return out, nil
}

func validateOptions(options []choiceOption) (map[string]struct{}, []*simulsysv1.ValidationDiagnostic) {
	var diags []*simulsysv1.ValidationDiagnostic
	if len(options) < 2 {
		diags = append(diags, diag("/options", "INSUFFICIENT_OPTIONS", "choice question requires at least 2 options"))
	}
	seen := make(map[string]struct{}, len(options))
	for idx, o := range options {
		oid := strings.TrimSpace(o.OptionID)
		if oid == "" {
			diags = append(diags, diag(fmt.Sprintf("/options/%d/option_id", idx), "MISSING_OPTION_ID", "option_id must be a non-empty string"))
			continue
		}
		if _, dup := seen[oid]; dup {
			diags = append(diags, diag(fmt.Sprintf("/options/%d/option_id", idx), "DUPLICATE_OPTION_ID", fmt.Sprintf("duplicate option_id %q", oid)))
			continue
		}
		seen[oid] = struct{}{}
	}
	return seen, diags
}

func parseAnswerContent(raw []byte) (objectiveAnswerContent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return objectiveAnswerContent{}, nil
	}
	var env answerEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return objectiveAnswerContent{}, fmt.Errorf("invalid answer_payload_json: %w", err)
	}
	contentBytes := env.Content
	if len(bytes.TrimSpace(contentBytes)) == 0 || bytes.Equal(bytes.TrimSpace(contentBytes), []byte("null")) {
		if env.SchemaVersion != "" {
			return objectiveAnswerContent{}, nil
		}
		contentBytes = trimmed
	}
	var ans objectiveAnswerContent
	if err := json.Unmarshal(contentBytes, &ans); err != nil {
		return objectiveAnswerContent{}, fmt.Errorf("invalid answer content: %w", err)
	}
	return ans, nil
}

func diag(path, code, msg string) *simulsysv1.ValidationDiagnostic {
	return &simulsysv1.ValidationDiagnostic{
		Path:     path,
		Code:     code,
		Message:  msg,
		Severity: "error",
	}
}
