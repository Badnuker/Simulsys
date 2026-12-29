package app_test

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/testkit"
)

const rejudgeBatchRoute = "/api/v1/rejudge-batches"

type batchResponse struct {
	Batch struct {
		ID                 uuid.UUID  `json:"id"`
		Status             string     `json:"status"`
		Cursor             *uuid.UUID `json:"cursor"`
		EvaluationsCreated int        `json:"evaluations_created"`
		ReviewedSkipped    int        `json:"reviewed_skipped"`
		SkippedCount       int        `json:"skipped_count"`
	} `json:"batch"`
}

func startRejudgeBatch(t *testing.T, actor *testkit.CookieClient, body any) batchResponse {
	t.Helper()
	var out batchResponse
	responseJSON(t, actor.DoJSON(t, http.MethodPost, rejudgeBatchRoute, body), http.StatusAccepted, &out)
	return out
}

func getRejudgeBatch(t *testing.T, actor *testkit.CookieClient, id uuid.UUID) batchResponse {
	t.Helper()
	var out batchResponse
	responseJSON(t, actor.DoJSON(t, http.MethodGet, rejudgeBatchRoute+"/"+id.String(), nil), http.StatusOK, &out)
	return out
}

func TestPanel_RejudgeBatchResumesBoundedRange(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "batch-resume")
	problem := f.publish(t, f.admin)
	f.heartbeat(t, node, 0, false)

	const selected = 103
	subs := make([]string, 0, selected)
	for range selected {
		_, submission := scheduleSubmit(t, f.admin, problem)
		subs = append(subs, submission)
	}
	// A submission created after acceptance must be outside the batch even if its UUID sorts
	// before the original high-water mark, as can happen at the same ms or after clock rollback.
	f.h.Clock.Advance(time.Second)
	job := startRejudgeBatch(t, f.admin, map[string]any{"problem_id": problem})
	if job.Batch.Status != "Pending" || job.Batch.EvaluationsCreated != 0 {
		t.Fatalf("batch acceptance waited for work: %+v", job)
	}
	f.h.Clock.Set(f.h.Clock.Now().Add(-2 * time.Second))
	_, later := scheduleSubmit(t, f.admin, problem)

	var first batchResponse
	waitEventually(t, 3*time.Second, func() bool {
		first = getRejudgeBatch(t, f.admin, job.Batch.ID)
		return first.Batch.Cursor != nil
	})
	if first.Batch.Status != "Running" || first.Batch.EvaluationsCreated < 50 || first.Batch.EvaluationsCreated > 100 {
		t.Fatalf("first bounded wave = %+v", first)
	}
	f.h.RestartPanel(t, func(cfg *config.PanelConfig) { cfg.SkipAutoMigrate = true })
	f.admin = f.h.Login(t, f.h.AdminUsername, f.h.AdminPassword)

	var done batchResponse
	waitEventually(t, 3*time.Second, func() bool {
		f.h.Clock.Advance(time.Second)
		done = getRejudgeBatch(t, f.admin, job.Batch.ID)
		return done.Batch.Status == "Completed"
	})
	if done.Batch.EvaluationsCreated != selected || done.Batch.ReviewedSkipped != 0 ||
		done.Batch.Cursor == nil || *done.Batch.Cursor == *first.Batch.Cursor {
		t.Fatalf("batch did not resume through the captured range: %+v", done)
	}
	for _, submission := range append(subs, later) {
		history := scheduleJSON(t, f.admin.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+submission+"/evaluations", nil), http.StatusOK)
		runs := history["evaluations"].([]any)
		if submission == later {
			if len(runs) != 1 {
				t.Fatalf("post-acceptance submission was rejudged: %v", runs)
			}
		} else if len(runs) != 2 || runs[0].(map[string]any)["rejudge_batch_id"] != job.Batch.ID.String() || runs[0].(map[string]any)["eval_seq"] != float64(2) {
			t.Fatalf("submission %s did not get exactly one batch run: %v", submission, runs)
		}
	}
}

func TestPanel_RejudgeSkipsDisabledFrozenPlugin(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "rejudge-frozen-plugin")
	problem := f.publish(t, f.admin)
	_, submission := scheduleSubmit(t, f.admin, problem)
	scheduleReport(t, node, scheduleCompleted(scheduleReceive(t, f.dispatches)))
	scheduleReceive(t, f.acks)
	responseJSON(t, f.admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/plugins/builtin.objective/1.0.0", map[string]bool{"enabled": false}),
		http.StatusOK, nil)
	responseJSON(t, f.admin.DoJSON(t, http.MethodPost, "/api/v1/submissions/"+submission+"/rejudge", nil), http.StatusBadRequest, nil)
	batch := startRejudgeBatch(t, f.admin, map[string]any{"problem_id": problem})
	waitEventually(t, 2*time.Second, func() bool {
		batch = getRejudgeBatch(t, f.admin, batch.Batch.ID)
		return batch.Batch.Status == "Completed"
	})
	if batch.Batch.Cursor == nil || batch.Batch.Cursor.String() != submission || batch.Batch.EvaluationsCreated != 0 || batch.Batch.ReviewedSkipped != 0 || batch.Batch.SkippedCount != 1 {
		t.Fatalf("batch did not checkpoint and count the disabled candidate as skipped: %+v", batch)
	}
}

func rejudgeSubmission(t *testing.T, actor *testkit.CookieClient, submissionID uuid.UUID, body any) service.EvaluationView {
	t.Helper()
	var out struct {
		Evaluation service.EvaluationView `json:"evaluation"`
	}
	responseJSON(t, actor.DoJSON(t, http.MethodPost, "/api/v1/submissions/"+submissionID.String()+"/rejudge", body), http.StatusAccepted, &out)
	return out.Evaluation
}

func TestPanel_RejudgeUsesFrozenRevision(t *testing.T) {
	const unmatchableWait = 2 * time.Minute
	e := newAssessEnv(t, false, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.UnmatchableWaitTimeout = unmatchableWait
	}))
	node := e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.objective"} })
	problem, revision := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	var sub service.CreateSubmissionResult
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problem+"/submissions", assessmentAnswer("4")), http.StatusCreated, &sub)
	waitForEvaluationStatus(t, e.stuA, sub, "Completed")
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+problem, map[string]any{
		"draft_config": validObjectiveDraftConfig("5"),
	}), http.StatusOK, nil)
	if newest := e.publish(t, e.inst2, problem); newest == revision {
		t.Fatal("publishing a new answer key did not create a new revision")
	}

	rejudgePath := "/api/v1/submissions/" + sub.Submission.ID.String() + "/rejudge"
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, rejudgePath, nil), http.StatusForbidden, nil)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, rejudgePath, map[string]any{"force_override_reviewed": true, "reason": " \t"}), http.StatusBadRequest, nil)
	redo := rejudgeSubmission(t, e.inst2, sub.Submission.ID, nil)
	if redo.EvalSeq != 2 || redo.TriggerKind != "single_rejudge" || redo.ID == sub.Evaluation.ID {
		t.Fatalf("wrong rejudge identity: %+v", redo)
	}
	waitEventually(t, 2*time.Second, func() bool {
		view := getAssessmentSubmission(t, e.stuA, sub.Submission.ID.String())
		return view.ActiveEvaluationID != nil && *view.ActiveEvaluationID == redo.ID
	})
	view := getAssessmentSubmission(t, e.stuA, sub.Submission.ID.String())
	if view.ProblemRevisionID.String() != revision || view.EffectiveVerdict == nil || *view.EffectiveVerdict != "Accepted" || view.EffectiveNormalizedScore == nil || *view.EffectiveNormalizedScore != 1 {
		t.Fatalf("rejudge did not grade the answer under the frozen revision: %+v", view)
	}
	if audits := e.auditActions(t, "evaluation.rejudge_requested"); len(audits) != 1 || audits[0].TargetID != redo.ID.String() {
		t.Fatalf("rejudge audit missing or recorded rejected requests: %+v", audits)
	}

	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, rejudgeBatchRoute, map[string]any{"problem_id": problem}), http.StatusForbidden, nil)
	batch := startRejudgeBatch(t, e.inst2, map[string]any{"problem_id": problem})
	waitEventually(t, 2*time.Second, func() bool {
		view = getAssessmentSubmission(t, e.stuA, sub.Submission.ID.String())
		return view.ActiveEvaluationID != nil && *view.ActiveEvaluationID != redo.ID
	})
	active := getAssessmentEvaluation(t, e.stuA.DoJSON(t, http.MethodGet, evalRoute+view.ActiveEvaluationID.String(), nil))
	if active.EvalSeq != 3 || active.RejudgeBatchID == nil || *active.RejudgeBatchID != batch.Batch.ID ||
		view.ProblemRevisionID.String() != revision || view.EffectiveVerdict == nil || *view.EffectiveVerdict != "Accepted" {
		t.Fatalf("batch did not grade the original revision: submission=%+v evaluation=%+v", view, active)
	}

	// A real Judge Node becomes unavailable after grading; the replacement must not erase
	// the assessment result when no compatible node can execute it.
	_, path, item := lateRejudgeAssessment(t, e, problem)
	assessed := submitAssessment(t, e.stuA, item, "5")
	waitForEvaluationStatus(t, e.inst1, assessed, "Completed")
	score, points := 1.0, 30.0
	rejudgeScore(t, e.inst1, path, assessed, points, &score)
	responseJSON(t, e.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/"+node.NodeID().String()+"/drain", map[string]bool{"draining": true}), http.StatusOK, nil)
	unmatched := rejudgeSubmission(t, e.inst1, assessed.Submission.ID, nil)
	waitEventually(t, 2*time.Second, func() bool {
		e.h.Clock.Advance(5 * time.Second)
		return scheduleUnmatchable(t, e.admin) == 1
	})
	assertActiveRejudge(t, e.inst1, assessed, assessed.Evaluation.ID, "Completed", true, false, &score, &points)
	e.h.Clock.Advance(unmatchableWait)
	result := waitForEvaluationStatus(t, e.inst1, service.CreateSubmissionResult{Evaluation: unmatched}, "Failed")
	if result.Verdict == nil || *result.Verdict != "SystemError" {
		t.Fatalf("unmatchable rejudge did not fail with SystemError: %+v", result)
	}
	assertActiveRejudge(t, e.inst1, assessed, assessed.Evaluation.ID, "Completed", false, false, &score, &points)
	rejudgeScore(t, e.inst1, path, assessed, points, &score)
}

func TestPanel_RejudgeSubjectiveForceAndCancelAwaiting(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	problem := createSubjectiveProblem(t, e, subjectiveConfig)
	e.publish(t, e.inst2, problem)
	assessment, path, item := lateRejudgeAssessment(t, e, problem)
	sub := submitSubjective(t, e.stuA, item, "two words")
	waitForEvaluationStatus(t, e.inst1, sub, "AwaitingReview")
	reviewsPath := evalRoute + sub.Evaluation.ID.String() + "/reviews"
	record := postReview(t, e.inst1, reviewsPath, json.RawMessage(`{
		"kind":"initial_review","normalized_score":0.5,"waive_late_penalty":true,
		"score_item_scores":[{"score_item_id":"a","score":3,"max_score":4},{"score_item_id":"b","score":2,"max_score":6}]
	}`))
	score, points := 0.5, 20.0
	assertActiveRejudge(t, e.inst1, sub, sub.Evaluation.ID, "Completed", false, true, &score, &points)
	rejudgeScore(t, e.inst1, path, sub, points, &score)

	request := "/api/v1/submissions/" + sub.Submission.ID.String() + "/rejudge"
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, request, nil), http.StatusConflict, nil)
	redo := rejudgeSubmission(t, e.inst1, sub.Submission.ID, map[string]any{"force_override_reviewed": true, "reason": "  redo preflight  "})
	awaiting := waitForEvaluationStatus(t, e.inst1, service.CreateSubmissionResult{Evaluation: redo}, "AwaitingReview")
	if awaiting.Verdict != nil || awaiting.Report == nil || len(awaiting.Report.ScoreItems) != 2 {
		t.Fatalf("forced preflight did not produce fresh unreviewed Rubric: %+v", awaiting)
	}
	assertActiveRejudge(t, e.inst1, sub, redo.ID, "AwaitingReview", false, false, nil, nil)
	// A draft from the prior run must not append to history, even with the correct old sequence.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, reviewsPath, map[string]any{
		"kind": "score_override", "expected_review_seq": record.ReviewSeq, "normalized_score": 1,
	}), http.StatusConflict, nil)
	rejudgeScore(t, e.inst1, path, sub, 0, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, evalRoute+redo.ID.String()+"/cancel", nil), http.StatusOK, nil)
	assertActiveRejudge(t, e.inst1, sub, redo.ID, "Canceled", false, false, nil, nil)
	rejudgeScore(t, e.inst1, path, sub, 0, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/gradebook/rebuild", nil), http.StatusNoContent, nil)
	rejudgeScore(t, e.inst1, path, sub, 0, nil)

	// The review on the now-historical run still blocks both forms of ordinary rejudge.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, request, nil), http.StatusConflict, nil)
	skipped := startRejudgeBatch(t, e.inst1, map[string]any{"assessment_id": assessment})
	waitEventually(t, 2*time.Second, func() bool {
		batch := getRejudgeBatch(t, e.inst1, skipped.Batch.ID).Batch
		return batch.Status == "Completed" && batch.ReviewedSkipped == 1 && batch.SkippedCount == 1 && batch.EvaluationsCreated == 0
	})
	var history struct {
		Reviews []store.ReviewRecord `json:"reviews"`
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, reviewsPath, nil), http.StatusOK, &history)
	if len(history.Reviews) != 1 || history.Reviews[0].ID != record.ID || len(history.Reviews[0].ScoreItemScores) != 2 {
		t.Fatalf("original Rubric Review Record was lost: %+v", history)
	}
	audit := e.auditActions(t, "evaluation.rejudge_requested")
	var meta struct {
		ForceOverrideReviewed bool   `json:"force_override_reviewed"`
		Reason                string `json:"reason"`
	}
	if len(audit) != 1 || audit[0].TargetID != redo.ID.String() || json.Unmarshal(audit[0].Metadata, &meta) != nil ||
		!meta.ForceOverrideReviewed || meta.Reason != "redo preflight" {
		t.Fatalf("force single audit did not retain the normalized reason: %+v", audit)
	}
}
