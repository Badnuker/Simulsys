package app_test

import (
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/testkit"
)

// assessEnv is a shared real-Panel + real-Judge-Node environment for Ticket 08 Assessment tests.
type assessEnv struct {
	h     *testkit.PanelHarness
	admin *testkit.CookieClient
	inst1 *testkit.CookieClient // Assessment Manager (course A)
	inst2 *testkit.CookieClient // unrelated Instructor owning problems
	stuA  *testkit.CookieClient
	stuB  *testkit.CookieClient
	stuTA *testkit.CookieClient // Student who serves as Assessment Grader on course A
	ids   map[string]string
}

func newAssessEnv(t *testing.T, withNode bool, opts ...testkit.HarnessOption) *assessEnv {
	t.Helper()
	h := testkit.NewPanelHarness(t, opts...)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	users := []map[string]string{
		{"username": "inst1", "email": "inst1@simulsys.local", "display_name": "Inst1", "password": "InstPass123!", "global_role": "instructor"},
		{"username": "inst2", "email": "inst2@simulsys.local", "display_name": "Inst2", "password": "InstPass123!", "global_role": "instructor"},
		{"username": "stua", "email": "stua@simulsys.local", "display_name": "StuA", "password": "StuPass123!", "global_role": "student"},
		{"username": "stub", "email": "stub@simulsys.local", "display_name": "StuB", "password": "StuPass123!", "global_role": "student"},
		{"username": "stuta", "email": "stuta@simulsys.local", "display_name": "StuTA", "password": "StuPass123!", "global_role": "student"},
	}
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{"users": users})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import users failed: %d", imp.StatusCode)
	}
	e := &assessEnv{
		h:     h,
		admin: admin,
		inst1: h.Login(t, "inst1", "InstPass123!"),
		inst2: h.Login(t, "inst2", "InstPass123!"),
		stuA:  h.Login(t, "stua", "StuPass123!"),
		stuB:  h.Login(t, "stub", "StuPass123!"),
		stuTA: h.Login(t, "stuta", "StuPass123!"),
		ids:   map[string]string{},
	}
	for name, c := range map[string]*testkit.CookieClient{"inst1": e.inst1, "inst2": e.inst2, "stua": e.stuA, "stub": e.stuB, "stuta": e.stuTA} {
		e.ids[name] = e.userID(t, c)
	}
	registerRealObjectiveManifest(t, admin)
	if withNode {
		h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
			cfg.NodeName = "assess-node"
			cfg.EnabledPlugins = []string{"builtin.objective"}
		})
	}
	return e
}

func decodeBody(t *testing.T, resp *http.Response, out any) {
	t.Helper()
	defer resp.Body.Close()
	if out == nil {
		return
	}
	if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
		t.Fatalf("decode response (status %d): %v", resp.StatusCode, err)
	}
}

func (e *assessEnv) userID(t *testing.T, c *testkit.CookieClient) string {
	t.Helper()
	var me struct {
		User struct {
			ID string `json:"id"`
		} `json:"user"`
	}
	decodeBody(t, c.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil), &me)
	return me.User.ID
}

// publishObjective creates + publishes an objective Problem owned by owner and returns (problemID, revisionID).
func (e *assessEnv) publishObjective(t *testing.T, owner *testkit.CookieClient, visibility string, cfg map[string]any) (string, string) {
	t.Helper()
	var created struct {
		Problem struct {
			ID string `json:"id"`
		} `json:"problem"`
	}
	resp := owner.DoJSON(t, http.MethodPost, "/api/v1/problems", map[string]any{
		"title": "Assess Problem", "statement_md": "# P", "visibility": visibility,
		"plugin_id": "builtin.objective", "plugin_version": "1.0.0", "draft_config": cfg,
	})
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create problem failed: %d", resp.StatusCode)
	}
	decodeBody(t, resp, &created)
	return created.Problem.ID, e.publish(t, owner, created.Problem.ID)
}

func (e *assessEnv) publish(t *testing.T, owner *testkit.CookieClient, problemID string) string {
	t.Helper()
	var pub struct {
		Revision struct {
			ID string `json:"id"`
		} `json:"revision"`
	}
	resp := owner.DoJSON(t, http.MethodPost, "/api/v1/problems/"+problemID+"/publish", nil)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("publish failed: %d", resp.StatusCode)
	}
	decodeBody(t, resp, &pub)
	return pub.Revision.ID
}

// baseAssessment returns a default creation body (window 09:00-12:00 UTC on the harness day).
func baseAssessment(overrides map[string]any) map[string]any {
	body := map[string]any{
		"title":       "Midterm",
		"access_mode": "public",
		"starts_at":   time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC).Format(time.RFC3339),
		"ends_at":     time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC).Format(time.RFC3339),
	}
	for k, v := range overrides {
		body[k] = v
	}
	return body
}

func (e *assessEnv) createAssessment(t *testing.T, c *testkit.CookieClient, overrides map[string]any) string {
	t.Helper()
	var out struct {
		Assessment struct {
			ID string `json:"id"`
		} `json:"assessment"`
	}
	resp := c.DoJSON(t, http.MethodPost, "/api/v1/assessments", baseAssessment(overrides))
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("create assessment failed: %d", resp.StatusCode)
	}
	decodeBody(t, resp, &out)
	return out.Assessment.ID
}

func (e *assessEnv) mountItem(t *testing.T, c *testkit.CookieClient, assessmentID, problemID string, maxPoints float64, extra map[string]any) string {
	t.Helper()
	body := map[string]any{"problem_id": problemID, "max_points": maxPoints}
	for k, v := range extra {
		body[k] = v
	}
	var out struct {
		Item struct {
			ID string `json:"id"`
		} `json:"item"`
	}
	resp := c.DoJSON(t, http.MethodPost, "/api/v1/assessments/"+assessmentID+"/items", body)
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("mount item failed: %d", resp.StatusCode)
	}
	decodeBody(t, resp, &out)
	return out.Item.ID
}

func (e *assessEnv) auditActions(t *testing.T, action string) []struct {
	TargetID string          `json:"target_id"`
	Metadata json.RawMessage `json:"metadata"`
} {
	t.Helper()
	q := url.Values{"action": {action}}
	var out struct {
		AuditLogs []struct {
			TargetID string          `json:"target_id"`
			Metadata json.RawMessage `json:"metadata"`
		} `json:"audit_logs"`
	}
	decodeBody(t, e.admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?"+q.Encode(), nil), &out)
	return out.AuditLogs
}

func assessmentStatus(t *testing.T, c *testkit.CookieClient, method, path string, body any) int {
	t.Helper()
	resp := c.DoJSON(t, method, path, body)
	resp.Body.Close()
	return resp.StatusCode
}
