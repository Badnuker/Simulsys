package app_test

import (
	"encoding/json"
	"math"
	"net/http"
	"testing"
	"time"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/testkit"
)

func TestPanel_ProblemGroup_SingleMemberRejudge_DoesNotRerunOtherMembers(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-rejudge-node"
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerPGPluginManifest(t, admin, builtinmanifests.ObjectiveJSON())

	createPGTestUser(t, admin, "pg_rj_stu", "student", "Password123!")
	student := h.Login(t, "pg_rj_stu", "Password123!")

	cfg1 := map[string]any{
		"kind":   "single_choice",
		"points": 10,
		"options": []map[string]any{
			{"option_id": "opt_a", "content_md": "Alpha"},
			{"option_id": "opt_b", "content_md": "Beta"},
		},
		"answer_key": "opt_a",
	}
	cfg2 := map[string]any{
		"kind":       "true_false",
		"points":     10,
		"answer_key": true,
	}

	p1, r1, _ := createAndPublishAtomicProblem(t, admin, "PG RJ M1", "public", "builtin.objective", cfg1)
	p2, r2, _ := createAndPublishAtomicProblem(t, admin, "PG RJ M2", "public", "builtin.objective", cfg2)

	groupID, _ := createAndPublishProblemGroup(t, admin, "PG Rejudge Test", "Shared stem", "public", []map[string]any{
		{"member_id": "m1", "points": 40, "source_problem_id": p1, "pinned_source_revision_id": r1},
		{"member_id": "m2", "points": 60, "source_problem_id": p2, "pinned_source_revision_id": r2},
	})

	var created service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m1": map[string]any{"selected_option_id": "opt_a"}, // 1.0 * 40 = 40
				"m2": map[string]any{"boolean_answer": false},       // 0.0 * 60 = 0
			},
			"attachments": []any{},
		},
	}), http.StatusCreated, &created)

	parentID := created.Evaluation.ID
	initial := waitForGroupEvalStatus(t, admin, parentID.String(), 10*time.Second, "Completed")
	if initial.EffectiveNormalizedScore == nil || math.Abs(*initial.EffectiveNormalizedScore-0.4) > 1e-6 {
		t.Fatalf("expected initial score 0.4, got %+v", initial.EffectiveNormalizedScore)
	}
	if len(initial.MemberEvaluations) != 2 {
		t.Fatalf("expected 2 member evaluations, got %d", len(initial.MemberEvaluations))
	}
	m1OrigEvalID := initial.MemberEvaluations[0].EvaluationID
	m2OrigEvalID := initial.MemberEvaluations[1].EvaluationID

	rejudgePath := "/api/v1/submissions/" + created.Submission.ID.String() + "/rejudge"
	// Student is forbidden from rejudging.
	responseJSON(t, student.DoJSON(t, http.MethodPost, rejudgePath, map[string]any{"member_id": "m2"}), http.StatusForbidden, nil)
	// Unknown member_id is rejected with 400.
	responseJSON(t, admin.DoJSON(t, http.MethodPost, rejudgePath, map[string]any{"member_id": "no_such_member"}), http.StatusBadRequest, nil)

	// Single-member independent rejudge for m2 ONLY.
	redoM2 := rejudgeSubmission(t, admin, created.Submission.ID, map[string]any{
		"member_id": "m2",
		"reason":    "rejudge only m2",
	})
	if redoM2.EvalSeq != 2 || redoM2.TriggerKind != "single_rejudge" {
		t.Fatalf("expected child eval_seq=2 single_rejudge, got %+v", redoM2)
	}
	if redoM2.ParentEvaluationID == nil || *redoM2.ParentEvaluationID != parentID {
		t.Fatalf("expected parent_evaluation_id=%s, got %+v", parentID, redoM2.ParentEvaluationID)
	}
	if redoM2.GroupMemberID == nil || *redoM2.GroupMemberID != "m2" {
		t.Fatalf("expected group_member_id=m2, got %+v", redoM2.GroupMemberID)
	}

	// Wait for the single-member rejudge child to complete and parent to recompute to Completed.
	waitForGroupEvalStatus(t, admin, redoM2.ID.String(), 10*time.Second, "Completed")
	afterSingle := waitForGroupEvalStatus(t, admin, parentID.String(), 10*time.Second, "Completed")
	if afterSingle.EffectiveNormalizedScore == nil || math.Abs(*afterSingle.EffectiveNormalizedScore-0.4) > 1e-6 {
		t.Fatalf("expected recomputed score 0.4, got %+v", afterSingle.EffectiveNormalizedScore)
	}

	// Verify m1 was NOT re-run (same evaluation_id, eval_seq=1) while m2 has the new evaluation_id (eval_seq=2).
	if afterSingle.MemberEvaluations[0].EvaluationID != m1OrigEvalID {
		t.Fatalf("m1 should NOT have been re-run: orig=%s got=%s", m1OrigEvalID, afterSingle.MemberEvaluations[0].EvaluationID)
	}
	if afterSingle.MemberEvaluations[1].EvaluationID != redoM2.ID || afterSingle.MemberEvaluations[1].EvaluationID == m2OrigEvalID {
		t.Fatalf("m2 should point to new child evaluation %s, got %s", redoM2.ID, afterSingle.MemberEvaluations[1].EvaluationID)
	}

	// An obsolete child is still readable, but cannot receive new reviews.
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+m2OrigEvalID.String()+"/reviews", map[string]any{
		"kind": "score_override", "normalized_score": 1,
	}), http.StatusConflict, nil)
	// Verify active evaluation is still parentID (no new top-level evaluation was created).
	subView := getAssessmentSubmission(t, admin, created.Submission.ID.String())
	if subView.ActiveEvaluationID == nil || *subView.ActiveEvaluationID != parentID {
		t.Fatalf("expected active_evaluation_id to remain %s, got %+v", parentID, subView.ActiveEvaluationID)
	}

	// Full-group rejudge (member_id omitted) creates a new top-level evaluation (eval_seq=2) for all members.
	fullRedo := rejudgeSubmission(t, admin, created.Submission.ID, map[string]any{"reason": "full group rejudge"})
	if fullRedo.EvalSeq != 2 || fullRedo.ParentEvaluationID != nil {
		t.Fatalf("expected new top-level eval_seq=2, got %+v", fullRedo)
	}
	fullDone := waitForGroupEvalStatus(t, admin, fullRedo.ID.String(), 10*time.Second, "Completed")
	if len(fullDone.MemberEvaluations) != 2 {
		t.Fatalf("expected 2 member evaluations on full rejudge, got %d", len(fullDone.MemberEvaluations))
	}
	if fullDone.MemberEvaluations[0].EvaluationID == m1OrigEvalID || fullDone.MemberEvaluations[1].EvaluationID == redoM2.ID {
		t.Fatalf("full group rejudge should create fresh child evaluations for both members")
	}
	waitEventually(t, 5*time.Second, func() bool {
		v := getAssessmentSubmission(t, admin, created.Submission.ID.String())
		return v.ActiveEvaluationID != nil && *v.ActiveEvaluationID == fullRedo.ID
	})

	// Batch rejudge on the Problem Group problem creates eval_seq=3.
	batch := startRejudgeBatch(t, admin, map[string]any{"problem_id": groupID})
	waitEventually(t, 5*time.Second, func() bool {
		b := getRejudgeBatch(t, admin, batch.Batch.ID)
		return b.Batch.Status == "Completed" && b.Batch.EvaluationsCreated == 1
	})
	waitEventually(t, 5*time.Second, func() bool {
		v := getAssessmentSubmission(t, admin, created.Submission.ID.String())
		return v.ActiveEvaluationID != nil && *v.ActiveEvaluationID != fullRedo.ID
	})
}

func TestPanel_ProblemGroup_ReviewOrderAndUnansweredZero(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	var members []map[string]any
	for _, id := range []string{"first", "second", "blank"} {
		problem, revision, _ := createAndPublishAtomicProblem(t, e.inst1, id, "private", "builtin.subjective", map[string]any{
			"answer_mode": "online", "manual_grading": map[string]any{"mode": "holistic", "max_points": 10, "reference_answer_md": "Solution: " + id},
		})
		members = append(members, map[string]any{"member_id": id, "source_problem_id": problem, "pinned_source_revision_id": revision, "points": 20})
	}
	groupID, _ := createAndPublishProblemGroup(t, e.inst1, "Three proofs", "", "private", members)
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "none", "after_assessment": "full_feedback"})
	path := "/api/v1/assessments/" + aid
	item := e.mountItem(t, e.inst1, aid, groupID, 30, nil)
	startAssessment(t, e.stuA, path)
	var sub service.CreateSubmissionResult
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path+"/items/"+item+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "1", "content": map[string]any{
			"first": map[string]any{"text": "First answer"}, "second": map[string]any{"text": "Second answer"},
		}},
	}), http.StatusCreated, &sub)
	parent := sub.Evaluation.ID.String()
	initial := waitForGroupEvalStatus(t, e.inst1, parent, 10*time.Second, "AwaitingReview")
	blank := initial.MemberEvaluations[2]
	if blank.EarnedPoints == nil || *blank.EarnedPoints != 0 || blank.Status != "Completed" {
		t.Fatalf("blank essay should already count as zero: %+v", blank)
	}
	reviews := "/api/v1/evaluations/" + parent + "/reviews"
	postReview(t, e.inst1, reviews, map[string]any{"member_id": "second", "kind": "initial_review", "score": 7.5})
	hidden := waitForGroupEvalStatus(t, e.stuA, parent, time.Second, "AwaitingReview")
	if hidden.EffectiveNormalizedScore != nil || len(hidden.MemberEvaluations) != 0 {
		t.Fatalf("intermediate results disclosed: %+v", hidden)
	}
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+initial.MemberEvaluations[1].EvaluationID.String(), nil), http.StatusForbidden, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/close", nil), http.StatusNoContent, nil)
	partial := waitForGroupEvalStatus(t, e.stuA, parent, time.Second, "AwaitingReview")
	if partial.EffectiveNormalizedScore != nil || partial.MemberEvaluations[0].EarnedPoints != nil || *partial.MemberEvaluations[1].EarnedPoints != 15 || *partial.MemberEvaluations[2].EarnedPoints != 0 {
		t.Fatalf("expected 15/40 and 20 pending: %+v", partial)
	}
	if report := partial.MemberEvaluations[2].Report; report == nil || report.ReferenceAnswerMD != "Solution: blank" {
		t.Fatalf("missing reference for automatically scored blank member: %+v", report)
	}
	if report := partial.MemberEvaluations[0].Report; report != nil && report.ReferenceAnswerMD != "" {
		t.Fatal("pending review disclosed a reference answer")
	}
	postReview(t, e.inst1, reviews, map[string]any{"member_id": "first", "kind": "initial_review", "score": 0})
	postReview(t, e.inst1, reviews, map[string]any{"member_id": "blank", "kind": "score_override", "score": 5})
	final := getAssessmentSubmission(t, e.stuA, sub.Submission.ID.String())
	if final.EffectivePoints == nil || *final.EffectivePoints != 12.5 {
		t.Fatalf("expected (0 + 15 + 10) / 60 scaled to 30: %+v", final)
	}
}
func TestPanel_ProblemGroup_MemberReview_Gradebook_Concurrency_AndProtection(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-review-node"
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})

	objCfg := map[string]any{
		"kind":   "single_choice",
		"points": 10,
		"options": []map[string]any{
			{"option_id": "opt_a", "content_md": "Alpha"},
			{"option_id": "opt_b", "content_md": "Beta"},
		},
		"answer_key": "opt_a",
	}
	pObj, rObj, _ := createAndPublishAtomicProblem(t, e.inst1, "PG Rev Obj", "private", "builtin.objective", objCfg)
	pSA := createSubjectiveProblem(t, e, subjectiveConfig)
	rSA := e.publish(t, e.inst2, pSA)
	// Make pSA public so inst1 can reference it in a group.
	pSA2, rSA2, _ := createAndPublishAtomicProblem(t, e.inst1, "PG Rev SA", "private", "builtin.subjective", map[string]any{
		"answer_mode": "online",
		"manual_grading": map[string]any{
			"mode": "analytic", "reference_answer_md": "Expected proof outline",
			"rubric": []map[string]any{
				{"id": "a", "label": "Clarity", "max_points": 4},
				{"id": "b", "label": "Correctness", "max_points": 6},
			},
		},
	})
	_ = pSA
	_ = rSA

	groupID, _ := createAndPublishProblemGroup(t, e.inst1, "Mixed Exam Group", "Shared instructions", "private", []map[string]any{
		{"member_id": "m_obj", "points": 40, "source_problem_id": pObj, "pinned_source_revision_id": rObj},
		{"member_id": "m_sa", "points": 60, "source_problem_id": pSA2, "pinned_source_revision_id": rSA2},
	})

	// Mount group into an assessment with max_points=100 and late penalty so we can test waive_late_penalty.
	aid, assessPath, itemPath := lateRejudgeAssessment(t, e, groupID)
	// Grant stuTA grader role.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, assessPath+"/members", map[string]any{
		"user_id": e.ids["stuta"],
		"role":    "grader",
	}), http.StatusCreated, nil)
	startAssessment(t, e.stuTA, assessPath)

	// Verify ItemRevision returns member problem_config ONLY to staff (grader/manager), NEVER to student.
	var stuItemRev struct {
		Revision struct {
			GroupMembers []struct {
				MemberID      string          `json:"member_id"`
				ProblemConfig json.RawMessage `json:"problem_config"`
			} `json:"group_members"`
		} `json:"revision"`
	}
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, itemPath+"/revision", nil), http.StatusOK, &stuItemRev)
	if len(stuItemRev.Revision.GroupMembers) != 2 {
		t.Fatalf("expected 2 group members in student item revision, got %d", len(stuItemRev.Revision.GroupMembers))
	}
	for _, m := range stuItemRev.Revision.GroupMembers {
		if len(m.ProblemConfig) > 0 && string(m.ProblemConfig) != "null" {
			t.Fatalf("student must NEVER receive member problem_config, got %s for %s", string(m.ProblemConfig), m.MemberID)
		}
	}

	var staffItemRev struct {
		Revision struct {
			GroupMembers []struct {
				MemberID      string         `json:"member_id"`
				ProblemConfig map[string]any `json:"problem_config"`
			} `json:"group_members"`
		} `json:"revision"`
	}
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, itemPath+"/revision", nil), http.StatusOK, &staffItemRev)
	grading, _ := staffItemRev.Revision.GroupMembers[1].ProblemConfig["manual_grading"].(map[string]any)
	if grading["reference_answer_md"] != "Expected proof outline" {
		t.Fatalf("grader did not receive member reference answer: %+v", staffItemRev.Revision.GroupMembers)
	}

	// Student A submits group: m_obj correct (1.0 * 40 = 40), m_sa subjective response (AwaitingReview).
	var subA service.CreateSubmissionResult
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, itemPath+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m_obj": map[string]any{"selected_option_id": "opt_a"},
				"m_sa":  map[string]any{"text": "student essay response"},
			},
			"attachments": []any{},
		},
	}), http.StatusCreated, &subA)

	parentID := subA.Evaluation.ID
	awaiting := waitForGroupEvalStatus(t, e.inst1, parentID.String(), 10*time.Second, "AwaitingReview")
	if awaiting.EffectiveNormalizedScore != nil || awaiting.AutoNormalizedScore != nil || len(awaiting.MemberEvaluations) != 2 || awaiting.MemberEvaluations[0].EarnedPoints == nil || *awaiting.MemberEvaluations[0].EarnedPoints != 40 || awaiting.MemberEvaluations[1].EarnedPoints != nil {
		t.Fatalf("expected only 40/40 scored with the other 60 pending: %+v", awaiting)
	}

	var pending struct {
		Scores []struct {
			Points *float64 `json:"effective_points"`
		} `json:"scores"`
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, assessPath+"/gradebook", nil), http.StatusOK, &pending)
	if len(pending.Scores) != 1 || pending.Scores[0].Points != nil {
		t.Fatalf("pending group already assigned points: %+v", pending)
	}
	reviewsPath := "/api/v1/evaluations/" + parentID.String() + "/reviews"
	// Missing member_id on Problem Group evaluation -> 400.
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewsPath, map[string]any{
		"kind":             "initial_review",
		"normalized_score": 0.6,
	}), http.StatusBadRequest, nil)
	// Unknown member_id -> 400.
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewsPath, map[string]any{
		"member_id":        "unknown_m",
		"kind":             "initial_review",
		"normalized_score": 0.6,
	}), http.StatusBadRequest, nil)
	// Student forbidden -> 403.
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, reviewsPath, map[string]any{
		"member_id":        "m_sa",
		"kind":             "initial_review",
		"normalized_score": 0.6,
	}), http.StatusForbidden, nil)
	// Grader cannot waive late penalty -> 403.
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewsPath, map[string]any{
		"member_id":          "m_sa",
		"kind":               "initial_review",
		"normalized_score":   0.6,
		"waive_late_penalty": true,
	}), http.StatusForbidden, nil)
	// Stale expected_review_seq -> 409 Conflict.
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, reviewsPath, map[string]any{
		"member_id":           "m_sa",
		"expected_review_seq": 5,
		"kind":                "initial_review",
		"normalized_score":    0.6,
	}), http.StatusConflict, nil)

	// Grader self-review is forbidden (stuTA submits own group and tries to review it).
	var ownSub service.CreateSubmissionResult
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, itemPath+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m_obj": map[string]any{"selected_option_id": "opt_a"},
				"m_sa":  map[string]any{"text": "my own answer"},
			},
		},
	}), http.StatusCreated, &ownSub)
	waitForGroupEvalStatus(t, e.inst1, ownSub.Evaluation.ID.String(), 10*time.Second, "AwaitingReview")
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+ownSub.Evaluation.ID.String()+"/reviews", map[string]any{
		"member_id":        "m_sa",
		"kind":             "initial_review",
		"normalized_score": 0.8,
	}), http.StatusForbidden, nil)

	// Valid initial_review on m_sa by Grader (with Rubric validation against child revision).
	// Rubric: a=2/4, b=4/6 => 6/10 = 0.6. Group effective = 0.4 + 0.6*0.6 = 0.76.
	rec := postReview(t, e.stuTA, reviewsPath, map[string]any{
		"member_id":           "m_sa",
		"expected_review_seq": 0,
		"kind":                "initial_review",
		"normalized_score":    0.6,
		"score_item_scores": []map[string]any{
			{"score_item_id": "a", "score": 2, "max_score": 4, "comment": "clear"},
			{"score_item_id": "b", "score": 4, "max_score": 6, "comment": "mostly right"},
		},
		"comment":       "Good work",
		"internal_note": "staff only",
	})
	if rec.GroupMemberID == nil || *rec.GroupMemberID != "m_sa" || rec.ReviewSeq != 1 {
		t.Fatalf("unexpected member review record: %+v", rec)
	}

	// Parent evaluation must transition from AwaitingReview -> Completed with effective score 0.76.
	completed := waitForGroupEvalStatus(t, e.inst1, parentID.String(), 5*time.Second, "Completed")
	if completed.EffectiveNormalizedScore == nil || math.Abs(*completed.EffectiveNormalizedScore-0.76) > 1e-6 {
		t.Fatalf("expected parent effective score 0.76, got %+v", completed.EffectiveNormalizedScore)
	}
	subView := getAssessmentSubmission(t, e.inst1, subA.Submission.ID.String())
	if subView.EffectiveStatus != "Completed" || !subView.HasReviewRecord || subView.EffectiveNormalizedScore == nil || math.Abs(*subView.EffectiveNormalizedScore-0.76) > 1e-6 {
		t.Fatalf("unexpected submission projection after member review: %+v", subView)
	}

	// Query reviews: unfiltered and filtered by member_id.
	var allReviews struct {
		Reviews []store.ReviewRecord `json:"reviews"`
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, reviewsPath, nil), http.StatusOK, &allReviews)
	if len(allReviews.Reviews) != 1 || allReviews.Reviews[0].GroupMemberID == nil || *allReviews.Reviews[0].GroupMemberID != "m_sa" {
		t.Fatalf("expected 1 review for m_sa, got %+v", allReviews.Reviews)
	}
	var objReviews struct {
		Reviews []store.ReviewRecord `json:"reviews"`
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, reviewsPath+"?member_id=m_obj", nil), http.StatusOK, &objReviews)
	if len(objReviews.Reviews) != 0 {
		t.Fatalf("expected 0 reviews for m_obj, got %+v", objReviews.Reviews)
	}

	// Single-member rejudge on UNREVIEWED member m_obj SUCCEEDS even though m_sa was reviewed!
	redoObj := rejudgeSubmission(t, e.inst1, subA.Submission.ID, map[string]any{"member_id": "m_obj"})
	waitForGroupEvalStatus(t, e.inst1, redoObj.ID.String(), 10*time.Second, "Completed")
	waitForGroupEvalStatus(t, e.inst1, parentID.String(), 10*time.Second, "Completed")

	// Single-member rejudge on REVIEWED member m_sa is blocked (409 Conflict) unless forced.
	rejudgePath := "/api/v1/submissions/" + subA.Submission.ID.String() + "/rejudge"
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, rejudgePath, map[string]any{"member_id": "m_sa"}), http.StatusConflict, nil)

	// Full-group rejudge is blocked (409 Conflict) unless forced.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, rejudgePath, nil), http.StatusConflict, nil)

	// Batch rejudge skips the reviewed Problem Group submission by default!
	batch := startRejudgeBatch(t, e.inst1, map[string]any{"assessment_id": aid})
	waitEventually(t, 5*time.Second, func() bool {
		b := getRejudgeBatch(t, e.inst1, batch.Batch.ID).Batch
		return b.Status == "Completed"
	})
	batchDone := getRejudgeBatch(t, e.inst1, batch.Batch.ID).Batch
	if batchDone.ReviewedSkipped != 1 {
		t.Fatalf("expected reviewed_skipped=1 for reviewed group submission, got %+v", batchDone)
	}

	// Optimistic concurrency: two concurrent score_overrides on m_obj with expected_review_seq=0 -> 1 succeeds, 1 gets 409.
	start := make(chan struct{})
	codes := make(chan int, 2)
	for i := range 2 {
		go func(idx int) {
			<-start
			resp := e.inst1.DoJSON(t, http.MethodPost, reviewsPath, map[string]any{
				"member_id":           "m_obj",
				"expected_review_seq": 0,
				"kind":                "score_override",
				"normalized_score":    0.5 + float64(idx)*0.25,
			})
			resp.Body.Close()
			codes <- resp.StatusCode
		}(i)
	}
	close(start)
	c1, c2 := <-codes, <-codes
	if !((c1 == http.StatusCreated && c2 == http.StatusConflict) || (c1 == http.StatusConflict && c2 == http.StatusCreated)) {
		t.Fatalf("expected one 201 and one 409 for concurrent expected_review_seq=0, got %d and %d", c1, c2)
	}

	// Manager overrides m_sa to 1.0 with waive_late_penalty=true and checks gradebook + rebuild.
	// m_obj was overridden to either 0.5 or 0.75; override m_obj deterministically to 0.5 first, then m_sa to 1.0.
	postReview(t, e.inst1, reviewsPath, map[string]any{
		"member_id":        "m_obj",
		"kind":             "score_override",
		"normalized_score": 0.5,
	})
	postReview(t, e.inst1, reviewsPath, map[string]any{
		"member_id":          "m_sa",
		"kind":               "score_override",
		"normalized_score":   1.0,
		"waive_late_penalty": true,
	})
	// Expected effective normalized score = 0.5*0.4 + 1.0*0.6 = 0.80.
	// lateRejudgeAssessment sets max_points=40, late penalty waived => 0.80 * 40 = 32.0.
	assertStuAGradebook := func(score, points float64) {
		t.Helper()
		var gb struct {
			Scores []store.AssessmentItemScore `json:"scores"`
		}
		responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, assessPath+"/gradebook", nil), http.StatusOK, &gb)
		var found *store.AssessmentItemScore
		for i := range gb.Scores {
			if gb.Scores[i].UserID.String() == e.ids["stua"] {
				found = &gb.Scores[i]
				break
			}
		}
		if found == nil || found.NormalizedScore == nil || math.Abs(*found.NormalizedScore-score) > 1e-6 || found.Points == nil || math.Abs(*found.Points-points) > 1e-6 {
			t.Fatalf("expected stuA gradebook score=%v points=%v, got %+v", score, points, found)
		}
	}
	assertStuAGradebook(0.8, 32)

	// Gradebook rebuild MUST preserve the exact same score and late waiver.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, assessPath+"/gradebook/rebuild", nil), http.StatusNoContent, nil)
	assertStuAGradebook(0.8, 32)

	// A forced rejudge retires only this member's score and waiver, not its audit trail.
	redoEssay := rejudgeSubmission(t, e.inst1, subA.Submission.ID, map[string]any{
		"member_id": "m_sa", "force_override_reviewed": true, "reason": "Fresh review",
	})
	waitForGroupEvalStatus(t, e.inst1, redoEssay.ID.String(), 10*time.Second, "AwaitingReview")
	current := waitForGroupEvalStatus(t, e.inst1, parentID.String(), 5*time.Second, "AwaitingReview")
	if current.EffectiveNormalizedScore != nil || current.MemberEvaluations[0].EvaluationID != redoObj.ID || *current.MemberEvaluations[0].EarnedPoints != 20 || current.MemberEvaluations[1].EarnedPoints != nil {
		t.Fatalf("incorrect progress after member rejudge: %+v", current)
	}
	postReview(t, e.inst1, "/api/v1/evaluations/"+redoEssay.ID.String()+"/reviews", map[string]any{
		"kind": "initial_review", "normalized_score": 0.5, "score_item_scores": []map[string]any{
			{"score_item_id": "a", "score": 0, "max_score": 4}, {"score_item_id": "b", "score": 5, "max_score": 6},
		},
	})
	updated := getAssessmentSubmission(t, e.inst1, subA.Submission.ID.String())
	if updated.LateWaived || updated.EffectivePoints == nil || *updated.EffectivePoints != 10 {
		t.Fatalf("expected (0.5 - 0.25) * 40 after rejudge: %+v", updated)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, assessPath+"/gradebook/rebuild", nil), http.StatusNoContent, nil)
	assertStuAGradebook(0.5, 10)
	prior := waitForGroupEvalStatus(t, e.inst1, rec.EvaluationID.String(), time.Second, "Completed")
	if prior.EffectiveNormalizedScore == nil || *prior.EffectiveNormalizedScore != 1 || prior.Report == nil || len(prior.Report.ScoreItems) != 2 {
		t.Fatalf("rejudge destroyed prior review: %+v", prior)
	}
	// Verify audit trail captured member_id and parent_evaluation_id.
	audits := e.auditActions(t, "review_record.created")
	if len(audits) < 4 {
		t.Fatalf("expected at least 4 review_record.created audit events, got %d", len(audits))
	}
	var auditMeta map[string]any
	if err := json.Unmarshal(audits[0].Metadata, &auditMeta); err != nil {
		t.Fatalf("unmarshal audit metadata: %v", err)
	}
	if auditMeta["member_id"] == nil || auditMeta["parent_evaluation_id"] == nil {
		t.Fatalf("expected member_id and parent_evaluation_id in audit metadata, got %+v", auditMeta)
	}
}
