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
// must never import internal/plugins directly or transitively.
func TestADR0002_PanelNeverImportsPlugins(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-f", `{{.ImportPath}}|{{join .Deps " "}}`, "./internal/panel/...", "./cmd/simulsys-panel/...")
	cmd.Dir = root
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("go list failed: %v\n%s", err, stderr.String())
	}

	const forbiddenPrefix = "simulsys/internal/plugins"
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
			if dep == forbiddenPrefix || strings.HasPrefix(dep, forbiddenPrefix+"/") {
				t.Errorf("ADR-0002 violation: Panel package %s transitively imports forbidden plugin package %s", pkg, dep)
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
