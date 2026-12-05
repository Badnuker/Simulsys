package shortanswer

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	v1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/gradereport"
)

const manifest = `{
  "plugin_id": "builtin.short_answer",
  "version": "1.0.0",
  "plugin_api_version": "v1",
  "execution_mode": "single_shot",
  "display_name": "Short Answer",
  "base_capabilities": ["plugin:builtin.short_answer@^1.0"],
  "problem_config_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "additionalProperties": false,
    "properties": {
      "min_words": {"type":"integer", "minimum":0, "x-student-visible":true},
      "max_words": {"type":"integer", "minimum":1, "x-student-visible":true},
      "allow_attachments": {"type":"boolean", "x-student-visible":true},
      "max_attachments": {"type":"integer", "minimum":0, "x-student-visible":true},
      "rubric": {
        "type":"array", "x-student-visible":true,
        "items": {
          "type":"object", "additionalProperties":false,
          "required":["id","label","max_points"],
          "properties": {
            "id": {"type":"string", "minLength":1, "x-student-visible":true},
            "label": {"type":"string", "x-student-visible":true},
            "max_points": {"type":"number", "exclusiveMinimum":0, "x-student-visible":true}
          }
        }
      },
      "reference_solution": {"type":"string"},
      "grading_notes": {"type":"string"}
    }
  },
  "answer_payload_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type":"object", "required":["text"], "additionalProperties":false,
    "properties": {"text":{"type":"string"}}
  }
}`

// Plugin implements Tier 0 short-answer preflight using the ProblemPluginService contract.
type Plugin struct {
	v1.UnimplementedProblemPluginServiceServer
}

var _ pluginhost.BuiltinPlugin = (*Plugin)(nil)

func New() *Plugin                         { return &Plugin{} }
func (*Plugin) PluginID() string           { return "builtin.short_answer" }
func (*Plugin) Version() string            { return "1.0.0" }
func (*Plugin) PluginAPIVersion() string   { return "v1" }
func (*Plugin) ExecutionMode() string      { return "single_shot" }
func (*Plugin) BaseCapabilities() []string { return []string{"plugin:builtin.short_answer@^1.0"} }

func (*Plugin) GetManifest(context.Context, *v1.GetManifestRequest) (*v1.GetManifestResponse, error) {
	return &v1.GetManifestResponse{ManifestJson: []byte(manifest)}, nil
}

type problemConfig struct {
	MinWords         int  `json:"min_words"`
	MaxWords         *int `json:"max_words"`
	AllowAttachments bool `json:"allow_attachments"`
	MaxAttachments   *int `json:"max_attachments"`
	Rubric           []struct {
		ID        string  `json:"id"`
		Label     string  `json:"label"`
		MaxPoints float64 `json:"max_points"`
	} `json:"rubric"`
}

func validateConfig(raw []byte) (*problemConfig, *v1.ValidationDiagnostic) {
	diagnostic := func(path, message string) (*problemConfig, *v1.ValidationDiagnostic) {
		return nil, &v1.ValidationDiagnostic{Path: path, Code: "INVALID_SHORT_ANSWER_CONFIG", Message: message, Severity: "error"}
	}
	var cfg *problemConfig
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg == nil {
		return diagnostic("", "Short-answer configuration must be a valid object.")
	}
	if cfg.MinWords < 0 {
		return diagnostic("/min_words", "min_words must be non-negative.")
	}
	if cfg.MaxWords != nil && (*cfg.MaxWords < 1 || *cfg.MaxWords < cfg.MinWords) {
		return diagnostic("/max_words", "max_words must be positive and at least min_words.")
	}
	if cfg.MaxAttachments != nil && *cfg.MaxAttachments < 0 {
		return diagnostic("/max_attachments", "max_attachments must be non-negative.")
	}
	var total float64
	seen := make(map[string]struct{}, len(cfg.Rubric))
	for i, item := range cfg.Rubric {
		id := strings.TrimSpace(item.ID)
		if _, dup := seen[id]; id == "" || dup {
			return diagnostic(fmt.Sprintf("/rubric/%d/id", i), "Rubric IDs must be non-empty and unique.")
		}
		seen[id] = struct{}{}
		total += item.MaxPoints
		if item.MaxPoints <= 0 || math.IsInf(total, 0) {
			return diagnostic(fmt.Sprintf("/rubric/%d/max_points", i), "Rubric points must be positive and their sum finite.")
		}
	}
	return cfg, nil
}

func configError(d *v1.ValidationDiagnostic) *v1.StructuredError {
	return &v1.StructuredError{Code: v1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID, Category: "PROBLEM_CONFIG_INVALID", Message: d.Message}
}

func (*Plugin) ValidateProblem(ctx context.Context, req *v1.ValidateProblemRequest) (*v1.PluginValidateProblemResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if _, d := validateConfig(req.GetProblemConfigJson()); d != nil {
		return &v1.PluginValidateProblemResponse{Diagnostics: []*v1.ValidationDiagnostic{d}, Error: configError(d)}, nil
	}
	return &v1.PluginValidateProblemResponse{Valid: true}, nil
}

func (*Plugin) EvaluateSingleShot(ctx context.Context, req *v1.EvaluateSingleShotRequest) (*v1.EvaluateSingleShotResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	cfg, d := validateConfig(req.GetProblemConfigJson())
	if d != nil {
		return &v1.EvaluateSingleShotResponse{Error: configError(d)}, nil
	}

	checks := make([]gradereport.CaseRunReport, 0, 3)
	verdict := gradereport.VerdictAccepted
	addCheck := func(id, failure string) {
		check := gradereport.CaseRunReport{CaseID: id, Visibility: gradereport.VisibilityPublic, Verdict: gradereport.VerdictAccepted, DispatchAttempt: max(req.GetAttemptNo(), 1), Note: failure}
		if failure != "" {
			check.Verdict = gradereport.VerdictWrongAnswer
			verdict = check.Verdict
		}
		checks = append(checks, check)
	}
	var answer struct {
		SchemaVersion string `json:"schema_version"`
		Content       struct {
			Text *string `json:"text"`
		} `json:"content"`
		Attachments json.RawMessage `json:"attachments"`
	}
	payload := req.GetAnswerPayloadJson()
	var words int
	var formatOK bool
	if utf8.Valid(payload) && json.Unmarshal(payload, &answer) == nil && strings.TrimSpace(answer.SchemaVersion) != "" && answer.Content.Text != nil {
		words, formatOK = validateText(*answer.Content.Text)
	}
	if !formatOK {
		addCheck("format", "The answer must contain valid text.")
	} else {
		addCheck("format", "")
		var failure string
		if words < cfg.MinWords {
			failure = fmt.Sprintf("Answer must contain at least %d words.", cfg.MinWords)
		} else if cfg.MaxWords != nil && words > *cfg.MaxWords {
			failure = fmt.Sprintf("Answer must contain at most %d words.", *cfg.MaxWords)
		}
		addCheck("word_count", failure)
		addCheck("attachments", checkAttachments(cfg, answer.Attachments))
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	report := gradereport.GradeReport{Stages: []gradereport.StageReport{{StageID: "preflight", Kind: "run", Verdict: verdict, CaseRuns: checks}}}
	mode := v1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW
	if verdict == gradereport.VerdictWrongAnswer {
		mode = v1.CompletionMode_COMPLETION_MODE_COMPLETED
		zero := 0.0
		report.Verdict, report.NormalizedScore = &verdict, &zero
		report.Summary = "Short-answer preflight failed."
	} else {
		report.Summary = "Short-answer preflight passed."
		if len(cfg.Rubric) > 0 {
			report.ScoreItems = make([]gradereport.ScoreItemReport, len(cfg.Rubric))
			for i, item := range cfg.Rubric {
				report.ScoreItems[i] = gradereport.ScoreItemReport{ID: item.ID, Label: item.Label, MaxScore: item.MaxPoints, Visibility: gradereport.VisibilityPublic}
			}
		}
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	return &v1.EvaluateSingleShotResponse{CompletionMode: mode, GradeReportJson: raw}, nil
}

func validateText(text string) (int, bool) {
	count, inWord := 0, false
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return 0, false
		}
		// Han text typically has no word separators; count each ideograph as a unit.
		if unicode.Is(unicode.Han, r) {
			count++
			inWord = false
			continue
		}
		word := !unicode.IsSpace(r)
		if word && !inWord {
			count++
		}
		inWord = word
	}
	return count, true
}

// Panel checks ownership, object size and liveness before it dispatches these managed references.
// This plugin only consumes text and reference metadata; it never opens attachments or executes them.
func checkAttachments(cfg *problemConfig, raw json.RawMessage) string {
	var refs []struct {
		Name   string `json:"name"`
		SHA256 string `json:"sha256"`
		Size   *int64 `json:"size_bytes"`
		Kind   string `json:"kind"`
	}
	if len(raw) != 0 && json.Unmarshal(raw, &refs) != nil {
		return "Attachment references must be an array of managed attachments."
	}
	if len(refs) == 0 {
		return ""
	}
	if !cfg.AllowAttachments {
		return "Attachments are not allowed for this answer."
	}
	if cfg.MaxAttachments != nil && len(refs) > *cfg.MaxAttachments {
		return fmt.Sprintf("At most %d attachments are allowed.", *cfg.MaxAttachments)
	}
	for _, ref := range refs {
		if strings.TrimSpace(ref.Name) == "" || ref.Size == nil || *ref.Size < 0 || (ref.Kind != "" && ref.Kind != "blob") || !validDigest(ref.SHA256) {
			return "An attachment is not a valid managed reference."
		}
	}
	return ""
}

func validDigest(value string) bool {
	if len(value) != 64 {
		return false
	}
	var digest [32]byte
	_, err := hex.Decode(digest[:], []byte(value))
	return err == nil
}
