package app_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	nodeapp "simulsys/internal/node/app"
	nodeconfig "simulsys/internal/node/config"
	"simulsys/internal/panel/app"
	"simulsys/internal/panel/config"
	"simulsys/internal/panel/httpapi"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/testkit"
)

type testPKI struct {
	caCertPath     string
	serverCertPath string
	serverKeyPath  string
	clientCertPath string
	clientKeyPath  string
	caPool         *x509.CertPool
	clientCert     tls.Certificate
}

func generateTestPKI(t *testing.T) testPKI {
	t.Helper()
	dir := t.TempDir()

	// CA
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("gen ca key: %v", err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Simulsys Test CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(24 * time.Hour),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatalf("create ca cert: %v", err)
	}
	caCert, _ := x509.ParseCertificate(caDER)
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	caCertPath := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(caCertPath, caPEM, 0o600); err != nil {
		t.Fatalf("write ca.crt: %v", err)
	}

	writeLeaf := func(name string, extKeyUsage x509.ExtKeyUsage, ips []net.IP, dns []string) (string, string) {
		key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
		if err != nil {
			t.Fatalf("gen %s key: %v", name, err)
		}
		tmpl := &x509.Certificate{
			SerialNumber: big.NewInt(time.Now().UnixNano()),
			Subject:      pkix.Name{CommonName: name},
			NotBefore:    time.Now().Add(-time.Hour),
			NotAfter:     time.Now().Add(24 * time.Hour),
			KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
			ExtKeyUsage:  []x509.ExtKeyUsage{extKeyUsage},
			IPAddresses:  ips,
			DNSNames:     dns,
		}
		der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
		if err != nil {
			t.Fatalf("create %s cert: %v", name, err)
		}
		keyDER, err := x509.MarshalECPrivateKey(key)
		if err != nil {
			t.Fatalf("marshal %s key: %v", name, err)
		}
		certPath := filepath.Join(dir, name+".crt")
		keyPath := filepath.Join(dir, name+".key")
		if err := os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
			t.Fatalf("write %s.crt: %v", name, err)
		}
		if err := os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}), 0o600); err != nil {
			t.Fatalf("write %s.key: %v", name, err)
		}
		return certPath, keyPath
	}

	srvCert, srvKey := writeLeaf("panel-server", x509.ExtKeyUsageServerAuth, []net.IP{net.ParseIP("127.0.0.1")}, []string{"localhost"})
	cliCert, cliKey := writeLeaf("judge-node-client", x509.ExtKeyUsageClientAuth, nil, []string{"judge-node-1"})

	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM(caPEM)
	cc, err := tls.LoadX509KeyPair(cliCert, cliKey)
	if err != nil {
		t.Fatalf("load client keypair: %v", err)
	}

	return testPKI{
		caCertPath:     caCertPath,
		serverCertPath: srvCert,
		serverKeyPath:  srvKey,
		clientCertPath: cliCert,
		clientKeyPath:  cliKey,
		caPool:         pool,
		clientCert:     cc,
	}
}

func TestPanel_ControlTransportSecurity_Guards_TLS_And_MTLS(t *testing.T) {
	// 1. Startup guards: refuse insecure without flag, and refuse local_insecure_transport on wildcard/LAN/public addresses.
	badConfigs := []struct {
		name                   string
		controlAddr            string
		localInsecureTransport bool
	}{
		{"no_tls_no_insecure_flag_loopback", "127.0.0.1:2078", false},
		{"no_tls_no_insecure_flag_wildcard", ":2078", false},
		{"insecure_on_empty_host_wildcard", ":2078", true},
		{"insecure_on_0_0_0_0", "0.0.0.0:2078", true},
		{"insecure_on_ipv6_wildcard", "[::]:2078", true},
		{"insecure_on_lan_ip", "192.168.1.10:2078", true},
		{"insecure_on_10_lan_ip", "10.0.0.5:2078", true},
		{"insecure_on_public_ip", "203.0.113.10:2078", true},
	}
	for _, tc := range badConfigs {
		t.Run(tc.name, func(t *testing.T) {
			cfg := config.DefaultPanelConfig()
			cfg.DatabaseURL = "postgres://unused@127.0.0.1:5432/unused"
			cfg.ControlAddr = tc.controlAddr
			cfg.LocalInsecureTransport = tc.localInsecureTransport
			if _, err := app.NewPanel(cfg); err == nil {
				t.Fatalf("expected NewPanel to reject %s (addr=%q insecure=%v)", tc.name, tc.controlAddr, tc.localInsecureTransport)
			}
		})
	}

	// 2. TLS-only Panel: plaintext gRPC client fails; TLS client succeeds in Enroll.
	pki := generateTestPKI(t)
	hTLS := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.LocalInsecureTransport = false
		cfg.ControlTLSCertFile = pki.serverCertPath
		cfg.ControlTLSKeyFile = pki.serverKeyPath
	}))
	adminTLS := hTLS.Login(t, hTLS.AdminUsername, hTLS.AdminPassword)
	tokResp := adminTLS.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{"note": "tls-node"})
	var tokBody struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tokBody)
	tokResp.Body.Close()
	if tokResp.StatusCode != http.StatusCreated {
		t.Fatalf("issue token failed: %d", tokResp.StatusCode)
	}

	// Plaintext client against TLS Panel MUST fail.
	plainConn, err := grpc.NewClient(hTLS.ControlAddr(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatalf("new plaintext client: %v", err)
	}
	defer plainConn.Close()
	plainClient := simulsysv1.NewNodeControlServiceClient(plainConn)
	ctxPlain, cancelPlain := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelPlain()
	if _, err := plainClient.Enroll(ctxPlain, &simulsysv1.EnrollRequest{
		EnrollmentToken: tokBody.EnrollmentToken,
		NodeName:        "plain-fail",
	}); err == nil {
		t.Fatal("expected plaintext Enroll against TLS Panel to fail")
	}

	// TLS client succeeds.
	tlsConn, err := grpc.NewClient(hTLS.ControlAddr(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pki.caPool,
		ServerName: "localhost",
	})))
	if err != nil {
		t.Fatalf("new tls client: %v", err)
	}
	defer tlsConn.Close()
	tlsClient := simulsysv1.NewNodeControlServiceClient(tlsConn)
	enrollRes, err := tlsClient.Enroll(context.Background(), &simulsysv1.EnrollRequest{
		EnrollmentToken: tokBody.EnrollmentToken,
		NodeName:        "tls-node-1",
	})
	if err != nil {
		t.Fatalf("TLS Enroll failed: %v", err)
	}
	if enrollRes.NodeId == "" || !strings.HasPrefix(enrollRes.NodeCredential, "sim_node_") {
		t.Fatalf("unexpected TLS Enroll response: %+v", enrollRes)
	}

	// 3. Optional mTLS Panel: TLS client WITHOUT client cert fails; TLS client WITH client cert succeeds.
	hMTLS := testkit.NewPanelHarness(t, testkit.WithConfigMutator(func(cfg *config.PanelConfig) {
		cfg.LocalInsecureTransport = false
		cfg.ControlTLSCertFile = pki.serverCertPath
		cfg.ControlTLSKeyFile = pki.serverKeyPath
		cfg.ControlTLSClientCAFile = pki.caCertPath
	}))
	adminMTLS := hMTLS.Login(t, hMTLS.AdminUsername, hMTLS.AdminPassword)
	tokResp2 := adminMTLS.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{"note": "mtls-node"})
	var tokBody2 struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	_ = json.NewDecoder(tokResp2.Body).Decode(&tokBody2)
	tokResp2.Body.Close()

	// No client cert -> rejected by TLS handshake.
	noCertConn, err := grpc.NewClient(hMTLS.ControlAddr(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		MinVersion: tls.VersionTLS12,
		RootCAs:    pki.caPool,
		ServerName: "localhost",
	})))
	if err != nil {
		t.Fatalf("new no-client-cert tls client: %v", err)
	}
	defer noCertConn.Close()
	ctxNoCert, cancelNoCert := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelNoCert()
	if _, err := simulsysv1.NewNodeControlServiceClient(noCertConn).Enroll(ctxNoCert, &simulsysv1.EnrollRequest{
		EnrollmentToken: tokBody2.EnrollmentToken,
		NodeName:        "mtls-reject",
	}); err == nil {
		t.Fatal("expected Enroll without client certificate to fail against mTLS Panel")
	}

	// Valid client cert -> succeeds!
	mtlsConn, err := grpc.NewClient(hMTLS.ControlAddr(), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
		MinVersion:   tls.VersionTLS12,
		RootCAs:      pki.caPool,
		ServerName:   "localhost",
		Certificates: []tls.Certificate{pki.clientCert},
	})))
	if err != nil {
		t.Fatalf("new mtls client: %v", err)
	}
	defer mtlsConn.Close()
	mtlsRes, err := simulsysv1.NewNodeControlServiceClient(mtlsConn).Enroll(context.Background(), &simulsysv1.EnrollRequest{
		EnrollmentToken: tokBody2.EnrollmentToken,
		NodeName:        "mtls-node-1",
	})
	if err != nil {
		t.Fatalf("mTLS Enroll failed: %v", err)
	}
	if mtlsRes.NodeId == "" {
		t.Fatal("expected valid node_id from mTLS Enroll")
	}

	// 4. Full JudgeNode binary runtime connects over mTLS (Enroll + Connect handshake) using PEM files.
	tokResp3 := adminMTLS.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{"note": "mtls-full-node"})
	var tokBody3 struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	_ = json.NewDecoder(tokResp3.Body).Decode(&tokBody3)
	tokResp3.Body.Close()

	nodeCfg := nodeconfig.DefaultNodeConfig()
	nodeCfg.PanelAddr = hMTLS.ControlAddr()
	nodeCfg.OpsAddr = "127.0.0.1:0"
	nodeCfg.WorkDir = t.TempDir()
	nodeCfg.NodeName = "mtls-judge-node"
	nodeCfg.EnrollmentToken = tokBody3.EnrollmentToken
	nodeCfg.LocalInsecureTransport = false
	nodeCfg.TLSCAFile = pki.caCertPath
	nodeCfg.TLSCertFile = pki.clientCertPath
	nodeCfg.TLSKeyFile = pki.clientKeyPath
	nodeCfg.TLSServerName = "localhost"
	nodeCfg.MinFreeDiskBytes = 1024

	mtlsNode, err := nodeapp.NewJudgeNode(nodeCfg, nodeapp.WithClock(hMTLS.Clock))
	if err != nil {
		t.Fatalf("NewJudgeNode mTLS: %v", err)
	}
	if err := mtlsNode.Start(context.Background()); err != nil {
		t.Fatalf("Start mTLS JudgeNode: %v", err)
	}
	defer mtlsNode.Shutdown(context.Background())

	waitEventually(t, 5*time.Second, func() bool {
		return mtlsNode.Agent().IsConnected()
	})
}

func TestPanel_RealNodeControlService_PrincipalIsolation(t *testing.T) {
	h := testkit.NewPanelHarness(t)
	admin := h.Login(t, h.AdminUsername, h.AdminPassword)

	// Issue a real PAT and enroll a real Judge Node to get a real Node Credential.
	patResp := admin.DoJSON(t, http.MethodPost, "/api/v1/tokens", map[string]any{
		"name":               "isolation-pat",
		"scopes":             []string{rbac.ScopeAdmin},
		"expires_in_seconds": 3600,
	})
	var patBody struct {
		Token string `json:"token"`
	}
	_ = json.NewDecoder(patResp.Body).Decode(&patBody)
	patResp.Body.Close()

	tokResp := admin.DoJSON(t, http.MethodPost, "/api/v1/admin/nodes/enrollment-tokens", map[string]any{"note": "iso-node"})
	var tokBody struct {
		EnrollmentToken string `json:"enrollment_token"`
	}
	_ = json.NewDecoder(tokResp.Body).Decode(&tokBody)
	tokResp.Body.Close()

	client := dialControlInsecure(t, h.ControlAddr())
	enrolled, err := client.Enroll(context.Background(), &simulsysv1.EnrollRequest{
		EnrollmentToken: tokBody.EnrollmentToken,
		NodeName:        "iso-node",
	})
	if err != nil {
		t.Fatalf("Enroll failed: %v", err)
	}

	// 1. Real Node Credential calling human HTTP API MUST return 401 PRINCIPAL_ISOLATION_VIOLATION.
	r := h.RawRequest(t, http.MethodGet, "/api/v1/auth/me", nil, map[string]string{
		"Authorization": "Bearer " + enrolled.NodeCredential,
	}, nil)
	var errEnv httpapi.ErrorEnvelope
	_ = json.NewDecoder(r.Body).Decode(&errEnv)
	r.Body.Close()
	if r.StatusCode != http.StatusUnauthorized || errEnv.Error.Code != httpapi.CodePrincipalIsolation {
		t.Fatalf("expected 401 PRINCIPAL_ISOLATION_VIOLATION for real Node Credential on HTTP API, got %d %+v", r.StatusCode, errEnv)
	}

	// 2. Human PAT calling NodeControlService.Connect MUST be rejected with PermissionDenied.
	patCtx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("authorization", "Bearer "+patBody.Token))
	st, err := client.Connect(patCtx)
	if err == nil {
		_, err = st.Recv()
	}
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for PAT on NodeControlService.Connect, got %v", err)
	}

	// 3. HumanSession Cookie calling NodeControlService.Connect and Enroll MUST be rejected with PermissionDenied.
	cookieCtx := metadata.NewOutgoingContext(context.Background(), metadata.Pairs("cookie", httpapi.SessionCookieName+"="+admin.SessionCookie.Value))
	if _, err := client.Enroll(cookieCtx, &simulsysv1.EnrollRequest{EnrollmentToken: "sim_enroll_dummy"}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for HumanSession cookie on Enroll, got %v", err)
	}
	st2, err := client.Connect(cookieCtx)
	if err == nil {
		_, err = st2.Recv()
	}
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("expected PermissionDenied for HumanSession cookie on Connect, got %v", err)
	}
}
