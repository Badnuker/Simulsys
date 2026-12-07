package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PluginAsset mirrors a row in plugin_assets mapping (plugin_id, version, asset_path) to an immutable CAS blob.
type PluginAsset struct {
	PluginID    string
	Version     string
	AssetPath   string
	BlobSHA256  string
	ContentType string
	SizeBytes   int64
	CreatedAt   time.Time
}

// PluginAssetStore provides SQL-first PostgreSQL access to the plugin_assets table.
type PluginAssetStore struct {
	pool *pgxpool.Pool
}

func NewPluginAssetStore(pool *pgxpool.Pool) *PluginAssetStore {
	return &PluginAssetStore{pool: pool}
}

func (s *PluginAssetStore) CreateTx(ctx context.Context, tx pgx.Tx, a PluginAsset) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO plugin_assets (plugin_id, version, asset_path, blob_sha256, content_type, size_bytes, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, a.PluginID, a.Version, a.AssetPath, a.BlobSHA256, a.ContentType, a.SizeBytes, a.CreatedAt)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	if err != nil {
		return fmt.Errorf("insert plugin_asset: %w", err)
	}
	return nil
}

func (s *PluginAssetStore) Get(ctx context.Context, pluginID, version, assetPath string) (PluginAsset, error) {
	var a PluginAsset
	err := s.pool.QueryRow(ctx, `
		SELECT plugin_id, version, asset_path, blob_sha256, content_type, size_bytes, created_at
		FROM plugin_assets
		WHERE plugin_id = $1 AND version = $2 AND asset_path = $3
	`, pluginID, version, assetPath).Scan(
		&a.PluginID, &a.Version, &a.AssetPath, &a.BlobSHA256, &a.ContentType, &a.SizeBytes, &a.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return PluginAsset{}, ErrNotFound
	}
	if err != nil {
		return PluginAsset{}, fmt.Errorf("get plugin_asset: %w", err)
	}
	return a, nil
}

func (s *PluginAssetStore) ListByPlugin(ctx context.Context, pluginID, version string) ([]PluginAsset, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT plugin_id, version, asset_path, blob_sha256, content_type, size_bytes, created_at
		FROM plugin_assets
		WHERE plugin_id = $1 AND version = $2
		ORDER BY asset_path ASC
	`, pluginID, version)
	if err != nil {
		return nil, fmt.Errorf("list plugin_assets: %w", err)
	}
	defer rows.Close()

	var out []PluginAsset
	for rows.Next() {
		var a PluginAsset
		if err := rows.Scan(&a.PluginID, &a.Version, &a.AssetPath, &a.BlobSHA256, &a.ContentType, &a.SizeBytes, &a.CreatedAt); err != nil {
			return nil, fmt.Errorf("scan plugin_asset: %w", err)
		}
		out = append(out, a)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate plugin_assets: %w", err)
	}
	return out, nil
}

func (s *PluginAssetStore) DeleteByPluginTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (int64, error) {
	tag, err := tx.Exec(ctx, `
		DELETE FROM plugin_assets
		WHERE plugin_id = $1 AND version = $2
	`, pluginID, version)
	if err != nil {
		return 0, fmt.Errorf("delete plugin_assets: %w", err)
	}
	return tag.RowsAffected(), nil
}
