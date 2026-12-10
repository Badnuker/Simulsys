package service

import (
 "context"
 "errors"
 "fmt"
 "io"
 "sort"
 "strings"

 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
 "simulsys/internal/panel/auth"
 "simulsys/internal/panel/blobstore"
 "simulsys/internal/panel/store"
)

// ChangeDraftDataset serializes workspace mutations with all other draft updates.
func (s *ProblemService) ChangeDraftDataset(ctx context.Context, actor *auth.Principal, id uuid.UUID, files []blobstore.DatasetFileInput, deletes []string, moves []blobstore.DatasetMove, creates []string) (blobstore.DatasetResult, int64, error) {
 if err := s.authorizeProblemWrite(ctx, actor, id); err != nil { return blobstore.DatasetResult{}, 0, err }
 var result blobstore.DatasetResult
 var version int64
 err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
  p, err := s.problems.GetProblemForUpdateTx(ctx, tx, id); if err != nil { return err }
  base := ""; if p.DraftDatasetDigest != nil { base = *p.DraftDatasetDigest }
  dirs, err := s.problems.ListDraftDatasetDirectoriesTx(ctx, tx, id); if err != nil { return err }
  paths := map[string]bool{}
  for _, d := range dirs { paths[d] = true }
  filePaths := map[string]bool{}
  if base != "" { m, _, err := s.blobSvc.GetDatasetManifest(ctx, base); if err != nil { return err }; for _, e := range m.Entries { filePaths[e.Path] = true } }
  exists := func(p string) bool { for d := range paths { if d == p || strings.HasPrefix(d,p+"/") { return true } }; for f := range filePaths { if f == p || strings.HasPrefix(f,p+"/") { return true } }; return false }
  for _, raw := range deletes {
   d, err := blobstore.ValidateRelativePath(raw); if err != nil { return err }; if !exists(d) { return ErrNotFound }
   for p := range paths { if p == d || strings.HasPrefix(p,d+"/") { delete(paths,p) } }
   for p := range filePaths { if p == d || strings.HasPrefix(p,d+"/") { delete(filePaths,p) } }
  }
  for _, move := range moves {
   from, err := blobstore.ValidateRelativePath(move.From); if err != nil { return err }; to, err := blobstore.ValidateRelativePath(move.To); if err != nil { return err }
   if !exists(from) { return ErrNotFound }; if from == to || strings.HasPrefix(to,from+"/") || exists(to) { return fmt.Errorf("%w: invalid destination",blobstore.ErrInvalidPath) }
   renamed := map[string]bool{}; for p := range paths { if p == from || strings.HasPrefix(p,from+"/") { delete(paths,p); renamed[to+strings.TrimPrefix(p,from)] = true } }; for p := range renamed { paths[p] = true }
   renamed = map[string]bool{}; for p := range filePaths { if p == from || strings.HasPrefix(p,from+"/") { delete(filePaths,p); renamed[to+strings.TrimPrefix(p,from)] = true } }; for p := range renamed { filePaths[p] = true }
  }
  for _, raw := range creates { d, err := blobstore.ValidateRelativePath(raw); if err != nil { return err }; if exists(d) { return fmt.Errorf("%w: destination exists",blobstore.ErrInvalidPath) }; paths[d] = true }
  if len(paths) > 5000 { return fmt.Errorf("%w: too many directories",blobstore.ErrQuotaExceeded) }
  result, err = s.blobSvc.MergeDataset(ctx, base, files, deletes, moves, blobstore.DatasetOptions{OwnerType:store.BlobOwnerDraftDataset, OwnerID:id.String()}); if err != nil { return err }
  for d := range paths { for _, f := range result.Manifest.Entries { if d == f.Path || strings.HasPrefix(d,f.Path+"/") { return fmt.Errorf("%w: file and directory collide",blobstore.ErrInvalidPath) } } }
  dirs = dirs[:0]; for d := range paths { dirs = append(dirs,d) }; sort.Strings(dirs)
  if err := s.problems.ReplaceDraftDatasetDirectoriesTx(ctx,tx,id,dirs); err != nil { return err }
  updated, err := s.problems.SetDraftDatasetTx(ctx, tx, id, result.DatasetDigest, s.clk.Now().UTC()); if err != nil { return err }
  version = updated.DraftVersion
  return nil
 })
 if errors.Is(err, store.ErrNotFound) { return blobstore.DatasetResult{}, 0, ErrNotFound }
 return result, version, err
}

// ReadDraftDatasetFile returns a file only after the same fail-closed audit as archive export.
func (s *ProblemService) ReadDraftDatasetFile(ctx context.Context, actor *auth.Principal, id uuid.UUID, path, ip string) ([]byte, error) {
 summary, err := s.GetDatasetSummary(ctx, actor, id, nil); if err != nil { return nil, err }
 var digest string
 for _, f := range summary.Files { if f.Path == path { if f.SizeBytes > 4<<20 { return nil, fmt.Errorf("%w: file too large to edit",blobstore.ErrQuotaExceeded) }; digest = f.SHA256; break } }
 if digest == "" { return nil, ErrNotFound }
 if s.auditSvc == nil { return nil, fmt.Errorf("dataset export: %w", auth.ErrAuditServiceUnavailable) }
 actorID, actorType := auth.ActorFromPrincipal(actor)
 if err := s.auditSvc.Record(ctx, auth.AuditEntry{ActorUserID:actorID, ActorType:actorType, Action:auth.AuditActionProblemDatasetDownloaded, TargetType:"dataset", TargetID:summary.DatasetDigest, Metadata:map[string]any{"problem_id":id.String(), "dataset_digest":summary.DatasetDigest, "path":path, "source":"problem_dataset_file_endpoint"}, IPAddress:ip}); err != nil { return nil, err }
 rc, _, _, err := s.blobSvc.OpenBlob(ctx, digest); if err != nil { return nil, err }; defer rc.Close()
 return io.ReadAll(rc)
}
