package app_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	v1 "simulsys/gen/proto/simulsys/v1"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/plugins/subjective"
	"simulsys/internal/testkit"
)

const subjectiveConfig = `{"answer_mode":"mixed","min_words":2,"max_words":3,"max_attachments":1,"manual_grading":{"mode":"analytic","rubric":[{"id":"a","label":"Accuracy","max_points":4},{"id":"b","label":"Reasoning","max_points":6}],"reference_answer_md":"staff answer","grading_notes_md":"staff guidance"}}`

func registerSubjective(t *testing.T, e *assessEnv) {
	t.Helper()
	manifest, err := subjective.New().GetManifest(context.Background(), &v1.GetManifestRequest{})
	if err != nil {
		t.Fatal(err)
	}
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]json.RawMessage{
		"manifest": manifest.GetManifestJson(),
	}), http.StatusCreated, nil)
}

func subjectiveAnswer(text string, attachments ...map[string]any) map[string]any {
	return map[string]any{"answer_payload": map[string]any{"schema_version": "1.0", "content": map[string]any{"text": text}, "attachments": attachments}}
}

func createSubjectiveProblem(t *testing.T, e *assessEnv, config string) string {
	t.Helper()
	var out struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Explain your reasoning", "statement_md": "Why?", "visibility": "public", "plugin_id": "builtin.subjective", "plugin_version": "1.0.0", "draft_config": json.RawMessage(config),
	}), http.StatusCreated, &out)
	return out.Problem.ID
}

func responseJSON(t *testing.T, resp *http.Response, status int, out any) {
	t.Helper()
	if resp.StatusCode != status {
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("%s %s: got %d, want %d: %s", resp.Request.Method, resp.Request.URL.Path, resp.StatusCode, status, b)
	}
	decodeBody(t, resp, out)
}

func submitSubjective(t *testing.T, user *testkit.CookieClient, path, text string, attachments ...map[string]any) service.CreateSubmissionResult {
	t.Helper()
	var result service.CreateSubmissionResult
	responseJSON(t, user.DoJSON(t, http.MethodPost, path+"/submissions", subjectiveAnswer(text, attachments...)), http.StatusCreated, &result)
	return result
}

func waitForEvaluationStatus(t *testing.T, user *testkit.CookieClient, result service.CreateSubmissionResult, want string) service.EvaluationView {
	t.Helper()
	path := "/api/v1/evaluations/" + result.Evaluation.ID.String()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); {
		view := getAssessmentEvaluation(t, user.DoJSON(t, http.MethodGet, path, nil))
		switch view.Status {
		case "Pending", "Running":
			time.Sleep(10 * time.Millisecond)
		default:
			if view.Status != want {
				t.Fatalf("Evaluation %s: got %s want %s", view.ID, view.Status, want)
			}
			return view
		}
	}
	t.Fatalf("Evaluation %s did not reach %s without advancing the heartbeat clock", result.Evaluation.ID, want)
	return service.EvaluationView{}
}

func uploadSubjectiveAttachment(t *testing.T, e *assessEnv, user *testkit.CookieClient, path, text string) map[string]any {
	t.Helper()
	var result struct {
		SHA  string `json:"sha256"`
		Size int64  `json:"size_bytes"`
		Ref  string `json:"reference_id"`
	}
	responseJSON(t, doRawDataReq(t, http.MethodPost, e.h.BaseURL()+path+"?name=notes.txt", []byte(text), map[string]string{"Content-Type": "text/plain", httpapi.CSRFHeaderName: user.CSRFToken}, []*http.Cookie{user.SessionCookie, user.CSRFCookie}), http.StatusCreated, &result)
	return map[string]any{"name": "notes.txt", "sha256": result.SHA, "size_bytes": result.Size, "kind": "blob", "reference_id": result.Ref}
}

func TestSubjectiveReview_StaffingAndFrozenWeight(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.EnabledPlugins = []string{"builtin.subjective", "builtin.objective"}
	})
	problem := createSubjectiveProblem(t, e, subjectiveConfig)
	revision := e.publish(t, e.inst2, problem)
	objective, autoRev, _ := createAndPublishAtomicProblem(t, e.inst2, "Choice", "public", "builtin.objective", map[string]any{
		"kind": "true_false", "points": 10, "answer_key": true,
	})
	group, _ := createAndPublishProblemGroup(t, e.inst2, "Practice test", "Solve both", "public", []map[string]any{
		{"member_id": "manual", "points": 60, "source_problem_id": problem, "pinned_source_revision_id": revision},
		{"member_id": "auto", "points": 40, "source_problem_id": objective, "pinned_source_revision_id": autoRev},
	})
	id := e.createAssessment(t, e.inst1, nil)
	path := "/api/v1/assessments/" + id
	e.mountItem(t, e.inst1, id, problem, 5, nil)
	responseJSON(t, e.admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/users/"+e.ids["inst1"], map[string]any{"is_active": false}), http.StatusOK, nil)
	// An administrator can manage this assessment, but no active member is responsible for review.
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, path+"/items", map[string]any{"problem_id": group, "max_points": 25}), http.StatusConflict, nil)
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, path+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}), http.StatusCreated, nil)
	e.mountItem(t, e.admin, id, group, 25, nil)
	var detail struct {
		Workload struct {
			Count     int     `json:"count"`
			Points    float64 `json:"points"`
			Reviewers int     `json:"reviewers"`
		} `json:"review_workload"`
	}
	responseJSON(t, e.admin.DoJSON(t, http.MethodGet, path, nil), http.StatusOK, &detail)
	if w := detail.Workload; w.Count != 2 || w.Points != 20 || w.Reviewers != 1 {
		t.Fatalf("want one grader for 5 + 60%% of 25, got %+v", w)
	}
	responseJSON(t, e.admin.DoJSON(t, http.MethodDelete, path+"/members/"+e.ids["stuta"]+"?role=grader", nil), http.StatusConflict, nil)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+problem, map[string]any{"title": "another title"}), http.StatusForbidden, nil)
}

func TestSubjectiveReview_HolisticFrozenScaleAndFeedback(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	const config = `{"answer_mode":"online","max_attachments":-1,"manual_grading":{"mode":"holistic","max_points":5,"reference_answer_md":"frozen example","grading_notes_md":"staff guidance","rubric":[{"id":"inactive","max_points":-1}]}}`
	for _, bad := range []string{"0", "-1", "1.001"} {
		id := createSubjectiveProblem(t, e, strings.Replace(config, `"max_points":5`, `"max_points":`+bad, 1))
		responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/publish", nil), http.StatusBadRequest, nil)
	}
	p := createSubjectiveProblem(t, e, config)
	e.publish(t, e.inst2, p)
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback"})
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 25, nil)
	limited := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 25, map[string]any{"policy_overrides": map[string]any{"during_assessment": "score_and_verdict_only"}})
	startAssessment(t, e.stuA, path)
	read := func(user *testkit.CookieClient, url string) string {
		t.Helper()
		var raw json.RawMessage
		responseJSON(t, user.DoJSON(t, http.MethodGet, url, nil), http.StatusOK, &raw)
		return string(raw)
	}
	noFeedback := func(data string) {
		t.Helper()
		for _, secret := range []string{"max_attachments", "inactive", "manual_grading", "reference_answer_md", "frozen example", "staff guidance", "thoughtful", "internal memo"} {
			if strings.Contains(data, secret) {
				t.Fatalf("unexpected feedback %q: %s", secret, data)
			}
		}
	}
	noFeedback(read(e.stuA, item+"/revision"))
	noFeedback(read(e.stuA, "/api/v1/problems/"+p+"?view=solve"))
	noFeedback(read(e.inst1, item+"/revision?view=solve"))
	first := submitSubjective(t, e.stuA, item, "The first proof")
	second := submitSubjective(t, e.stuA, limited, "Another proof")
	waitForEvaluationStatus(t, e.inst1, first, "AwaitingReview")
	waitForEvaluationStatus(t, e.inst1, second, "AwaitingReview")
	url := "/api/v1/evaluations/" + first.Evaluation.ID.String()
	noFeedback(read(e.stuA, url))
	if sub := getAssessmentSubmission(t, e.stuA, first.Submission.ID.String()); sub.EffectivePoints != nil || sub.EffectiveNormalizedScore != nil {
		t.Fatalf("pending is not a zero: %+v", sub)
	}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+p, map[string]any{"draft_config": json.RawMessage(`{"answer_mode":"online","manual_grading":{"mode":"holistic","max_points":10}}`)}), http.StatusOK, nil)
	e.publish(t, e.inst2, p)
	staff := read(e.inst1, item+"/revision")
	if !strings.Contains(staff, "frozen example") || !strings.Contains(staff, "staff guidance") {
		t.Fatalf("missing frozen guidance: %s", staff)
	}
	for _, body := range []string{`{}`, `{"score":-1}`, `{"score":5.01}`, `{"score":2.001}`, `{"normalized_score":0.5}`, `{"score":4,"normalized_score":1}`} {
		var input map[string]any
		if err := json.Unmarshal([]byte(body), &input); err != nil {
			t.Fatal(err)
		}
		input["kind"] = "initial_review"
		responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, url+"/reviews", input), http.StatusBadRequest, nil)
	}
	review := map[string]any{"kind": "initial_review", "score": 4, "comment": "thoughtful", "internal_note": "internal memo"}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, url+"/reviews", review), http.StatusForbidden, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, url+"/reviews", review), http.StatusCreated, nil)
	if sub := getAssessmentSubmission(t, e.stuA, first.Submission.ID.String()); sub.EffectivePoints == nil || *sub.EffectivePoints != 20 {
		t.Fatalf("4/5 of 25: %+v", sub)
	}
	data := read(e.stuA, url)
	if !strings.Contains(data, "frozen example") || !strings.Contains(data, "thoughtful") || strings.Contains(data, "staff guidance") || strings.Contains(data, "internal memo") {
		t.Fatalf("incorrect feedback: %s", data)
	}
	noFeedback(read(e.stuA, item+"/revision"))
	limitedURL := "/api/v1/evaluations/" + second.Evaluation.ID.String()
	review["score"] = 0
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, limitedURL+"/reviews", review), http.StatusCreated, nil)
	noFeedback(read(e.stuA, limitedURL))
	if sub := getAssessmentSubmission(t, e.stuA, second.Submission.ID.String()); sub.EffectivePoints == nil || *sub.EffectivePoints != 0 {
		t.Fatalf("explicit zero missing: %+v", sub)
	}
}

func TestSubjectiveReview_RealNodePreflightAndInitialReview(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.EnabledPlugins = []string{"builtin.subjective", "builtin.objective"}
		cfg.PoolCapacity.LightweightSlots = 1
	})
	invalid := createSubjectiveProblem(t, e, strings.Replace(subjectiveConfig, `"min_words":2`, `"min_words":4`, 1))
	badPublish := e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+invalid+"/publish", nil)
	if code := decodeErrCode(t, badPublish); badPublish.StatusCode != http.StatusBadRequest || code != httpapi.CodeProblemConfigInvalid {
		t.Fatalf("Judge Node accepted invalid subjective problem bounds: %d %s", badPublish.StatusCode, code)
	}
	p := createSubjectiveProblem(t, e, subjectiveConfig)
	rev := e.publish(t, e.inst2, p)
	end := e.h.Clock.Now().Add(time.Minute)
	aid := e.createAssessment(t, e.inst1, map[string]any{
		"ends_at": end, "late_policy": "accept_with_penalty", "late_deadline": end.Add(time.Minute),
		"late_penalty_config": map[string]any{"kind": "fixed", "ratio": 0.25},
		"after_assessment":    "full_feedback", "during_assessment": "score_and_verdict_only",
	})
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 40, nil)
	scoreOnly := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 10, map[string]any{"policy_overrides": map[string]any{"after_assessment": "score_and_verdict_only"}})
	caseSummary := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 10, map[string]any{"policy_overrides": map[string]any{"after_assessment": "case_summary"}})
	if got := assessmentStatus(t, e.inst1, http.MethodPost, path+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}); got != http.StatusCreated {
		t.Fatalf("grant grader: %d", got)
	}
	for _, view := range []struct {
		client *testkit.CookieClient
		staff  bool
	}{{e.stuA, false}, {e.stuTA, true}} {
		var revision json.RawMessage
		responseJSON(t, view.client.DoJSON(t, http.MethodGet, item+"/revision", nil), http.StatusOK, &revision)
		data := string(revision)
		if strings.Contains(data, "reference_answer_md") != view.staff || strings.Contains(data, "grading_notes_md") != view.staff || strings.Contains(data, "Accuracy") != view.staff {
			t.Fatalf("student/staff config projection (staff=%t): %s", view.staff, data)
		}
	}
	startAssessment(t, e.stuA, path)

	asset := uploadSubjectiveAttachment(t, e, e.stuA, strings.Replace(item, "/api/v1/", "/data/v1/", 1)+"/uploads/attachments", "student A attachment")
	other := uploadSubjectiveAttachment(t, e, e.stuB, "/data/v1/uploads/attachments", "other student's attachment")
	if got := assessmentStatus(t, e.stuA, http.MethodPost, item+"/submissions", subjectiveAnswer("two words", other)); got != http.StatusBadRequest {
		t.Fatalf("foreign attachment: %d", got)
	}
	badSize := map[string]any{"name": asset["name"], "sha256": asset["sha256"], "size_bytes": 1}
	if got := assessmentStatus(t, e.stuA, http.MethodPost, item+"/submissions", subjectiveAnswer("two words", badSize)); got != http.StatusBadRequest {
		t.Fatalf("wrong attachment size: %d", got)
	}
	responseJSON(t, doRawDataReq(t, http.MethodPost, e.h.BaseURL()+"/data/v1/uploads/attachments", []byte("a"), map[string]string{httpapi.CSRFHeaderName: e.stuA.CSRFToken, "X-Content-Length": "52428801"}, []*http.Cookie{e.stuA.SessionCookie, e.stuA.CSRFCookie}), http.StatusRequestEntityTooLarge, nil)
	e.h.Clock.Advance(time.Minute + time.Second)
	valid := submitSubjective(t, e.stuA, item, "two words", asset)
	waiting := waitForEvaluationStatus(t, e.inst1, valid, "AwaitingReview")
	if waiting.Verdict != nil || waiting.AutoNormalizedScore != nil || waiting.Report == nil || len(waiting.Report.ScoreItems) != 2 || waiting.Report.ScoreItems[0].Score != nil || waiting.Report.ScoreItems[0].MaxScore != 4 {
		t.Fatalf("awaiting review did not preserve ungraded preflight: %+v report=%+v", waiting, waiting.Report)
	}
	artifactPath := "/data/v1/submissions/" + valid.Submission.ID.String() + "/artifacts/" + asset["sha256"].(string)
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, artifactPath, nil), http.StatusOK, nil)
	responseJSON(t, e.stuB.DoJSON(t, http.MethodGet, artifactPath, nil), http.StatusForbidden, nil)
	// The only lightweight slot must immediately run these checks while the first submission still awaits review.
	failed := waitForEvaluationStatus(t, e.inst1, submitSubjective(t, e.stuA, item, "short"), "AwaitingReview")
	if failed.Report == nil || failed.Verdict != nil || failed.EffectiveNormalizedScore != nil {
		t.Fatalf("failed preflight: %+v", failed)
	}
	found := false
	for _, stage := range failed.Report.Stages {
		for _, c := range stage.CaseRuns {
			if c.CaseID == "word_count" && c.Verdict == "WrongAnswer" && c.Note != "" {
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("preflight missing word count failure: %+v", failed.Report)
	}
	subID := valid.Submission.ID.String()
	reviewPath := "/api/v1/evaluations/" + valid.Evaluation.ID.String() + "/reviews"
	initial := json.RawMessage(`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"b","score":2,"max_score":6},{"score_item_id":"a","score":3,"max_score":4,"comment":"clear reasoning"}],"internal_note":"never reveal this note"}`)
	// Publishing a changed Rubric must not affect review of an existing Submission.
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+p, map[string]any{"draft_config": json.RawMessage(strings.Replace(subjectiveConfig, `"max_points":4`, `"max_points":5`, 1))}), http.StatusOK, nil)
	e.publish(t, e.inst2, p)
	if valid.Submission.ProblemRevisionID.String() != rev {
		t.Fatalf("submission revision = %s want %s", valid.Submission.ProblemRevisionID, rev)
	}
	for _, invalid := range []string{
		`{"kind":"initial_review"}`,
		`{"kind":"initial_review","normalized_score":1.01}`,
		`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[]}`,
		`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"a","score":3,"max_score":4}]}`,
		`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"a","score":3,"max_score":4},{"score_item_id":"a","score":2,"max_score":4}]}`,
		`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"a","score":3,"max_score":4},{"score_item_id":"foreign","score":2,"max_score":6}]}`,
		`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"a","score":3,"max_score":5},{"score_item_id":"b","score":2,"max_score":6}]}`,
		`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"a","score":5,"max_score":4},{"score_item_id":"b","score":0,"max_score":6}]}`,
		`{"kind":"initial_review","normalized_score":0.5,"score_item_scores":[{"score_item_id":"a","score":-1,"max_score":4},{"score_item_id":"b","score":6,"max_score":6}]}`,
		`{"kind":"initial_review","normalized_score":0.55,"score_item_scores":[{"score_item_id":"a","score":3,"max_score":4},{"score_item_id":"b","score":2,"max_score":6}]}`,
	} {
		responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewPath, json.RawMessage(invalid)), http.StatusBadRequest, nil)
	}
	for _, user := range []*testkit.CookieClient{e.stuA, e.inst2} {
		responseJSON(t, user.DoJSON(t, http.MethodPost, reviewPath, initial), http.StatusForbidden, nil)
	}
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewPath, json.RawMessage(`{"kind":"initial_review","normalized_score":0.5,"waive_late_penalty":true}`)), http.StatusForbidden, nil)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewPath, json.RawMessage(`{"kind":"score_override","normalized_score":0.5}`)), http.StatusConflict, nil)
	var created struct {
		Review struct {
			ID  string `json:"id"`
			Seq int    `json:"review_seq"`
		} `json:"review"`
	}
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewPath, initial), http.StatusCreated, &created)
	if created.Review.ID == "" || created.Review.Seq != 1 {
		t.Fatalf("first Review Record: %+v", created)
	}
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewPath, initial), http.StatusConflict, nil)
	read := func(user *testkit.CookieClient, evalID string) service.EvaluationView {
		return getAssessmentEvaluation(t, user.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil))
	}
	assertReport := func(view service.EvaluationView, normalized float64) {
		t.Helper()
		r := view.Report
		if view.Status != "Completed" || view.Verdict == nil || *view.Verdict != "Graded" || view.EffectiveNormalizedScore == nil || *view.EffectiveNormalizedScore != normalized || view.AutoNormalizedScore != nil || r == nil || r.Verdict == nil || *r.Verdict != "Graded" || r.NormalizedScore == nil || *r.NormalizedScore != normalized || len(r.ScoreItems) != 2 || r.ScoreItems[0].ID != "a" || r.ScoreItems[0].Score == nil || *r.ScoreItems[0].Score != 3 || r.ScoreItems[0].MaxScore != 4 || r.ScoreItems[0].Comment != "clear reasoning" || !reflect.DeepEqual(waiting.Report.Stages, r.Stages) {
			t.Fatalf("effective report lost immutable preflight or frozen scores: %+v report=%+v", view, r)
		}
	}
	assertPoints := func(normalized, points float64, waived bool) {
		t.Helper()
		sub := getAssessmentSubmission(t, e.stuA, subID)
		if sub.EffectiveStatus != "Completed" || sub.EffectiveVerdict == nil || *sub.EffectiveVerdict != "Graded" || !sub.HasReviewRecord || sub.LateWaived != waived || sub.EffectivePoints == nil || *sub.EffectivePoints != points {
			t.Fatalf("submission projection: %+v", sub)
		}
		var before, after struct {
			Scores []store.AssessmentItemScore `json:"scores"`
		}
		responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, path+"/gradebook", nil), http.StatusOK, &before)
		if len(before.Scores) != 1 || before.Scores[0].SubmissionID == nil || *before.Scores[0].SubmissionID != valid.Submission.ID || before.Scores[0].Points == nil || *before.Scores[0].Points != points || before.Scores[0].NormalizedScore == nil || *before.Scores[0].NormalizedScore != normalized || before.Scores[0].Verdict == nil || *before.Scores[0].Verdict != "Graded" {
			t.Fatalf("gradebook projection: %+v", before)
		}
		responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/gradebook/rebuild", nil), http.StatusNoContent, nil)
		responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, path+"/gradebook", nil), http.StatusOK, &after)
		if !reflect.DeepEqual(before, after) {
			t.Fatalf("rebuild changed gradebook: before=%+v after=%+v", before, after)
		}
	}
	assertReport(read(e.stuA, valid.Evaluation.ID.String()), 0.5)
	assertPoints(0.5, 10, false)
	override := json.RawMessage(`{"kind":"score_override","normalized_score":0.75,"waive_late_penalty":true}`)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewPath, override), http.StatusForbidden, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, reviewPath, override), http.StatusCreated, &created)
	effective := read(e.stuA, valid.Evaluation.ID.String())
	assertReport(effective, 0.75)
	if effective.Report.ScoreOverriddenBy == nil || *effective.Report.ScoreOverriddenBy != created.Review.ID {
		t.Fatalf("scalar override lacks provenance: %+v", effective.Report)
	}
	assertPoints(0.75, 30, true)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewPath, json.RawMessage(`{"kind":"score_override","normalized_score":0.5}`)), http.StatusCreated, nil)
	assertPoints(0.5, 20, true) // a later review without a waiver cannot erase the prior waiver on the active Evaluation

	for _, url := range []string{"/api/v1/evaluations/" + valid.Evaluation.ID.String(), "/api/v1/submissions/" + subID, "/api/v1/submissions/" + subID + "/evaluations"} {
		var student json.RawMessage
		responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, url, nil), http.StatusOK, &student)
		if strings.Contains(string(student), "internal_note") || strings.Contains(string(student), "never reveal this note") {
			t.Fatalf("student received private note via %s: %s", url, student)
		}
	}
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, reviewPath, nil), http.StatusForbidden, nil)
	var history json.RawMessage
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, reviewPath, nil), http.StatusOK, &history)
	if !strings.Contains(string(history), "never reveal this note") {
		t.Fatalf("staff could not read private note: %s", history)
	}
	if actions := e.auditActions(t, "review_record.created"); len(actions) != 3 || strings.Contains(string(actions[0].Metadata), "never reveal this note") {
		t.Fatalf("review audit missing or exposed private data: %+v", actions)
	}

	// Visibility operates on effective rather than automatic results.
	limited := submitSubjective(t, e.stuA, scoreOnly, "two words")
	waitForEvaluationStatus(t, e.inst1, limited, "AwaitingReview")
	limitedPath := "/api/v1/evaluations/" + limited.Evaluation.ID.String() + "/reviews"
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, limitedPath, initial), http.StatusCreated, nil)
	limitedView := read(e.stuA, limited.Evaluation.ID.String())
	if limitedView.Report == nil || limitedView.Report.Verdict == nil || *limitedView.Report.Verdict != "Graded" || limitedView.Report.NormalizedScore == nil || *limitedView.Report.NormalizedScore != 0.5 || len(limitedView.Report.ScoreItems) != 0 || len(limitedView.Report.Stages) != 0 {
		t.Fatalf("score-only effective report leaked or omitted feedback: %+v", limitedView.Report)
	}

	condensed := submitSubjective(t, e.stuA, caseSummary, "two words")
	waitForEvaluationStatus(t, e.inst1, condensed, "AwaitingReview")
	condensedPath := "/api/v1/evaluations/" + condensed.Evaluation.ID.String() + "/reviews"
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, condensedPath, initial), http.StatusCreated, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, condensedPath, override), http.StatusCreated, &created)
	report := read(e.stuA, condensed.Evaluation.ID.String()).Report
	if report == nil || report.ScoreOverriddenBy == nil || *report.ScoreOverriddenBy != created.Review.ID ||
		len(report.ScoreItems) != 2 || report.ScoreItems[0].Score == nil || *report.ScoreItems[0].Score != 3 || report.ScoreItems[0].Comment != "" {
		t.Fatalf("case-summary rubric lost historical scores or their override attribution: %+v", report)
	}
}
