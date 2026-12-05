package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/testkit"
)

func TestAssessment_VisibilityAndSystemErrorQuota(t *testing.T) {
	e := newAssessEnv(t, false)
	work := make(chan *simulsysv1.DispatchWorkUnit, 1)
	node := e.h.StartFaultInjectingNode(t, testkit.FaultNodeConfig{
		Capabilities: []string{"plugin:builtin.objective@^1.0"},
		Plugins:      []*simulsysv1.PluginInfo{{PluginId: "builtin.objective", Version: "1.0.0", PluginApiVersion: "v1", ExecutionMode: "single_shot", CircuitState: "closed"}},
		OnValidateProblem: func(_ context.Context, req *simulsysv1.DispatchValidateProblem) (*simulsysv1.ValidateProblemResponse, bool) {
			return &simulsysv1.ValidateProblemResponse{ValidationRequestId: req.GetValidationRequestId(), Valid: true}, true
		},
		OnDispatchWork: func(_ context.Context, req *simulsysv1.DispatchWorkUnit) { work <- req },
	})
	p, _ := e.publishObjective(t, e.inst2, "public", validObjectiveDraftConfig("4"))
	aid := e.createAssessment(t, e.inst1, map[string]any{"max_submissions": 1, "during_assessment": "none", "ends_at": e.h.Clock.Now().Add(time.Minute)})
	path := "/api/v1/assessments/" + aid
	if got := assessmentStatus(t, e.inst1, http.MethodPost, path+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}); got != http.StatusCreated {
		t.Fatalf("grant grader: %d", got)
	}
	startAssessment(t, e.stuA, path)
	levels := []string{"none", "score_and_verdict_only", "case_summary", "full_feedback"}
	type asset struct {
		tag, sha   string
		visibility simulsysv1.Visibility
	}
	assets := []asset{
		{"public", testSHA256([]byte("public")), simulsysv1.Visibility_VISIBILITY_PUBLIC},
		{"after_close", testSHA256([]byte("after_close")), simulsysv1.Visibility_VISIBILITY_AFTER_CLOSE},
		{"hidden", testSHA256([]byte("hidden")), simulsysv1.Visibility_VISIBILITY_HIDDEN},
	}
	complete := func(result service.CreateSubmissionResult, valid bool) {
		t.Helper()
		var req *simulsysv1.DispatchWorkUnit
		select {
		case req = <-work:
		case <-time.After(3 * time.Second):
			t.Fatal("no work dispatch")
		}
		comp := &simulsysv1.WorkUnitCompleted{LeaseId: req.GetLeaseId(), SeqNo: 1, WorkUnitId: req.GetWorkUnitId(), AttemptNo: req.GetAttemptNo(), Succeeded: true, CompletionMode: simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED, UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED}
		if valid {
			verdict, score := "Accepted", 1.0
			stage := gradereport.StageReport{StageID: "checks", Verdict: verdict}
			report := gradereport.GradeReport{Verdict: &verdict, NormalizedScore: &score, Summary: "feedback"}
			for _, a := range assets {
				r := doRawDataReq(t, http.MethodPut, req.GetDataBaseUrl()+"/data/v1/nodes/"+node.NodeID().String()+"/blobs/"+a.sha, []byte(a.tag), map[string]string{"Authorization": "Bearer " + req.GetDataAccessToken(), "Content-Type": "text/plain"}, nil)
				r.Body.Close()
				if r.StatusCode != http.StatusCreated && r.StatusCode != http.StatusOK {
					t.Fatalf("node artifact upload: %d", r.StatusCode)
				}
				n := int64(len(a.tag))
				comp.ExportedArtifacts = append(comp.ExportedArtifacts, &simulsysv1.ArtifactRef{ArtifactId: a.tag, Name: a.tag, Sha256: a.sha, SizeBytes: n, Purpose: simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT, Visibility: a.visibility})
				report.Artifacts = append(report.Artifacts, gradereport.ArtifactRefReport{ArtifactID: a.tag, Name: a.tag, SHA256: a.sha, SizeBytes: n, Visibility: a.tag})
				stage.CaseRuns = append(stage.CaseRuns, gradereport.CaseRunReport{CaseID: a.tag, Verdict: verdict, Visibility: a.tag, Note: "case feedback"})
			}
			report.Stages = []gradereport.StageReport{stage}
			comp.GradeReportJson, _ = json.Marshal(report)
		} else {
			comp.GradeReportJson = []byte(`{"verdict":"Graded","normalized_score":1}`)
		}
		if err := node.Send(&simulsysv1.NodeToPanelMessage{Payload: &simulsysv1.NodeToPanelMessage_Completed{Completed: comp}}); err != nil {
			t.Fatal(err)
		}
		ev := awaitAssessmentEvaluation(t, e.inst1, result.Evaluation.ID.String())
		expected := "Accepted"
		if !valid {
			expected = "SystemError"
		}
		if ev.Verdict == nil || *ev.Verdict != expected {
			t.Fatalf("want %s: %+v", expected, ev)
		}
	}
	read := func(c *testkit.CookieClient, result service.CreateSubmissionResult) service.EvaluationView {
		t.Helper()
		return getAssessmentEvaluation(t, c.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+result.Evaluation.ID.String(), nil))
	}
	download := func(c *testkit.CookieClient, result service.CreateSubmissionResult, a asset, want int) {
		t.Helper()
		r := doRawDataReq(t, http.MethodGet, e.h.BaseURL()+"/data/v1/submissions/"+result.Submission.ID.String()+"/artifacts/"+a.sha, nil, map[string]string{"Range": "bytes=0-1"}, []*http.Cookie{c.SessionCookie})
		r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("download %s: got %d, want %d", a.tag, r.StatusCode, want)
		}
	}
	var last service.CreateSubmissionResult
	for i, level := range levels {
		item := e.mountItem(t, e.inst1, aid, p, 20, map[string]any{"policy_overrides": map[string]any{"during_assessment": level}})
		itemPath := path + "/items/" + item
		if i == 0 {
			bad := submitAssessment(t, e.stuA, itemPath, "4")
			complete(bad, false)
			// The only allowed attempt was refunded after the plugin failed with SystemError.
			for _, scenario := range []struct {
				user *testkit.CookieClient
				want string
			}{{e.stuA, ""}, {e.stuTA, "answer_key"}} {
				r := scenario.user.DoJSON(t, http.MethodGet, itemPath+"/revision", nil)
				if r.StatusCode != http.StatusOK {
					t.Fatalf("revision: %d", r.StatusCode)
				}
				var revision json.RawMessage
				decodeBody(t, r, &revision)
				exposed := strings.Contains(string(revision), "answer_key")
				if exposed != (scenario.want != "") || strings.Contains(string(revision), "dataset_digest") {
					t.Fatalf("wrong contextual revision view: %s", revision)
				}
			}
		}
		last = submitAssessment(t, e.stuA, itemPath, "4")
		complete(last, true)
		ev := read(e.stuA, last)
		switch level {
		case "none":
			if ev.Report != nil || ev.Verdict != nil || ev.EffectiveNormalizedScore != nil {
				t.Fatalf("none leaked evaluation: %+v", ev)
			}
			submission := getAssessmentSubmission(t, e.stuA, last.Submission.ID.String())
			if submission.EffectiveVerdict != nil || submission.EffectivePoints != nil || submission.EffectiveNormalizedScore != nil {
				t.Fatalf("none leaked score via submission: %+v", submission)
			}
			resp := e.stuA.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+last.Submission.ID.String()+"/evaluations", nil)
			var history struct {
				Evaluations []service.EvaluationView `json:"evaluations"`
			}
			decodeBody(t, resp, &history)
			if len(history.Evaluations) != 1 || history.Evaluations[0].Verdict != nil {
				t.Fatalf("none leaked evaluation history: %+v", history)
			}
		case "score_and_verdict_only":
			if ev.Report == nil || ev.Report.NormalizedScore == nil || *ev.Report.NormalizedScore != 1 || len(ev.Report.Stages) != 0 || ev.Summary != "" {
				t.Fatalf("score-only evaluation: %+v", ev)
			}
			evalPath := "/api/v1/evaluations/" + last.Evaluation.ID.String()
			responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, evalPath+"/reviews", map[string]any{
				"kind": "score_override", "normalized_score": 0.25,
			}), http.StatusCreated, nil)
			var history struct {
				Evaluations []service.EvaluationView `json:"evaluations"`
			}
			responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, "/api/v1/submissions/"+last.Submission.ID.String()+"/evaluations", nil),
				http.StatusOK, &history)
			if len(history.Evaluations) != 1 {
				t.Fatalf("wrong visible history: %+v", history)
			}
			for _, view := range []service.EvaluationView{read(e.stuA, last), history.Evaluations[0]} {
				if view.AutoNormalizedScore != nil || view.EffectiveNormalizedScore == nil ||
					*view.EffectiveNormalizedScore != 0.25 || view.Verdict == nil || *view.Verdict != "Accepted" {
					t.Fatalf("score-only override exposed old automatic score or lost effective result: %+v", view)
				}
			}
		default:
			if ev.Report == nil || len(ev.Report.Stages) != 1 || len(ev.Report.Stages[0].CaseRuns) != 1 || ev.Report.Stages[0].CaseRuns[0].CaseID != "public" {
				t.Fatalf("wrong visible cases: %+v", ev.Report)
			}
			if level == "case_summary" && (ev.Report.Stages[0].CaseRuns[0].Note != "" || len(ev.Report.Artifacts) != 0) {
				t.Fatalf("case summary leaked feedback: %+v", ev.Report)
			}
			if level == "full_feedback" && (ev.Report.Stages[0].CaseRuns[0].Note == "" || len(ev.Report.Artifacts) != 1) {
				t.Fatalf("full feedback withheld public content: %+v", ev.Report)
			}
		}
		for _, a := range assets {
			want := http.StatusForbidden
			if level == "full_feedback" && a.tag == "public" {
				want = http.StatusPartialContent
			}
			download(e.stuA, last, a, want)
		}
	}
	list := path + "/submissions"
	if got := assessmentStatus(t, e.inst2, http.MethodGet, list, nil); got != http.StatusForbidden {
		t.Fatalf("unrelated problem owner listing assessment submissions: %d", got)
	}
	var page struct {
		Submissions []service.SubmissionView `json:"submissions"`
	}
	decodeBody(t, e.stuTA.DoJSON(t, http.MethodGet, list, nil), &page)
	if len(page.Submissions) != 5 || page.Submissions[4].ID != last.Submission.ID {
		t.Fatalf("grader could not discover submissions: %+v", page)
	}
	if grader := read(e.stuTA, last); grader.Report == nil || len(grader.Report.Artifacts) != 3 {
		t.Fatalf("grader not granted full report: %+v", grader.Report)
	}
	for _, a := range assets {
		download(e.stuTA, last, a, http.StatusPartialContent)
	}
	download(e.inst2, last, assets[0], http.StatusForbidden) // owning the problem doesn't grant assessment access
	closedID := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "none"})
	closedPath := "/api/v1/assessments/" + closedID
	closedItem := e.mountItem(t, e.inst1, closedID, p, 20, nil)
	startAssessment(t, e.stuA, closedPath)
	closedResult := submitAssessment(t, e.stuA, closedPath+"/items/"+closedItem, "4")
	complete(closedResult, true)
	download(e.stuA, closedResult, assets[1], http.StatusForbidden)
	if got := assessmentStatus(t, e.inst1, http.MethodPost, closedPath+"/close", nil); got != http.StatusNoContent {
		t.Fatalf("explicit close: %d", got)
	}
	download(e.stuA, closedResult, assets[1], http.StatusPartialContent)
	download(e.stuB, last, assets[0], http.StatusForbidden)
	e.h.Clock.Advance(time.Minute)
	after := read(e.stuA, last)
	if after.Report == nil || len(after.Report.Artifacts) != 2 || len(after.Report.Stages[0].CaseRuns) != 2 {
		t.Fatalf("after assessment: %+v", after.Report)
	}
	download(e.stuA, last, assets[1], http.StatusPartialContent)
	download(e.stuA, last, assets[2], http.StatusForbidden)
	if got := assessmentStatus(t, e.inst1, http.MethodDelete, path+"/members/"+e.ids["stuta"]+"?role=grader", nil); got != http.StatusNoContent {
		t.Fatalf("revoke grader: %d", got)
	}
	download(e.stuTA, last, assets[0], http.StatusForbidden)
}

func TestAssessment_AttachmentUploadOwnership(t *testing.T) {
	e := newAssessEnv(t, true)
	problem, _ := e.publishObjective(t, e.inst1, "public", validObjectiveDraftConfig("4"))
	aid := e.createAssessment(t, e.inst1, map[string]any{"access_mode": "roster_only"})
	item := e.mountItem(t, e.inst1, aid, problem, 10, nil)
	api := "/api/v1/assessments/" + aid
	suffix := "/items/" + item
	upload := func(c *testkit.CookieClient, url string, want int) {
		t.Helper()
		r := doRawDataReq(t, http.MethodPost, e.h.BaseURL()+url, []byte("attachment"), map[string]string{"Content-Type": "text/plain", httpapi.CSRFHeaderName: c.CSRFToken}, []*http.Cookie{c.SessionCookie, c.CSRFCookie})
		r.Body.Close()
		if r.StatusCode != want {
			t.Fatalf("upload %s: got %d, want %d", url, r.StatusCode, want)
		}
	}
	scoped := "/data/v1/assessments/" + aid + suffix + "/uploads/attachments"
	upload(e.stuB, scoped, http.StatusForbidden)
	if code := assessmentStatus(t, e.inst1, http.MethodPost, api+"/members", map[string]any{"user_id": e.ids["stua"], "role": "participant"}); code != http.StatusCreated {
		t.Fatalf("roster grant: %d", code)
	}
	startAssessment(t, e.stuA, api)
	upload(e.stuB, "/data/v1/uploads/attachments", http.StatusCreated)
	submit := func(size int, want int) {
		t.Helper()
		body := assessmentAnswer("4")
		body["answer_payload"].(map[string]any)["attachments"] = []map[string]any{{"name": "answer.txt", "sha256": testSHA256([]byte("attachment")), "size_bytes": size}}
		if got := assessmentStatus(t, e.stuA, http.MethodPost, api+suffix+"/submissions", body); got != want {
			t.Fatalf("submission attachment: got %d, want %d", got, want)
		}
	}
	submit(10, http.StatusBadRequest)     // Same digest present in storage, but uploaded by someone else.
	upload(e.stuA, scoped, http.StatusOK) // CAS reuse creates a live reference owned by this user.
	submit(9, http.StatusBadRequest)
	submit(10, http.StatusCreated)
}
