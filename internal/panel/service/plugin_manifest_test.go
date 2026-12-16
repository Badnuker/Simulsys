package service_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"simulsys/internal/panel/service"
	"simulsys/internal/shared/builtinmanifests"
)

func baseValidManifestMap() map[string]any {
	return map[string]any{
		"plugin_id":          "plugin.demo",
		"version":            "1.0.0",
		"plugin_api_version": "v1",
		"execution_mode":     "single_shot",
		"display_name":       "Demo Plugin",
		"problem_config_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
		"answer_payload_schema": map[string]any{
			"$schema": "https://json-schema.org/draft/2020-12/schema",
			"type":    "object",
		},
	}
}

func TestParseAndValidateManifest_UISchemaAndUISlots(t *testing.T) {
	t.Run("accepts valid ui_schema and ui_slots", func(t *testing.T) {
		m := baseValidManifestMap()
		m["ui_schema"] = map[string]any{
			"answer_input":   map[string]any{"widget": "code_editor", "workspace_layout": "split"},
			"problem_editor": map[string]any{"widget": "form"},
			"report_viewer":  map[string]any{"widget": "grade_report"},
		}
		m["ui_slots"] = map[string]any{
			"problem_editor": map[string]any{"entry": "problem-editor/index.html", "needs_wasm": false},
			"answer_input":   map[string]any{"entry": "answer-input/index.html"},
			"report_viewer":  map[string]any{"entry": "report-viewer/index.html", "mode": "replace", "needs_wasm": true},
		}
		raw, _ := json.Marshal(m)
		parsed, ver, err := service.ParseAndValidateManifest(raw)
		if err != nil {
			t.Fatalf("expected valid manifest, got error: %v", err)
		}
		if ver.String() != "1.0.0" {
			t.Fatalf("version = %s, want 1.0.0", ver)
		}
		if len(parsed.UISchema) == 0 {
			t.Fatal("expected parsed.UISchema to be preserved")
		}
		slots, err := parsed.ParsedUISlots()
		if err != nil {
			t.Fatalf("ParsedUISlots: %v", err)
		}
		if slots.ReportViewer == nil || slots.ReportViewer.Entry != "report-viewer/index.html" || slots.ReportViewer.Mode != "replace" || !slots.ReportViewer.NeedsWASM {
			t.Fatalf("unexpected report_viewer slot: %+v", slots.ReportViewer)
		}
	})

	cases := []struct {
		name   string
		mutate func(map[string]any)
	}{
		{
			name: "ui_schema not an object",
			mutate: func(m map[string]any) {
				m["ui_schema"] = []string{"not-an-object"}
			},
		},
		{
			name: "unknown ui_slots key",
			mutate: func(m map[string]any) {
				m["ui_slots"] = map[string]any{
					"unknown_slot": map[string]any{"entry": "x/index.html"},
				}
			},
		},
		{
			name: "empty entry",
			mutate: func(m map[string]any) {
				m["ui_slots"] = map[string]any{
					"report_viewer": map[string]any{"entry": ""},
				}
			},
		},
		{
			name: "path traversal entry",
			mutate: func(m map[string]any) {
				m["ui_slots"] = map[string]any{
					"report_viewer": map[string]any{"entry": "../secret.html"},
				}
			},
		},
		{
			name: "absolute entry",
			mutate: func(m map[string]any) {
				m["ui_slots"] = map[string]any{
					"report_viewer": map[string]any{"entry": "/index.html"},
				}
			},
		},
		{
			name: "invalid mode",
			mutate: func(m map[string]any) {
				m["ui_slots"] = map[string]any{
					"report_viewer": map[string]any{"entry": "report/index.html", "mode": "hijack"},
				}
			},
		},
		{
			name: "non-boolean needs_wasm",
			mutate: func(m map[string]any) {
				m["ui_slots"] = map[string]any{
					"report_viewer": map[string]any{"entry": "report/index.html", "needs_wasm": "yes"},
				}
			},
		},
		{
			name: "unknown field in slot spec",
			mutate: func(m map[string]any) {
				m["ui_slots"] = map[string]any{
					"report_viewer": map[string]any{"entry": "report/index.html", "extra": true},
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := baseValidManifestMap()
			tc.mutate(m)
			raw, _ := json.Marshal(m)
			_, _, err := service.ParseAndValidateManifest(raw)
			if !errors.Is(err, service.ErrInvalidInput) {
				t.Fatalf("expected ErrInvalidInput for %s, got %v", tc.name, err)
			}
		})
	}
}

func TestActiveManifests_HaveExpectedUISchemaAndSlots(t *testing.T) {
	t.Run("builtin.objective@1.0.0", func(t *testing.T) {
		parsed, _, err := service.ParseAndValidateManifest(builtinmanifests.ObjectiveJSON())
		if err != nil {
			t.Fatalf("ParseAndValidateManifest(objective): %v", err)
		}
		var ui map[string]map[string]any
		if err := json.Unmarshal(parsed.UISchema, &ui); err != nil {
			t.Fatalf("unmarshal ui_schema: %v", err)
		}
		if ui["answer_input"]["widget"] != "form" || ui["answer_input"]["workspace_layout"] != "inline_sheet" || ui["answer_input"]["layout"] != "objective_item" {
			t.Fatalf("unexpected objective answer_input ui_schema: %+v", ui["answer_input"])
		}
		if ui["problem_editor"]["widget"] != "form" || ui["report_viewer"]["widget"] != "grade_report" {
			t.Fatalf("unexpected objective ui_schema: %+v", ui)
		}
	})

	t.Run("builtin.short_answer@1.0.0", func(t *testing.T) {
		parsed, _, err := service.ParseAndValidateManifest(builtinmanifests.ShortAnswerJSON())
		if err != nil {
			t.Fatalf("ParseAndValidateManifest(short_answer): %v", err)
		}
		var ui map[string]map[string]any
		if err := json.Unmarshal(parsed.UISchema, &ui); err != nil {
			t.Fatalf("unmarshal ui_schema: %v", err)
		}
		if ui["answer_input"]["widget"] != "markdown_editor" || ui["answer_input"]["workspace_layout"] != "split" || ui["answer_input"]["attachments_widget"] != "attachment_uploader" {
			t.Fatalf("unexpected short_answer answer_input ui_schema: %+v", ui["answer_input"])
		}
		if ui["problem_editor"]["widget"] != "form" || ui["report_viewer"]["widget"] != "grade_report" {
			t.Fatalf("unexpected short_answer ui_schema: %+v", ui)
		}
	})

	t.Run("plugin.oi_coding@1.0.0", func(t *testing.T) {
		raw, err := os.ReadFile(filepath.Join("..", "..", "..", "plugins", "oi_coding", "manifest.json"))
		if err != nil {
			t.Fatalf("read oi_coding manifest: %v", err)
		}
		parsed, _, err := service.ParseAndValidateManifest(raw)
		if err != nil {
			t.Fatalf("ParseAndValidateManifest(oi_coding): %v", err)
		}
		var ui map[string]map[string]any
		if err := json.Unmarshal(parsed.UISchema, &ui); err != nil {
			t.Fatalf("unmarshal oi_coding ui_schema: %v", err)
		}
		ai := ui["answer_input"]
		if ai["widget"] != "code_editor" || ai["workspace_layout"] != "split" || ai["language_field"] != "language" || ai["code_field"] != "source_code" || ai["allowed_languages_from"] != "public_problem_config.allowed_languages" {
			t.Fatalf("unexpected oi_coding answer_input ui_schema: %+v", ai)
		}
		if ui["problem_editor"]["widget"] != "form" || ui["report_viewer"]["widget"] != "grade_report" {
			t.Fatalf("unexpected oi_coding ui_schema: %+v", ui)
		}
		slots, err := parsed.ParsedUISlots()
		if err != nil {
			t.Fatalf("ParsedUISlots(oi_coding): %v", err)
		}
		if slots.ReportViewer == nil || slots.ReportViewer.Entry != "report-viewer/index.html" || slots.ReportViewer.Mode != "augment" || slots.ReportViewer.NeedsWASM {
			t.Fatalf("unexpected oi_coding ui_slots.report_viewer: %+v", slots.ReportViewer)
		}
	})
}
