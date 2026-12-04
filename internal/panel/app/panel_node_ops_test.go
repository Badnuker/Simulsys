package app_test

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	"simulsys/internal/node/agent"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/testkit"
)

func TestPanel_AdminNodeOps_Drain_RevokeInstantDisconnect_RedFlags_AndAuditLog(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Create Instructor and Student users to verify RBAC boundaries.
	imp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/users/import", map[string]any{
		"users": []map[string]string{
			{
				"username":     "inst_ops",
				"email":        "inst_ops@simulsys.local",
				"display_name": "Instructor Ops",
				"password":     "InstPass123!",
				"global_role":  "instructor",
			},
			{
				"username":     "stu_ops",
				"email":        "stu_ops@simulsys.local",
				"display_name": "Student Ops",
				"password":     "StuPass123!",
				"global_role":  "student",
			},
		},
	})
	imp.Body.Close()
	if imp.StatusCode != http.StatusCreated {
		t.Fatalf("import users failed: %d", imp.StatusCode)
	}
	instructor := h.Login(t, "inst_ops", "InstPass123!")
	student := h.Login(t, "stu_ops", "StuPass123!")

	nh := h.StartJudgeNode(t, func(cfg *nodeconfig.NodeConfig) {
		cfg.NodeName = "node-ops-1"
		cfg.Capabilities = []string{"plugin:builtin.objective@^1.0", "sandbox:tier0"}
	}, nodeapp.WithHandlers(agent.Handlers{
		PluginsProvider: func() []*simulsysv1.PluginInfo {
			return []*simulsysv1.PluginInfo{
				{
					PluginId:         "builtin.objective",
					Version:          "1.0.0",
					PluginApiVersion: "v1",
					ExecutionMode:    "single_shot",
					CircuitState:     "closed",
				},
			}
		},
	}))

	// 1. Capabilities summary: Instructor & Admin allowed (200), Student forbidden (403);
	//    Admin node management endpoints reject Instructor (403).
	capResp := instructor.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
	var capBody struct {
		OnlineNodeCount int      `json:"online_node_count"`
		Capabilities    []string `json:"capabilities"`
		Plugins         []struct {
			PluginID string `json:"plugin_id"`
		} `json:"plugins"`
	}
	_ = json.NewDecoder(capResp.Body).Decode(&capBody)
	capResp.Body.Close()
	if capResp.StatusCode != http.StatusOK || capBody.OnlineNodeCount != 1 || len(capBody.Plugins) != 1 {
		t.Fatalf("expected 200 capabilities summary for instructor, got status=%d body=%+v", capResp.StatusCode, capBody)
	}

	stuCapResp := student.DoJSON(t, http.MethodGet, "/api/v1/capabilities/summary", nil)
	stuCapResp.Body.Close()
	if stuCapResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for student on /api/v1/capabilities/summary, got %d", stuCapResp.StatusCode)
	}

	instNodesResp := instructor.DoJSON(t, http.MethodGet, "/api/v1/admin/nodes", nil)
	instNodesResp.Body.Close()
	if instNodesResp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for instructor on /api/v1/admin/nodes, got %d", instNodesResp.StatusCode)
	}

	// 2. Disk redline triggers zero available credits and red-flag alert in /api/v1/admin/ops/status.
	nh.Node.Pool().SetDiskRedline(true)
	nh.Node.Agent().SendUrgentHeartbeat()
	waitEventually(t, 3*time.Second, func() bool {
		r := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/ops/status", nil)
		defer r.Body.Close()
		var st struct {
			AvailableCredits struct {
				LightweightSlots int32 `json:"lightweight_slots"`
			} `json:"available_credits"`
			RedFlags struct {
				DiskRedlineNodes []string `json:"disk_redline_nodes"`
			} `json:"red_flags"`
		}
		_ = json.NewDecoder(r.Body).Decode(&st)
		return st.AvailableCredits.LightweightSlots == 0 && len(st.RedFlags.DiskRedlineNodes) == 1 && st.RedFlags.DiskRedlineNodes[0] == nh.NodeID().String()
	})
	nh.Node.Pool().SetDiskRedline(false)
	nh.Node.Agent().SendUrgentHeartbeat()
	waitEventually(t, 3*time.Second, func() bool {
		r := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/ops/status", nil)
		defer r.Body.Close()
		var st struct {
			AvailableCredits struct {
				LightweightSlots int32 `json:"lightweight_slots"`
			} `json:"available_credits"`
			RedFlags struct {
				DiskRedlineNodes []string `json:"disk_redline_nodes"`
			} `json:"red_flags"`
		}
		_ = json.NewDecoder(r.Body).Decode(&st)
		return st.AvailableCredits.LightweightSlots > 0 && len(st.RedFlags.DiskRedlineNodes) == 0
	})

	// 3. Admin sets node to Draining -> status='draining', effective available credits=0, Audit Log recorded.
	drainPath := "/api/v1/admin/nodes/" + nh.NodeID().String() + "/drain"
	drainResp := admin.DoJSON(t, http.MethodPost, drainPath, map[string]bool{"draining": true})
	var drainBody struct {
		Node struct {
			Status           string `json:"status"`
			Draining         bool   `json:"draining"`
			AvailableCredits struct {
				LightweightSlots int32 `json:"lightweight_slots"`
			} `json:"available_credits"`
		} `json:"node"`
	}
	_ = json.NewDecoder(drainResp.Body).Decode(&drainBody)
	drainResp.Body.Close()
	if drainResp.StatusCode != http.StatusOK || drainBody.Node.Status != "draining" || !drainBody.Node.Draining || drainBody.Node.AvailableCredits.LightweightSlots != 0 {
		t.Fatalf("unexpected drain response: status=%d body=%+v", drainResp.StatusCode, drainBody)
	}

	// 4. Admin revokes node -> active gRPC Connect stream disconnects IMMEDIATELY, node /readyz returns 503,
	//    and reconnect attempts with revoked Node Credential are rejected with Unauthenticated.
	revokePath := "/api/v1/admin/nodes/" + nh.NodeID().String() + "/revoke"
	revokeResp := admin.DoJSON(t, http.MethodPost, revokePath, nil)
	var revokeBody struct {
		Node struct {
			Status string `json:"status"`
			Online bool   `json:"online"`
		} `json:"node"`
	}
	_ = json.NewDecoder(revokeResp.Body).Decode(&revokeBody)
	revokeResp.Body.Close()
	if revokeResp.StatusCode != http.StatusOK || revokeBody.Node.Status != "revoked" || revokeBody.Node.Online {
		t.Fatalf("unexpected revoke response: status=%d body=%+v", revokeResp.StatusCode, revokeBody)
	}

	// Active stream MUST disconnect immediately without advancing FakeClock!
	waitEventually(t, 2*time.Second, func() bool {
		return !nh.Node.Agent().IsConnected() && nh.Node.Agent().IsRevoked()
	})

	// Judge Node /readyz MUST flip to 503 now that control stream is disconnected.
	readyResp := nh.OpsGET(t, "/readyz")
	readyResp.Body.Close()
	if readyResp.StatusCode != http.StatusServiceUnavailable {
		t.Fatalf("expected Judge Node /readyz 503 after revocation disconnect, got %d", readyResp.StatusCode)
	}

	// Direct reconnection attempt with the revoked Node Credential MUST fail Unauthenticated.
	ctrlClient := dialControlInsecure(t, h.ControlAddr())
	revokedCtx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs(
		"authorization", "Bearer "+nh.NodeCredential(),
	))
	st, err := ctrlClient.Connect(revokedCtx)
	if err == nil {
		_, err = st.Recv()
	}
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("expected Unauthenticated reconnecting with revoked Node Credential, got %v", err)
	}

	// Attempting to drain a revoked node returns 409 INVALID_STATE_TRANSITION.
	drainRevokedResp := admin.DoJSON(t, http.MethodPost, drainPath, map[string]bool{"draining": false})
	var errEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(drainRevokedResp.Body).Decode(&errEnv)
	drainRevokedResp.Body.Close()
	if drainRevokedResp.StatusCode != http.StatusConflict || errEnv.Error.Code != httpapi.CodeInvalidStateTransition {
		t.Fatalf("expected 409 INVALID_STATE_TRANSITION draining revoked node, got %d %+v", drainRevokedResp.StatusCode, errEnv)
	}

	// 5. Verify Audit Log captured node.enrolled, node.draining_set, and node.credential_revoked.
	for _, action := range []string{"node.enrollment_token_created", "node.enrolled", "node.draining_set", "node.credential_revoked"} {
		ar := admin.DoJSON(t, http.MethodGet, "/api/v1/admin/audit-logs?action="+action, nil)
		var ab struct {
			AuditLogs []map[string]any `json:"audit_logs"`
		}
		_ = json.NewDecoder(ar.Body).Decode(&ab)
		ar.Body.Close()
		if ar.StatusCode != http.StatusOK || len(ab.AuditLogs) == 0 {
			t.Fatalf("expected audit log entries for action %q, got status=%d len=%d", action, ar.StatusCode, len(ab.AuditLogs))
		}
	}
}
