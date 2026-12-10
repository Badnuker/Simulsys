package store

import (
 "context"
 "github.com/google/uuid"
 "github.com/jackc/pgx/v5"
)
// ListDraftDatasetDirectories returns explicit directories in the current workspace.
func (s *ProblemStore) ListDraftDatasetDirectories(ctx context.Context, id uuid.UUID) ([]string, error) {
 rows, err := s.pool.Query(ctx, `SELECT path FROM draft_dataset_directories WHERE problem_id=$1 ORDER BY path`, id); if err != nil { return nil, err }; defer rows.Close()
 paths := []string{}
 for rows.Next() { var p string; if err := rows.Scan(&p); err != nil { return nil, err }; paths = append(paths,p) }
 return paths, rows.Err()
}


// ListDraftDatasetDirectoriesTx loads explicit directories while the caller holds the problem lock.
func (s *ProblemStore) ListDraftDatasetDirectoriesTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) ([]string, error) {
 rows, err := tx.Query(ctx, `SELECT path FROM draft_dataset_directories WHERE problem_id=$1 ORDER BY path`, id); if err != nil { return nil, err }; defer rows.Close()
 paths := []string{}
 for rows.Next() { var p string; if err := rows.Scan(&p); err != nil { return nil, err }; paths = append(paths,p) }
 return paths, rows.Err()
}

// ReplaceDraftDatasetDirectoriesTx replaces explicit directories atomically with the draft update.
func (s *ProblemStore) ReplaceDraftDatasetDirectoriesTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, paths []string) error {
 if _, err := tx.Exec(ctx, `DELETE FROM draft_dataset_directories WHERE problem_id=$1`, id); err != nil { return err }
 for _, p := range paths { if _, err := tx.Exec(ctx, `INSERT INTO draft_dataset_directories (problem_id,path) VALUES ($1,$2)`, id,p); err != nil { return err } }
 return nil
}
