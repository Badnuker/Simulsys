package app_test

import (
	"net/http"
	"strings"
	"testing"

	nodeconfig "simulsys/internal/node/config"
)

func TestSubjectiveCompleteness_AssessmentRetainsPartialAnswers(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	const config = `{"answer_mode":"online","answer_template_md":"## 起因\n\n## 结论","min_words":5,"max_words":5,"manual_grading":{"mode":"holistic","max_points":10}}`
	p := createSubjectiveProblem(t, e, config)
	e.publish(t, e.inst2, p)
	aid := e.createAssessment(t, e.inst1, nil)
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 10, nil)
	startAssessment(t, e.stuA, path)
	for _, tc := range []struct {
		text            string
		blank, complete bool
	}{
		{"## 起因\n\n## 结论", true, false},
		{"## 起因\n\n\n## 结论   ", true, false},
		{"## 结论", true, false},
		{"", true, false},
		{"**，** ![图](abc.png)", true, false},
		{"## 起因\n\nTCP\n## 结论", false, false},
		{"论因结起", false, false},
		{"## 结论\n\n## 起因 ABC 12 34", false, true},
		{"计算机网络课", false, false},
		{"## 结论\n**TCP** 三次握手", false, true},
		{"## 起因\n`TCP` 三次握手\n## 结论\n/assets/question.png", false, true},
		{"## 起因\n**[计算机网络](/reference)**\n## 结论\n![illustration](/assets/diagram.png)", false, true},
	} {
		sub := submitSubjective(t, e.stuA, item, tc.text)
		if tc.blank {
			view := waitForEvaluationStatus(t, e.inst1, sub, "Completed")
			if view.AutoNormalizedScore == nil || *view.AutoNormalizedScore != 0 {
				t.Fatalf("expected automatic zero for %q: %+v", tc.text, view)
			}
			reviews := "/api/v1/evaluations/" + sub.Evaluation.ID.String() + "/reviews"
			responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, reviews, map[string]any{"kind": "score_override", "score": 5}), http.StatusCreated, nil)
			continue
		}
		view := waitForEvaluationStatus(t, e.inst1, sub, "AwaitingReview")
		if view.Verdict != nil || view.EffectiveNormalizedScore != nil || view.Report == nil {
			t.Fatalf("premature score for %q: %+v", tc.text, view)
		}
		missing := false
		for _, stage := range view.Report.Stages {
			for _, check := range stage.CaseRuns {
				if check.CaseID == "word_count" && check.Note != "" {
					missing = true
				}
			}
		}
		if missing == tc.complete {
			t.Fatalf("unexpected count issue for %q: %+v", tc.text, view.Report)
		}
	}
}

func TestSubjectiveCompleteness_ReorderedTemplate(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	for _, middle := range []string{"大于", strings.Repeat("大于", 2000)} {
		config := `{"answer_mode":"online","answer_template_md":"甲` + middle + `乙","min_words":2,"max_words":2,"manual_grading":{"mode":"holistic","max_points":10}}`
		p := createSubjectiveProblem(t, e, config)
		e.publish(t, e.inst2, p)
		path := "/api/v1/problems/" + p + "/submissions"
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path, subjectiveAnswer(middle)), http.StatusBadRequest, nil)
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path, subjectiveAnswer("乙"+middle+"甲")), http.StatusCreated, nil)
	}
}

func TestSubjectiveCompleteness_PracticeChecksFrozenTemplate(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	const config = `{"answer_mode":"online","answer_instructions_md":"Explain","answer_template_md":"## 起因\n\n## 结论","min_words":5,"max_words":5,"manual_grading":{"mode":"holistic","max_points":10}}`
	for _, invalid := range []string{"0", "-1", "1.5", "6"} {
		id := createSubjectiveProblem(t, e, strings.Replace(config, `"min_words":5`, `"min_words":`+invalid, 1))
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/publish", nil), http.StatusBadRequest, nil)
	}
	p := createSubjectiveProblem(t, e, config)
	rev := e.publish(t, e.inst2, p)
	group, _ := createAndPublishProblemGroup(t, e.inst2, "Network practice", "Explain.", "public", []map[string]any{
		{"member_id": "essay", "source_problem_id": p, "pinned_source_revision_id": rev, "points": 10},
	})
	for _, content := range []map[string]any{{}, {"essay": map[string]any{"text": "## 结论"}}, {"essay": map[string]any{"text": "short"}}} {
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, "/api/v1/problems/"+group+"/submissions", map[string]any{
			"answer_payload": map[string]any{"schema_version": "1", "content": content},
		}), http.StatusBadRequest, nil)
	}
	path := "/api/v1/problems/" + p + "/submissions"
	for _, text := range []string{"", "## 起因\n\n## 结论", "## 结论", "## 起因\n\nTCP\n## 结论", "计算机网络课", "![计算机网络](diagram.png)", "**加粗文字**", "Computer Network", "2026"} {
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path, subjectiveAnswer(text)), http.StatusBadRequest, nil)
	}
	for _, text := range []string{"计算机网络", "## 起因\nTCP 三次握手\n## 结论", "**加粗文字** 2026", "Computer Network 你好啊", "## 起因\n\n## 结论\n[计算机网络](/doc) ![图](a.png)"} {
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path, subjectiveAnswer(text)), http.StatusCreated, nil)
	}
}
