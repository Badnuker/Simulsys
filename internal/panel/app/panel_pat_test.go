package app_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/testkit"
)

func TestPanel_PAT_Lifecycle_ScopeNarrowing_RoleUpperBound_ClockExpiry_AndRevocation(t *testing.T) {
	// Register two test-only scoped routes via the modular RouteRegistrar seam to exercise
	// coarse scope narrowing (problems:read vs problems:write) alongside /api/v1/admin/*.
	var harnessPanel *app.Panel
	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(
		app.WithRouteRegistrar(func(mux *http.ServeMux) {
			mux.Handle("GET /api/v1/_test/problems-read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				harnessPanel.AuthMiddleware().RequireAuth(
					harnessPanel.AuthMiddleware().RequireScope(rbac.ScopeProblemsRead)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						httpapi.WriteJSON(w, http.StatusOK, map[string]string{"ok": "read"})
					})),
				).ServeHTTP(w, r)
			}))
			mux.Handle("POST /api/v1/_test/problems-write", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				harnessPanel.AuthMiddleware().RequireAuth(
					harnessPanel.AuthMiddleware().RequireScope(rbac.ScopeProblemsWrite)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						httpapi.WriteJSON(w, http.StatusOK, map[string]string{"ok": "write"})
					})),
				).ServeHTTP(w, r)
			}))
		}),
	))
	harnessPanel = h.Panel

	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Import a student user.
	impResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{
				"username":    "pat_student",
				"email":       "pat_student@univ.edu",
				"password":    "StudentPass123!",
				"global_role": "student",
			},
		},
	})
	impResp.Body.Close()
	if impResp.StatusCode != http.StatusCreated {
		t.Fatalf("import student failed: %d", impResp.StatusCode)
	}
	student := h.Login(t, "pat_student", "StudentPass123!")

	// 1. Admin creates a narrowed PAT with only ["problems:read"] expiring in 1 hour.
	createResp := admin.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name":               "readonly-script",
		"scopes":             []string{rbac.ScopeProblemsRead},
		"expires_in_seconds": 3600,
	})
	var created struct {
		Token string `json:"token"`
		PAT   struct {
			ID          string   `json:"id"`
			Name        string   `json:"name"`
			TokenPrefix string   `json:"token_prefix"`
			Scopes      []string `json:"scopes"`
			ExpiresAt   string   `json:"expires_at"`
		} `json:"api_token"`
	}
	if err := json.NewDecoder(createResp.Body).Decode(&created); err != nil {
		createResp.Body.Close()
		t.Fatalf("decode create PAT: %v", err)
	}
	createResp.Body.Close()
	if createResp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 creating PAT, got %d", createResp.StatusCode)
	}
	if !strings.HasPrefix(created.Token, httpapi.PATPrefix) || len(created.Token) < 20 {
		t.Fatalf("expected raw token with prefix %q, got %q", httpapi.PATPrefix, created.Token)
	}

	// Verify DB stores ONLY SHA-256 hash (not plaintext).
	var dbHash []byte
	var dbPrefix string
	if err := h.DB.Pool.QueryRow(context.Background(), "SELECT token_hash, token_prefix FROM api_tokens WHERE id = $1", created.PAT.ID).Scan(&dbHash, &dbPrefix); err != nil {
		t.Fatalf("query api_tokens: %v", err)
	}
	wantHash := sha256.Sum256([]byte(created.Token))
	if !bytes.Equal(dbHash, wantHash[:]) {
		t.Fatalf("expected DB token_hash to equal SHA-256(rawToken)")
	}
	if strings.Contains(dbPrefix, created.Token) {
		t.Fatalf("token_prefix must not store full plaintext token")
	}

	// GET /api/v1/tokens lists tokens without exposing raw token.
	listResp := admin.DoJSON(t, http.MethodGet, "/api/v1/tokens", nil)
	var listBody struct {
		Tokens []map[string]any `json:"api_tokens"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listBody); err != nil {
		listResp.Body.Close()
		t.Fatalf("decode list PATs: %v", err)
	}
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || len(listBody.Tokens) != 1 {
		t.Fatalf("expected 200 with 1 PAT, got status=%d body=%+v", listResp.StatusCode, listBody)
	}
	if _, leaked := listBody.Tokens[0]["token"]; leaked {
		t.Fatal("GET /api/v1/tokens must never return plaintext token")
	}

	// 2. Scope narrowing on Admin's problems:read PAT (no CSRF header needed).
	readPAT := h.PATClient(created.Token)

	meResp := readPAT.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
	var meBody struct {
		PrincipalType string   `json:"principal_type"`
		Scopes        []string `json:"scopes"`
	}
	_ = json.NewDecoder(meResp.Body).Decode(&meBody)
	meResp.Body.Close()
	if meResp.StatusCode != http.StatusOK || meBody.PrincipalType != "api_token" || len(meBody.Scopes) != 1 || meBody.Scopes[0] != rbac.ScopeProblemsRead {
		t.Fatalf("unexpected /me with PAT: status=%d body=%+v", meResp.StatusCode, meBody)
	}

	// Allowed scope -> 200 OK.
	okRead := readPAT.DoJSON(t, http.MethodGet, "/api/v1/_test/problems-read", nil)
	okRead.Body.Close()
	if okRead.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 on problems:read route, got %d", okRead.StatusCode)
	}

	// A problems-only token must not infer submission history through progress filters or totals.
	responseJSON(t, readPAT.DoJSON(t, http.MethodGet, practiceURL+"&status=Accepted", nil), http.StatusForbidden, nil)
	// Out-of-scope mutating route -> 403 FORBIDDEN (not 403 CSRF_INVALID!).
	denyWrite := readPAT.DoJSON(t, http.MethodPost, "/api/v1/_test/problems-write", map[string]string{})
	var denyWriteEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(denyWrite.Body).Decode(&denyWriteEnv)
	denyWrite.Body.Close()
	if denyWrite.StatusCode != http.StatusForbidden || denyWriteEnv.Error.Code != httpapi.CodeForbidden {
		t.Fatalf("expected 403 FORBIDDEN for out-of-scope PAT, got status=%d env=%+v", denyWrite.StatusCode, denyWriteEnv)
	}

	// Out-of-scope Admin endpoint -> 403 FORBIDDEN even though owner is Admin!
	denyAdmin := readPAT.DoJSON(t, http.MethodGet, "/api/v1/admin/users", nil)
	denyAdmin.Body.Close()
	if denyAdmin.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for Admin PAT lacking 'admin' scope, got %d", denyAdmin.StatusCode)
	}

	// PAT cannot mint new PATs (requires HumanSession).
	mintWithPAT := readPAT.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name":               "escalate",
		"scopes":             []string{rbac.ScopeAdmin},
		"expires_in_seconds": 3600,
	})
	mintWithPAT.Body.Close()
	if mintWithPAT.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 when PAT attempts to create another PAT, got %d", mintWithPAT.StatusCode)
	}

	// 3. Admin PAT with ["admin"] scope succeeds on /api/v1/admin/users.
	adminPATResp := admin.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name":               "admin-cli",
		"scopes":             []string{rbac.ScopeAdmin},
		"expires_in_seconds": 7200,
	})
	var adminPATBody struct {
		Token string `json:"token"`
		PAT   struct {
			ID string `json:"id"`
		} `json:"api_token"`
	}
	_ = json.NewDecoder(adminPATResp.Body).Decode(&adminPATBody)
	adminPATResp.Body.Close()
	if adminPATResp.StatusCode != http.StatusCreated {
		t.Fatalf("create admin PAT failed: %d", adminPATResp.StatusCode)
	}
	adminPAT := h.PATClient(adminPATBody.Token)

	allowAdmin := adminPAT.DoJSON(t, http.MethodGet, "/api/v1/admin/users", nil)
	allowAdmin.Body.Close()
	if allowAdmin.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for Admin PAT with 'admin' scope, got %d", allowAdmin.StatusCode)
	}

	// 4. Student PAT requesting ["admin", "problems:read"] inherits Student's global role upper bound -> 403 on admin endpoints!
	stuPATResp := student.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name":               "student-script",
		"scopes":             []string{rbac.ScopeAdmin, rbac.ScopeProblemsRead},
		"expires_in_seconds": 7200,
	})
	var stuPATBody struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(stuPATResp.Body).Decode(&stuPATBody)
	stuPATResp.Body.Close()
	if stuPATResp.StatusCode != http.StatusCreated {
		t.Fatalf("create student PAT failed: %d", stuPATResp.StatusCode)
	}
	stuPAT := h.PATClient(stuPATBody.Token)

	stuReadOK := stuPAT.DoJSON(t, http.MethodGet, "/api/v1/_test/problems-read", nil)
	stuReadOK.Body.Close()
	if stuReadOK.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for student PAT on problems:read, got %d", stuReadOK.StatusCode)
	}
	stuAdminDeny := stuPAT.DoJSON(t, http.MethodGet, "/api/v1/admin/users", nil)
	stuAdminDeny.Body.Close()
	if stuAdminDeny.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for student PAT even with 'admin' scope (role upper bound), got %d", stuAdminDeny.StatusCode)
	}

	// 5. Clock expiry: advance FakeClock by 61 minutes -> 1h readPAT expires, 2h adminPAT still valid.
	h.Clock.Advance(61 * time.Minute)
	expiredResp := readPAT.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
	var expEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(expiredResp.Body).Decode(&expEnv)
	expiredResp.Body.Close()
	if expiredResp.StatusCode != http.StatusUnauthorized || expEnv.Error.Code != httpapi.CodeTokenInvalid {
		t.Fatalf("expected 401 TOKEN_INVALID after PAT expiry, got status=%d env=%+v", expiredResp.StatusCode, expEnv)
	}

	stillValidResp := adminPAT.DoJSON(t, http.MethodGet, "/api/v1/admin/users", nil)
	stillValidResp.Body.Close()
	if stillValidResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 2h adminPAT still valid at +61m, got %d", stillValidResp.StatusCode)
	}

	// 6. Revocation: Student cannot revoke Admin's PAT; Admin revokes own PAT -> immediate 401.
	otherRevoke := student.DoJSON(t, http.MethodDelete, "/api/v1/tokens/"+adminPATBody.PAT.ID, nil)
	otherRevoke.Body.Close()
	if otherRevoke.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when non-owner tries to revoke another user's PAT, got %d", otherRevoke.StatusCode)
	}

	revokeResp := admin.DoJSON(t, http.MethodDelete, "/api/v1/tokens/"+adminPATBody.PAT.ID, nil)
	revokeResp.Body.Close()
	if revokeResp.StatusCode != http.StatusOK && revokeResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 200/204 revoking own PAT, got %d", revokeResp.StatusCode)
	}

	afterRevoke := adminPAT.DoJSON(t, http.MethodGet, "/api/v1/admin/users", nil)
	afterRevoke.Body.Close()
	if afterRevoke.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 immediately after PAT revocation, got %d", afterRevoke.StatusCode)
	}
}

func TestPanel_PAT_UnifiedScopeImplications_DataplaneAndReviewsWrite(t *testing.T) {
	var harnessPanel *app.Panel
	h := testkit.NewPanelHarness(t, testkit.WithPanelOptions(
		app.WithRouteRegistrar(func(mux *http.ServeMux) {
			mux.Handle("GET /api/v1/_test/problems-read", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				harnessPanel.AuthMiddleware().RequireAuth(
					harnessPanel.AuthMiddleware().RequireScope(rbac.ScopeProblemsRead)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						httpapi.WriteJSON(w, http.StatusOK, map[string]string{"ok": "read"})
					})),
				).ServeHTTP(w, r)
			}))
		}),
	))
	harnessPanel = h.Panel

	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	mintPAT := func(name string, scopes ...string) (string, *testkit.BearerClient) {
		t.Helper()
		resp := admin.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
			"name":               name,
			"scopes":             scopes,
			"expires_in_seconds": 3600,
		})
		var body struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			resp.Body.Close()
			t.Fatalf("decode PAT %s: %v", name, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusCreated {
			t.Fatalf("mint PAT %s: status=%d", name, resp.StatusCode)
		}
		return body.Token, h.PATClient(body.Token)
	}

	// 1. Admin scope & problems:write both satisfy RequireScope(problems:read).
	for _, tc := range []struct {
		name  string
		scope string
	}{
		{"admin-implied", rbac.ScopeAdmin},
		{"write-implied", rbac.ScopeProblemsWrite},
	} {
		_, pat := mintPAT(tc.name, tc.scope)
		resp := pat.DoJSON(t, http.MethodGet, "/api/v1/_test/problems-read", nil)
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("expected 200 for %s PAT on RequireScope(problems:read), got %d", tc.scope, resp.StatusCode)
		}
	}

	// 2. submissions:write PAT can upload AND read back its own attachment on /data/v1/uploads/attachments/{sha256},
	//    but is DENIED CreateReview (which strictly requires reviews:write or admin).
	subWriteTok, subWritePAT := mintPAT("sub-write", rbac.ScopeSubmissionsWrite)
	payload := []byte("pat-attachment-bytes")
	upReq, err := http.NewRequest(http.MethodPost, h.BaseURL()+"/data/v1/uploads/attachments", bytes.NewReader(payload))
	if err != nil {
		t.Fatalf("new upload req: %v", err)
	}
	upReq.Header.Set("Authorization", "Bearer "+subWriteTok)
	upReq.Header.Set("Content-Type", "application/octet-stream")
	upResp, err := http.DefaultClient.Do(upReq)
	if err != nil {
		t.Fatalf("upload attachment: %v", err)
	}
	var upBody struct {
		SHA256 string `json:"sha256"`
	}
	_ = json.NewDecoder(upResp.Body).Decode(&upBody)
	upResp.Body.Close()
	if upResp.StatusCode != http.StatusCreated || upBody.SHA256 == "" {
		t.Fatalf("expected 201 uploading with submissions:write PAT, got status=%d sha=%q", upResp.StatusCode, upBody.SHA256)
	}
	dlResp := subWritePAT.DoJSON(t, http.MethodGet, "/data/v1/uploads/attachments/"+upBody.SHA256, nil)
	dlResp.Body.Close()
	if dlResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 downloading own upload with submissions:write PAT, got %d", dlResp.StatusCode)
	}

	missingEval := uuid.NewString()
	denyRev := subWritePAT.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+missingEval+"/reviews", map[string]any{
		"kind":             "initial",
		"normalized_score": 1.0,
	})
	denyRev.Body.Close()
	if denyRev.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for submissions:write PAT on CreateReview, got %d", denyRev.StatusCode)
	}

	// 3. reviews:write PAT passes scope gate on both CreateReview and ListReviews (reaches 404 NotFound, not 403 Forbidden).
	_, revWritePAT := mintPAT("rev-write", rbac.ScopeReviewsWrite)
	allowCreate := revWritePAT.DoJSON(t, http.MethodPost, "/api/v1/evaluations/"+missingEval+"/reviews", map[string]any{
		"kind":             "initial",
		"normalized_score": 1.0,
	})
	allowCreate.Body.Close()
	if allowCreate.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 (scope allowed) for reviews:write PAT on CreateReview, got %d", allowCreate.StatusCode)
	}
	allowList := revWritePAT.DoJSON(t, http.MethodGet, "/api/v1/evaluations/"+missingEval+"/reviews", nil)
	allowList.Body.Close()
	if allowList.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 (scope allowed) for reviews:write PAT on ListReviews, got %d", allowList.StatusCode)
	}
}
