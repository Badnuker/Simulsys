package objective_test

import (
	"context"
	"encoding/json"
	"math"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/jsonschema"
)

func TestObjectivePlugin_ImplementsBuiltinPluginAndValidManifest(t *testing.T) {
	var p pluginhost.BuiltinPlugin = objective.New()

	if p.PluginID() != "builtin.objective" {
		t.Fatalf("PluginID = %q, want builtin.objective", p.PluginID())
	}
	if p.Version() != "1.0.0" {
		t.Fatalf("Version = %q, want 1.0.0", p.Version())
	}
	if p.PluginAPIVersion() != "v1" {
		t.Fatalf("PluginAPIVersion = %q, want v1", p.PluginAPIVersion())
	}
	if p.ExecutionMode() != "single_shot" {
		t.Fatalf("ExecutionMode = %q, want single_shot", p.ExecutionMode())
	}
	if len(p.BaseCapabilities()) != 1 || p.BaseCapabilities()[0] != "plugin:builtin.objective@^1.0" {
		t.Fatalf("BaseCapabilities = %v, want [plugin:builtin.objective@^1.0]", p.BaseCapabilities())
	}

	resp, err := p.GetManifest(context.Background(), &simulsysv1.GetManifestRequest{})
	if err != nil {
		t.Fatalf("GetManifest error: %v", err)
	}
	var manifest struct {
		PluginID            string          `json:"plugin_id"`
		Version             string          `json:"version"`
		PluginAPIVersion    string          `json:"plugin_api_version"`
		ExecutionMode       string          `json:"execution_mode"`
		BaseCapabilities    []string        `json:"base_capabilities"`
		ProblemConfigSchema json.RawMessage `json:"problem_config_schema"`
		AnswerPayloadSchema json.RawMessage `json:"answer_payload_schema"`
	}
	if err := json.Unmarshal(resp.GetManifestJson(), &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	if manifest.PluginID != "builtin.objective" || manifest.Version != "1.0.0" || manifest.PluginAPIVersion != "v1" || manifest.ExecutionMode != "single_shot" {
		t.Fatalf("unexpected manifest metadata: %+v", manifest)
	}

	probSchema, err := jsonschema.CompileDraft202012(manifest.ProblemConfigSchema)
	if err != nil {
		t.Fatalf("compile problem_config_schema: %v", err)
	}
	ansSchema, err := jsonschema.CompileDraft202012(manifest.AnswerPayloadSchema)
	if err != nil {
		t.Fatalf("compile answer_payload_schema: %v", err)
	}

	// Single-choice config passes schema and x-student-visible strips answer_key, explanation_md, show_explanation_in_practice.
	singleChoiceCfg := []byte(`{
		"kind": "single_choice",
		"points": 5,
		"options": [
			{"option_id": "opt_a", "content_md": "Option **A**"},
			{"option_id": "opt_b", "content_md": "Option **B**"}
		],
		"answer_key": "opt_a",
		"explanation_md": "Because $1+1=2$",
		"show_explanation_in_practice": true
	}`)
	if err := probSchema.ValidateJSON(singleChoiceCfg); err != nil {
		t.Fatalf("single_choice config should pass problem_config_schema: %v", err)
	}

	projected, err := jsonschema.ProjectStudentVisible(manifest.ProblemConfigSchema, singleChoiceCfg)
	if err != nil {
		t.Fatalf("ProjectStudentVisible: %v", err)
	}
	var pub map[string]any
	if err := json.Unmarshal(projected, &pub); err != nil {
		t.Fatalf("unmarshal projected: %v", err)
	}
	for _, forbidden := range []string{"answer_key", "explanation_md", "show_explanation_in_practice"} {
		if _, leaked := pub[forbidden]; leaked {
			t.Fatalf("%s leaked in x-student-visible projection: %+v", forbidden, pub)
		}
	}
	if pub["kind"] != "single_choice" {
		t.Fatalf("expected kind preserved, got %+v", pub)
	}
	opts := pub["options"].([]any)
	opt0 := opts[0].(map[string]any)
	if opt0["option_id"] != "opt_a" || opt0["content_md"] != "Option **A**" {
		t.Fatalf("expected option fields preserved, got %+v", opt0)
	}

	// Fill-blank config passes schema and x-student-visible strips blanks[].accepted_answers and explanation_md!
	fillBlankCfg := []byte(`{
		"kind": "fill_blank",
		"points": 10,
		"blanks": [
			{"blank_id": "b1", "label": "Blank 1", "weight": 2, "case_insensitive": true, "trim_whitespace": true, "accepted_answers": ["Paris", "City of Light"]}
		],
		"explanation_md": "Paris is the capital.",
		"show_explanation_in_practice": false
	}`)
	if err := probSchema.ValidateJSON(fillBlankCfg); err != nil {
		t.Fatalf("fill_blank config should pass problem_config_schema: %v", err)
	}
	projFill, err := jsonschema.ProjectStudentVisible(manifest.ProblemConfigSchema, fillBlankCfg)
	if err != nil {
		t.Fatalf("ProjectStudentVisible fill_blank: %v", err)
	}
	var pubFill map[string]any
	if err := json.Unmarshal(projFill, &pubFill); err != nil {
		t.Fatalf("unmarshal projFill: %v", err)
	}
	if _, leaked := pubFill["explanation_md"]; leaked {
		t.Fatalf("explanation_md leaked in fill_blank projection: %+v", pubFill)
	}
	blanks := pubFill["blanks"].([]any)
	b0 := blanks[0].(map[string]any)
	if _, leaked := b0["accepted_answers"]; leaked {
		t.Fatalf("accepted_answers leaked in fill_blank projection: %+v", b0)
	}
	if b0["blank_id"] != "b1" || b0["label"] != "Blank 1" {
		t.Fatalf("expected blank metadata preserved, got %+v", b0)
	}

	// Legacy items[] config MUST be rejected by problem_config_schema.
	if err := probSchema.ValidateJSON([]byte(`{"items":[{"item_id":"q1","kind":"single_choice","prompt":"x","options":["A"],"points":1,"answer_key":"A"}]}`)); err == nil {
		t.Fatal("expected legacy items[] config to fail problem_config_schema")
	}

	// answer_payload_schema accepts canonical fields for all 4 kinds and rejects invalid types/unknown fields.
	for _, validAns := range []string{
		`{}`,
		`{"selected_option_id":"opt_a"}`,
		`{"selected_option_ids":["opt_a","opt_b"]}`,
		`{"boolean_answer":true}`,
		`{"blank_answers":{"b1":"Paris","b2":"France"}}`,
	} {
		if err := ansSchema.ValidateJSON([]byte(validAns)); err != nil {
			t.Fatalf("valid answer %s rejected: %v", validAns, err)
		}
	}
	for _, invalidAns := range []string{
		`{"selected_option_id":123}`,
		`{"selected_option_ids":"opt_a"}`,
		`{"boolean_answer":"true"}`,
		`{"blank_answers":{"b1":123}}`,
		`{"unknown_key":"x"}`,
	} {
		if err := ansSchema.ValidateJSON([]byte(invalidAns)); err == nil {
			t.Fatalf("expected invalid answer %s to fail answer_payload_schema", invalidAns)
		}
	}
}

func TestObjectivePlugin_ValidateProblem_TableDriven(t *testing.T) {
	p := objective.New()

	tests := []struct {
		name      string
		config    string
		wantValid bool
	}{
		{
			name: "valid single_choice",
			config: `{
				"kind": "single_choice",
				"points": 5,
				"options": [
					{"option_id": "a", "content_md": "3"},
					{"option_id": "b", "content_md": "4"}
				],
				"answer_key": "b",
				"explanation_md": "2+2=4",
				"show_explanation_in_practice": true
			}`,
			wantValid: true,
		},
		{
			name: "valid multi_choice with half_credit",
			config: `{
				"kind": "multi_choice",
				"points": 10,
				"options": [
					{"option_id": "o1", "content_md": "2"},
					{"option_id": "o2", "content_md": "3"},
					{"option_id": "o3", "content_md": "4"}
				],
				"partial_credit_mode": "half_credit",
				"answer_key": ["o1", "o2"]
			}`,
			wantValid: true,
		},
		{
			name: "valid true_false",
			config: `{
				"kind": "true_false",
				"points": 2,
				"answer_key": false,
				"explanation_md": "Counterexample exists."
			}`,
			wantValid: true,
		},
		{
			name: "valid multi-blank fill_blank with custom weights",
			config: `{
				"kind": "fill_blank",
				"points": 10,
				"blanks": [
					{"blank_id": "b1", "label": "First", "weight": 1, "case_insensitive": true, "trim_whitespace": true, "accepted_answers": ["Paris", "paris"]},
					{"blank_id": "b2", "label": "Second", "weight": 3, "case_insensitive": false, "trim_whitespace": false, "accepted_answers": ["Go"]}
				]
			}`,
			wantValid: true,
		},
		{
			name:      "invalid malformed json",
			config:    `{bad`,
			wantValid: false,
		},
		{
			name:      "invalid legacy items array rejected",
			config:    `{"items":[{"item_id":"q1","kind":"single_choice","prompt":"x","options":["A"],"points":1,"answer_key":"A"}]}`,
			wantValid: false,
		},
		{
			name:      "invalid unknown field visibility rejected",
			config:    `{"kind":"true_false","answer_key":true,"visibility":"hidden"}`,
			wantValid: false,
		},
		{
			name:      "invalid unknown kind",
			config:    `{"kind":"essay","answer_key":"a"}`,
			wantValid: false,
		},
		{
			name:      "invalid non-positive points",
			config:    `{"kind":"true_false","points":0,"answer_key":true}`,
			wantValid: false,
		},
		{
			name:      "invalid negative points",
			config:    `{"kind":"true_false","points":-5,"answer_key":true}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice fewer than 2 options",
			config:    `{"kind":"single_choice","options":[{"option_id":"a","content_md":"Only one"}],"answer_key":"a"}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice duplicate option_id",
			config:    `{"kind":"single_choice","options":[{"option_id":"a","content_md":"1"},{"option_id":"a","content_md":"2"}],"answer_key":"a"}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice empty option_id",
			config:    `{"kind":"single_choice","options":[{"option_id":" ","content_md":"1"},{"option_id":"b","content_md":"2"}],"answer_key":"b"}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice answer_key not in options",
			config:    `{"kind":"single_choice","options":[{"option_id":"a","content_md":"1"},{"option_id":"b","content_md":"2"}],"answer_key":"z"}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice array answer_key",
			config:    `{"kind":"single_choice","options":[{"option_id":"a","content_md":"1"},{"option_id":"b","content_md":"2"}],"answer_key":["a"]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice empty answer_key",
			config:    `{"kind":"multi_choice","options":[{"option_id":"a","content_md":"1"},{"option_id":"b","content_md":"2"}],"answer_key":[]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice duplicate answer_key",
			config:    `{"kind":"multi_choice","options":[{"option_id":"a","content_md":"1"},{"option_id":"b","content_md":"2"}],"answer_key":["a","a"]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice answer_key not in options",
			config:    `{"kind":"multi_choice","options":[{"option_id":"a","content_md":"1"},{"option_id":"b","content_md":"2"}],"answer_key":["a","z"]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice unsupported partial_credit_mode",
			config:    `{"kind":"multi_choice","options":[{"option_id":"a","content_md":"1"},{"option_id":"b","content_md":"2"}],"partial_credit_mode":"quarter","answer_key":["a"]}`,
			wantValid: false,
		},
		{
			name:      "invalid true_false string answer_key",
			config:    `{"kind":"true_false","answer_key":"true"}`,
			wantValid: false,
		},
		{
			name:      "invalid true_false missing answer_key",
			config:    `{"kind":"true_false"}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank empty blanks",
			config:    `{"kind":"fill_blank","blanks":[]}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank duplicate blank_id",
			config:    `{"kind":"fill_blank","blanks":[{"blank_id":"b1","accepted_answers":["a"]},{"blank_id":"b1","accepted_answers":["b"]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank empty accepted_answers",
			config:    `{"kind":"fill_blank","blanks":[{"blank_id":"b1","accepted_answers":[]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank blank accepted_answer entry",
			config:    `{"kind":"fill_blank","blanks":[{"blank_id":"b1","accepted_answers":["ok","   "]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank non-positive weight",
			config:    `{"kind":"fill_blank","blanks":[{"blank_id":"b1","weight":0,"accepted_answers":["ok"]}]}`,
			wantValid: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := p.ValidateProblem(context.Background(), &simulsysv1.ValidateProblemRequest{
				ProblemConfigJson: []byte(tc.config),
			})
			if err != nil {
				t.Fatalf("ValidateProblem RPC error: %v", err)
			}
			if resp.GetValid() != tc.wantValid {
				t.Fatalf("Valid = %v, want %v (error=%+v diagnostics=%+v)", resp.GetValid(), tc.wantValid, resp.GetError(), resp.GetDiagnostics())
			}
			if !tc.wantValid {
				if resp.GetError() == nil || resp.GetError().GetCode() != simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID {
					t.Fatalf("expected PROBLEM_CONFIG_INVALID error, got %+v", resp.GetError())
				}
			} else if resp.GetError() != nil {
				t.Fatalf("expected nil error for valid config, got %+v", resp.GetError())
			}
		})
	}
}

func TestObjectivePlugin_EvaluateSingleShot_Matrix(t *testing.T) {
	p := objective.New()

	singleChoiceCfg := `{
		"kind": "single_choice",
		"points": 10,
		"options": [
			{"option_id": "opt_a", "content_md": "3"},
			{"option_id": "opt_b", "content_md": "4"},
			{"option_id": "opt_c", "content_md": "5"}
		],
		"answer_key": "opt_b",
		"explanation_md": "SECRET_EXPLANATION"
	}`

	multiNoneCfg := `{
		"kind": "multi_choice",
		"points": 12,
		"options": [
			{"option_id": "a", "content_md": "2"},
			{"option_id": "b", "content_md": "3"},
			{"option_id": "c", "content_md": "4"},
			{"option_id": "d", "content_md": "5"}
		],
		"partial_credit_mode": "none",
		"answer_key": ["a", "b", "d"]
	}`

	multiPropCfg := `{
		"kind": "multi_choice",
		"points": 15,
		"options": [
			{"option_id": "a", "content_md": "2"},
			{"option_id": "b", "content_md": "3"},
			{"option_id": "c", "content_md": "4"},
			{"option_id": "d", "content_md": "5"}
		],
		"partial_credit_mode": "proportional",
		"answer_key": ["a", "b", "d"]
	}`

	multiHalfCfg := `{
		"kind": "multi_choice",
		"points": 10,
		"options": [
			{"option_id": "a", "content_md": "2"},
			{"option_id": "b", "content_md": "3"},
			{"option_id": "c", "content_md": "4"},
			{"option_id": "d", "content_md": "5"}
		],
		"partial_credit_mode": "half_credit",
		"answer_key": ["a", "b", "d"]
	}`

	trueFalseCfg := `{
		"kind": "true_false",
		"points": 4,
		"answer_key": true,
		"explanation_md": "SECRET_TF_EXPLANATION"
	}`

	fillBlankWeightedCfg := `{
		"kind": "fill_blank",
		"points": 10,
		"blanks": [
			{"blank_id": "b1", "label": "Capital", "weight": 1, "case_insensitive": true, "trim_whitespace": true, "accepted_answers": ["Paris", "City of Light"]},
			{"blank_id": "b2", "label": "Language", "weight": 3, "case_insensitive": false, "trim_whitespace": false, "accepted_answers": ["Go"]}
		],
		"explanation_md": "SECRET_FILL_EXPLANATION"
	}`

	tests := []struct {
		name           string
		config         string
		answerPayload  string
		wantVerdict    string
		wantRawScore   float64
		wantRawMax     float64
		wantNormScore  float64
		wantScoreItems int
	}{
		{
			name:           "single_choice correct",
			config:         singleChoiceCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_id":"opt_b"},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictAccepted,
			wantRawScore:   10,
			wantRawMax:     10,
			wantNormScore:  1.0,
			wantScoreItems: 1,
		},
		{
			name:           "single_choice wrong",
			config:         singleChoiceCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_id":"opt_a"},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     10,
			wantNormScore:  0.0,
			wantScoreItems: 1,
		},
		{
			name:           "single_choice missing",
			config:         singleChoiceCfg,
			answerPayload:  `{"schema_version":"v1","content":{},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     10,
			wantNormScore:  0.0,
			wantScoreItems: 1,
		},
		{
			name:           "multi_choice none exact match with duplicates deduplicated",
			config:         multiNoneCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_ids":["d","a","b","a"]},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictAccepted,
			wantRawScore:   12,
			wantRawMax:     12,
			wantNormScore:  1.0,
			wantScoreItems: 1,
		},
		{
			name:           "multi_choice none missing one -> WrongAnswer 0",
			config:         multiNoneCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_ids":["a","b"]},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     12,
			wantNormScore:  0.0,
			wantScoreItems: 1,
		},
		{
			name:           "multi_choice proportional 2/3 -> Partial 10/15",
			config:         multiPropCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_ids":["a","d"]},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictPartial,
			wantRawScore:   10,
			wantRawMax:     15,
			wantNormScore:  2.0 / 3.0,
			wantScoreItems: 1,
		},
		{
			name:           "multi_choice proportional with wrong option -> WrongAnswer 0",
			config:         multiPropCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_ids":["a","b","c"]},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     15,
			wantNormScore:  0.0,
			wantScoreItems: 1,
		},
		{
			name:           "multi_choice half_credit 1/3 -> Partial 5/10 (50%)",
			config:         multiHalfCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_ids":["a"]},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictPartial,
			wantRawScore:   5,
			wantRawMax:     10,
			wantNormScore:  0.5,
			wantScoreItems: 1,
		},
		{
			name:           "multi_choice half_credit with wrong option -> WrongAnswer 0",
			config:         multiHalfCfg,
			answerPayload:  `{"schema_version":"v1","content":{"selected_option_ids":["a","c"]},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     10,
			wantNormScore:  0.0,
			wantScoreItems: 1,
		},
		{
			name:           "true_false correct",
			config:         trueFalseCfg,
			answerPayload:  `{"schema_version":"v1","content":{"boolean_answer":true},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictAccepted,
			wantRawScore:   4,
			wantRawMax:     4,
			wantNormScore:  1.0,
			wantScoreItems: 1,
		},
		{
			name:           "true_false wrong",
			config:         trueFalseCfg,
			answerPayload:  `{"schema_version":"v1","content":{"boolean_answer":false},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     4,
			wantNormScore:  0.0,
			wantScoreItems: 1,
		},
		{
			name:           "true_false missing",
			config:         trueFalseCfg,
			answerPayload:  `{"schema_version":"v1","content":{},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     4,
			wantNormScore:  0.0,
			wantScoreItems: 1,
		},
		{
			name:           "fill_blank all correct (equivalent answer + case_insensitive + trim)",
			config:         fillBlankWeightedCfg,
			answerPayload:  `{"schema_version":"v1","content":{"blank_answers":{"b1":"  city of light  ","b2":"Go"}},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictAccepted,
			wantRawScore:   10,
			wantRawMax:     10,
			wantNormScore:  1.0,
			wantScoreItems: 2,
		},
		{
			name:           "fill_blank partial (b1 correct weight 1/4 = 2.5, b2 has untrimmed spaces when trim_whitespace=false)",
			config:         fillBlankWeightedCfg,
			answerPayload:  `{"schema_version":"v1","content":{"blank_answers":{"b1":"pArIs","b2":" Go "}},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictPartial,
			wantRawScore:   2.5,
			wantRawMax:     10,
			wantNormScore:  0.25,
			wantScoreItems: 2,
		},
		{
			name:           "fill_blank case_insensitive=false mismatch",
			config:         fillBlankWeightedCfg,
			answerPayload:  `{"schema_version":"v1","content":{"blank_answers":{"b1":"London","b2":"go"}},"attachments":[]}`,
			wantVerdict:    gradereport.VerdictWrongAnswer,
			wantRawScore:   0,
			wantRawMax:     10,
			wantNormScore:  0.0,
			wantScoreItems: 2,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := p.EvaluateSingleShot(context.Background(), &simulsysv1.EvaluateSingleShotRequest{
				ProblemConfigJson: []byte(tc.config),
				AnswerPayloadJson: []byte(tc.answerPayload),
				AttemptNo:         2,
			})
			if err != nil {
				t.Fatalf("EvaluateSingleShot RPC error: %v", err)
			}
			if resp.GetError() != nil {
				t.Fatalf("unexpected plugin error: %+v", resp.GetError())
			}
			if resp.GetCompletionMode() != simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED {
				t.Fatalf("CompletionMode = %v, want COMPLETED", resp.GetCompletionMode())
			}

			// Judge Node output MUST NEVER embed answer_key, accepted_answers, or explanation_md!
			rawStr := string(resp.GetGradeReportJson())
			for _, secret := range []string{"SECRET_EXPLANATION", "SECRET_TF_EXPLANATION", "SECRET_FILL_EXPLANATION", "answer_key", "accepted_answers", "explanation_md"} {
				if containsSubstr(rawStr, secret) {
					t.Fatalf("SECURITY VIOLATION: raw GradeReport leaked %q: %s", secret, rawStr)
				}
			}

			rep, err := gradereport.ValidateAutoOutput(resp.GetCompletionMode(), resp.GetGradeReportJson())
			if err != nil {
				t.Fatalf("output failed dual-side invariant validation: %v", err)
			}
			if *rep.Verdict != tc.wantVerdict {
				t.Fatalf("Verdict = %q, want %q", *rep.Verdict, tc.wantVerdict)
			}
			if math.Abs(*rep.RawScore-tc.wantRawScore) > 1e-9 || math.Abs(*rep.RawMaxScore-tc.wantRawMax) > 1e-9 {
				t.Fatalf("raw_score/raw_max_score = %v/%v, want %v/%v", *rep.RawScore, *rep.RawMaxScore, tc.wantRawScore, tc.wantRawMax)
			}
			if math.Abs(*rep.NormalizedScore-tc.wantNormScore) > 1e-9 {
				t.Fatalf("normalized_score = %v, want %v", *rep.NormalizedScore, tc.wantNormScore)
			}
			if len(rep.ScoreItems) != tc.wantScoreItems {
				t.Fatalf("score_items len = %d, want %d", len(rep.ScoreItems), tc.wantScoreItems)
			}
			if rep.Metrics == nil || rep.Metrics["objective"] == nil {
				t.Fatalf("expected structured metrics.objective in GradeReport, got %+v", rep.Metrics)
			}
			if len(rep.Stages) != 1 || len(rep.Stages[0].CaseRuns) != tc.wantScoreItems {
				t.Fatalf("expected 1 single_shot stage with %d case_runs, got %+v", tc.wantScoreItems, rep.Stages)
			}
			for _, cr := range rep.Stages[0].CaseRuns {
				if cr.DispatchAttempt != 2 {
					t.Errorf("case_run %s dispatch_attempt = %d, want 2", cr.CaseID, cr.DispatchAttempt)
				}
			}
		})
	}
}

func containsSubstr(s, sub string) bool {
	return len(sub) > 0 && len(s) >= len(sub) && indexSubstr(s, sub) >= 0
}

func indexSubstr(s, sub string) int {
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}
