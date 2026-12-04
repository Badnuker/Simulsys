package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const SettingSelfRegistrationEnabled = "self_registration_enabled"

// SettingsStore manages key-value JSON settings in system_settings.
type SettingsStore struct {
	pool *pgxpool.Pool
}

func NewSettingsStore(pool *pgxpool.Pool) *SettingsStore {
	return &SettingsStore{pool: pool}
}

// GetBool returns a boolean setting or defaultVal if absent.
func (s *SettingsStore) GetBool(ctx context.Context, key string, defaultVal bool) (bool, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `SELECT value_json FROM system_settings WHERE key = $1`, key).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return defaultVal, nil
	}
	if err != nil {
		return false, fmt.Errorf("get setting %q: %w", key, err)
	}
	var val bool
	if err := json.Unmarshal(raw, &val); err != nil {
		return false, fmt.Errorf("unmarshal bool setting %q: %w", key, err)
	}
	return val, nil
}

// SetBoolTx sets a boolean setting inside an existing transaction.
func (s *SettingsStore) SetBoolTx(ctx context.Context, tx pgx.Tx, key string, value bool, updatedAt time.Time) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("marshal bool setting %q: %w", key, err)
	}
	_, err = tx.Exec(
		ctx,
		`INSERT INTO system_settings (key, value_json, updated_at)
		 VALUES ($1, $2::jsonb, $3)
		 ON CONFLICT (key) DO UPDATE SET value_json = EXCLUDED.value_json, updated_at = EXCLUDED.updated_at`,
		key, raw, updatedAt,
	)
	if err != nil {
		return fmt.Errorf("upsert setting %q: %w", key, err)
	}
	return nil
}
