package app_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/node/pool"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
	"simulsys/internal/testkit"
)

const probeStagedPluginID = "test.staged_probe"

func probeStagedManifest(version string) map[string]any {
	return map[string]any{
		"plugin_id":          probeStagedPluginID,
		"version":            version,
		"plugin_api_version": "v1",
		"execution_mode":     "staged_dag",
		"display_name":       "Staged DAG Probe",
		"base_capabilities":  []string{"plugin:" + probeStagedPluginID + "@^1.0"},
		"problem_config_schema": map[string]any{
			"$schema":  "https://json-schema.org/draft/2020-12/schema",
			"type":     "object",
			"required": []string{"expected"},
			"properties": map[string]any{
				"expected": map[string]any{"type": "string", "x-student-visible": false},
			},
		},
		"answer_payload_schema": map[string]any{
			"$schema":  "https://json-schema.org/draft/2020-12/schema",
			"type":     "object",
			"required": []string{"code"},
			"properties": map[string]any{
				"code": map[string]any{"type": "string"},
			},
		},
	}
}

// minimalStagedProbePlugin is a minimal testable staged_dag plugin running on a real Judge Node.
type minimalStagedProbePlugin struct {
	simulsysv1.UnimplementedProblemPluginServiceServer
}

func (p *minimalStagedProbePlugin) PluginID() string           { return probeStagedPluginID }
func (p *minimalStagedProbePlugin) Version() string            { return "1.0.0" }
func (p *minimalStagedProbePlugin) PluginAPIVersion() string   { return "v1" }
func (p *minimalStagedProbePlugin) ExecutionMode() string      { return "staged_dag" }
func (p *minimalStagedProbePlugin) BaseCapabilities() []string { return []string{"plugin:" + probeStagedPluginID + "@^1.0"} }

func (p *minimalStagedProbePlugin) ValidateProblem(_ context.Context, _ *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	return &simulsysv1.PluginValidateProblemResponse{Valid: true}, nil
}

func (p *minimalStagedProbePlugin) Plan(_ context.Context, _ *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	plan := stageddag.ExecutionPlan{
		Stages: []stageddag.StageSpec{
			{
				StageID: "prepare",
				Kind:    "compile",
				Units: []stageddag.StageUnitSpec{
					{
						UnitID:         "build",
						ExecutionClass: stageddag.ExecutionClassLightweight,
						UnitPayload:    json.RawMessage(`{"step":"build"}`),
					},
				},
			},
			{
				StageID:              "judge",
				Kind:                 "test",
				DependsOn:            []string{"prepare"},
				GatePolicy:           stageddag.GatePolicyAllUnitsPassed,
				RequiredCapabilities: []string{"lang:probe"},
				Units: []stageddag.StageUnitSpec{
					{
						UnitID:         "batch_pub",
						ExecutionClass: stageddag.ExecutionClassIsolatedSingle,
						ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 5000},
						UnitPayload:    json.RawMessage(`{"case_id":"c_pub","visibility":"public"}`),
					},
					{
						UnitID:         "batch_hid",
						ExecutionClass: stageddag.ExecutionClassIsolatedSingle,
						ResourceBudget: &stageddag.ResourceBudgetSpec{CPUCores: 1, MemoryMB: 256, TimeoutMS: 5000},
						UnitPayload:    json.RawMessage(`{"case_id":"c_hid","visibility":"hidden"}`),
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(plan)
	return &simulsysv1.PlanResponse{ExecutionPlanJson: raw}, nil
}

func (p *minimalStagedProbePlugin) ExecuteUnit(_ context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	if req.GetStageId() == "prepare" {
		return &simulsysv1.ExecuteUnitResponse{
			UnitOutcome:      simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
			UnitResultJson:   []byte(`{"compiled":true}`),
			UnitMetadataJson: []byte(`{"stage":"prepare"}`),
		}, nil
	}
	var cfg struct {
		Expected string `json:"expected"`
	}
	_ = json.Unmarshal(req.GetProblemConfigJson(), &cfg)
	var ans struct {
		Content struct {
			Code string `json:"code"`
		} `json:"content"`
	}
	_ = json.Unmarshal(req.GetAnswerPayloadJson(), &ans)
	var payload struct {
		CaseID     string `json:"case_id"`
		Visibility string `json:"visibility"`
	}
	_ = json.Unmarshal(req.GetUnitPayloadJson(), &payload)

	verdict := gradereport.VerdictWrongAnswer
	outcome := simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED
	if ans.Content.Code == cfg.Expected {
		verdict = gradereport.VerdictAccepted
		outcome = simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED
	}
	resJSON, _ := json.Marshal(map[string]any{
		"case_runs": []gradereport.CaseRunReport{
			{CaseID: payload.CaseID, Verdict: verdict, Visibility: payload.Visibility, DispatchAttempt: 99},
		},
	})
	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome:    outcome,
		UnitResultJson: resJSON,
	}, nil
}

func (p *minimalStagedProbePlugin) Aggregate(_ context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	var stageResults stageddag.StageResultsPayload
	if err := json.Unmarshal(req.GetStageResultsJson(), &stageResults); err != nil {
		return nil, err
	}
	var stages []gradereport.StageReport
	allPassed := true
	passedCount := 0
	totalCases := 0
	for _, st := range stageResults.Stages {
		sr := gradereport.StageReport{StageID: st.StageID, Kind: st.Kind}
		for _, u := range st.Units {
			cases, _ := stageddag.ExtractUnitCaseRuns(u.UnitResult)
			for _, cr := range cases {
				totalCases++
				if cr.Verdict == gradereport.VerdictAccepted {
					passedCount++
				} else {
					allPassed = false
				}
				sr.CaseRuns = append(sr.CaseRuns, cr)
			}
		}
		if st.StageID == "judge" {
			if allPassed && totalCases > 0 {
				sr.Verdict = gradereport.VerdictAccepted
			} else {
				sr.Verdict = gradereport.VerdictWrongAnswer
			}
		} else {
			sr.Verdict = gradereport.VerdictAccepted
		}
		stages = append(stages, sr)
	}
	verdict := gradereport.VerdictWrongAnswer
	score := 0.0
	if totalCases > 0 {
		score = float64(passedCount) / float64(totalCases)
	}
	if allPassed && totalCases > 0 {
		verdict = gradereport.VerdictAccepted
	}
	rep := gradereport.GradeReport{
		Verdict:         &verdict,
		NormalizedScore: &score,
		Summary:         "staged_dag probe complete",
		Stages:          stages,
	}
	raw, _ := json.Marshal(rep)
	return &simulsysv1.AggregateResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: raw,
	}, nil
}

func waitEvaluationTerminal(t *testing.T, client *testkit.CookieClient, evalID string) map[string]any {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		ev := scheduleEvaluation(t, client, evalID)
		st, _ := ev["status"].(string)
		if st == "Completed" || st == "Failed" || st == "Canceled" || st == "AwaitingReview" {
			return ev
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("evaluation %s did not reach terminal status within timeout", evalID)
	return nil
}

func TestPanel_StagedDAG_EndToEnd_RealNode_FreePracticeAssessmentAndRejudge(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Import a student for free-practice & assessment verification.
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "dag_student", "email": "dag_student@simulsys.local", "display_name": "DAG Student", "password": "StudentPass123!", "global_role": "student"},
		},
	}), http.StatusCreated)
	student := h.Login(t, "dag_student", "StudentPass123!")

	// 1. Register staged_dag Plugin Manifest on Panel.
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": probeStagedManifest("1.0.0"),
		"enabled":  true,
	}), http.StatusCreated)

	// 2. Start a real Judge Node with the minimal testable staged_dag plugin enabled.
	reg := pluginhost.NewRegistry([]string{probeStagedPluginID})
	reg.RegisterAvailable(&minimalStagedProbePlugin{})
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "real-staged-node"
		cfg.EnabledPlugins = []string{probeStagedPluginID}
		cfg.Capabilities = []string{"lang:probe"}
		cfg.PoolCapacity = pool.Capacity{
			LightweightSlots:       4,
			IsolatedSingleSlots:    2,
			IsolatedSingleMemoryMB: 1024,
		}
	}, nodeapp.WithPluginRegistry(reg))

	// 3. Create Problem and Publish Revision.
	probResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Staged DAG Tracer Bullet",
		"visibility":     "public",
		"plugin_id":      probeStagedPluginID,
		"plugin_version": "1.0.0",
		"draft_config":   map[string]any{"expected": "42"},
	}), http.StatusCreated)
	probID := probResp["problem"].(map[string]any)["id"].(string)
	pubResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated)
	revID := pubResp["revision"].(map[string]any)["id"].(string)

	// 4. Free-practice submission via external HTTP API -> Plan -> ExecuteUnit -> Implicit Aggregate -> Grade Report.
	subResp := scheduleJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "v1",
			"content":        map[string]any{"code": "42"},
		},
	}), http.StatusCreated)
	subID := subResp["submission"].(map[string]any)["id"].(string)
	evalID := subResp["evaluation"].(map[string]any)["id"].(string)

	adminView := waitEvaluationTerminal(t, admin, evalID)
	if adminView["status"] != "Completed" || adminView["verdict"] != "Accepted" || adminView["effective_normalized_score"] != float64(1) {
		t.Fatalf("unexpected admin eval view: %+v", adminView)
	}
	report := adminView["report"].(map[string]any)
	stages := report["stages"].([]any)
	if len(stages) != 2 {
		t.Fatalf("expected 2 stages in Grade Report, got %d: %+v", len(stages), stages)
	}
	judgeStage := stages[1].(map[string]any)
	if judgeStage["stage_id"] != "judge" || judgeStage["max_attempt_no"] != float64(1) {
		t.Fatalf("unexpected judge stage: %+v", judgeStage)
	}
	cases := judgeStage["case_runs"].([]any)
	if len(cases) != 2 {
		t.Fatalf("expected 2 case runs in admin view, got %+v", cases)
	}
	for _, rawCR := range cases {
		cr := rawCR.(map[string]any)
		// Panel must stamp real attempt 1, overwriting plugin's tampered 99.
		if cr["dispatch_attempt"] != float64(1) {
			t.Fatalf("expected dispatch_attempt=1, got %+v", cr)
		}
	}

	// Student view must filter out hidden case_run (and empty prepare stage).
	studentView := scheduleEvaluation(t, student, evalID)
	studentStages := studentView["report"].(map[string]any)["stages"].([]any)
	if len(studentStages) != 1 {
		t.Fatalf("expected 1 visible stage for student, got %+v", studentStages)
	}
	studentJudge := studentStages[0].(map[string]any)
	studentCases := studentJudge["case_runs"].([]any)
	if len(studentCases) != 1 || studentCases[0].(map[string]any)["case_id"] != "c_pub" {
		t.Fatalf("expected only public case visible to student, got %+v", studentCases)
	}

	// 5. Single Rejudge on staged_dag submission -> eval_seq=2 succeeds and activates.
	rejudgeResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/submissions/"+subID+"/rejudge", map[string]any{
		"reason": "verify staged_dag rejudge",
	}), http.StatusAccepted)
	rejudgeEvalID := rejudgeResp["evaluation"].(map[string]any)["id"].(string)
	rejudgeView := waitEvaluationTerminal(t, admin, rejudgeEvalID)
	if rejudgeView["status"] != "Completed" || rejudgeView["verdict"] != "Accepted" || rejudgeView["eval_seq"] != float64(2) {
		t.Fatalf("unexpected rejudge view: %+v", rejudgeView)
	}

	// 6. Assessment submission + Gradebook projection for staged_dag.
	now := h.Clock.Now().UTC()
	assResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{
		"title":               "Staged Exam",
		"access_mode":         "public",
		"starts_at":           now.Add(-time.Minute).Format(time.RFC3339),
		"ends_at":             now.Add(2 * time.Hour).Format(time.RFC3339),
		"duration_seconds":    3600,
		"scoring_aggregation": "best_score",
		"late_policy":         "reject",
		"during_assessment":   "full_feedback",
		"after_assessment":    "full_feedback",
	}), http.StatusCreated)
	assID := assResp["assessment"].(map[string]any)["id"].(string)
	itemResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assID+"/items", map[string]any{
		"problem_id":          probID,
		"problem_revision_id": revID,
		"max_points":          100,
		"ordinal":             1,
	}), http.StatusCreated)
	itemID := itemResp["item"].(map[string]any)["id"].(string)
	scheduleJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assID+"/attempts", nil), http.StatusCreated)
	assSubResp := scheduleJSON(t, student.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assID+"/items/"+itemID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "v1",
			"content":        map[string]any{"code": "42"},
		},
	}), http.StatusCreated)
	assEvalID := assSubResp["evaluation"].(map[string]any)["id"].(string)
	assEvalView := waitEvaluationTerminal(t, admin, assEvalID)
	if assEvalView["status"] != "Completed" || assEvalView["verdict"] != "Accepted" {
		t.Fatalf("unexpected assessment eval: %+v", assEvalView)
	}
	gbResp := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/assessments/"+assID+"/gradebook", nil), http.StatusOK)
	scores := gbResp["scores"].([]any)
	if len(scores) != 1 || scores[0].(map[string]any)["effective_points"] != float64(100) {
		t.Fatalf("expected gradebook effective_points=100, got %+v", scores)
	}

	// 7. Batch Rejudge on staged_dag assessment -> creates eval_seq=2 without skipping and runs to Completed.
	assSubID := assSubResp["submission"].(map[string]any)["id"].(string)
	batchResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/rejudge-batches", map[string]any{
		"assessment_id": assID,
		"reason":        "batch staged rejudge",
	}), http.StatusAccepted)
	batchID := batchResp["batch"].(map[string]any)["id"].(string)
	deadline := time.Now().Add(5 * time.Second)
	batchDone := false
	for time.Now().Before(deadline) {
		b := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/rejudge-batches/"+batchID, nil), http.StatusOK)["batch"].(map[string]any)
		if b["status"] == "Completed" {
			if b["evaluations_created"] != float64(1) || b["skipped_count"] != float64(0) {
				t.Fatalf("expected batch evaluations_created=1 skipped_count=0, got %+v", b)
			}
			batchDone = true
			break
		}
		h.Clock.Advance(300 * time.Millisecond)
		time.Sleep(20 * time.Millisecond)
	}
	if !batchDone {
		t.Fatal("batch rejudge did not complete")
	}
	evalHistory := scheduleJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+assSubID+"/evaluations", nil), http.StatusOK)["evaluations"].([]any)
	if len(evalHistory) != 2 {
		t.Fatalf("expected 2 evaluations after batch rejudge, got %d", len(evalHistory))
	}
	batchEvalID := evalHistory[0].(map[string]any)["id"].(string)
	batchEvalView := waitEvaluationTerminal(t, admin, batchEvalID)
	if batchEvalView["status"] != "Completed" || batchEvalView["verdict"] != "Accepted" || batchEvalView["eval_seq"] != float64(2) {
		t.Fatalf("unexpected batch rejudge eval: %+v", batchEvalView)
	}
}

func TestPanel_StagedDAG_InvalidExecutionPlansRejected_WithoutRetry(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": probeStagedManifest("1.0.0"),
		"enabled":  true,
	}), http.StatusCreated)

	dispatches := make(chan *simulsysv1.DispatchWorkUnit, 16)
	acks := make(chan *simulsysv1.WorkUnitAck, 16)
	node := h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:     "fault-dag-plan",
		Capabilities: []string{"plugin:" + probeStagedPluginID + "@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{{
			PluginId: probeStagedPluginID, Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "staged_dag", CircuitState: "closed",
		}},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) { dispatches <- req },
		OnWorkUnitAck:  func(ack *simulsysv1.WorkUnitAck) { acks <- ack },
	})

	probResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Invalid Plan Test",
		"visibility":     "public",
		"plugin_id":      probeStagedPluginID,
		"plugin_version": "1.0.0",
		"draft_config":   map[string]any{"expected": "ok"},
	}), http.StatusCreated)
	probID := probResp["problem"].(map[string]any)["id"].(string)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated)

	tooManyStages := make([]map[string]any, stageddag.MaxStages+1)
	for i := range tooManyStages {
		tooManyStages[i] = map[string]any{
			"stage_id": fmt.Sprintf("s%d", i),
			"units":    []map[string]any{{"unit_id": "u1", "execution_class": "lightweight"}},
		}
	}
	tooManyStagesJSON, _ := json.Marshal(map[string]any{"stages": tooManyStages})

	oversizedPayload := []byte(fmt.Sprintf(
		`{"stages":[{"stage_id":"s1","units":[{"unit_id":"u1","execution_class":"lightweight","unit_payload":{"x":"%s"}}]}]}`,
		strings.Repeat("a", stageddag.MaxUnitPayloadBytes),
	))

	invalidPlans := []struct {
		name     string
		planJSON []byte
	}{
		{name: "cycle", planJSON: []byte(`{"stages":[{"stage_id":"a","depends_on":["b"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"b","depends_on":["a"],"units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "explicit aggregate kind", planJSON: []byte(`{"stages":[{"stage_id":"agg","kind":"aggregate","units":[{"unit_id":"u1","execution_class":"lightweight"}]}]}`)},
		{name: "non-ancestor input_artifacts", planJSON: []byte(`{"stages":[{"stage_id":"a","units":[{"unit_id":"u1","execution_class":"lightweight"}]},{"stage_id":"b","units":[{"unit_id":"u1","execution_class":"lightweight","input_artifacts":{"bin":{"from_stage":"a","output_name":"bin"}}}]}]}`)},
		{name: "stage quota exceeded", planJSON: tooManyStagesJSON},
		{name: "unit_payload quota exceeded", planJSON: oversizedPayload},
	}

	for _, tc := range invalidPlans {
		t.Run(tc.name, func(t *testing.T) {
			created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
				"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"code": tc.name}},
			}), http.StatusCreated)
			evalID := created["evaluation"].(map[string]any)["id"].(string)

			planReq := scheduleReceive(t, dispatches)
			if planReq.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN {
				t.Fatalf("expected PLAN work unit, got %v", planReq.GetKind())
			}
			scheduleReport(t, node, &simulsysv1.WorkUnitCompleted{
				LeaseId:           planReq.GetLeaseId(),
				SeqNo:             1,
				WorkUnitId:        planReq.GetWorkUnitId(),
				AttemptNo:         planReq.GetAttemptNo(),
				Succeeded:         true,
				UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
				ExecutionPlanJson: tc.planJSON,
			})
			ack := scheduleReceive(t, acks)
			if ack.GetLeaseId() != planReq.GetLeaseId() || ack.GetStatus() != simulsysv1.AckStatus_ACK_STATUS_ACCEPTED {
				t.Fatalf("unexpected ACK: %+v", ack)
			}

			ev := scheduleEvaluation(t, admin, evalID)
			if ev["status"] != "Failed" || ev["verdict"] != "SystemError" {
				t.Fatalf("expected Failed (SystemError), got status=%v verdict=%v", ev["status"], ev["verdict"])
			}
			diag := ev["diagnostic_summary"].(map[string]any)
			if diag["error_category"] != "INVALID_PLUGIN_OUTPUT" {
				t.Fatalf("expected error_category=INVALID_PLUGIN_OUTPUT, got %+v", diag)
			}

			// Verify NO retry or downstream dispatch was issued.
			select {
			case extra := <-dispatches:
				t.Fatalf("expected no retry or downstream dispatch after invalid plan, got %+v", extra)
			case <-time.After(150 * time.Millisecond):
			}
		})
	}
}

func TestPanel_StagedDAG_UnitRouting_AndDispatchAttemptAttribution(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{
		"manifest": probeStagedManifest("1.0.0"),
		"enabled":  true,
	}), http.StatusCreated)

	type routedDispatch struct {
		nodeName string
		node     *testkit.FaultInjectingNode
		req      *simulsysv1.DispatchWorkUnit
	}
	dispatches := make(chan routedDispatch, 16)
	acks := make(chan *simulsysv1.WorkUnitAck, 16)

	var mu sync.Mutex
	var lightNode, isoNode *testkit.FaultInjectingNode

	lightNode = h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:      "node-light",
		Capabilities:  []string{"plugin:" + probeStagedPluginID + "@^1.0"},
		Plugins:       []*simulsysv1.PluginInfo{{PluginId: probeStagedPluginID, Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "staged_dag", CircuitState: "closed"}},
		TotalCapacity: &simulsysv1.PoolCapacity{LightweightSlots: 2},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) {
			mu.Lock()
			n := lightNode
			mu.Unlock()
			dispatches <- routedDispatch{nodeName: "node-light", node: n, req: req}
		},
		OnWorkUnitAck: func(ack *simulsysv1.WorkUnitAck) { acks <- ack },
	})

	isoNode = h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		NodeName:      "node-iso",
		Capabilities:  []string{"plugin:" + probeStagedPluginID + "@^1.0", "lang:cpp"},
		Plugins:       []*simulsysv1.PluginInfo{{PluginId: probeStagedPluginID, Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "staged_dag", CircuitState: "closed"}},
		TotalCapacity: &simulsysv1.PoolCapacity{LightweightSlots: 1, IsolatedSingleSlots: 2, IsolatedSingleMemoryMb: 1024},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) {
			mu.Lock()
			n := isoNode
			mu.Unlock()
			dispatches <- routedDispatch{nodeName: "node-iso", node: n, req: req}
		},
		OnWorkUnitAck: func(ack *simulsysv1.WorkUnitAck) { acks <- ack },
	})

	probResp := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Routing & Attempt Attribution",
		"visibility":     "public",
		"plugin_id":      probeStagedPluginID,
		"plugin_version": "1.0.0",
		"draft_config":   map[string]any{"expected": "ok"},
	}), http.StatusCreated)
	probID := probResp["problem"].(map[string]any)["id"].(string)
	scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", nil), http.StatusCreated)

	created := scheduleJSON(t, admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/submissions", map[string]any{
		"answer_payload": map[string]any{"schema_version": "v1", "content": map[string]any{"code": "ok"}},
	}), http.StatusCreated)
	evalID := created["evaluation"].(map[string]any)["id"].(string)

	// 1. Plan dispatched (lightweight). Return 2-stage DAG: prepare -> run (u1=512MB, u2=256MB, both require lang:cpp).
	planDisp := scheduleReceive(t, dispatches)
	if planDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN {
		t.Fatalf("expected PLAN, got %v", planDisp.req.GetKind())
	}
	planJSON := []byte(`{
		"stages": [
			{
				"stage_id": "prepare",
				"kind": "compile",
				"units": [
					{"unit_id": "prep1", "execution_class": "lightweight"}
				]
			},
			{
				"stage_id": "run",
				"kind": "test",
				"depends_on": ["prepare"],
				"gate_policy": "all_units_passed",
				"required_capabilities": ["lang:cpp"],
				"units": [
					{"unit_id": "u1", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 512, "timeout_ms": 8000}},
					{"unit_id": "u2", "execution_class": "isolated_single", "resource_budget": {"cpu_cores": 1, "memory_mb": 256, "timeout_ms": 8000}}
				]
			}
		]
	}`)
	scheduleReport(t, planDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: planDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: planDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED, ExecutionPlanJson: planJSON,
	})
	scheduleReceive(t, acks)

	// 2. Only root stage "prepare" should be dispatched (lazy expansion!).
	prepDisp := scheduleReceive(t, dispatches)
	if prepDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT || prepDisp.req.GetStageId() != "prepare" || prepDisp.req.GetUnitId() != "prep1" {
		t.Fatalf("expected prepare/prep1, got %v %s/%s", prepDisp.req.GetKind(), prepDisp.req.GetStageId(), prepDisp.req.GetUnitId())
	}
	select {
	case premature := <-dispatches:
		t.Fatalf("downstream stage must not be dispatched before root stage settles: %+v", premature.req)
	case <-time.After(150 * time.Millisecond):
	}

	scheduleReport(t, prepDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: prepDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: prepDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson: []byte(`{"compiled":true}`),
	})
	scheduleReceive(t, acks)

	// 3. Downstream "run" units u1 & u2 MUST both route exclusively to node-iso with exact resource budgets!
	runDisps := map[string]routedDispatch{}
	for range 2 {
		d := scheduleReceive(t, dispatches)
		if d.nodeName != "node-iso" {
			t.Fatalf("expected unit %s/%s routed to node-iso (isolated_single + lang:cpp), got %s", d.req.GetStageId(), d.req.GetUnitId(), d.nodeName)
		}
		if d.req.GetStageId() != "run" {
			t.Fatalf("expected stage run, got %s", d.req.GetStageId())
		}
		runDisps[d.req.GetUnitId()] = d
	}
	if runDisps["u1"].req.GetBudget().GetMemoryMb() != 512 || runDisps["u2"].req.GetBudget().GetMemoryMb() != 256 {
		t.Fatalf("expected per-unit memory budgets 512 & 256, got u1=%d u2=%d",
			runDisps["u1"].req.GetBudget().GetMemoryMb(), runDisps["u2"].req.GetBudget().GetMemoryMb())
	}

	// Fail u1 attempt 1 with TRANSIENT_INFRA_ERROR -> retry attempt 2!
	u1First := runDisps["u1"]
	scheduleReport(t, u1First.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: u1First.req.GetLeaseId(), SeqNo: 1, WorkUnitId: u1First.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: false, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		Error: &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, Message: "transient glitch"},
	})
	scheduleReceive(t, acks)

	// Complete u2 on attempt 1 with case c2.
	u2 := runDisps["u2"]
	scheduleReport(t, u2.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: u2.req.GetLeaseId(), SeqNo: 1, WorkUnitId: u2.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson: []byte(`{"case_runs":[{"case_id":"c2","verdict":"Accepted","dispatch_attempt":77}]}`),
	})
	scheduleReceive(t, acks)

	// Receive u1 retry (attempt_no = 2) on node-iso and complete with case c1.
	u1Retry := scheduleReceive(t, dispatches)
	if u1Retry.req.GetStageId() != "run" || u1Retry.req.GetUnitId() != "u1" || u1Retry.req.GetAttemptNo() != 2 {
		t.Fatalf("expected u1 retry attempt 2, got %s/%s attempt=%d", u1Retry.req.GetStageId(), u1Retry.req.GetUnitId(), u1Retry.req.GetAttemptNo())
	}
	scheduleReport(t, u1Retry.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: u1Retry.req.GetLeaseId(), SeqNo: 1, WorkUnitId: u1Retry.req.GetWorkUnitId(), AttemptNo: 2,
		Succeeded: true, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson: []byte(`{"case_runs":[{"case_id":"c1","verdict":"Accepted","dispatch_attempt":88}]}`),
	})
	scheduleReceive(t, acks)

	// 4. Implicit Aggregate dispatched (lightweight) with Panel-stamped stage_results_json.
	aggDisp := scheduleReceive(t, dispatches)
	if aggDisp.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE || aggDisp.req.GetExecutionClass() != simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT {
		t.Fatalf("expected lightweight AGGREGATE, got kind=%v class=%v", aggDisp.req.GetKind(), aggDisp.req.GetExecutionClass())
	}
	var stageResults stageddag.StageResultsPayload
	if err := json.Unmarshal(aggDisp.req.GetStageResultsJson(), &stageResults); err != nil {
		t.Fatalf("unmarshal stage_results_json: %v", err)
	}
	if len(stageResults.Stages) != 2 || stageResults.Stages[1].MaxAttemptNo != 2 {
		t.Fatalf("expected stage_results_json with run max_attempt_no=2, got %+v", stageResults)
	}

	// Fail Aggregate attempt 1 transiently so Aggregate succeeds on attempt 2, proving
	// Aggregate's own attempt_no (2) NEVER overwrites u2's upstream dispatch_attempt (1)!
	scheduleReport(t, aggDisp.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: aggDisp.req.GetLeaseId(), SeqNo: 1, WorkUnitId: aggDisp.req.GetWorkUnitId(), AttemptNo: 1,
		Succeeded: false, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		Error: &simulsysv1.StructuredError{Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR, Message: "agg transient retry"},
	})
	scheduleReceive(t, acks)

	aggRetry := scheduleReceive(t, dispatches)
	if aggRetry.req.GetKind() != simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE || aggRetry.req.GetAttemptNo() != 2 {
		t.Fatalf("expected AGGREGATE retry attempt 2, got kind=%v attempt=%d", aggRetry.req.GetKind(), aggRetry.req.GetAttemptNo())
	}

	// Simulate Aggregate attempting to overwrite dispatch_attempt with bogus values (1 / 99).
	// Panel MUST preserve authoritative upstream dispatch_attempt (c1=2, c2=1) and stage max_attempt_no (prepare=1, run=2)!
	scheduleReport(t, aggRetry.node, &simulsysv1.WorkUnitCompleted{
		LeaseId: aggRetry.req.GetLeaseId(), SeqNo: 1, WorkUnitId: aggRetry.req.GetWorkUnitId(), AttemptNo: 2,
		Succeeded:      true,
		CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: []byte(`{
			"verdict": "Accepted",
			"normalized_score": 1.0,
			"stages": [
				{"stage_id": "prepare", "kind": "compile", "verdict": "Accepted"},
				{"stage_id": "run", "kind": "test", "verdict": "Accepted", "max_attempt_no": 1, "case_runs": [
					{"case_id": "c1", "verdict": "Accepted", "dispatch_attempt": 1},
					{"case_id": "c2", "verdict": "Accepted", "dispatch_attempt": 99}
				]}
			]
		}`),
	})
	scheduleReceive(t, acks)

	ev := scheduleEvaluation(t, admin, evalID)
	if ev["status"] != "Completed" || ev["verdict"] != "Accepted" {
		t.Fatalf("expected Completed/Accepted, got %+v", ev)
	}
	stages := ev["report"].(map[string]any)["stages"].([]any)
	prepStage := stages[0].(map[string]any)
	runStage := stages[1].(map[string]any)
	if prepStage["max_attempt_no"] != float64(1) {
		t.Fatalf("expected prepare max_attempt_no=1, got %+v", prepStage)
	}
	if runStage["max_attempt_no"] != float64(2) {
		t.Fatalf("expected run max_attempt_no=2, got %+v", runStage)
	}
	caseRuns := runStage["case_runs"].([]any)
	gotAttempts := map[string]float64{}
	for _, raw := range caseRuns {
		cr := raw.(map[string]any)
		gotAttempts[cr["case_id"].(string)] = cr["dispatch_attempt"].(float64)
	}
	if gotAttempts["c1"] != 2 || gotAttempts["c2"] != 1 {
		t.Fatalf("expected preserved dispatch_attempts c1=2 c2=1, got %+v", gotAttempts)
	}
}
