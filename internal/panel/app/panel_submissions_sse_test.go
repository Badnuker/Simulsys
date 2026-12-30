package app_test

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/testkit"
)

func createFreePracticeObjectiveSubmission(t *testing.T, client *testkit.CookieClient, problemID, ans string) service.CreateSubmissionResult {
	t.Helper()
	resp := client.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/submissions", map[string]any{
		"answer_payload": map[string]any{
			"schema_version": "1",
			"content":        map[string]any{"selected_option_id": ans},
		},
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create free-practice submission: status %d", resp.StatusCode)
	}
	var res service.CreateSubmissionResult
	decodeBody(t, resp, &res)
	return res
}

func TestSubmissionsList_PaginationFiltersRoleScopingAndRedaction(t *testing.T) {
	e := newAssessEnv(t, true)

	// Publish two public objective problems.
	prob1, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	prob2, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("5"))

	// Create an assessment with during_assessment = "none" so student submissions inside it are redacted.
	aid := e.createAssessment(t, e.inst1, map[string]any{
		"during_assessment": "none",
		"after_assessment":  "full_feedback",
		"ends_at":           e.h.Clock.Now().Add(time.Hour),
	})
	assessPath := "/api/v1/assessments/" + aid
	if got := assessmentStatus(t, e.inst1, http.MethodPost, assessPath+"/members", map[string]any{
		"user_id": e.ids["stuta"],
		"role":    "grader",
	}); got != http.StatusCreated {
		t.Fatalf("grant grader: %d", got)
	}
	item1 := e.mountItem(t, e.inst1, aid, prob1, 100, nil)
	startAssessment(t, e.stuA, assessPath)
	startAssessment(t, e.stuB, assessPath)

	// Create free-practice submissions for stuA (prob1 accepted, prob2 wrong answer) and stuB (prob1 accepted).
	subA1 := createFreePracticeObjectiveSubmission(t, e.stuA, prob1, "4")
	subA2 := createFreePracticeObjectiveSubmission(t, e.stuA, prob2, "99")
	subB1 := createFreePracticeObjectiveSubmission(t, e.stuB, prob1, "4")

	// Create assessment submissions for stuA and stuB (hidden during_assessment = none).
	subAssessA := submitAssessment(t, e.stuA, assessPath+"/items/"+item1, "4")
	subAssessB := submitAssessment(t, e.stuB, assessPath+"/items/"+item1, "99")

	// Wait for all evaluations to reach Completed.
	for _, evalID := range []string{
		subA1.Evaluation.ID.String(),
		subA2.Evaluation.ID.String(),
		subB1.Evaluation.ID.String(),
		subAssessA.Evaluation.ID.String(),
		subAssessB.Evaluation.ID.String(),
	} {
		awaitAssessmentEvaluation(t, e.admin, evalID)
	}

	type listResp struct {
		Submissions []service.SubmissionView `json:"submissions"`
		NextCursor  *string                  `json:"next_cursor"`
	}
	fetchList := func(client *testkit.CookieClient, path string) listResp {
		t.Helper()
		resp := client.DoJSON(t, http.MethodGet, path, nil)
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s: status %d", path, resp.StatusCode)
		}
		var out listResp
		decodeBody(t, resp, &out)
		return out
	}

	// 1. Student A sees ONLY their own 3 submissions, paginated with limit=2, newest first,
	//    and the assessment submission's verdict/score is redacted to nil.
	page1 := fetchList(e.stuA, "/api/v1/submissions?limit=2")
	if len(page1.Submissions) != 2 || page1.NextCursor == nil {
		t.Fatalf("stuA page1: got %d items, next=%v", len(page1.Submissions), page1.NextCursor)
	}
	page2 := fetchList(e.stuA, "/api/v1/submissions?limit=2&after="+*page1.NextCursor)
	if len(page2.Submissions) != 1 || page2.NextCursor != nil {
		t.Fatalf("stuA page2: got %d items, next=%v", len(page2.Submissions), page2.NextCursor)
	}
	allA := append(page1.Submissions, page2.Submissions...)
	foundHidden := false
	for _, s := range allA {
		if s.UserID.String() != e.ids["stua"] {
			t.Fatalf("stuA saw another user's submission: %s", s.ID)
		}
		if s.ID == subAssessA.Submission.ID {
			foundHidden = true
			if s.EffectiveVerdict != nil || s.EffectiveNormalizedScore != nil || s.EffectivePoints != nil {
				t.Fatalf("expected hidden assessment submission verdict/score redacted, got verdict=%v score=%v points=%v",
					s.EffectiveVerdict, s.EffectiveNormalizedScore, s.EffectivePoints)
			}
		}
	}
	if !foundHidden {
		t.Fatalf("stuA missing own assessment submission %s", subAssessA.Submission.ID)
	}

	// 2. Verdict filter must NOT leak hidden assessment submissions to Student A.
	acceptedA := fetchList(e.stuA, "/api/v1/submissions?verdict=Accepted")
	if len(acceptedA.Submissions) != 1 || acceptedA.Submissions[0].ID != subA1.Submission.ID {
		t.Fatalf("stuA verdict=Accepted should only return free-practice subA1, got %+v", acceptedA.Submissions)
	}

	// 3. Problem filter works for Student A.
	prob2A := fetchList(e.stuA, "/api/v1/submissions?problem_id="+prob2)
	if len(prob2A.Submissions) != 1 || prob2A.Submissions[0].ID != subA2.Submission.ID {
		t.Fatalf("stuA problem_id=prob2: got %+v", prob2A.Submissions)
	}

	// 4. Student A querying assessment_id still sees ONLY own submission in that assessment.
	stuAAssess := fetchList(e.stuA, "/api/v1/submissions?assessment_id="+aid)
	if len(stuAAssess.Submissions) != 1 || stuAAssess.Submissions[0].ID != subAssessA.Submission.ID {
		t.Fatalf("stuA assessment_id=%s should only see own submission, got %d", aid, len(stuAAssess.Submissions))
	}

	// 5. Assessment Manager (inst1) and Assessment Grader (stuTA) see ALL submissions of authorized assessment with unredacted verdicts.
	for _, staff := range []struct {
		name   string
		client *testkit.CookieClient
	}{{"manager", e.inst1}, {"grader", e.stuTA}} {
		got := fetchList(staff.client, "/api/v1/submissions?assessment_id="+aid)
		if len(got.Submissions) != 2 {
			t.Fatalf("%s assessment submissions: want 2, got %d", staff.name, len(got.Submissions))
		}
		for _, s := range got.Submissions {
			if s.EffectiveVerdict == nil {
				t.Fatalf("%s should see unredacted verdict for assessment submission %s", staff.name, s.ID)
			}
		}
	}

	// 6. Unrelated Instructor (inst2) passing assessment_id does NOT see stuA/stuB assessment submissions.
	inst2Assess := fetchList(e.inst2, "/api/v1/submissions?assessment_id="+aid)
	if len(inst2Assess.Submissions) != 0 {
		t.Fatalf("unrelated inst2 should see 0 submissions for assessment %s, got %d", aid, len(inst2Assess.Submissions))
	}

	// 7. Admin sees all 5 submissions globally and can filter by status + verdict.
	adminAll := fetchList(e.admin, "/api/v1/submissions?limit=50")
	if len(adminAll.Submissions) != 5 {
		t.Fatalf("admin global list: want 5, got %d", len(adminAll.Submissions))
	}
	adminWrong := fetchList(e.admin, "/api/v1/submissions?status=Completed&verdict=WrongAnswer")
	if len(adminWrong.Submissions) != 2 {
		t.Fatalf("admin Completed+WrongAnswer: want 2, got %d", len(adminWrong.Submissions))
	}

	// A grader's personal history must skip the newer classmate's answer before
	// applying the page limit, and must not reveal withheld scores via a filter.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, assessPath+"/members", map[string]any{
		"user_id": e.ids["stua"], "role": "grader",
	}), http.StatusCreated, nil)
	mine := "/api/v1/submissions?view=mine&assessment_id=" + aid + "&limit=1"
	personal := fetchList(e.stuA, mine)
	if len(personal.Submissions) != 1 || personal.Submissions[0].ID != subAssessA.Submission.ID || personal.NextCursor != nil {
		t.Fatal("personal history must contain only the grader's own submission with no continuation")
	}
	if row := personal.Submissions[0]; row.EffectiveVerdict != nil || row.EffectivePoints != nil || row.GradebookPoints != nil {
		t.Fatal("personal history exposed a withheld result")
	}
	if filtered := fetchList(e.stuA, mine+"&verdict=Accepted"); len(filtered.Submissions) != 0 || filtered.NextCursor != nil {
		t.Fatal("personal history exposed a withheld verdict via filtering")
	}
	if personal := fetchList(e.admin, "/api/v1/submissions?view=mine&limit=1"); len(personal.Submissions) != 0 || personal.NextCursor != nil {
		t.Fatal("administrator's personal history included other users")
	}

	// Closing this activity tightens its policy. No old score, review state,
	// verdict filter or continuation cursor can reveal the withdrawn result.
	tight := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback", "after_assessment": "none"})
	path := "/api/v1/assessments/" + tight
	item := e.mountItem(t, e.inst1, tight, prob1, 40, nil)
	startAssessment(t, e.stuA, path)
	graded := submitAssessment(t, e.stuA, path+"/items/"+item, "4")
	evalID := graded.Evaluation.ID.String()
	awaitAssessmentEvaluation(t, e.inst1, evalID)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, evalRoute+evalID+"/reviews", map[string]any{
		"kind": "score_override", "normalized_score": 0.25, "comment": "withdrawn",
	}), http.StatusCreated, nil)
	filter := "/api/v1/submissions?problem_id=" + prob1 + "&verdict=Accepted&limit=1"
	before := fetchList(e.stuA, filter)
	if len(before.Submissions) != 1 || before.Submissions[0].ID != graded.Submission.ID || before.NextCursor == nil {
		t.Fatalf("missing authorized result before close: %+v", before)
	}
	if detail := getAssessmentSubmission(t, e.stuA, graded.Submission.ID.String()); detail.GradebookPoints == nil || *detail.GradebookPoints != 10 {
		t.Fatal("submission detail lost the current gradebook selection")
	}
	if detail := scheduleEvaluation(t, e.stuA, evalID); detail["effective_points"] != 10.0 || detail["has_review_record"] != true {
		t.Fatalf("missing reviewed points: %+v", detail)
	}
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/close", nil), http.StatusNoContent, nil)
	after := fetchList(e.stuA, filter)
	if len(after.Submissions) != 1 || after.Submissions[0].ID != subA1.Submission.ID || after.NextCursor != nil {
		t.Fatalf("hidden result affected visible practice page: %+v", after)
	}
	visible := fetchList(e.stuA, "/api/v1/submissions?assessment_id="+tight)
	if len(visible.Submissions) != 1 {
		t.Fatalf("submission must remain reachable: %+v", visible)
	}
	for _, view := range []service.SubmissionView{visible.Submissions[0], getAssessmentSubmission(t, e.stuA, graded.Submission.ID.String())} {
		if view.EffectivePoints != nil || view.GradebookPoints != nil || view.EffectiveVerdict != nil || view.EffectiveNormalizedScore != nil || view.HasReviewRecord || view.ScoredPortion != nil {
			t.Fatalf("withdrawn submission result: %+v", view)
		}
	}
	var history struct {
		Evaluations []service.EvaluationView `json:"evaluations"`
	}
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+graded.Submission.ID.String()+"/evaluations", nil), http.StatusOK, &history)
	if len(history.Evaluations) != 1 {
		t.Fatalf("missing run: %+v", history)
	}
	for _, run := range []service.EvaluationView{history.Evaluations[0], getAssessmentEvaluation(t, e.stuA.DoJSON(t, http.MethodGet, evalRoute+evalID, nil))} {
		if run.Verdict != nil || run.EffectiveNormalizedScore != nil || run.AutoNormalizedScore != nil || run.EffectivePoints != nil || run.HasReviewRecord || run.Summary != "" || run.Report != nil {
			t.Fatalf("withdrawn evaluation result: %+v", run)
		}
	}
}

type sseEvalFrame struct {
	Event string
	Raw   string
	Eval  service.EvaluationView
}

func readSSEFrames(t *testing.T, resp *http.Response) []sseEvalFrame {
	t.Helper()
	defer resp.Body.Close()

	var frames []sseEvalFrame
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var eventName string
	var dataLines []string
	flush := func() {
		if len(dataLines) == 0 {
			eventName = ""
			return
		}
		raw := strings.Join(dataLines, "\n")
		var env struct {
			Evaluation service.EvaluationView `json:"evaluation"`
		}
		if err := json.Unmarshal([]byte(raw), &env); err != nil {
			t.Fatalf("unmarshal SSE frame %q: %v", raw, err)
		}
		frames = append(frames, sseEvalFrame{
			Event: eventName,
			Raw:   raw,
			Eval:  env.Evaluation,
		})
		eventName = ""
		dataLines = nil
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			flush()
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE comment keepalive
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventName = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
		} else if strings.HasPrefix(line, "data:") {
			dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		t.Fatalf("read SSE stream: %v", err)
	}
	flush()
	return frames
}

func openSSEStream(t *testing.T, ctx context.Context, baseURL string, cookie *http.Cookie, path string) *http.Response {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+path, nil)
	if err != nil {
		t.Fatalf("new SSE request: %v", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	if cookie != nil {
		req.AddCookie(cookie)
	}
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("do SSE request %s: %v", path, err)
	}
	return resp
}

func TestEvaluationSSE_LiveProgressTerminalAndAuthz(t *testing.T) {
	e := newAssessEnv(t, false)
	work := make(chan *simulsysv1.DispatchWorkUnit, 2)
	node := e.h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		Capabilities: []string{"plugin:builtin.objective@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{{
			PluginId:         "builtin.objective",
			Version:          "1.0.0",
			PluginApiVersion: "v1",
			ExecutionMode:    "single_shot",
			CircuitState:     "closed",
		}},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) { work <- req },
	})

	prob, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	created := createFreePracticeObjectiveSubmission(t, e.stuA, prob, "4")
	evalPath := "/api/v1/evaluations/" + created.Evaluation.ID.String() + "/events"

	// Wait until the Work Unit is dispatched so evaluation is Running.
	var wu *simulsysv1.DispatchWorkUnit
	select {
	case wu = <-work:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DispatchWorkUnit")
	}

	// Unauthenticated -> 401; unauthorized student B -> 403.
	unauthResp := openSSEStream(t, context.Background(), e.h.BaseURL(), nil, evalPath)
	unauthResp.Body.Close()
	if unauthResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("unauthenticated SSE: got %d, want 401", unauthResp.StatusCode)
	}
	forbResp := openSSEStream(t, context.Background(), e.h.BaseURL(), e.stuB.SessionCookie, evalPath)
	forbResp.Body.Close()
	if forbResp.StatusCode != http.StatusForbidden {
		t.Fatalf("stuB SSE: got %d, want 403", forbResp.StatusCode)
	}

	// Student A opens SSE stream.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp := openSSEStream(t, ctx, e.h.BaseURL(), e.stuA.SessionCookie, evalPath)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("stuA SSE: got %d, want 200", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		t.Fatalf("SSE Content-Type = %q, want text/event-stream", ct)
	}

	framesCh := make(chan []sseEvalFrame, 1)
	go func() {
		framesCh <- readSSEFrames(t, resp)
	}()

	// Allow initial snapshot subscription to settle, then send live progress + completion.
	time.Sleep(150 * time.Millisecond)
	if err := node.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Progress{
			Progress: &simulsysv1.WorkUnitProgress{
				LeaseId:        wu.GetLeaseId(),
				SeqNo:          1,
				CompletedCases: 2,
				TotalCases:     5,
				LogChunk:       []byte("running test 2/5\n"),
			},
		},
	}); err != nil {
		t.Fatalf("send progress: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	verdict, score := gradereport.VerdictAccepted, 1.0
	repJSON, _ := json.Marshal(gradereport.GradeReport{
		Verdict:         &verdict,
		NormalizedScore: &score,
		Summary:         "All passed",
	})
	if err := node.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Completed{
			Completed: &simulsysv1.WorkUnitCompleted{
				LeaseId:         wu.GetLeaseId(),
				SeqNo:           2,
				WorkUnitId:      wu.GetWorkUnitId(),
				AttemptNo:       wu.GetAttemptNo(),
				Succeeded:       true,
				CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
				UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
				GradeReportJson: repJSON,
			},
		},
	}); err != nil {
		t.Fatalf("send completed: %v", err)
	}

	var frames []sseEvalFrame
	select {
	case frames = <-framesCh:
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for SSE stream to close after terminal evaluation")
	}

	if len(frames) < 2 {
		t.Fatalf("expected at least initial + progress/terminal frames, got %d", len(frames))
	}
	sawProgress := false
	for _, f := range frames {
		if f.Eval.LiveProgress != nil && f.Eval.LiveProgress.CompletedCases == 2 && f.Eval.LiveProgress.TotalCases == 5 {
			sawProgress = true
		}
	}
	if !sawProgress {
		t.Fatalf("expected SSE live_progress frame with 2/5 completed cases, got frames: %+v", frames)
	}
	last := frames[len(frames)-1]
	if last.Eval.Status != gradereport.StatusCompleted || last.Eval.Verdict == nil || *last.Eval.Verdict != gradereport.VerdictAccepted || last.Eval.Report == nil {
		t.Fatalf("expected final SSE frame Completed/Accepted with report, got %+v", last.Eval)
	}
}

func TestEvaluationSSE_DuringAssessmentNoneRedactsAndNeverLeaks(t *testing.T) {
	e := newAssessEnv(t, false)
	work := make(chan *simulsysv1.DispatchWorkUnit, 2)
	node := e.h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		Capabilities: []string{"plugin:builtin.objective@^1.0"},
		Plugins: []*simulsysv1.PluginInfo{{
			PluginId:         "builtin.objective",
			Version:          "1.0.0",
			PluginApiVersion: "v1",
			ExecutionMode:    "single_shot",
			CircuitState:     "closed",
		}},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) { work <- req },
	})

	prob, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	aid := e.createAssessment(t, e.inst1, map[string]any{
		"during_assessment": "none",
		"after_assessment":  "full_feedback",
		"ends_at":           e.h.Clock.Now().Add(time.Hour),
	})
	assessPath := "/api/v1/assessments/" + aid
	if got := assessmentStatus(t, e.inst1, http.MethodPost, assessPath+"/members", map[string]any{
		"user_id": e.ids["stuta"],
		"role":    "grader",
	}); got != http.StatusCreated {
		t.Fatalf("grant grader: %d", got)
	}
	item := e.mountItem(t, e.inst1, aid, prob, 100, nil)
	startAssessment(t, e.stuA, assessPath)

	created := submitAssessment(t, e.stuA, assessPath+"/items/"+item, "4")
	evalPath := "/api/v1/evaluations/" + created.Evaluation.ID.String() + "/events"

	var wu *simulsysv1.DispatchWorkUnit
	select {
	case wu = <-work:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for DispatchWorkUnit")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	resp := openSSEStream(t, ctx, e.h.BaseURL(), e.stuA.SessionCookie, evalPath)
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		t.Fatalf("stuA SSE: got %d, want 200", resp.StatusCode)
	}

	framesCh := make(chan []sseEvalFrame, 1)
	go func() {
		framesCh <- readSSEFrames(t, resp)
	}()

	time.Sleep(150 * time.Millisecond)
	if err := node.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Progress{
			Progress: &simulsysv1.WorkUnitProgress{
				LeaseId:        wu.GetLeaseId(),
				SeqNo:          1,
				CompletedCases: 3,
				TotalCases:     10,
				LogChunk:       []byte("SECRET_HIDDEN_LOG_PAYLOAD"),
			},
		},
	}); err != nil {
		t.Fatalf("send progress: %v", err)
	}
	time.Sleep(150 * time.Millisecond)

	verdict, score := gradereport.VerdictAccepted, 1.0
	repJSON, _ := json.Marshal(gradereport.GradeReport{
		Verdict:         &verdict,
		NormalizedScore: &score,
		Summary:         "SECRET_SUMMARY_FEEDBACK",
	})
	if err := node.Send(&simulsysv1.NodeToPanelMessage{
		Payload: &simulsysv1.NodeToPanelMessage_Completed{
			Completed: &simulsysv1.WorkUnitCompleted{
				LeaseId:         wu.GetLeaseId(),
				SeqNo:           2,
				WorkUnitId:      wu.GetWorkUnitId(),
				AttemptNo:       wu.GetAttemptNo(),
				Succeeded:       true,
				CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
				UnitOutcome:     simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
				GradeReportJson: repJSON,
			},
		},
	}); err != nil {
		t.Fatalf("send completed: %v", err)
	}

	var frames []sseEvalFrame
	select {
	case frames = <-framesCh:
	case <-time.After(6 * time.Second):
		t.Fatal("timed out waiting for SSE stream to close after terminal evaluation")
	}

	if len(frames) == 0 {
		t.Fatal("expected at least one SSE frame")
	}
	for i, f := range frames {
		if strings.Contains(f.Raw, "SECRET_HIDDEN_LOG_PAYLOAD") || strings.Contains(f.Raw, "SECRET_SUMMARY_FEEDBACK") || strings.Contains(f.Raw, gradereport.VerdictAccepted) {
			t.Fatalf("frame %d leaked forbidden hidden data under during_assessment=none: %s", i, f.Raw)
		}
		if f.Eval.LiveProgress != nil || f.Eval.Verdict != nil || f.Eval.Report != nil || f.Eval.EffectiveNormalizedScore != nil {
			t.Fatalf("frame %d leaked redacted fields under during_assessment=none: %+v", i, f.Eval)
		}
	}
	last := frames[len(frames)-1]
	if last.Eval.Status != gradereport.StatusCompleted {
		t.Fatalf("expected final redacted frame status Completed, got %q", last.Eval.Status)
	}

	// Grader opening SSE on the now-terminal evaluation immediately receives full unredacted frame and closes.
	graderResp := openSSEStream(t, ctx, e.h.BaseURL(), e.stuTA.SessionCookie, evalPath)
	if graderResp.StatusCode != http.StatusOK {
		graderResp.Body.Close()
		t.Fatalf("grader SSE: got %d, want 200", graderResp.StatusCode)
	}
	graderFrames := readSSEFrames(t, graderResp)
	if len(graderFrames) != 1 || graderFrames[0].Eval.Verdict == nil || *graderFrames[0].Eval.Verdict != gradereport.VerdictAccepted || graderFrames[0].Eval.Report == nil {
		t.Fatalf("grader SSE on terminal eval: want 1 unredacted frame, got %+v", graderFrames)
	}
}
