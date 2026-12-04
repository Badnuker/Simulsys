package app_test

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/testkit"
)

func TestPanel_AuditLog_AppendOnly_TimeWindowQuery_Export_AndRedaction(t *testing.T) {
	t0 := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	h := testkit.NewPanelHarness(t, testkit.WithInitialTime(t0))
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Event 1 at T0 (10:00): batch import instructor & student.
	impResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{
				"username":    "audit_inst",
				"email":       "audit_inst@univ.edu",
				"password":    "InstPass123!",
				"global_role": "instructor",
			},
			{
				"username":    "audit_stu",
				"email":       "audit_stu@univ.edu",
				"password":    "StudPass123!",
				"global_role": "student",
			},
		},
	})
	var impBody struct {
		Users []struct {
			ID       string `json:"id"`
			Username string `json:"username"`
		} `json:"users"`
	}
	_ = json.NewDecoder(impResp.Body).Decode(&impBody)
	impResp.Body.Close()
	if impResp.StatusCode != http.StatusCreated || len(impBody.Users) != 2 {
		t.Fatalf("import failed: %d", impResp.StatusCode)
	}
	var stuID string
	for _, u := range impBody.Users {
		if u.Username == "audit_stu" {
			stuID = u.ID
		}
	}

	// Event 2 at T0 + 1h (11:00): global role change.
	t1 := t0.Add(1 * time.Hour)
	h.Clock.Set(t1)
	roleResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/users/"+stuID, map[string]any{
		"global_role": "instructor",
	})
	roleResp.Body.Close()
	if roleResp.StatusCode != http.StatusOK {
		t.Fatalf("role change failed: %d", roleResp.StatusCode)
	}

	// Event 3 at T0 + 2h (12:00): user deactivation.
	t2 := t0.Add(2 * time.Hour)
	h.Clock.Set(t2)
	deactResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/users/"+stuID, map[string]any{
		"is_active": false,
	})
	deactResp.Body.Close()
	if deactResp.StatusCode != http.StatusOK {
		t.Fatalf("deactivate failed: %d", deactResp.StatusCode)
	}

	// Event 4 at T0 + 3h (13:00): direct reusable AuditService call with secret metadata -> MUST redact!
	t3 := t0.Add(3 * time.Hour)
	h.Clock.Set(t3)
	if err := h.Panel.AuditService().Record(context.Background(), auth.AuditEntry{
		ActorType:  "system",
		Action:     "test.secret_redaction",
		TargetType: "test",
		TargetID:   "t-1",
		Metadata: map[string]any{
			"password": "SuperSecretPassword123",
			"note":     "leaked sim_pat_abcdef123456 and sim_node_xyz987654",
			"safe_key": "visible-value",
		},
	}); err != nil {
		t.Fatalf("AuditService.Record: %v", err)
	}

	// 1. Time-window query [10:30, 12:30] returns ONLY Event 2 (11:00) and Event 3 (12:00).
	q := url.Values{}
	q.Set("from", t0.Add(30*time.Minute).Format(time.RFC3339))
	q.Set("to", t2.Add(30*time.Minute).Format(time.RFC3339))
	winResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?"+q.Encode(), nil)
	var winBody struct {
		AuditLogs []struct {
			Action   string         `json:"action"`
			TargetID string         `json:"target_id"`
			Metadata map[string]any `json:"metadata"`
		} `json:"audit_logs"`
	}
	if err := json.NewDecoder(winResp.Body).Decode(&winBody); err != nil {
		winResp.Body.Close()
		t.Fatalf("decode window audit logs: %v", err)
	}
	winResp.Body.Close()
	if winResp.StatusCode != http.StatusOK || len(winBody.AuditLogs) != 2 {
		t.Fatalf("expected 2 audit logs in [10:30, 12:30], got status=%d logs=%+v", winResp.StatusCode, winBody.AuditLogs)
	}
	// Ordered created_at DESC: Event 3 (user.deactivated) then Event 2 (user.global_role_changed).
	if winBody.AuditLogs[0].Action != auth.AuditActionUserDeactivated || winBody.AuditLogs[1].Action != auth.AuditActionUserGlobalRoleChanged {
		t.Fatalf("unexpected actions in window: %+v", winBody.AuditLogs)
	}

	// 2. CSV export over time window returns valid CSV with header + 2 rows.
	q.Set("format", "csv")
	csvResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?"+q.Encode(), nil)
	csvBytes, err := io.ReadAll(csvResp.Body)
	csvResp.Body.Close()
	if err != nil {
		t.Fatalf("read csv audit export: %v", err)
	}
	if csvResp.StatusCode != http.StatusOK || !strings.HasPrefix(csvResp.Header.Get("Content-Type"), "text/csv") {
		t.Fatalf("expected 200 text/csv, got status=%d ct=%q", csvResp.StatusCode, csvResp.Header.Get("Content-Type"))
	}
	rows, err := csv.NewReader(strings.NewReader(string(csvBytes))).ReadAll()
	if err != nil {
		t.Fatalf("parse exported csv: %v", err)
	}
	if len(rows) != 3 { // 1 header + 2 rows
		t.Fatalf("expected 3 CSV rows (header + 2 events), got %d: %+v", len(rows), rows)
	}

	// 3. NDJSON export returns 1 JSON line per record.
	q.Set("format", "ndjson")
	ndResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?"+q.Encode(), nil)
	ndBytes, _ := io.ReadAll(ndResp.Body)
	ndResp.Body.Close()
	lines := strings.Split(strings.TrimSpace(string(ndBytes)), "\n")
	if ndResp.StatusCode != http.StatusOK || len(lines) != 2 {
		t.Fatalf("expected 200 with 2 NDJSON lines, got status=%d lines=%d", ndResp.StatusCode, len(lines))
	}

	// 4. Verify secret redaction in stored audit log.
	redResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action=test.secret_redaction", nil)
	redBytes, _ := io.ReadAll(redResp.Body)
	redResp.Body.Close()
	redStr := string(redBytes)
	if strings.Contains(redStr, "SuperSecretPassword123") || strings.Contains(redStr, "sim_pat_abcdef123456") || strings.Contains(redStr, "sim_node_xyz987654") {
		t.Fatalf("audit log leaked unredacted secrets: %s", redStr)
	}
	if !strings.Contains(redStr, "[REDACTED]") || !strings.Contains(redStr, "visible-value") {
		t.Fatalf("expected [REDACTED] and visible-value in audit log, got: %s", redStr)
	}

	// 5. Non-Admin (Instructor) CANNOT query or export audit logs -> 403 FORBIDDEN.
	inst := h.Login(t, "audit_inst", "InstPass123!")
	for _, path := range []string{"/api/v1/admin/audit-logs", "/api/v1/admin/audit-logs?format=csv"} {
		r := inst.DoJSON(t, http.MethodGet, path, nil)
		var env httpapi.ErrorEnvelope
		_ = json.NewDecoder(r.Body).Decode(&env)
		r.Body.Close()
		if r.StatusCode != http.StatusForbidden || env.Error.Code != httpapi.CodeForbidden {
			t.Fatalf("instructor %s: expected 403 FORBIDDEN, got status=%d env=%+v", path, r.StatusCode, env)
		}
	}

	// 6. Strictly append-only: no PUT/PATCH/DELETE API routes exist on /api/v1/admin/audit-logs.
	for _, method := range []string{http.MethodPut, http.MethodPatch, http.MethodDelete} {
		r := admin.DoJSON(t, method, "/api/v1/admin/audit-logs", map[string]any{})
		r.Body.Close()
		if r.StatusCode != http.StatusMethodNotAllowed && r.StatusCode != http.StatusNotFound {
			t.Fatalf("expected 405/404 for %s /api/v1/admin/audit-logs (append-only), got %d", method, r.StatusCode)
		}
	}
}
