package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pool"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/testkit"
	"simulsys/internal/testkit/fakegojudge"
	"simulsys/plugins/oi_coding"
)

func registerPGPluginManifest(t *testing.T, admin *testkit.CookieClient, raw []byte) {
	t.Helper()
	var m any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": m,
		"enabled":  true,
	}), http.StatusCreated, nil)
}

func createPGTestUser(t *testing.T, admin *testkit.CookieClient, username, role, password string) string {
	t.Helper()
	var out struct {
		Users []struct {
			ID string `json:"id"`
		} `json:"users"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{
				"username":     username,
				"display_name": username,
				"email":        username + "@example.test",
				"global_role":  role,
				"password":     password,
			},
		},
	}), http.StatusCreated, &out)
	if len(out.Users) != 1 {
		t.Fatalf("expected 1 imported user, got %d", len(out.Users))
	}
	return out.Users[0].ID
}

func createAndPublishProblemGroup(
	t *testing.T,
	client *testkit.CookieClient,
	title, statementMD, visibility string,
	members []map[string]any,
) (groupID, revisionID string) {
	t.Helper()
	var created struct {
		Problem struct {
			ID           string `json:"id"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	responseJSON(t, client.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":        title,
		"statement_md": statementMD,
		"visibility":   visibility,
		"problem_kind": "group",
	}), http.StatusCreated, &created)

	var updated struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	responseJSON(t, client.DoJSON(t, http.MethodPost, "/api/v1/problems/"+created.Problem.ID+"/group/members", map[string]any{
		"expected_draft_version": created.Problem.DraftVersion,
		"members":                members,
	}), http.StatusOK, &updated)

	var pub struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	responseJSON(t, client.DoJSON(t, http.MethodPost, "/api/v1/problems/"+created.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": updated.Problem.DraftVersion,
	}), http.StatusCreated, &pub)

	return created.Problem.ID, pub.Revision.ID
}

func waitForGroupEvalStatus(
	t *testing.T,
	client *testkit.CookieClient,
	evalID string,
	timeout time.Duration,
	wantStatuses ...string,
) service.EvaluationView {
	t.Helper()
	want := make(map[string]struct{}, len(wantStatuses))
	for _, s := range wantStatuses {
		want[s] = struct{}{}
	}
	var out struct {
		Evaluation service.EvaluationView `json:"evaluation"`
	}
	waitEventually(t, timeout, func() bool {
		resp := client.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return false
		}
		if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
			return false
		}
		_, ok := want[out.Evaluation.Status]
		return ok
	})
	return out.Evaluation
}

func TestPanel_ProblemGroup_PureObjective_WeightedScore_Unanswered_AndVisibility(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-eval-obj-node"
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective"}
	})
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerPGPluginManifest(t, admin, builtinmanifests.ObjectiveJSON())

	studentID := createPGTestUser(t, admin, "pg_eval_stu", "student", "Password123!")
	student := h.Login(t, "pg_eval_stu", "Password123!")

	// 1. Create 3 objective atomic problems:
	//    m1 (20 pts): single_choice, show_explanation_in_practice=true
	//    m2 (30 pts): multi_choice (half_credit), show_explanation_in_practice=false
	//    m3 (50 pts): true_false, show_explanation_in_practice=true
	cfg1 := map[string]any{
		"kind":   "single_choice",
		"points": 10,
		"options": []map[string]any{
			{"option_id": "opt_a", "content_md": "Alpha"},
			{"option_id": "opt_b", "content_md": "Beta"},
		},
		"answer_key":                   "opt_a",
		"explanation_md":               "M1 explanation visible in practice",
		"show_explanation_in_practice": true,
	}
	cfg2 := map[string]any{
		"kind":                "multi_choice",
		"points":              10,
		"partial_credit_mode": "half_credit",
		"options": []map[string]any{
			{"option_id": "opt_1", "content_md": "One"},
			{"option_id": "opt_2", "content_md": "Two"},
			{"option_id": "opt_3", "content_md": "Three"},
		},
		"answer_key":                   []string{"opt_1", "opt_2"},
		"explanation_md":               "M2 explanation hidden in practice",
		"show_explanation_in_practice": false,
	}
	cfg3 := map[string]any{
		"kind":                         "true_false",
		"points":                       10,
		"answer_key":                   true,
		"explanation_md":               "M3 explanation",
		"show_explanation_in_practice": true,
	}

	p1ID, p1Rev, _ := createAndPublishAtomicProblem(t, admin, "Q1 Single", "private", "builtin.objective", cfg1)
	p2ID, p2Rev, _ := createAndPublishAtomicProblem(t, admin, "Q2 Multi", "private", "builtin.objective", cfg2)
	p3ID, p3Rev, _ := createAndPublishAtomicProblem(t, admin, "Q3 TF", "private", "builtin.objective", cfg3)

	groupID, _ := createAndPublishProblemGroup(t, admin, "Pure Objective Quiz", "Answer all 3 questions.", "public", []map[string]any{
		{"member_id": "m1", "source_problem_id": p1ID, "pinned_source_revision_id": p1Rev, "points": 20},
		{"member_id": "m2", "source_problem_id": p2ID, "pinned_source_revision_id": p2Rev, "points": 30},
		{"member_id": "m3", "source_problem_id": p3ID, "pinned_source_revision_id": p3Rev, "points": 50},
	})

	// 2. Reject unknown member_id and invalid member answer schema.
	badMemberResp := student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"unknown_member": map[string]any{"selected_option_id": "opt_a"},
			},
		},
	})
	badMemberResp.Body.Close()
	if badMemberResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for unknown member_id, got %d", badMemberResp.StatusCode)
	}

	badSchemaResp := student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m1": "not-an-object",
			},
		},
	})
	badSchemaResp.Body.Close()
	if badSchemaResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid member payload, got %d", badSchemaResp.StatusCode)
	}

	// 3. Submit in Free Practice: m1 correct (20/20), m2 partial half-credit (15/30), m3 unanswered (0/50) => 35/100 = 0.35.
	var fpCreated service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m1": map[string]any{"selected_option_id": "opt_a"},
				"m2": map[string]any{"selected_option_ids": []string{"opt_1"}},
			},
		},
	}), http.StatusCreated, &fpCreated)

	ev := waitForGroupEvalStatus(t, student, fpCreated.Evaluation.ID.String(), 15*time.Second, gradereport.StatusCompleted)
	if ev.Verdict == nil || *ev.Verdict != gradereport.VerdictPartial {
		t.Fatalf("expected Partial verdict, got %v", ev.Verdict)
	}
	if ev.EffectiveNormalizedScore == nil || math.Abs(*ev.EffectiveNormalizedScore-0.35) > 1e-6 {
		t.Fatalf("expected effective_normalized_score 0.35, got %v", ev.EffectiveNormalizedScore)
	}
	if len(ev.MemberEvaluations) != 3 {
		t.Fatalf("expected 3 member_evaluations, got %d", len(ev.MemberEvaluations))
	}

	// Verify m1 reveals explanation_md & reference_answer, m2 hides them, m3 is Unanswered (0/50).
	m1 := ev.MemberEvaluations[0]
	m2 := ev.MemberEvaluations[1]
	m3 := ev.MemberEvaluations[2]
	if m1.MemberID != "m1" || m1.EarnedPoints == nil || math.Abs(*m1.EarnedPoints-20) > 1e-6 {
		t.Fatalf("unexpected m1: %+v", m1)
	}
	m1Obj, _ := m1.Report.Metrics["objective"].(map[string]any)
	if m1Obj["feedback_revealed"] != true || m1Obj["explanation_md"] != "M1 explanation visible in practice" {
		t.Fatalf("expected m1 feedback revealed, got %+v", m1Obj)
	}
	if m2.MemberID != "m2" || m2.EarnedPoints == nil || math.Abs(*m2.EarnedPoints-15) > 1e-6 {
		t.Fatalf("unexpected m2: %+v", m2)
	}
	m2Obj, _ := m2.Report.Metrics["objective"].(map[string]any)
	if m2Obj["feedback_revealed"] != false || m2Obj["explanation_md"] != nil || m2Obj["reference_answer"] != nil {
		t.Fatalf("expected m2 feedback hidden in practice, got %+v", m2Obj)
	}
	if m3.MemberID != "m3" || m3.EarnedPoints == nil || *m3.EarnedPoints != 0 || m3.Summary != "Unanswered" {
		t.Fatalf("expected m3 unanswered 0 pts, got %+v", m3)
	}
	// Verify unanswered objective member (m3) synthesizes structured metrics.objective and obeys visibility policy.
	if m3.Report == nil || m3.Report.Metrics == nil {
		t.Fatalf("expected synthesized objective metrics on unanswered m3 report, got %+v", m3.Report)
	}
	m3Obj, _ := m3.Report.Metrics["objective"].(map[string]any)
	if m3Obj["kind"] != "true_false" || m3Obj["unanswered"] != true ||
		m3Obj["feedback_revealed"] != true || m3Obj["reference_answer"] != true ||
		m3Obj["explanation_md"] != "M3 explanation" {
		t.Fatalf("unexpected synthesized objective metrics on unanswered m3: %+v", m3Obj)
	}

	// Submit in Free Practice leaving m2 (show_explanation_in_practice=false) unanswered -> must synthesize options & hide secrets.
	var fpCreated2 service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m1": map[string]any{"selected_option_id": "opt_a"},
			},
		},
	}), http.StatusCreated, &fpCreated2)
	ev2 := waitForGroupEvalStatus(t, student, fpCreated2.Evaluation.ID.String(), 15*time.Second, gradereport.StatusCompleted)
	m2Unans := ev2.MemberEvaluations[1]
	if m2Unans.Report == nil || m2Unans.Report.Metrics == nil {
		t.Fatalf("expected synthesized objective metrics on unanswered m2, got %+v", m2Unans.Report)
	}
	m2UnansObj, _ := m2Unans.Report.Metrics["objective"].(map[string]any)
	if m2UnansObj["kind"] != "multi_choice" || m2UnansObj["unanswered"] != true ||
		m2UnansObj["feedback_revealed"] != false || m2UnansObj["reference_answer"] != nil ||
		m2UnansObj["explanation_md"] != nil {
		t.Fatalf("expected unanswered m2 to synthesize multi_choice and hide secrets, got %+v", m2UnansObj)
	}
	if opts, ok := m2UnansObj["options"].([]any); !ok || len(opts) != 3 {
		t.Fatalf("expected 3 synthesized options on unanswered m2, got %+v", m2UnansObj["options"])
	}

	// 4. Mount into Assessment with during_assessment="none", after_assessment="full_feedback", max_points=50.
	now := h.Clock.Now().UTC()
	var assessResp struct {
		Assessment struct {
			ID string `json:"id"`
		} `json:"assessment"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{
		"title":               "PG Visibility Exam",
		"access_mode":         "public",
		"starts_at":           now.Add(-5 * time.Minute).Format(time.RFC3339),
		"ends_at":             now.Add(1 * time.Hour).Format(time.RFC3339),
		"during_assessment":   "none",
		"after_assessment":    "full_feedback",
		"late_policy":         "reject",
		"scoring_aggregation": "best_score",
		"max_submissions":     2,
	}), http.StatusCreated, &assessResp)
	aid := assessResp.Assessment.ID

	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/join", map[string]any{}), http.StatusOK, nil)
	_ = studentID

	var itemResp struct {
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/items", map[string]any{
		"problem_id": groupID,
		"ordinal":    1,
		"max_points": 50,
	}), http.StatusCreated, &itemResp)
	itemID := itemResp.Item.ID

	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/attempts", map[string]any{}), http.StatusCreated, nil)

	// An all-blank group finishes in the submission transaction. That response
	// must follow the same policy as a later evaluation read.
	var empty service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/items/"+itemID+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "1", "content": map[string]any{}},
	}), http.StatusCreated, &empty)
	if empty.Submission.EffectiveNormalizedScore != nil || empty.Evaluation.Verdict != nil || empty.Evaluation.AutoNormalizedScore != nil || empty.Evaluation.EffectiveNormalizedScore != nil {
		t.Fatalf("hidden zero disclosed when submitting: %+v", empty)
	}
	blank := waitForGroupEvalStatus(t, admin, empty.Evaluation.ID.String(), time.Second, gradereport.StatusCompleted)
	if blank.EffectiveNormalizedScore == nil || *blank.EffectiveNormalizedScore != 0 {
		t.Fatalf("unanswered assessment must be scored zero: %+v", blank)
	}

	// Submit all correct inside Assessment.
	var assessSub service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/items/"+itemID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m1": map[string]any{"selected_option_id": "opt_a"},
				"m2": map[string]any{"selected_option_ids": []string{"opt_1", "opt_2"}},
				"m3": map[string]any{"boolean_answer": true},
			},
		},
	}), http.StatusCreated, &assessSub)

	// Wait as admin for completion.
	adminEv := waitForGroupEvalStatus(t, admin, assessSub.Evaluation.ID.String(), 15*time.Second, gradereport.StatusCompleted)
	if adminEv.EffectiveNormalizedScore == nil || math.Abs(*adminEv.EffectiveNormalizedScore-1.0) > 1e-6 {
		t.Fatalf("expected 1.0 score as admin, got %v", adminEv.EffectiveNormalizedScore)
	}

	// Student sees redacted evaluation during assessment (during_assessment = none).
	var stuDuring struct {
		Evaluation service.EvaluationView `json:"evaluation"`
	}
	responseJSON(t, student.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+assessSub.Evaluation.ID.String(), nil), http.StatusOK, &stuDuring)
	if stuDuring.Evaluation.Verdict != nil || stuDuring.Evaluation.EffectiveNormalizedScore != nil {
		t.Fatalf("expected redacted top-level verdict/score during assessment, got %+v", stuDuring.Evaluation)
	}
	if len(stuDuring.Evaluation.MemberEvaluations) != 0 {
		t.Fatalf("hidden members leaked: %+v", stuDuring.Evaluation.MemberEvaluations)
	}

	// Close assessment -> student now sees full feedback including m2's explanation_md!
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/close", nil), http.StatusNoContent, nil)
	var stuAfter struct {
		Evaluation service.EvaluationView `json:"evaluation"`
	}
	responseJSON(t, student.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+assessSub.Evaluation.ID.String(), nil), http.StatusOK, &stuAfter)
	if stuAfter.Evaluation.Verdict == nil || *stuAfter.Evaluation.Verdict != gradereport.VerdictAccepted {
		t.Fatalf("expected Accepted after close, got %v", stuAfter.Evaluation.Verdict)
	}
	m2AfterObj, _ := stuAfter.Evaluation.MemberEvaluations[1].Report.Metrics["objective"].(map[string]any)
	if m2AfterObj["feedback_revealed"] != true || m2AfterObj["explanation_md"] != "M2 explanation hidden in practice" {
		t.Fatalf("expected m2 explanation revealed after close, got %+v", m2AfterObj)
	}

	// Verify gradebook scaled points (1.0 * 50 = 50).
	var gb struct {
		Scores []struct {
			UserID          string  `json:"user_id"`
			EffectivePoints float64 `json:"effective_points"`
		} `json:"scores"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/assessments/"+aid+"/gradebook", nil), http.StatusOK, &gb)
	if len(gb.Scores) != 1 || math.Abs(gb.Scores[0].EffectivePoints-50) > 1e-6 {
		t.Fatalf("expected gradebook points 50, got %+v", gb.Scores)
	}
}

func TestPanel_ProblemGroup_Heterogeneous_Objective_OICoding_AndSubjective_ProgressiveSSE(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	pluginsDir := t.TempDir()
	installOICodingPluginPackage(t, pluginsDir)

	gj, err := fakegojudge.Start("")
	if err != nil {
		t.Fatalf("start fake go-judge: %v", err)
	}
	t.Cleanup(func() { _ = gj.Close() })
	execState := &oiFakeExecState{}
	gj.SetExecHandler(execState.handler())

	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "pg-hetero-node"
		cfg.EnabledPlugins = []string{"builtin.objective", "builtin.subjective", oi_coding.PluginID}
		cfg.PluginsDir = pluginsDir
		cfg.GoJudgeAddr = gj.Addr()
		cfg.DataDir = filepath.Join(h.StorageDir, "datasets")
		cfg.BlobsDir = filepath.Join(h.StorageDir, "blobs")
		cfg.StagingDir = filepath.Join(h.StorageDir, "staging")
		cfg.Capabilities = []string{"lang:c", "lang:cpp", "lang:python3"}
		cfg.PoolCapacity = pool.Capacity{
			LightweightSlots:       4,
			IsolatedSingleSlots:    2,
			IsolatedSingleMemoryMB: 4096,
		}
	})

	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerPGPluginManifest(t, admin, builtinmanifests.ObjectiveJSON())
	registerPGPluginManifest(t, admin, builtinmanifests.SubjectiveJSON())
	registerOICodingManifest(t, admin)

	// Wait until node advertises plugin.oi_coding + lang:cpp.
	waitEventually(t, 10*time.Second, func() bool {
		resp := admin.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
		defer resp.Body.Close()
		var summary struct {
			OnlineNodeCount int      `json:"online_node_count"`
			Capabilities    []string `json:"capabilities"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&summary); err != nil {
			return false
		}
		if summary.OnlineNodeCount < 1 {
			return false
		}
		for _, c := range summary.Capabilities {
			if strings.HasPrefix(c, "plugin:plugin.oi_coding") {
				return true
			}
		}
		return false
	})

	// 1. Publish atomic Objective (30 pts), Subjective Problem (60 pts), and OI Coding (70 pts).
	objID, objRev, _ := createAndPublishAtomicProblem(t, admin, "Hetero Objective", "public", "builtin.objective", sampleValidObjectiveSingleConfig())
	saID, saRev, _ := createAndPublishAtomicProblem(t, admin, "Hetero Subjective Problem", "public", "builtin.subjective", sampleValidSubjectiveConfig())

	var oiCreated struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Hetero OI Coding",
		"statement_md":   "Echo output.",
		"visibility":     "public",
		"plugin_id":      oi_coding.PluginID,
		"plugin_version": oi_coding.PluginVersion,
		"draft_config": map[string]any{
			"judge_mode":        "standard",
			"allowed_languages": []string{"cpp"},
			"time_limit_ms":     1000,
			"memory_limit_mb":   256,
			"checker":           map[string]any{"kind": "token_ignore_ws"},
			"cases": []map[string]any{
				{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "points": 100},
			},
		},
	}), http.StatusCreated, &oiCreated)
	uploadOIDataset(t, h, admin, oiCreated.Problem.ID, map[string]string{
		"dataset.json": `{"cases":[{"points":100}]}`,
		"cases/1.in":   "case1",
		"cases/1.out":  "OK:case1\n",
	})
	var oiDetail struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+oiCreated.Problem.ID, nil), http.StatusOK, &oiDetail)
	var oiPub struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	responseJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+oiCreated.Problem.ID+"/publish", map[string]any{
		"expected_draft_version": oiDetail.Problem.DraftVersion,
	}), http.StatusCreated, &oiPub)

	// 2. Heterogeneous Group A: Objective (30 pts) + OI Coding (70 pts) => staged_dag + single_shot + progressive SSE!
	groupOI, _ := createAndPublishProblemGroup(t, admin, "Lab: Objective + OI Coding", "Shared lab material.", "public", []map[string]any{
		{"member_id": "m_obj", "source_problem_id": objID, "pinned_source_revision_id": objRev, "points": 30},
		{"member_id": "m_oi", "source_problem_id": oiCreated.Problem.ID, "pinned_source_revision_id": oiPub.Revision.ID, "points": 70},
	})

	createPGTestUser(t, admin, "pg_hetero_stu", "student", "Password123!")
	student := h.Login(t, "pg_hetero_stu", "Password123!")

	var subOI service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupOI+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m_obj": map[string]any{"selected_option_id": "opt_a"},
				"m_oi":  map[string]any{"language": "cpp", "source_code": "int main(){return 0;}"},
			},
		},
	}), http.StatusCreated, &subOI)

	// Consume SSE stream until terminal Completed frame and verify progressive frames were delivered.
	sseCtx, sseCancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer sseCancel()
	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, h.BaseURL()+"/api/v1/evaluations/"+subOI.Evaluation.ID.String()+"/events", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(student.SessionCookie)
	sseResp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("SSE request failed: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status: %d", sseResp.StatusCode)
	}

	var frames []service.EvaluationView
	scanner := bufio.NewScanner(sseResp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		var env struct {
			Evaluation service.EvaluationView `json:"evaluation"`
		}
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &env); err != nil {
			t.Fatalf("decode SSE frame: %v", err)
		}
		frames = append(frames, env.Evaluation)
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		t.Fatalf("SSE scan error: %v", err)
	}
	if len(frames) == 0 {
		t.Fatal("expected at least 1 SSE frame")
	}
	finalOI := frames[len(frames)-1]
	if finalOI.Status != gradereport.StatusCompleted || finalOI.Verdict == nil || *finalOI.Verdict != gradereport.VerdictAccepted {
		t.Fatalf("expected final Completed/Accepted, got status=%s verdict=%v", finalOI.Status, finalOI.Verdict)
	}
	if finalOI.EffectiveNormalizedScore == nil || math.Abs(*finalOI.EffectiveNormalizedScore-1.0) > 1e-6 {
		t.Fatalf("expected final score 1.0, got %v", finalOI.EffectiveNormalizedScore)
	}
	if len(finalOI.MemberEvaluations) != 2 {
		t.Fatalf("expected 2 member_evaluations, got %d", len(finalOI.MemberEvaluations))
	}
	if finalOI.MemberEvaluations[0].Status != gradereport.StatusCompleted || finalOI.MemberEvaluations[1].Status != gradereport.StatusCompleted {
		t.Fatalf("expected both members Completed, got %+v", finalOI.MemberEvaluations)
	}

	// Practice keeps earned points on the automatic portion only.
	groupSA, _ := createAndPublishProblemGroup(t, admin, "Quiz: Objective + Essay", "Read and answer.", "public", []map[string]any{
		{"member_id": "m_obj", "source_problem_id": objID, "pinned_source_revision_id": objRev, "points": 40},
		{"member_id": "m_sa", "source_problem_id": saID, "pinned_source_revision_id": saRev, "points": 60},
	})

	var subSA service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+groupSA+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content": map[string]any{
				"m_obj": map[string]any{"selected_option_id": "opt_a"},
				"m_sa":  map[string]any{"text": "My detailed response."},
			},
		},
	}), http.StatusCreated, &subSA)

	evSA := waitForGroupEvalStatus(t, student, subSA.Evaluation.ID.String(), 15*time.Second, gradereport.StatusAwaitingReview, gradereport.StatusCompleted)
	if evSA.Status != gradereport.StatusCompleted || evSA.EffectiveNormalizedScore != nil || evSA.AutoNormalizedScore != nil {
		t.Fatalf("mixed practice must finish without a whole-group score: %+v", evSA)
	}
	if len(evSA.MemberEvaluations) != 2 {
		t.Fatalf("expected 2 member evaluations, got %d", len(evSA.MemberEvaluations))
	}
	if evSA.MemberEvaluations[0].Status != gradereport.StatusCompleted || evSA.MemberEvaluations[0].EarnedPoints == nil || math.Abs(*evSA.MemberEvaluations[0].EarnedPoints-40) > 1e-6 {
		t.Fatalf("expected m_obj Completed with 40/40 immediately, got %+v", evSA.MemberEvaluations[0])
	}
	essay := evSA.MemberEvaluations[1]
	if essay.Status != gradereport.StatusCompleted || essay.Verdict == nil || *essay.Verdict != gradereport.VerdictSelfCheck || essay.EarnedPoints != nil || essay.Report == nil || essay.Report.SelfCheck == nil {
		t.Fatalf("expected unscored self-check feedback: %+v", essay)
	}

	// History must not present a mixed submission as wholly unscored or as 100%.
	var practice struct {
		Submissions []service.SubmissionView `json:"submissions"`
	}
	responseJSON(t, student.DoJSON(t, http.MethodGet, "/api/v1/submissions?verdict=SelfCheck&problem_id="+groupSA, nil), http.StatusOK, &practice)
	if len(practice.Submissions) != 1 || practice.Submissions[0].ID != subSA.Submission.ID {
		t.Fatalf("mixed practice missing from history: %+v", practice)
	}
	if score := practice.Submissions[0].ScoredPortion; score == nil || score.Earned != 40 || score.Maximum != 40 || score.SelfCheck != 60 {
		t.Fatalf("mixed practice score: %+v", score)
	}
	pure, _ := createAndPublishProblemGroup(t, admin, "Independent practice", "", "public", []map[string]any{
		{"member_id": "essay", "source_problem_id": saID, "pinned_source_revision_id": saRev, "points": 10},
	})
	practicePath := "/api/v1/problems/" + pure + "/submissions"
	responseJSON(t, student.DoJSON(t, http.MethodPost, practicePath, map[string]any{
		"answer_payload": map[string]any{"schema_version": "1", "content": map[string]any{}},
	}), http.StatusBadRequest, nil)
	var written service.CreateSubmissionResult
	responseJSON(t, student.DoJSON(t, http.MethodPost, practicePath, map[string]any{
		"answer_payload": map[string]any{"schema_version": "1", "content": map[string]any{
			"essay": map[string]any{"text": "My detailed response."},
		}},
	}), http.StatusCreated, &written)
	for _, id := range []string{written.Evaluation.ID.String(), rejudgeSubmission(t, admin, written.Submission.ID, nil).ID.String()} {
		result := waitForGroupEvalStatus(t, student, id, 5*time.Second, gradereport.StatusCompleted)
		if sub := getAssessmentSubmission(t, student, written.Submission.ID.String()); sub.ScoredPortion != nil {
			t.Fatalf("pure self-check must not include a score: %+v", sub.ScoredPortion)
		}
		if result.Verdict == nil || *result.Verdict != gradereport.VerdictSelfCheck || result.EffectiveNormalizedScore != nil || len(result.MemberEvaluations) != 1 || result.MemberEvaluations[0].EarnedPoints != nil || result.MemberEvaluations[0].Report.SelfCheck == nil {
			t.Fatalf("practice essay counted as zero: %+v", result)
		}
	}
}
