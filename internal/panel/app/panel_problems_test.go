package app_test

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	nodeconfig "simulsys/internal/node/config"

	"simulsys/internal/panel/httpapi"
	"simulsys/internal/testkit"
)

func buildTestTar(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range files {
		hdr := &tar.Header{
			Name: name,
			Mode: 0o644,
			Size: int64(len(content)),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("write tar header %s: %v", name, err)
		}
		if _, err := tw.Write([]byte(content)); err != nil {
			t.Fatalf("write tar body %s: %v", name, err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("close tar: %v", err)
	}
	return buf.Bytes()
}

func validObjectiveDraftConfig(answerKey string) map[string]any {
	return map[string]any{
		"kind":   "single_choice",
		"points": 10,
		"options": []map[string]any{
			{"option_id": "3", "content_md": "3"},
			{"option_id": "4", "content_md": "4"},
			{"option_id": "5", "content_md": "5"},
		},
		"answer_key": answerKey,
	}
}

func TestPanel_ProblemDraftRBAC_SchemaValidation_DatasetBinding_AndDownloadAudit(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Import 2 instructors and 1 student.
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{"username": "inst_a", "email": "inst_a@simulsys.local", "display_name": "Inst A", "password": "InstPass123!", "global_role": "instructor"},
			{"username": "inst_b", "email": "inst_b@simulsys.local", "display_name": "Inst B", "password": "InstPass123!", "global_role": "instructor"},
			{"username": "stu_a", "email": "stu_a@simulsys.local", "display_name": "Stu A", "password": "StuPass123!", "global_role": "student"},
		},
	})
	var impBody struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	_ = json.NewDecoder(imp.Body).Decode(&impBody)
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import users failed: %d", imp.StatusCode)
	}
	userIDs := map[string]string{}
	for _, u := range impBody.Users {
		userIDs[u.Username] = u.ID
	}

	instA := h.Login(t, "inst_a", "InstPass123!")
	instB := h.Login(t, "inst_b", "InstPass123!")
	student := h.Login(t, "stu_a", "StuPass123!")

	// Register builtin.objective manifest on Panel.
	regResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/plugins", map[string]any{"manifest": sampleObjectiveManifest("1.0.0")})
	regResp.Body.Close()
	if regResp.StatusCode != http.StatusCreated {
		t.Fatalf("register plugin failed: %d", regResp.StatusCode)
	}

	// 1. Student CANNOT create problems (403).
	r := student.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Unauthorized",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   validObjectiveDraftConfig("4"),
	})
	r.Body.Close()
	if r.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for student creating problem, got %d", r.StatusCode)
	}

	// 2. Lenient draft validation: missing answer_key is allowed in draft.
	r = instA.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Incomplete Draft OK",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config": map[string]any{
			"items": []map[string]any{
				{"item_id": "q1", "kind": "single_choice", "prompt": "no answer yet", "points": 5},
			},
		},
	})
	var incompleteDraft struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(r.Body).Decode(&incompleteDraft)
	r.Body.Close()
	if r.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 for incomplete draft, got %d", r.StatusCode)
	}

	// 2b. Invalid JSON object is still rejected.
	r = instA.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Bad Schema Draft",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   []string{"not", "an", "object"}, // Array instead of object
	})
	code := decodeErrCode(t, r)
	r.Body.Close()
	if r.StatusCode != http.StatusBadRequest || code != httpapi.CodeValidationError {
		t.Fatalf("expected 400 VALIDATION_ERROR on non-object draft_config, got %d %s", r.StatusCode, code)
	}

	// 3. Inst A creates valid Problem -> defaults to private, draft_version=1, auto-granted Problem Maintainer.
	createResp := instA.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Math Quiz 1",
		"statement_md":   "# Solve carefully",
		"plugin_id":      "builtin.objective",
		"plugin_version": "1.0.0",
		"draft_config":   validObjectiveDraftConfig("4"),
	})
	var created struct {
		Problem struct {
			ID           string `json:"id"`
			Visibility   string `json:"visibility"`
			DraftVersion int64  `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(createResp.Body).Decode(&created)
	createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated || created.Problem.Visibility != "private" || created.Problem.DraftVersion != 1 {
		t.Fatalf("unexpected create problem response: status=%d body=%+v", createResp.StatusCode, created)
	}
	probID := created.Problem.ID

	// 4. Strict private isolation: Inst B and Student CANNOT read, list, or edit Inst A's private draft!
	for name, client := range map[string]*testkit.CookieClient{"inst_b": instB, "student": student} {
		gr := client.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID, nil)
		gr.Body.Close()
		if gr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s reading private problem, got %d", name, gr.StatusCode)
		}
		pr := client.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+probID, map[string]any{"title": "Hacked"})
		pr.Body.Close()
		if pr.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s editing private problem, got %d", name, pr.StatusCode)
		}
		lr := client.DoJSON(t, http.MethodGet, "/api/v1/problems", nil)
		var lb struct {
			Problems []map[string]any `json:"problems"`
		}
		_ = json.NewDecoder(lr.Body).Decode(&lb)
		lr.Body.Close()
		if lr.StatusCode != http.StatusOK || len(lb.Problems) != 0 {
			t.Fatalf("expected %s to list 0 private problems, got status=%d len=%d", name, lr.StatusCode, len(lb.Problems))
		}
	}

	// 5. Grant Problem Maintainer to Inst B -> Audit Log + Inst B can edit draft (with schema validation & draft_version++).
	grantResp := instA.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/maintainers", map[string]string{
		"user_id": userIDs["inst_b"],
	})
	grantResp.Body.Close()
	if grantResp.StatusCode != http.StatusCreated {
		t.Fatalf("grant maintainer failed: %d", grantResp.StatusCode)
	}

	// Inst B invalid draft update still rejected (non-object config).
	badPatch := instB.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+probID, map[string]any{
		"draft_config": []string{"not", "object"}, // not a JSON object
	})
	badPatch.Body.Close()
	if badPatch.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 on non-object draft_config PATCH, got %d", badPatch.StatusCode)
	}
	// Inst B valid draft update increments draft_version to 2.
	okPatch := instB.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+probID, map[string]any{
		"title":        "Math Quiz 1 (Edited)",
		"draft_config": validObjectiveDraftConfig("4"),
	})
	var patched struct {
		Problem struct {
			DraftVersion int64 `json:"draft_version"`
		} `json:"problem"`
	}
	_ = json.NewDecoder(okPatch.Body).Decode(&patched)
	okPatch.Body.Close()
	if okPatch.StatusCode != http.StatusOK || patched.Problem.DraftVersion != 2 {
		t.Fatalf("expected 200 & draft_version=2 on valid PATCH, got %d %+v", okPatch.StatusCode, patched)
	}

	// Inst A tries to publish the version observed before Inst B's edit.
	stalePublish := instA.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/publish", map[string]any{
		"expected_draft_version": created.Problem.DraftVersion,
	})
	stalePublish.Body.Close()
	if stalePublish.StatusCode != http.StatusConflict {
		t.Fatalf("publishing stale draft: got %d, want 409", stalePublish.StatusCode)
	}
	revisions := instA.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/revisions", nil)
	defer revisions.Body.Close()
	var listed struct {
		Revisions []json.RawMessage `json:"revisions"`
	}
	if err := json.NewDecoder(revisions.Body).Decode(&listed); err != nil || revisions.StatusCode != http.StatusOK || len(listed.Revisions) != 0 {
		t.Fatalf("stale publish must not create a revision: status=%d revisions=%d err=%v", revisions.StatusCode, len(listed.Revisions), err)
	}

	// Revoke Inst B -> Audit Log + Inst B immediately loses access.
	revResp := instA.DoJSON(t, http.MethodDelete, "/api/v1/problems/"+probID+"/maintainers/"+userIDs["inst_b"], nil)
	revResp.Body.Close()
	if revResp.StatusCode != http.StatusOK {
		t.Fatalf("revoke maintainer failed: %d", revResp.StatusCode)
	}
	afterRev := instB.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID, nil)
	afterRev.Body.Close()
	if afterRev.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for revoked maintainer, got %d", afterRev.StatusCode)
	}

	// 6. CAS Dataset upload & binding to Problem draft + pre-assembled hardlink view storage/datasets/<digest>/.
	badTar := buildTestTar(t, map[string]string{"../escape.txt": "nope"})
	badDS := doRawDataReq(t, http.MethodPost, h.BaseURL()+"/api/v1/problems/"+probID+"/dataset", badTar, map[string]string{
		httpapi.CSRFHeaderName: instA.CSRFToken,
		"Content-Type":         "application/x-tar",
	}, []*http.Cookie{instA.SessionCookie, instA.CSRFCookie})
	badDS.Body.Close()
	if badDS.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 rejecting path traversal dataset tar, got %d", badDS.StatusCode)
	}

	goodTar := buildTestTar(t, map[string]string{
		"cases/01.in":  "2 2\n",
		"cases/01.out": "4\n",
	})
	upDS := doRawDataReq(t, http.MethodPost, h.BaseURL()+"/api/v1/problems/"+probID+"/dataset", goodTar, map[string]string{
		httpapi.CSRFHeaderName: instA.CSRFToken,
		"Content-Type":         "application/x-tar",
	}, []*http.Cookie{instA.SessionCookie, instA.CSRFCookie})
	var dsOut struct {
		DatasetDigest string `json:"dataset_digest"`
		FileCount     int    `json:"file_count"`
		DraftVersion  int64  `json:"draft_version"`
		Manifest      struct {
			Entries []struct {
				Path   string `json:"path"`
				SHA256 string `json:"sha256"`
			} `json:"entries"`
		} `json:"manifest"`
	}
	_ = json.NewDecoder(upDS.Body).Decode(&dsOut)
	upDS.Body.Close()
	if upDS.StatusCode != http.StatusOK && upDS.StatusCode != http.StatusCreated {
		t.Fatalf("expected 200/201 uploading dataset tar, got %d", upDS.StatusCode)
	}
	if dsOut.DatasetDigest == "" || dsOut.FileCount != 2 || dsOut.DraftVersion != 3 {
		t.Fatalf("unexpected dataset upload output: %+v", dsOut)
	}
	// Verify single-node hardlink pre-assembly exists at storage/datasets/<digest>/cases/01.in!
	assembledFile := filepath.Join(h.StorageDir, "datasets", dsOut.DatasetDigest, "cases", "01.in")
	gotBytes, err := os.ReadFile(assembledFile)
	if err != nil || string(gotBytes) != "2 2\n" {
		t.Fatalf("expected pre-assembled dataset file at %s, got %q err=%v", assembledFile, string(gotBytes), err)
	}

	// 7. Switch problem to public and verify raw dataset download authz + Audit Log!
	pubPatch := instA.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+probID, map[string]any{"visibility": "public"})
	pubPatch.Body.Close()
	if pubPatch.StatusCode != http.StatusOK {
		t.Fatalf("switch problem to public failed: %d", pubPatch.StatusCode)
	}

	// Non-maintainer Inst B & Student MUST still be DENIED raw dataset download even on a public problem!
	for name, client := range map[string]*testkit.CookieClient{"inst_b": instB, "student": student} {
		r1 := doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsOut.DatasetDigest+"/manifest", nil, nil, []*http.Cookie{client.SessionCookie})
		r1.Body.Close()
		if r1.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s downloading /data/v1/datasets/.../manifest on public problem, got %d", name, r1.StatusCode)
		}
		r2 := client.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/dataset", nil)
		r2.Body.Close()
		if r2.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 for %s downloading /api/v1/problems/{id}/dataset on public problem, got %d", name, r2.StatusCode)
		}
	}

	// Problem Maintainer (Inst A) downloads raw dataset via /data/v1/ AND /api/v1/problems/{id}/dataset -> 200 + Audit Log!
	mResp := doRawDataReq(t, http.MethodGet, h.BaseURL()+"/data/v1/datasets/"+dsOut.DatasetDigest+"/blobs/"+dsOut.Manifest.Entries[0].SHA256, nil, nil, []*http.Cookie{instA.SessionCookie})
	blobBytes, _ := io.ReadAll(mResp.Body)
	mResp.Body.Close()
	if mResp.StatusCode != http.StatusOK || len(blobBytes) == 0 {
		t.Fatalf("expected 200 for Problem Maintainer /data/v1/ dataset blob download, got %d", mResp.StatusCode)
	}

	pDSResp := instA.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/dataset", nil)
	tarBytes, _ := io.ReadAll(pDSResp.Body)
	pDSResp.Body.Close()
	if pDSResp.StatusCode != http.StatusOK || len(tarBytes) == 0 {
		t.Fatalf("expected 200 for Problem Maintainer /api/v1/problems/{id}/dataset download, got %d", pDSResp.StatusCode)
	}

	// Admin also succeeds!
	adminDSResp := admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/dataset", nil)
	adminDSResp.Body.Close()
	if adminDSResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for Admin /api/v1/problems/{id}/dataset download, got %d", adminDSResp.StatusCode)
	}

	// Verify Audit Log contains maintainer_granted, maintainer_revoked, and 3 dataset_downloaded entries!
	for _, want := range []struct {
		action string
		minCnt int
	}{
		{"problem.maintainer_granted", 1},
		{"problem.maintainer_revoked", 1},
		{"problem.dataset_downloaded", 3},
	} {
		ar := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action="+want.action, nil)
		var ab struct {
			AuditLogs []map[string]any `json:"audit_logs"`
		}
		_ = json.NewDecoder(ar.Body).Decode(&ab)
		ar.Body.Close()
		if ar.StatusCode != http.StatusOK || len(ab.AuditLogs) < want.minCnt {
			t.Fatalf("expected >=%d audit logs for %q, got status=%d len=%d", want.minCnt, want.action, ar.StatusCode, len(ab.AuditLogs))
		}
	}
}

func TestPanel_ProblemDraftImmutableAndDiscard(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "draft-lifecycle-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	})

	create := func(title string) string {
		t.Helper()
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
			"title": title, "statement_md": "published statement", "plugin_id": "builtin.objective",
			"plugin_version": "1.0.0", "draft_config": validObjectiveDraftConfig("4"),
		})
		defer r.Body.Close()
		var body struct {
			Problem struct {
				ID string `json:"id"`
			} `json:"problem"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.StatusCode != http.StatusCreated {
			t.Fatalf("create problem: status=%d err=%v", r.StatusCode, err)
		}
		return body.Problem.ID
	}
	draftID := create("unpublished")
	for _, change := range []map[string]any{{"plugin_id": "another.plugin"}, {"plugin_version": "2.0.0"}} {
		r := admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+draftID, change)
		code := decodeErrCode(t, r)
		r.Body.Close()
		if r.StatusCode != http.StatusConflict || code != httpapi.CodePluginImmutable {
			t.Fatalf("plugin change: status=%d code=%s", r.StatusCode, code)
		}
	}
	r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+draftID+"/draft/discard", map[string]any{"latest_revision_id": nil})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("delete unpublished draft: %d", r.StatusCode)
	}
	r = admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+draftID, nil)
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound {
		t.Fatalf("deleted problem remains: %d", r.StatusCode)
	}

	create("another pending draft")
	id := create("published")
	upload := func(content string) string {
		t.Helper()
		r := admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/dataset", map[string]any{
			"files": []map[string]string{{"path": "data.txt", "content": content}},
		})
		defer r.Body.Close()
		var body struct {
			Digest string `json:"dataset_digest"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.StatusCode != http.StatusCreated {
			t.Fatalf("upload dataset: status=%d err=%v", r.StatusCode, err)
		}
		return body.Digest
	}
	publishedDigest := upload("original")
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/dataset/changes", map[string]any{"create_directories": []string{"published/empty"}})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("create published directory: %d", r.StatusCode)
	}
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/publish", nil)
	var published struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	var numbered struct {
		Problem struct {
			ProblemCode string `json:"slug"`
		} `json:"problem"`
	}
	if err := json.NewDecoder(r.Body).Decode(&published); err != nil || r.StatusCode != http.StatusCreated {
		t.Fatalf("publish: status=%d err=%v", r.StatusCode, err)
	}
	responseJSON(t, admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+id, nil), http.StatusOK, &numbered)
	if numbered.Problem.ProblemCode != "P1000" {
		t.Fatalf("first publish after creating and deleting unpublished drafts: got Problem Code %q, want P1000", numbered.Problem.ProblemCode)
	}
	r.Body.Close()
	r = admin.DoJSON(t, http.MethodPatch, "/api/v1/problems/"+id, map[string]any{
		"title": "changed", "statement_md": "changed", "visibility": "public", "draft_config": map[string]any{"changed": true},
	})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("change draft: %d", r.StatusCode)
	}
	upload("changed")
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/dataset/changes", map[string]any{"delete": []string{"published"}, "create_directories": []string{"changed"}})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("change directories: %d", r.StatusCode)
	}
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/draft/discard", map[string]any{"latest_revision_id": nil})
	r.Body.Close()
	if r.StatusCode != http.StatusConflict {
		t.Fatalf("stale delete confirmation: %d", r.StatusCode)
	}
	r = admin.DoJSON(t, http.MethodPost, "/api/v1/problems/"+id+"/draft/discard", map[string]any{"latest_revision_id": published.Revision.ID})
	r.Body.Close()
	if r.StatusCode != http.StatusOK {
		t.Fatalf("revert draft: %d", r.StatusCode)
	}
	r = admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+id, nil)
	var restored struct {
		Problem struct {
			Title      string         `json:"title"`
			Statement  string         `json:"statement_md"`
			Visibility string         `json:"visibility"`
			Digest     string         `json:"draft_dataset_digest"`
			Config     map[string]any `json:"draft_config"`
			Latest     string         `json:"latest_revision_id"`
		} `json:"problem"`
	}
	if err := json.NewDecoder(r.Body).Decode(&restored); err != nil || r.StatusCode != http.StatusOK {
		t.Fatalf("read restored draft: status=%d err=%v", r.StatusCode, err)
	}
	r.Body.Close()
	if restored.Problem.Title != "published" || restored.Problem.Statement != "published statement" || restored.Problem.Visibility != "private" ||
		restored.Problem.Digest != publishedDigest || restored.Problem.Latest != published.Revision.ID ||
		restored.Problem.Config["kind"] != "single_choice" || restored.Problem.Config["changed"] != nil {
		t.Fatalf("incorrect restored draft: %+v", restored.Problem)
	}
	r = admin.DoJSON(t, http.MethodGet, "/api/v1/problems/"+id+"/dataset/summary", nil)
	var workspace struct {
		Directories []string `json:"directories"`
	}
	if err := json.NewDecoder(r.Body).Decode(&workspace); err != nil {
		t.Fatal(err)
	}
	r.Body.Close()
	if len(workspace.Directories) != 1 || workspace.Directories[0] != "published/empty" {
		t.Fatalf("incorrect restored directories: %v", workspace.Directories)
	}
}

func TestPanel_ProblemCodeSkipsReservedCodeAndSurvivesPublish(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	registerRealObjectiveManifest(t, admin)
	h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "problem-code-node"
		cfg.EnabledPlugins = []string{"builtin.objective"}
	})

	const problems = "/api/v1/problems"
	type problemResponse struct {
		Problem struct {
			ID          string `json:"id"`
			ProblemCode string `json:"slug"`
		} `json:"problem"`
	}
	create := func(title, code string) string {
		t.Helper()
		req := map[string]any{
			"title":          title,
			"statement_md":   "What is 2 + 2?",
			"plugin_id":      "builtin.objective",
			"plugin_version": "1.0.0",
			"draft_config":   validObjectiveDraftConfig("4"),
		}
		if code != "" {
			req["slug"] = code
		}
		var body problemResponse
		responseJSON(t, admin.DoJSON(t, http.MethodPost, problems, req), http.StatusCreated, &body)
		if body.Problem.ProblemCode != code {
			t.Fatalf("create %s: got Problem Code %q, want %q", title, body.Problem.ProblemCode, code)
		}
		return problems + "/" + body.Problem.ID
	}
	publish := func(path, wantCode string, wantRevision int) {
		t.Helper()
		var published struct {
			Revision struct {
				Number int `json:"revision_no"`
			} `json:"revision"`
		}
		responseJSON(t, admin.DoJSON(t, http.MethodPost, path+"/publish", nil), http.StatusCreated, &published)
		var body problemResponse
		responseJSON(t, admin.DoJSON(t, http.MethodGet, path, nil), http.StatusOK, &body)
		if published.Revision.Number != wantRevision || body.Problem.ProblemCode != wantCode {
			t.Fatalf("publish %s: got revision %d with Problem Code %q, want revision %d with %q",
				path, published.Revision.Number, body.Problem.ProblemCode, wantRevision, wantCode)
		}
	}

	manual := create("Manually numbered", "P1000")
	first := create("First unnumbered", "")
	next := create("Next unnumbered", "")
	publish(first, "P1001", 1)
	publish(manual, "P1000", 1)
	publish(first, "P1001", 2)
	publish(next, "P1002", 1)
}
