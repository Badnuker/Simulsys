package subjective

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"

	"simulsys/answerfiles"
	"simulsys/answertext"
	v1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/shared/gradereport"
	"simulsys/manualgrading"
)

// Plugin implements Tier 0 subjective problem preflight using the ProblemPluginService contract.
type Plugin struct {
	v1.UnimplementedProblemPluginServiceServer
}

var _ pluginhost.BuiltinPlugin = (*Plugin)(nil)

func New() *Plugin                         { return &Plugin{} }
func (*Plugin) PluginID() string           { return builtinmanifests.SubjectiveID }
func (*Plugin) Version() string            { return "1.0.0" }
func (*Plugin) PluginAPIVersion() string   { return "v1" }
func (*Plugin) ExecutionMode() string      { return "single_shot" }
func (*Plugin) BaseCapabilities() []string { return []string{builtinmanifests.SubjectiveCapability} }

func (*Plugin) GetManifest(context.Context, *v1.GetManifestRequest) (*v1.GetManifestResponse, error) {
	return &v1.GetManifestResponse{ManifestJson: builtinmanifests.SubjectiveJSON()}, nil
}

type problemConfig struct {
	Text answertext.Rules `json:"-"`
	answerfiles.Rules
	Grading manualgrading.Rules `json:"manual_grading"`
}

func validateConfig(raw []byte) (*problemConfig, *v1.ValidationDiagnostic) {
	diagnostic := func(path, message string) (*problemConfig, *v1.ValidationDiagnostic) {
		return nil, &v1.ValidationDiagnostic{Path: path, Code: "INVALID_SUBJECTIVE_CONFIG", Message: message, Severity: "error"}
	}
	var cfg *problemConfig
	if err := json.Unmarshal(raw, &cfg); err != nil || cfg == nil {
		return diagnostic("", "Subjective problem configuration must be a valid object.")
	}
	if field := cfg.InvalidField(nil); field != "" {
		return diagnostic(field, "Select a supported answer mode, valid file extensions and positive integer limits.")
	}
	if cfg.AnswerMode != "file" && json.Unmarshal(raw, &cfg.Text) != nil {
		return diagnostic("", "Word limits must be integers.")
	}
	if cfg.Text.MinWords != nil && *cfg.Text.MinWords < 1 {
		return diagnostic("/min_words", "min_words must be positive.")
	}
	if cfg.Text.MaxWords != nil && (*cfg.Text.MaxWords < 1 || cfg.Text.MinWords != nil && *cfg.Text.MaxWords < *cfg.Text.MinWords) {
		return diagnostic("/max_words", "max_words must be positive and at least min_words.")
	}
	cfg.Grading = cfg.Grading.Active()
	switch cfg.Grading.Mode {
	case manualgrading.Holistic:
		if cfg.Grading.MaxPoints <= 0 || !manualgrading.ValidPoints(cfg.Grading.MaxPoints) {
			return diagnostic("/manual_grading/max_points", "Enter a positive maximum with up to two decimal places.")
		}
	case manualgrading.Analytic:
		if len(cfg.Grading.Rubric) == 0 {
			return diagnostic("/manual_grading/rubric", "Enter at least one score item.")
		}
	default:
		return diagnostic("/manual_grading/mode", "Select a supported scoring mode.")
	}
	var total float64
	seen := make(map[string]struct{}, len(cfg.Grading.Rubric))
	for i, item := range cfg.Grading.Rubric {
		id := strings.TrimSpace(item.ID)
		if _, dup := seen[id]; id == "" || dup {
			return diagnostic(fmt.Sprintf("/manual_grading/rubric/%d/id", i), "Rubric IDs must be non-empty and unique.")
		}
		seen[id] = struct{}{}
		if strings.TrimSpace(item.Label) == "" {
			return diagnostic(fmt.Sprintf("/manual_grading/rubric/%d/label", i), "Enter a score item name.")
		}
		total += item.MaxPoints
		if item.MaxPoints <= 0 || !manualgrading.ValidPoints(item.MaxPoints) || math.IsInf(total, 0) {
			return diagnostic(fmt.Sprintf("/manual_grading/rubric/%d/max_points", i), "Rubric points must be positive with up to two decimal places and their sum finite.")
		}
		if !item.LevelsEnabled {
			continue
		}
		if len(item.Levels) == 0 {
			return diagnostic(fmt.Sprintf("/manual_grading/rubric/%d/levels", i), "Add a scoring level or disable levels.")
		}
		ids := make(map[string]bool, len(item.Levels))
		labels := make(map[string]bool, len(item.Levels))
		for j, level := range item.Levels {
			id, label := strings.TrimSpace(level.ID), strings.TrimSpace(level.Label)
			if id == "" || ids[id] {
				return diagnostic(fmt.Sprintf("/manual_grading/rubric/%d/levels/%d/id", i, j), "Level IDs must be non-empty and unique within the item.")
			}
			if label == "" || labels[label] {
				return diagnostic(fmt.Sprintf("/manual_grading/rubric/%d/levels/%d/label", i, j), "Level names must be non-empty and unique within the item.")
			}
			if level.Score == nil || !manualgrading.ValidPoints(*level.Score) || *level.Score > item.MaxPoints {
				return diagnostic(fmt.Sprintf("/manual_grading/rubric/%d/levels/%d/score", i, j), "Enter a score from zero to the item maximum with up to two decimal places.")
			}
			ids[id], labels[label] = true, true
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

	checks := make([]gradereport.CaseRunReport, 0, 4)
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
		SchemaVersion string             `json:"schema_version"`
		Content       answertext.Content `json:"content"`
		Attachments   []attachment       `json:"attachments"`
	}
	payload := req.GetAnswerPayloadJson()
	var words int
	var reviewable bool
	if !utf8.Valid(payload) || json.Unmarshal(payload, &answer) != nil || strings.TrimSpace(answer.SchemaVersion) == "" ||
		(cfg.AnswerMode != "file" && !validText(answer.Content.Text)) {
		addCheck("format", "The answer must contain valid text.")
	} else {
		addCheck("format", "")
		hasFiles := len(answer.Attachments) > 0
		online := false
		if cfg.AnswerMode != "file" {
			words = cfg.Text.Count(answer.Content.Text)
			online = words > 0 || cfg.Text.ImagesAllowed() && len(answer.Content.InlineImages) > 0
			if online {
				addCheck("word_count", cfg.Text.Issue(words))
			}
		}
		fileIssue := checkAttachments(cfg, answer.Attachments)
		addCheck("attachments", fileIssue)
		addCheck("requirements", cfg.RequirementIssue(online, hasFiles))
		reviewable = fileIssue == "" && (online || hasFiles)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	report := gradereport.GradeReport{
		Stages:  []gradereport.StageReport{{StageID: "preflight", Kind: "run", Verdict: verdict, CaseRuns: checks}},
		Metrics: map[string]any{"word_count": words},
	}
	mode := v1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW
	if !reviewable {
		mode = v1.CompletionMode_COMPLETION_MODE_COMPLETED
		zero := 0.0
		report.Verdict, report.NormalizedScore = &verdict, &zero
		report.Summary = "Subjective problem preflight failed."
	} else {
		report.Summary = "Subjective problem preflight passed."
		if verdict == gradereport.VerdictWrongAnswer {
			report.Summary = "Incomplete answer awaiting review."
		}
		if cfg.Grading.Mode == manualgrading.Holistic {
			report.RawMaxScore = &cfg.Grading.MaxPoints
		} else {
			report.ScoreItems = make([]gradereport.ScoreItemReport, len(cfg.Grading.Rubric))
			for i, item := range cfg.Grading.Rubric {
				report.ScoreItems[i] = gradereport.ScoreItemReport{ID: item.ID, Label: item.Label, MaxScore: item.MaxPoints, Visibility: gradereport.VisibilityHidden}
			}
		}
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return nil, err
	}
	return &v1.EvaluateSingleShotResponse{CompletionMode: mode, GradeReportJson: raw}, nil
}

func validText(text string) bool {
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' {
			return false
		}
	}
	return true
}

// Panel checks ownership, object size and liveness before it dispatches these managed references.
// This plugin only consumes text and reference metadata; it never opens attachments or executes them.
type attachment struct {
	Name   string `json:"name"`
	SHA256 string `json:"sha256"`
	Size   *int64 `json:"size_bytes"`
	Kind   string `json:"kind"`
}

func checkAttachments(cfg *problemConfig, refs []attachment) string {
	if len(refs) == 0 {
		return ""
	}
	if cfg.AnswerMode == "online" {
		return "Attachments are not allowed for this answer."
	}
	if cfg.MaxAttachments != nil && float64(len(refs)) > *cfg.MaxAttachments {
		return fmt.Sprintf("At most %g attachments are allowed.", *cfg.MaxAttachments)
	}
	limits := cfg.Effective(answerfiles.Limits{Count: math.MaxInt, FileBytes: math.MaxInt64, TotalBytes: math.MaxInt64})
	for _, ref := range refs {
		if !cfg.Allows(ref.Name) || ref.Size == nil || *ref.Size < 0 || (ref.Kind != "" && ref.Kind != "blob") || !validDigest(ref.SHA256) {
			return "An attachment is not a valid managed reference."
		}
		if *ref.Size > limits.FileBytes || *ref.Size > limits.TotalBytes {
			return "Attachments exceed the size limit."
		}
		limits.TotalBytes -= *ref.Size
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
