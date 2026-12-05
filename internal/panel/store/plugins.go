package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/store/sqlc"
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

func (s *PluginStore) CreateTx(ctx context.Context, tx pgx.Tx, p Plugin) error {
	err := sqlc.New(tx).CreatePlugin(ctx, sqlc.CreatePluginParams{
		ID: p.ID, PluginID: p.PluginID, Version: p.Version, MajorVersion: int32(p.MajorVersion),
		PluginApiVersion: p.PluginAPIVersion, ExecutionMode: p.ExecutionMode, ManifestJson: p.ManifestJSON,
		Enabled: p.Enabled, CreatedBy: p.CreatedBy, CreatedAt: timestamp(p.CreatedAt), UpdatedAt: timestamp(p.UpdatedAt),
	})
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

func (s *PluginStore) GetByIDVersion(ctx context.Context, pluginID, version string) (Plugin, error) {
	return fromPluginRow(sqlc.New(s.pool).GetPlugin(ctx, sqlc.GetPluginParams{PluginID: pluginID, Version: version}))
}

func (s *PluginStore) GetByIDVersionTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (Plugin, error) {
	return fromPluginRow(sqlc.New(tx).GetPlugin(ctx, sqlc.GetPluginParams{PluginID: pluginID, Version: version}))
}

func (s *PluginStore) GetForSubmissionTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (Plugin, error) {
	return fromPluginRow(sqlc.New(tx).GetPluginForSubmission(ctx, sqlc.GetPluginForSubmissionParams{PluginID: pluginID, Version: version}))
}

func (s *PluginStore) LockDispatchableTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (bool, error) {
	_, err := sqlc.New(tx).LockDispatchablePlugin(ctx, sqlc.LockDispatchablePluginParams{PluginID: pluginID, Version: version})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *PluginStore) List(ctx context.Context, onlyEnabled bool) ([]Plugin, error) {
	rows, err := sqlc.New(s.pool).ListPlugins(ctx, onlyEnabled)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	out := make([]Plugin, len(rows))
	for i := range rows {
		out[i], _ = fromPluginRow(rows[i], nil)
	}
	return out, nil
}

func (s *PluginStore) SetEnabledTx(ctx context.Context, tx pgx.Tx, pluginID, version string, enabled bool, now time.Time) (Plugin, error) {
	return fromPluginRow(sqlc.New(tx).SetPluginEnabled(ctx, sqlc.SetPluginEnabledParams{
		PluginID: pluginID, Version: version, Enabled: enabled, UpdatedAt: timestamp(now),
	}))
}

func (s *PluginStore) IsReferencedTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (bool, error) {
	return sqlc.New(tx).IsPluginReferenced(ctx, sqlc.IsPluginReferencedParams{PluginID: pluginID, Version: version})
}

func (s *PluginStore) DeleteTx(ctx context.Context, tx pgx.Tx, pluginID, version string) (Plugin, error) {
	return fromPluginRow(sqlc.New(tx).DeletePlugin(ctx, sqlc.DeletePluginParams{PluginID: pluginID, Version: version}))
}

type rowScanner interface {
	Scan(dest ...any) error
}

func fromPluginRow(p sqlc.Plugin, err error) (Plugin, error) {
	if errors.Is(err, pgx.ErrNoRows) {
		return Plugin{}, ErrNotFound
	}
	return Plugin{
		ID: p.ID, PluginID: p.PluginID, Version: p.Version, MajorVersion: int(p.MajorVersion),
		PluginAPIVersion: p.PluginApiVersion, ExecutionMode: p.ExecutionMode, ManifestJSON: p.ManifestJson,
		Enabled: p.Enabled, CreatedBy: p.CreatedBy, CreatedAt: p.CreatedAt.Time, UpdatedAt: p.UpdatedAt.Time,
	}, err
}
