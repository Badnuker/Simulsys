package service

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/shared/semver"
	"simulsys/internal/shared/uuidv7"
)

// Security and resource limits for Plugin Package ingestion.
const (
	MaxPluginPackageUnpackedBytes int64 = 32 * 1024 * 1024 // 32 MiB total unpacked payload
	MaxPluginPackageFiles         int   = 500              // 500 regular files max
	MaxPluginManifestBytes        int64 = 1 * 1024 * 1024  // 1 MiB max manifest.json size
)

// ImportPackageResult summarizes a successfully imported Plugin Package.
type ImportPackageResult struct {
	Plugin          PluginView `json:"plugin"`
	AssetCount      int        `json:"asset_count"`
	TotalAssetBytes int64      `json:"total_asset_bytes"`
}

type stagedPluginAsset struct {
	assetPath   string
	contentType string
	temp        *blobstore.StagedTemp
}

type extractedPackage struct {
	rawManifest []byte
	assets      []stagedPluginAsset
	totalBytes  int64
}

func (e *extractedPackage) cleanup() {
	for _, a := range e.assets {
		a.temp.Cleanup()
	}
}

// DetectAssetContentType returns a deterministic, cross-platform MIME Content-Type for a plugin static asset.
// Explicit entries precede OS mime.TypeByExtension to avoid platform-specific registry drift (e.g. .js/.wasm on Windows).
func DetectAssetContentType(assetPath string) string {
	ext := strings.ToLower(path.Ext(assetPath))
	switch ext {
	case ".html", ".htm":
		return "text/html; charset=utf-8"
	case ".js", ".mjs":
		return "text/javascript; charset=utf-8"
	case ".css":
		return "text/css; charset=utf-8"
	case ".json", ".map":
		return "application/json; charset=utf-8"
	case ".wasm":
		return "application/wasm"
	case ".svg":
		return "image/svg+xml"
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".gif":
		return "image/gif"
	case ".webp":
		return "image/webp"
	case ".ico":
		return "image/x-icon"
	case ".woff":
		return "font/woff"
	case ".woff2":
		return "font/woff2"
	case ".ttf":
		return "font/ttf"
	case ".otf":
		return "font/otf"
	case ".txt":
		return "text/plain; charset=utf-8"
	}
	if ext != "" {
		if mt := mime.TypeByExtension(ext); mt != "" {
			return mt
		}
	}
	return "application/octet-stream"
}

// ImportPackage validates and imports a .tar.gz or .zip Plugin Package archive into PostgreSQL and BlobStore.
// It strictly enforces archive path/type/quota safety, requires root manifest.json, extracts ONLY web/ static files,
// hard-ignores runtime.json, verifies every declared ui_slots.*.entry exists in web/, and records an Audit Log.
func (s *PluginService) ImportPackage(ctx context.Context, actor *auth.Principal, r io.ReaderAt, size int64, enabled bool, ip string) (ImportPackageResult, error) {
	if s.blobSvc == nil {
		return ImportPackageResult{}, errors.New("blob service is not configured for plugin package import")
	}
	if r == nil || size <= 0 {
		return ImportPackageResult{}, fmt.Errorf("%w: empty plugin package archive", blobstore.ErrInvalidArchive)
	}

	var magic [4]byte
	n, err := r.ReadAt(magic[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return ImportPackageResult{}, fmt.Errorf("%w: read archive header: %v", blobstore.ErrInvalidArchive, err)
	}
	if n < 2 {
		return ImportPackageResult{}, fmt.Errorf("%w: archive too small", blobstore.ErrInvalidArchive)
	}

	var pkg extractedPackage
	switch {
	case magic[0] == 0x1f && magic[1] == 0x8b:
		pkg, err = s.extractTarGzPackage(ctx, io.NewSectionReader(r, 0, size))
	case n >= 4 && magic[0] == 'P' && magic[1] == 'K' && (magic[2] == 0x03 || magic[2] == 0x05) && (magic[3] == 0x04 || magic[3] == 0x06):
		pkg, err = s.extractZipPackage(ctx, r, size)
	default:
		return ImportPackageResult{}, fmt.Errorf("%w: unsupported archive format (expected .tar.gz or .zip)", blobstore.ErrInvalidArchive)
	}
	if err != nil {
		pkg.cleanup()
		return ImportPackageResult{}, err
	}
	defer pkg.cleanup()

	return s.commitExtractedPackage(ctx, actor, pkg, enabled, "package", ip, false)
}

func (s *PluginService) extractTarGzPackage(ctx context.Context, r io.Reader) (extractedPackage, error) {
	gr, err := gzip.NewReader(r)
	if err != nil {
		return extractedPackage{}, fmt.Errorf("%w: invalid gzip stream: %v", blobstore.ErrInvalidArchive, err)
	}
	defer gr.Close()

	tr := tar.NewReader(gr)
	var (
		pkg         extractedPackage
		seenEntries = make(map[string]struct{})
		fileCount   int
		totalBytes  int64
		hasManifest bool
	)

	for {
		if err := ctx.Err(); err != nil {
			return pkg, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return pkg, fmt.Errorf("%w: read tar header: %v", blobstore.ErrInvalidArchive, err)
		}

		switch hdr.Typeflag {
		case tar.TypeXHeader, tar.TypeXGlobalHeader, tar.TypeGNULongName, tar.TypeGNULongLink:
			continue
		case tar.TypeDir:
			if _, _, err := normalizeArchiveEntryPath(hdr.Name, true); err != nil {
				return pkg, err
			}
			continue
		case tar.TypeReg, tar.TypeRegA:
			cleanPath, isRoot, err := normalizeArchiveEntryPath(hdr.Name, false)
			if err != nil {
				return pkg, err
			}
			if isRoot {
				return pkg, fmt.Errorf("%w: regular file cannot have root path %q", blobstore.ErrInvalidPath, hdr.Name)
			}
			if _, dup := seenEntries[cleanPath]; dup {
				return pkg, fmt.Errorf("%w: duplicate archive entry %q", blobstore.ErrInvalidArchive, cleanPath)
			}
			seenEntries[cleanPath] = struct{}{}

			fileCount++
			if fileCount > MaxPluginPackageFiles {
				return pkg, fmt.Errorf("%w: plugin package exceeds max file count %d", blobstore.ErrQuotaExceeded, MaxPluginPackageFiles)
			}
			if hdr.Size < 0 {
				return pkg, fmt.Errorf("%w: negative file size for %q", blobstore.ErrInvalidArchive, cleanPath)
			}

			if err := s.ingestArchiveFile(ctx, cleanPath, tr, hdr.Size, &pkg, &hasManifest, &totalBytes); err != nil {
				return pkg, err
			}
		case tar.TypeSymlink:
			return pkg, fmt.Errorf("%w: symlink entry %q is forbidden", blobstore.ErrUnsupportedMode, hdr.Name)
		case tar.TypeLink:
			return pkg, fmt.Errorf("%w: hardlink entry %q is forbidden", blobstore.ErrUnsupportedMode, hdr.Name)
		case tar.TypeChar, tar.TypeBlock, tar.TypeFifo:
			return pkg, fmt.Errorf("%w: special file entry %q is forbidden", blobstore.ErrUnsupportedMode, hdr.Name)
		default:
			return pkg, fmt.Errorf("%w: unsupported tar entry type %q for %q", blobstore.ErrUnsupportedMode, hdr.Typeflag, hdr.Name)
		}
	}

	if !hasManifest {
		return pkg, fmt.Errorf("%w: plugin package archive is missing root manifest.json", ErrInvalidInput)
	}
	return pkg, nil
}

func (s *PluginService) extractZipPackage(ctx context.Context, r io.ReaderAt, size int64) (extractedPackage, error) {
	zr, err := zip.NewReader(r, size)
	if err != nil {
		return extractedPackage{}, fmt.Errorf("%w: invalid zip archive: %v", blobstore.ErrInvalidArchive, err)
	}

	var (
		pkg         extractedPackage
		seenEntries = make(map[string]struct{})
		fileCount   int
		totalBytes  int64
		hasManifest bool
	)

	for _, f := range zr.File {
		if err := ctx.Err(); err != nil {
			return pkg, err
		}
		mode := f.Mode()
		if mode&os.ModeSymlink != 0 {
			return pkg, fmt.Errorf("%w: symlink entry %q is forbidden", blobstore.ErrUnsupportedMode, f.Name)
		}
		if mode&(os.ModeDevice|os.ModeCharDevice|os.ModeNamedPipe|os.ModeSocket) != 0 {
			return pkg, fmt.Errorf("%w: special file entry %q is forbidden", blobstore.ErrUnsupportedMode, f.Name)
		}

		isDir := f.FileInfo().IsDir() || strings.HasSuffix(f.Name, "/")
		if isDir {
			if _, _, err := normalizeArchiveEntryPath(f.Name, true); err != nil {
				return pkg, err
			}
			continue
		}

		cleanPath, isRoot, err := normalizeArchiveEntryPath(f.Name, false)
		if err != nil {
			return pkg, err
		}
		if isRoot {
			return pkg, fmt.Errorf("%w: regular file cannot have root path %q", blobstore.ErrInvalidPath, f.Name)
		}
		if _, dup := seenEntries[cleanPath]; dup {
			return pkg, fmt.Errorf("%w: duplicate archive entry %q", blobstore.ErrInvalidArchive, cleanPath)
		}
		seenEntries[cleanPath] = struct{}{}

		fileCount++
		if fileCount > MaxPluginPackageFiles {
			return pkg, fmt.Errorf("%w: plugin package exceeds max file count %d", blobstore.ErrQuotaExceeded, MaxPluginPackageFiles)
		}

		rc, err := f.Open()
		if err != nil {
			return pkg, fmt.Errorf("%w: open zip entry %q: %v", blobstore.ErrInvalidArchive, cleanPath, err)
		}
		declared := int64(f.UncompressedSize64)
		if f.UncompressedSize64 > uint64(MaxPluginPackageUnpackedBytes) {
			declared = MaxPluginPackageUnpackedBytes + 1
		}
		ingestErr := s.ingestArchiveFile(ctx, cleanPath, rc, declared, &pkg, &hasManifest, &totalBytes)
		_ = rc.Close()
		if ingestErr != nil {
			return pkg, ingestErr
		}
	}

	if !hasManifest {
		return pkg, fmt.Errorf("%w: plugin package archive is missing root manifest.json", ErrInvalidInput)
	}
	return pkg, nil
}

func (s *PluginService) ingestArchiveFile(
	ctx context.Context,
	cleanPath string,
	r io.Reader,
	declaredSize int64,
	pkg *extractedPackage,
	hasManifest *bool,
	totalBytes *int64,
) error {
	switch {
	case cleanPath == "manifest.json":
		remaining := MaxPluginPackageUnpackedBytes - *totalBytes
		limit := remaining
		if limit > MaxPluginManifestBytes {
			limit = MaxPluginManifestBytes
		}
		if declaredSize > limit {
			return fmt.Errorf("%w: manifest.json exceeds size limit", blobstore.ErrQuotaExceeded)
		}
		data, err := readBounded(r, limit)
		if err != nil {
			return err
		}
		*totalBytes += int64(len(data))
		pkg.rawManifest = data
		*hasManifest = true
		return nil

	case strings.HasPrefix(cleanPath, "web/"):
		assetRel := strings.TrimPrefix(cleanPath, "web/")
		cleanAssetRel, err := blobstore.ValidateRelativePath(assetRel)
		if err != nil {
			return err
		}
		remaining := MaxPluginPackageUnpackedBytes - *totalBytes
		if declaredSize > remaining {
			return fmt.Errorf("%w: plugin package exceeds max unpacked size %d bytes", blobstore.ErrQuotaExceeded, MaxPluginPackageUnpackedBytes)
		}
		contentType := DetectAssetContentType(cleanAssetRel)
		temp, err := s.stageBoundedAsset(ctx, r, remaining, contentType)
		if err != nil {
			return err
		}
		*totalBytes += temp.SizeBytes
		pkg.totalBytes += temp.SizeBytes
		pkg.assets = append(pkg.assets, stagedPluginAsset{
			assetPath:   cleanAssetRel,
			contentType: contentType,
			temp:        temp,
		})
		return nil

	default:
		// Ignore runtime.json and any non-web/ host-side/node-side files.
		// Never parse, store, or execute them on Panel.
		return nil
	}
}

func (s *PluginService) stageBoundedAsset(ctx context.Context, r io.Reader, remaining int64, contentType string) (*blobstore.StagedTemp, error) {
	if remaining < 0 {
		return nil, fmt.Errorf("%w: plugin package exceeds max unpacked size %d bytes", blobstore.ErrQuotaExceeded, MaxPluginPackageUnpackedBytes)
	}
	if remaining == 0 {
		var probe [1]byte
		n, err := r.Read(probe[:])
		if n > 0 {
			return nil, fmt.Errorf("%w: plugin package exceeds max unpacked size %d bytes", blobstore.ErrQuotaExceeded, MaxPluginPackageUnpackedBytes)
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("%w: read asset stream: %v", blobstore.ErrInvalidArchive, err)
		}
		return s.blobSvc.StageStream(ctx, bytes.NewReader(nil), blobstore.PutOptions{
			RequireExactZeroSize: true,
			MediaType:            contentType,
		})
	}
	return s.blobSvc.StageStream(ctx, r, blobstore.PutOptions{
		MaxSize:   remaining,
		MediaType: contentType,
	})
}

func readBounded(r io.Reader, limit int64) ([]byte, error) {
	if limit < 0 {
		return nil, fmt.Errorf("%w: plugin package exceeds max unpacked size %d bytes", blobstore.ErrQuotaExceeded, MaxPluginPackageUnpackedBytes)
	}
	lr := io.LimitReader(r, limit+1)
	data, err := io.ReadAll(lr)
	if err != nil {
		return nil, fmt.Errorf("%w: read archive file: %v", blobstore.ErrInvalidArchive, err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("%w: plugin package exceeds max unpacked size %d bytes", blobstore.ErrQuotaExceeded, MaxPluginPackageUnpackedBytes)
	}
	return data, nil
}

func (s *PluginService) commitExtractedPackage(
	ctx context.Context,
	actor *auth.Principal,
	pkg extractedPackage,
	enabled bool,
	source string,
	ip string,
	skipIfExists bool,
) (ImportPackageResult, error) {
	manifest, ver, err := ParseAndValidateManifest(pkg.rawManifest)
	if err != nil {
		return ImportPackageResult{}, err
	}

	// Sort web/ assets deterministically and verify no file-vs-directory prefix collisions.
	sort.Slice(pkg.assets, func(i, j int) bool {
		return pkg.assets[i].assetPath < pkg.assets[j].assetPath
	})
	for i := 0; i+1 < len(pkg.assets); i++ {
		if strings.HasPrefix(pkg.assets[i+1].assetPath, pkg.assets[i].assetPath+"/") {
			return ImportPackageResult{}, fmt.Errorf("%w: asset path %q collides with nested entry %q", blobstore.ErrInvalidArchive, pkg.assets[i].assetPath, pkg.assets[i+1].assetPath)
		}
	}

	// Validate every declared ui_slots.*.entry exists in web/.
	slots, err := manifest.ParsedUISlots()
	if err != nil {
		return ImportPackageResult{}, err
	}
	assetSet := make(map[string]struct{}, len(pkg.assets))
	for _, a := range pkg.assets {
		assetSet[a.assetPath] = struct{}{}
	}
	for slotName, spec := range slots.All() {
		if _, ok := assetSet[spec.Entry]; !ok {
			return ImportPackageResult{}, fmt.Errorf("%w: ui_slots.%s.entry %q does not exist under web/", ErrInvalidInput, slotName, spec.Entry)
		}
	}

	canonicalJSON, err := json.Marshal(manifest)
	if err != nil {
		return ImportPackageResult{}, fmt.Errorf("marshal canonical plugin manifest: %w", err)
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	ownerID := manifest.PluginID + "@" + ver.String()
	rec := store.Plugin{
		ID:               uuidv7.NewAt(now),
		PluginID:         manifest.PluginID,
		Version:          ver.String(),
		MajorVersion:     ver.Major,
		PluginAPIVersion: manifest.PluginAPIVersion,
		ExecutionMode:    manifest.ExecutionMode,
		ManifestJSON:     canonicalJSON,
		Enabled:          enabled,
		CreatedBy:        actorID,
		CreatedAt:        now,
		UpdatedAt:        now,
	}

	stagedSpecs := make([]blobstore.StagedBlobSpec, 0, len(pkg.assets))
	for _, a := range pkg.assets {
		stagedSpecs = append(stagedSpecs, blobstore.StagedBlobSpec{
			Temp:      a.temp,
			MediaType: a.contentType,
		})
	}

	var skipped bool
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if skipIfExists {
			if _, getErr := s.plugins.GetByIDVersionTx(ctx, tx, rec.PluginID, rec.Version); getErr == nil {
				skipped = true
				return nil
			} else if !errors.Is(getErr, store.ErrNotFound) {
				return getErr
			}
		}
		if err := s.plugins.CreateTx(ctx, tx, rec); err != nil {
			return err
		}
		if len(stagedSpecs) > 0 {
			if err := s.blobSvc.CommitStagedBlobsWithOwnerTx(
				ctx,
				tx,
				stagedSpecs,
				store.BlobOwnerPluginAsset,
				ownerID,
				store.BlobVisibilityPublic,
				true,
			); err != nil {
				return err
			}
			for _, a := range pkg.assets {
				if err := s.pluginAssets.CreateTx(ctx, tx, store.PluginAsset{
					PluginID:    rec.PluginID,
					Version:     rec.Version,
					AssetPath:   a.assetPath,
					BlobSHA256:  a.temp.SHA256,
					ContentType: a.contentType,
					SizeBytes:   a.temp.SizeBytes,
					CreatedAt:   now,
				}); err != nil {
					return err
				}
			}
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionPluginRegistered,
			TargetType:  "plugin",
			TargetID:    ownerID,
			Metadata: map[string]any{
				"plugin_id":          rec.PluginID,
				"version":            rec.Version,
				"plugin_api_version": rec.PluginAPIVersion,
				"execution_mode":     rec.ExecutionMode,
				"enabled":            rec.Enabled,
				"source":             source,
				"asset_count":        len(pkg.assets),
				"total_asset_bytes":  pkg.totalBytes,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			if skipIfExists {
				return ImportPackageResult{}, nil
			}
			return ImportPackageResult{}, ErrConflict
		}
		return ImportPackageResult{}, err
	}
	if skipped {
		return ImportPackageResult{}, nil
	}
	return ImportPackageResult{
		Plugin:          toPluginView(rec),
		AssetCount:      len(pkg.assets),
		TotalAssetBytes: pkg.totalBytes,
	}, nil
}

// PluginUIDescriptor is the minimal, non-admin frontend UI metadata view returned to any
// authenticated human user (including Students) via GET /api/v1/plugins/{plugin_id}/ui-descriptor.
type PluginUIDescriptor struct {
	PluginID            string          `json:"plugin_id"`
	RequestedVersion    string          `json:"requested_version"`
	ResolvedVersion     string          `json:"resolved_version"`
	DisplayName         string          `json:"display_name"`
	ExecutionMode       string          `json:"execution_mode"`
	AnswerPayloadSchema json.RawMessage `json:"answer_payload_schema"`
	UISchema            json.RawMessage `json:"ui_schema,omitempty"`
	UISlots             json.RawMessage `json:"ui_slots,omitempty"`
	AssetsBaseURL       string          `json:"assets_base_url"`
}

// ResolveUIDescriptor resolves requestedVersion using ^major.minor.0 against all currently enabled
// versions of pluginID, selecting the highest compatible SemVer and stripping all admin-only metadata.
func (s *PluginService) ResolveUIDescriptor(ctx context.Context, pluginID, requestedVersion string) (PluginUIDescriptor, error) {
	pluginID = strings.TrimSpace(pluginID)
	requestedVersion = strings.TrimSpace(requestedVersion)
	if !pluginIDPattern.MatchString(pluginID) {
		return PluginUIDescriptor{}, ErrNotFound
	}
	reqVer, err := semver.Parse(requestedVersion)
	if err != nil {
		return PluginUIDescriptor{}, fmt.Errorf("%w: invalid version %q: %v", ErrInvalidInput, requestedVersion, err)
	}
	candidates, err := s.plugins.ListEnabledByPluginIDs(ctx, []string{pluginID})
	if err != nil {
		return PluginUIDescriptor{}, err
	}
	return selectUIDescriptor(reqVer, candidates[pluginID])
}

type pluginVersionKey struct{ id, version string }

// practiceDescriptors resolves each pinned plugin version once. Disabled plugins
// remain unavailable without hiding the other Problem Group Members.
func (s *PluginService) practiceDescriptors(ctx context.Context, revision *RevisionPublicView) ([]PluginUIDescriptor, error) {
	var pins []pluginVersionKey
	var ids []string
	if revision.ProblemKind == store.ProblemKindGroup {
		seen := make(map[pluginVersionKey]bool)
		for _, member := range revision.GroupMembers {
			p := pluginVersionKey{id: member.PluginID, version: member.PluginVersion}
			if !seen[p] {
				pins = append(pins, p)
				ids = append(ids, p.id)
				seen[p] = true
			}
		}
	} else {
		pins = []pluginVersionKey{{id: revision.PluginID, version: revision.PluginVersion}}
		ids = []string{revision.PluginID}
	}
	candidates, err := s.plugins.ListEnabledByPluginIDs(ctx, ids)
	if err != nil {
		return nil, err
	}
	result := make([]PluginUIDescriptor, 0, len(pins))
	for _, p := range pins {
		version, err := semver.Parse(p.version)
		if err != nil {
			return nil, err
		}
		descriptor, err := selectUIDescriptor(version, candidates[p.id])
		if errors.Is(err, ErrNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		result = append(result, descriptor)
	}
	return result, nil
}

func selectUIDescriptor(reqVer semver.Version, candidates []store.Plugin) (PluginUIDescriptor, error) {
	constraint, err := semver.CaretConstraint(reqVer.String())
	if err != nil {
		return PluginUIDescriptor{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}

	var (
		bestRec store.Plugin
		bestVer semver.Version
		found   bool
	)
	for _, cand := range candidates {
		ok, matchErr := semver.Matches(constraint, cand.Version)
		if matchErr != nil || !ok {
			continue
		}
		v, parseErr := semver.Parse(cand.Version)
		if parseErr != nil {
			continue
		}
		if !found || semver.Compare(v, bestVer) > 0 {
			bestRec = cand
			bestVer = v
			found = true
		}
	}
	if !found {
		return PluginUIDescriptor{}, ErrNotFound
	}

	var manifest PluginManifest
	if err := json.Unmarshal(bestRec.ManifestJSON, &manifest); err != nil {
		return PluginUIDescriptor{}, fmt.Errorf("unmarshal stored plugin manifest: %w", err)
	}

	return PluginUIDescriptor{
		PluginID:            bestRec.PluginID,
		RequestedVersion:    reqVer.String(),
		ResolvedVersion:     bestRec.Version,
		DisplayName:         manifest.DisplayName,
		ExecutionMode:       bestRec.ExecutionMode,
		AnswerPayloadSchema: manifest.AnswerPayloadSchema,
		UISchema:            manifest.UISchema,
		UISlots:             manifest.UISlots,
		AssetsBaseURL:       fmt.Sprintf("/plugin-assets/%s/%s/", bestRec.PluginID, bestRec.Version),
	}, nil
}

// Both UI resolution and executor selection prefer the highest matching minor
// version. A stale volume must not outrank the image in either case.
type pluginMajor struct {
	id    string
	major int
}

// BootstrapFromDirs imports bundled packages before user packages so that an
// old volume cannot supply a bundled manifest or web assets on first startup.
func (s *PluginService) BootstrapFromDirs(ctx context.Context, bundledDir, userDir string) error {
	bundledDir, userDir = strings.TrimSpace(bundledDir), strings.TrimSpace(userDir)
	if bundledDir == "" && userDir == "" {
		return nil
	}
	if s.blobSvc == nil {
		return errors.New("blob service is not configured for plugin bootstrap")
	}
	bundled := bundledDir != ""
	var reserved map[pluginMajor]bool
	if bundled {
		reserved = make(map[pluginMajor]bool)
		if err := s.bootstrapDir(ctx, bundledDir, true, reserved); err != nil {
			return err
		}
		if len(reserved) == 0 {
			return fmt.Errorf("no bundled plugin packages found in %q; check the image and volume mounts", bundledDir)
		}
	} else if err := s.bootstrapDir(ctx, userDir, false, nil); err != nil {
		return err
	}
	for _, rawManifest := range builtinmanifests.All() {
		if bundled {
			manifest, ver, err := ParseAndValidateManifest(rawManifest)
			if err != nil {
				return fmt.Errorf("validate builtin manifest: %w", err)
			}
			reserved[pluginMajor{manifest.PluginID, ver.Major}] = true
			assets, err := s.registeredBundle(ctx, manifest)
			if err != nil {
				return err
			}
			if len(assets) > 0 {
				return bundledConflict(manifest, "unexpected web assets")
			}
			if assets != nil {
				continue
			}
		}
		pkg := extractedPackage{rawManifest: rawManifest}
		if _, err := s.commitExtractedPackage(ctx, nil, pkg, true, "bootstrap", "", !bundled); err != nil {
			return fmt.Errorf("bootstrap builtin: %w", err)
		}
	}
	if bundled && userDir != "" {
		return s.bootstrapDir(ctx, userDir, false, reserved)
	}
	return nil
}

func (s *PluginService) bootstrapDir(ctx context.Context, dir string, bundled bool, reserved map[pluginMajor]bool) error {
	fi, err := os.Stat(dir)
	if err != nil {
		return fmt.Errorf("stat bootstrap plugins dir %q: %w", dir, err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("bootstrap plugins path %q is not a directory", dir)
	}

	// Only import <dir>/<plugin_id>/<version>/{manifest.json, web/}.
	pluginEntries, err := os.ReadDir(dir)
	if err != nil {
		return fmt.Errorf("read bootstrap plugins dir %q: %w", dir, err)
	}
	for _, pe := range pluginEntries {
		if strings.HasPrefix(pe.Name(), ".") {
			continue
		}
		if pe.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("%w: symlink %q is forbidden in bootstrap plugins dir", blobstore.ErrUnsupportedMode, pe.Name())
		}
		if !pe.IsDir() {
			continue
		}
		pluginID := pe.Name()
		pluginDir := filepath.Join(dir, pluginID)
		verEntries, err := os.ReadDir(pluginDir)
		if err != nil {
			return fmt.Errorf("read bootstrap plugin dir %q: %w", pluginDir, err)
		}
		for _, ve := range verEntries {
			if strings.HasPrefix(ve.Name(), ".") {
				continue
			}
			if ve.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: symlink %q is forbidden in bootstrap plugins dir", blobstore.ErrUnsupportedMode, filepath.Join(pluginID, ve.Name()))
			}
			if !ve.IsDir() {
				continue
			}
			version := ve.Name()
			if reserved != nil {
				ver, err := semver.Parse(version)
				if err != nil {
					return fmt.Errorf("bootstrap %s@%s: %w", pluginID, version, err)
				}
				key := pluginMajor{pluginID, ver.Major}
				if bundled {
					reserved[key] = true
				} else if reserved[key] {
					continue
				}
			}
			if err := s.bootstrapOnePackageDir(ctx, pluginID, version, filepath.Join(pluginDir, version), bundled); err != nil {
				return err
			}
		}
	}

	return nil
}

func (s *PluginService) bootstrapOnePackageDir(ctx context.Context, dirPluginID, dirVersion, pkgDir string, bundled bool) error {
	if !bundled {
		// Keep user packages import-once.
		if _, err := s.plugins.GetByIDVersion(ctx, dirPluginID, dirVersion); err == nil {
			return nil
		} else if !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}

	manifestPath := filepath.Join(pkgDir, "manifest.json")
	mInfo, err := os.Lstat(manifestPath)
	if err != nil {
		return fmt.Errorf("%w: bootstrap package %s@%s missing manifest.json: %v", ErrInvalidInput, dirPluginID, dirVersion, err)
	}
	if mInfo.Mode()&os.ModeSymlink != 0 || !mInfo.Mode().IsRegular() {
		return fmt.Errorf("%w: bootstrap manifest.json for %s@%s must be a regular file", blobstore.ErrUnsupportedMode, dirPluginID, dirVersion)
	}
	mf, err := os.Open(manifestPath)
	if err != nil {
		return fmt.Errorf("open bootstrap manifest %q: %w", manifestPath, err)
	}
	rawManifest, readErr := readBounded(mf, MaxPluginManifestBytes)
	_ = mf.Close()
	if readErr != nil {
		return readErr
	}

	manifest, ver, err := ParseAndValidateManifest(rawManifest)
	if err != nil {
		return fmt.Errorf("bootstrap %s@%s manifest: %w", dirPluginID, dirVersion, err)
	}
	if manifest.PluginID != dirPluginID || ver.String() != dirVersion {
		return fmt.Errorf("%w: bootstrap directory %s/%s does not match manifest %s@%s", ErrInvalidInput, dirPluginID, dirVersion, manifest.PluginID, ver.String())
	}

	var registered map[string]store.PluginAsset
	if bundled {
		registered, err = s.registeredBundle(ctx, manifest)
		if err != nil {
			return err
		}
	}
	pkg := extractedPackage{rawManifest: rawManifest}
	defer pkg.cleanup()

	totalBytes := int64(len(rawManifest))
	fileCount := 1

	// Only walk web/ (excluding runtime.json and other node-side files).
	webDir := filepath.Join(pkgDir, "web")
	if webInfo, statErr := os.Lstat(webDir); statErr == nil {
		if webInfo.Mode()&os.ModeSymlink != 0 || !webInfo.IsDir() {
			return fmt.Errorf("%w: bootstrap web/ for %s@%s must be a real directory", blobstore.ErrUnsupportedMode, dirPluginID, dirVersion)
		}
		walkErr := filepath.WalkDir(webDir, func(fullPath string, d os.DirEntry, wErr error) error {
			if wErr != nil {
				return wErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if fullPath == webDir {
				return nil
			}
			info, lErr := os.Lstat(fullPath)
			if lErr != nil {
				return lErr
			}
			if info.Mode()&os.ModeSymlink != 0 {
				return fmt.Errorf("%w: symlink %q is forbidden in bootstrap web/", blobstore.ErrUnsupportedMode, fullPath)
			}
			if info.IsDir() {
				return nil
			}
			if !info.Mode().IsRegular() {
				return fmt.Errorf("%w: special file %q is forbidden in bootstrap web/", blobstore.ErrUnsupportedMode, fullPath)
			}
			relOS, relErr := filepath.Rel(webDir, fullPath)
			if relErr != nil {
				return relErr
			}
			cleanAssetRel, vErr := blobstore.ValidateRelativePath(filepath.ToSlash(relOS))
			if vErr != nil {
				return vErr
			}
			fileCount++
			if fileCount > MaxPluginPackageFiles {
				return fmt.Errorf("%w: bootstrap package %s@%s exceeds max file count %d", blobstore.ErrQuotaExceeded, dirPluginID, dirVersion, MaxPluginPackageFiles)
			}
			remaining := MaxPluginPackageUnpackedBytes - totalBytes
			if info.Size() > remaining {
				return fmt.Errorf("%w: bootstrap package %s@%s exceeds max unpacked size %d bytes", blobstore.ErrQuotaExceeded, dirPluginID, dirVersion, MaxPluginPackageUnpackedBytes)
			}
			af, openErr := os.Open(fullPath)
			if openErr != nil {
				return openErr
			}
			contentType := DetectAssetContentType(cleanAssetRel)
			if registered != nil {
				defer af.Close()
				asset, ok := registered[cleanAssetRel]
				if !ok || asset.SizeBytes != info.Size() || asset.ContentType != contentType || !matchesAsset(af, asset) {
					return bundledConflict(manifest, "different web asset: "+cleanAssetRel)
				}
				blob, _, _, err := s.blobSvc.OpenBlob(ctx, asset.BlobSHA256)
				if err != nil {
					return fmt.Errorf("read registered asset %s@%s/%s: %w", dirPluginID, dirVersion, cleanAssetRel, err)
				}
				defer blob.Close()
				if !matchesAsset(blob, asset) {
					return bundledConflict(manifest, "corrupt stored web asset: "+cleanAssetRel)
				}
				totalBytes += asset.SizeBytes
				delete(registered, cleanAssetRel)
				return nil
			}
			temp, stageErr := s.stageBoundedAsset(ctx, af, remaining, contentType)
			_ = af.Close()
			if stageErr != nil {
				return stageErr
			}
			totalBytes += temp.SizeBytes
			pkg.totalBytes += temp.SizeBytes
			pkg.assets = append(pkg.assets, stagedPluginAsset{
				assetPath:   cleanAssetRel,
				contentType: contentType,
				temp:        temp,
			})
			return nil
		})
		if walkErr != nil {
			return walkErr
		}
	} else if !errors.Is(statErr, os.ErrNotExist) {
		return statErr
	}

	if registered != nil {
		if len(registered) != 0 {
			return bundledConflict(manifest, "missing web assets")
		}
		return nil
	}
	_, err = s.commitExtractedPackage(ctx, nil, pkg, true, "bootstrap", "", !bundled)
	return err
}

func bundledConflict(manifest PluginManifest, reason string) error {
	return fmt.Errorf("%w: bundled plugin %s@%s differs from registration (%s); restore the matching release and snapshot or publish changed content under a new plugin version", ErrConflict, manifest.PluginID, manifest.Version, reason)
}

// registeredBundle returns nil only for a new identity. An empty non-nil map
// represents an existing immutable package without web assets.
func (s *PluginService) registeredBundle(ctx context.Context, manifest PluginManifest) (map[string]store.PluginAsset, error) {
	canonical, err := json.Marshal(manifest)
	if err != nil {
		return nil, err
	}
	matches, err := s.plugins.MatchesManifest(ctx, manifest.PluginID, manifest.Version, canonical)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !matches {
		return nil, bundledConflict(manifest, "different manifest")
	}
	assets, err := s.pluginAssets.ListByPlugin(ctx, manifest.PluginID, manifest.Version)
	if err != nil {
		return nil, err
	}
	byPath := make(map[string]store.PluginAsset, len(assets))
	for _, asset := range assets {
		byPath[asset.AssetPath] = asset
	}
	return byPath, nil
}

func matchesAsset(r io.Reader, asset store.PluginAsset) bool {
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(r, asset.SizeBytes+1))
	return err == nil && n == asset.SizeBytes && hex.EncodeToString(h.Sum(nil)) == asset.BlobSHA256
}

// GetPluginAsset returns the stored plugin asset metadata and parsed manifest for (plugin_id, version, asset_path).
func (s *PluginService) GetPluginAsset(ctx context.Context, pluginID, version, assetPath string) (store.PluginAsset, PluginManifest, error) {
	pluginID = strings.TrimSpace(pluginID)
	version = strings.TrimSpace(version)
	if !pluginIDPattern.MatchString(pluginID) {
		return store.PluginAsset{}, PluginManifest{}, ErrNotFound
	}
	ver, err := semver.Parse(version)
	if err != nil {
		return store.PluginAsset{}, PluginManifest{}, ErrNotFound
	}
	cleanPath, err := blobstore.ValidateRelativePath(assetPath)
	if err != nil {
		return store.PluginAsset{}, PluginManifest{}, fmt.Errorf("%w: %v", ErrInvalidInput, err)
	}
	asset, err := s.pluginAssets.Get(ctx, pluginID, ver.String(), cleanPath)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.PluginAsset{}, PluginManifest{}, ErrNotFound
		}
		return store.PluginAsset{}, PluginManifest{}, err
	}
	_, manifest, err := s.GetByIDVersion(ctx, pluginID, ver.String())
	if err != nil {
		return store.PluginAsset{}, PluginManifest{}, err
	}
	return asset, manifest, nil
}

func normalizeArchiveEntryPath(raw string, isDir bool) (clean string, isRoot bool, err error) {
	if raw == "" {
		return "", false, fmt.Errorf("%w: empty archive entry path", blobstore.ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\x00') {
		return "", false, fmt.Errorf("%w: NUL byte in archive entry path", blobstore.ErrInvalidPath)
	}
	if strings.ContainsRune(raw, '\\') {
		return "", false, fmt.Errorf("%w: backslash not permitted in archive entry %q", blobstore.ErrInvalidPath, raw)
	}
	if strings.HasPrefix(raw, "/") || filepath.IsAbs(raw) {
		return "", false, fmt.Errorf("%w: absolute path not permitted: %q", blobstore.ErrInvalidPath, raw)
	}
	trimmed := raw
	if isDir {
		trimmed = strings.TrimSuffix(trimmed, "/")
	}
	if trimmed == "." || trimmed == "./" || trimmed == "" {
		return "", true, nil
	}
	if strings.HasPrefix(trimmed, "./") {
		trimmed = strings.TrimPrefix(trimmed, "./")
		if trimmed == "" || trimmed == "." {
			return "", true, nil
		}
	}
	validated, err := blobstore.ValidateRelativePath(trimmed)
	if err != nil {
		return "", false, err
	}
	return validated, false, nil
}
