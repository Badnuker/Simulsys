package builtinmanifests

// ObjectiveJSON returns the canonical immutable Plugin Manifest JSON for builtin.objective@1.0.0.
// Shared between Panel first-start bootstrap and Judge Node built-in plugin execution without
// introducing any Panel -> internal/plugins dependency (ADR-0002).
func ObjectiveJSON() []byte {
	return []byte(objectiveManifestJSON)
}

// ShortAnswerJSON returns the canonical immutable Plugin Manifest JSON for builtin.short_answer@1.0.0.
func ShortAnswerJSON() []byte {
	return []byte(shortAnswerManifestJSON)
}

// All returns all built-in declarative manifests shipped with Simulsys.
func All() [][]byte {
	return [][]byte{
		ObjectiveJSON(),
		ShortAnswerJSON(),
	}
}

const objectiveManifestJSON = `{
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
  },
  "ui_schema": {
    "answer_input": {
      "widget": "form",
      "workspace_layout": "inline_sheet",
      "layout": "item_cards"
    },
    "problem_editor": {
      "widget": "form"
    },
    "report_viewer": {
      "widget": "grade_report"
    }
  },
  "default_template": {
    "items": [
      {
        "item_id": "1",
        "kind": "single_choice",
        "prompt": "",
        "options": ["", "", "", ""],
        "points": 1,
        "answer_key": ""
      }
    ]
  }
}`

const shortAnswerManifestJSON = `{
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
  },
  "ui_schema": {
    "answer_input": {
      "widget": "markdown_editor",
      "workspace_layout": "split",
      "attachments_widget": "attachment_uploader"
    },
    "problem_editor": {
      "widget": "form"
    },
    "report_viewer": {
      "widget": "grade_report"
    }
  },
  "default_template": {
    "rubric": [
      {
        "id": "1",
        "label": "",
        "max_points": 10
      }
    ]
  }
}`
