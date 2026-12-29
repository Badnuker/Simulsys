package app_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
)

func TestSelfCheck_OnlyAssessmentEntersReview(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	p := createSubjectiveProblem(t, e, subjectiveConfig)
	e.publish(t, e.inst2, p)
	aid := e.createAssessment(t, e.inst1, nil)
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 30, nil)
	startAssessment(t, e.stuA, path)
	assessed := submitSubjective(t, e.stuA, item, "my proof")
	waitForEvaluationStatus(t, e.inst1, assessed, "AwaitingReview")

	practice := "/api/v1/problems/" + p
	first := submitSubjective(t, e.stuA, practice, "first proof")
	second := submitSubjective(t, e.stuA, practice, "second proof")
	pageBreak := submitSubjective(t, e.stuA, practice, "A\fB")
	for _, attempt := range []service.CreateSubmissionResult{first, second, pageBreak} {
		ev := waitForEvaluationStatus(t, e.stuA, attempt, "Completed")
		if ev.Verdict == nil || *ev.Verdict != "SelfCheck" || ev.AutoNormalizedScore != nil || ev.EffectiveNormalizedScore != nil || ev.Report == nil || ev.Report.Verdict == nil || *ev.Report.Verdict != "SelfCheck" || ev.Report.NormalizedScore != nil || ev.Report.RawScore != nil || ev.Report.RawMaxScore != nil || len(ev.Report.ScoreItems) != 0 {
			t.Fatalf("practice must complete without scoring: %+v report=%+v", ev, ev.Report)
		}
		reviews := "/api/v1/evaluations/" + ev.ID.String() + "/reviews"
		for _, kind := range []string{"initial_review", "score_override"} {
			responseJSON(t, e.admin.DoJSON(t, http.MethodPost, reviews, map[string]any{"kind": kind, "normalized_score": 1}), http.StatusConflict, nil)
		}
	}
	list := func(filter string) []service.SubmissionView {
		t.Helper()
		var result struct {
			Submissions []service.SubmissionView `json:"submissions"`
		}
		responseJSON(t, e.admin.DoJSON(t, http.MethodGet, "/api/v1/submissions?problem_id="+p+"&"+filter, nil), http.StatusOK, &result)
		return result.Submissions
	}
	if queue := list("status=AwaitingReview"); len(queue) != 1 || queue[0].ID != assessed.Submission.ID {
		t.Fatalf("wrong review queue: %+v", queue)
	}
	for _, verdict := range []string{"Accepted", "WrongAnswer"} {
		if scored := list("verdict=" + verdict); len(scored) != 0 {
			t.Fatalf("practice counted as %s: %+v", verdict, scored)
		}
	}
	history := list("verdict=SelfCheck")
	if len(history) != 3 || history[0].ID != pageBreak.Submission.ID || history[1].ID != second.Submission.ID || history[2].ID != first.Submission.ID || first.Submission.ID == second.Submission.ID {
		t.Fatalf("wrong practice history: %+v", history)
	}
	for i, answer := range []string{`A\fB`, "second proof", "first proof"} {
		sub := history[i]
		if sub.EffectiveStatus != "Completed" || sub.HasReviewRecord || sub.EffectiveNormalizedScore != nil || sub.EffectivePoints != nil || !strings.Contains(string(sub.AnswerPayload), answer) {
			t.Fatalf("practice changed: %+v", sub)
		}
	}
	postReview(t, e.inst1, "/api/v1/evaluations/"+assessed.Evaluation.ID.String()+"/reviews", json.RawMessage(`{
		"kind":"initial_review","normalized_score":0.5,
		"score_item_scores":[{"score_item_id":"a","score":2,"max_score":4},{"score_item_id":"b","score":3,"max_score":6}]
	}`))
	if graded := list("verdict=Graded"); len(graded) != 1 || graded[0].ID != assessed.Submission.ID || graded[0].EffectivePoints == nil || *graded[0].EffectivePoints != 15 {
		t.Fatalf("wrong scored range: %+v", graded)
	}
	var book struct {
		Scores []store.AssessmentItemScore `json:"scores"`
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, path+"/gradebook", nil), http.StatusOK, &book)
	if len(book.Scores) != 1 || book.Scores[0].SubmissionCount != 1 || book.Scores[0].Points == nil || *book.Scores[0].Points != 15 || book.Scores[0].SubmissionID == nil || *book.Scores[0].SubmissionID != assessed.Submission.ID {
		t.Fatalf("practice affected the assessment gradebook: %+v", book.Scores)
	}
}

func TestSelfCheck_FrozenFeedback(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	for _, tc := range []struct {
		status, reference string
		open              bool
	}{
		{"visible", "Visible solution", true},
		{"withheld", "Hidden solution", false},
		{"missing", "   ", true},
	} {
		t.Run(tc.status, func(t *testing.T) {
			cfg := map[string]any{
				"answer_mode": "online", "show_reference_in_practice": tc.open,
				"manual_grading": map[string]any{"mode": "holistic", "max_points": 10, "reference_answer_md": tc.reference, "grading_notes_md": "Private guidance"},
			}
			raw, err := json.Marshal(cfg)
			if err != nil {
				t.Fatal(err)
			}
			p := createSubjectiveProblem(t, e, string(raw))
			revision := e.publish(t, e.inst2, p)
			url := "/api/v1/problems/" + p
			get := func(path string) string {
				t.Helper()
				var data json.RawMessage
				responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, path, nil), http.StatusOK, &data)
				if strings.Contains(string(data), "Private guidance") || strings.Contains(string(data), "Hidden solution") || strings.Contains(string(data), "grading_notes_md") {
					t.Fatalf("restricted information in response: %s", data)
				}
				return string(data)
			}
			if strings.Contains(get(url+"?view=solve"), "Visible solution") {
				t.Fatal("reference visible before submission")
			}
			attempt := submitSubjective(t, e.stuA, url, "my solution")
			ev := waitForEvaluationStatus(t, e.stuA, attempt, "Completed")
			feedback := "/api/v1/evaluations/" + ev.ID.String()
			responseJSON(t, e.stuB.DoJSON(t, http.MethodGet, feedback, nil), http.StatusForbidden, nil)
			responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, url+"/revisions/"+revision+"/archive", nil), http.StatusOK, nil)
			data := get(feedback)
			var result struct {
				Evaluation service.EvaluationView `json:"evaluation"`
			}
			if err := json.Unmarshal([]byte(data), &result); err != nil {
				t.Fatal(err)
			}
			report := result.Evaluation.Report
			if report == nil || report.SelfCheck == nil || report.SelfCheck.ReferenceStatus != tc.status || report.SelfCheck.StatementMD != "Why?" || strings.Contains(data, `"reference_answer_md"`) != (tc.status == "visible") || strings.Contains(data, "Visible solution") != (tc.status == "visible") {
				t.Fatalf("wrong archived report: %s", data)
			}
		})
	}
}
