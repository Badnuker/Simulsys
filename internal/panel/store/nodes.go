package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	NodeStatusActive   = "active"
	NodeStatusDraining = "draining"
	NodeStatusRevoked  = "revoked"
)

// JudgeNode represents a persistent enrolled Judge Node record (credential stored as SHA-256 hash only).
type JudgeNode struct {
	ID               uuid.UUID
	Name             string
	CredentialHash   []byte
	Status           string
	CapabilitiesJSON json.RawMessage
	PluginsJSON      json.RawMessage
	PoolCapacityJSON json.RawMessage
	LastSeenAt       *time.Time
	RevokedAt        *time.Time
	CreatedAt        time.Time
	UpdatedAt        time.Time
}

// NodeEnrollmentToken represents a short-lived single-use Enrollment Token (token stored as SHA-256 hash only).
type NodeEnrollmentToken struct {
	ID               uuid.UUID
	TokenHash        []byte
	Note             string
	IsBootstrap      bool
	CreatedBy        *uuid.UUID
	ExpiresAt        time.Time
	ConsumedAt       *time.Time
	ConsumedByNodeID *uuid.UUID
	CreatedAt        time.Time
}

// NodeStore provides SQL-first persistence for judge_nodes and node_enrollment_tokens.
type NodeStore struct {
	pool *pgxpool.Pool
}

func NewNodeStore(pool *pgxpool.Pool) *NodeStore {
	return &NodeStore{pool: pool}
}

func (s *NodeStore) CreateEnrollmentTokenTx(ctx context.Context, tx pgx.Tx, tok NodeEnrollmentToken) error {
	_, err := tx.Exec(ctx, `
		INSERT INTO node_enrollment_tokens (
			id, token_hash, note, is_bootstrap, created_by, expires_at, created_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7)
	`, tok.ID, tok.TokenHash, tok.Note, tok.IsBootstrap, tok.CreatedBy, tok.ExpiresAt, tok.CreatedAt)
	if err != nil {
		if IsUniqueViolation(err) {
			return fmt.Errorf("%w: enrollment token already exists", ErrConflict)
		}
		return fmt.Errorf("insert node_enrollment_token: %w", err)
	}
	return nil
}

// HasAnyBootstrapTokenOrNodeTx reports whether a bootstrap token or any Judge Node already exists.
func (s *NodeStore) HasAnyBootstrapTokenOrNodeTx(ctx context.Context, tx pgx.Tx) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM node_enrollment_tokens WHERE is_bootstrap = TRUE)
		    OR EXISTS (SELECT 1 FROM judge_nodes)
	`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("check bootstrap state: %w", err)
	}
	return exists, nil
}

// LockValidEnrollmentTokenForUpdateTx locks an unconsumed, unexpired enrollment token by hash.
func (s *NodeStore) LockValidEnrollmentTokenForUpdateTx(ctx context.Context, tx pgx.Tx, tokenHash []byte, now time.Time) (NodeEnrollmentToken, error) {
	var tok NodeEnrollmentToken
	err := tx.QueryRow(ctx, `
		SELECT id, token_hash, note, is_bootstrap, created_by, expires_at, consumed_at, consumed_by_node_id, created_at
		FROM node_enrollment_tokens
		WHERE token_hash = $1
		  AND consumed_at IS NULL
		  AND expires_at > $2
		FOR UPDATE
	`, tokenHash, now).Scan(
		&tok.ID, &tok.TokenHash, &tok.Note, &tok.IsBootstrap, &tok.CreatedBy,
		&tok.ExpiresAt, &tok.ConsumedAt, &tok.ConsumedByNodeID, &tok.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return NodeEnrollmentToken{}, ErrNotFound
	}
	if err != nil {
		return NodeEnrollmentToken{}, fmt.Errorf("lock enrollment token: %w", err)
	}
	return tok, nil
}

// MarkEnrollmentTokenConsumedTx marks an enrollment token as consumed by nodeID.
func (s *NodeStore) MarkEnrollmentTokenConsumedTx(ctx context.Context, tx pgx.Tx, tokenID, nodeID uuid.UUID, consumedAt time.Time) error {
	tag, err := tx.Exec(ctx, `
		UPDATE node_enrollment_tokens
		SET consumed_at = $2, consumed_by_node_id = $3
		WHERE id = $1 AND consumed_at IS NULL
	`, tokenID, consumedAt, nodeID)
	if err != nil {
		return fmt.Errorf("mark enrollment token consumed: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// CreateNodeTx inserts a newly enrolled Judge Node.
func (s *NodeStore) CreateNodeTx(ctx context.Context, tx pgx.Tx, node JudgeNode) error {
	caps := node.CapabilitiesJSON
	if len(caps) == 0 {
		caps = json.RawMessage("[]")
	}
	plugins := node.PluginsJSON
	if len(plugins) == 0 {
		plugins = json.RawMessage("[]")
	}
	poolCap := node.PoolCapacityJSON
	if len(poolCap) == 0 {
		poolCap = json.RawMessage("{}")
	}

	_, err := tx.Exec(ctx, `
		INSERT INTO judge_nodes (
			id, name, credential_hash, status, capabilities_json, plugins_json, pool_capacity_json,
			last_seen_at, revoked_at, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
	`, node.ID, node.Name, node.CredentialHash, node.Status, caps, plugins, poolCap,
		node.LastSeenAt, node.RevokedAt, node.CreatedAt, node.UpdatedAt)
	if err != nil {
		if IsUniqueViolation(err) {
			return fmt.Errorf("%w: judge node credential conflict", ErrConflict)
		}
		return fmt.Errorf("insert judge_node: %w", err)
	}
	return nil
}

// GetActiveOrDrainingByCredentialHash fetches a non-revoked Judge Node by its credential SHA-256 hash.
func (s *NodeStore) GetActiveOrDrainingByCredentialHash(ctx context.Context, credHash []byte) (JudgeNode, error) {
	var n JudgeNode
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, credential_hash, status, capabilities_json, plugins_json, pool_capacity_json,
		       last_seen_at, revoked_at, created_at, updated_at
		FROM judge_nodes
		WHERE credential_hash = $1 AND status <> 'revoked'
	`, credHash).Scan(
		&n.ID, &n.Name, &n.CredentialHash, &n.Status, &n.CapabilitiesJSON, &n.PluginsJSON,
		&n.PoolCapacityJSON, &n.LastSeenAt, &n.RevokedAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return JudgeNode{}, ErrNotFound
	}
	if err != nil {
		return JudgeNode{}, fmt.Errorf("get judge_node by credential hash: %w", err)
	}
	return n, nil
}

// GetByID fetches a Judge Node by ID.
func (s *NodeStore) GetByID(ctx context.Context, id uuid.UUID) (JudgeNode, error) {
	var n JudgeNode
	err := s.pool.QueryRow(ctx, `
		SELECT id, name, credential_hash, status, capabilities_json, plugins_json, pool_capacity_json,
		       last_seen_at, revoked_at, created_at, updated_at
		FROM judge_nodes
		WHERE id = $1
	`, id).Scan(
		&n.ID, &n.Name, &n.CredentialHash, &n.Status, &n.CapabilitiesJSON, &n.PluginsJSON,
		&n.PoolCapacityJSON, &n.LastSeenAt, &n.RevokedAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return JudgeNode{}, ErrNotFound
	}
	if err != nil {
		return JudgeNode{}, fmt.Errorf("get judge_node by id: %w", err)
	}
	return n, nil
}

// ListAll returns all Judge Nodes ordered by created_at ASC.
func (s *NodeStore) ListAll(ctx context.Context) ([]JudgeNode, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, credential_hash, status, capabilities_json, plugins_json, pool_capacity_json,
		       last_seen_at, revoked_at, created_at, updated_at
		FROM judge_nodes
		ORDER BY created_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list judge_nodes: %w", err)
	}
	defer rows.Close()

	var out []JudgeNode
	for rows.Next() {
		var n JudgeNode
		if err := rows.Scan(
			&n.ID, &n.Name, &n.CredentialHash, &n.Status, &n.CapabilitiesJSON, &n.PluginsJSON,
			&n.PoolCapacityJSON, &n.LastSeenAt, &n.RevokedAt, &n.CreatedAt, &n.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan judge_node: %w", err)
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate judge_nodes: %w", err)
	}
	return out, nil
}

// UpdateHelloSnapshot persists the static NodeHello metadata snapshot once on Connect handshake
// (NEVER called on 5s steady-state heartbeats per ADR-0009).
func (s *NodeStore) UpdateHelloSnapshot(ctx context.Context, nodeID uuid.UUID, name string, capsJSON, pluginsJSON, poolCapJSON []byte, now time.Time) error {
	if len(capsJSON) == 0 {
		capsJSON = []byte("[]")
	}
	if len(pluginsJSON) == 0 {
		pluginsJSON = []byte("[]")
	}
	if len(poolCapJSON) == 0 {
		poolCapJSON = []byte("{}")
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE judge_nodes
		SET name = CASE WHEN $2 <> '' THEN $2 ELSE name END,
		    capabilities_json = $3,
		    plugins_json = $4,
		    pool_capacity_json = $5,
		    last_seen_at = $6,
		    updated_at = $6
		WHERE id = $1 AND status <> 'revoked'
	`, nodeID, name, capsJSON, pluginsJSON, poolCapJSON, now)
	if err != nil {
		return fmt.Errorf("update judge_node hello snapshot: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UpdateStatusTx updates judge_nodes.status (active/draining) for non-revoked nodes.
func (s *NodeStore) UpdateStatusTx(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, newStatus string, now time.Time) (JudgeNode, error) {
	var n JudgeNode
	err := tx.QueryRow(ctx, `
		SELECT id, name, credential_hash, status, capabilities_json, plugins_json, pool_capacity_json,
		       last_seen_at, revoked_at, created_at, updated_at
		FROM judge_nodes
		WHERE id = $1
		FOR UPDATE
	`, nodeID).Scan(
		&n.ID, &n.Name, &n.CredentialHash, &n.Status, &n.CapabilitiesJSON, &n.PluginsJSON,
		&n.PoolCapacityJSON, &n.LastSeenAt, &n.RevokedAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return JudgeNode{}, ErrNotFound
	}
	if err != nil {
		return JudgeNode{}, fmt.Errorf("lock judge_node: %w", err)
	}
	if n.Status == NodeStatusRevoked {
		return JudgeNode{}, ErrConflict
	}

	_, err = tx.Exec(ctx, `
		UPDATE judge_nodes
		SET status = $2, updated_at = $3
		WHERE id = $1
	`, nodeID, newStatus, now)
	if err != nil {
		return JudgeNode{}, fmt.Errorf("update judge_node status: %w", err)
	}
	n.Status = newStatus
	n.UpdatedAt = now
	return n, nil
}

// RevokeTx marks a Judge Node revoked inside a transaction (idempotent if already revoked).
func (s *NodeStore) RevokeTx(ctx context.Context, tx pgx.Tx, nodeID uuid.UUID, now time.Time) (JudgeNode, error) {
	var n JudgeNode
	err := tx.QueryRow(ctx, `
		SELECT id, name, credential_hash, status, capabilities_json, plugins_json, pool_capacity_json,
		       last_seen_at, revoked_at, created_at, updated_at
		FROM judge_nodes
		WHERE id = $1
		FOR UPDATE
	`, nodeID).Scan(
		&n.ID, &n.Name, &n.CredentialHash, &n.Status, &n.CapabilitiesJSON, &n.PluginsJSON,
		&n.PoolCapacityJSON, &n.LastSeenAt, &n.RevokedAt, &n.CreatedAt, &n.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return JudgeNode{}, ErrNotFound
	}
	if err != nil {
		return JudgeNode{}, fmt.Errorf("lock judge_node for revoke: %w", err)
	}
	if n.Status == NodeStatusRevoked {
		return n, nil
	}

	_, err = tx.Exec(ctx, `
		UPDATE judge_nodes
		SET status = 'revoked', revoked_at = $2, updated_at = $2
		WHERE id = $1
	`, nodeID, now)
	if err != nil {
		return JudgeNode{}, fmt.Errorf("revoke judge_node: %w", err)
	}
	n.Status = NodeStatusRevoked
	n.RevokedAt = &now
	n.UpdatedAt = now
	return n, nil
}
