package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	ExecutionModeSingleShot = "single_shot"
	ExecutionModeStagedDAG  = "staged_dag"
)

// Plugin represents a registered immutable Plugin Manifest row in Panel.
type Plugin struct {
	ID               uuid.UUID
	PluginID         string
	Version          string
	MajorVersion     int
	PluginAPIVersion string
	ExecutionMode    string
	ManifestJSON     []byte
	Enabled          bool
	CreatedBy        *uuid.UUID
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// PluginStore provides typed PostgreSQL access to the plugins table.
type PluginStore struct {
	pool *pgxpool.Pool
}

func NewPluginStore(pool *pgxpool.Pool) *PluginStore {
	return &PluginStore{pool: pool}
}

const pluginCols = `id, plugin_id, version, major_version, plugin_api_version,
	execution_mode, manifest_json, enabled, created_by, created_at, updated_at`

func (s *PluginStore) CreateTx(ctx context.Context, tx pgx.Tx, p Plugin) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO plugins (`+pluginCols+`)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`,
		p.ID, p.PluginID, p.Version, p.MajorVersion, p.PluginAPIVersion,
		p.ExecutionMode, p.ManifestJSON, p.Enabled, p.CreatedBy, p.CreatedAt, p.UpdatedAt,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func (s *PluginStore) GetByIDVersion(ctx context.Context, pluginID, version string) (Plugin, error) {
	return scanPlugin(s.pool.QueryRow(ctx, `SELECT `+pluginCols+` FROM plugins WHERE plugin_id = $1 AND version = $2`, pluginID, version))
}

// MatchesManifest compares JSONB values, ignoring object key order and formatting
// without rounding numeric constraints through a floating-point representation.
func (s *PluginStore) MatchesManifest(ctx context.Context, pluginID, version string, manifest []byte) (bool, error) {
	var matches bool
	err := s.pool.QueryRow(ctx, `SELECT manifest_json = $3::jsonb FROM plugins WHERE plugin_id = $1 AND version = $2`, pluginID, version, manifest).Scan(&matches)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, ErrNotFound
	}
	return matches, err
}

func (s *PluginStore) GetByIDVersionTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (Plugin, error) {
	return scanPlugin(tx.QueryRow(ctx, `SELECT `+pluginCols+` FROM plugins WHERE plugin_id = $1 AND version = $2`, pluginID, version))
}

func (s *PluginStore) GetForSubmissionTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (Plugin, error) {
	return scanPlugin(tx.QueryRow(ctx, `SELECT `+pluginCols+` FROM plugins WHERE plugin_id = $1 AND version = $2 FOR SHARE`, pluginID, version))
}

func (s *PluginStore) LockDispatchableTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (bool, error) {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT id FROM plugins
		WHERE plugin_id = $1 AND version = $2 AND enabled AND execution_mode IN ('single_shot', 'staged_dag')
		FOR SHARE`, pluginID, version).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *PluginStore) List(ctx context.Context, onlyEnabled bool) ([]Plugin, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+pluginCols+`
		FROM plugins
		WHERE NOT $1::boolean OR enabled
		ORDER BY plugin_id, version`, onlyEnabled)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Plugin
	for rows.Next() {
		p, err := scanPlugin(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// ListEnabledByPluginIDs returns only enabled candidates for the requested plugin families.
func (s *PluginStore) ListEnabledByPluginIDs(ctx context.Context, ids []string) (map[string][]Plugin, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+pluginCols+`
		FROM plugins
		WHERE plugin_id = ANY($1) AND enabled = TRUE
		ORDER BY version`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string][]Plugin, len(ids))
	for rows.Next() {
		p, err := scanPlugin(rows)
		if err != nil {
			return nil, err
		}
		out[p.PluginID] = append(out[p.PluginID], p)
	}
	return out, rows.Err()
}

func (s *PluginStore) SetEnabledTx(ctx context.Context, tx pgx.Tx, pluginID, version string, enabled bool, now time.Time) (Plugin, error) {
	return scanPlugin(tx.QueryRow(ctx, `
		UPDATE plugins SET enabled = $3, updated_at = $4
		WHERE plugin_id = $1 AND version = $2
		RETURNING `+pluginCols, pluginID, version, enabled, now))
}

func (s *PluginStore) IsReferencedTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (bool, error) {
	var referenced bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM problems p WHERE p.plugin_id = $1 AND p.plugin_version = $2
			UNION ALL
			SELECT 1 FROM problem_revisions r WHERE r.plugin_id = $1 AND r.plugin_version = $2
		)`, pluginID, version).Scan(&referenced)
	return referenced, err
}

func (s *PluginStore) DeleteTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (Plugin, error) {
	return scanPlugin(tx.QueryRow(ctx, `
		DELETE FROM plugins WHERE plugin_id = $1 AND version = $2
		RETURNING `+pluginCols, pluginID, version))
}

type rowScanner interface {
	Scan(dest ...any) error
}

func scanPlugin(row rowScanner) (Plugin, error) {
	var p Plugin
	err := row.Scan(
		&p.ID, &p.PluginID, &p.Version, &p.MajorVersion, &p.PluginAPIVersion,
		&p.ExecutionMode, &p.ManifestJSON, &p.Enabled, &p.CreatedBy, &p.CreatedAt, &p.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plugin{}, ErrNotFound
	}
	return p, err
}
