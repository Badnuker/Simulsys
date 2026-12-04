package testkit

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
)

// NodeHarness manages a real in-process Judge Node enrolled and connected to a PanelHarness.
type NodeHarness struct {
	Node       *nodeapp.JudgeNode
	Config     nodeconfig.NodeConfig
	WorkDir    string
	httpClient *http.Client
}

// StartJudgeNode issues an Enrollment Token via Panel, starts a real Judge Node speaking the
// real NodeControlService gRPC protocol, waits for initial Connect handshake, and registers cleanup.
func (h *PanelHarness) StartJudgeNode(t testing.TB, mutateCfg func(*nodeconfig.NodeConfig), opts ...nodeapp.Option) *NodeHarness {
	t.Helper()

	admin := h.Login(t, h.AdminUsername, h.AdminPassword)
	tokResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{
		"note": "testkit-judge-node",
	})
	var issued struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&issued); err != nil {
		tokResp.Body.Close()
		t.Fatalf("testkit: decode enrollment token: %v", err)
	}
	tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusCreated {
		t.Fatalf("testkit: issue enrollment token failed: %d", tokResp.StatusCode)
	}

	workDir := t.TempDir()
	cfg := nodeconfig.DefaultNodeConfig()
	cfg.PanelAddr = h.ControlAddr()
	cfg.OpsAddr = "127.0.0.1:0"
	cfg.WorkDir = workDir
	cfg.NodeName = "testkit-node"
	cfg.EnrollmentToken = issued.EnrollmentToken
	cfg.LocalInsecureTransport = true
	cfg.MinFreeDiskBytes = 1024 // low threshold for test filesystems
	if mutateCfg != nil {
		mutateCfg(&cfg)
	}

	allOpts := make([]nodeapp.Option, 0, 1+len(opts))
	allOpts = append(allOpts, nodeapp.WithClock(h.Clock))
	allOpts = append(allOpts, opts...)

	node, err := nodeapp.NewJudgeNode(cfg, allOpts...)
	if err != nil {
		t.Fatalf("testkit: NewJudgeNode failed: %v", err)
	}

	startCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := node.Start(startCtx); err != nil {
		t.Fatalf("testkit: start judge node failed: %v", err)
	}

	nh := &NodeHarness{
		Node:       node,
		Config:     cfg,
		WorkDir:    workDir,
		httpClient: &http.Client{Timeout: 5 * time.Second},
	}

	// Wait until bidirectional Connect handshake completes.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if node.Agent().IsConnected() {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !node.Agent().IsConnected() {
		_ = node.Shutdown(context.Background())
		t.Fatal("testkit: judge node did not complete Connect handshake within 5s")
	}

	t.Cleanup(func() {
		shutCtx, cancelShut := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelShut()
		_ = node.Shutdown(shutCtx)
	})

	return nh
}

// OpsURL returns the Judge Node's local ops HTTP base URL.
func (nh *NodeHarness) OpsURL() string {
	return "http://" + nh.Node.OpsAddr()
}

// OpsGET performs a GET request against the Judge Node's ops listener (/healthz, /readyz).
func (nh *NodeHarness) OpsGET(t testing.TB, path string) *http.Response {
	t.Helper()
	resp, err := nh.httpClient.Get(nh.OpsURL() + path)
	if err != nil {
		t.Fatalf("testkit: node OpsGET %s failed: %v", path, err)
	}
	return resp
}

// NodeID returns the enrolled Judge Node UUID.
func (nh *NodeHarness) NodeID() uuid.UUID {
	return nh.Node.NodeID()
}

// NodeCredential returns the Judge Node's sim_node_* credential.
func (nh *NodeHarness) NodeCredential() string {
	return nh.Node.NodeCredential()
}
