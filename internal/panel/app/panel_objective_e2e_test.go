package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/store"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/testkit"
)

func registerRealObjectiveManifest(t *testing.T, admin *testkit.CookieClient) {
	t.Helper()
	var manifestObj map[string]any
	if err := json.Unmarshal(objective.ManifestJSON(), &manifestObj); err != nil {
		t.Fatalf("unmarshal builtin.objective manifest: %v", err)
	}
	r := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": manifestObj,
	})
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("register builtin.objective manifest failed: status=%d", r.StatusCode)
	}
}

func TestPanel_ObjectiveEndToEnd_FreePractice_RealJudgeNode(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Import instructor + two students.
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "inst_obj", "email": "inst_obj@simulsys.local", "display_name": "Inst Obj", "password": "InstPass123!", "global_role": "instructor"},
			{"username": "stu_owner", "email": "stu_owner@simulsys.local", "display_name": "Stu Owner", "password": "StuPass123!", "global_role": "student"},
			{"username": "stu_other", "email": "stu_other@simulsys.local", "display_name": "Stu Other", "password": "StuPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import users failed: %d", imp.StatusCode)
	}

	inst := h.Login(t, "inst_obj", "InstPass123!")
	stuOwner := h.Login(t, "stu_owner", "StuPass123!")
	stuOther := h.Login(t, "stu_other", "StuPass123!")

	// 1. Register builtin.objective manifest on Panel & start real Judge Node with builtin.objective explicitly enabled.
	registerRealObjectiveManifest(t, admin)
	node := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "real-objective-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	})

	// 2. Create public objective problem with invalid semantic config (answer_key not in options) -> ValidateProblem rejects!
	createBad := inst.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Objective Quiz E2E",
		"statement_md":   "# Quiz",
		"visibility":     "public",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config": map[string]any{
			"items": []map[string]any{
				{
					"item_id":    "q1",
					"kind":       "single_choice",
					"prompt":     "Broken choice",
					"options":    []string{"A", "B"},
					"points":     10,
					"answer_key": "Z", // not in options!
				},
			},
		},
	})
	var badProbBody struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(createBad.Body).Decode(&badProbBody)
	createBad.Body.Close()
	if createBad.StatusCode != http.StatusCreated {
		t.Fatalf("create problem failed: %d", createBad.StatusCode)
	}
	probID := badProbBody.Problem.ID

	pubBad := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	badCode := decodeErrCode(t, pubBad)
	pubBad.Body.Close()
	if pubBad.StatusCode != http.StatusBadRequest || badCode != httpapi.CodeProblemConfigInvalid {
		t.Fatalf("expected 400 PROBLEM_CONFIG_INVALID from real Judge Node ValidateProblem, got %d %s", pubBad.StatusCode, badCode)
	}

	// 3. Fix draft with single_choice, multi_choice (partial_credit=true), fill_blank (case_insensitive=true),
	// plus one hidden and one after_close item to verify free-practice visibility filtering!
	validConfig := map[string]any{
		"items": []map[string]any{
			{
				"item_id":    "q1",
				"kind":       "single_choice",
				"prompt":     "2 + 2 = ?",
				"options":    []string{"3", "4", "5"},
				"points":     10,
				"visibility": "public",
				"answer_key": "4",
			},
			{
				"item_id":       "q2",
				"kind":          "multi_choice",
				"prompt":        "Select primes",
				"options":       []string{"2", "3", "4", "5"},
				"points":        15,
				"partial_credit": true,
				"visibility":    "public",
				"answer_key":    []string{"2", "3", "5"},
			},
			{
				"item_id":          "q3",
				"kind":             "fill_blank",
				"prompt":           "Capital of France",
				"points":           5,
				"case_insensitive": true,
				"visibility":       "hidden",
				"answer_key":       "Paris",
			},
			{
				"item_id":    "q4",
				"kind":       "fill_blank",
				"prompt":     "After-close item",
				"points":     10,
				"visibility": "after_close",
				"answer_key": "Go",
			},
		},
	}
	patchResp := inst.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+probID, map[string]any{
		"draft_config": validConfig,
	})
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK {
		t.Fatalf("patch draft failed: %d", patchResp.StatusCode)
	}

	// Publish Revision #1 via real Judge Node ValidateProblem!
	pub1 := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	var pub1Body struct {
		Revision struct {
			ID         string `json:"id"`
			RevisionNo int    `json:"revision_no"`
		} `json:"revision"`
	}
	_ = json.NewDecoder(pub1.Body).Decode(&pub1Body)
	pub1.Body.Close()
	if pub1.StatusCode != http.StatusCreated || pub1Body.Revision.RevisionNo != 1 {
		t.Fatalf("publish rev1 failed: status=%d body=%+v", pub1.StatusCode, pub1Body)
	}
	rev1ID := pub1Body.Revision.ID

	// 4. Student reads public problem detail -> x-student-visible MUST strip items[].answer_key!
	stuProb := stuOwner.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID, nil)
	var stuProbBody map[string]any
	_ = json.NewDecoder(stuProb.Body).Decode(&stuProbBody)
	stuProb.Body.Close()
	if stuProb.StatusCode != http.StatusOK {
		t.Fatalf("student get public problem failed: %d", stuProb.StatusCode)
	}
	pubCfg := stuProbBody["problem"].(map[string]any)["latest_revision"].(map[string]any)["public_problem_config"].(map[string]any)
	for i, rawItem := range pubCfg["items"].([]any) {
		m := rawItem.(map[string]any)
		if _, leaked := m["answer_key"]; leaked {
			t.Fatalf("SECURITY VIOLATION: items[%d].answer_key leaked to student: %+v", i, m)
		}
	}

	// 5. Invalid Answer Payload rejected 400 VALIDATION_ERROR by Panel answer_payload_schema!
	badSub := stuOwner.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "v1",
			"content": map[string]any{
				"q1": 9999, // invalid: must be string or string[]
			},
			"attachments": []any{},
		},
	})
	badSubCode := decodeErrCode(t, badSub)
	badSub.Body.Close()
	if badSub.StatusCode != http.StatusBadRequest || badSubCode != httpapi.CodeValidationError {
		t.Fatalf("expected 400 VALIDATION_ERROR for bad answer_payload, got %d %s", badSub.StatusCode, badSubCode)
	}

	// 6. Valid free-practice Submission -> 201 Created, eval_seq=1, active_evaluation_id set immediately!
	// q1="4" (10/10), q2=["2","3"] (10/15 partial), q3="  paris " (5/5), q4 omitted (0/10) => 25 / 40 = 0.625 Partial!
	subResp := stuOwner.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "v1",
			"content": map[string]any{
				"q1": "4",
				"q2": []string{"2", "3"},
				"q3": "  paris  ",
			},
			"attachments": []any{},
		},
	})
	var subBody struct {
		Submission struct {
			ID                  string  `json:"id"`
			ProblemRevisionID   string  `json:"problem_revision_id"`
			AssessmentID        *string `json:"assessment_id"`
			AssessmentAttemptID *string `json:"assessment_attempt_id"`
			ActiveEvaluationID  *string `json:"active_evaluation_id"`
		} `json:"submission"`
		Evaluation struct {
			ID      string  `json:"id"`
			EvalSeq int     `json:"eval_seq"`
			Status  string  `json:"status"`
			Verdict *string `json:"verdict"`
		} `json:"evaluation"`
	}
	_ = json.NewDecoder(subResp.Body).Decode(&subBody)
	subResp.Body.Close()
	if subResp.StatusCode != http.StatusCreated {
		t.Fatalf("create submission failed: %d body=%+v", subResp.StatusCode, subBody)
	}
	if subBody.Submission.ProblemRevisionID != rev1ID {
		t.Fatalf("submission bound to rev %s, want %s", subBody.Submission.ProblemRevisionID, rev1ID)
	}
	if subBody.Submission.AssessmentID != nil || subBody.Submission.AssessmentAttemptID != nil {
		t.Fatalf("free practice submission must have assessment_id=null and assessment_attempt_id=null")
	}
	if subBody.Evaluation.EvalSeq != 1 || subBody.Submission.ActiveEvaluationID == nil || *subBody.Submission.ActiveEvaluationID != subBody.Evaluation.ID {
		t.Fatalf("expected eval_seq=1 and active_evaluation_id=%s, got %+v", subBody.Evaluation.ID, subBody)
	}
	if subBody.Evaluation.Verdict != nil {
		t.Fatalf("initial Pending evaluation must have verdict=null, got %v", *subBody.Evaluation.Verdict)
	}

	subID := subBody.Submission.ID
	evalID := subBody.Evaluation.ID

	// 7. Wait for real Judge Node 1-RTT EvaluateSingleShot completion and verify Grade Report & projection!
	var finalEval struct {
		Evaluation struct {
			ID                       string                   `json:"id"`
			Status                   string                   `json:"status"`
			Verdict                  *string                  `json:"verdict"`
			EffectiveNormalizedScore *float64                 `json:"effective_normalized_score"`
			Report                   *gradereport.GradeReport `json:"report"`
		} `json:"evaluation"`
	}
	waitEventually(t, 10*time.Second, func() bool {
		r := stuOwner.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			return false
		}
		_ = json.NewDecoder(r.Body).Decode(&finalEval)
		return finalEval.Evaluation.Status == gradereport.StatusCompleted
	})

	if finalEval.Evaluation.Verdict == nil || *finalEval.Evaluation.Verdict != gradereport.VerdictPartial {
		t.Fatalf("expected Partial verdict, got %+v", finalEval.Evaluation.Verdict)
	}
	if finalEval.Evaluation.EffectiveNormalizedScore == nil || math.Abs(*finalEval.Evaluation.EffectiveNormalizedScore-0.625) > 1e-6 {
		t.Fatalf("expected normalized_score=0.625, got %v", finalEval.Evaluation.EffectiveNormalizedScore)
	}

	// Verify Judge Node released retransmit cache & Credit slots after WorkUnitAck(ACCEPTED)!
	waitEventually(t, 5*time.Second, func() bool {
		return node.Node.Runner().UnackedCount() == 0 && node.Node.Pool().InflightCount() == 0
	})

	// Verify Student free-practice report ONLY includes public Case Runs & Score Items (q1, q2), NEVER hidden (q3) or after_close (q4)!
	if finalEval.Evaluation.Report == nil || len(finalEval.Evaluation.Report.Stages) != 1 {
		t.Fatalf("expected single_shot stage in student report, got %+v", finalEval.Evaluation.Report)
	}
	if gotCases := finalEval.Evaluation.Report.Stages[0].CaseRuns; len(gotCases) != 2 {
		t.Fatalf("free practice student MUST only see 2 public case runs (no hidden/after_close), got %+v", gotCases)
	}
	if gotItems := finalEval.Evaluation.Report.ScoreItems; len(gotItems) != 2 {
		t.Fatalf("free practice student MUST only see 2 public score items, got %+v", gotItems)
	}

	// Problem Maintainer sees ALL 4 items (public + hidden + after_close)!
	maintEvalResp := inst.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+evalID, nil)
	var maintEval struct {
		Evaluation struct {
			Report *gradereport.GradeReport `json:"report"`
		} `json:"evaluation"`
	}
	_ = json.NewDecoder(maintEvalResp.Body).Decode(&maintEval)
	maintEvalResp.Body.Close()
	if maintEvalResp.StatusCode != http.StatusOK || len(maintEval.Evaluation.Report.Stages[0].CaseRuns) != 4 {
		t.Fatalf("expected maintainer to see all 4 case runs, status=%d got=%+v", maintEvalResp.StatusCode, maintEval.Evaluation.Report)
	}

	// Verify Submission same-tx effective score projection matches!
	subGet := stuOwner.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+subID, nil)
	var subGetBody struct {
		Submission struct {
			EffectiveStatus          string   `json:"effective_status"`
			EffectiveVerdict         *string  `json:"effective_verdict"`
			EffectiveNormalizedScore *float64 `json:"effective_normalized_score"`
		} `json:"submission"`
	}
	_ = json.NewDecoder(subGet.Body).Decode(&subGetBody)
	subGet.Body.Close()
	if subGet.StatusCode != http.StatusOK ||
		subGetBody.Submission.EffectiveStatus != gradereport.StatusCompleted ||
		subGetBody.Submission.EffectiveVerdict == nil || *subGetBody.Submission.EffectiveVerdict != gradereport.VerdictPartial ||
		subGetBody.Submission.EffectiveNormalizedScore == nil || math.Abs(*subGetBody.Submission.EffectiveNormalizedScore-0.625) > 1e-6 {
		t.Fatalf("unexpected submission effective projection: status=%d body=%+v", subGet.StatusCode, subGetBody)
	}

	// 8. Other Student CANNOT access stuOwner's submission or evaluation (403 FORBIDDEN)!
	for _, path := range []string{
		"/api/v1/submissions/" + subID,
		"/api/v1/submissions/" + subID + "/evaluations",
		"/api/v1/evaluations/" + evalID,
	} {
		r := stuOther.DoJSON(t, http.MethodGet, path, nil)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 FORBIDDEN for other student on %s, got %d", path, r.StatusCode)
		}
	}

	// 9. Problem Revision #1 referenced by Submission CANNOT be hard-deleted (409 REVISION_IN_USE)!
	delRev := inst.DoJSON(t, http.MethodDelete, "/api/v1/problems/"+probID+"/revisions/"+rev1ID, nil)
	delCode := decodeErrCode(t, delRev)
	delRev.Body.Close()
	if delRev.StatusCode != http.StatusConflict || delCode != httpapi.CodeRevisionInUse {
		t.Fatalf("expected 409 REVISION_IN_USE deleting submitted revision, got %d %s", delRev.StatusCode, delCode)
	}

	// Soft-archiving a referenced revision still succeeds cleanly.
	archRev := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/revisions/"+rev1ID+"/archive", nil)
	archRev.Body.Close()
	if archRev.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 archiving referenced revision, got %d", archRev.StatusCode)
	}

	// 10. Publishing Revision #2 never mutates original Submission's permanent Problem Revision binding.
	pub2 := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil)
	pub2.Body.Close()
	if pub2.StatusCode != http.StatusCreated {
		t.Fatalf("publish rev2 failed: %d", pub2.StatusCode)
	}
	subCheck := stuOwner.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+subID, nil)
	var subCheckBody struct {
		Submission struct {
			ProblemRevisionID string `json:"problem_revision_id"`
		} `json:"submission"`
	}
	_ = json.NewDecoder(subCheck.Body).Decode(&subCheckBody)
	subCheck.Body.Close()
	if subCheck.StatusCode != http.StatusOK || subCheckBody.Submission.ProblemRevisionID != rev1ID {
		t.Fatalf("submission MUST remain permanently bound to rev1 %s, got %s", rev1ID, subCheckBody.Submission.ProblemRevisionID)
	}

	// 11. Student CANNOT submit to a private problem (403 FORBIDDEN).
	privResp := inst.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Private Quiz",
		"visibility":     "private",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   validObjectiveDraftConfig("4"),
	})
	var privOut struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(privResp.Body).Decode(&privOut)
	privResp.Body.Close()
	privPub := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+privOut.Problem.ID+"/publish", nil)
	privPub.Body.Close()
	if privPub.StatusCode != http.StatusCreated {
		t.Fatalf("publish private problem failed: %d", privPub.StatusCode)
	}
	privSub := stuOwner.DoJSON(t, http.MethodPost, "/api/v1/problems/"+privOut.Problem.ID+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"q1": "4"}, "attachments": []any{}},
	})
	privSub.Body.Close()
	if privSub.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 FORBIDDEN for student submitting to private problem, got %d", privSub.StatusCode)
	}
}

func TestPanel_Scheduler_CommitBeforeAck_ScopedWorkUnitToken_DualOutputInvariants_AndArtifactVisibility(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "inst_sc", "email": "inst_sc@simulsys.local", "display_name": "Inst SC", "password": "InstPass123!", "global_role": "instructor"},
			{"username": "stu_sc1", "email": "stu_sc1@simulsys.local", "display_name": "Stu SC1", "password": "StuPass123!", "global_role": "student"},
			{"username": "stu_sc2", "email": "stu_sc2@simulsys.local", "display_name": "Stu SC2", "password": "StuPass123!", "global_role": "student"},
		},
	})
	imp.Body.Close()
	inst := h.Login(t, "inst_sc", "InstPass123!")
	stu1 := h.Login(t, "stu_sc1", "StuPass123!")
	stu2 := h.Login(t, "stu_sc2", "StuPass123!")

	registerRealObjectiveManifest(t, admin)

	// Create Problem A (public) with Dataset A and Problem B (private) with Dataset B.
	createProb := func(title, vis string) string {
		r := inst.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
			"title":          title,
			"visibility":     vis,
			"plugin_id":      "builtin.objective",
			"plugin_version": "1.0.0",
			"draft_config":   validObjectiveDraftConfig("4"),
		})
		var out struct {
			Problem struct {
				ID string `json:"id"`
			} `json:"problem"`
		}
		_ = json.NewDecoder(r.Body).Decode(&out)
		r.Body.Close()
		return out.Problem.ID
	}
	uploadDS := func(probID string, files map[string]string) string {
		resp := doRawDataReq(t, http.MethodPost, h.BaseURL()+"/api/v1/problems/"+probID+"/dataset", buildTestTar(t, files), map[string]string{
			httpapi.CSRFHeaderName: inst.CSRFToken,
			"Content-Type":         "application/x-tar",
		}, []*http.Cookie{inst.SessionCookie, inst.CSRFCookie})
		var out struct {
			DatasetDigest string `json:"dataset_digest"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&out)
		resp.Body.Close()
		return out.DatasetDigest
	}

	probA := createProb("Scoped Data Quiz A", "public")
	probB := createProb("Other Quiz B", "private")
	digestA := uploadDS(probA, map[string]string{"data.txt": "dataset-A"})
	digestB := uploadDS(probB, map[string]string{"secret.txt": "dataset-B"})

	var (
		mu              sync.Mutex
		mode            = "artifacts_and_commit_check"
		ackCh           = make(chan *simulsysv1.WorkUnitAck, 8)
		lastCompleted   *simulsysv1.WorkUnitCompleted
		pubArtSHA       string
		hidArtSHA       string
		afterArtSHA     string
		commitVerified  bool
		commitCheckErr  string
	)

	var faultNode *testkit.FaultInjectingNode
	faultNode = h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:     "fault-scheduler-node",
		Capabilities: []string{"plugin:builtin.objective@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{
			{
				PluginId:         "builtin.objective",
				Version:          "1.0.0",
				PluginApiVersion: "v1",
				ExecutionMode:    "single_shot",
				CircuitState:     "closed",
			},
		},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{
				ValidationRequestId: req.GetValidationRequestId(),
				Valid:               true,
			}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) {
			mu.Lock()
			curMode := mode
			mu.Unlock()

			// Verify Write-Ahead DB persistence ALREADY happened BEFORE DispatchWorkUnit arrived!
			var wuStatus string
			var evalStatus string
			if err := h.DB.Pool.QueryRow(context.Background(), `SELECT status FROM work_units WHERE id = $1`, uuid.MustParse(req.GetWorkUnitId())).Scan(&wuStatus); err != nil || wuStatus != store.WorkUnitStatusDispatched {
				t.Errorf("Write-Ahead violated: expected work_unit Dispatched before DispatchWorkUnit, status=%q err=%v", wuStatus, err)
			}
			if err := h.DB.Pool.QueryRow(context.Background(), `SELECT status FROM evaluations WHERE id = $1`, uuid.MustParse(req.GetEvaluationId())).Scan(&evalStatus); err != nil || evalStatus != gradereport.StatusRunning {
				t.Errorf("Write-Ahead violated: expected evaluation Running before DispatchWorkUnit, status=%q err=%v", evalStatus, err)
			}

			// Verify scoped sim_data_* token allows datasetA and DENIES cross-problem datasetB!
			okResp := doRawDataReq(t, http.MethodGet, req.GetDataBaseUrl()+"/data/v1/datasets/"+digestA+"/manifest", nil, map[string]string{
				"Authorization": "Bearer " + req.GetDataAccessToken(),
			}, nil)
			okResp.Body.Close()
			if okResp.StatusCode != http.StatusOK {
				t.Errorf("scoped WorkUnit token failed on target datasetA: %d", okResp.StatusCode)
			}
			denyResp := doRawDataReq(t, http.MethodGet, req.GetDataBaseUrl()+"/data/v1/datasets/"+digestB+"/manifest", nil, map[string]string{
				"Authorization": "Bearer " + req.GetDataAccessToken(),
			}, nil)
			denyResp.Body.Close()
			if denyResp.StatusCode != http.StatusForbidden {
				t.Errorf("scoped WorkUnit token MUST be denied 403 on cross-problem datasetB, got %d", denyResp.StatusCode)
			}

			if curMode == "invalid_graded_verdict" {
				// Emit illegal automatic top-level verdict "Graded" -> Panel MUST reject as Failed (SystemError) and still ACK(ACCEPTED)!
				comp := &simulsysv1.WorkUnitCompleted{
					LeaseId:         req.GetLeaseId(),
					SeqNo:           1,
					WorkUnitId:      req.GetWorkUnitId(),
					AttemptNo:       req.GetAttemptNo(),
					Succeeded:       true,
					CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
					UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
					GradeReportJson: []byte(`{"verdict":"Graded","normalized_score":1.0}`),
				}
				_ = faultNode.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Completed{Completed: comp}})
				return
			}

			// Upload 3 report artifacts (public, hidden, after_close) using the scoped WorkUnit token!
			uploadArt := func(body []byte) string {
				sha := testSHA256(body)
				r := doRawDataReq(t, http.MethodPut, req.GetDataBaseUrl()+"/data/v1/nodes/"+faultNode.NodeID().String()+"/blobs/"+sha, body, map[string]string{
					"Authorization": "Bearer " + req.GetDataAccessToken(),
					"Content-Type":  "text/plain",
				}, nil)
				r.Body.Close()
				if r.StatusCode != http.StatusCreated && r.StatusCode != http.StatusOK {
					t.Errorf("node artifact upload failed: %d", r.StatusCode)
				}
				return sha
			}
			pSHA := uploadArt([]byte("public-artifact-body"))
			hSHA := uploadArt([]byte("hidden-artifact-body"))
			aSHA := uploadArt([]byte("after-close-artifact-body"))

			mu.Lock()
			pubArtSHA, hidArtSHA, afterArtSHA = pSHA, hSHA, aSHA
			mu.Unlock()

			repJSON, _ := json.Marshal(map[string]any{
				"verdict":          "Accepted",
				"normalized_score": 1.0,
				"raw_score":        10,
				"raw_max_score":    10,
				"summary":          "ok with artifacts",
				"artifacts": []map[string]any{
					{"artifact_id": "a1", "name": "pub.txt", "sha256": pSHA, "size_bytes": 20, "visibility": "public"},
					{"artifact_id": "a2", "name": "hid.txt", "sha256": hSHA, "size_bytes": 20, "visibility": "hidden"},
					{"artifact_id": "a3", "name": "acl.txt", "sha256": aSHA, "size_bytes": 25, "visibility": "after_close"},
				},
			})

			comp := &simulsysv1.WorkUnitCompleted{
				LeaseId:         req.GetLeaseId(),
				SeqNo:           1,
				WorkUnitId:      req.GetWorkUnitId(),
				AttemptNo:       req.GetAttemptNo(),
				Succeeded:       true,
				CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
				UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
				GradeReportJson: repJSON,
				ExportedArtifacts: []*simulsysv1.ArtifactRef{
					{ArtifactId: "a1", Name: "pub.txt", Sha256: pSHA, SizeBytes: 20, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT, Visibility: simulsysv1.Visibility_VISIBILITY_PUBLIC},
					{ArtifactId: "a2", Name: "hid.txt", Sha256: hSHA, SizeBytes: 20, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT, Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN},
					{ArtifactId: "a3", Name: "acl.txt", Sha256: aSHA, SizeBytes: 25, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT, Visibility: simulsysv1.Visibility_VISIBILITY_AFTER_CLOSE},
				},
			}
			mu.Lock()
			lastCompleted = comp
			mu.Unlock()
			_ = faultNode.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Completed{Completed: comp}})
		},
		OnWorkUnitAck: func(ack *simulsysv1.WorkUnitAck) {
			// Commit-Before-ACK Hard Invariant: the instant WorkUnitAck(ACCEPTED) arrives,
			// work_units, blob_references, evaluations, evaluation_reports, and submissions projection MUST already be committed!
			if ack.GetStatus() == simulsysv1.AckStatus_ACK_STATUS_ACCEPTED {
				mu.Lock()
				curMode := mode
				mu.Unlock()
				if curMode == "artifacts_and_commit_check" {
					var wuSt string
					var evalID uuid.UUID
					if err := h.DB.Pool.QueryRow(context.Background(), `SELECT status, evaluation_id FROM work_units WHERE lease_id = $1`, uuid.MustParse(ack.GetLeaseId())).Scan(&wuSt, &evalID); err != nil || wuSt != store.WorkUnitStatusSucceeded {
						mu.Lock()
						commitCheckErr = "work_unit not Succeeded before ACK"
						mu.Unlock()
					} else {
						var repCnt, refCnt int
						_ = h.DB.Pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM evaluation_reports WHERE evaluation_id = $1`, evalID).Scan(&repCnt)
						_ = h.DB.Pool.QueryRow(context.Background(), `SELECT COUNT(*) FROM blob_references WHERE owner_type = 'report_attachment' AND owner_id = $1`, evalID.String()).Scan(&refCnt)
						mu.Lock()
						if repCnt == 1 && refCnt == 3 {
							commitVerified = true
						} else {
							commitCheckErr = "evaluation_reports or blob_references not committed before ACK"
						}
						mu.Unlock()
					}
				}
			}
			ackCh <- ack
		},
	})

	// Publish Problem A.
	pubA := inst.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probA+"/publish", nil)
	pubA.Body.Close()
	if pubA.StatusCode != http.StatusCreated {
		t.Fatalf("publish probA failed: %d", pubA.StatusCode)
	}

	// Submit #1: check Write-Ahead, Scoped Token, Commit-Before-ACK, Idempotent Replay, and Artifact Visibility!
	sub1Resp := stu1.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probA+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"q1": "4"}, "attachments": []any{}},
	})
	var sub1Body struct {
		Submission struct {
			ID string `json:"id"`
		} `json:"submission"`
	}
	_ = json.NewDecoder(sub1Resp.Body).Decode(&sub1Body)
	sub1Resp.Body.Close()
	if sub1Resp.StatusCode != http.StatusCreated {
		t.Fatalf("sub1 failed: %d", sub1Resp.StatusCode)
	}

	select {
	case ack := <-ackCh:
		if ack.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_ACCEPTED {
			t.Fatalf("expected ACK_STATUS_ACCEPTED, got %v", ack.GetStatus())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WorkUnitAck(ACCEPTED)")
	}

	mu.Lock()
	if !commitVerified || commitCheckErr != "" {
		t.Fatalf("Commit-Before-ACK check failed: verified=%v err=%q", commitVerified, commitCheckErr)
	}
	replayComp := lastCompleted
	pSHA, hSHA, aSHA := pubArtSHA, hidArtSHA, afterArtSHA
	mu.Unlock()

	// Replay identical (lease_id, seq_no) -> MUST idempotently reply ACCEPTED (NOT STALE_LEASE)!
	_ = faultNode.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Completed{Completed: replayComp}})
	select {
	case ack2 := <-ackCh:
		if ack2.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_ACCEPTED {
			t.Fatalf("expected idempotent replay ACK_STATUS_ACCEPTED, got %v", ack2.GetStatus())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for replay WorkUnitAck(ACCEPTED)")
	}

	// Verify /data/v1/submissions/{sub1}/artifacts/{sha256} free-practice visibility!
	sub1ID := sub1Body.Submission.ID
	checkArt := func(c *testkit.CookieClient, sha string, wantStatus int) {
		t.Helper()
		r := doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/submissions/"+sub1ID+"/artifacts/"+sha, nil, nil, []*http.Cookie{c.SessionCookie})
		_, _ = io.ReadAll(r.Body)
		r.Body.Close()
		if r.StatusCode != wantStatus {
			t.Fatalf("artifact %s status=%d, want %d", sha[:8], r.StatusCode, wantStatus)
		}
	}
	checkArt(stu1, pSHA, http.StatusOK)        // Owner student: public allowed
	checkArt(stu1, hSHA, http.StatusForbidden) // Owner student: hidden DENIED
	checkArt(stu1, aSHA, http.StatusForbidden) // Owner student: after_close DENIED in free practice
	checkArt(stu2, pSHA, http.StatusForbidden) // Other student: even public DENIED
	checkArt(inst, pSHA, http.StatusOK)        // Problem Maintainer: public allowed
	checkArt(inst, hSHA, http.StatusOK)        // Problem Maintainer: hidden allowed
	checkArt(inst, aSHA, http.StatusOK)        // Problem Maintainer: after_close allowed

	// Submit #2: Panel-side dual output invariant rejection ("Graded" returned by auto plugin -> Failed SystemError + ACK ACCEPTED)!
	mu.Lock()
	mode = "invalid_graded_verdict"
	mu.Unlock()

	sub2Resp := stu1.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probA+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"q1": "4"}, "attachments": []any{}},
	})
	var sub2Body struct {
		Evaluation struct {
			ID string `json:"id"`
		} `json:"evaluation"`
	}
	_ = json.NewDecoder(sub2Resp.Body).Decode(&sub2Body)
	sub2Resp.Body.Close()

	select {
	case ack := <-ackCh:
		if ack.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_ACCEPTED {
			t.Fatalf("expected ACK_STATUS_ACCEPTED even after invalid plugin output -> Failed (SystemError), got %v", ack.GetStatus())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for WorkUnitAck(ACCEPTED) on invalid output")
	}

	// Verify Evaluation is Failed (SystemError) and diagnostics are redacted for Student vs full for Admin!
	stuEvalResp := stu1.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+sub2Body.Evaluation.ID, nil)
	var stuEval map[string]any
	_ = json.NewDecoder(stuEvalResp.Body).Decode(&stuEval)
	stuEvalResp.Body.Close()
	evObj := stuEval["evaluation"].(map[string]any)
	if evObj["status"] != gradereport.StatusFailed || evObj["verdict"] != gradereport.VerdictSystemError {
		t.Fatalf("expected Failed/SystemError on invalid plugin output, got %+v", evObj)
	}
	stuDiag := evObj["diagnostic_summary"].(map[string]any)
	if _, leaked := stuDiag["node_id"]; leaked {
		t.Fatalf("student diagnostic_summary MUST NOT leak node_id: %+v", stuDiag)
	}

	admEvalResp := admin.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+sub2Body.Evaluation.ID, nil)
	var admEval map[string]any
	_ = json.NewDecoder(admEvalResp.Body).Decode(&admEval)
	admEvalResp.Body.Close()
	admDiag := admEval["evaluation"].(map[string]any)["diagnostic_summary"].(map[string]any)
	if admDiag["error_category"] != "INVALID_PLUGIN_OUTPUT" || admDiag["node_id"] == "" {
		t.Fatalf("expected admin diagnostic_summary with INVALID_PLUGIN_OUTPUT and node_id, got %+v", admDiag)
	}
}

func TestPanel_NodeExplicitPluginGating_DisabledNodeNeverExecutesObjective(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)

	// Start a real Judge Node with EnabledPlugins = nil (builtin.objective is compiled in, MUST stay disabled!).
	disabledNode := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "disabled-objective-node"
		cfg.EnabledPlugins = nil
	})
	// Start a second real Judge Node that explicitly enables builtin.objective.
	enabledNode := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "enabled-objective-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	})

	// Create & publish a public objective problem as admin.
	r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Explicit Enable Routing",
		"visibility":     "public",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   validObjectiveDraftConfig("4"),
	})
	var pOut struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(r.Body).Decode(&pOut)
	r.Body.Close()

	pub := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+pOut.Problem.ID+"/publish", nil)
	pub.Body.Close()
	if pub.StatusCode != http.StatusCreated {
		t.Fatalf("publish failed: %d", pub.StatusCode)
	}

	subResp := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+pOut.Problem.ID+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"q1": "4"}, "attachments": []any{}},
	})
	var sOut struct {
		Evaluation struct {
			ID string `json:"id"`
		} `json:"evaluation"`
	}
	_ = json.NewDecoder(subResp.Body).Decode(&sOut)
	subResp.Body.Close()

	waitEventually(t, 10*time.Second, func() bool {
		var status string
		var nodeID *uuid.UUID
		if err := h.DB.Pool.QueryRow(context.Background(), `SELECT status, node_id FROM work_units WHERE evaluation_id = $1`, uuid.MustParse(sOut.Evaluation.ID)).Scan(&status, &nodeID); err != nil {
			return false
		}
		if status != store.WorkUnitStatusSucceeded || nodeID == nil {
			return false
		}
		if *nodeID == disabledNode.NodeID() {
			t.Errorf("work unit MUST NEVER be dispatched to node with disabled builtin.objective!")
		}
		return *nodeID == enabledNode.NodeID()
	})
}

var _ = bytes.NewReader
