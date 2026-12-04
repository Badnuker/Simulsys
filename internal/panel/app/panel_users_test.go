package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"simulsys/internal/panel/app"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
	"time"
)

func TestPanel_SelfRegistrationToggle_AndAdminSettingsRoleBoundary(t *testing.T) {
	h := testkit.NewPanelHarness(t)

	// 1. Self-registration is disabled by default -> 403 SELF_REGISTRATION_DISABLED.
	regResp := h.RawRequest(t, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username":     "newstudent",
		"email":        "newstudent@univ.edu",
		"display_name": "New Student",
		"password":     "StudentPass123!",
	}, nil, nil)
	var regEnv httpapi.ErrorEnvelope
	if err := json.NewDecoder(regResp.Body).Decode(&regEnv); err != nil {
		regResp.Body.Close()
		t.Fatalf("decode register error: %v", err)
	}
	regResp.Body.Close()
	if regResp.StatusCode != http.StatusForbidden || regEnv.Error.Code != httpapi.CodeSelfRegistrationDisabled {
		t.Fatalf("expected 403 SELF_REGISTRATION_DISABLED, got status=%d env=%+v", regResp.StatusCode, regEnv)
	}

	// 2. Admin checks settings (default false) and enables self-registration.
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	getResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/settings", nil)
	var settingsBody struct {
		SelfRegistrationEnabled bool `json:"self_registration_enabled"`
	}
	if err := json.NewDecoder(getResp.Body).Decode(&settingsBody); err != nil {
		getResp.Body.Close()
		t.Fatalf("decode settings: %v", err)
	}
	getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || settingsBody.SelfRegistrationEnabled {
		t.Fatalf("expected 200 with self_registration_enabled=false, got status=%d body=%+v", getResp.StatusCode, settingsBody)
	}

	patchResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/settings", map[string]any{
		"self_registration_enabled": true,
	})
	if err := json.NewDecoder(patchResp.Body).Decode(&settingsBody); err != nil {
		patchResp.Body.Close()
		t.Fatalf("decode patch settings: %v", err)
	}
	patchResp.Body.Close()
	if patchResp.StatusCode != http.StatusOK || !settingsBody.SelfRegistrationEnabled {
		t.Fatalf("expected 200 with self_registration_enabled=true, got status=%d body=%+v", patchResp.StatusCode, settingsBody)
	}

	// 3. Anonymous user registers (attempting role escalation to "admin" MUST be ignored and forced to "student").
	regResp2 := h.RawRequest(t, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username":     "newstudent",
		"email":        "newstudent@univ.edu",
		"display_name": "New Student",
		"password":     "StudentPass123!",
		"global_role":  "admin",
	}, nil, nil)
	var createdBody struct {
		User struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalRole string `json:"global_role"`
			IsActive   bool   `json:"is_active"`
		} `json:"user"`
	}
	if err := json.NewDecoder(regResp2.Body).Decode(&createdBody); err != nil {
		regResp2.Body.Close()
		t.Fatalf("decode register success: %v", err)
	}
	regResp2.Body.Close()
	if regResp2.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created for self-registration, got %d", regResp2.StatusCode)
	}
	if createdBody.User.Username != "newstudent" || createdBody.User.GlobalRole != "student" || !createdBody.User.IsActive {
		t.Fatalf("expected active student user, got %+v", createdBody.User)
	}

	// Duplicate registration returns 409 CONFLICT.
	dupResp := h.RawRequest(t, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": "NEWSTUDENT",
		"email":    "other@univ.edu",
		"password": "StudentPass123!",
	}, nil, nil)
	dupResp.Body.Close()
	if dupResp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409 CONFLICT on duplicate username, got %d", dupResp.StatusCode)
	}

	// Newly registered student can log in, but gets 403 on admin endpoints.
	student := h.Login(t, "newstudent", "StudentPass123!")
	forbidResp := student.DoJSON(t, http.MethodPatch, "/api/v1/admin/settings", map[string]any{
		"self_registration_enabled": false,
	})
	var forbidEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(forbidResp.Body).Decode(&forbidEnv)
	forbidResp.Body.Close()
	if forbidResp.StatusCode != http.StatusForbidden || forbidEnv.Error.Code != httpapi.CodeForbidden {
		t.Fatalf("expected 403 FORBIDDEN for student calling admin settings, got status=%d env=%+v", forbidResp.StatusCode, forbidEnv)
	}

	// 4. Admin disables self-registration again -> subsequent registration rejected with 403.
	disableResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/settings", map[string]any{
		"self_registration_enabled": false,
	})
	disableResp.Body.Close()
	if disableResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 disabling self-registration, got %d", disableResp.StatusCode)
	}

	regResp3 := h.RawRequest(t, http.MethodPost, "/api/v1/auth/register", map[string]string{
		"username": "anotherstudent",
		"email":    "another@univ.edu",
		"password": "StudentPass123!",
	}, nil, nil)
	regResp3.Body.Close()
	if regResp3.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 after self-registration disabled, got %d", regResp3.StatusCode)
	}
}

func TestPanel_BatchUserImport_CSVAndJSON_GlobalRoleMgmt_AndRoleBoundaries(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// 1. JSON batch import with admin, instructor, student + decoupled OIDC user_identity.
	jsonImportResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{
				"username":          "prof_li",
				"email":             "li@univ.edu",
				"display_name":      "Prof. Li",
				"password":          "InstructorPass1!",
				"global_role":       "instructor",
				"external_provider": "oidc-campus",
				"external_subject":  "campus-sub-001",
			},
			{
				"username":     "stu_zhang",
				"email":        "zhang@univ.edu",
				"display_name": "Zhang",
				"password":     "StudentPass1!",
				"global_role":  "student",
			},
			{
				"username":     "admin2",
				"email":        "admin2@univ.edu",
				"display_name": "Admin Two",
				"password":     "AdminTwoPass1!",
				"global_role":  "admin",
			},
		},
	})
	var importBody struct {
		ImportedCount int `json:"imported_count"`
		Users         []struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalRole string `json:"global_role"`
		} `json:"users"`
	}
	if err := json.NewDecoder(jsonImportResp.Body).Decode(&importBody); err != nil {
		jsonImportResp.Body.Close()
		t.Fatalf("decode json import: %v", err)
	}
	jsonImportResp.Body.Close()
	if jsonImportResp.StatusCode != http.StatusCreated || importBody.ImportedCount != 3 || len(importBody.Users) != 3 {
		t.Fatalf("expected 201 with 3 imported users, got status=%d body=%+v", jsonImportResp.StatusCode, importBody)
	}

	// Verify decoupled user_identities binding via UserStore seam (no coupling inside users table).
	userStore := store.NewUserStore(h.Panel.Pool())
	boundUser, err := userStore.GetByIdentity(context.Background(), "oidc-campus", "campus-sub-001")
	if err != nil {
		t.Fatalf("expected user_identities lookup for oidc-campus/campus-sub-001: %v", err)
	}
	if boundUser.Username != "prof_li" || boundUser.GlobalRole != "instructor" {
		t.Fatalf("unexpected bound user: %+v", boundUser)
	}

	// 2. CSV batch import.
	csvPayload := "username,email,display_name,password,global_role\n" +
		"csv_inst,csv_inst@univ.edu,CSV Instructor,CsvPass123!,instructor\n" +
		"csv_stu,csv_stu@univ.edu,CSV Student,CsvPass123!,student\n"
	csvReq, err := http.NewRequest(http.MethodPost, h.BaseURL()+"/api/v1/admin/users/import", bytes.NewBufferString(csvPayload))
	if err != nil {
		t.Fatalf("new csv req: %v", err)
	}
	csvReq.Header.Set("Content-Type", "text/csv")
	csvReq.Header.Set(httpapi.CSRFHeaderName, admin.CSRFToken)
	csvReq.AddCookie(admin.SessionCookie)
	csvReq.AddCookie(admin.CSRFCookie)
	csvResp, err := (&http.Client{}).Do(csvReq)
	if err != nil {
		t.Fatalf("csv import request: %v", err)
	}
	var csvBody struct {
		ImportedCount int `json:"imported_count"`
	}
	if err := json.NewDecoder(csvResp.Body).Decode(&csvBody); err != nil {
		csvResp.Body.Close()
		t.Fatalf("decode csv import: %v", err)
	}
	csvResp.Body.Close()
	if csvResp.StatusCode != http.StatusCreated || csvBody.ImportedCount != 2 {
		t.Fatalf("expected 201 with 2 CSV imported users, got status=%d body=%+v", csvResp.StatusCode, csvBody)
	}

	// Invalid role in import -> 400 VALIDATION_ERROR (atomic: no partial insert).
	badRoleResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{
				"username":    "atomic_ok",
				"email":       "atomic_ok@univ.edu",
				"password":    "ValidPass123!",
				"global_role": "student",
			},
			{
				"username":    "atomic_bad",
				"email":       "atomic_bad@univ.edu",
				"password":    "ValidPass123!",
				"global_role": "superadmin",
			},
		},
	})
	badRoleResp.Body.Close()
	if badRoleResp.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid global_role in batch import, got %d", badRoleResp.StatusCode)
	}

	// 3. List users via GET /api/v1/admin/users (must NOT contain atomic_ok).
	listResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/users", nil)
	var listBody struct {
		Users []struct {
			ID         string `json:"id"`
			Username   string `json:"username"`
			GlobalRole string `json:"global_role"`
		} `json:"users"`
	}
	if err := json.NewDecoder(listResp.Body).Decode(&listBody); err != nil {
		listResp.Body.Close()
		t.Fatalf("decode list users: %v", err)
	}
	listResp.Body.Close()
	if listResp.StatusCode != http.StatusOK || len(listBody.Users) != 6 {
		t.Fatalf("expected 200 with 6 users (1 bootstrap + 3 JSON + 2 CSV), got status=%d count=%d", listResp.StatusCode, len(listBody.Users))
	}

	var stuZhangID string
	for _, u := range listBody.Users {
		if u.Username == "atomic_ok" {
			t.Fatal("batch import with invalid row was not atomic: atomic_ok was inserted")
		}
		if u.Username == "stu_zhang" {
			stuZhangID = u.ID
		}
	}
	if stuZhangID == "" {
		t.Fatal("stu_zhang not found in user list")
	}

	// 4. Role boundaries: Instructor and Student MUST get 403 on all Admin endpoints.
	instructor := h.Login(t, "prof_li", "InstructorPass1!")
	student := h.Login(t, "stu_zhang", "StudentPass1!")

	for roleName, client := range map[string]*testkit.CookieClient{"instructor": instructor, "student": student} {
		cases := []struct {
			method string
			path   string
			body   any
		}{
			{http.MethodGet, "/api/v1/admin/users", nil},
			{http.MethodPost, "/api/v1/admin/users/import", map[string]any{"users": []any{}}},
			{http.MethodPatch, "/api/v1/admin/users/" + stuZhangID, map[string]any{"global_role": "admin"}},
			{http.MethodGet, "/api/v1/admin/audit-logs", nil},
		}
		for _, tc := range cases {
			r := client.DoJSON(t, tc.method, tc.path, tc.body)
			var env httpapi.ErrorEnvelope
			_ = json.NewDecoder(r.Body).Decode(&env)
			r.Body.Close()
			if r.StatusCode != http.StatusForbidden || env.Error.Code != httpapi.CodeForbidden {
				t.Fatalf("%s calling %s %s: expected 403 FORBIDDEN, got status=%d env=%+v", roleName, tc.method, tc.path, r.StatusCode, env)
			}
		}
	}

	// 5. Global role change immediately reflects on warm cached session (SessionCache evicted).
	// Warm student's SessionCache entry first.
	meBefore := student.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
	meBefore.Body.Close()
	if meBefore.StatusCode != http.StatusOK {
		t.Fatalf("expected student /me 200, got %d", meBefore.StatusCode)
	}

	promoteResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/users/"+stuZhangID, map[string]any{
		"global_role": "instructor",
	})
	var promotedBody struct {
		User struct {
			GlobalRole string `json:"global_role"`
		} `json:"user"`
	}
	if err := json.NewDecoder(promoteResp.Body).Decode(&promotedBody); err != nil {
		promoteResp.Body.Close()
		t.Fatalf("decode promote response: %v", err)
	}
	promoteResp.Body.Close()
	if promoteResp.StatusCode != http.StatusOK || promotedBody.User.GlobalRole != "instructor" {
		t.Fatalf("expected 200 with global_role=instructor, got status=%d body=%+v", promoteResp.StatusCode, promotedBody)
	}

	// Without advancing clock, student's existing cookie MUST immediately report instructor role.
	meAfter := student.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
	var meBody struct {
		User struct {
			GlobalRole string `json:"global_role"`
		} `json:"user"`
	}
	if err := json.NewDecoder(meAfter.Body).Decode(&meBody); err != nil {
		meAfter.Body.Close()
		t.Fatalf("decode meAfter: %v", err)
	}
	meAfter.Body.Close()
	if meAfter.StatusCode != http.StatusOK || meBody.User.GlobalRole != "instructor" {
		t.Fatalf("expected immediate role update in /me to instructor, got status=%d body=%+v", meAfter.StatusCode, meBody)
	}
}

func TestPanel_DeactivateUser_ImmediateKickout_SessionsCachePATs_AndBlocksLogin(t *testing.T) {
	startTime := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	fc := clock.NewFake(startTime)
	cacheSpy := &countingSessionCache{
		inner: auth.NewMemorySessionCache(fc, 60*time.Second),
	}

	h := testkit.NewPanelHarness(t,
		testkit.WithInitialTime(startTime),
		testkit.WithPanelOptions(
			app.WithClock(fc),
			app.WithSessionCache(cacheSpy),
		),
	)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Import target user.
	impResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]any{
			{
				"username":    "violator",
				"email":       "violator@univ.edu",
				"password":    "ViolatorPass1!",
				"global_role": "student",
			},
		},
	})
	var impBody struct {
		Users []struct {
			ID string `json:"id"`
		} `json:"users"`
	}
	_ = json.NewDecoder(impResp.Body).Decode(&impBody)
	impResp.Body.Close()
	if impResp.StatusCode != http.StatusCreated || len(impBody.Users) != 1 {
		t.Fatalf("import target user failed: %d", impResp.StatusCode)
	}
	targetID := impBody.Users[0].ID

	// Target user logs in on two separate browsers and warms SessionCache.
	browser1 := h.Login(t, "violator", "ViolatorPass1!")
	browser2 := h.Login(t, "violator", "ViolatorPass1!")
	for _, b := range []*testkit.CookieClient{browser1, browser2} {
		r := b.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
		r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("expected warm /me 200, got %d", r.StatusCode)
		}
	}
	if cacheSpy.hits.Load() == 0 {
		t.Fatal("expected SessionCache to be warm before deactivation")
	}

	// Target user creates two active PATs and verifies both work.
	createPAT := func(name string) *testkit.BearerClient {
		t.Helper()
		r := browser1.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
			"name":               name,
			"scopes":             []string{rbac.ScopeProblemsRead},
			"expires_in_seconds": 3600,
		})
		var body struct {
			Token string `json:"token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		r.Body.Close()
		if r.StatusCode != http.StatusCreated {
			t.Fatalf("create PAT %q failed: %d", name, r.StatusCode)
		}
		client := h.PATClient(body.Token)
		check := client.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
		check.Body.Close()
		if check.StatusCode != http.StatusOK {
			t.Fatalf("expected PAT %q valid before deactivation, got %d", name, check.StatusCode)
		}
		return client
	}
	pat1 := createPAT("cli-1")
	pat2 := createPAT("cli-2")

	// Admin deactivates target user.
	evictsBefore := cacheSpy.deleteByUser.Load()
	deactResp := admin.DoJSON(t, http.MethodPatch, "/api/v1/admin/users/"+targetID, map[string]any{
		"is_active": false,
	})
	deactResp.Body.Close()
	if deactResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 deactivating user, got %d", deactResp.StatusCode)
	}
	if cacheSpy.deleteByUser.Load() <= evictsBefore {
		t.Fatal("expected synchronous SessionCache.DeleteByUser on deactivation")
	}

	// WITHOUT advancing clock: both active browser sessions MUST immediately fail (401/403).
	for name, b := range map[string]*testkit.CookieClient{"browser1": browser1, "browser2": browser2} {
		r := b.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized && r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected %s to be immediately rejected after deactivation, got %d", name, r.StatusCode)
		}
	}

	// Both active PATs MUST immediately fail (401/403).
	for name, pc := range map[string]*testkit.BearerClient{"pat1": pat1, "pat2": pat2} {
		r := pc.DoJSON(t, http.MethodGet, "/api/v1/auth/me", nil)
		r.Body.Close()
		if r.StatusCode != http.StatusUnauthorized && r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected %s to be immediately rejected after deactivation, got %d", name, r.StatusCode)
		}
	}

	// Re-login with correct password MUST be rejected with 403 ACCOUNT_DISABLED.
	loginResp := h.RawRequest(t, http.MethodPost, "/api/v1/auth/login", map[string]string{
		"username": "violator",
		"password": "ViolatorPass1!",
	}, nil, nil)
	var loginEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(loginResp.Body).Decode(&loginEnv)
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusForbidden || loginEnv.Error.Code != httpapi.CodeAccountDisabled {
		t.Fatalf("expected 403 ACCOUNT_DISABLED on deactivated login, got status=%d env=%+v", loginResp.StatusCode, loginEnv)
	}

	// Audit log MUST record user.deactivated for targetID.
	auditResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action=user.deactivated&target_id="+targetID, nil)
	var auditBody struct {
		AuditLogs []struct {
			Action     string `json:"action"`
			TargetType string `json:"target_type"`
			TargetID   string `json:"target_id"`
		} `json:"audit_logs"`
	}
	_ = json.NewDecoder(auditResp.Body).Decode(&auditBody)
	auditResp.Body.Close()
	if auditResp.StatusCode != http.StatusOK || len(auditBody.AuditLogs) != 1 || auditBody.AuditLogs[0].TargetID != targetID {
		t.Fatalf("expected 1 user.deactivated audit record for %s, got status=%d body=%+v", targetID, auditResp.StatusCode, auditBody)
	}
}
