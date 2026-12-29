package app_test

import (
	"encoding/json"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

func lateRejudgeAssessment(t *testing.T, e *assessEnv, problem string) (assessmentID, assessmentPath, itemPath string) {
	t.Helper()
	end := e.h.Clock.Now().Add(5 * time.Minute)
	id := e.createAssessment(t, e.inst1, map[string]any{
		"ends_at": end, "duration_seconds": 60, "late_policy": "accept_with_penalty", "late_deadline": end.Add(time.Minute),
		"late_penalty_config": map[string]any{"kind": "fixed", "ratio": 0.25},
	})
	path := "/api/v1/assessments/" + id
	item := e.mountItem(t, e.inst1, id, problem, 40, nil)
	startAssessment(t, e.stuA, path)
	e.h.Clock.Advance(61 * time.Second)
	return id, path, path + "/items/" + item
}

func rejudgeScore(t *testing.T, actor *testkit.CookieClient, path string, sub service.CreateSubmissionResult, points float64, normalized *float64) store.AssessmentItemScore {
	t.Helper()
	var out struct {
		Scores []store.AssessmentItemScore `json:"scores"`
	}
	responseJSON(t, actor.DoJSON(t, http.MethodGet, path+"/gradebook", nil), http.StatusOK, &out)
	if len(out.Scores) != 1 {
		t.Fatalf("gradebook should have the one submitted item: %+v", out.Scores)
	}
	s := out.Scores[0]
	if s.SubmissionID == nil || *s.SubmissionID != sub.Submission.ID || (s.Points == nil) != (normalized == nil) || s.Points != nil && *s.Points != points || s.SubmissionCount != 1 || !reflect.DeepEqual(s.NormalizedScore, normalized) {
		t.Fatalf("gradebook mismatch: %+v, want %v points on %s", s, points, sub.Submission.ID)
	}
	return s
}

func assertActiveRejudge(t *testing.T, actor *testkit.CookieClient, sub service.CreateSubmissionResult, evaluation uuid.UUID, status string, running, waived bool, normalized, points *float64) {
	t.Helper()
	view := getAssessmentSubmission(t, actor, sub.Submission.ID.String())
	if view.ActiveEvaluationID == nil || *view.ActiveEvaluationID != evaluation || view.EffectiveStatus != status || view.RejudgeInProgress != running || view.LateWaived != waived ||
		!reflect.DeepEqual(view.EffectiveNormalizedScore, normalized) || !reflect.DeepEqual(view.EffectivePoints, points) {
		t.Fatalf("active Submission = %+v, want %s / %s / in_progress=%v / waived=%v", view, evaluation, status, running, waived)
	}
}

func (f *scheduleFixture) finishRejudge(t *testing.T, node *testkit.FaultInjectingNode, expected uuid.UUID, gradeJSON string) {
	t.Helper()
	dispatch := scheduleReceive(t, f.dispatches)
	if dispatch.GetEvaluationId() != expected.String() {
		t.Fatalf("dispatch = %s, want %s", dispatch.GetEvaluationId(), expected)
	}
	report := scheduleCompleted(dispatch)
	if gradeJSON != "" {
		report.GradeReportJson = []byte(gradeJSON)
	}
	scheduleReport(t, node, report)
	f.expectAck(t, dispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
}

func TestPanel_RejudgeKeepsNewerScoreOnOutOfOrderFailureAndCancel(t *testing.T) {
	e := newAssessEnv(t, false)
	f := scheduleFixtureFor(e.h, e.admin)
	node := f.node(t, "rejudge-primary")
	problem, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	_, path, item := lateRejudgeAssessment(t, e, problem)
	sub := submitAssessment(t, e.stuA, item, "4")
	f.finishRejudge(t, node, sub.Evaluation.ID, "")
	oldScore, oldPoints := 1.0, 30.0
	rejudgeScore(t, e.inst1, path, sub, oldPoints, &oldScore)

	f.heartbeat(t, node, 0, false)
	a := rejudgeSubmission(t, e.inst1, sub.Submission.ID, nil)
	if got := scheduleEvaluation(t, e.inst1, a.ID.String())["status"]; got != "Pending" {
		t.Fatalf("zero-Credit rejudge = %v, want Pending", got)
	}
	assertActiveRejudge(t, e.stuA, sub, sub.Evaluation.ID, "Completed", true, false, &oldScore, &oldPoints)
	f.heartbeat(t, node, 1, false)
	held := scheduleReceive(t, f.dispatches)
	if held.GetEvaluationId() != a.ID.String() {
		t.Fatalf("first dispatch = %s, want %s", held.GetEvaluationId(), a.ID)
	}
	assertActiveRejudge(t, e.stuA, sub, sub.Evaluation.ID, "Completed", true, false, &oldScore, &oldPoints)

	other := scheduleFixtureFor(e.h, e.admin)
	second := other.node(t, "rejudge-secondary")
	b := rejudgeSubmission(t, e.admin, sub.Submission.ID, nil)
	if b.EvalSeq <= a.EvalSeq {
		t.Fatalf("rejudge sequence did not advance: A=%d B=%d", a.EvalSeq, b.EvalSeq)
	}
	other.finishRejudge(t, second, b.ID, `{"verdict":"Partial","normalized_score":0.75}`)
	second.Close()
	newScore, newPoints := 0.75, 20.0
	assertActiveRejudge(t, e.stuA, sub, b.ID, "Completed", true, false, &newScore, &newPoints)
	rejudgeScore(t, e.inst1, path, sub, newPoints, &newScore)

	// The pending run, the old run and the live report all identify the same
	// effective evaluation; only that run carries the post-penalty points.
	for _, id := range []string{sub.Evaluation.ID.String(), a.ID.String(), b.ID.String()} {
		view := scheduleEvaluation(t, e.stuA, id)
		if view["active_evaluation_id"] != b.ID.String() || view["rejudge_in_progress"] != true {
			t.Fatalf("run %s cannot distinguish the effective rejudge: %+v", id, view)
		}
		if id == b.ID.String() && view["effective_points"] != newPoints || id != b.ID.String() && view["effective_points"] != nil {
			t.Fatalf("run %s has wrong points: %+v", id, view)
		}
	}
	scheduleReport(t, node, scheduleCompleted(held))
	f.expectAck(t, held.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	if got := scheduleEvaluation(t, e.inst1, a.ID.String())["status"]; got != "Completed" {
		t.Fatalf("older out-of-order result did not complete as history: %v", got)
	}
	assertActiveRejudge(t, e.stuA, sub, b.ID, "Completed", false, false, &newScore, &newPoints)

	failed := rejudgeSubmission(t, e.inst1, sub.Submission.ID, nil)
	f.finishRejudge(t, node, failed.ID, `{"verdict":"Accepted","normalized_score":2}`)
	if got := scheduleEvaluation(t, e.inst1, failed.ID.String())["status"]; got != "Failed" {
		t.Fatalf("invalid rejudge result was not failed: %v", got)
	}
	assertActiveRejudge(t, e.stuA, sub, b.ID, "Completed", false, false, &newScore, &newPoints)
	rejudgeScore(t, e.inst1, path, sub, newPoints, &newScore)

	cancel := rejudgeSubmission(t, e.inst1, sub.Submission.ID, nil)
	canceled := scheduleReceive(t, f.dispatches)
	if canceled.GetEvaluationId() != cancel.ID.String() {
		t.Fatalf("canceled dispatch = %s, want %s", canceled.GetEvaluationId(), cancel.ID)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, evalRoute+cancel.ID.String()+"/cancel", nil), http.StatusOK, nil)
	if msg := scheduleReceive(t, f.cancels); msg.GetLeaseId() != canceled.GetLeaseId() {
		t.Fatalf("node cancellation = %s, want lease %s", msg.GetLeaseId(), canceled.GetLeaseId())
	}
	scheduleReport(t, node, scheduleCompleted(canceled))
	f.expectAck(t, canceled.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
	if got := scheduleEvaluation(t, e.inst1, cancel.ID.String())["status"]; got != "Canceled" {
		t.Fatalf("late result changed the canceled Evaluation: %v", got)
	}
	assertActiveRejudge(t, e.stuA, sub, b.ID, "Completed", false, false, &newScore, &newPoints)
	rejudgeScore(t, e.inst1, path, sub, newPoints, &newScore)
}

func TestPanel_RejudgeBatchReviewGuardsAndWaiver(t *testing.T) {
	e := newAssessEnv(t, false)
	f := scheduleFixtureFor(e.h, e.admin)
	node := f.node(t, "rejudge-review-race")
	problem, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	id, path, item := lateRejudgeAssessment(t, e, problem)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}), http.StatusCreated, nil)
	sub := submitAssessment(t, e.stuA, item, "4")
	f.finishRejudge(t, node, sub.Evaluation.ID, "")

	batchBody := map[string]any{"assessment_id": id}
	singlePath := "/api/v1/submissions/" + sub.Submission.ID.String() + "/rejudge"
	for _, denied := range []*testkit.CookieClient{e.stuA, e.stuTA, e.inst2} {
		responseJSON(t, denied.DoJSON(t, http.MethodPost, singlePath, nil), http.StatusForbidden, nil)
		responseJSON(t, denied.DoJSON(t, http.MethodPost, rejudgeBatchRoute, batchBody), http.StatusForbidden, nil)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, rejudgeBatchRoute, map[string]any{"assessment_id": id, "force_override_reviewed": true, "reason": "\t "}), http.StatusBadRequest, nil)
	race := startRejudgeBatch(t, e.inst1, batchBody)
	dispatch := scheduleReceive(t, f.dispatches)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, rejudgeBatchRoute+"/"+race.Batch.ID.String(), nil), http.StatusForbidden, nil)
	original := evalRoute + sub.Evaluation.ID.String()
	rec := postReview(t, e.inst1, original+"/reviews", json.RawMessage(`{"kind":"score_override","normalized_score":0.5,"waive_late_penalty":true}`))
	reviewedScore, waivedPoints := 0.5, 20.0
	assertActiveRejudge(t, e.inst1, sub, sub.Evaluation.ID, "Completed", true, true, &reviewedScore, &waivedPoints)
	scheduleReport(t, node, scheduleCompleted(dispatch))
	f.expectAck(t, dispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	if got := scheduleEvaluation(t, e.inst1, dispatch.GetEvaluationId()); got["status"] != "Completed" || got["trigger_kind"] != "batch_rejudge" || got["rejudge_batch_id"] != race.Batch.ID.String() {
		t.Fatalf("ordinary rejudge should have completed only as history: %v", got)
	}
	assertActiveRejudge(t, e.inst1, sub, sub.Evaluation.ID, "Completed", false, true, &reviewedScore, &waivedPoints)
	rejudgeScore(t, e.inst1, path, sub, waivedPoints, &reviewedScore)

	// Creating a forced batch must scope it to this Assessment, leaving free practice under the same Problem alone.
	practiceEval, practiceSubmission := scheduleSubmit(t, e.stuA, problem)
	f.finishRejudge(t, node, uuid.MustParse(practiceEval), "")
	forced := startRejudgeBatch(t, e.inst1, map[string]any{"assessment_id": id, "force_override_reviewed": true, "reason": "correct rubric interpretation"})
	forceDispatch := scheduleReceive(t, f.dispatches)
	if forceDispatch.GetSubmissionId() != sub.Submission.ID.String() {
		t.Fatalf("force crossed Assessment scope: %v", forceDispatch)
	}
	scheduleReport(t, node, scheduleCompleted(forceDispatch))
	f.expectAck(t, forceDispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	forceEval := uuid.MustParse(forceDispatch.GetEvaluationId())
	newScore, penalizedPoints := 1.0, 30.0
	assertActiveRejudge(t, e.inst1, sub, forceEval, "Completed", false, false, &newScore, &penalizedPoints)
	before := rejudgeScore(t, e.inst1, path, sub, penalizedPoints, &newScore)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/gradebook/rebuild", nil), http.StatusNoContent, nil)
	if after := rejudgeScore(t, e.inst1, path, sub, penalizedPoints, &newScore); !reflect.DeepEqual(before, after) {
		t.Fatalf("gradebook rebuild changed the active forced result: before=%+v after=%+v", before, after)
	}
	if job := getRejudgeBatch(t, e.inst1, forced.Batch.ID); job.Batch.Status != "Completed" || job.Batch.EvaluationsCreated != 1 {
		t.Fatalf("forced job did not select exactly one Submission: %+v", job)
	}
	if practice := getAssessmentSubmission(t, e.stuA, practiceSubmission); practice.ActiveEvaluationID == nil || practice.ActiveEvaluationID.String() != practiceEval || practice.RejudgeInProgress {
		t.Fatalf("assessment batch changed free practice: %+v", practice)
	}

	// The only Review Record is now historical, but still protects future rejudges.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, singlePath, nil), http.StatusConflict, nil)
	skipped := startRejudgeBatch(t, e.inst1, batchBody)
	waitEventually(t, 2*time.Second, func() bool {
		job := getRejudgeBatch(t, e.inst1, skipped.Batch.ID)
		if job.Batch.Status != "Completed" {
			return false
		}
		if job.Batch.ReviewedSkipped != 1 || job.Batch.EvaluationsCreated != 0 || job.Batch.Cursor == nil || *job.Batch.Cursor != sub.Submission.ID {
			t.Fatalf("all-reviewed batch did not skip and advance: %+v", job)
		}
		return true
	})
	var history struct {
		Reviews []store.ReviewRecord `json:"reviews"`
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, original+"/reviews", nil), http.StatusOK, &history)
	if len(history.Reviews) != 1 || history.Reviews[0].ID != rec.ID || !history.Reviews[0].WaiveLatePenalty || history.Reviews[0].NormalizedScore != 0.5 {
		t.Fatalf("historical Review Record was changed or lost: %+v", history)
	}
	var runs struct {
		Evaluations []service.EvaluationView `json:"evaluations"`
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+sub.Submission.ID.String()+"/evaluations", nil), http.StatusOK, &runs)
	if len(runs.Evaluations) != 3 || runs.Evaluations[0].ID != forceEval || runs.Evaluations[2].ID != sub.Evaluation.ID {
		t.Fatalf("skipped or forbidden requests changed the history: %+v", runs)
	}
	audits := e.auditActions(t, "rejudge_batch.created")
	if len(audits) != 3 {
		t.Fatalf("audit should contain only the three accepted batch requests: %+v", audits)
	}
	for _, event := range audits {
		if event.TargetID == forced.Batch.ID.String() {
			var meta struct {
				ForceOverrideReviewed bool   `json:"force_override_reviewed"`
				Reason                string `json:"reason"`
			}
			if err := json.Unmarshal(event.Metadata, &meta); err != nil || !meta.ForceOverrideReviewed || meta.Reason != "correct rubric interpretation" {
				t.Fatalf("wrong forced batch audit metadata: %s, %v", event.Metadata, err)
			}
			return
		}
	}
	t.Fatal("forced batch not audited")
}

func TestPanel_RejudgeQueuesYieldToNewSubmissions(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "rejudge-priorities")
	problem := f.publish(t, f.admin)
	eval, submission := scheduleSubmit(t, f.admin, problem)
	f.finishRejudge(t, node, uuid.MustParse(eval), "")
	f.heartbeat(t, node, 0, false)

	batch := startRejudgeBatch(t, f.admin, map[string]any{"problem_id": problem})
	waitEventually(t, 2*time.Second, func() bool {
		progress := getRejudgeBatch(t, f.admin, batch.Batch.ID)
		return progress.Batch.Status == "Completed" && progress.Batch.EvaluationsCreated == 1
	})
	var history struct {
		Evaluations []service.EvaluationView `json:"evaluations"`
	}
	responseJSON(t, f.admin.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+submission+"/evaluations", nil), http.StatusOK, &history)
	single := rejudgeSubmission(t, f.admin, uuid.MustParse(submission), nil)
	normal, _ := scheduleSubmit(t, f.admin, problem)

	f.heartbeat(t, node, 1, false)
	f.finishRejudge(t, node, uuid.MustParse(normal), "")
	f.finishRejudge(t, node, single.ID, "")
	f.finishRejudge(t, node, history.Evaluations[0].ID, "")
}
