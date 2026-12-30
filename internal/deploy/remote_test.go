package deploy_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func tlsDir(t *testing.T, dir string) string {
	t.Helper()
	return filepath.Join(dir, env(t, dir)["SIMULSYS_TLS_DIR"])
}

func TestOperatorClientIdentity(t *testing.T) {
	issuer := panel(t)
	ca, err := tls.LoadX509KeyPair(filepath.Join(tlsDir(t, issuer), "ca.crt"), filepath.Join(issuer, env(t, issuer)["SIMULSYS_CA_DIR"], "ca.key"))
	if err != nil {
		t.Fatal(err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, leaf, ca.Leaf, key.Public(), ca.PrivateKey)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	input := t.TempDir()
	put := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(input, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	put("client-ca.crt", read(t, tlsDir(t, issuer), "ca.crt"))
	put("client.crt", string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})))
	put("client.key", string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})))
	dir := t.TempDir()
	run(t, dir, "", true, "init", "--role", "standalone", "--version", version)
	run(t, dir, "", true, "remote", "--bind", "10.11.12.13", "--mtls-dir", input)
	saved := read(t, dir, "deployment.env")
	installed := filepath.Join(dir, env(t, dir)["SIMULSYS_MTLS_DIR"])
	if read(t, installed, "client.key") != read(t, input, "client.key") {
		t.Fatal("missing operator-supplied node identity")
	}
	run(t, dir, "", true, "init", "--role", "standalone", "--version", version)
	run(t, dir, "", true, "export")
	if strings.Contains(read(t, dir, "node-profile.json"), "PRIVATE KEY") {
		t.Fatal("private key exported")
	}
	put("client.key", read(t, input, "client.key")+read(t, filepath.Join(issuer, env(t, issuer)["SIMULSYS_CA_DIR"]), "ca.key"))
	run(t, dir, "", false, "mtls", "--mtls-dir", input)
	put("client.key", read(t, tlsDir(t, issuer), "server.key"))
	put("client.crt", read(t, tlsDir(t, issuer), "server.crt"))
	run(t, dir, "", false, "mtls", "--mtls-dir", input)
	if read(t, dir, "deployment.env") != saved {
		t.Fatal("restart or invalid client credentials changed active configuration")
	}
}

func TestMissingLocalAuthority(t *testing.T) {
	dir := panel(t)
	original := filepath.Join(dir, env(t, dir)["SIMULSYS_CA_DIR"])
	if original == tlsDir(t, dir) {
		t.Fatal("Panel serving directory must not include the signing authority")
	}
	run(t, dir, "", true, "renew")
	if err := os.Remove(filepath.Join(original, "ca.key")); err != nil {
		t.Fatal(err)
	}
	saved := read(t, dir, "deployment.env")
	run(t, dir, "", false, "check")
	run(t, dir, "", false, "renew")
	if read(t, dir, "deployment.env") != saved {
		t.Fatal("lost CA key silently reset trust")
	}
}

func TestImportedCertificates(t *testing.T) {
	issuer := panel(t)
	foreign := panel(t)
	candidate := tlsDir(t, issuer)
	dir := t.TempDir()
	run(t, dir, "", true, "init", "--role", "panel", "--version", version)
	saved := read(t, dir, "deployment.env")
	run(t, dir, "", false, "remote", "--bind", "10.11.12.14", "--import-dir", candidate)
	mixed := t.TempDir()
	for _, name := range []string{"ca.crt", "server.crt", "server.key"} {
		body := read(t, candidate, name)
		if name == "server.key" {
			body += read(t, filepath.Join(issuer, env(t, issuer)["SIMULSYS_CA_DIR"]), "ca.key")
		}
		if err := os.WriteFile(filepath.Join(mixed, name), []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(t, dir, "", false, "remote", "--bind", "10.11.12.13", "--import-dir", mixed)
	if saved != read(t, dir, "deployment.env") {
		t.Fatal("invalid certificate import changed active environment")
	}
	remote := []string{"remote", "--bind", "10.11.12.13", "--import-dir", candidate}
	run(t, dir, "", true, remote...)
	run(t, dir, "", true, remote...)
	if _, err := os.Stat(filepath.Join(tlsDir(t, dir), "ca.key")); !os.IsNotExist(err) {
		t.Fatal("import copied a private CA")
	}
	before := read(t, dir, "deployment.env")
	run(t, dir, "", false, "renew")
	run(t, dir, "", false, "renew", "--import-dir", tlsDir(t, foreign))
	if before != read(t, dir, "deployment.env") {
		t.Fatal("untrusted renewal changed active configuration")
	}
	run(t, issuer, "", true, "renew")
	run(t, dir, "", true, "renew", "--import-dir", tlsDir(t, issuer))
	if read(t, tlsDir(t, issuer), "server.crt") != read(t, tlsDir(t, dir), "server.crt") || read(t, dir, "deployment.env.bak") != before {
		t.Fatal("imported renewal did not preserve previous configuration and activate the supplied leaf")
	}
}

func TestRemoteExpansionAndRenewal(t *testing.T) {
	dir := t.TempDir()
	run(t, dir, "", true, "init", "--role", "standalone", "--version", version)
	before := read(t, dir, "deployment.env")
	local := env(t, dir)
	for _, bind := range []string{"0.0.0.0", "127.0.0.1", "203.0.113.1"} {
		run(t, dir, "", false, "remote", "--bind", bind)
	}
	run(t, dir, "", false, "remote", "--bind", "10.5.0.1", "--host", "example.org/path")
	remote := []string{"remote", "--bind", "10.5.0.1", "--host", "school.example.org", "--data-port", "2443"}
	run(t, dir, "", true, remote...)
	cfg := env(t, dir)
	for _, key := range []string{"COMPOSE_PROJECT_NAME", "POSTGRES_PASSWORD", "SIMULSYS_ENROLLMENT_TOKEN", "SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD", "SIMULSYS_DATA_TOKEN_SECRET"} {
		if cfg[key] != local[key] {
			t.Fatalf("expansion changed %s", key)
		}
	}
	if cfg["SIMULSYS_REMOTE"] != "true" || cfg["SIMULSYS_PANEL_ADDR"] != "panel:2078" || cfg["SIMULSYS_TLS_SERVER_NAME"] != "school.example.org" || cfg["INTERNAL_DATA_BASE_URL"] != "https://school.example.org:2443" || read(t, dir, "deployment.env.bak") != before {
		t.Fatal("missing original backup or incorrect remote addressing")
	}
	old := tlsDir(t, dir)
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM([]byte(read(t, old, "ca.crt"))) {
		t.Fatal("missing public CA")
	}
	verify := func() *x509.Certificate {
		t.Helper()
		path := tlsDir(t, dir)
		pair, err := tls.LoadX509KeyPair(filepath.Join(path, "server.crt"), filepath.Join(path, "server.key"))
		if err != nil {
			t.Fatal(err)
		}
		if _, err := pair.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "school.example.org"}); err != nil {
			t.Fatal(err)
		}
		return pair.Leaf
	}
	first := verify()
	run(t, dir, "", true, remote...)
	run(t, dir, "", false, "remote", "--bind", "10.6.0.2")
	if tlsDir(t, dir) != old || !strings.Contains(run(t, dir, "", true, "check"), "expires=") {
		t.Fatal("restart replaced the certificate or hid its expiration")
	}
	run(t, dir, "", true, "renew")
	second := verify()
	if first.Equal(second) || string(first.RawSubjectPublicKeyInfo) == string(second.RawSubjectPublicKeyInfo) || read(t, old, "server.key") == read(t, tlsDir(t, dir), "server.key") {
		t.Fatal("renewal failed to rotate the leaf key under the original CA")
	}
	if err := os.Rename(filepath.Join(tlsDir(t, dir), "server.key"), filepath.Join(dir, "moved.key")); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "", false, "check")
	run(t, dir, "", false, "init", "--role", "standalone", "--version", version)
}
