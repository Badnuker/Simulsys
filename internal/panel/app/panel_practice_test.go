package app_test

import (
	"net/http"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/testkit"
)

const practiceURL = "/api/v1/problems?view=solve&practice=1"

func practiceProgress(t *testing.T, actor *testkit.CookieClient, problem string) map[string]any {
	t.Helper()
	page := scheduleJSON(t, actor.DoJSON(t, http.MethodGet, practiceURL, nil), http.StatusOK)
	for _, entry := range page["problems"].([]any) {
		row := entry.(map[string]any)
		if row["id"] == problem {
			return row
		}
	}
	t.Fatalf("missing practice problem %s: %v", problem, page)
	return nil
}

func TestPracticeUnscoredStatusesKeepBest(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "practice-status")
	problem := f.publish(t, f.admin)
	first := createFreePracticeObjectiveSubmission(t, f.admin, problem, "4")
	f.finishRejudge(t, node, first.Evaluation.ID, "")
	check := func(status string) {
		t.Helper()
		row := practiceProgress(t, f.admin, problem)
		if row["status"] != status || row["latest"] != nil || row["maximum"] != nil || row["best"] != float64(100) {
			t.Fatalf("expected %s without a new score: %v", status, row)
		}
	}
	f.heartbeat(t, node, 0, false)
	pending, _ := scheduleSubmit(t, f.admin, problem)
	check("Pending")
	scheduleJSON(t, f.admin.DoJSON(t, http.MethodPost, evalRoute+pending+"/cancel", nil), http.StatusOK)
	check("Canceled")
	f.heartbeat(t, node, 1, false)
	scheduleSubmit(t, f.admin, problem)
	failure := scheduleCompleted(scheduleReceive(t, f.dispatches))
	check("Running")
	failure.Succeeded = false
	failure.Error = &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID}
	scheduleReport(t, node, failure)
	f.expectAck(t, failure.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	check("Failed")
	scheduleSubmit(t, f.admin, problem)
	report := scheduleCompleted(scheduleReceive(t, f.dispatches))
	report.CompletionMode = simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW
	report.GradeReportJson = []byte(`{"verdict":null,"normalized_score":null}`)
	scheduleReport(t, node, report)
	f.expectAck(t, report.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	check("AwaitingReview")
}

func TestPracticeScoredPortionAndSelfCheck(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})
	quiz, rev := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	essay := createSubjectiveProblem(t, e, subjectiveConfig)
	essayRev := e.publish(t, e.inst2, essay)
	written := map[string]any{"member_id": "proof", "points": 60, "source_problem_id": essay, "pinned_source_revision_id": essayRev}
	choice := map[string]any{"member_id": "choice", "points": 40, "source_problem_id": quiz, "pinned_source_revision_id": rev}
	mixed, _ := createAndPublishProblemGroup(t, e.inst2, "Exam practice", "Read.", "public", []map[string]any{written, choice})
	pure, _ := createAndPublishProblemGroup(t, e.inst2, "Writing practice", "Read.", "public", []map[string]any{written})
	submit := func(id, option string) map[string]any {
		t.Helper()
		content := map[string]any{"proof": map[string]any{"text": "My proof"}}
		if option != "" {
			content["choice"] = map[string]any{"selected_option_id": option}
		}
		var result service.CreateSubmissionResult
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/submissions", map[string]any{
			"answer_payload": map[string]any{"schema_version": "1", "content": content},
		}), http.StatusCreated, &result)
		waitForEvaluationStatus(t, e.stuA, result, "Completed")
		return practiceProgress(t, e.stuA, id)
	}
	group := practiceProgress(t, e.stuA, mixed)
	if summary, ok := group["group_summary"].(map[string]any); !ok || summary["member_count"] != float64(2) || len(summary["plugin_breakdown"].([]any)) != 2 {
		t.Fatalf("missing frozen member types: %v", group)
	}
	if row := submit(mixed, "4"); row["status"] != "Mixed" || row["latest"] != float64(40) || row["maximum"] != float64(40) || row["self_check_points"] != float64(60) {
		t.Fatalf("expected 40 scored points and a 60-point self-check range: %v", row)
	}
	if row := submit(mixed, "99"); row["latest"] != float64(0) || row["maximum"] != float64(40) || row["best"] != float64(40) || row["best_maximum"] != float64(40) {
		t.Fatalf("zero must count toward the scored portion without replacing the best: %v", row)
	}
	if row := submit(pure, ""); row["status"] != "SelfCheck" || row["latest"] != nil || row["maximum"] != nil || row["best"] != nil {
		t.Fatalf("self-check is not scored: %v", row)
	}
	for _, id := range []string{quiz, essay} {
		if row := practiceProgress(t, e.stuA, id); row["status"] != "Unsubmitted" {
			t.Fatalf("member was counted as independent practice: %v", row)
		}
	}
	answer := submitSubjective(t, e.stuA, "/api/v1/problems/"+essay, "My own proof")
	waitForEvaluationStatus(t, e.stuA, answer, "Completed")
	if row := practiceProgress(t, e.stuA, essay); row["status"] != "SelfCheck" || row["latest"] != nil || row["best"] != nil {
		t.Fatalf("individual self-check is not scored: %v", row)
	}
}
func TestPracticeVisibilityFiltersAndPagination(t *testing.T) {
	e := newAssessEnv(t, true)
	problem, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	other := createFreePracticeObjectiveSubmission(t, e.stuB, problem, "4")
	waitForEvaluationStatus(t, e.stuB, other, "Completed")
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "none"})
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, problem, 100, nil)
	startAssessment(t, e.stuA, path)
	assessed := submitAssessment(t, e.stuA, item, "4")
	waitForEvaluationStatus(t, e.inst1, assessed, "Completed")
	latest := practiceProgress(t, e.stuA, problem)
	if latest["status"] != "Unsubmitted" || latest["attempts"] != float64(0) || latest["best"] != nil {
		t.Fatalf("foreign or assessment submission leaked: %v", latest)
	}
	mine := createFreePracticeObjectiveSubmission(t, e.stuA, problem, "4")
	waitForEvaluationStatus(t, e.stuA, mine, "Completed")
	e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	e.publishObjective(t, e.inst2, "private", validObjectiveDraftConfig("4"))
	checkPage := func(actor *testkit.CookieClient, query string, total int, want string) {
		t.Helper()
		page := scheduleJSON(t, actor.DoJSON(t, http.MethodGet, practiceURL+"&limit=1"+query, nil), http.StatusOK)
		rows := page["problems"].([]any)
		if page["total"] != float64(total) || (want == "" && len(rows) != 0) || (want != "" && (len(rows) != 1 || rows[0].(map[string]any)["id"] != want)) {
			t.Fatalf("query %s: want total %d and problem %q: %v", query, total, want, page)
		}
	}
	checkPage(e.stuA, "&q=ASSESS&status=Accepted&type=builtin.objective", 1, problem)
	checkPage(e.stuA, "&q="+latest["slug"].(string), 1, problem)
	checkPage(e.stuA, "&q="+problem, 0, "")
	checkPage(e.stuA, "&type=group", 0, "")
	checkPage(e.stuA, "&q=assess&offset=2", 2, "")
	checkPage(e.admin, "&status=Accepted", 0, "")
	checkPage(e.admin, "&offset=2", 2, "")
	e.publish(t, e.inst2, problem)
	checkPage(e.stuA, "&status=Accepted", 0, "")
	checkPage(e.stuA, "&status=Previous", 1, problem)
	if row := practiceProgress(t, e.stuA, problem); row["attempts"] != float64(0) || row["latest"] != nil || row["best"] != nil {
		t.Fatalf("previous revision carried over: %v", row)
	}
}

func TestPracticeLatestBestAndRejudge(t *testing.T) {
	e := newAssessEnv(t, false)
	f := scheduleFixtureFor(e.h, e.admin)
	node := f.node(t, "practice")
	problem := f.publish(t, e.inst2)
	first := createFreePracticeObjectiveSubmission(t, e.stuA, problem, "4")
	f.finishRejudge(t, node, first.Evaluation.ID, "")
	last := createFreePracticeObjectiveSubmission(t, e.stuA, problem, "4")
	f.finishRejudge(t, node, last.Evaluation.ID, `{"verdict":"Partial","normalized_score":0.6}`)
	check := func(best float64) {
		t.Helper()
		row := practiceProgress(t, e.stuA, problem)
		if row["status"] != "Partial" || row["attempts"] != float64(2) || row["latest"] != float64(60) || row["best"] != best || row["maximum"] != float64(100) {
			t.Fatalf("want latest 60 and best %v after two submissions: %v", best, row)
		}
	}
	check(100)
	redo := rejudgeSubmission(t, e.admin, first.Submission.ID, nil)
	check(100)
	f.finishRejudge(t, node, redo.ID, `{"verdict":"WrongAnswer","normalized_score":0}`)
	check(60)
	postReview(t, e.admin, evalRoute+redo.ID.String()+"/reviews", map[string]any{"kind": "score_override", "normalized_score": 0.75})
	check(75)
}
