package app_test

import (
	"encoding/json"
	"math"
	"net/http"
	"strings"
	"testing"

	nodeconfig "simulsys/internal/node/config"
)

func TestSubjectiveRubric_Disclosure(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	aid := e.createAssessment(t, e.inst1, nil)
	for _, tc := range []struct {
		mode, disclosure string
		names, points    bool
	}{
		{"analytic", "", false, false},
		{"analytic", "hidden", false, false},
		{"analytic", "names", true, false},
		{"analytic", "points", true, true},
		{"holistic", "points", false, false},
	} {
		config := `{"answer_mode":"online","manual_grading":{"mode":"` + tc.mode + `","max_points":10,"grading_notes_md":"private notes","reference_answer_md":"private answer","rubric":[{"id":"secret-id","label":"Method","max_points":4.75,"grading_notes_md":"private rule","levels_enabled":true,"levels":[{"id":"level-id","label":"Missing link","score":2.5,"criteria_md":"private reasoning"}]}]`
		if tc.disclosure != "" {
			config += `,"rubric_visibility":"` + tc.disclosure + `"`
		}
		p := createSubjectiveProblem(t, e, config+`}}`)
		e.publish(t, e.inst2, p)
		item := "/api/v1/assessments/" + aid + "/items/" + e.mountItem(t, e.inst1, aid, p, 25, nil)
		for _, url := range []string{item + "/revision", "/api/v1/problems/" + p + "?view=solve"} {
			var raw json.RawMessage
			responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, url, nil), http.StatusOK, &raw)
			data := string(raw)
			if strings.Contains(data, `"levels`) || strings.Contains(data, "Missing link") || strings.Contains(data, "private reasoning") {
				t.Fatalf("disclosed scoring levels via %s: %s", url, data)
			}
			if strings.Contains(data, "Method") != tc.names || strings.Contains(data, `"max_points":4.75`) != tc.points || strings.Contains(data, "secret-id") || strings.Contains(data, "private rule") || strings.Contains(data, "private notes") || strings.Contains(data, "private answer") || strings.Contains(data, `"manual_grading"`) != tc.names {
				t.Fatalf("%+v via %s: %s", tc, url, data)
			}
		}
	}
}

func TestSubjectiveRubric_ScoringLevels(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	const pair = `[{"id":"a","label":"Gap","score":1.75,"criteria_md":"Missing step"},{"id":"b","label":"Slip","score":1.75}]`
	for _, tc := range []struct {
		enabled bool
		levels  string
		status  int
	}{
		{true, pair, http.StatusCreated},
		{false, `[{"id":"a","label":"","score":null}]`, http.StatusCreated},
		{true, `[]`, http.StatusBadRequest},
		{true, strings.Replace(pair, `"Gap"`, `" "`, 1), http.StatusBadRequest},
		{true, strings.Replace(pair, `"Gap"`, `" Slip "`, 1), http.StatusBadRequest},
		{true, strings.Replace(pair, `"b"`, `"a"`, 1), http.StatusBadRequest},
		{true, strings.Replace(pair, "1.75", "null", 1), http.StatusBadRequest},
		{true, strings.Replace(pair, "1.75", "-0.01", 1), http.StatusBadRequest},
		{true, strings.Replace(pair, "1.75", "2.51", 1), http.StatusBadRequest},
		{true, strings.Replace(pair, "1.75", "1.751", 1), http.StatusBadRequest},
	} {
		config, err := json.Marshal(map[string]any{"answer_mode": "online", "manual_grading": map[string]any{
			"mode": "analytic", "rubric": []any{map[string]any{"id": "proof", "label": "Proof", "max_points": 2.5,
				"levels_enabled": tc.enabled, "levels": json.RawMessage(tc.levels)}},
		}})
		if err != nil {
			t.Fatal(err)
		}
		p := createSubjectiveProblem(t, e, string(config))
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+p+"/publish", nil), tc.status, nil)
	}
}

func TestSubjectiveRubric_InitialReviewAndScale(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	config := func(items string) string {
		return `{"answer_mode":"online","manual_grading":{"mode":"analytic","max_points":-1,"rubric":[` + items + `]}}`
	}
	const steps = `{"id":"a","label":"First","max_points":4,"grading_notes_md":"private item guidance","levels_enabled":true,"levels":[{"id":"l1","label":"Private level","score":3,"criteria_md":"private criterion"}]},{"id":"b","label":"Second","max_points":4},{"id":"c","label":"Third","max_points":2}`
	const marks = `[{"score_item_id":"a","score":4,"max_score":4},{"score_item_id":"b","score":4,"max_score":4},{"score_item_id":"c","score":0,"max_score":2}]`
	publish := func(items string) string {
		t.Helper()
		p := createSubjectiveProblem(t, e, config(items))
		e.publish(t, e.inst2, p)
		return p
	}
	p := publish(steps)
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback"})
	path := "/api/v1/assessments/" + aid
	mount := func(problem string, points float64) string {
		return path + "/items/" + e.mountItem(t, e.inst1, aid, problem, points, nil)
	}
	cases := []struct {
		item, scores string
		rate, points float64
	}{
		{mount(p, 25), marks, .8, 20},
		{mount(p, 5), marks, .8, 4},
		{mount(publish(`{"id":"a","label":"Reasoning","max_points":3}`), 25), `[{"score_item_id":"a","score":1,"max_score":3}]`, 1.0 / 3, 25.0 / 3},
		{mount(publish(`{"id":"a","label":"Reasoning","max_points":2.5}`), 5), `[{"score_item_id":"a","score":1.75,"max_score":2.5}]`, .7, 3.5},
	}
	startAssessment(t, e.stuA, path)
	for i, tc := range cases {
		result := submitSubjective(t, e.stuA, tc.item, "My proof")
		waitForEvaluationStatus(t, e.inst1, result, "AwaitingReview")
		url := "/api/v1/evaluations/" + result.Evaluation.ID.String()
		if i == 0 {
			var pending json.RawMessage
			responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, url, nil), http.StatusOK, &pending)
			if strings.Contains(string(pending), "First") || strings.Contains(string(pending), "private item guidance") {
				t.Fatalf("pending report disclosed rubric: %s", pending)
			}
			for _, body := range []string{
				`{"normalized_score":0.8}`,
				`{"normalized_score":0.8,"score_item_scores":` + strings.Replace(marks, `"score":0,`, "", 1) + `}`,
				`{"normalized_score":0.8001,"score_item_scores":` + strings.Replace(marks, `"score":0,`, `"score":0.001,`, 1) + `}`,
			} {
				input := json.RawMessage(`{"kind":"initial_review",` + body[1:])
				responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, url+"/reviews", input), http.StatusBadRequest, nil)
			}
		}
		input := map[string]any{"kind": "initial_review", "normalized_score": tc.rate, "score_item_scores": json.RawMessage(tc.scores)}
		responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, url+"/reviews", input), http.StatusCreated, nil)
		if i == 0 {
			var reviewed json.RawMessage
			responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, url, nil), http.StatusOK, &reviewed)
			if !strings.Contains(string(reviewed), "First") || strings.Contains(string(reviewed), "private item guidance") || strings.Contains(string(reviewed), "Private level") || strings.Contains(string(reviewed), "private criterion") {
				t.Fatalf("wrong full feedback: %s", reviewed)
			}
		}
		sub := getAssessmentSubmission(t, e.stuA, result.Submission.ID.String())
		if sub.EffectiveNormalizedScore == nil || *sub.EffectiveNormalizedScore != tc.rate || sub.EffectivePoints == nil || math.Abs(*sub.EffectivePoints-tc.points) > 1e-12 {
			t.Fatalf("case %d: want %v (%v), got %+v", i, tc.points, tc.rate, sub)
		}
	}
	for _, bad := range []string{"", strings.Replace(steps, "First", "  ", 1), strings.Replace(steps, `"max_points":4`, `"max_points":null`, 1)} {
		id := createSubjectiveProblem(t, e, config(bad))
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/publish", nil), http.StatusBadRequest, nil)
	}
}
