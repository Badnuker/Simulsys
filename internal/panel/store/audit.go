package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// AuditActorType enumerates valid actor types recorded in audit_logs.
const (
	AuditActorHumanSession = "human_session"
	AuditActorAPIToken     = "api_token"
	AuditActorNode         = "node"
	AuditActorSystem       = "system"
)

// AuditLog represents an immutable append-only audit record.
type AuditLog struct {
	ID           uuid.UUID
	ActorUserID  *uuid.UUID
	ActorType    string
	Action       string
	TargetType   string
	TargetID     string
	MetadataJSON []byte
	IPAddress    *string
	CreatedAt    time.Time
}

// AuditQueryFilter filters audit_logs queries by time window and optional dimensions.
type AuditQueryFilter struct {
	From        *time.Time
	To          *time.Time
	Action      string
	ActorUserID *uuid.UUID
	TargetType  string
	TargetID    string
	Limit       int
}

// AuditStore provides strictly append-only persistence and read queries for audit_logs.
// By design (ADR-0007, ADR-0009), no Update or Delete methods exist.
type AuditStore struct {
	pool *pgxpool.Pool
}

func NewAuditStore(pool *pgxpool.Pool) *AuditStore {
	return &AuditStore{pool: pool}
}

// Insert appends a single immutable audit record using the pool.
func (s *AuditStore) Insert(ctx context.Context, entry AuditLog) error {
	meta := normalizeJSONObject(entry.MetadataJSON)
	_, err := s.pool.Exec(
		ctx,
		`INSERT INTO audit_logs (id, actor_user_id, actor_type, action, target_type, target_id, metadata_json, ip_address, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)`,
		entry.ID, entry.ActorUserID, entry.ActorType, entry.Action, entry.TargetType, entry.TargetID, meta, entry.IPAddress, entry.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert audit_log: %w", err)
	}
	return nil
}

// InsertTx appends a single immutable audit record inside an existing transaction.
func (s *AuditStore) InsertTx(ctx context.Context, tx pgx.Tx, entry AuditLog) error {
	meta := normalizeJSONObject(entry.MetadataJSON)
	_, err := tx.Exec(
		ctx,
		`INSERT INTO audit_logs (id, actor_user_id, actor_type, action, target_type, target_id, metadata_json, ip_address, created_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, $8, $9)`,
		entry.ID, entry.ActorUserID, entry.ActorType, entry.Action, entry.TargetType, entry.TargetID, meta, entry.IPAddress, entry.CreatedAt,
	)
	if err != nil {
		return fmt.Errorf("insert audit_log tx: %w", err)
	}
	return nil
}

// Query returns audit records matching filter ordered by created_at DESC, id DESC.
func (s *AuditStore) Query(ctx context.Context, f AuditQueryFilter) ([]AuditLog, error) {
	var where []string
	var args []any
	argIdx := 1

	if f.From != nil {
		where = append(where, fmt.Sprintf("created_at >= $%d", argIdx))
		args = append(args, *f.From)
		argIdx++
	}
	if f.To != nil {
		where = append(where, fmt.Sprintf("created_at <= $%d", argIdx))
		args = append(args, *f.To)
		argIdx++
	}
	if strings.TrimSpace(f.Action) != "" {
		where = append(where, fmt.Sprintf("action = $%d", argIdx))
		args = append(args, strings.TrimSpace(f.Action))
		argIdx++
	}
	if f.ActorUserID != nil {
		where = append(where, fmt.Sprintf("actor_user_id = $%d", argIdx))
		args = append(args, *f.ActorUserID)
		argIdx++
	}
	if strings.TrimSpace(f.TargetType) != "" {
		where = append(where, fmt.Sprintf("target_type = $%d", argIdx))
		args = append(args, strings.TrimSpace(f.TargetType))
		argIdx++
	}
	if strings.TrimSpace(f.TargetID) != "" {
		where = append(where, fmt.Sprintf("target_id = $%d", argIdx))
		args = append(args, strings.TrimSpace(f.TargetID))
		argIdx++
	}

	limit := f.Limit
	if limit <= 0 {
		limit = 200
	}
	if limit > 10000 {
		limit = 10000
	}

	query := `SELECT id, actor_user_id, actor_type, action, target_type, target_id, metadata_json, ip_address, created_at
		FROM audit_logs`
	if len(where) > 0 {
		query += " WHERE " + strings.Join(where, " AND ")
	}
	query += fmt.Sprintf(" ORDER BY created_at DESC, id DESC LIMIT $%d", argIdx)
	args = append(args, limit)

	rows, err := s.pool.Query(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query audit_logs: %w", err)
	}
	defer rows.Close()

	var logs []AuditLog
	for rows.Next() {
		var rec AuditLog
		if err := rows.Scan(
			&rec.ID, &rec.ActorUserID, &rec.ActorType, &rec.Action,
			&rec.TargetType, &rec.TargetID, &rec.MetadataJSON, &rec.IPAddress, &rec.CreatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan audit_log: %w", err)
		}
		logs = append(logs, rec)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate audit_logs: %w", err)
	}
	return logs, nil
}

func normalizeJSONObject(raw []byte) []byte {
	if len(raw) == 0 || !json.Valid(raw) {
		return []byte("{}")
	}
	return raw
}
