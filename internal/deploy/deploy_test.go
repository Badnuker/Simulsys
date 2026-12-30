package deploy_test

import (
	"bytes"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"simulsys/internal/deploy"
)

const version = "v0.1.0-alpha.2"

func run(t *testing.T, dir, input string, success bool, args ...string) string {
	t.Helper()
	var out bytes.Buffer
	err := deploy.Run(append(args, "--dir", dir), strings.NewReader(input), &out)
	if (err == nil) != success {
		t.Fatalf("%s: unexpected result: %v", args[0], err)
	}
	if err != nil {
		out.WriteString(err.Error())
	}
	if secret := strings.TrimSpace(input); secret != "" && strings.Contains(out.String(), secret) {
		t.Fatal("command leaked stdin")
	}
	return out.String()
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func env(t *testing.T, dir string) map[string]string {
	t.Helper()
	values := map[string]string{}
	for line := range strings.SplitSeq(read(t, dir, "deployment.env"), "\n") {
		if key, value, ok := strings.Cut(line, "="); ok {
			values[key] = strings.Trim(value, "'")
		}
	}
	return values
}

func TestPrivateInputAndReplacement(t *testing.T) {
	dir := t.TempDir()
	init := []string{"init", "--role", "standalone", "--version", version, "--password-stdin"}
	for _, bad := range []string{"short", "my password\nINJECTED=true", "password'escaped"} {
		run(t, dir, bad, false, init...)
	}
	password := "operator $PASSWORD #2!"
	run(t, dir, password+"\r\n", true, init...)
	saved := read(t, dir, "deployment.env")
	if !strings.Contains(saved, "SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD='"+password+"'\n") {
		t.Fatal("operator password not preserved literally for Compose")
	}
	run(t, dir, "another password", false, init...)
	run(t, dir, "sim_enroll_not-valid", false, "token")
	if read(t, dir, "deployment.env") != saved {
		t.Fatal("failed command changed deployment")
	}
	original := env(t, dir)
	replacement := "sim_enroll_" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{12}, 32))
	run(t, dir, replacement+"\n", true, "token")
	current := env(t, dir)
	if current["SIMULSYS_ENROLLMENT_TOKEN"] != replacement || current["SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN"] != original["SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN"] || read(t, dir, "deployment.env.bak") != saved {
		t.Fatal("token replacement changed initial Panel bootstrap or lost backup")
	}
}

func TestInterruptedDeployment(t *testing.T) {
	dir := t.TempDir()
	init := []string{"init", "--role", "standalone", "--version", version}
	run(t, dir, "", false, append(init, "--id", "simulsys-previous")...)
	run(t, dir, "", true, init...)
	saved := read(t, dir, "deployment.env")
	if err := os.Mkdir(filepath.Join(dir, "deployment.env.bak"), 0700); err != nil {
		t.Fatal(err)
	}
	token := "sim_enroll_" + base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{19}, 32))
	run(t, dir, token, false, "token")
	if read(t, dir, "deployment.env") != saved {
		t.Fatal("failed backup partially activated replacement token")
	}
	if err := os.WriteFile(filepath.Join(dir, "deployment.env"), []byte(saved[:len(saved)/2]), 0600); err != nil {
		t.Fatal(err)
	}
	run(t, dir, "", false, init...)
	run(t, dir, "", false, "check")
}

func TestStandaloneRestart(t *testing.T) {
	dir := t.TempDir()
	init := []string{"init", "--role", "standalone", "--version", version}
	out := run(t, dir, "", true, init...)
	saved := read(t, dir, "deployment.env")
	cfg := env(t, dir)
	id := strings.TrimSpace(read(t, dir, "deployment.id"))
	if id == "" || cfg["COMPOSE_PROJECT_NAME"] != id || cfg["SIMULSYS_REMOTE"] != "false" || !strings.Contains(out, "deployment.env") {
		t.Fatal("missing stable private deployment identity or password location")
	}
	seen := map[string]bool{}
	for _, key := range []string{"POSTGRES_PASSWORD", "SIMULSYS_BOOTSTRAP_ADMIN_PASSWORD", "SIMULSYS_DATA_TOKEN_SECRET", "SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN"} {
		value := cfg[key]
		raw := strings.TrimPrefix(value, "sim_enroll_")
		decoded, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil || len(decoded) < 32 || seen[raw] || strings.Contains(out, raw) {
			t.Fatalf("%s: invalid, reused or exposed secret", key)
		}
		seen[raw] = true
	}
	if tok := cfg["SIMULSYS_ENROLLMENT_TOKEN"]; !strings.HasPrefix(tok, "sim_enroll_") || tok != cfg["SIMULSYS_BOOTSTRAP_ENROLLMENT_TOKEN"] {
		t.Fatal("local node cannot enroll with initial token")
	}
	if info, err := os.Stat(filepath.Join(dir, "deployment.env")); err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal("configuration not private")
	}
	run(t, dir, "", true, init...)
	run(t, dir, "", true, "check", "--id", id)
	run(t, dir, "", false, "init", "--role", "panel", "--version", version)
	run(t, dir, "", false, "check", "--id", "another")
	if read(t, dir, "deployment.env") != saved {
		t.Fatal("restart changed configuration")
	}
	if err := os.Remove(filepath.Join(dir, "deployment.env")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(run(t, dir, "", false, init...), "restore") {
		t.Fatal("missing configuration did not prompt recovery")
	}
}
