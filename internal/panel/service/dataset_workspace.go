package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/oicases"
)

type datasetChanges struct {
	files   []blobstore.DatasetFileInput
	sources []int
	deletes []string
	moves   []blobstore.DatasetMove
	creates []string
}

type datasetWorkspace struct {
	files map[string]blobstore.DatasetManifestEntry
	dirs  map[string]bool
}

func (s *ProblemService) draftManifestTx(ctx context.Context, tx pgx.Tx, p store.Problem) (blobstore.DatasetManifest, error) {
	if p.DraftDatasetDigest == nil {
		return blobstore.DatasetManifest{}, nil
	}
	m, _, err := s.blobSvc.GetDatasetManifestTx(ctx, tx, *p.DraftDatasetDigest)
	return m, err
}

// A metadata-only save or revision rollback must not bind a legacy OI manifest.
func (s *ProblemService) validateBoundDatasetTx(ctx context.Context, tx pgx.Tx, p store.Problem) error {
	if p.PluginID != oiCodingPluginID || p.DraftDatasetDigest == nil {
		return nil
	}
	m, err := s.draftManifestTx(ctx, tx, p)
	if err != nil {
		return err
	}
	paths := make([]string, len(m.Entries))
	for i, entry := range m.Entries {
		paths[i] = entry.Path
	}
	return validateOIPaths(paths)
}

func (s *ProblemService) draftFilesTx(ctx context.Context, tx pgx.Tx, p store.Problem) (map[string]blobstore.DatasetManifestEntry, error) {
	m, err := s.draftManifestTx(ctx, tx, p)
	if err != nil {
		return nil, err
	}
	files := make(map[string]blobstore.DatasetManifestEntry, len(m.Entries))
	for _, entry := range m.Entries {
		files[entry.Path] = entry
	}
	return files, nil
}

func containsPath[T any](entries map[string]T, path string) bool {
	for name := range entries {
		if name == path || strings.HasPrefix(name, path+"/") {
			return true
		}
	}
	return false
}

// A destination cannot be a descendant of the source, so newly added keys
// never match the source prefix even when encountered during iteration.
func changePrefix[T any](entries map[string]T, from, to string) {
	for name, entry := range entries {
		if name == from || strings.HasPrefix(name, from+"/") {
			delete(entries, name)
			if to != "" {
				entries[to+strings.TrimPrefix(name, from)] = entry
			}
		}
	}
}

func (w datasetWorkspace) exists(path string) bool {
	return containsPath(w.dirs, path) || containsPath(w.files, path)
}

func (w datasetWorkspace) change(from, to string) error {
	if _, err := blobstore.ValidateRelativePath(from); err != nil {
		return err
	}
	if !w.exists(from) {
		return ErrNotFound
	}
	if to != "" && (strings.HasPrefix(to, from+"/") || w.exists(to)) {
		return fmt.Errorf("%w: invalid destination", blobstore.ErrInvalidPath)
	}
	changePrefix(w.files, from, to)
	changePrefix(w.dirs, from, to)
	return nil
}

func (w datasetWorkspace) apply(changes datasetChanges) error {
	for _, name := range changes.deletes {
		if err := w.change(name, ""); err != nil {
			return err
		}
	}
	for _, move := range changes.moves {
		to, err := blobstore.ValidateRelativePath(move.To)
		if err != nil {
			return err
		}
		if err := w.change(move.From, to); err != nil {
			return err
		}
	}
	for _, raw := range changes.creates {
		name, err := blobstore.ValidateRelativePath(raw)
		if err != nil {
			return err
		}
		if w.exists(name) {
			return fmt.Errorf("%w: destination exists", blobstore.ErrInvalidPath)
		}
		w.dirs[name] = true
	}
	if len(w.dirs) > 5000 {
		return fmt.Errorf("%w: too many directories", blobstore.ErrQuotaExceeded)
	}
	return nil
}

func checkDirectoryCollisions(dirs map[string]bool, paths []string) error {
	files := make(map[string]bool, len(paths))
	for _, name := range paths {
		files[name] = true
	}
	for dir := range dirs {
		for {
			if files[dir] {
				return fmt.Errorf("%w: file and directory collide", blobstore.ErrInvalidPath)
			}
			i := strings.LastIndexByte(dir, '/')
			if i < 0 {
				break
			}
			dir = dir[:i]
		}
	}
	return nil
}

func (s *ProblemService) mergeDraftDatasetTx(ctx context.Context, tx pgx.Tx, p store.Problem, changes datasetChanges) (blobstore.DatasetResult, error) {
	files, err := s.draftFilesTx(ctx, tx, p)
	if err != nil {
		return blobstore.DatasetResult{}, err
	}
	dirs, err := s.problems.ListDraftDatasetDirectoriesTx(ctx, tx, p.ID)
	if err != nil {
		return blobstore.DatasetResult{}, err
	}
	w := datasetWorkspace{files: files, dirs: make(map[string]bool, len(dirs))}
	for _, name := range dirs {
		w.dirs[name] = true
	}

	if changes.sources != nil {
		if err := validateOIPaths(slices.Collect(maps.Keys(files))); err != nil {
			return blobstore.DatasetResult{}, err
		}
		w.files, err = remapOICases(files, changes.sources)
		if err != nil {
			return blobstore.DatasetResult{}, err
		}
	}
	if p.PluginID == oiCodingPluginID {
		for _, file := range changes.files {
			if !oicases.IsCasePath(file.Path) {
				return blobstore.DatasetResult{}, fmt.Errorf("%w: only case data can be edited outside archive import", ErrInvalidInput)
			}
		}
	}
	if err := w.apply(changes); err != nil {
		return blobstore.DatasetResult{}, err
	}

	staged, err := s.blobSvc.StageDatasetMerge(ctx, w.files, changes.files)
	if err != nil {
		return blobstore.DatasetResult{}, err
	}
	defer staged.Cleanup()
	if p.PluginID == oiCodingPluginID || len(w.dirs) > 0 {
		paths := staged.Paths()
		if p.PluginID == oiCodingPluginID {
			if err := validateOIResult(paths, changes.sources); err != nil {
				return blobstore.DatasetResult{}, err
			}
		}
		if len(w.dirs) > 0 {
			if err := checkDirectoryCollisions(w.dirs, paths); err != nil {
				return blobstore.DatasetResult{}, err
			}
		}
	}
	if len(changes.deletes)+len(changes.moves)+len(changes.creates) > 0 {
		if err := s.problems.ReplaceDraftDatasetDirectoriesTx(ctx, tx, p.ID, slices.Sorted(maps.Keys(w.dirs))); err != nil {
			return blobstore.DatasetResult{}, err
		}
	}
	return s.blobSvc.CommitDataset(ctx, staged, blobstore.DatasetOptions{
		OwnerType: store.BlobOwnerDraftDataset, OwnerID: p.ID.String(), Tx: tx,
	})
}

// ChangeDraftDataset serializes workspace mutations with all other draft updates.
func (s *ProblemService) ChangeDraftDataset(ctx context.Context, actor *auth.Principal, id uuid.UUID, files []blobstore.DatasetFileInput, deletes []string, moves []blobstore.DatasetMove, creates []string) (blobstore.DatasetResult, int64, error) {
	if err := s.authorizeProblemWrite(ctx, actor, id); err != nil {
		return blobstore.DatasetResult{}, 0, err
	}
	changes := datasetChanges{files: files, deletes: deletes, moves: moves, creates: creates}
	result, updated, err := s.writeDraftDataset(ctx, id, func(ctx context.Context, tx pgx.Tx, p *store.Problem) (blobstore.DatasetResult, error) {
		if p.PluginID == oiCodingPluginID {
			return blobstore.DatasetResult{}, fmt.Errorf("%w: import an archive with dataset.json or edit cases in the judge editor", ErrInvalidInput)
		}
		return s.mergeDraftDatasetTx(ctx, tx, *p, changes)
	})
	return result, updated.DraftVersion, err
}

func (s *ProblemService) writeDraftDataset(ctx context.Context, id uuid.UUID, write func(context.Context, pgx.Tx, *store.Problem) (blobstore.DatasetResult, error)) (blobstore.DatasetResult, store.Problem, error) {
	var result blobstore.DatasetResult
	var updated store.Problem
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		p, err := s.problems.GetProblemForUpdateTx(ctx, tx, id)
		if err != nil {
			return err
		}
		result, err = write(ctx, tx, &p)
		if err != nil {
			return err
		}
		p.DraftDatasetDigest = &result.DatasetDigest
		p.UpdatedAt = s.clk.Now().UTC()
		updated, err = s.problems.UpdateProblemDraftTx(ctx, tx, p)
		return err
	})
	if errors.Is(err, store.ErrNotFound) {
		return blobstore.DatasetResult{}, store.Problem{}, ErrNotFound
	}
	if err != nil {
		return blobstore.DatasetResult{}, store.Problem{}, err
	}
	return result, updated, nil
}

// ReadDraftDatasetFile returns a file only after the same fail-closed audit as archive export.
func (s *ProblemService) ReadDraftDatasetFile(ctx context.Context, actor *auth.Principal, id uuid.UUID, path, expectedDigest, ip string) ([]byte, error) {
	summary, err := s.GetDatasetSummary(ctx, actor, id, nil)
	if err != nil {
		return nil, err
	}
	if expectedDigest != "" && expectedDigest != summary.DatasetDigest {
		return nil, ErrDraftVersionConflict
	}
	var digest string
	for _, f := range summary.Files {
		if f.Path == path {
			if f.SizeBytes > 4<<20 {
				return nil, fmt.Errorf("%w: file too large to edit", blobstore.ErrQuotaExceeded)
			}
			digest = f.SHA256
			break
		}
	}
	if digest == "" {
		return nil, ErrNotFound
	}
	if s.auditSvc == nil {
		return nil, fmt.Errorf("dataset export: %w", auth.ErrAuditServiceUnavailable)
	}
	actorID, actorType := auth.ActorFromPrincipal(actor)
	if err := s.auditSvc.Record(ctx, auth.AuditEntry{ActorUserID: actorID, ActorType: actorType, Action: auth.AuditActionProblemDatasetDownloaded, TargetType: "dataset", TargetID: summary.DatasetDigest, Metadata: map[string]any{"problem_id": id.String(), "dataset_digest": summary.DatasetDigest, "path": path, "source": "problem_dataset_file_endpoint"}, IPAddress: ip}); err != nil {
		return nil, err
	}
	rc, _, _, err := s.blobSvc.OpenBlob(ctx, digest)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(rc)
}
