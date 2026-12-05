package shortanswer_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	v1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/plugins/shortanswer"
	"simulsys/internal/shared/gradereport"
)

const frozenConfig = `{"min_words":2,"max_words":3,"allow_attachments":true,"max_attachments":1,"rubric":[{"id":"a","label":"Accuracy","max_points":4},{"id":"b","label":"Reasoning","max_points":6}]}`

func TestShortAnswerValidateProblem(t *testing.T) {
	p := shortanswer.New()
	for _, tt := range []struct {
		name, config string
		valid        bool
	}{
		{"valid", frozenConfig, true},
		{"equal bounds", `{"min_words":1,"max_words":1}`, true},
		{"reversed bounds", `{"min_words":2,"max_words":1}`, false},
		{"zero max words", `{"max_words":0}`, false},
		{"negative minimum", `{"min_words":-1}`, false},
		{"negative attachment cap", `{"max_attachments":-1}`, false},
		{"duplicate ID", `{"rubric":[{"id":"a","label":"A","max_points":1},{"id":"a","label":"B","max_points":2}]}`, false},
		{"empty ID", `{"rubric":[{"id":" ","label":"A","max_points":1}]}`, false},
		{"zero points", `{"rubric":[{"id":"a","label":"A","max_points":0}]}`, false},
		{"negative points", `{"rubric":[{"id":"a","label":"A","max_points":-1}]}`, false},
		{"overflow total", `{"rubric":[{"id":"a","label":"A","max_points":1e308},{"id":"b","label":"B","max_points":1e308}]}`, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.ValidateProblem(context.Background(), &v1.ValidateProblemRequest{ProblemConfigJson: []byte(tt.config)})
			if err != nil || got.GetValid() != tt.valid {
				t.Fatalf("ValidateProblem: %v, %v", got, err)
			}
			if !tt.valid && (len(got.GetDiagnostics()) == 0 || got.GetError().GetCode() != v1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID) {
				t.Fatalf("expected actionable configuration error, got %v", got)
			}
		})
	}
}

func TestShortAnswerEvaluateSingleShot(t *testing.T) {
	p := shortanswer.New()
	ref := `{"name":"diagram.pdf","sha256":"` + strings.Repeat("a", 64) + `","size_bytes":9,"kind":"blob"}`
	for _, tt := range []struct {
		name, config, content, attachments, failedCheck string
	}{
		{"lower inclusive Unicode whitespace", frozenConfig, `{"text":" one\u2003two "}`, `[]`, ""},
		{"Han text without spaces", frozenConfig, `{"text":"同意"}`, `[]`, ""},
		{"upper inclusive with attachment", frozenConfig, `{"text":"one\ntwo\tthree"}`, `[` + ref + `]`, ""},
		{"too few words", frozenConfig, `{"text":"one"}`, `[]`, "word_count"},
		{"too many words", frozenConfig, `{"text":"one two three four"}`, `[]`, "word_count"},
		{"wrong text shape", frozenConfig, `{"text":5}`, `[]`, "format"},
		{"missing text", frozenConfig, `{}`, `[]`, "format"},
		{"invalid text character", frozenConfig, `{"text":"one two\u0000"}`, `[]`, "format"},
		{"attachments forbidden", strings.Replace(frozenConfig, `"allow_attachments":true`, `"allow_attachments":false`, 1), `{"text":"one two"}`, `[` + ref + `]`, "attachments"},
		{"zero attachment cap", strings.Replace(frozenConfig, `"max_attachments":1`, `"max_attachments":0`, 1), `{"text":"one two"}`, `[` + ref + `]`, "attachments"},
		{"too many attachments", frozenConfig, `{"text":"one two"}`, `[` + ref + `,` + ref + `]`, "attachments"},
		{"invalid digest", frozenConfig, `{"text":"one two"}`, `[{"name":"diagram.pdf","sha256":"../outside","size_bytes":9}]`, "attachments"},
		{"wrong size shape", frozenConfig, `{"text":"one two"}`, `[` + strings.Replace(ref, `"size_bytes":9`, `"size_bytes":"9"`, 1) + `]`, "attachments"},
		{"negative size", frozenConfig, `{"text":"one two"}`, `[` + strings.Replace(ref, `"size_bytes":9`, `"size_bytes":-1`, 1) + `]`, "attachments"},
		{"non-managed kind", frozenConfig, `{"text":"one two"}`, `[` + strings.Replace(ref, `"blob"`, `"url"`, 1) + `]`, "attachments"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.EvaluateSingleShot(context.Background(), &v1.EvaluateSingleShotRequest{
				ProblemConfigJson: []byte(tt.config), AttemptNo: 2,
				AnswerPayloadJson: []byte(`{"schema_version":"1.0","content":` + tt.content + `,"attachments":` + tt.attachments + `}`),
			})
			if err != nil || got.GetError() != nil {
				t.Fatalf("EvaluateSingleShot: %v, %v", got, err)
			}
			report, err := gradereport.ValidateAutoOutput(got.GetCompletionMode(), got.GetGradeReportJson())
			if err != nil {
				t.Fatal(err)
			}
			if tt.failedCheck == "" {
				if got.GetCompletionMode() != v1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW || report.Verdict != nil || report.NormalizedScore != nil {
					t.Fatalf("expected awaiting review without automatic result: %v", got)
				}
				items := report.ScoreItems
				if len(items) != 2 || items[0].ID != "a" || items[0].Label != "Accuracy" || items[0].MaxScore != 4 || items[0].Score != nil || items[1].ID != "b" || items[1].MaxScore != 6 || items[1].Score != nil {
					t.Fatalf("Rubric draft: %s", got.GetGradeReportJson())
				}
				return
			}
			if got.GetCompletionMode() != v1.CompletionMode_COMPLETION_MODE_COMPLETED || report.Verdict == nil || *report.Verdict != "WrongAnswer" || report.NormalizedScore == nil || *report.NormalizedScore != 0 {
				t.Fatalf("expected completed WrongAnswer: %v", got)
			}
			for _, stage := range report.Stages {
				for _, check := range stage.CaseRuns {
					if check.CaseID == tt.failedCheck && check.Verdict == "WrongAnswer" && check.Note != "" && check.DispatchAttempt == 2 {
						return
					}
				}
			}
			t.Fatalf("missing failed preflight check %s: %s", tt.failedCheck, got.GetGradeReportJson())
		})
	}
	t.Run("configuration failure is not a wrong answer", func(t *testing.T) {
		got, err := p.EvaluateSingleShot(context.Background(), &v1.EvaluateSingleShotRequest{ProblemConfigJson: json.RawMessage(`{"min_words":2,"max_words":1}`)})
		if err != nil || got.GetError().GetCode() != v1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID || len(got.GetGradeReportJson()) != 0 {
			t.Fatalf("invalid config: %v, %v", got, err)
		}
	})
}
