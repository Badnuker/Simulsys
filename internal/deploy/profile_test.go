package deploy_test

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func panel(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	run(t, dir, "", true, "init", "--role", "panel", "--version", version, "--bind", "10.11.12.13")
	run(t, dir, "", true, "export")
	return dir
}

func TestNodeProfileAndTrust(t *testing.T) {
	dir := panel(t)
	data := read(t, dir, "node-profile.json")
	if strings.Contains(data, "PRIVATE KEY") || strings.Contains(data, "sim_enroll_") {
		t.Fatal("export leaked private material")
	}
	for _, key := range []string{"POSTGRES_PASSWORD", "SIMULSYS_DATA_TOKEN_SECRET", "SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD"} {
		if strings.Contains(data, env(t, dir)[key]) {
			t.Fatal("export leaked Panel secrets")
		}
	}
	originalCA := read(t, tlsDir(t, dir), "ca.crt")
	var profile map[string]string
	if err := json.Unmarshal([]byte(data), &profile); err != nil {
		t.Fatal(err)
	}
	if len(profile) != 5 || profile["version"] != version || profile["caPEM"] != originalCA || profile["controlAddress"] != "10.11.12.13:2078" || profile["dataURL"] != "https://10.11.12.13:2081" {
		t.Fatal("incorrect addresses, version or public trust")
	}
	token := "sim_enroll_" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{25}, 32))
	node := t.TempDir()
	init := []string{"init", "--role", "node", "--version", version, "--profile", filepath.Join(dir, "node-profile.json")}
	run(t, node, "sim_enroll_invalid", false, init...)
	run(t, node, token, true, init...)
	cfg := env(t, node)
	if cfg["SIMULSYS_PANEL_ADDR"] != profile["controlAddress"] || cfg["SIMULSYS_TLS_SERVER_NAME"] != "10.11.12.13" || cfg["SIMULSYS_ENROLLMENT_TOKEN"] != token || cfg["POSTGRES_PASSWORD"] != "" || cfg["SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD"] != "" {
		t.Fatal("node needs only its token and the Panel connection profile")
	}
	files, err := os.ReadDir(tlsDir(t, node))
	if err != nil || len(files) != 1 || read(t, tlsDir(t, node), "ca.crt") != originalCA {
		t.Fatal("node must receive only the CA, not Panel keys or a pinned leaf")
	}
	run(t, dir, "", true, "renew")
	run(t, dir, "", true, "export")
	run(t, node, "", true, init...)
	run(t, node, "", true, "check")
	run(t, node, "", false, "renew")
	next := "sim_enroll_" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{26}, 32))
	run(t, node, next, true, "token")
	if now := env(t, node); now["COMPOSE_PROJECT_NAME"] != cfg["COMPOSE_PROJECT_NAME"] || now["SIMULSYS_ENROLLMENT_TOKEN"] != next {
		t.Fatal("token recovery must preserve the node's deployment identity")
	}
	foreign := panel(t)
	otherCA := read(t, tlsDir(t, foreign), "ca.crt")
	for key, bad := range map[string]string{
		"version": "v0.1.0-alpha.3", "controlAddress": "10.11.12.14:2078", "dataURL": "http://10.11.12.13:2081", "caPEM": otherCA, "nodeCredential": token,
	} {
		badProfile := filepath.Join(t.TempDir(), "untrusted.json")
		invalid := maps.Clone(profile)
		invalid[key] = bad
		body, err := json.Marshal(invalid)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(badProfile, body, 0600); err != nil {
			t.Fatal(err)
		}
		run(t, t.TempDir(), token, false, "init", "--role", "node", "--version", version, "--profile", badProfile)
	}
	path := filepath.Join(tlsDir(t, node), "ca.crt")
	if err := os.Chmod(path, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(otherCA), 0600); err != nil {
		t.Fatal(err)
	}
	run(t, node, "", false, "check")
}
