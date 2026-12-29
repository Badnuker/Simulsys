package app_test

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/app"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/service"
	"simulsys/internal/testkit"
)

func uploadAnswerImage(t *testing.T, e *assessEnv, path string, data []byte, status int) (string, string) {
	t.Helper()
	var result struct {
		ID     string `json:"reference_id"`
		SHA256 string `json:"sha256"`
	}
	url := e.h.BaseURL() + strings.Replace(path, "/api/", "/data/", 1) + "/uploads/attachments?inline_image=1&name=diagram.png"
	res := doRawDataReq(t, http.MethodPost, url, data, map[string]string{httpapi.CSRFHeaderName: e.stuA.CSRFToken}, []*http.Cookie{e.stuA.SessionCookie, e.stuA.CSRFCookie})
	responseJSON(t, res, status, &result)
	return result.ID, result.SHA256
}

func imageAnswer(id, digest string, files ...map[string]any) map[string]any {
	body := subjectiveAnswer("![diagram](answer-image:"+id+")", files...)
	body["answer_payload"].(map[string]any)["content"].(map[string]any)["inline_images"] = map[string]string{id: digest}
	return body
}

func diagram(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewGray(image.Rect(0, 0, 1, 1))); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestAnswerImagesAssessment(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(c *nodeconfig.NodeConfig) { c.EnabledPlugins = []string{"builtin.subjective"} })
	id := createSubjectiveProblem(t, e, strings.Replace(fileConfig, `"file"`, `"online","min_words":2`, 1))
	rev := e.publish(t, e.inst2, id)
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback"})
	path := "/api/v1/assessments/" + aid
	item := path + "/items/" + e.mountItem(t, e.inst1, aid, id, 10, nil)
	other := path + "/items/" + e.mountItem(t, e.inst1, aid, id, 10, nil)
	startAssessment(t, e.stuA, path)
	startAssessment(t, e.stuB, path)
	data := diagram(t)
	ref, digest := uploadAnswerImage(t, e, item, data, 201)
	body := imageAnswer(ref, digest)
	var result service.CreateSubmissionResult
	responseJSON(t, e.stuA.DoJSON(t, "POST", item+"/submissions", body), 201, &result)
	view := waitForEvaluationStatus(t, e.inst1, result, "AwaitingReview")
	missingWords := false
	for _, stage := range view.Report.Stages {
		for _, check := range stage.CaseRuns {
			if check.Verdict == "WrongAnswer" && strings.Contains(check.Note, "at least 2") {
				missingWords = true
			}
		}
	}
	if view.Report.Metrics["word_count"] != float64(0) || !missingWords {
		t.Fatalf("image-only submission should miss two-word minimum: %+v", view.Report)
	}
	url := "/data/v1/submissions/" + result.Submission.ID.String() + "/artifacts/" + digest
	for _, user := range []*testkit.CookieClient{e.stuA, e.inst1} {
		response := user.DoJSON(t, "GET", url, nil)
		got, err := io.ReadAll(response.Body)
		response.Body.Close()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("reading submitted image: %d %v", response.StatusCode, err)
		}
	}
	for _, user := range []*testkit.CookieClient{e.stuB, e.inst2} {
		responseJSON(t, user.DoJSON(t, "GET", url, nil), 403, nil)
	}
	responseJSON(t, e.stuB.DoJSON(t, "GET", "/data/v1/uploads/attachments/"+digest, nil), 403, nil)
	responseJSON(t, e.stuB.DoJSON(t, "POST", item+"/submissions", body), 400, nil)
	responseJSON(t, e.stuA.DoJSON(t, "POST", other+"/submissions", body), 400, nil)
	body["problem_revision_id"] = rev
	responseJSON(t, e.stuA.DoJSON(t, "POST", "/api/v1/problems/"+id+"/submissions", body), 400, nil)
}

func TestAnswerImagesPractice(t *testing.T) {
	data := diagram(t)
	const MB = 1 << 20
	e := newAssessEnv(t, false, testkit.WithPanelOptions(app.WithBlobQuotas(blobstore.Quotas{
		MaxSubmissionAttachment: MB, MaxSubmissionAttachments: 1, MaxSubmissionTotal: MB + int64(len(data)),
	})))
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(c *nodeconfig.NodeConfig) { c.EnabledPlugins = []string{"builtin.subjective"} })
	publish := func(mode string) (string, string) {
		t.Helper()
		id := createSubjectiveProblem(t, e, strings.Replace(fileConfig, `"file"`, mode, 1))
		path := "/api/v1/problems/" + id
		return path + "/submissions", path + "/revisions/" + e.publish(t, e.inst2, id)
	}
	submit, upload := publish(`"mixed","mixed_requirement":"both","max_total_mb":1,"allowed_extensions":[".pdf"]`)
	uploadAnswerImage(t, e, upload, data[:len(data)/2], 400)
	uploadAnswerImage(t, e, upload, []byte(`<svg></svg>`), 400)
	uploadAnswerImage(t, e, upload, make([]byte, MB+1), 413)
	ref, digest := uploadAnswerImage(t, e, upload, data, 201)
	file := e.uploadAnswer(t, upload, "report.pdf", MB, 201)
	invalid := func(body map[string]any) {
		t.Helper()
		responseJSON(t, e.stuA.DoJSON(t, "POST", submit, body), 400, nil)
	}
	invalid(imageAnswer(ref, digest))
	invalid(imageAnswer(ref, file["sha256"].(string), file))
	invalid(imageAnswer(file["reference_id"].(string), file["sha256"].(string), file))
	invalid(subjectiveAnswer("![diagram](https://example.org/image.png)", file))
	invalid(subjectiveAnswer("![diagram](answer-image:"+ref+")", file))
	inCode := imageAnswer(ref, digest, file)
	inCode["answer_payload"].(map[string]any)["content"].(map[string]any)["text"] = "`![diagram](answer-image:" + ref + ")`"
	invalid(inCode)
	second, _ := uploadAnswerImage(t, e, upload, data, 200)
	tooLarge := imageAnswer(ref, digest, file)
	content := tooLarge["answer_payload"].(map[string]any)["content"].(map[string]any)
	content["text"] = content["text"].(string) + "![second](answer-image:" + second + ")"
	content["inline_images"].(map[string]string)[second] = digest
	invalid(tooLarge)
	var result service.CreateSubmissionResult
	responseJSON(t, e.stuA.DoJSON(t, "POST", submit, imageAnswer(ref, digest, file)), 201, &result)
	if view := waitForEvaluationStatus(t, e.stuA, result, "Completed"); view.Verdict == nil || *view.Verdict != "SelfCheck" {
		t.Fatalf("expected self-check: %+v", view)
	}
	for _, mode := range []string{`"online","allow_inline_images":false`, `"file"`} {
		submit, upload = publish(mode)
		uploadAnswerImage(t, e, upload, data, 400)
		invalid(imageAnswer(ref, digest))
	}
}
