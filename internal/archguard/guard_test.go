package archguard_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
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
