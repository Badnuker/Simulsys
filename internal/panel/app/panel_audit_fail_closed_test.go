package app_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/service"
	"simulsys/internal/panel/store"
	"simulsys/internal/plugins/objective"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func TestControlPlaneServices_FailClosedWhenAuditServiceNil(t *testing.T) {
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	ctx := context.Background()
	if _, err := migrations.Run(ctx, tdb.Pool, fc); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}

	// Bootstrap an admin user + a target student using a live AuditService so we have valid actors/targets.
	liveAudit := auth.NewAuditService(tdb.Pool, fc)
	liveUsers := auth.NewUserAdminService(tdb.Pool, nil, liveAudit, nil, fc)
	createdUsers, err := liveUsers.BatchImport(ctx, nil, []auth.BatchUserInput{
		{Username: "audit_admin", Email: "audit_admin@simulsys.local", DisplayName: "Audit Admin", Password: "AdminPassword123!", GlobalRole: rbac.RoleAdmin},
		{Username: "audit_student", Email: "audit_student@simulsys.local", DisplayName: "Audit Student", Password: "StudentPassword123!", GlobalRole: rbac.RoleStudent},
	}, "json", "127.0.0.1")
	if err != nil {
		t.Fatalf("seed users: %v", err)
	}
	adminUser := createdUsers[0]
	studentUser := createdUsers[1]
	adminPrincipal := &auth.Principal{
		Type: auth.PrincipalHumanSession,
		User: adminUser,
	}

	// 1. PluginService with nil auditSvc MUST fail closed and NOT persist the plugin.
	nilPluginSvc := service.NewPluginService(tdb.Pool, nil, fc)
	if _, err := nilPluginSvc.Register(ctx, adminPrincipal, objective.ManifestJSON(), true, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from PluginService.Register, got %v", err)
	}
	if _, _, err := nilPluginSvc.GetByIDVersion(ctx, "builtin.objective", "1.0.0"); err == nil {
		t.Fatal("PluginService.Register persisted plugin despite nil auditSvc")
	}

	// Seed the plugin with live audit, then test SetEnabled and Uninstall with nil auditSvc.
	livePluginSvc := service.NewPluginService(tdb.Pool, liveAudit, fc)
	if _, err := livePluginSvc.Register(ctx, adminPrincipal, objective.ManifestJSON(), true, "127.0.0.1"); err != nil {
		t.Fatalf("seed plugin: %v", err)
	}
	if _, err := nilPluginSvc.SetEnabled(ctx, adminPrincipal, "builtin.objective", "1.0.0", false, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from PluginService.SetEnabled, got %v", err)
	}
	if rec, _, err := livePluginSvc.GetByIDVersion(ctx, "builtin.objective", "1.0.0"); err != nil || !rec.Enabled {
		t.Fatalf("PluginService.SetEnabled mutated enabled state despite nil auditSvc: rec=%+v err=%v", rec, err)
	}
	if err := nilPluginSvc.Uninstall(ctx, adminPrincipal, "builtin.objective", "1.0.0", "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from PluginService.Uninstall, got %v", err)
	}
	if _, _, err := livePluginSvc.GetByIDVersion(ctx, "builtin.objective", "1.0.0"); err != nil {
		t.Fatalf("PluginService.Uninstall deleted plugin despite nil auditSvc: %v", err)
	}

	// 2. controlplane.Service with nil auditSvc MUST fail closed on IssueEnrollmentToken,
	// EnsureBootstrapEnrollmentToken, Enroll, SetNodeDraining, and RevokeNode.
	nilCP := controlplane.NewService(tdb.Pool, nil, fc)
	if _, err := nilCP.IssueEnrollmentToken(ctx, adminPrincipal, "nil-audit-token", 5*time.Minute, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from IssueEnrollmentToken, got %v", err)
	}
	if _, err := nilCP.EnsureBootstrapEnrollmentToken(ctx, "sim_enroll_bootstrap_failclosed_123456"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from EnsureBootstrapEnrollmentToken, got %v", err)
	}

	liveCP := controlplane.NewService(tdb.Pool, liveAudit, fc)
	issuedTok, err := liveCP.IssueEnrollmentToken(ctx, adminPrincipal, "for-enroll-test", 5*time.Minute, "127.0.0.1")
	if err != nil {
		t.Fatalf("seed enrollment token: %v", err)
	}
	if _, err := nilCP.Enroll(ctx, &simulsysv1.EnrollRequest{
		EnrollmentToken: issuedTok.RawToken,
		NodeName:        "nil-audit-node",
	}); err == nil || !strings.Contains(err.Error(), "audit service unavailable") {
		t.Fatalf("expected audit service unavailable from controlplane.Enroll, got %v", err)
	}
	// Enrollment token must still be unconsumed because Enroll tx rolled back -> liveCP.Enroll succeeds!
	enrollResp, err := liveCP.Enroll(ctx, &simulsysv1.EnrollRequest{
		EnrollmentToken: issuedTok.RawToken,
		NodeName:        "live-audit-node",
	})
	if err != nil {
		t.Fatalf("expected rolled-back enrollment token to still work with liveCP.Enroll: %v", err)
	}
	nodeViews, err := liveCP.ListNodes(ctx)
	if err != nil || len(nodeViews) != 1 {
		t.Fatalf("expected 1 enrolled node, got len=%d err=%v", len(nodeViews), err)
	}
	nodeID := nodeViews[0].ID
	if enrollResp.GetNodeId() != nodeID.String() {
		t.Fatalf("nodeID mismatch")
	}
	if _, err := nilCP.SetNodeDraining(ctx, adminPrincipal, nodeID, true, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from SetNodeDraining, got %v", err)
	}
	if _, err := nilCP.RevokeNode(ctx, adminPrincipal, nodeID, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from RevokeNode, got %v", err)
	}
	nodeViewsAfter, err := liveCP.ListNodes(ctx)
	if err != nil || len(nodeViewsAfter) != 1 || nodeViewsAfter[0].Status != store.NodeStatusActive {
		t.Fatalf("node status mutated despite nil auditSvc: %+v err=%v", nodeViewsAfter, err)
	}

	// 3. auth.UserAdminService with nil audit MUST fail closed on BatchImport and UpdateUser.
	nilUsers := auth.NewUserAdminService(tdb.Pool, nil, nil, nil, fc)
	if _, err := nilUsers.BatchImport(ctx, adminPrincipal, []auth.BatchUserInput{
		{Username: "should_not_exist", Email: "nope@simulsys.local", DisplayName: "Nope", Password: "Password123!", GlobalRole: rbac.RoleStudent},
	}, "json", "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from UserAdminService.BatchImport, got %v", err)
	}
	if _, err := store.NewUserStore(tdb.Pool).GetByUsernameOrEmail(ctx, "should_not_exist"); err == nil {
		t.Fatal("UserAdminService.BatchImport persisted user despite nil audit")
	}

	newRole := rbac.RoleInstructor
	if _, err := nilUsers.UpdateUser(ctx, adminPrincipal, studentUser.ID, auth.UserPatchInput{GlobalRole: &newRole}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from UpdateUser(role change), got %v", err)
	}
	inactive := false
	if _, err := nilUsers.UpdateUser(ctx, adminPrincipal, studentUser.ID, auth.UserPatchInput{IsActive: &inactive}, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from UpdateUser(deactivate), got %v", err)
	}
	reloadedStudent, err := store.NewUserStore(tdb.Pool).GetByID(ctx, studentUser.ID)
	if err != nil || reloadedStudent.GlobalRole != rbac.RoleStudent || !reloadedStudent.IsActive {
		t.Fatalf("student user mutated despite nil audit: %+v err=%v", reloadedStudent, err)
	}

	// 4. ProblemService with nil auditSvc MUST fail closed on GrantMaintainer and RevokeMaintainer.
	nilProbSvc := service.NewProblemService(tdb.Pool, livePluginSvc, nil, liveCP, nil, fc)
	rawDraftCfg, err := json.Marshal(validObjectiveDraftConfig("4"))
	if err != nil {
		t.Fatalf("marshal draft config: %v", err)
	}
	prob, err := nilProbSvc.CreateProblem(ctx, adminPrincipal, service.CreateProblemInput{
		Title:         "Fail Closed Problem",
		Visibility:    store.ProblemVisibilityPrivate,
		PluginID:      "builtin.objective",
		PluginVersion: "1.0.0",
		DraftConfig:   rawDraftCfg,
	})
	if err != nil {
		t.Fatalf("CreateProblem: %v", err)
	}
	if _, err := nilProbSvc.GrantMaintainer(ctx, adminPrincipal, prob.ID, studentUser.ID, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from GrantMaintainer, got %v", err)
	}
	liveProbSvc := service.NewProblemService(tdb.Pool, livePluginSvc, nil, liveCP, liveAudit, fc)
	if _, err := liveProbSvc.GrantMaintainer(ctx, adminPrincipal, prob.ID, studentUser.ID, "127.0.0.1"); err != nil {
		t.Fatalf("seed maintainer: %v", err)
	}
	if err := nilProbSvc.RevokeMaintainer(ctx, adminPrincipal, prob.ID, studentUser.ID, "127.0.0.1"); !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from RevokeMaintainer, got %v", err)
	}
	maintainers, err := liveProbSvc.ListMaintainers(ctx, adminPrincipal, prob.ID)
	if err != nil || len(maintainers) != 2 { // admin creator + studentUser
		t.Fatalf("maintainers mutated despite nil auditSvc: len=%d err=%v", len(maintainers), err)
	}

	// 5. AssessmentService with nil audit MUST fail closed with an error (not panic!) on SetMember.
	nilAssessSvc := service.NewAssessmentService(tdb.Pool, liveProbSvc, nil, fc)
	createdAssess, err := nilAssessSvc.Create(ctx, adminPrincipal, service.CreateAssessmentInput{
		Assessment: store.Assessment{
			Title:      "Fail Closed Assessment",
			AccessMode: "roster_only",
			StartsAt:   fc.Now().UTC(),
			EndsAt:     fc.Now().UTC().Add(time.Hour),
		},
	})
	if err != nil {
		t.Fatalf("Create assessment: %v", err)
	}
	err = nilAssessSvc.SetMember(ctx, adminPrincipal, createdAssess.ID, studentUser.ID, store.AssessmentRoleGrader, true, "127.0.0.1")
	if !errors.Is(err, auth.ErrAuditServiceUnavailable) {
		t.Fatalf("expected ErrAuditServiceUnavailable from AssessmentService.SetMember, got %v", err)
	}

	// 6. When audit_logs write fails at DB level, high-risk transaction rolls back cleanly.
	if _, err := tdb.Pool.Exec(ctx, `ALTER TABLE audit_logs ADD CHECK (action <> 'plugin.disabled') NOT VALID`); err != nil {
		t.Fatalf("add audit check constraint: %v", err)
	}
	if _, err := livePluginSvc.SetEnabled(ctx, adminPrincipal, "builtin.objective", "1.0.0", false, "127.0.0.1"); err == nil {
		t.Fatal("expected SetEnabled to fail when audit_logs write fails")
	}
	if rec, _, err := livePluginSvc.GetByIDVersion(ctx, "builtin.objective", "1.0.0"); err != nil || !rec.Enabled {
		t.Fatalf("SetEnabled committed despite audit_logs insert failure: rec=%+v err=%v", rec, err)
	}
}
