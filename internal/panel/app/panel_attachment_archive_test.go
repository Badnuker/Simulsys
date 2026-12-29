package app_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/testkit"
)

func TestSubjectiveAttachments_Archive(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) { cfg.EnabledPlugins = []string{"builtin.subjective"} })
	p := createSubjectiveProblem(t, e, fileConfig)
	e.publish(t, e.inst2, p)
	assessment := func(grant bool) string {
		aid := e.createAssessment(t, e.inst1, map[string]any{"during_assessment": "score_and_verdict_only"})
		path := "/api/v1/assessments/" + aid
		item := path + "/items/" + e.mountItem(t, e.inst1, aid, p, 10, nil)
		if grant {
			responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, path+"/members", map[string]any{"user_id": e.ids["stuta"], "role": "grader"}), 201, nil)
		}
		startAssessment(t, e.stuA, path)
		return item
	}
	item := assessment(true)
	first := e.uploadAnswer(t, item, "x.png", 8, 201)
	second := e.uploadAnswer(t, item, "x.png", 4, 201, first)
	sub := submitSubjective(t, e.stuA, item, "", first, second)
	waitForEvaluationStatus(t, e.stuTA, sub, "AwaitingReview")
	other := assessment(false)
	private := e.uploadAnswer(t, other, "private.pdf", 17, 201)
	shared := e.uploadAnswer(t, other, "x.png", 8, 200, private)
	foreign := submitSubjective(t, e.stuA, other, "", private, shared)
	waitForEvaluationStatus(t, e.inst1, foreign, "AwaitingReview")
	if !sub.Submission.FileDownloadRestricted {
		t.Fatal("score-only feedback offered inaccessible files to the student")
	}

	base := "/data/v1/submissions/" + sub.Submission.ID.String()
	archive := base + "/attachments.zip?ref=" + first["reference_id"].(string)
	both := archive + "&ref=" + second["reference_id"].(string)
	single := base + "/artifacts/" + first["sha256"].(string)
	read := func(client *testkit.CookieClient, path string, status int) []byte {
		t.Helper()
		resp := client.DoJSON(t, http.MethodGet, path, nil)
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		if err != nil || resp.StatusCode != status {
			t.Fatalf("GET %s: got %d, want %d: %v %q", path, resp.StatusCode, status, err, body)
		}
		if status == 403 && (bytes.Contains(body, []byte("xxxxxxxx")) || bytes.Contains(body, []byte("pppppppp")) || bytes.HasPrefix(body, []byte("PK"))) {
			t.Fatal("denied request returned file data")
		}
		if status == 200 && (resp.Header.Get("Cache-Control") != "private, no-store" || resp.Header.Get("X-Content-Type-Options") != "nosniff") {
			t.Fatalf("unsafe attachment response: %v", resp.Header)
		}
		return body
	}
	for _, c := range []*testkit.CookieClient{e.inst2, e.stuA, e.stuB} {
		read(c, both, 403)
		read(c, single, 403)
	}
	for _, att := range []map[string]any{private, shared} {
		read(e.stuTA, archive+"&ref="+att["reference_id"].(string), 403)
	}
	foreignBase := "/data/v1/submissions/" + foreign.Submission.ID.String()
	read(e.stuTA, foreignBase+"/artifacts/"+private["sha256"].(string), 403)
	read(e.stuTA, foreignBase+"/attachments.zip?ref="+private["reference_id"].(string), 403)
	read(e.stuTA, base+"/artifacts/"+private["sha256"].(string), 403)
	if got := string(read(e.stuTA, single, 200)); got != "xxxxxxxx" {
		t.Fatalf("single attachment: %q", got)
	}
	data := read(e.stuTA, both, 200)
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 2 {
		t.Fatalf("invalid two-file archive: %v", err)
	}
	for i, want := range []string{"xxxxxxxx", "xxxx"} {
		f := z.File[i]
		if f.Name == z.File[1-i].Name {
			t.Fatal("duplicate file names would overwrite each other")
		}
		r, err := f.Open()
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(r)
		r.Close()
		if err != nil || string(got) != want {
			t.Fatalf("%s: got %q, want %q (%v)", f.Name, got, want, err)
		}
	}
	assertCorruptDownloadAborted(t, e, e.stuTA, both, second["sha256"].(string))
}

func assertCorruptDownloadAborted(t *testing.T, e *assessEnv, actor *testkit.CookieClient, path, digest string) {
	t.Helper()
	file, err := e.h.Panel.BlobService().LocalFS().BlobPath(digest)
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] ^= 1
	// Published blobs are read-only. Allow corruption only in this isolated fixture.
	if err := os.Chmod(file, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, data, 0o600); err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(http.MethodGet, e.h.BaseURL()+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(actor.SessionCookie)
	resp, err := http.DefaultClient.Do(req)
	if err == nil {
		defer resp.Body.Close()
		_, err = io.Copy(io.Discard, resp.Body)
	}
	if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("expected aborted transfer for corrupt blob, got %v", err)
	}
}
