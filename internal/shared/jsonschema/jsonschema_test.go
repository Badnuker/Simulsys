package jsonschema_test

import (
	"encoding/json"
	"testing"

	"simulsys/internal/shared/jsonschema"
)

const objectiveSchema = `{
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
        "properties": {
          "item_id": { "type": "string", "minLength": 1, "x-student-visible": true },
          "kind": { "type": "string", "enum": ["single_choice", "multi_choice", "fill_blank"], "x-student-visible": true },
          "prompt": { "type": "string", "x-student-visible": true },
          "options": {
            "type": "array",
            "x-student-visible": true,
            "items": { "type": "string" }
          },
          "points": { "type": "number", "exclusiveMinimum": 0, "x-student-visible": true },
          "partial_credit": { "type": "boolean", "x-student-visible": true },
          "answer_key": {
            "oneOf": [
              { "type": "string" },
              { "type": "array", "items": { "type": "string" } }
            ]
          },
          "grading_hint": { "type": "string", "x-student-visible": false },
          "nested_meta": {
            "type": "object",
            "x-student-visible": true,
            "properties": {
              "tag": { "type": "string", "x-student-visible": true },
              "secret_rubric_note": { "type": "string" }
            }
          }
        }
      }
    },
    "author_notes": { "type": "string" },
    "string_flag_not_bool": { "type": "string", "x-student-visible": "true" }
  }
}`

func TestDraft202012_CompileAndValidate(t *testing.T) {
	schema, err := jsonschema.CompileDraft202012([]byte(objectiveSchema))
	if err != nil {
		t.Fatalf("CompileDraft202012 valid schema failed: %v", err)
	}

	validDoc := []byte(`{
		"items": [
			{
				"item_id": "q1",
				"kind": "single_choice",
				"prompt": "2 + 2 = ?",
				"options": ["3", "4", "5"],
				"points": 10,
				"answer_key": "4"
			}
		],
		"author_notes": "do not leak"
	}`)
	if err := schema.ValidateJSON(validDoc); err != nil {
		t.Fatalf("expected valid document to pass validation, got: %v", err)
	}

	// Missing required answer_key & invalid kind -> must fail with structured errors.
	invalidDoc := []byte(`{
		"items": [
			{
				"item_id": "q1",
				"kind": "essay",
				"prompt": "bad",
				"points": -5
			}
		]
	}`)
	if err := schema.ValidateJSON(invalidDoc); err == nil {
		t.Fatal("expected invalid document to fail Draft 2020-12 validation")
	}

	// Reject invalid Draft 2020-12 schemas.
	badSchemas := []string{
		`not-json`,
		`{"type": 123}`,
		`{"type": "object", "properties": "not-an-object"}`,
		`{"$schema": "http://json-schema.org/draft-04/schema#", "type": "object"}`,
		`{"type": "string", "pattern": "[unclosed"}`,
	}
	for _, raw := range badSchemas {
		if _, err := jsonschema.CompileDraft202012([]byte(raw)); err == nil {
			t.Errorf("expected CompileDraft202012(%s) to fail", raw)
		}
	}
}

func TestProjectStudentVisible_RecursiveDefaultDeny(t *testing.T) {
	fullConfig := []byte(`{
		"items": [
			{
				"item_id": "q1",
				"kind": "single_choice",
				"prompt": "Capital of France?",
				"options": ["Berlin", "Paris", "Rome"],
				"points": 10,
				"partial_credit": false,
				"answer_key": "Paris",
				"grading_hint": "exact match",
				"extra_unmodeled_secret": "leak-attempt",
				"nested_meta": {
					"tag": "geography",
					"secret_rubric_note": "must-strip",
					"undocumented_field": "must-strip"
				}
			}
		],
		"author_notes": "top secret instructor note",
		"string_flag_not_bool": "must-not-pass-non-boolean-true",
		"unknown_top_level": "must-strip"
	}`)

	projectedBytes, err := jsonschema.ProjectStudentVisible([]byte(objectiveSchema), fullConfig)
	if err != nil {
		t.Fatalf("ProjectStudentVisible failed: %v", err)
	}

	var projected map[string]any
	if err := json.Unmarshal(projectedBytes, &projected); err != nil {
		t.Fatalf("unmarshal projected JSON: %v", err)
	}

	// Top-level sensitive / unannotated / non-boolean-flag / unknown fields MUST be stripped.
	for _, forbidden := range []string{"author_notes", "string_flag_not_bool", "unknown_top_level"} {
		if _, exists := projected[forbidden]; exists {
			t.Errorf("top-level field %q MUST be stripped from public_problem_config, got: %s", forbidden, string(projectedBytes))
		}
	}

	itemsRaw, ok := projected["items"].([]any)
	if !ok || len(itemsRaw) != 1 {
		t.Fatalf("expected projected items array of len 1, got: %s", string(projectedBytes))
	}
	item, ok := itemsRaw[0].(map[string]any)
	if !ok {
		t.Fatalf("expected item object, got %T", itemsRaw[0])
	}

	// Visible fields MUST survive.
	if item["item_id"] != "q1" || item["prompt"] != "Capital of France?" {
		t.Errorf("expected visible item fields preserved, got %+v", item)
	}
	opts, ok := item["options"].([]any)
	if !ok || len(opts) != 3 || opts[1] != "Paris" {
		t.Errorf("expected visible primitive array options preserved, got %+v", item["options"])
	}

	// Nested sensitive fields inside visible parent array MUST be stripped!
	for _, forbidden := range []string{"answer_key", "grading_hint", "extra_unmodeled_secret"} {
		if _, exists := item[forbidden]; exists {
			t.Errorf("nested field items[0].%s MUST be stripped even though items is x-student-visible: true! got: %s", forbidden, string(projectedBytes))
		}
	}

	// Deeply nested object inside visible parent MUST ALSO apply default-deny!
	meta, ok := item["nested_meta"].(map[string]any)
	if !ok {
		t.Fatalf("expected nested_meta object preserved, got %+v", item["nested_meta"])
	}
	if meta["tag"] != "geography" {
		t.Errorf("expected nested_meta.tag preserved, got %+v", meta)
	}
	for _, forbidden := range []string{"secret_rubric_note", "undocumented_field"} {
		if _, exists := meta[forbidden]; exists {
			t.Errorf("deeply nested field nested_meta.%s MUST be stripped, got %+v", forbidden, meta)
		}
	}
}

func TestProjectStudentVisible_BooleanSchemasDoNotInheritFallbackVisibility(t *testing.T) {
	schema := []byte(`{"properties":{
		"labels":{
			"x-student-visible":true,
			"properties":{"private":true},
			"additionalProperties":{"type":"string", "x-student-visible":true}
		},
		"rows":{
			"x-student-visible":true,
			"prefixItems":[true],
			"items":{"properties":{"label":{"type":"string", "x-student-visible":true}}}
		}
	}}`)
	data := []byte(`{
		"labels":{"private":"answer key", "title":"Public"},
		"rows":[{"label":"private instructions"}, {"label":"Public"}]
	}`)
	out, err := jsonschema.ProjectStudentVisible(schema, data)
	if err != nil {
		t.Fatal(err)
	}
	var projected struct {
		Labels map[string]string   `json:"labels"`
		Rows   []map[string]string `json:"rows"`
	}
	if err := json.Unmarshal(out, &projected); err != nil {
		t.Fatal(err)
	}
	if len(projected.Labels) != 1 || projected.Labels["title"] != "Public" || len(projected.Rows) != 1 || projected.Rows[0]["label"] != "Public" {
		t.Fatalf("additionalProperties and items must only expose fields they describe, got %s", out)
	}
}

func TestProjectStudentVisible_SupportsLocalDefsRef(t *testing.T) {
	schemaWithDefs := `{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type": "object",
		"$defs": {
			"RubricItem": {
				"type": "object",
				"properties": {
					"id": { "type": "string", "x-student-visible": true },
					"max_points": { "type": "number", "x-student-visible": true },
					"internal_guide": { "type": "string" }
				}
			}
		},
		"properties": {
			"rubric": {
				"type": "array",
				"x-student-visible": true,
				"items": { "$ref": "#/$defs/RubricItem" }
			},
			"reference_solution": { "type": "string" }
		}
	}`
	data := `{
		"rubric": [
			{"id": "r1", "max_points": 5, "internal_guide": "deduct 2 if missing proof"}
		],
		"reference_solution": "the full answer"
	}`

	out, err := jsonschema.ProjectStudentVisible([]byte(schemaWithDefs), []byte(data))
	if err != nil {
		t.Fatalf("ProjectStudentVisible with $defs failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, exists := m["reference_solution"]; exists {
		t.Fatalf("reference_solution leaked: %s", string(out))
	}
	rubric := m["rubric"].([]any)
	r0 := rubric[0].(map[string]any)
	if r0["id"] != "r1" || r0["max_points"] != float64(5) {
		t.Fatalf("expected rubric visible fields, got %+v", r0)
	}
	if _, exists := r0["internal_guide"]; exists {
		t.Fatalf("internal_guide inside $ref leaked: %s", string(out))
	}
}
