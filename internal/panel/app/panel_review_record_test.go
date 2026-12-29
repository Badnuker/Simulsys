package app_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"slices"
	"testing"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

func postReview(t *testing.T, actor *testkit.CookieClient, path string, input any) store.ReviewRecord {
	t.Helper()
	var out struct {
		Review store.ReviewRecord `json:"review"`
	}
	responseJSON(t, actor.DoJSON(t, http.MethodPost, path, input), http.StatusCreated, &out)
	return out.Review
}

func TestSubjectiveReview_ConcurrentObjectiveOverrides(t *testing.T) {
	e := newAssessEnv(t, true)
	p, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	var sub service.CreateSubmissionResult
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, "/api/v1/problems/"+p+"/submissions", assessmentAnswer("4")), http.StatusCreated, &sub)
	original := waitForEvaluationStatus(t, e.stuA, sub, "Completed")
	evalPath := "/api/v1/evaluations/" + sub.Evaluation.ID.String()
	path := evalPath + "/reviews"
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, path, json.RawMessage(`{"kind":"initial_review","normalized_score":0.5}`)), http.StatusConflict, nil)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, path, json.RawMessage(`{"kind":"score_override","normalized_score":1,"score_item_scores":[{"score_item_id":"q1","score":1,"max_score":1}]}`)), http.StatusBadRequest, nil)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, path, json.RawMessage(`{"kind":"score_override","normalized_score":0.5,"waive_late_penalty":true}`)), http.StatusForbidden, nil)

	const overrides = 6
	start := make(chan struct{})
	responses := make(chan *http.Response, overrides)
	for i := range overrides {
		go func() {
			var response *http.Response
			defer func() { responses <- response }()
			<-start
			response = e.inst2.DoJSON(t, http.MethodPost, path, map[string]any{"kind": "score_override", "normalized_score": float64(i) / 8})
		}()
	}
	close(start)
	var committed []store.ReviewRecord
	for range overrides {
		if resp := <-responses; resp != nil {
			var out struct {
				Review store.ReviewRecord `json:"review"`
			}
			responseJSON(t, resp, http.StatusCreated, &out)
			committed = append(committed, out.Review)
		}
	}
	if len(committed) != overrides {
		t.Fatalf("committed %d of %d concurrent reviews", len(committed), overrides)
	}
	slices.SortFunc(committed, func(a, b store.ReviewRecord) int { return a.ReviewSeq - b.ReviewSeq })
	for i, rec := range committed {
		if rec.ReviewSeq != i+1 {
			t.Fatalf("review sequence has a duplicate or gap: %+v", committed)
		}
	}
	var history struct {
		Reviews []store.ReviewRecord `json:"reviews"`
	}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodGet, path, nil), http.StatusOK, &history)
	sameRecord := func(a, b store.ReviewRecord) bool {
		a.CreatedAt, b.CreatedAt = a.CreatedAt.UTC(), b.CreatedAt.UTC()
		return reflect.DeepEqual(a, b)
	}
	if !slices.EqualFunc(committed, history.Reviews, sameRecord) {
		t.Fatalf("history lost or changed a concurrent review: committed=%+v history=%+v", committed, history.Reviews)
	}
	latest := committed[len(committed)-1]
	view := getAssessmentEvaluation(t, e.stuA.DoJSON(t, http.MethodGet, evalPath, nil))
	if view.Report == nil || view.Report.ScoreOverriddenBy == nil || *view.Report.ScoreOverriddenBy != latest.ID.String() || view.Report.NormalizedScore == nil || *view.Report.NormalizedScore != latest.NormalizedScore || view.Report.Verdict == nil || *view.Report.Verdict != "Accepted" || view.AutoNormalizedScore == nil || *view.AutoNormalizedScore != 1 || !reflect.DeepEqual(view.Report.ScoreItems, original.Report.ScoreItems) {
		t.Fatalf("effective objective report does not match the last review and the original automatic detail: %+v", view.Report)
	}
	projected := getAssessmentSubmission(t, e.stuA, sub.Submission.ID.String())
	if !projected.HasReviewRecord || projected.EffectiveNormalizedScore == nil || *projected.EffectiveNormalizedScore != latest.NormalizedScore {
		t.Fatalf("wrong reviewed objective projection: %+v", projected)
	}
}

func TestSubjectiveReview_SelfReviewAndAwaitingCancellation(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	p := createSubjectiveProblem(t, e, subjectiveConfig)
	e.publish(t, e.inst2, p)
	aid := e.createAssessment(t, e.inst1, nil)
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 30, nil)
	grant := func(role string) {
		t.Helper()
		responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/members", map[string]any{"user_id": e.ids["stuta"], "role": role}), http.StatusCreated, nil)
	}
	grant("grader")
	startAssessment(t, e.stuTA, path)
	startAssessment(t, e.stuA, path)
	own := submitSubjective(t, e.stuTA, item, "two words")
	waitForEvaluationStatus(t, e.inst1, own, "AwaitingReview")
	reviews := "/api/v1/evaluations/" + own.Evaluation.ID.String() + "/reviews"
	initial := json.RawMessage(`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"a","score":2,"max_score":4},{"score_item_id":"b","score":3,"max_score":6}],"internal_note":"staff only"}`)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviews, initial), http.StatusForbidden, nil)
	other := submitSubjective(t, e.stuA, item, "two words")
	waitForEvaluationStatus(t, e.inst1, other, "AwaitingReview")
	otherEval := "/api/v1/evaluations/" + other.Evaluation.ID.String()
	queue := "/api/v1/submissions?view=review&assessment_id=" + aid + "&status=AwaitingReview&limit=1"
	var page struct {
		Submissions []struct{ ID string } `json:"submissions"`
		Next        *string               `json:"next_cursor"`
	}
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, queue, nil), http.StatusOK, &page)
	if len(page.Submissions) != 1 || page.Submissions[0].ID != other.Submission.ID.String() || page.Next != nil {
		t.Fatalf("only another student's submission should be a review task: %+v", page)
	}
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, queue, nil), http.StatusForbidden, nil)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodGet, queue, nil), http.StatusForbidden, nil)
	for _, bad := range []*testkit.CookieClient{e.stuTA, e.stuA, e.inst2} {
		responseJSON(t, bad.DoJSON(t, http.MethodPost, otherEval+"/cancel", nil), http.StatusForbidden, nil)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, otherEval+"/cancel", nil), http.StatusOK, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, otherEval+"/cancel", nil), http.StatusConflict, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, otherEval+"/reviews", initial), http.StatusConflict, nil)
	waitForEvaluationStatus(t, e.inst1, other, "Canceled")
	canceled := getAssessmentSubmission(t, e.stuA, other.Submission.ID.String())
	if canceled.ActiveEvaluationID == nil || *canceled.ActiveEvaluationID != other.Evaluation.ID || canceled.EffectiveStatus != "Canceled" || canceled.EffectiveNormalizedScore != nil || canceled.HasReviewRecord {
		t.Fatalf("cancel corrupted the active Submission: %+v", canceled)
	}
	if events := e.auditActions(t, "evaluation.canceled"); len(events) != 1 || events[0].TargetID != other.Evaluation.ID.String() {
		t.Fatalf("wrong cancellation audit: %+v", events)
	}

	manager := postReview(t, e.inst1, reviews, initial)
	if manager.SelfReview {
		t.Fatalf("another person's review was tagged self-review: %+v", manager)
	}
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, reviews, nil), http.StatusForbidden, nil)
	grant("manager")
	self := postReview(t, e.stuTA, reviews, json.RawMessage(`{"kind":"score_override","normalized_score":0.6,"score_item_scores":[{"score_item_id":"a","score":4,"max_score":4},{"score_item_id":"b","score":2,"max_score":6}],"waive_late_penalty":true}`))
	if !self.SelfReview || !self.WaiveLatePenalty {
		t.Fatalf("manager self-review not durably marked: %+v", self)
	}
	view := getAssessmentEvaluation(t, e.stuTA.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+own.Evaluation.ID.String(), nil))
	if view.Report == nil || view.Report.ScoreOverriddenBy != nil || view.Report.NormalizedScore == nil || *view.Report.NormalizedScore != 0.6 || len(view.Report.ScoreItems) != 2 || view.Report.ScoreItems[0].Score == nil || *view.Report.ScoreItems[0].Score != 4 {
		t.Fatalf("new complete Rubric did not replace draft: %+v", view.Report)
	}

	practice := submitSubjective(t, e.admin, "/api/v1/problems/"+p, "two words")
	waitForEvaluationStatus(t, e.admin, practice, "Completed")
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+practice.Evaluation.ID.String()+"/reviews", initial), http.StatusConflict, nil)
	if events := e.auditActions(t, "review_record.created"); len(events) != 2 {
		t.Fatalf("expected only committed reviews to be audited: %+v", events)
	} else {
		for _, event := range events {
			var meta struct {
				SelfReview bool `json:"self_review"`
			}
			if err := json.Unmarshal(event.Metadata, &meta); err != nil {
				t.Fatal(err)
			}
			if meta.SelfReview != (event.TargetID == self.ID.String()) {
				t.Fatalf("wrong self-review audit: %+v", event)
			}
		}
	}
}
