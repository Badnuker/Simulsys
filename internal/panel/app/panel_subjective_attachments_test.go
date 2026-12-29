package app_test

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"net/http"
	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
	"simulsys/internal/testkit"
	"strings"
	"testing"

	nodeconfig "simulsys/internal/node/config"
)

const fileConfig = `{"answer_mode":"file","manual_grading":{"mode":"holistic","max_points":10}}`

func TestSubjectiveAttachments_Publication(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	for _, tt := range []struct {
		fields string
		valid  bool
	}{
		{"", true}, {`"max_attachment_mb":10,`, true}, {`"max_attachment_mb":50,`, true},
		{`"max_attachment_mb":100,`, false}, {`"max_total_mb":51,`, false},
		{`"max_attachments":0,`, false}, {`"max_attachment_mb":1.5,`, false}, {`"max_total_mb":-1,`, false},
		{`"allowed_extensions":[".pdf",".dwg"],`, true}, {`"allowed_extensions":["*.pdf"],`, false},
	} {
		id := createSubjectiveProblem(t, e, "{"+tt.fields+fileConfig[1:])
		if tt.valid {
			e.publish(t, e.inst2, id)
		} else {
			responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/publish", nil), http.StatusBadRequest, nil)
		}
	}
	inactive := strings.Replace(fileConfig, `"file"`, `"online","max_attachment_mb":100,"max_total_mb":-2`, 1)
	e.publish(t, e.inst2, createSubjectiveProblem(t, e, inactive))
}

func (e *assessEnv) uploadAnswer(t *testing.T, path, name string, n, want int, previous ...map[string]any) map[string]any {
	t.Helper()
	path = strings.Replace(path, "/api/", "/data/", 1) + "/uploads/attachments?name=" + name
	for _, att := range previous {
		path += "&attached=" + att["reference_id"].(string)
	}
	var result map[string]any
	resp := doRawDataReq(t, http.MethodPost, e.h.BaseURL()+path, bytes.Repeat([]byte(name[:1]), n), map[string]string{httpapi.CSRFHeaderName: e.stuA.CSRFToken}, []*http.Cookie{e.stuA.SessionCookie, e.stuA.CSRFCookie})
	responseJSON(t, resp, want, &result)
	return map[string]any{"reference_id": result["reference_id"], "sha256": result["sha256"], "name": name, "size_bytes": result["size_bytes"]}
}

func TestSubjectiveAttachments_Practice(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(c *nodeconfig.NodeConfig) { c.EnabledPlugins = []string{"builtin.subjective"} })
	id := createSubjectiveProblem(t, e, fileConfig)
	rev := e.publish(t, e.inst2, id)
	path := "/api/v1/problems/" + id
	upload := path + "/revisions/" + rev
	var limits struct {
		Count      int   `json:"count"`
		FileBytes  int64 `json:"file_bytes"`
		TotalBytes int64 `json:"total_bytes"`
	}
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, "/data/v1/uploads/attachment-limits", nil), 200, &limits)
	if limits.Count != 5 || limits.FileBytes != 50<<20 || limits.TotalBytes != 50<<20 {
		t.Fatalf("inherited limits %+v", limits)
	}
	x := e.uploadAnswer(t, upload, "answer.pdf", 10, 201)
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path+"/submissions", subjectiveAnswer("")), 400, nil)
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path+"/submissions", subjectiveAnswer("ignored")), 400, nil)
	responseJSON(t, e.stuB.DoJSON(t, http.MethodPost, path+"/submissions", subjectiveAnswer("", x)), 400, nil)
	body := subjectiveAnswer("", x)
	body["answer_payload"].(map[string]any)["content"] = map[string]any{}
	var answer service.CreateSubmissionResult
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path+"/submissions", body), 201, &answer)
	view := waitForEvaluationStatus(t, e.stuA, answer, "Completed")
	if view.Verdict == nil || *view.Verdict != "SelfCheck" || view.EffectiveNormalizedScore != nil {
		t.Fatalf("file practice should finish unscored: %+v", view)
	}
	e.publish(t, e.inst2, id)
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path+"/submissions", body), 400, nil)
}

func TestSubjectiveAttachments_Completeness(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(c *nodeconfig.NodeConfig) { c.EnabledPlugins = []string{"builtin.subjective"} })
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback"})
	path := "/api/v1/assessments/" + aid
	items := map[string]string{}
	for _, req := range []string{"file-only", "either", "online", "file", "both"} {
		cfg := fileConfig
		if req != "file-only" {
			cfg = strings.Replace(fileConfig, `"file"`, `"mixed","mixed_requirement":"`+req+`","answer_template_md":"## Heading","min_words":2`, 1)
		} else {
			cfg = strings.Replace(fileConfig, `"file"`, `"file","min_words":2.5,"max_words":1,"answer_template_md":"## Hidden"`, 1)
		}
		id := createSubjectiveProblem(t, e, cfg)
		e.publish(t, e.inst2, id)
		items[req] = path + "/items/" + e.mountItem(t, e.inst1, aid, id, 10, nil)
	}
	startAssessment(t, e.stuA, path)
	for _, tt := range []struct {
		req, text         string
		attached, missing bool
	}{
		{"file-only", "", true, false}, {"either", "", true, false}, {"either", "two words", false, false},
		{"online", "", true, true}, {"online", "two words", false, false}, {"file", "", true, false}, {"file", "two words", false, true},
		{"both", "", true, true}, {"both", "two words", false, true}, {"both", "two words", true, false},
		{"both", "## Heading", true, true}, {"either", "## Heading", true, false}, {"both", "## Heading short", true, true},
	} {
		item := items[tt.req]
		var files []map[string]any
		if tt.attached {
			files = append(files, e.uploadAnswer(t, item, tt.req+".pdf", len(tt.req)+len(tt.text), 201))
		}
		body := subjectiveAnswer(tt.text, files...)
		if tt.text == "" {
			body["answer_payload"].(map[string]any)["content"] = map[string]any{}
		}
		var sub service.CreateSubmissionResult
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, item+"/submissions", body), 201, &sub)
		view := waitForEvaluationStatus(t, e.inst1, sub, "AwaitingReview")
		missing := false
		for _, stage := range view.Report.Stages {
			for _, check := range stage.CaseRuns {
				if check.Verdict == "WrongAnswer" && check.Note != "" {
					missing = true
				}
			}
		}
		if missing != tt.missing {
			t.Fatalf("%+v preflight: %+v", tt, view.Report)
		}
	}
	empty := submitSubjective(t, e.stuA, items["file-only"], "")
	view := waitForEvaluationStatus(t, e.inst1, empty, "Completed")
	if view.AutoNormalizedScore == nil || *view.AutoNormalizedScore != 0 {
		t.Fatal("empty attachment list should be unanswered")
	}
}

func TestSubjectiveAttachments_BindingAndLimits(t *testing.T) {
	const MB = 1 << 20
	quota := int64(50 * MB)
	e := newAssessEnv(t, false, testkit.WithPanelOptions(func(p *app.Panel) {
		app.WithBlobQuotas(blobstore.Quotas{MaxSubmissionAttachment: quota, MaxSubmissionAttachments: 2, MaxSubmissionTotal: 11 * MB})(p)
	}))
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(c *nodeconfig.NodeConfig) { c.EnabledPlugins = []string{"builtin.subjective"} })
	cfg := strings.Replace(fileConfig, `"file"`, `"file","max_attachments":2,"max_attachment_mb":10,"max_total_mb":11,"allowed_extensions":[".pdf"]`, 1)
	p := createSubjectiveProblem(t, e, cfg)
	rev := e.publish(t, e.inst2, p)
	aid := e.createAssessment(t, e.inst1, nil)
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 10, nil)
	other := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 10, nil)
	startAssessment(t, e.stuA, path)
	e.uploadAnswer(t, item, "x.exe", 1, 400)
	e.uploadAnswer(t, item, "x.pdf", 10*MB+1, 413)
	x := e.uploadAnswer(t, item, "X.PDF", 10*MB, 201)
	y := e.uploadAnswer(t, item, "y.pdf", MB, 201, x)
	e.uploadAnswer(t, item, "z.pdf", 1, 400, x, y)
	e.uploadAnswer(t, item, "z.pdf", MB+1, 413, x)
	z := e.uploadAnswer(t, item, "z.pdf", MB+1, 201)
	invalid := func(path string, atts ...map[string]any) {
		t.Helper()
		responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, path+"/submissions", subjectiveAnswer("", atts...)), 400, nil)
	}
	invalid(item, x, z)
	invalid(item, x, y, z)
	invalid(other, x)
	for key, value := range map[string]any{"size_bytes": 1, "name": "renamed.pdf", "reference_id": y["reference_id"], "kind": "url"} {
		bad := maps.Clone(x)
		bad[key] = value
		invalid(item, bad)
	}
	var sub struct {
		Submission struct {
			ID string `json:"id"`
		} `json:"submission"`
	}
	body := subjectiveAnswer("", x, y)
	body["answer_payload"].(map[string]any)["content"] = map[string]any{}
	responseJSON(t, e.stuA.DoJSON(t, http.MethodPost, item+"/submissions", body), 201, &sub)
	download := "/data/v1/submissions/" + sub.Submission.ID + "/artifacts/" + x["sha256"].(string)
	for _, c := range []*testkit.CookieClient{e.inst2, e.stuB} {
		responseJSON(t, c.DoJSON(t, http.MethodGet, download, nil), 403, nil)
	}
	quota = 5 * MB
	e.h.RestartPanel(t)
	var limits map[string]int64
	responseJSON(t, e.stuA.DoJSON(t, http.MethodGet, "/data/v1/uploads/attachment-limits", nil), 200, &limits)
	if limits["count"] != 2 || limits["file_bytes"] != 5*MB || limits["total_bytes"] != 11*MB {
		t.Fatalf("current limits: %+v", limits)
	}
	e.uploadAnswer(t, item, "a.pdf", 5*MB+1, 413)
	e.uploadAnswer(t, item, "a.pdf", 5*MB, 201)
	invalid(item, x)
	resp := e.inst1.DoJSON(t, http.MethodGet, download, nil)
	defer resp.Body.Close()
	data, err := io.ReadAll(resp.Body)
	if err != nil || resp.StatusCode != 200 || !bytes.Equal(data, bytes.Repeat([]byte("X"), 10*MB)) {
		t.Fatalf("historical download: %d length=%d %v", resp.StatusCode, len(data), err)
	}
	var frozen map[string]any
	responseJSON(t, e.inst1.DoJSON(t, http.MethodGet, item+"/revision", nil), 200, &frozen)
	if !strings.Contains(fmt.Sprint(frozen), rev) || !strings.Contains(fmt.Sprint(frozen), "max_attachment_mb:10") {
		t.Fatalf("revision changed: %v", frozen)
	}
}
