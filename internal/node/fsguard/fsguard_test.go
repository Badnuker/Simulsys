package fsguard_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"simulsys/internal/node/fsguard"
)

func TestValidateRelPath(t *testing.T) {
	got, err := fsguard.ValidateRelPath("a/b/c.txt", false)
	if err != nil || got != "a/b/c.txt" {
		t.Fatalf("valid file relpath: got (%q, %v)", got, err)
	}
	gotDir, err := fsguard.ValidateRelPath("dir/sub/", true)
	if err != nil || gotDir != "dir/sub" {
		t.Fatalf("valid dir relpath: got (%q, %v)", gotDir, err)
	}

	for _, bad := range []string{"", "a\x00b", `a\b`, "/etc/passwd", "C:foo", "a/../b", "./a", "a//b", "dir/"} {
		if _, err := fsguard.ValidateRelPath(bad, false); err == nil {
			t.Fatalf("expected invalid relpath %q to be rejected", bad)
		}
	}
}

func TestResolveConfinedPath_HardRejectsRawDotDotAndEscape(t *testing.T) {
	root := t.TempDir()
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(sub, "ok.txt")
	if err := os.WriteFile(file, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Normal relative and absolute paths inside root succeed.
	if p, err := fsguard.ResolveConfinedPath(root, "sub/ok.txt"); err != nil || p != file {
		t.Fatalf("ResolveConfinedPath relative: got (%q, %v)", p, err)
	}
	if p, err := fsguard.ResolveConfinedPath(root, file); err != nil || p != file {
		t.Fatalf("ResolveConfinedPath abs: got (%q, %v)", p, err)
	}

	// Even an in-bounds raw ".." segment (sub/../sub/ok.txt) is hard-rejected before Clean can fold it!
	if _, err := fsguard.ResolveConfinedPath(root, "sub/../sub/ok.txt"); !errors.Is(err, fsguard.ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for raw '..', got %v", err)
	}
	if _, err := fsguard.ResolveConfinedPath(root, filepath.Join(t.TempDir(), "outside.txt")); !errors.Is(err, fsguard.ErrPathViolation) {
		t.Fatalf("expected ErrPathViolation for outside path, got %v", err)
	}
}

func TestPathGuard_WriteConfinedFile_AndBoundedVerifiedRead(t *testing.T) {
	workDir := t.TempDir()
	datasetDir := t.TempDir()
	dsFile := filepath.Join(datasetDir, "1.in")
	if err := os.WriteFile(dsFile, []byte("12345"), 0o644); err != nil {
		t.Fatal(err)
	}

	g, err := fsguard.NewPathGuard(workDir, datasetDir, nil)
	if err != nil {
		t.Fatalf("NewPathGuard: %v", err)
	}
	if err := g.WriteConfinedFile("nested/out.bin", []byte("payload")); err != nil {
		t.Fatalf("WriteConfinedFile: %v", err)
	}

	resolvedWork, err := g.ResolveExportSource("nested/out.bin", false)
	if err != nil {
		t.Fatalf("ResolveExportSource file: %v", err)
	}
	data, err := fsguard.ReadBoundedRegularFile(resolvedWork, 16)
	if err != nil || string(data) != "payload" {
		t.Fatalf("ReadBoundedRegularFile: got (%q, %v)", string(data), err)
	}
	if _, err := fsguard.ReadBoundedRegularFile(resolvedWork, 3); !errors.Is(err, fsguard.ErrFileSizeLimit) {
		t.Fatalf("expected ErrFileSizeLimit, got %v", err)
	}

	// Read-only dataset file is permitted via ResolveReadFile, rejected via ResolveExportSource / ResolveWriteFile.
	if p, err := g.ResolveReadFile(dsFile); err != nil || p != dsFile {
		t.Fatalf("ResolveReadFile dataset: got (%q, %v)", p, err)
	}
	if _, err := g.ResolveExportSource(dsFile, false); !errors.Is(err, fsguard.ErrPathViolation) {
		t.Fatalf("expected dataset path rejected by ResolveExportSource, got %v", err)
	}
	if _, _, err := g.ResolveWriteFile(dsFile); !errors.Is(err, fsguard.ErrPathViolation) {
		t.Fatalf("expected dataset path rejected by ResolveWriteFile, got %v", err)
	}
}
