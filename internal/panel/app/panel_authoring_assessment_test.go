package app_test

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	nodeconfig "simulsys/internal/node/config"

	"simulsys/internal/testkit"
)

func TestProblemDatasetSummary_AccessControlAndZeroDownloadAudit(t *testing.T) {
	e := newAssessEnv(t, false)
	registerSubjective(t, e)
	e.h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "dataset-summary-node"
		cfg.EnabledPlugins = []string{"builtin.subjective"}
	})

	// inst2 creates a public problem, uploads a 2-file dataset, and publishes Revision 1.
	var created struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	resp := e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title":          "Dataset Summary Test Problem",
		"statement_md":   "# Test",
		"visibility":     "public",
		"plugin_id":      "builtin.subjective",
		"plugin_version": "1.0.0",
		"draft_config":   json.RawMessage(subjectiveConfig),
	})
	responseJSON(t, resp, http.StatusCreated, &created)
	probID := created.Problem.ID

	// Before uploading a dataset, summary returns empty metadata without 404 or audit log.
	var emptySummary struct {
		DatasetDigest string `json:"dataset_digest"`
		FileCount     int    `json:"file_count"`
		TotalBytes    int64  `json:"total_bytes"`
		Files         []struct {
			Path      string `json:"path"`
			SizeBytes int64  `json:"size_bytes"`
			Mode      string `json:"mode"`
			SHA256    string `json:"sha256"`
		} `json:"files"`
	}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/dataset/summary", nil), http.StatusOK, &emptySummary)
	if emptySummary.DatasetDigest != "" || emptySummary.FileCount != 0 || emptySummary.TotalBytes != 0 || len(emptySummary.Files) != 0 {
		t.Fatalf("expected empty dataset summary before upload, got %+v", emptySummary)
	}

	// Upload a 2-file dataset.
	var uploadRes struct {
		DatasetDigest string `json:"dataset_digest"`
		FileCount     int    `json:"file_count"`
		TotalBytes    int64  `json:"total_bytes"`
	}
	uploadResp := e.inst2.DoJSON(t, http.MethodPost, "/api/v1/problems/"+probID+"/dataset", map[string]any{
		"files": []map[string]any{
			{"path": "cases/01.in", "content": "1 2\n", "mode": "0644"},
			{"path": "scripts/check.sh", "content": "#!/bin/sh\nexit 0\n", "mode": "0755"},
		},
	})
	responseJSON(t, uploadResp, http.StatusCreated, &uploadRes)
	revID := e.publish(t, e.inst2, probID)

	// Mount problem in an Assessment where inst1 is manager and stuTA is grader (NOT Problem Maintainer).
	aid := e.createAssessment(t, e.inst1, nil)
	e.mountItem(t, e.inst1, aid, probID, 100, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aid+"/members", map[string]any{
		"user_id": e.ids["stuta"],
		"role":    "grader",
	}), http.StatusCreated, nil)

	type summaryPayload struct {
		DatasetDigest string `json:"dataset_digest"`
		FileCount     int    `json:"file_count"`
		TotalBytes    int64  `json:"total_bytes"`
		Files         []struct {
			Path      string `json:"path"`
			SizeBytes int64  `json:"size_bytes"`
			Mode      string `json:"mode"`
			SHA256    string `json:"sha256"`
		} `json:"files"`
	}

	// Maintainer (inst2) and Admin can read both draft and revision dataset summaries.
	for _, actor := range []*testkit.CookieClient{e.inst2, e.admin} {
		for _, urlPath := range []string{
			"/api/v1/problems/" + probID + "/dataset/summary",
			"/api/v1/problems/" + probID + "/dataset/summary?revision_id=" + revID,
		} {
			r := actor.DoJSON(t, http.MethodGet, urlPath, nil)
			if r.StatusCode != http.StatusOK {
				t.Fatalf("GET %s expected 200, got %d", urlPath, r.StatusCode)
			}
			var raw json.RawMessage
			decodeBody(t, r, &raw)
			if strings.Contains(string(raw), "#!/bin/sh") || strings.Contains(string(raw), "1 2") {
				t.Fatalf("dataset summary must not leak file contents: %s", raw)
			}
			var s summaryPayload
			if err := json.Unmarshal(raw, &s); err != nil {
				t.Fatalf("unmarshal summary: %v", err)
			}
			if s.DatasetDigest != uploadRes.DatasetDigest || s.FileCount != 2 || s.TotalBytes != uploadRes.TotalBytes || len(s.Files) != 2 {
				t.Fatalf("unexpected dataset summary: %+v", s)
			}
			if s.Files[0].Path != "cases/01.in" || s.Files[0].Mode != "0644" || s.Files[0].SizeBytes != 4 || len(s.Files[0].SHA256) != 64 {
				t.Fatalf("unexpected file[0]: %+v", s.Files[0])
			}
			if s.Files[1].Path != "scripts/check.sh" || s.Files[1].Mode != "0755" || len(s.Files[1].SHA256) != 64 {
				t.Fatalf("unexpected file[1]: %+v", s.Files[1])
			}
		}
	}

	// Access control: non-maintainer Assessment Grader (stuTA), non-maintainer Assessment Manager (inst1), and Student (stuA) must get 403.
	for name, denied := range map[string]*testkit.CookieClient{
		"assessment_grader_stuta":  e.stuTA,
		"assessment_manager_inst1": e.inst1,
		"student_stua":             e.stuA,
	} {
		for _, urlPath := range []string{
			"/api/v1/problems/" + probID + "/dataset/summary",
			"/api/v1/problems/" + probID + "/dataset/summary?revision_id=" + revID,
		} {
			r := denied.DoJSON(t, http.MethodGet, urlPath, nil)
			r.Body.Close()
			if r.StatusCode != http.StatusForbidden {
				t.Fatalf("%s GET %s: expected 403, got %d", name, urlPath, r.StatusCode)
			}
		}
	}

	// Invalid revision_id returns 400.
	badRev := e.inst2.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/dataset/summary?revision_id=not-a-uuid", nil)
	badRev.Body.Close()
	if badRev.StatusCode != http.StatusBadRequest {
		t.Fatalf("invalid revision_id expected 400, got %d", badRev.StatusCode)
	}

	staleFile := e.inst2.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+"/dataset/file?path=cases%2F01.in&dataset_digest=stale", nil)
	responseJSON(t, staleFile, http.StatusConflict, nil)

	// Zero problem.dataset_downloaded audit events must have been emitted by dataset/summary reads.
	var auditOut struct {
		AuditLogs []struct {
			Action string `json:"action"`
		} `json:"audit_logs"`
	}
	responseJSON(t, e.admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action=problem.dataset_downloaded", nil), http.StatusOK, &auditOut)
	if len(auditOut.AuditLogs) != 0 {
		t.Fatalf("dataset/summary must NOT emit problem.dataset_downloaded audit log, got %d entries", len(auditOut.AuditLogs))
	}
	var file struct {
		Content string `json:"content_base64"`
	}
	responseJSON(t, e.inst2.DoJSON(t, http.MethodGet, "/api/v1/problems/"+probID+
		"/dataset/file?path=cases%2F01.in&dataset_digest="+uploadRes.DatasetDigest, nil), http.StatusOK, &file)
	if file.Content != "MSAyCg==" {
		t.Fatalf("read did not return bytes from the requested dataset")
	}
}

func TestListAssessments_RoleVisibilityAndCursorPagination(t *testing.T) {
	e := newAssessEnv(t, false)

	// Create 4 assessments with slight clock separation so UUIDv7 ordering is strictly deterministic.
	e.h.Clock.Advance(time.Second)
	aPublic := e.createAssessment(t, e.inst1, map[string]any{
		"title":       "A1 Public",
		"access_mode": "public",
	})
	e.h.Clock.Advance(time.Second)
	aRoster := e.createAssessment(t, e.inst1, map[string]any{
		"title":       "A2 Roster",
		"access_mode": "roster_only",
	})
	e.h.Clock.Advance(time.Second)
	aInvite := e.createAssessment(t, e.inst1, map[string]any{
		"title":       "A3 Invite",
		"access_mode": "invite_code",
		"invite_code": "SECRET2026",
	})
	e.h.Clock.Advance(time.Second)
	aPrivate2 := e.createAssessment(t, e.inst2, map[string]any{
		"title":       "A4 Inst2 Roster",
		"access_mode": "roster_only",
	})

	// Grant stuA participant and stuTA grader on aRoster.
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aRoster+"/members", map[string]any{
		"user_id": e.ids["stua"],
		"role":    "participant",
	}), http.StatusCreated, nil)
	responseJSON(t, e.inst1.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aRoster+"/members", map[string]any{
		"user_id": e.ids["stuta"],
		"role":    "grader",
	}), http.StatusCreated, nil)

	// stuB joins aInvite with invite code.
	responseJSON(t, e.stuB.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aInvite+"/join", map[string]any{
		"invite_code": "SECRET2026",
	}), http.StatusOK, nil)

	type listResp struct {
		Assessments []struct {
			ID      string   `json:"id"`
			Title   string   `json:"title"`
			MyRoles []string `json:"my_roles"`
		} `json:"assessments"`
		NextCursor *string `json:"next_cursor"`
	}

	listIDs := func(c *testkit.CookieClient, view string) []string {
		t.Helper()
		var out listResp
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/assessments?view="+view, nil), http.StatusOK, &out)
		ids := make([]string, 0, len(out.Assessments))
		for _, a := range out.Assessments {
			ids = append(ids, a.ID)
		}
		return ids
	}

	assertSet := func(who string, got []string, want ...string) {
		t.Helper()
		if len(got) != len(want) {
			t.Fatalf("%s: got %d assessments (%v), want %d (%v)", who, len(got), got, len(want), want)
		}
		gotMap := make(map[string]bool, len(got))
		for _, id := range got {
			gotMap[id] = true
		}
		for _, id := range want {
			if !gotMap[id] {
				t.Fatalf("%s: missing expected assessment %s in %v", who, id, got)
			}
		}
	}

	// Role-based visibility filtering.
	assertSet("admin", listIDs(e.admin, ""), aPublic, aRoster, aInvite, aPrivate2)
	assertSet("inst1", listIDs(e.inst1, ""), aPublic, aRoster, aInvite)
	assertSet("inst2", listIDs(e.inst2, ""), aPublic, aPrivate2)
	assertSet("stuA", listIDs(e.stuA, ""), aPublic, aRoster)
	assertSet("stuTA", listIDs(e.stuTA, ""), aPublic, aRoster)
	assertSet("stuB", listIDs(e.stuB, ""), aPublic, aInvite)

	checkCollaboration := func(c *testkit.CookieClient, manage, review bool) {
		t.Helper()
		var got struct {
			Manage bool `json:"manage"`
			Review bool `json:"review"`
		}
		responseJSON(t, c.DoJSON(t, http.MethodGet, "/api/v1/assessments/collaboration", nil), http.StatusOK, &got)
		if got.Manage != manage || got.Review != review {
			t.Fatalf("expected personal collaboration manage=%v review=%v, got %+v", manage, review, got)
		}
	}
	checkCollaboration(e.admin, false, false)
	checkCollaboration(e.stuA, false, false)
	checkCollaboration(e.stuTA, false, true)
	checkCollaboration(e.inst2, true, true)
	assertSet("participant", listIDs(e.stuA, "review"))
	assertSet("grader", listIDs(e.stuTA, "review"), aRoster)
	assertSet("grader cannot manage", listIDs(e.stuTA, "manage"))
	assertSet("instructor", listIDs(e.inst2, "manage"), aPrivate2)
	assertSet("global review", listIDs(e.admin, "review"), aPublic, aRoster, aInvite, aPrivate2)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+aPrivate2+"/members", map[string]any{
		"user_id": e.ids["stuta"], "role": "manager",
	}), http.StatusCreated, nil)
	assertSet("student manager", listIDs(e.stuTA, "manage"), aPrivate2)
	checkCollaboration(e.stuTA, true, true)
	assertSet("both roles", listIDs(e.stuTA, "review"), aRoster, aPrivate2)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodPost, "/api/v1/assessments", map[string]any{}), http.StatusForbidden, nil)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, "/api/v1/assessments/"+aRoster+"/members", nil), http.StatusForbidden, nil)
	responseJSON(t, e.inst2.DoJSON(t, http.MethodDelete, "/api/v1/assessments/"+aPrivate2+"/members/"+e.ids["stuta"]+"?role=manager", nil), http.StatusNoContent, nil)
	assertSet("revoked", listIDs(e.stuTA, "manage"))
	checkCollaboration(e.stuTA, false, true)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, "/api/v1/assessments/"+aPrivate2+"/members", nil), http.StatusForbidden, nil)
	responseJSON(t, e.stuTA.DoJSON(t, http.MethodGet, "/api/v1/assessments?view=unknown", nil), http.StatusBadRequest, nil)

	// Cursor pagination for admin with limit=2.
	var page1 listResp
	responseJSON(t, e.admin.DoJSON(t, http.MethodGet, "/api/v1/assessments?limit=2", nil), http.StatusOK, &page1)
	if len(page1.Assessments) != 2 || page1.NextCursor == nil || *page1.NextCursor == "" {
		t.Fatalf("page1 expected 2 assessments and non-empty next_cursor, got %+v", page1)
	}
	var page2 listResp
	responseJSON(t, e.admin.DoJSON(t, http.MethodGet, "/api/v1/assessments?limit=2&after="+*page1.NextCursor, nil), http.StatusOK, &page2)
	if len(page2.Assessments) != 2 || page2.NextCursor != nil {
		t.Fatalf("page2 expected 2 assessments and nil next_cursor, got %+v", page2)
	}
	combined := []string{page1.Assessments[0].ID, page1.Assessments[1].ID, page2.Assessments[0].ID, page2.Assessments[1].ID}
	assertSet("admin_paginated", combined, aPublic, aRoster, aInvite, aPrivate2)
}
