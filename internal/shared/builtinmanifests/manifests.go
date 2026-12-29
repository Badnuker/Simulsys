package builtinmanifests

import "strings"

const (
	objectiveID          = "builtin.objective"
	SubjectiveID         = "builtin.subjective"
	SubjectiveCapability = "plugin:" + SubjectiveID + "@^1.0"
)

// AvailableForAuthoring excludes built-ins no longer shipped with the node,
// even when an enabled registration remains in a development database.
// External plugin availability is determined by registration alone.
func AvailableForAuthoring(pluginID string) bool {
	return pluginID == objectiveID || pluginID == SubjectiveID || !strings.HasPrefix(pluginID, "builtin.")
}

// RequiresStatement describes a host field outside problem_config_schema. This applies
// to already installed manifests too, regardless of their optional UI metadata.
func RequiresStatement(pluginID string) bool {
	return pluginID == objectiveID || pluginID == SubjectiveID
}

// RequiresTitleAtPublish defers naming until publication instead of generating a draft title.
func RequiresTitleAtPublish(pluginID string) bool {
	return pluginID == SubjectiveID
}

// ObjectiveJSON returns the canonical immutable Plugin Manifest JSON for builtin.objective@1.0.0.
// Shared between Panel first-start bootstrap and Judge Node built-in plugin execution without
// introducing any Panel -> internal/plugins dependency.
func ObjectiveJSON() []byte {
	return []byte(objectiveManifestJSON)
}

// SubjectiveJSON returns the canonical immutable Plugin Manifest JSON for builtin.subjective@1.0.0.
func SubjectiveJSON() []byte {
	return []byte(subjectiveManifestJSON)
}

// All returns all built-in declarative manifests shipped with Simulsys.
func All() [][]byte {
	return [][]byte{
		ObjectiveJSON(),
		SubjectiveJSON(),
	}
}

const objectiveManifestJSON = `{
  "plugin_id": "` + objectiveID + `",
  "version": "1.0.0",
  "plugin_api_version": "v1",
  "execution_mode": "single_shot",
  "display_name": "Objective Question",
  "description": "Built-in single-item objective question plugin supporting single-choice, multi-choice, true/false, and multi-blank fill-in-the-blank",
  "base_capabilities": ["plugin:builtin.objective@^1.0"],
  "problem_config_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "required": ["kind"],
    "additionalProperties": false,
    "properties": {
      "kind": {
        "type": "string",
        "enum": ["single_choice", "multi_choice", "true_false", "fill_blank"],
        "x-student-visible": true
      },
      "points": {
        "type": "number",
        "exclusiveMinimum": 0,
        "x-student-visible": true
      },
      "options": {
        "type": "array",
        "x-student-visible": true,
        "items": {
          "type": "object",
          "required": ["option_id", "content_md"],
          "additionalProperties": false,
          "properties": {
            "option_id": {
              "type": "string",
              "minLength": 1,
              "x-student-visible": true
            },
            "content_md": {
              "type": "string",
              "x-student-visible": true
            }
          }
        }
      },
      "partial_credit_mode": {
        "type": "string",
        "enum": ["none", "proportional", "half_credit"],
        "x-student-visible": true
      },
      "blanks": {
        "type": "array",
        "x-student-visible": true,
        "items": {
          "type": "object",
          "required": ["blank_id", "accepted_answers"],
          "additionalProperties": false,
          "properties": {
            "blank_id": {
              "type": "string",
              "minLength": 1,
              "x-student-visible": true
            },
            "label": {
              "type": "string",
              "x-student-visible": true
            },
            "weight": {
              "type": "number",
              "exclusiveMinimum": 0,
              "x-student-visible": true
            },
            "case_insensitive": {
              "type": "boolean",
              "x-student-visible": true
            },
            "trim_whitespace": {
              "type": "boolean",
              "x-student-visible": true
            },
            "accepted_answers": {
              "type": "array",
              "minItems": 1,
              "items": {
                "type": "string",
                "minLength": 1
              }
            }
          }
        }
      },
      "answer_key": {
        "oneOf": [
          { "type": "string" },
          { "type": "array", "items": { "type": "string" } },
          { "type": "boolean" }
        ]
      },
      "explanation_md": {
        "type": "string"
      },
      "show_explanation_in_practice": {
        "type": "boolean"
      }
    }
  },
  "answer_payload_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "additionalProperties": false,
    "properties": {
      "selected_option_id": { "type": "string" },
      "selected_option_ids": {
        "type": "array",
        "items": { "type": "string" }
      },
      "boolean_answer": { "type": "boolean" },
      "blank_answers": {
        "type": "object",
        "additionalProperties": { "type": "string" }
      }
    }
  },
  "ui_schema": {
    "answer_input": {
      "widget": "form",
      "workspace_layout": "inline_sheet",
      "layout": "objective_item"
    },
    "problem_editor": {
      "widget": "form"
    },
    "report_viewer": {
      "widget": "grade_report"
    }
  },
  "default_template": {
    "kind": "single_choice",
    "points": 1,
    "options": [
      { "option_id": "opt_a", "content_md": "" },
      { "option_id": "opt_b", "content_md": "" },
      { "option_id": "opt_c", "content_md": "" },
      { "option_id": "opt_d", "content_md": "" }
    ],
    "answer_key": "opt_a",
    "explanation_md": "",
    "show_explanation_in_practice": false
  }
}`

const subjectiveManifestJSON = `{
  "plugin_id": "` + SubjectiveID + `",
  "version": "1.0.0",
  "plugin_api_version": "v1",
  "execution_mode": "single_shot",
  "display_name": "Subjective Problem",
  "answer_file_policy": true,
  "base_capabilities": ["` + SubjectiveCapability + `"],
  "problem_config_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "type": "object",
    "additionalProperties": false,
    "required":["answer_mode","manual_grading"],
    "properties": {
      "auto_title": {"type":"boolean"},
      "show_reference_in_practice": {"type":"boolean"},
      "answer_mode": {"enum":["online","file","mixed"], "x-student-visible":true},
      "answer_instructions_md": {"type":"string", "x-student-visible":true},
      "answer_template_md": {"type":"string", "x-student-visible":true, "x-student-visible-when":{"answer_mode":["online","mixed"]}},
      "allow_inline_images": {"type":"boolean", "x-student-visible":true, "x-student-visible-when":{"answer_mode":["online","mixed"]}},
      "mixed_requirement": {"type":"string", "x-student-visible":true, "x-student-visible-when":{"answer_mode":"mixed"}},
      "min_words": {"type":"number", "x-student-visible":true, "x-student-visible-when":{"answer_mode":["online","mixed"]}},
      "max_words": {"type":"number", "x-student-visible":true, "x-student-visible-when":{"answer_mode":["online","mixed"]}},
      "max_attachments": {"type":"number", "x-student-visible":true, "x-student-visible-when":{"answer_mode":["file","mixed"]}},
      "max_attachment_mb": {"type":"number", "x-student-visible":true, "x-student-visible-when":{"answer_mode":["file","mixed"]}},
      "max_total_mb": {"type":"number", "x-student-visible":true, "x-student-visible-when":{"answer_mode":["file","mixed"]}},
      "allowed_extensions": {"type":"array", "items":{"type":"string"}, "x-student-visible":true, "x-student-visible-when":{"answer_mode":["file","mixed"]}},
      "manual_grading": {
        "type":"object", "additionalProperties":false,
        "x-student-visible":true,
        "x-student-visible-when":{"/manual_grading/mode":"analytic","/manual_grading/rubric_visibility":["names","points"]},
        "required":["mode"],
        "properties": {
          "mode": {"enum":["holistic","analytic"]},
          "max_points": {"type":["number","null"]},
          "reference_answer_md": {"type":"string"},
          "grading_notes_md": {"type":"string"},
          "rubric_visibility": {"enum":["hidden","names","points"]},
          "rubric": {
            "type":"array", "x-student-visible":true,
            "items": {
              "type":"object", "additionalProperties":false,
              "properties": {
                "id": {"type":"string"},
                "label": {"type":"string", "x-student-visible":true},
                "max_points": {"type":["number","null"], "x-student-visible":true, "x-student-visible-when":{"/manual_grading/rubric_visibility":"points"}},
                "grading_notes_md": {"type":"string"},
                "levels_enabled": {"type":"boolean"},
                "levels": {
                  "type":"array",
                  "items": {
                    "type":"object", "additionalProperties":false,
                    "properties": {
                      "id": {"type":"string"},
                      "label": {"type":"string"},
                      "score": {"type":["number","null"]},
                      "criteria_md": {"type":"string"}
                    }
                  }
                }
              }
            }
          }
        }
      }
    }
  },
  "answer_payload_schema": {
    "$schema": "https://json-schema.org/draft/2020-12/schema",
    "x-answer-text": true,
    "type":"object", "additionalProperties":false,
    "properties": {
      "text":{"type":"string"},
      "inline_images":{"type":"object","additionalProperties":{"type":"string","pattern":"^[a-f0-9]{64}$"}}
    }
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
    "answer_mode":"online",
    "auto_title":true,
    "manual_grading":{"mode":"holistic","max_points":10}
  }
}`
