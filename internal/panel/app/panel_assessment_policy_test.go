package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

func assessmentAnswer(answer string) map[string]any {
	return map[string]any{"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"selected_option_id": answer}}}
}

func startAssessment(t *testing.T, c *testkit.CookieClient, path string) time.Time {
	t.Helper()
	resp := c.DoJSON(t, http.MethodPost, path+"/attempts", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("start: %d %s", resp.StatusCode, decodeErrCode(t, resp))
	}
	var out struct {
		Attempt store.AssessmentAttempt `json:"attempt"`
	}
	decodeBody(t, resp, &out)
	return out.Attempt.EffectiveDeadline
}

func submitAssessment(t *testing.T, c *testkit.CookieClient, path, answer string) service.CreateSubmissionResult {
	t.Helper()
	resp := c.DoJSON(t, http.MethodPost, path+"/submissions", assessmentAnswer(answer))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("submit: %d %s", resp.StatusCode, decodeErrCode(t, resp))
	}
	var result service.CreateSubmissionResult
	decodeBody(t, resp, &result)
	return result
}

func awaitAssessmentEvaluation(t *testing.T, c *testkit.CookieClient, id string) service.EvaluationView {
	t.Helper()
	for until := time.Now().Add(4 * time.Second); time.Now().Before(until); {
		resp := c.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+id, nil)
		ev := getAssessmentEvaluation(t, resp)
		if ev.Status == "Completed" || ev.Status == "Failed" {
			return ev
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("evaluation did not finish")
	return service.EvaluationView{}
}

func getAssessmentEvaluation(t *testing.T, resp *http.Response) service.EvaluationView {
	t.Helper()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get evaluation: %d %s", resp.StatusCode, decodeErrCode(t, resp))
	}
	var out struct {
		Evaluation service.EvaluationView `json:"evaluation"`
	}
	decodeBody(t, resp, &out)
	return out.Evaluation
}

func getAssessmentSubmission(t *testing.T, c *testkit.CookieClient, id string) service.SubmissionView {
	t.Helper()
	resp := c.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+id, nil)
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("get submission: %d %s", resp.StatusCode, decodeErrCode(t, resp))
	}
	var out struct {
		Submission service.SubmissionView `json:"submission"`
	}
	decodeBody(t, resp, &out)
	return out.Submission
}

func TestAssessment_ProgressIsLatestOwnAttemptWithoutFeedback(t *testing.T) {
	e := newAssessEnv(t, true)
	problem, revision := e.publishObjective(t, e.inst1, "private", validObjectiveDraftConfig("4"))
	group, _ := createAndPublishProblemGroup(t, e.inst1, "Pair", "", "private", []map[string]any{
		{"member_id": "one", "points": 10, "source_problem_id": problem, "pinned_source_revision_id": revision},
		{"member_id": "two", "points": 10, "source_problem_id": problem, "pinned_source_revision_id": revision},
	})
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "none"})
	pair := e.mountItem(t, e.inst1, aid, group, 20, nil)
	item := e.mountItem(t, e.inst1, aid, problem, 10, nil)
	path := "/api/v1/assessments/" + aid
	startAssessment(t, e.stuA, path)
	startAssessment(t, e.stuB, path)
	first := submitAssessment(t, e.stuA, path+"/items/"+item, "4")
	submitAssessment(t, e.stuA, path+"/items/"+item, "")
	submitAssessment(t, e.stuB, path+"/items/"+item, "4")
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path+"/items/"+pair+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "1", "content": map[string]any{
			"two": map[string]any{"selected_option_id": "wrong"},
		}},
	}), http.StatusCreated, nil)
	var got map[string]any
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, path+"/progress?user_id="+e.ids["stub"], nil), http.StatusOK, &got)
	want := map[string]any{
		"attempt_id": first.Submission.AssessmentAttemptID.String(),
		"answered":   map[string]any{item: float64(0), pair: float64(1)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("unexpected owner progress or leaked fields: %v; want %v", got, want)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, path+"/progress", nil), http.StatusForbidden, nil)
}

func TestAssessment_PoliciesAndGradebookRebuild(t *testing.T) {
	e := newAssessEnv(t, true)
	problem, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	end := e.h.Clock.Now().Add(6 * time.Minute)
	aid := e.createAssessment(t, e.inst1, map[string]any{
		"ends_at": end, "duration_seconds": 60, "max_submissions": 2, "cooldown_seconds": 30,
		"late_policy": "accept_with_penalty", "late_deadline": end.Add(time.Minute),
		"late_penalty_config": map[string]any{"kind": "step", "ratio": 0.25, "step_seconds": 30},
	})
	path := "/api/v1/assessments/" + aid
	items := map[string]string{}
	for _, mode := range []string{"best_score", "latest_submission"} {
		items[mode] = e.mountItem(t, e.inst1, aid, problem, 40, map[string]any{"policy_overrides": map[string]any{"scoring_aggregation": mode}})
	}
	reject := e.mountItem(t, e.inst1, aid, problem, 10, map[string]any{"policy_overrides": map[string]any{"late_policy": "reject"}})
	noPenalty := e.mountItem(t, e.inst1, aid, problem, 20, map[string]any{"policy_overrides": map[string]any{"late_policy": "accept_no_penalty", "max_submissions": 1}})
	fixed := e.mountItem(t, e.inst1, aid, problem, 20, map[string]any{"policy_overrides": map[string]any{
		"late_penalty_config": map[string]any{"kind": "fixed", "ratio": 0.25},
	}})
	itemPath := func(id string) string { return path + "/items/" + id }
	if got := assessmentStatus(t, e.stuA, http.MethodPost, itemPath(items["best_score"])+"/submissions", assessmentAnswer("4")); got != http.StatusForbidden {
		t.Fatalf("submission without attempt: %d", got)
	}
	if got, want := startAssessment(t, e.stuA, path), e.h.Clock.Now().Add(time.Minute); !got.Equal(want) {
		t.Fatalf("personal deadline=%s want %s", got, want)
	}
	first := map[string]service.CreateSubmissionResult{}
	for mode, id := range items {
		first[mode] = submitAssessment(t, e.stuA, itemPath(id), "4")
		if ev := awaitAssessmentEvaluation(t, e.inst1, first[mode].Evaluation.ID.String()); ev.Verdict == nil || *ev.Verdict != "Accepted" {
			t.Fatalf("expected Accepted: %+v", ev)
		}
	}
	if got := assessmentStatus(t, e.stuA, http.MethodPost, itemPath(items["latest_submission"])+"/submissions", assessmentAnswer("4")); got != http.StatusConflict {
		t.Fatalf("cooldown status=%d", got)
	}
	e.h.Clock.Advance(91 * time.Second)
	last := map[string]service.CreateSubmissionResult{}
	for mode, id := range items {
		last[mode] = submitAssessment(t, e.stuA, itemPath(id), "4")
		if !last[mode].Submission.IsLate || last[mode].Submission.LatePenaltyRatio != 0.5 {
			t.Fatalf("31 seconds late should charge two steps: %+v", last[mode].Submission)
		}
		awaitAssessmentEvaluation(t, e.inst1, last[mode].Evaluation.ID.String())
		sub := getAssessmentSubmission(t, e.inst1, last[mode].Submission.ID.String())
		if sub.EffectivePoints == nil || *sub.EffectivePoints != 20 {
			t.Fatalf("penalized submission expected 20 points: %+v", sub)
		}
		if got := assessmentStatus(t, e.stuA, http.MethodPost, itemPath(id)+"/submissions", assessmentAnswer("4")); got != http.StatusConflict {
			t.Fatalf("quota status=%d", got)
		}
	}
	if got := assessmentStatus(t, e.stuA, http.MethodPost, itemPath(reject)+"/submissions", assessmentAnswer("4")); got != http.StatusConflict {
		t.Fatalf("reject late status=%d", got)
	}
	accepted := submitAssessment(t, e.stuA, itemPath(noPenalty), "4")
	if !accepted.Submission.IsLate || accepted.Submission.LatePenaltyRatio != 0 {
		t.Fatalf("expected late without penalty: %+v", accepted.Submission)
	}
	awaitAssessmentEvaluation(t, e.inst1, accepted.Evaluation.ID.String())
	wrong := submitAssessment(t, e.stuA, itemPath(fixed), "wrong")
	if wrong.Submission.LatePenaltyRatio != 0.25 {
		t.Fatalf("expected fixed penalty regardless of lateness: %+v", wrong.Submission)
	}
	awaitAssessmentEvaluation(t, e.inst1, wrong.Evaluation.ID.String())
	e.h.Clock.Advance(end.Sub(e.h.Clock.Now()) - 30*time.Second)
	if got := startAssessment(t, e.stuB, path); !got.Equal(end) {
		t.Fatalf("assessment end must cap attempt: %s != %s", got, end)
	}
	e.h.Clock.Advance(91 * time.Second)
	if got := assessmentStatus(t, e.stuB, http.MethodPost, itemPath(noPenalty)+"/submissions", assessmentAnswer("4")); got != http.StatusConflict {
		t.Fatalf("past late deadline status=%d", got)
	}

	gradebook := path + "/gradebook"
	if got := assessmentStatus(t, e.stuA, http.MethodGet, gradebook, nil); got != http.StatusForbidden {
		t.Fatalf("participant gradebook: %d", got)
	}
	scores := func() []store.AssessmentItemScore {
		t.Helper()
		var out struct {
			Scores []store.AssessmentItemScore `json:"scores"`
		}
		resp := e.inst1.DoJSON(t, http.MethodGet, gradebook, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("gradebook: %d", resp.StatusCode)
		}
		decodeBody(t, resp, &out)
		return out.Scores
	}
	before := scores()
	if len(before) != 4 {
		t.Fatalf("wanted 4 scored items: %+v", before)
	}
	for _, score := range before {
		var want service.CreateSubmissionResult
		var points float64
		count := 2
		switch score.AssessmentItemID.String() {
		case items["best_score"]:
			want, points = first["best_score"], 40
		case items["latest_submission"]:
			want, points = last["latest_submission"], 20
		case noPenalty:
			want, points, count = accepted, 20, 1
		case fixed:
			want, points, count = wrong, 0, 1
		default:
			t.Fatalf("unexpected item: %+v", score)
		}
		if score.SubmissionID == nil || *score.SubmissionID != want.Submission.ID || score.Points == nil || *score.Points != points || score.SubmissionCount != count {
			t.Fatalf("unexpected score: %+v", score)
		}
	}
	// Destroy only the derived projection to exercise the public repair operation.
	if _, err := e.h.DB.Pool.Exec(context.Background(), `DELETE FROM assessment_item_scores WHERE assessment_id=$1`, aid); err != nil {
		t.Fatal(err)
	}
	if got := assessmentStatus(t, e.inst1, http.MethodPost, gradebook+"/rebuild", nil); got != http.StatusNoContent {
		t.Fatalf("rebuild: %d", got)
	}
	if after := scores(); !reflect.DeepEqual(before, after) {
		b, _ := json.Marshal(before)
		a, _ := json.Marshal(after)
		t.Fatalf("rebuild drift\nbefore=%s\nafter=%s", b, a)
	}
}
