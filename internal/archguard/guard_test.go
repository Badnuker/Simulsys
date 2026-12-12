package archguard_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
)

func repoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("unable to resolve test file path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", ".."))
}

// TestADR0002_PanelNeverImportsPlugins enforces ADR-0002: Panel control-plane packages
// must never import internal/plugins, external plugins, or the plugin SDK directly or transitively.
func TestADR0002_PanelNeverImportsPlugins(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-buildvcs=false", "-f", `{{.ImportPath}}|{{join .Deps " "}}`, "./internal/panel/...", "./cmd/simulsys-panel/...")
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list failed: %v\n%s", err, stderr.String())
	}

	forbiddenPrefixes := []string{
		"simulsys/internal/plugins",
		"simulsys/plugins",
		"simulsys/sdk/go",
	}
	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 {
			continue
		}
		pkg, deps := parts[0], strings.Fields(parts[1])
		for _, dep := range deps {
			for _, prefix := range forbiddenPrefixes {
				if dep == prefix || strings.HasPrefix(dep, prefix+"/") {
					t.Errorf("ADR-0002 violation: Panel package %s transitively imports forbidden plugin/SDK package %s", pkg, dep)
				}
			}
		}
	}
}

// TestHTTPHandlers_UseSharedJSONDecoder enforces that Panel HTTP handlers decode request
// JSON bodies through httpapi.DecodeJSONBody (or decodeJSONBody) instead of raw json.NewDecoder.
func TestHTTPHandlers_UseSharedJSONDecoder(t *testing.T) {
	root := repoRoot(t)
	dirs := []string{
		filepath.Join(root, "internal", "panel", "httpapi"),
		filepath.Join(root, "internal", "panel", "dataplane"),
	}
	fset := token.NewFileSet()

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir %s: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			// DecodeJSONBody itself lives in internal/panel/httpapi/errors.go.
			if filepath.Base(dir) == "httpapi" && name == "errors.go" {
				continue
			}
			fullPath := filepath.Join(dir, name)
			f, err := parser.ParseFile(fset, fullPath, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", fullPath, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "NewDecoder" {
					return true
				}
				ident, ok := sel.X.(*ast.Ident)
				if !ok || ident.Name != "json" {
					return true
				}
				pos := fset.Position(call.Pos())
				rel, _ := filepath.Rel(root, pos.Filename)
				t.Errorf("%s:%d uses raw json.NewDecoder; use httpapi.DecodeJSONBody instead", filepath.ToSlash(rel), pos.Line)
				return true
			})
		}
	}
}

// TestDocs_ConfigEnvVarsDocumented enforces CONTRIBUTING.md §4 mechanically: every
// environment variable read via os.Getenv in Panel or Judge Node config packages must
// be documented verbatim in docs/deployment.md.
func TestDocs_ConfigEnvVarsDocumented(t *testing.T) {
	root := repoRoot(t)
	docPath := filepath.Join(root, "docs", "deployment.md")
	docBytes, err := os.ReadFile(docPath)
	if err != nil {
		t.Fatalf("read %s: %v", docPath, err)
	}
	docText := string(docBytes)

	dirs := []string{
		filepath.Join(root, "internal", "panel", "config"),
		filepath.Join(root, "internal", "node", "config"),
	}
	fset := token.NewFileSet()
	found := make(map[string]string)

	for _, dir := range dirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir %s: %v", dir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			f, err := parser.ParseFile(fset, fullPath, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", fullPath, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 1 {
					return true
				}
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Getenv" {
					return true
				}
				ident, ok := sel.X.(*ast.Ident)
				if !ok || ident.Name != "os" {
					return true
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				envName, err := strconv.Unquote(lit.Value)
				if err != nil || strings.TrimSpace(envName) == "" {
					return true
				}
				pos := fset.Position(call.Pos())
				rel, _ := filepath.Rel(root, pos.Filename)
				found[envName] = filepath.ToSlash(rel)
				return true
			})
		}
	}

	if len(found) == 0 {
		t.Fatal("expected to discover at least one config env var via os.Getenv")
	}
	keys := make([]string, 0, len(found))
	for k := range found {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, envName := range keys {
		if !strings.Contains(docText, envName) {
			t.Errorf("config env var %s (declared in %s) is missing from docs/deployment.md", envName, found[envName])
		}
	}
}

// TestBlobStore_SingleOwnerOfCASStore enforces that store.NewBlobStore is only instantiated
// inside internal/panel/blobstore so CAS invariants and two-phase GC exclusion cannot be bypassed.
func TestBlobStore_SingleOwnerOfCASStore(t *testing.T) {
	root := repoRoot(t)
	panelRoot := filepath.Join(root, "internal", "panel")
	fset := token.NewFileSet()

	err := filepath.WalkDir(panelRoot, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if strings.HasPrefix(relSlash, "internal/panel/blobstore/") || strings.HasPrefix(relSlash, "internal/panel/store/") {
			return nil
		}
		f, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatalf("parse %s: %v", relSlash, err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || sel.Sel.Name != "NewBlobStore" {
				return true
			}
			ident, ok := sel.X.(*ast.Ident)
			if !ok || ident.Name != "store" {
				return true
			}
			pos := fset.Position(call.Pos())
			t.Errorf("%s:%d calls store.NewBlobStore outside internal/panel/blobstore; route CAS operations through *blobstore.Service", relSlash, pos.Line)
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", panelRoot, err)
	}
}

// TestPublicSDKAndPlugins_NeverImportInternal ensures that public Go SDK packages and
// out-of-process Problem Plugins never import simulsys/internal/... so third-party authors
// can build plugins solely against public SDK contracts.
func TestPublicSDKAndPlugins_NeverImportInternal(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-buildvcs=false", "-f", `{{.ImportPath}}|{{join .Deps " "}}`, "./sdk/go/...", "./plugins/...")
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list failed: %v\n%s", err, stderr.String())
	}

	for _, line := range strings.Split(strings.TrimSpace(stdout.String()), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.SplitN(line, "|", 2)
		if len(parts) != 2 {
			continue
		}
		pkg, deps := parts[0], strings.Fields(parts[1])
		for _, dep := range deps {
			if dep == "simulsys/internal" || strings.HasPrefix(dep, "simulsys/internal/") {
				t.Errorf("public SDK/plugin package %s transitively imports private package %s", pkg, dep)
			}
		}
	}
}

// TestClockOwningPackages_AvoidRawTimers enforces that packages accepting an injected clock.Clock
// do not silently fall back to raw stdlib timers/sleeps (which break deterministic FakeClock tests).
// Genuine OS process/handshake wall-clock waits must be explicitly allowlisted by file and function.
func TestClockOwningPackages_AvoidRawTimers(t *testing.T) {
	root := repoRoot(t)
	dirs := []string{
		"internal/panel/scheduler",
		"internal/panel/controlplane",
		"internal/node/artifact",
		"internal/node/pluginhost",
		"internal/node/agent",
		"internal/node/runner",
	}
	forbidden := map[string]bool{
		"After":     true,
		"NewTimer":  true,
		"NewTicker": true,
		"Sleep":     true,
	}
	allowlist := map[string]map[string]bool{
		"internal/node/pluginhost/launcher.go": {
			"Launch": true, // OS cmd.Wait() settlement after local transport drop
		},
		"internal/node/pluginhost/supervisor.go": {
			"spawnAndVerify":      true, // real OS startup handshake polling bounded by startup_timeout_ms
			"gracefulStopProcess": true, // real OS SIGTERM grace window before forceKill
		},
	}

	fset := token.NewFileSet()
	for _, relDir := range dirs {
		dir := filepath.Join(root, filepath.FromSlash(relDir))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir %s: %v", relDir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			relSlash := filepath.ToSlash(filepath.Join(relDir, name))
			f, err := parser.ParseFile(fset, fullPath, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", relSlash, err)
			}
			for _, decl := range f.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil {
					continue
				}
				if allowlist[relSlash][fn.Name.Name] {
					continue
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					sel, ok := call.Fun.(*ast.SelectorExpr)
					if !ok || !forbidden[sel.Sel.Name] {
						return true
					}
					ident, ok := sel.X.(*ast.Ident)
					if !ok || ident.Name != "time" {
						return true
					}
					pos := fset.Position(call.Pos())
					t.Errorf("%s:%d (%s) calls raw time.%s; use injected clock.Clock instead", relSlash, pos.Line, fn.Name.Name, sel.Sel.Name)
					return true
				})
			}
		}
	}
}

// TestPanelRBACAndHandlers_NoRawRoleLiterals mechanically enforces CODING_STANDARDS.md §3 for
// role comparisons: branching on raw role string literals is forbidden in control-plane RBAC,
// service, and HTTP handler packages; use shared store.AssessmentRole* / rbac.Role* constants.
func TestPanelRBACAndHandlers_NoRawRoleLiterals(t *testing.T) {
	root := repoRoot(t)
	dirs := []string{
		"internal/panel/rbac",
		"internal/panel/service",
		"internal/panel/httpapi",
	}
	forbiddenRoles := map[string]bool{
		"admin":      true,
		"instructor": true,
		"student":    true,
		"manager":    true,
		"grader":     true,
		"owner":      true,
	}

	checkExpr := func(fset *token.FileSet, relSlash string, expr ast.Expr) {
		lit, ok := expr.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return
		}
		val, err := strconv.Unquote(lit.Value)
		if err != nil || !forbiddenRoles[val] {
			return
		}
		pos := fset.Position(lit.Pos())
		t.Errorf("%s:%d compares raw role literal %q; use shared rbac.Role*/rbac.SubmissionRole*/store.AssessmentRole* constants", relSlash, pos.Line, val)
	}

	fset := token.NewFileSet()
	for _, relDir := range dirs {
		dir := filepath.Join(root, filepath.FromSlash(relDir))
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("read dir %s: %v", relDir, err)
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			fullPath := filepath.Join(dir, name)
			relSlash := filepath.ToSlash(filepath.Join(relDir, name))
			f, err := parser.ParseFile(fset, fullPath, nil, 0)
			if err != nil {
				t.Fatalf("parse %s: %v", relSlash, err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch node := n.(type) {
				case *ast.CaseClause:
					for _, expr := range node.List {
						checkExpr(fset, relSlash, expr)
					}
				case *ast.BinaryExpr:
					if node.Op == token.EQL || node.Op == token.NEQ {
						checkExpr(fset, relSlash, node.X)
						checkExpr(fset, relSlash, node.Y)
					}
				}
				return true
			})
		}
	}
}

// TestGRPCMaxMessageCeiling_ConsistentAcrossGoAndPython guards against silent drift in the
// canonical 64 MiB local gRPC message-size ceiling across Broker, Go SDK, and Python SDK.
func TestGRPCMaxMessageCeiling_ConsistentAcrossGoAndPython(t *testing.T) {
	const expectedMB = int64(64)
	const expectedBytes = expectedMB * 1024 * 1024

	root := repoRoot(t)

	brokerBytes := mustFindGoIntConst(t, filepath.Join(root, "internal", "node", "broker", "sidecar.go"), "defaultMaxGRPCMessageBytes")
	if brokerBytes != expectedBytes {
		t.Errorf("internal/node/broker/sidecar.go defaultMaxGRPCMessageBytes = %d, want %d (64 MiB)", brokerBytes, expectedBytes)
	}

	goSDKMB := mustFindGoIntConst(t, filepath.Join(root, "sdk", "go", "pluginsdk", "server.go"), "DefaultGRPCMaxMsgMB")
	if goSDKMB != expectedMB {
		t.Errorf("sdk/go/pluginsdk/server.go DefaultGRPCMaxMsgMB = %d, want %d", goSDKMB, expectedMB)
	}

	pyPattern := regexp.MustCompile(`(?m)^DEFAULT_GRPC_MAX_MSG_MB\s*=\s*(\d+)\b`)
	for _, relPy := range []string{
		"sdk/python/src/simulsys_sdk/server.py",
		"sdk/python/src/simulsys_sdk/host_client.py",
	} {
		data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(relPy)))
		if err != nil {
			t.Fatalf("read %s: %v", relPy, err)
		}
		m := pyPattern.FindSubmatch(data)
		if len(m) != 2 {
			t.Fatalf("%s missing top-level DEFAULT_GRPC_MAX_MSG_MB integer constant", relPy)
		}
		got, err := strconv.ParseInt(string(m[1]), 10, 64)
		if err != nil {
			t.Fatalf("parse %s DEFAULT_GRPC_MAX_MSG_MB=%q: %v", relPy, string(m[1]), err)
		}
		if got != expectedMB {
			t.Errorf("%s DEFAULT_GRPC_MAX_MSG_MB = %d, want %d", relPy, got, expectedMB)
		}
	}
}

func mustFindGoIntConst(t *testing.T, path, constName string) int64 {
	t.Helper()
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, decl := range f.Decls {
		gd, ok := decl.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, spec := range gd.Specs {
			vs, ok := spec.(*ast.ValueSpec)
			if !ok {
				continue
			}
			for i, name := range vs.Names {
				if name.Name != constName {
					continue
				}
				if i >= len(vs.Values) {
					t.Fatalf("%s const %s has no explicit value", path, constName)
				}
				val, ok := evalSimpleIntExpr(vs.Values[i])
				if !ok {
					t.Fatalf("%s const %s is not a simple integer expression", path, constName)
				}
				return val
			}
		}
	}
	t.Fatalf("%s missing const %s", path, constName)
	return 0
}

func evalSimpleIntExpr(expr ast.Expr) (int64, bool) {
	switch e := expr.(type) {
	case *ast.BasicLit:
		if e.Kind != token.INT {
			return 0, false
		}
		v, err := strconv.ParseInt(e.Value, 0, 64)
		return v, err == nil
	case *ast.ParenExpr:
		return evalSimpleIntExpr(e.X)
	case *ast.BinaryExpr:
		l, lok := evalSimpleIntExpr(e.X)
		r, rok := evalSimpleIntExpr(e.Y)
		if !lok || !rok {
			return 0, false
		}
		switch e.Op {
		case token.MUL:
			return l * r, true
		case token.SHL:
			return l << r, true
		case token.ADD:
			return l + r, true
		default:
			return 0, false
		}
	default:
		return 0, false
	}
}

// TestDocs_ArchitectureTreeAndLinksCurrent mechanically guards against stale repository layout
// docs and broken relative Markdown links:
//  1. Every immediate subdirectory under cmd/, internal/panel/, internal/node/, plugins/, sdk/,
//     web/, and docker/ must appear in docs/architecture.md.
//  2. Every relative file link in top-level and docs/ Markdown files must resolve on disk.
func TestDocs_ArchitectureTreeAndLinksCurrent(t *testing.T) {
	root := repoRoot(t)

	archPath := filepath.Join(root, "docs", "architecture.md")
	archBytes, err := os.ReadFile(archPath)
	if err != nil {
		t.Fatalf("read %s: %v", archPath, err)
	}
	archText := string(archBytes)

	for _, relParent := range []string{
		"cmd",
		"internal/panel",
		"internal/node",
		"plugins",
		"sdk",
		"web",
		"docker",
	} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(relParent)))
		if err != nil {
			t.Fatalf("read dir %s: %v", relParent, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			needle := entry.Name() + "/"
			if !strings.Contains(archText, needle) {
				t.Errorf("directory %s/%s is missing from docs/architecture.md", relParent, entry.Name())
			}
		}
	}

	var mdFiles []string
	for _, top := range []string{"README.md", "CONTRIBUTING.md", "CODING_STANDARDS.md", "AGENTS.md"} {
		mdFiles = append(mdFiles, filepath.Join(root, top))
	}
	for _, relDir := range []string{"docs", "docs/agents"} {
		entries, err := os.ReadDir(filepath.Join(root, filepath.FromSlash(relDir)))
		if err != nil {
			t.Fatalf("read dir %s: %v", relDir, err)
		}
		for _, entry := range entries {
			if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".md") {
				mdFiles = append(mdFiles, filepath.Join(root, filepath.FromSlash(relDir), entry.Name()))
			}
		}
	}

	linkRe := regexp.MustCompile(`!?\[[^\]]*\]\(([^)\s]+)(?:\s+"[^"]*")?\)`)
	for _, mdPath := range mdFiles {
		raw, err := os.ReadFile(mdPath)
		if err != nil {
			t.Fatalf("read %s: %v", mdPath, err)
		}
		relMD, _ := filepath.Rel(root, mdPath)
		inFence := false
		for lineNo, line := range strings.Split(string(raw), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "```") {
				inFence = !inFence
				continue
			}
			if inFence {
				continue
			}
			for _, m := range linkRe.FindAllStringSubmatch(line, -1) {
				target := m[1]
				if strings.HasPrefix(target, "#") ||
					strings.HasPrefix(target, "http://") ||
					strings.HasPrefix(target, "https://") ||
					strings.HasPrefix(target, "mailto:") {
					continue
				}
				targetPath, _, _ := strings.Cut(target, "#")
				if targetPath == "" {
					continue
				}
				resolved := filepath.Clean(filepath.Join(filepath.Dir(mdPath), filepath.FromSlash(targetPath)))
				if _, err := os.Stat(resolved); err != nil {
					t.Errorf("%s:%d broken relative link %q (resolved %s): %v", filepath.ToSlash(relMD), lineNo+1, target, filepath.ToSlash(resolved), err)
				}
			}
		}
	}
}

// TestDeploy_ComposeSecurityInvariants mechanically guards ADR-0010 security boundaries
// in docker-compose.yml and .github/workflows/ci.yml: never privileged, never host cgroupns,
// never mount docker.sock, and require systempaths=unconfined for non-privileged go-judge on Linux.
func TestDeploy_ComposeSecurityInvariants(t *testing.T) {
	root := repoRoot(t)
	composePath := filepath.Join(root, "docker-compose.yml")
	raw, err := os.ReadFile(composePath)
	if err != nil {
		t.Fatalf("read %s: %v", composePath, err)
	}
	forbidden := []struct {
		pattern *regexp.Regexp
		reason  string
	}{
		{regexp.MustCompile(`(?i)\bprivileged\s*:\s*true\b`), "privileged: true violates ADR-0010 minimal sandbox capabilities"},
		{regexp.MustCompile(`(?i)\bcgroup\s*:\s*host\b`), "cgroup: host violates ADR-0010 private cgroupns requirement"},
		{regexp.MustCompile(`(?i)docker\.sock`), "mounting docker.sock is strictly forbidden by ADR-0010"},
	}
	for lineNo, line := range strings.Split(string(raw), "\n") {
		code, _, _ := strings.Cut(line, "#")
		for _, rule := range forbidden {
			if rule.pattern.MatchString(code) {
				t.Errorf("docker-compose.yml:%d %s (line: %s)", lineNo+1, rule.reason, strings.TrimSpace(line))
			}
		}
	}

	for _, relFile := range []string{"docker-compose.yml", ".github/workflows/ci.yml"} {
		p := filepath.Join(root, filepath.FromSlash(relFile))
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if !strings.Contains(string(b), "systempaths=unconfined") {
			t.Errorf("%s must include systempaths=unconfined so non-privileged go-judge can mount nested proc[ro] on Linux", relFile)
		}
	}
}

// TestDeploy_DockerfilesCopyImportedTopLevelDirs enforces that docker/panel/Dockerfile and
// docker/judge-node/Dockerfile COPY every repo top-level directory imported by their Go binaries.
func TestDeploy_DockerfilesCopyImportedTopLevelDirs(t *testing.T) {
	root := repoRoot(t)
	cases := []struct {
		dockerfile string
		targets    []string
	}{
		{"docker/panel/Dockerfile", []string{"./cmd/simulsys-panel"}},
		{"docker/judge-node/Dockerfile", []string{"./cmd/simulsys-node", "./cmd/simulsys-plugin-oi-coding"}},
	}

	for _, tc := range cases {
		args := append([]string{"list", "-buildvcs=false", "-f", `{{join .Deps "\n"}}`}, tc.targets...)
		cmd := exec.Command("go", args...)
		cmd.Dir = root
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("go list %v failed: %v\n%s", tc.targets, err, stderr.String())
		}

		topDirs := make(map[string]struct{})
		for _, dep := range strings.Fields(stdout.String()) {
			rest, ok := strings.CutPrefix(dep, "simulsys/")
			if !ok || rest == "" {
				continue
			}
			top, _, _ := strings.Cut(rest, "/")
			topDirs[top] = struct{}{}
		}

		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(tc.dockerfile)))
		if err != nil {
			t.Fatalf("read %s: %v", tc.dockerfile, err)
		}
		lines := strings.Split(string(raw), "\n")
		for dir := range topDirs {
			re := regexp.MustCompile(`^COPY\s+` + regexp.QuoteMeta(dir) + `(?:\s|/)`)
			found := false
			for _, line := range lines {
				if re.MatchString(strings.TrimSpace(line)) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s does not COPY imported top-level directory %q (required by %v)", tc.dockerfile, dir, tc.targets)
			}
		}
	}
}

// TestWebSPA_PluginIDHardcodingAllowlist mechanically enforces ADR-0008 / ADR-0002 on the Web SPA:
// non-test source files under web/spa/src/ must not hardcode `plugin.<id>` literals unless
// explicitly allowlisted here with a documented ADR rationale.
func TestWebSPA_PluginIDHardcodingAllowlist(t *testing.T) {
	root := repoRoot(t)
	spaSrc := filepath.Join(root, "web", "spa", "src")

	allowlist := map[string]string{
		"web/spa/src/utils/codingAuthoring.ts": "ADR-0008 Amendments / Clarifications: first-party plugin.oi_coding native LibreOJ 4-tab authoring workbench",
	}

	literalRe := regexp.MustCompile(`['"\x60]plugin\.[a-zA-Z0-9_.-]+['"\x60]`)
	err := filepath.WalkDir(spaSrc, func(path string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() {
			return nil
		}
		name := d.Name()
		if (!strings.HasSuffix(name, ".ts") && !strings.HasSuffix(name, ".tsx")) ||
			strings.HasSuffix(name, ".test.ts") ||
			strings.HasSuffix(name, ".test.tsx") ||
			strings.HasSuffix(name, ".d.ts") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		relSlash := filepath.ToSlash(rel)
		if _, allowed := allowlist[relSlash]; allowed {
			return nil
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		for lineNo, line := range strings.Split(string(raw), "\n") {
			if m := literalRe.FindString(line); m != "" {
				t.Errorf("%s:%d hardcodes plugin ID literal %s outside ADR-0008 allowlist; use generic ui_schema / Plugin UI Slot or record an ADR amendment", relSlash, lineNo+1, m)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", spaSrc, err)
	}
}
