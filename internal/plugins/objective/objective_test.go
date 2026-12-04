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

	sampleCfg := []byte(`{
		"items": [
			{
				"item_id": "q1",
				"kind": "single_choice",
				"prompt": "Pick A",
				"options": ["A", "B"],
				"points": 5,
				"answer_key": "A"
			}
		]
	}`)
	if err := probSchema.ValidateJSON(sampleCfg); err != nil {
		t.Fatalf("sample config should pass problem_config_schema: %v", err)
	}

	// x-student-visible MUST strip items[].answer_key!
	projected, err := jsonschema.ProjectStudentVisible(manifest.ProblemConfigSchema, sampleCfg)
	if err != nil {
		t.Fatalf("ProjectStudentVisible: %v", err)
	}
	var pub map[string]any
	if err := json.Unmarshal(projected, &pub); err != nil {
		t.Fatalf("unmarshal projected: %v", err)
	}
	items := pub["items"].([]any)
	item0 := items[0].(map[string]any)
	if _, leaked := item0["answer_key"]; leaked {
		t.Fatalf("answer_key leaked in x-student-visible projection: %+v", item0)
	}
	if item0["item_id"] != "q1" || item0["prompt"] != "Pick A" {
		t.Fatalf("expected student-visible fields preserved, got %+v", item0)
	}

	// answer_payload_schema accepts string or string[] values and rejects invalid types.
	if err := ansSchema.ValidateJSON([]byte(`{"q1":"A","q2":["B","C"]}`)); err != nil {
		t.Fatalf("valid answer content rejected: %v", err)
	}
	if err := ansSchema.ValidateJSON([]byte(`{"q1":12345}`)); err == nil {
		t.Fatal("expected numeric answer value to fail answer_payload_schema")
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
			name: "valid mixed objective config",
			config: `{
				"items": [
					{"item_id":"q1","kind":"single_choice","prompt":"2+2?","options":["3","4","5"],"points":10,"answer_key":"4"},
					{"item_id":"q2","kind":"multi_choice","prompt":"Primes","options":["2","3","4","5"],"points":15,"partial_credit":true,"answer_key":["2","3","5"]},
					{"item_id":"q3","kind":"fill_blank","prompt":"Capital of France","points":5,"case_insensitive":true,"answer_key":"Paris"},
					{"item_id":"q4","kind":"fill_blank","prompt":"2+2 word","points":5,"answer_key":["four","4"]}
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
			name:      "invalid empty items",
			config:    `{"items":[]}`,
			wantValid: false,
		},
		{
			name:      "invalid missing item_id",
			config:    `{"items":[{"item_id":"  ","kind":"fill_blank","prompt":"x","points":1,"answer_key":"a"}]}`,
			wantValid: false,
		},
		{
			name: "invalid duplicate item_id",
			config: `{"items":[
				{"item_id":"q1","kind":"fill_blank","prompt":"x","points":1,"answer_key":"a"},
				{"item_id":"q1","kind":"fill_blank","prompt":"y","points":2,"answer_key":"b"}
			]}`,
			wantValid: false,
		},
		{
			name:      "invalid zero points",
			config:    `{"items":[{"item_id":"q1","kind":"fill_blank","prompt":"x","points":0,"answer_key":"a"}]}`,
			wantValid: false,
		},
		{
			name:      "invalid negative points",
			config:    `{"items":[{"item_id":"q1","kind":"fill_blank","prompt":"x","points":-5,"answer_key":"a"}]}`,
			wantValid: false,
		},
		{
			name:      "invalid unknown kind",
			config:    `{"items":[{"item_id":"q1","kind":"essay","prompt":"x","points":5,"answer_key":"a"}]}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice empty options",
			config:    `{"items":[{"item_id":"q1","kind":"single_choice","prompt":"x","options":[],"points":5,"answer_key":"A"}]}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice answer_key not in options",
			config:    `{"items":[{"item_id":"q1","kind":"single_choice","prompt":"x","options":["A","B"],"points":5,"answer_key":"C"}]}`,
			wantValid: false,
		},
		{
			name:      "invalid single_choice array answer_key",
			config:    `{"items":[{"item_id":"q1","kind":"single_choice","prompt":"x","options":["A","B"],"points":5,"answer_key":["A"]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice empty options",
			config:    `{"items":[{"item_id":"q1","kind":"multi_choice","prompt":"x","options":[],"points":5,"answer_key":["A"]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice empty answer_key",
			config:    `{"items":[{"item_id":"q1","kind":"multi_choice","prompt":"x","options":["A","B"],"points":5,"answer_key":[]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice answer_key string instead of array",
			config:    `{"items":[{"item_id":"q1","kind":"multi_choice","prompt":"x","options":["A","B"],"points":5,"answer_key":"A"}]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice duplicate answer_key",
			config:    `{"items":[{"item_id":"q1","kind":"multi_choice","prompt":"x","options":["A","B"],"points":5,"answer_key":["A","A"]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid multi_choice answer_key not in options",
			config:    `{"items":[{"item_id":"q1","kind":"multi_choice","prompt":"x","options":["A","B"],"points":5,"answer_key":["A","Z"]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank empty string answer_key",
			config:    `{"items":[{"item_id":"q1","kind":"fill_blank","prompt":"x","points":5,"answer_key":"   "}]}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank empty array answer_key",
			config:    `{"items":[{"item_id":"q1","kind":"fill_blank","prompt":"x","points":5,"answer_key":[]}]}`,
			wantValid: false,
		},
		{
			name:      "invalid fill_blank array with blank element",
			config:    `{"items":[{"item_id":"q1","kind":"fill_blank","prompt":"x","points":5,"answer_key":["ok","   "]}]}`,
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

func TestObjectivePlugin_EvaluateSingleShot_TableDriven(t *testing.T) {
	p := objective.New()

	problemCfg := `{
		"items": [
			{
				"item_id": "q1_sc",
				"kind": "single_choice",
				"prompt": "2 + 2 = ?",
				"options": ["3", "4", "5"],
				"points": 10,
				"answer_key": "4"
			},
			{
				"item_id": "q2_mc_all",
				"kind": "multi_choice",
				"prompt": "All-or-nothing primes",
				"options": ["2", "3", "4"],
				"points": 10,
				"partial_credit": false,
				"answer_key": ["2", "3"]
			},
			{
				"item_id": "q3_mc_part",
				"kind": "multi_choice",
				"prompt": "Partial-credit vowels",
				"options": ["a", "e", "i", "x"],
				"points": 15,
				"partial_credit": true,
				"answer_key": ["a", "e", "i"]
			},
			{
				"item_id": "q4_fb_cs",
				"kind": "fill_blank",
				"prompt": "Case-sensitive Go",
				"points": 5,
				"case_insensitive": false,
				"answer_key": "Go"
			},
			{
				"item_id": "q5_fb_ci",
				"kind": "fill_blank",
				"prompt": "Case-insensitive Paris",
				"points": 10,
				"case_insensitive": true,
				"answer_key": ["Paris", "City of Light"]
			}
		]
	}`
	// Total raw_max_score = 10 + 10 + 15 + 5 + 10 = 50.

	tests := []struct {
		name           string
		answerPayload  string
		wantVerdict    string
		wantRawScore   float64
		wantNormScore  float64
		wantItemScores map[string]float64
	}{
		{
			name: "all correct -> Accepted 1.0",
			answerPayload: `{
				"schema_version": "v1",
				"content": {
					"q1_sc": "4",
					"q2_mc_all": ["3", "2", "2"],
					"q3_mc_part": ["i", "a", "e"],
					"q4_fb_cs": "  Go  ",
					"q5_fb_ci": "  pArIs "
				},
				"attachments": []
			}`,
			wantVerdict:   gradereport.VerdictAccepted,
			wantRawScore:  50,
			wantNormScore: 1.0,
			wantItemScores: map[string]float64{
				"q1_sc":      10,
				"q2_mc_all":  10,
				"q3_mc_part": 15,
				"q4_fb_cs":   5,
				"q5_fb_ci":   10,
			},
		},
		{
			name: "all missing -> WrongAnswer 0.0",
			answerPayload: `{
				"schema_version": "v1",
				"content": {},
				"attachments": []
			}`,
			wantVerdict:   gradereport.VerdictWrongAnswer,
			wantRawScore:  0,
			wantNormScore: 0.0,
			wantItemScores: map[string]float64{
				"q1_sc":      0,
				"q2_mc_all":  0,
				"q3_mc_part": 0,
				"q4_fb_cs":   0,
				"q5_fb_ci":   0,
			},
		},
		{
			name: "multi_choice partial_credit=true proportional (2/3 of 15 = 10), partial_credit=false subset = 0, case-sensitive miss = 0",
			answerPayload: `{
				"schema_version": "v1",
				"content": {
					"q1_sc": "4",
					"q2_mc_all": ["2"],
					"q3_mc_part": ["a", "e", "a"],
					"q4_fb_cs": "go",
					"q5_fb_ci": "city of light"
				},
				"attachments": []
			}`,
			wantVerdict:   gradereport.VerdictPartial,
			wantRawScore:  30, // 10 + 0 + 10 + 0 + 10
			wantNormScore: 0.6,
			wantItemScores: map[string]float64{
				"q1_sc":      10,
				"q2_mc_all":  0,
				"q3_mc_part": 10,
				"q4_fb_cs":   0,
				"q5_fb_ci":   10,
			},
		},
		{
			name: "multi_choice partial_credit=true with ANY wrong selection -> 0 points",
			answerPayload: `{
				"schema_version": "v1",
				"content": {
					"q1_sc": "3",
					"q2_mc_all": ["2", "3", "4"],
					"q3_mc_part": ["a", "e", "x"],
					"q4_fb_cs": "Rust",
					"q5_fb_ci": "London"
				},
				"attachments": []
			}`,
			wantVerdict:   gradereport.VerdictWrongAnswer,
			wantRawScore:  0,
			wantNormScore: 0.0,
			wantItemScores: map[string]float64{
				"q1_sc":      0,
				"q2_mc_all":  0,
				"q3_mc_part": 0,
				"q4_fb_cs":   0,
				"q5_fb_ci":   0,
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := p.EvaluateSingleShot(context.Background(), &simulsysv1.EvaluateSingleShotRequest{
				ProblemConfigJson: []byte(problemCfg),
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

			rep, err := gradereport.ValidateAutoOutput(resp.GetCompletionMode(), resp.GetGradeReportJson())
			if err != nil {
				t.Fatalf("output failed dual-side invariant validation: %v", err)
			}
			if *rep.Verdict != tc.wantVerdict {
				t.Fatalf("Verdict = %q, want %q", *rep.Verdict, tc.wantVerdict)
			}
			if math.Abs(*rep.RawScore-tc.wantRawScore) > 1e-9 || math.Abs(*rep.RawMaxScore-50) > 1e-9 {
				t.Fatalf("raw_score/raw_max_score = %v/%v, want %v/50", *rep.RawScore, *rep.RawMaxScore, tc.wantRawScore)
			}
			if math.Abs(*rep.NormalizedScore-tc.wantNormScore) > 1e-9 {
				t.Fatalf("normalized_score = %v, want %v", *rep.NormalizedScore, tc.wantNormScore)
			}
			if len(rep.ScoreItems) != len(tc.wantItemScores) {
				t.Fatalf("score_items len = %d, want %d", len(rep.ScoreItems), len(tc.wantItemScores))
			}
			for _, si := range rep.ScoreItems {
				wantPts, ok := tc.wantItemScores[si.ID]
				if !ok {
					t.Fatalf("unexpected score item %q", si.ID)
				}
				if si.Score == nil || math.Abs(*si.Score-wantPts) > 1e-9 {
					t.Errorf("score item %s = %v, want %v", si.ID, si.Score, wantPts)
				}
			}
			if len(rep.Stages) != 1 || len(rep.Stages[0].CaseRuns) != len(tc.wantItemScores) {
				t.Fatalf("expected 1 single_shot stage with %d case_runs, got %+v", len(tc.wantItemScores), rep.Stages)
			}
			for _, cr := range rep.Stages[0].CaseRuns {
				if cr.DispatchAttempt != 2 {
					t.Errorf("case_run %s dispatch_attempt = %d, want 2", cr.CaseID, cr.DispatchAttempt)
				}
			}
		})
	}
}
