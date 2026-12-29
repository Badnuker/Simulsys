package app_test

import (
	"bytes"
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

func TestGroupAnswerFiles(t *testing.T) {
	data := diagram(t)
	e := newAssessEnv(t, false, testkit.WithPanelOptions(app.WithBlobQuotas(blobstore.Quotas{
		MaxSubmissionAttachment: 1 << 20, MaxSubmissionAttachments: 3, MaxSubmissionTotal: 1 << 20,
	})))
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(c *nodeconfig.NodeConfig) { c.EnabledPlugins = []string{"builtin.subjective"} })
	var members []map[string]any
	for _, m := range []struct{ id, settings string }{
		{"essay", `"online"`}, {"pdf", `"file","allowed_extensions":[".pdf"]`}, {"photos", `"mixed","max_attachments":3,"allowed_extensions":[".png"]`},
	} {
		id := createSubjectiveProblem(t, e, strings.Replace(fileConfig, `"file"`, m.settings, 1))
		members = append(members, map[string]any{"member_id": m.id, "source_problem_id": id, "pinned_source_revision_id": e.publish(t, e.inst2, id), "points": 10})
	}
	group, rev := createAndPublishProblemGroup(t, e.inst2, "Portfolio", "Submit all three.", "public", members)
	path := "/api/v1/problems/" + group
	target := "/data/v1/problems/" + group + "/revisions/" + rev
	upload := func(member, name string, b []byte, inline bool, status int, others ...map[string]any) map[string]any {
		t.Helper()
		url := e.h.BaseURL() + target + "/uploads/attachments?name=" + name + "&member_id=" + member
		for _, other := range others {
			url += "&other=" + other["reference_id"].(string)
		}
		if inline {
			url += "&inline_image=1"
		}
		var file map[string]any
		res := doRawDataReq(t, http.MethodPost, url, b, map[string]string{httpapi.CSRFHeaderName: e.stuA.CSRFToken}, []*http.Cookie{e.stuA.SessionCookie, e.stuA.CSRFCookie})
		responseJSON(t, res, status, &file)
		return map[string]any{"member_id": member, "name": name, "reference_id": file["reference_id"], "sha256": file["sha256"], "size_bytes": file["size_bytes"]}
	}
	upload("essay", "report.pdf", data, false, 400)
	upload("pdf", "wrong.png", data, false, 400)
	upload("", "report.pdf", data, false, 400)
	image := upload("essay", "diagram.png", data, true, 201)
	photo := upload("photos", "photo.png", data, false, 200)
	pdf := upload("pdf", "report.pdf", []byte("report"), false, 201)
	answer := imageAnswer(image["reference_id"].(string), image["sha256"].(string))["answer_payload"].(map[string]any)["content"]
	content := map[string]any{"essay": answer}
	submit := func(client *testkit.CookieClient, status int, files ...map[string]any) service.CreateSubmissionResult {
		t.Helper()
		var result service.CreateSubmissionResult
		responseJSON(t, client.DoJSON(t, "POST", path+"/submissions", map[string]any{"answer_payload": map[string]any{"schema_version": "1", "content": content, "attachments": files}}), status, &result)
		return result
	}
	submit(e.stuA, 400, photo)
	submit(e.stuB, 400, pdf, photo)
	content["essay"], content["photos"] = map[string]string{"text": "text"}, answer
	submit(e.stuA, 400, pdf)
	content["essay"] = answer
	delete(content, "photos")
	large := upload("pdf", "large.pdf", make([]byte, 1<<20), false, 201)
	submit(e.stuA, 400, large, photo)
	upload("photos", "over.png", data, false, 413, large)
	second := upload("photos", "second.png", data, false, 200)
	third := upload("photos", "third.png", data, false, 200)
	submit(e.stuA, 400, pdf, photo, second, third)
	upload("pdf", "over.pdf", data, false, 413, photo, second, third)
	result := submit(e.stuA, 201, pdf, photo, second)
	for attempt := range 2 {
		if attempt == 1 {
			result.Evaluation = rejudgeSubmission(t, e.admin, result.Submission.ID, map[string]any{"reason": "Repeat portfolio"})
		}
		view := waitForEvaluationStatus(t, e.stuA, result, "Completed")
		if len(view.MemberEvaluations) != 3 {
			t.Fatalf("missing members: %+v", view)
		}
		for _, member := range view.MemberEvaluations {
			if member.Verdict == nil || *member.Verdict != "SelfCheck" {
				t.Fatalf("expected self-check for %s: %+v", member.MemberID, member)
			}
		}
	}
	base := "/data/v1/submissions/" + result.Submission.ID.String()
	artifact := base + "/artifacts/" + pdf["sha256"].(string)
	res := e.stuA.DoJSON(t, "GET", artifact+"?member_id=pdf", nil)
	got, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || string(got) != "report" {
		t.Fatalf("PDF: %s %v", got, err)
	}
	for _, url := range []string{artifact, artifact + "?member_id=photos", base + "/attachments.zip?member_id=photos&ref=" + photo["reference_id"].(string) + "&ref=" + pdf["reference_id"].(string)} {
		responseJSON(t, e.stuA.DoJSON(t, "GET", url, nil), 403, nil)
	}
	// Equal bytes can be a diagram on one member and an attachment on another.
	for _, id := range []string{"essay", "photos"} {
		res := e.stuA.DoJSON(t, "GET", base+"/artifacts/"+image["sha256"].(string)+"?member_id="+id, nil)
		got, err := io.ReadAll(res.Body)
		res.Body.Close()
		if err != nil || !bytes.Equal(got, data) {
			t.Fatalf("image for %s: %v %d", id, err, res.StatusCode)
		}
	}
	// An attachment-only hand-in must neither answer a sibling nor be dropped.
	aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "full_feedback"})
	assessment := "/api/v1/assessments/" + aid
	path = assessment + "/items/" + e.mountItem(t, e.inst1, aid, group, 30, nil)
	other := assessment + "/items/" + e.mountItem(t, e.inst1, aid, group, 30, nil)
	startAssessment(t, e.stuA, assessment)
	target = strings.Replace(path, "/api/", "/data/", 1)
	content = map[string]any{"essay": map[string]string{"text": "Proof"}}
	submit(e.stuA, 400, pdf)
	examPDF := upload("pdf", "exam.pdf", []byte("exam"), false, 201)
	examPDF["member_id"] = "photos"
	submit(e.stuA, 400, examPDF)
	examPDF["member_id"] = "pdf"
	result = submit(e.stuA, 201, examPDF)
	view := waitForEvaluationStatus(t, e.inst1, result, "AwaitingReview")
	for _, member := range view.MemberEvaluations {
		if member.MemberID == "photos" {
			if member.Status != "Completed" || member.EarnedPoints == nil || *member.EarnedPoints != 0 {
				t.Fatalf("unanswered sibling: %+v", member)
			}
		} else if member.Status != "AwaitingReview" {
			t.Fatalf("missing answer: %+v", member)
		}
	}
	path = other
	submit(e.stuA, 400, examPDF)
	url := "/data/v1/submissions/" + result.Submission.ID.String() + "/artifacts/" + examPDF["sha256"].(string)
	responseJSON(t, e.inst1.DoJSON(t, "GET", url+"?member_id=essay", nil), 403, nil)
	responseJSON(t, e.stuB.DoJSON(t, "GET", url+"?member_id=pdf", nil), 403, nil)
	responseJSON(t, e.inst1.DoJSON(t, "GET", base+"/artifacts/"+examPDF["sha256"].(string)+"?member_id=pdf", nil), 403, nil)
}
