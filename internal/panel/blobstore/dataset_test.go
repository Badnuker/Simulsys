package blobstore_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/testkit"
)

func newTestBlobService(t *testing.T, quotas blobstore.Quotas) (*blobstore.Service, *clock.FakeClock, *testkit.TestDB, string) {
	t.Helper()
	tdb := testkit.NewTestDB(t)
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))
	if _, err := migrations.Run(context.Background(), tdb.Pool, fc); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}
	root := t.TempDir()
	t.Cleanup(func() { blobstore.MakeTreeWritable(root) })
	lfs, err := blobstore.NewLocalFS(root)
	if err != nil {
		t.Fatalf("NewLocalFS: %v", err)
	}
	svc := blobstore.NewService(tdb.Pool, lfs, fc, quotas)
	return svc, fc, tdb, root
}

func buildTarBytes(t *testing.T, entries []tarEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range entries {
		hdr := &tar.Header{
			Name:     e.name,
			Typeflag: e.typeflag,
			Mode:     e.mode,
			Size:     int64(len(e.body)),
			Linkname: e.linkname,
		}
		if hdr.Mode == 0 {
			hdr.Mode = 0o644
		}
		if hdr.Typeflag == 0 {
			hdr.Typeflag = tar.TypeReg
		}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatalf("tar WriteHeader %s: %v", e.name, err)
		}
		if hdr.Typeflag == tar.TypeReg && len(e.body) > 0 {
			if _, err := tw.Write(e.body); err != nil {
				t.Fatalf("tar Write %s: %v", e.name, err)
			}
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("tar Close: %v", err)
	}
	return buf.Bytes()
}

type tarEntry struct {
	name     string
	typeflag byte
	mode     int64
	body     []byte
	linkname string
}

func TestDatasetManifest_CanonicalOrder_Dedup_HardlinkZeroCopy_AndRebuild(t *testing.T) {
	svc, fc, _, root := newTestBlobService(t, blobstore.DefaultQuotas())
	ctx := context.Background()

	// Build a tar.gz with unsorted entries and leading "./" on one path.
	rawTar := buildTarBytes(t, []tarEntry{
		{name: "./tests/02.out", body: []byte("42\n"), mode: 0o644},
		{name: "checker.sh", body: []byte("#!/bin/sh\nexit 0\n"), mode: 0o755},
		{name: "tests/01.in", body: []byte("1 2\n"), mode: 0o644},
	})
	var gzBuf bytes.Buffer
	gw := gzip.NewWriter(&gzBuf)
	_, _ = gw.Write(rawTar)
	_ = gw.Close()

	res1, err := svc.CreateDatasetFromTarGz(ctx, bytes.NewReader(gzBuf.Bytes()), blobstore.DatasetOptions{
		OwnerType: store.BlobOwnerDatasetManifest,
	})
	if err != nil {
		t.Fatalf("CreateDatasetFromTarGz #1: %v", err)
	}
	if res1.Manifest.FormatVersion != 1 {
		t.Fatalf("expected format_version=1, got %d", res1.Manifest.FormatVersion)
	}
	if len(res1.Manifest.Entries) != 3 {
		t.Fatalf("expected 3 entries, got %d", len(res1.Manifest.Entries))
	}
	// Entries MUST be canonically sorted by relative path.
	wantPaths := []string{"checker.sh", "tests/01.in", "tests/02.out"}
	for i, wp := range wantPaths {
		if res1.Manifest.Entries[i].Path != wp {
			t.Fatalf("entry[%d].Path = %q, want %q", i, res1.Manifest.Entries[i].Path, wp)
		}
	}
	if res1.Manifest.Entries[0].Mode != "0755" || res1.Manifest.Entries[1].Mode != "0644" {
		t.Fatalf("unexpected canonical modes: %+v", res1.Manifest.Entries)
	}

	// Same content in different input order via CreateDatasetFromFiles MUST yield identical dataset_digest.
	resSame, err := svc.CreateDatasetFromFiles(ctx, []blobstore.DatasetFileInput{
		{Path: "tests/01.in", Mode: 0o644, Reader: bytes.NewReader([]byte("1 2\n"))},
		{Path: "tests/02.out", Mode: 0o644, Reader: bytes.NewReader([]byte("42\n"))},
		{Path: "checker.sh", Mode: 0o755, Reader: bytes.NewReader([]byte("#!/bin/sh\nexit 0\n"))},
	}, blobstore.DatasetOptions{
		OwnerType: store.BlobOwnerDraftDataset,
	})
	if err != nil {
		t.Fatalf("CreateDatasetFromFiles identical: %v", err)
	}
	if resSame.DatasetDigest != res1.DatasetDigest {
		t.Fatalf("expected identical dataset_digest regardless of order, got %s vs %s", resSame.DatasetDigest, res1.DatasetDigest)
	}

	// Verify draft dataset registered 7-day expiring references while published dataset registered permanent references.
	refs, err := svc.Store().ListReferencesByOwner(ctx, store.BlobOwnerDatasetManifest, res1.DatasetDigest)
	if err != nil {
		t.Fatalf("ListReferencesByOwner published: %v", err)
	}
	if len(refs) != 4 { // 1 manifest + 3 files
		t.Fatalf("expected 4 permanent refs for published dataset, got %d", len(refs))
	}
	for _, r := range refs {
		if r.ExpiresAt != nil {
			t.Fatalf("expected permanent dataset_manifest ref to have nil expires_at, got %v", r.ExpiresAt)
		}
	}
	draftRefs, err := svc.Store().ListReferencesByOwner(ctx, store.BlobOwnerDraftDataset, resSame.DatasetDigest)
	if err != nil {
		t.Fatalf("ListReferencesByOwner draft: %v", err)
	}
	if len(draftRefs) != 4 {
		t.Fatalf("expected 4 draft refs, got %d", len(draftRefs))
	}
	wantDraftExpiry := fc.Now().Add(7 * 24 * time.Hour)
	for _, r := range draftRefs {
		if r.ExpiresAt == nil || !r.ExpiresAt.Equal(wantDraftExpiry) {
			t.Fatalf("expected draft ref expires_at=%v, got %v", wantDraftExpiry, r.ExpiresAt)
		}
	}

	// Verify single-node zero-copy hardlink view storage/datasets/<dataset_digest>/ shares inode with storage/blobs/.
	for _, entry := range res1.Manifest.Entries {
		blobPath, err := svc.LocalFS().BlobPath(entry.SHA256)
		if err != nil {
			t.Fatalf("BlobPath: %v", err)
		}
		dsFilePath := filepath.Join(root, "datasets", res1.DatasetDigest, filepath.FromSlash(entry.Path))
		fiBlob, err := os.Stat(blobPath)
		if err != nil {
			t.Fatalf("stat blob %s: %v", blobPath, err)
		}
		fiDS, err := os.Stat(dsFilePath)
		if err != nil {
			t.Fatalf("stat dataset file %s: %v", dsFilePath, err)
		}
		if !os.SameFile(fiBlob, fiDS) {
			t.Fatalf("expected hardlink zero-copy SameFile=true for %s (blob=%s, ds=%s)", entry.Path, blobPath, dsFilePath)
		}
	}

	// Disaster recovery: wipe storage/datasets/ completely and rebuild from PG + storage/blobs/.
	datasetsDir := filepath.Join(root, "datasets")
	if err := blobstore.RemoveTreeWritable(datasetsDir); err != nil {
		t.Fatalf("wipe datasetsDir: %v", err)
	}
	if err := os.MkdirAll(datasetsDir, 0o755); err != nil {
		t.Fatalf("recreate empty datasetsDir: %v", err)
	}

	rebuilt, err := svc.RebuildDatasets(ctx)
	if err != nil {
		t.Fatalf("RebuildDatasets: %v", err)
	}
	if rebuilt != 1 {
		t.Fatalf("expected 1 rebuilt dataset, got %d", rebuilt)
	}
	for _, entry := range res1.Manifest.Entries {
		blobPath, _ := svc.LocalFS().BlobPath(entry.SHA256)
		dsFilePath := filepath.Join(root, "datasets", res1.DatasetDigest, filepath.FromSlash(entry.Path))
		fiBlob, err := os.Stat(blobPath)
		if err != nil {
			t.Fatalf("stat blob after rebuild: %v", err)
		}
		fiDS, err := os.Stat(dsFilePath)
		if err != nil {
			t.Fatalf("stat rebuilt dataset file %s: %v", dsFilePath, err)
		}
		if !os.SameFile(fiBlob, fiDS) {
			t.Fatalf("expected rebuilt dataset file %s to be hardlinked to blob", entry.Path)
		}
	}
}

func TestDatasetManifest_SecurityGuardrails_AndQuotas(t *testing.T) {
	quotas := blobstore.DefaultQuotas()
	if quotas.MaxDatasetFiles != 5000 || quotas.MaxDatasetTotalBytes != 2*1024*1024*1024 ||
		quotas.MaxSubmissionAttachment != 50*1024*1024 || quotas.MaxReportAttachment != 64*1024*1024 {
		t.Fatalf("default quotas mismatch: %+v", quotas)
	}

	// Use tight quotas in test to verify quota enforcement without writing 2GB to disk.
	tightQuotas := blobstore.Quotas{
		MaxDatasetFiles:         3,
		MaxDatasetTotalBytes:    100,
		MaxSubmissionAttachment: 50,
		MaxReportAttachment:     64,
	}
	svc, _, _, _ := newTestBlobService(t, tightQuotas)
	ctx := context.Background()

	cases := []struct {
		name    string
		entries []tarEntry
		wantErr error
	}{
		{
			name:    "path traversal ..",
			entries: []tarEntry{{name: "../escape.txt", body: []byte("x")}},
			wantErr: blobstore.ErrInvalidPath,
		},
		{
			name:    "nested path traversal",
			entries: []tarEntry{{name: "a/../../escape.txt", body: []byte("x")}},
			wantErr: blobstore.ErrInvalidPath,
		},
		{
			name:    "absolute unix path",
			entries: []tarEntry{{name: "/etc/passwd", body: []byte("x")}},
			wantErr: blobstore.ErrInvalidPath,
		},
		{
			name:    "windows drive path",
			entries: []tarEntry{{name: "C:/Windows/win.ini", body: []byte("x")}},
			wantErr: blobstore.ErrInvalidPath,
		},
		{
			name:    "backslash path",
			entries: []tarEntry{{name: `sub\file.txt`, body: []byte("x")}},
			wantErr: blobstore.ErrInvalidPath,
		},
		{
			name:    "symlink entry rejected",
			entries: []tarEntry{{name: "link", typeflag: tar.TypeSymlink, linkname: "/etc/passwd"}},
			wantErr: blobstore.ErrUnsupportedMode,
		},
		{
			name:    "hardlink entry rejected",
			entries: []tarEntry{{name: "a.txt", body: []byte("ok")}, {name: "hlink", typeflag: tar.TypeLink, linkname: "a.txt"}},
			wantErr: blobstore.ErrUnsupportedMode,
		},
		{
			name:    "char device rejected",
			entries: []tarEntry{{name: "devnull", typeflag: tar.TypeChar}},
			wantErr: blobstore.ErrUnsupportedMode,
		},
		{
			name:    "fifo special file rejected",
			entries: []tarEntry{{name: "pipe", typeflag: tar.TypeFifo}},
			wantErr: blobstore.ErrUnsupportedMode,
		},
		{
			name: "duplicate normalized path rejected",
			entries: []tarEntry{
				{name: "a.txt", body: []byte("1")},
				{name: "./a.txt", body: []byte("2")},
			},
			wantErr: blobstore.ErrInvalidArchive,
		},
		{
			name: "file and directory prefix collision rejected",
			entries: []tarEntry{
				{name: "a", body: []byte("1")},
				{name: "a/b.txt", body: []byte("2")},
			},
			wantErr: blobstore.ErrInvalidArchive,
		},
		{
			name: "exceeds file count quota",
			entries: []tarEntry{
				{name: "1.txt", body: []byte("1")},
				{name: "2.txt", body: []byte("2")},
				{name: "3.txt", body: []byte("3")},
				{name: "4.txt", body: []byte("4")},
			},
			wantErr: blobstore.ErrQuotaExceeded,
		},
		{
			name: "exceeds total bytes quota",
			entries: []tarEntry{
				{name: "big1.bin", body: bytes.Repeat([]byte("a"), 60)},
				{name: "big2.bin", body: bytes.Repeat([]byte("b"), 50)},
			},
			wantErr: blobstore.ErrQuotaExceeded,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw := buildTarBytes(t, tc.entries)
			_, err := svc.CreateDatasetFromTar(ctx, bytes.NewReader(raw), blobstore.DatasetOptions{
				OwnerType: store.BlobOwnerDraftDataset,
			})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("case %q: got err=%v, want %v", tc.name, err, tc.wantErr)
			}
		})
	}

	// Verify file count boundary passes cleanly at exact limit (3 files, 90 bytes).
	okRaw := buildTarBytes(t, []tarEntry{
		{name: "f1.txt", body: bytes.Repeat([]byte("a"), 30)},
		{name: "f2.txt", body: bytes.Repeat([]byte("b"), 30)},
		{name: "f3.txt", body: bytes.Repeat([]byte("c"), 30)},
	})
	res, err := svc.CreateDatasetFromTar(ctx, bytes.NewReader(okRaw), blobstore.DatasetOptions{
		OwnerType: store.BlobOwnerDraftDataset,
	})
	if err != nil {
		t.Fatalf("expected exact-quota archive to succeed, got %v", err)
	}
	if res.FileCount != 3 || res.TotalBytes != 90 {
		t.Fatalf("unexpected result stats: %+v", fmt.Sprintf("files=%d bytes=%d", res.FileCount, res.TotalBytes))
	}
}
