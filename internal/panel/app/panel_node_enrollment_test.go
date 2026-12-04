package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/config"
	"simulsys/internal/testkit"
)

func dialControlInsecure(t *testing.T, addr string) simulsysv1.NodeControlServiceClient {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("dial panel control gRPC %s: %v", addr, err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return simulsysv1.NewNodeControlServiceClient(conn)
}

func TestPanel_EnrollmentToken_SingleUse_Expiry_HashOnly_AndAuditLog(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	client := dialControlInsecure(t, h.ControlAddr())

	// 1. Non-admin (student) cannot issue enrollment tokens.
	createUserResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{
				"username":     "inst1",
				"email":        "inst1@simulsys.local",
				"display_name": "Instructor 1",
				"password":     "InstPass123!",
				"global_role":  "instructor",
			},
		},
	})
	createUserResp.Body.Close()
	if createUserResp.StatusCode != http.StatusCreated {
		t.Fatalf("import instructor failed: %d", createUserResp.StatusCode)
	}
	inst := h.Login(t, "inst1", "InstPass123!")
	forbidResp := inst.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{
		"note": "unauthorized-attempt",
	})
	forbidResp.Body.Close()
	if forbidResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for instructor issuing enrollment token, got %d", forbidResp.StatusCode)
	}

	// 2. Admin issues a 15-minute single-use Enrollment Token.
	resp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{
		"note": "lab-node-1",
	})
	var issued struct {
		TokenID         string `json:"token_id"`
		EnrollmentToken string `json:"enrollment_token"`
		Note            string `json:"note"`
		ExpiresAt       string `json:"expires_at"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&issued); err != nil {
		resp.Body.Close()
		t.Fatalf("decode enrollment token response: %v", err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusCreated {
		t.Fatalf("expected 201 Created, got %d", resp.StatusCode)
	}
	if !strings.HasPrefix(issued.EnrollmentToken, "sim_enroll_") {
		t.Fatalf("expected sim_enroll_ prefix, got %q", issued.EnrollmentToken)
	}
	expTime, err := time.Parse(time.RFC3339, issued.ExpiresAt)
	if err != nil {
		t.Fatalf("parse expires_at %q: %v", issued.ExpiresAt, err)
	}
	wantExp := h.Clock.Now().Add(15 * time.Minute)
	if !expTime.Equal(wantExp) {
		t.Fatalf("expected 15m expiry %s, got %s", wantExp, expTime)
	}

	// 3. Concurrent Enroll attempts with the same token: strictly ONE succeeds, others fail Unauthenticated.
	const racers = 4
	var wg sync.WaitGroup
	results := make([]*simulsysv1.EnrollResponse, racers)
	errs := make([]error, racers)
	for i := 0; i < racers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = client.Enroll(context.Background(), &simulsysv1.EnrollRequest{
				EnrollmentToken: issued.EnrollmentToken,
				NodeName:        "judge-node-1",
				HostArch:        "amd64",
				Hostname:        "lab-host-1",
			})
		}(i)
	}
	wg.Wait()

	var enrolled *simulsysv1.EnrollResponse
	successCount := 0
	for i := 0; i < racers; i++ {
		if errs[i] == nil {
			successCount++
			enrolled = results[i]
		} else if status.Code(errs[i]) != codes.Unauthenticated {
			t.Fatalf("racer %d: expected Unauthenticated, got %v", i, errs[i])
		}
	}
	if successCount != 1 || enrolled == nil {
		t.Fatalf("expected strictly 1 Enroll success under concurrency, got %d", successCount)
	}
	if enrolled.NodeId == "" || !strings.HasPrefix(enrolled.NodeCredential, auth.NodeCredentialPrefix) {
		t.Fatalf("unexpected EnrollResponse: node_id=%q cred_prefix_ok=%v", enrolled.NodeId, strings.HasPrefix(enrolled.NodeCredential, auth.NodeCredentialPrefix))
	}

	// 4. Subsequent reuse of the consumed Enrollment Token MUST be rejected.
	if _, err := client.Enroll(context.Background(), &simulsysv1.EnrollRequest{
		EnrollmentToken: issued.EnrollmentToken,
		NodeName:        "replay-node",
	}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated on token replay, got %v", err)
	}

	// 5. Verify database stores ONLY hashes (never plaintext Enrollment Token or Node Credential).
	var plainCount int
	err = h.DB.Pool.QueryRow(context.Background(), `
		SELECT
			(SELECT COUNT(*) FROM node_enrollment_tokens WHERE token_hash = convert_to($1, 'UTF8') OR note LIKE '%' || $1 || '%') +
			(SELECT COUNT(*) FROM judge_nodes WHERE credential_hash = convert_to($2, 'UTF8') OR name LIKE '%' || $2 || '%') +
			(SELECT COUNT(*) FROM audit_logs WHERE metadata_json::text LIKE '%' || $1 || '%' OR metadata_json::text LIKE '%' || $2 || '%')
	`, issued.EnrollmentToken, enrolled.NodeCredential).Scan(&plainCount)
	if err != nil {
		t.Fatalf("check hash-only persistence: %v", err)
	}
	if plainCount != 0 {
		t.Fatalf("plaintext token or node credential leaked into database (count=%d)", plainCount)
	}

	// 6. Token expiration verified deterministically via FakeClock (15 minutes).
	resp2 := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{
		"note": "expiring-token",
	})
	var issued2 struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	_ = json.NewDecoder(resp2.Body).Decode(&issued2)
	resp2.Body.Close()
	if resp2.StatusCode != http.StatusCreated {
		t.Fatalf("issue second enrollment token failed: %d", resp2.StatusCode)
	}

	h.Clock.Advance(15*time.Minute + time.Second)
	if _, err := client.Enroll(context.Background(), &simulsysv1.EnrollRequest{
		EnrollmentToken: issued2.EnrollmentToken,
		NodeName:        "late-node",
	}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated after 15m expiry, got %v", err)
	}

	// 7. Verify Audit Log recorded both enrollment token creation and node enrollment.
	auditResp := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action=node.enrolled", nil)
	var auditBody struct {
		AuditLogs []struct {
			Action     string `json:"action"`
			TargetType string `json:"target_type"`
			TargetID   string `json:"target_id"`
		} `json:"audit_logs"`
	}
	if err := json.NewDecoder(auditResp.Body).Decode(&auditBody); err != nil {
		auditResp.Body.Close()
		t.Fatalf("decode audit logs: %v", err)
	}
	auditResp.Body.Close()
	if len(auditBody.AuditLogs) != 1 || auditBody.AuditLogs[0].TargetID != enrolled.NodeId {
		t.Fatalf("expected 1 node.enrolled audit log for %s, got %+v", enrolled.NodeId, auditBody.AuditLogs)
	}
}

func TestPanel_BootstrapEnrollmentToken_IdempotentAndSingleUse(t *testing.T) {
	const bootstrapTok = "sim_enroll_bootstrap_single_node_token_001"
	h := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.BootstrapEnrollmentToken = bootstrapTok
	}))

	client := dialControlInsecure(t, h.ControlAddr())
	res, err := client.Enroll(context.Background(), &simulsysv1.EnrollRequest{
		EnrollmentToken: bootstrapTok,
		NodeName:        "local-single-node",
		HostArch:        "amd64",
		Hostname:        "localhost",
	})
	if err != nil {
		t.Fatalf("Enroll with bootstrap token failed: %v", err)
	}
	if res.NodeId == "" || !strings.HasPrefix(res.NodeCredential, auth.NodeCredentialPrefix) {
		t.Fatalf("unexpected bootstrap EnrollResponse: %+v", res)
	}

	// Restarting Panel with the same BootstrapEnrollmentToken MUST NOT re-enable the consumed token.
	h.RestartPanel(t)
	client2 := dialControlInsecure(t, h.ControlAddr())
	if _, err := client2.Enroll(context.Background(), &simulsysv1.EnrollRequest{
		EnrollmentToken: bootstrapTok,
		NodeName:        "second-node-attempt",
	}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected consumed bootstrap token to remain invalid after Panel restart, got %v", err)
	}
}
