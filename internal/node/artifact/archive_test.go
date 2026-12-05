package artifact_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"

	"simulsys/internal/node/artifact"
)

func buildMaliciousTarZst(t *testing.T, entries []tar.Header, bodies map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw, err := zstd.NewWriter(&buf, zstd.WithEncoderConcurrency(1))
	if err != nil {
		t.Fatalf("zstd.NewWriter: %v", err)
	}
	tw := tar.NewWriter(zw)
	for i := range entries {
		hdr := entries[i]
		body := bodies[hdr.Name]
		if hdr.Typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if hdr.Typeflag == tar.TypeReg && hdr.Size == 0 {
			hdr.Size = int64(len(body))
		}
		if hdr.Mode == 0 {
			hdr.Mode = 0o644
		}
		if err := tw.WriteHeader(&hdr); err != nil {
			t.Fatalf("WriteHeader %s: %v", hdr.Name, err)
		}
		if hdr.Typeflag == tar.TypeReg && len(body) > 0 {
			if _, err := tw.Write(body); err != nil {
				t.Fatalf("Write %s: %v", hdr.Name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zstd Close: %v", err)
	}
	return buf.Bytes()
}

func TestPackDirArchive_DeterministicLexicographicAndZeroedMetadata(t *testing.T) {
	ctx := context.Background()

	// Create two directories with the same files written in opposite order and with different mtimes.
	dirA := t.TempDir()
	dirB := t.TempDir()

	writeFile := func(base, rel, content string, mod time.Time) {
		t.Helper()
		full := filepath.Join(base, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir: %v", err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write: %v", err)
		}
		if err := os.Chtimes(full, mod, mod); err != nil {
			t.Fatalf("chtimes: %v", err)
		}
	}

	t1 := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	t2 := time.Date(2026, 7, 8, 9, 10, 11, 0, time.UTC)

	writeFile(dirA, "z/last.txt", "last-bytes", t1)
	writeFile(dirA, "a/first.txt", "first-bytes", t1)
	writeFile(dirA, "a/nested/mid.bin", "mid-bytes", t1)
	if err := os.MkdirAll(filepath.Join(dirA, "empty_sub"), 0o755); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(dirB, "empty_sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	writeFile(dirB, "a/nested/mid.bin", "mid-bytes", t2)
	writeFile(dirB, "a/first.txt", "first-bytes", t2)
	writeFile(dirB, "z/last.txt", "last-bytes", t2)

	var bufA, bufB bytes.Buffer
	resA, err := artifact.PackDirArchive(ctx, dirA, &bufA, 10*1024*1024)
	if err != nil {
		t.Fatalf("PackDirArchive dirA: %v", err)
	}
	resB, err := artifact.PackDirArchive(ctx, dirB, &bufB, 10*1024*1024)
	if err != nil {
		t.Fatalf("PackDirArchive dirB: %v", err)
	}

	if !bytes.Equal(bufA.Bytes(), bufB.Bytes()) {
		t.Fatalf("expected byte-identical deterministic tar.zst output (lenA=%d, lenB=%d)", bufA.Len(), bufB.Len())
	}
	sum := sha256.Sum256(bufA.Bytes())
	wantSHA := hex.EncodeToString(sum[:])
	if resA.SHA256 != wantSHA || resB.SHA256 != wantSHA {
		t.Fatalf("sha256 mismatch: resA=%s resB=%s want=%s", resA.SHA256, resB.SHA256, wantSHA)
	}
	if resA.SizeBytes != int64(bufA.Len()) || resB.SizeBytes != int64(bufB.Len()) {
		t.Fatalf("size mismatch: resA=%d resB=%d len=%d", resA.SizeBytes, resB.SizeBytes, bufA.Len())
	}

	// Verify entries inside tar are lexicographically ordered with zeroed volatile metadata.
	zr, err := zstd.NewReader(bytes.NewReader(bufA.Bytes()))
	if err != nil {
		t.Fatalf("zstd.NewReader: %v", err)
	}
	defer zr.Close()
	tr := tar.NewReader(zr)
	var names []string
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		names = append(names, hdr.Name)
		if hdr.Uid != 0 || hdr.Gid != 0 || hdr.Uname != "" || hdr.Gname != "" {
			t.Fatalf("expected zeroed owner metadata for %s, got uid=%d gid=%d uname=%q gname=%q", hdr.Name, hdr.Uid, hdr.Gid, hdr.Uname, hdr.Gname)
		}
		if hdr.ModTime.Unix() != 0 {
			t.Fatalf("expected zeroed mtime (unix 0) for %s, got %v", hdr.Name, hdr.ModTime)
		}
	}
	wantOrder := []string{"a", "a/first.txt", "a/nested", "a/nested/mid.bin", "empty_sub", "z", "z/last.txt"}
	if len(names) != len(wantOrder) {
		t.Fatalf("entries = %v, want %v", names, wantOrder)
	}
	for i := range wantOrder {
		if names[i] != wantOrder[i] {
			t.Fatalf("entry[%d] = %q, want %q (all=%v)", i, names[i], wantOrder[i], names)
		}
	}

	// Round-trip unpack into fresh dir and verify all files and empty_sub exist with exact contents.
	outDir := t.TempDir()
	unpacked, err := artifact.UnpackDirArchive(ctx, bytes.NewReader(bufA.Bytes()), outDir, artifact.DefaultUnpackLimits())
	if err != nil {
		t.Fatalf("UnpackDirArchive: %v", err)
	}
	if unpacked.FileCount != 3 {
		t.Fatalf("unpacked FileCount = %d, want 3", unpacked.FileCount)
	}
	for rel, want := range map[string]string{
		"a/first.txt":      "first-bytes",
		"a/nested/mid.bin": "mid-bytes",
		"z/last.txt":       "last-bytes",
	} {
		got, err := os.ReadFile(filepath.Join(outDir, filepath.FromSlash(rel)))
		if err != nil {
			t.Fatalf("read unpacked %s: %v", rel, err)
		}
		if string(got) != want {
			t.Fatalf("unpacked %s = %q, want %q", rel, string(got), want)
		}
	}
	if fi, err := os.Stat(filepath.Join(outDir, "empty_sub")); err != nil || !fi.IsDir() {
		t.Fatalf("expected empty_sub dir preserved, err=%v", err)
	}
}

func TestPackDirArchive_RejectsSymlinksAndEnforcesMaxBytes(t *testing.T) {
	ctx := context.Background()

	// 1. Hard-reject symlinks during packing.
	symDir := t.TempDir()
	targetFile := filepath.Join(symDir, "real.txt")
	if err := os.WriteFile(targetFile, []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(targetFile, filepath.Join(symDir, "link.txt")); err != nil {
		t.Logf("skipping symlink pack assertion on host without symlink privileges: %v", err)
	} else {
		var buf bytes.Buffer
		_, err := artifact.PackDirArchive(ctx, symDir, &buf, 1024*1024)
		if !errors.Is(err, artifact.ErrUnsupportedFileType) {
			t.Fatalf("expected ErrUnsupportedFileType when packing symlink, got %v", err)
		}
	}

	// 2. Enforce compressed archive maxBytes cap.
	bigDir := t.TempDir()
	// Incompressible pseudo-random bytes so compressed archive exceeds 128 bytes.
	raw := make([]byte, 4096)
	for i := range raw {
		raw[i] = byte((i*73 + 19) ^ (i >> 3))
	}
	if err := os.WriteFile(filepath.Join(bigDir, "blob.bin"), raw, 0o644); err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	_, err := artifact.PackDirArchive(ctx, bigDir, &buf, 128)
	if !errors.Is(err, artifact.ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded when packed archive exceeds maxBytes, got %v", err)
	}
}

func TestUnpackDirArchive_RejectsMaliciousEntriesAndBombs(t *testing.T) {
	ctx := context.Background()

	cases := []struct {
		name    string
		entries []tar.Header
		bodies  map[string][]byte
		limits  artifact.UnpackLimits
		wantErr error
	}{
		{
			name:    "path_traversal_dotdot",
			entries: []tar.Header{{Name: "../escape.txt", Typeflag: tar.TypeReg}},
			bodies:  map[string][]byte{"../escape.txt": []byte("pwn")},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name:    "nested_traversal",
			entries: []tar.Header{{Name: "a/../../escape.txt", Typeflag: tar.TypeReg}},
			bodies:  map[string][]byte{"a/../../escape.txt": []byte("pwn")},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name:    "absolute_path",
			entries: []tar.Header{{Name: "/etc/passwd", Typeflag: tar.TypeReg}},
			bodies:  map[string][]byte{"/etc/passwd": []byte("root")},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name:    "windows_backslash",
			entries: []tar.Header{{Name: `a\b.txt`, Typeflag: tar.TypeReg}},
			bodies:  map[string][]byte{`a\b.txt`: []byte("win")},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name:    "symlink_entry",
			entries: []tar.Header{{Name: "evil_link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name:    "hardlink_entry",
			entries: []tar.Header{{Name: "evil_hard", Typeflag: tar.TypeLink, Linkname: "other.txt"}},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name:    "char_device_entry",
			entries: []tar.Header{{Name: "dev_null", Typeflag: tar.TypeChar, Devmajor: 1, Devminor: 3}},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name:    "fifo_entry",
			entries: []tar.Header{{Name: "pipe0", Typeflag: tar.TypeFifo}},
			limits:  artifact.DefaultUnpackLimits(),
			wantErr: artifact.ErrInvalidArchive,
		},
		{
			name: "file_count_limit_exceeded",
			entries: []tar.Header{
				{Name: "f1.txt", Typeflag: tar.TypeReg},
				{Name: "f2.txt", Typeflag: tar.TypeReg},
				{Name: "f3.txt", Typeflag: tar.TypeReg},
			},
			bodies: map[string][]byte{
				"f1.txt": []byte("1"),
				"f2.txt": []byte("2"),
				"f3.txt": []byte("3"),
			},
			limits:  artifact.UnpackLimits{MaxFiles: 2, MaxTotalBytes: 1024},
			wantErr: artifact.ErrQuotaExceeded,
		},
		{
			name: "total_bytes_limit_exceeded",
			entries: []tar.Header{
				{Name: "f1.bin", Typeflag: tar.TypeReg},
				{Name: "f2.bin", Typeflag: tar.TypeReg},
			},
			bodies: map[string][]byte{
				"f1.bin": bytes.Repeat([]byte("A"), 80),
				"f2.bin": bytes.Repeat([]byte("B"), 80),
			},
			limits:  artifact.UnpackLimits{MaxFiles: 10, MaxTotalBytes: 100},
			wantErr: artifact.ErrQuotaExceeded,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := buildMaliciousTarZst(t, tc.entries, tc.bodies)
			dest := t.TempDir()
			_, err := artifact.UnpackDirArchive(ctx, bytes.NewReader(raw), dest, tc.limits)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("UnpackDirArchive(%s) err = %v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}
}
