package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/service"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/testkit"
)

func (f *scheduleFixture) user(t *testing.T, username, role string) *testkit.CookieClient {
	t.Helper()
	const password = "SchedulePass123!"
	scheduleJSON(t, f.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{{"username": username, "email": username + "@simulsys.local", "password": password, "global_role": role}},
	}), http.StatusCreated)
	return f.h.Login(t, username, password)
}

func TestPanel_Scheduler_PriorityAgingAndPerUserRoundRobin(t *testing.T) {
	e := newAssessEnv(t, false)
	f := scheduleFixtureFor(e.h, e.admin)
	node := f.node(t, "fair-queue")
	problem := f.publish(t, e.inst1)
	batchProblem := f.publish(t, e.inst1)
	_, original := scheduleSubmit(t, e.stuA, batchProblem)
	initial := scheduleReceive(t, f.dispatches)
	scheduleReport(t, node, scheduleCompleted(initial))
	f.expectAck(t, initial.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)

	assessment := e.createAssessment(t, e.inst1, map[string]any{"duration_seconds": 3600})
	path := "/api/v1/assessments/" + assessment
	item := e.mountItem(t, e.inst1, assessment, problem, 10, nil)
	startAssessment(t, e.stuA, path)
	enqueueInteractive := func() string {
		return submitAssessment(t, e.stuA, path+"/items/"+item, "4").Evaluation.ID.String()
	}
	enqueueBatch := func() string {
		t.Helper()
		batch := startRejudgeBatch(t, e.inst1, map[string]any{"problem_id": batchProblem})
		waitEventually(t, 2*time.Second, func() bool {
			return getRejudgeBatch(t, e.inst1, batch.Batch.ID).Batch.Status == "Completed"
		})
		var history struct {
			Evaluations []service.EvaluationView `json:"evaluations"`
		}
		responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+original+"/evaluations", nil), http.StatusOK, &history)
		for _, ev := range history.Evaluations {
			if ev.RejudgeBatchID != nil && *ev.RejudgeBatchID == batch.Batch.ID {
				return ev.ID.String()
			}
		}
		t.Fatal("batch did not create an Evaluation")
		return ""
	}
	f.heartbeat(t, node, 0, false)
	batch := enqueueBatch()
	single := rejudgeSubmission(t, e.inst1, uuid.MustParse(original), nil).ID.String()
	normal, _ := scheduleSubmit(t, f.admin, problem)
	interactive := enqueueInteractive()
	expectAndComplete := func(id string) {
		t.Helper()
		req := scheduleReceive(t, f.dispatches)
		if req.GetEvaluationId() != id {
			t.Fatalf("dispatch = %s, want %s", req.GetEvaluationId(), id)
		}
		scheduleReport(t, node, scheduleCompleted(req))
		f.expectAck(t, req.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	}
	f.heartbeat(t, node, 1, false)
	for _, id := range []string{interactive, normal, single, batch} {
		expectAndComplete(id)
	}

	f.heartbeat(t, node, 0, false)
	aged := enqueueBatch()
	f.h.Clock.Advance(3*time.Minute + time.Second)
	fresh := enqueueInteractive()
	f.heartbeat(t, node, 1, false)
	expectAndComplete(aged)
	expectAndComplete(fresh)

	flooder := f.user(t, "flooder", "student")
	other := f.user(t, "other_student", "student")
	first, _ := scheduleSubmit(t, flooder, problem)
	active := scheduleReceive(t, f.dispatches)
	if active.GetEvaluationId() != first {
		t.Fatalf("first running submission = %v", active)
	}
	f.heartbeat(t, node, 0, false, active.GetLeaseId())
	var minority string
	t.Run("simultaneous submissions", func(t *testing.T) {
		for range 4 {
			t.Run("busy user", func(t *testing.T) {
				t.Parallel()
				scheduleSubmit(t, flooder, problem)
			})
		}
		t.Run("other user", func(t *testing.T) {
			t.Parallel()
			minority, _ = scheduleSubmit(t, other, problem)
		})
	})
	scheduleReport(t, node, scheduleCompleted(active))
	f.expectAck(t, active.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	f.heartbeat(t, node, 1, false)
	expectAndComplete(minority)
}

type waitingObjective struct {
	*objective.Plugin
	started chan struct{}
	stopped chan error
}

func (p *waitingObjective) EvaluateSingleShot(ctx context.Context, _ *simulsysv1.EvaluateSingleShotRequest) (*simulsysv1.EvaluateSingleShotResponse, error) {
	p.started <- struct{}{}
	<-ctx.Done()
	p.stopped <- ctx.Err()
	return nil, ctx.Err()
}

func TestPanel_Scheduler_MaintainerCancellationStopsRealPlugin(t *testing.T) {
	f := newScheduleFixture(t)
	maintainer := f.user(t, "cancel_maintainer", "instructor")
	student := f.user(t, "cancel_student", "student")
	plugin := &waitingObjective{Plugin: objective.New(), started: make(chan struct{}, 1), stopped: make(chan error, 1)}
	registry := pluginhost.NewRegistry([]string{objective.PluginID})
	registry.RegisterAvailable(plugin)
	f.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.EnabledPlugins = []string{objective.PluginID}
		cfg.PoolCapacity.LightweightSlots = 1
	}, nodeapp.WithPluginRegistry(registry))
	problem := f.publish(t, maintainer)
	running, _ := scheduleSubmit(t, student, problem)
	scheduleReceive(t, plugin.started)
	pending, _ := scheduleSubmit(t, student, problem)
	scheduleJSON(t, student.DoJSON(t, http.MethodPost, evalRoute+running+"/cancel", nil), http.StatusForbidden)
	for _, id := range []string{pending, running} {
		view := scheduleJSON(t, maintainer.DoJSON(t, http.MethodPost, evalRoute+id+"/cancel", nil), http.StatusOK)["evaluation"].(map[string]any)
		if view["status"] != "Canceled" || view["verdict"] != nil {
			t.Fatalf("maintainer cancellation = %v", view)
		}
	}
	if err := scheduleReceive(t, plugin.stopped); err != context.Canceled {
		t.Fatalf("plugin context = %v", err)
	}
	scheduleJSON(t, maintainer.DoJSON(t, http.MethodPost, evalRoute+running+"/cancel", nil), http.StatusConflict)
}

func TestPanel_Scheduler_ConfigDiagnosticRolesAndOverflowTTL(t *testing.T) {
	f := newScheduleFixture(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) { cfg.DisableBackgroundGC = true }))
	node := f.node(t, "diagnostics")
	maintainer := f.user(t, "fault_maintainer", "instructor")
	student := f.user(t, "fault_student", "student")
	problem := f.publish(t, maintainer)
	eval, _ := scheduleSubmit(t, student, problem)
	dispatch := scheduleReceive(t, f.dispatches)
	comp := scheduleCompleted(dispatch)
	comp.Succeeded = false
	longDetail := strings.Repeat("a", 17<<10)
	comp.Error = &simulsysv1.StructuredError{
		Code:        simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
		Message:     "invalid configuration at items[0]",
		DetailsJson: `{"path":"items[0]","nested":[{"password":"private-password"}],"output":"` + longDetail + `"}`,
		StderrTail:  "trace sim_data_dummysecret",
	}
	scheduleReport(t, node, comp)
	f.expectAck(t, dispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	stu := scheduleEvaluation(t, student, eval)
	stuDiag := stu["diagnostic_summary"].(map[string]any)
	if stu["status"] != "Failed" || stu["verdict"] != "SystemError" || stuDiag["evaluation_id"] != eval || stuDiag["verdict"] != "SystemError" || len(stuDiag) != 3 || strings.Contains(stu["summary"].(string), "items[0]") {
		t.Fatalf("student failure view leaked or omitted fields: %v", stu)
	}
	staff := scheduleEvaluation(t, maintainer, eval)["diagnostic_summary"].(map[string]any)
	details := staff["details"].(map[string]any)
	if staff["error_category"] != "PROBLEM_CONFIG_INVALID" || staff["message"] != "invalid configuration at items[0]" || details["path"] != "items[0]" || details["output"] != longDetail || staff["node_id"] != nil || staff["lease_id"] != nil || staff["stderr_tail"] != nil {
		t.Fatal("maintainer did not get full problem diagnostic without node internals")
	}
	adm := scheduleEvaluation(t, f.admin, eval)["diagnostic_summary"].(map[string]any)
	if adm["node_id"] != node.NodeID().String() || adm["lease_id"] != dispatch.GetLeaseId() || adm["stderr_tail"] != "trace [REDACTED]" || len(adm["attempts"].([]any)) != 1 {
		t.Fatalf("administrator diagnostic metadata or redaction incorrect")
	}
	if nested := details["nested"].([]any)[0].(map[string]any); nested["password"] != "[REDACTED]" {
		t.Fatalf("diagnostic secret not masked: %v", nested)
	}

	f.h.Clock.Advance(14*24*time.Hour + time.Second)
	f.admin = f.h.Login(t, f.h.AdminUsername, f.h.AdminPassword)
	stats := scheduleJSON(t, f.admin.DoJSON(t, http.MethodPost, "/api/v1/admin/blobs/gc", nil), http.StatusOK)
	if stats["deleted_blobs"] != float64(1) || stats["failed_deletes"] != float64(0) {
		t.Fatalf("diagnostic 14-day GC = %v", stats)
	}
	after := scheduleEvaluation(t, f.admin, eval)["diagnostic_summary"].(map[string]any)
	if after["details"] != nil || after["error_category"] != "PROBLEM_CONFIG_INVALID" || after["lease_id"] != dispatch.GetLeaseId() {
		t.Fatalf("expired diagnostic summary = %v", after)
	}
}

func TestPanel_Scheduler_ReportOverflowUsesControlledView(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "report-overflow")
	problem := f.publish(t, f.admin)
	student := f.user(t, "report_student", "student")
	eval, sub := scheduleSubmit(t, student, problem)
	dispatch := scheduleReceive(t, f.dispatches)
	comp := scheduleCompleted(dispatch)
	largeNote := strings.Repeat("x", 4<<20)
	// This compact JSON is in canonical report order and already has the correct dispatch_attempt.
	comp.GradeReportJson = []byte(`{"verdict":"Accepted","normalized_score":1,"summary":"Result","stages":[{"stage_id":"judge","case_runs":[{"case_id":"public","verdict":"Accepted","dispatch_attempt":1},{"case_id":"private","verdict":"Accepted","visibility":"hidden","dispatch_attempt":1,"note":"` + largeNote + `"}]}]}`)
	digest := testSHA256(comp.GradeReportJson)
	scheduleReport(t, node, comp)
	f.expectAck(t, dispatch.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	for _, tc := range []struct {
		actor     *testkit.CookieClient
		wantCases int
	}{{student, 1}, {f.admin, 2}} {
		view := scheduleEvaluation(t, tc.actor, eval)
		if view["status"] != "Completed" {
			t.Fatalf("overflow status = %v, diagnostic = %v", view["status"], view["diagnostic_summary"])
		}
		report := view["report"].(map[string]any)
		cases := report["stages"].([]any)[0].(map[string]any)["case_runs"].([]any)
		if report["internal_full_report_ref"] != nil || len(cases) != tc.wantCases || cases[0].(map[string]any)["case_id"] != "public" {
			t.Fatal("overflow report was not read through the role-filtered view")
		}
		if tc.wantCases == 2 && cases[1].(map[string]any)["note"] != largeNote {
			t.Fatal("privileged overflow report lost hidden case details")
		}
		path := "/data/v1/submissions/" + sub + "/artifacts/" + digest
		scheduleJSON(t, tc.actor.DoJSON(t, http.MethodGet, path, nil), http.StatusForbidden)
	}

	rejected, _ := scheduleSubmit(t, student, problem)
	req := scheduleReceive(t, f.dispatches)
	oversized := scheduleCompleted(req)
	oversized.GradeReportJson = make([]byte, (64<<20)+1)
	scheduleReport(t, node, oversized)
	f.expectAck(t, req.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	failed := scheduleEvaluation(t, f.admin, rejected)
	if failed["status"] != "Failed" || failed["verdict"] != "SystemError" || failed["diagnostic_summary"].(map[string]any)["error_category"] != "REPORT_SIZE_EXCEEDED" {
		t.Fatalf("oversized output = %v", failed)
	}
}

func TestPanel_Scheduler_AssessmentOverflowObeysReportAndDiagnosticRoles(t *testing.T) {
	e := newAssessEnv(t, false)
	f := scheduleFixtureFor(e.h, e.admin)
	node := f.node(t, "assessment-overflow")
	problem, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	assessment := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "score_and_verdict_only"})
	path := "/api/v1/assessments/" + assessment
	scheduleJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/members", map[string]any{
		"user_id": e.ids["stuta"], "role": "grader",
	}), http.StatusCreated)
	item := e.mountItem(t, e.inst1, assessment, problem, 20, nil)
	itemPath := path + "/items/" + item
	startAssessment(t, e.stuA, path)

	result := submitAssessment(t, e.stuA, itemPath, "4")
	req := scheduleReceive(t, f.dispatches)
	comp := scheduleCompleted(req)
	hidden := strings.Repeat("x", 4<<20)
	comp.GradeReportJson = []byte(`{"verdict":"Accepted","normalized_score":1,"stages":[{"stage_id":"checks","case_runs":[{"case_id":"hidden","verdict":"Accepted","visibility":"hidden","dispatch_attempt":1,"note":"` + hidden + `"}]}]}`)
	digest := testSHA256(comp.GradeReportJson)
	scheduleReport(t, node, comp)
	f.expectAck(t, req.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	view := scheduleEvaluation(t, e.stuA, result.Evaluation.ID.String())["report"].(map[string]any)
	if view["normalized_score"] != float64(1) || view["stages"] != nil || view["internal_full_report_ref"] != nil {
		t.Fatal("assessment score-only view leaked overflowing case feedback")
	}
	view = scheduleEvaluation(t, e.stuTA, result.Evaluation.ID.String())["report"].(map[string]any)
	cases := view["stages"].([]any)[0].(map[string]any)["case_runs"].([]any)
	if cases[0].(map[string]any)["note"] != hidden || view["internal_full_report_ref"] != nil {
		t.Fatal("grader lost privileged feedback or received an internal storage reference")
	}
	scheduleJSON(t, e.inst1.DoJSON(t, http.MethodGet, "/data/v1/submissions/"+result.Submission.ID.String()+"/artifacts/"+digest, nil), http.StatusForbidden)

	failure := submitAssessment(t, e.stuA, itemPath, "4")
	req = scheduleReceive(t, f.dispatches)
	comp = scheduleCompleted(req)
	comp.Succeeded = false
	comp.Error = &simulsysv1.StructuredError{
		Code: simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
		Message: "assessment item configuration is invalid",
	}
	scheduleReport(t, node, comp)
	f.expectAck(t, req.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	manager := scheduleEvaluation(t, e.inst1, failure.Evaluation.ID.String())["diagnostic_summary"].(map[string]any)
	grader := scheduleEvaluation(t, e.stuTA, failure.Evaluation.ID.String())["diagnostic_summary"].(map[string]any)
	if manager["error_category"] != "PROBLEM_CONFIG_INVALID" || manager["message"] != comp.Error.GetMessage() || manager["lease_id"] != nil {
		t.Fatalf("manager diagnostic = %v", manager)
	}
	if grader["verdict"] != "SystemError" || len(grader) != 3 || grader["message"] == comp.Error.GetMessage() {
		t.Fatalf("grader diagnostic disclosed configuration: %v", grader)
	}
}

func TestPanel_Scheduler_WorkUnitRetentionPreservesNonterminalEvaluation(t *testing.T) {
	f := newScheduleFixture(t)
	node := f.node(t, "retention")
	problem := f.publish(t, f.admin)
	completed, _ := scheduleSubmit(t, f.admin, problem)
	finishedReq := scheduleReceive(t, f.dispatches)
	finished := scheduleCompleted(finishedReq)
	scheduleReport(t, node, finished)
	f.expectAck(t, finished.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)

	awaiting, _ := scheduleSubmit(t, f.admin, problem)
	awaitReq := scheduleReceive(t, f.dispatches)
	awaitReport := scheduleCompleted(awaitReq)
	awaitReport.CompletionMode = simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW
	awaitReport.GradeReportJson = json.RawMessage(`{"verdict":null,"normalized_score":null}`)
	scheduleReport(t, node, awaitReport)
	f.expectAck(t, awaitReq.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)

	f.h.Clock.Advance(91 * 24 * time.Hour)
	f.admin = f.h.Login(t, f.h.AdminUsername, f.h.AdminPassword)
	waitEventually(t, 2*time.Second, func() bool {
		scheduleReport(t, node, finished)
		return scheduleReceive(t, f.acks).GetStatus() == simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE
	})
	scheduleReport(t, node, awaitReport)
	f.expectAck(t, awaitReq.GetLeaseId(), simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
	if view := scheduleEvaluation(t, f.admin, awaiting); view["status"] != "AwaitingReview" {
		t.Fatalf("retained Evaluation = %v", view)
	}
	if view := scheduleEvaluation(t, f.admin, completed); view["status"] != "Completed" || view["report"] == nil {
		t.Fatalf("cleanup removed Grade Report: %v", view)
	}
}

func TestPanel_Scheduler_DisabledFrozenPluginQueuedWorkUnitBecomesUnmatchableAndFails(t *testing.T) {
	const unmatchableWait = 2 * time.Minute
	f := newScheduleFixture(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.UnmatchableWaitTimeout = unmatchableWait
	}))
	node := f.node(t, "disabled-plugin-node")
	problem := f.publish(t, f.admin)

	// Hold node credit at 0 so the submitted Work Unit stays Queued while the plugin is disabled.
	f.heartbeat(t, node, 0, false)
	evalID, _ := scheduleSubmit(t, f.admin, problem)

	// Disable the frozen plugin while the Work Unit is queued, then restore node credit.
	scheduleJSON(t, f.admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/plugins/builtin.objective/1.0.0", map[string]bool{"enabled": false}), http.StatusOK)
	f.heartbeat(t, node, 1, false)

	// Trigger initial unmatchable timestamp recording, then advance past 60s alert threshold.
	waitEventually(t, 2*time.Second, func() bool {
		f.h.Clock.Advance(5 * time.Second)
		return scheduleUnmatchable(t, f.admin) == 1
	})

	// Confirm nothing was dispatched to the online compatible node while the plugin is disabled.
	select {
	case req := <-f.dispatches:
		t.Fatalf("expected no dispatch while frozen plugin is disabled, got %v", req)
	default:
	}

	// Advance past UnmatchableWaitTimeout -> Evaluation transitions to Failed (SystemError).
	f.h.Clock.Advance(unmatchableWait + time.Second)
	waitEventually(t, 2*time.Second, func() bool {
		view := scheduleEvaluation(t, f.admin, evalID)
		return view["status"] == "Failed" && view["verdict"] == "SystemError"
	})
	if count := scheduleUnmatchable(t, f.admin); count != 0 {
		t.Fatalf("expected unmatchable_work_units == 0 after failure, got %v", count)
	}
}
