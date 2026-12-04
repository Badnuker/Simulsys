package controlplane

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/uuidv7"
)

const (
	EnrollmentTokenPrefix = "sim_enroll_"

	DefaultEnrollmentTokenTTL = 15 * time.Minute
	MaxEnrollmentTokenTTL     = 15 * time.Minute

	DefaultLeaseTTL          = 30 * time.Second
	DefaultHeartbeatInterval = 5 * time.Second
)

var (
	ErrInvalidInput = errors.New("invalid node control input")
	ErrNodeNotFound = errors.New("judge node not found")
	ErrNodeRevoked  = errors.New("judge node is revoked")
)

// IssuedEnrollmentToken returns metadata + one-time plaintext Enrollment Token.
type IssuedEnrollmentToken struct {
	Token    store.NodeEnrollmentToken
	RawToken string
}

// Service implements Panel's NodeControlService gRPC server, Enrollment Token lifecycle,
// Node Credential authentication, and live in-memory Judge Node session hub.
type Service struct {
	simulsysv1.UnimplementedNodeControlServiceServer

	pool     *pgxpool.Pool
	nodes    *store.NodeStore
	auditSvc *auth.AuditService
	clk      clock.Clock
	hub      *nodeHub
}

func NewService(pool *pgxpool.Pool, auditSvc *auth.AuditService, clk clock.Clock) *Service {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &Service{
		pool:     pool,
		nodes:    store.NewNodeStore(pool),
		auditSvc: auditSvc,
		clk:      clk,
		hub:      newNodeHub(),
	}
}

// IssueEnrollmentToken creates a single-use short-lived Enrollment Token (default & max 15m)
// and appends an Audit Log record without storing plaintext secrets.
func (s *Service) IssueEnrollmentToken(ctx context.Context, actor *auth.Principal, note string, ttl time.Duration, ip string) (*IssuedEnrollmentToken, error) {
	if ttl == 0 {
		ttl = DefaultEnrollmentTokenTTL
	}
	if ttl < 0 || ttl > MaxEnrollmentTokenTTL {
		return nil, fmt.Errorf("%w: ttl must be between 1s and %s", ErrInvalidInput, MaxEnrollmentTokenTTL)
	}

	secret, err := randomSecret(32)
	if err != nil {
		return nil, fmt.Errorf("generate enrollment token: %w", err)
	}
	rawToken := EnrollmentTokenPrefix + secret
	hashBytes := sha256Bytes(rawToken)
	now := s.clk.Now().UTC()
	expiresAt := now.Add(ttl)

	actorID, actorType := auth.ActorFromPrincipal(actor)
	tok := store.NodeEnrollmentToken{
		ID:          uuidv7.NewAt(now),
		TokenHash:   hashBytes,
		Note:        strings.TrimSpace(note),
		IsBootstrap: false,
		CreatedBy:   actorID,
		ExpiresAt:   expiresAt,
		CreatedAt:   now,
	}

	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := s.nodes.CreateEnrollmentTokenTx(ctx, tx, tok); err != nil {
			return err
		}
		if s.auditSvc != nil {
			if err := s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
				ActorUserID: actorID,
				ActorType:   actorType,
				Action:      auth.AuditActionNodeEnrollmentTokenCreated,
				TargetType:  "node_enrollment_token",
				TargetID:    tok.ID.String(),
				Metadata: map[string]any{
					"note":         tok.Note,
					"is_bootstrap": false,
					"expires_at":   tok.ExpiresAt.Format(time.RFC3339),
				},
				IPAddress: ip,
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	return &IssuedEnrollmentToken{
		Token:    tok,
		RawToken: rawToken,
	}, nil
}

// EnsureBootstrapEnrollmentToken idempotently seeds a one-time single-node bootstrap Enrollment Token
// on first startup (only when no bootstrap token and no judge_nodes exist yet).
func (s *Service) EnsureBootstrapEnrollmentToken(ctx context.Context, rawToken string) (bool, error) {
	rawToken = strings.TrimSpace(rawToken)
	if rawToken == "" {
		return false, nil
	}
	if !strings.HasPrefix(rawToken, EnrollmentTokenPrefix) {
		return false, fmt.Errorf("%w: bootstrap enrollment token must start with %s", ErrInvalidInput, EnrollmentTokenPrefix)
	}

	now := s.clk.Now().UTC()
	created := false
	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		alreadyInitialized, err := s.nodes.HasAnyBootstrapTokenOrNodeTx(ctx, tx)
		if err != nil {
			return err
		}
		if alreadyInitialized {
			return nil
		}

		tok := store.NodeEnrollmentToken{
			ID:          uuidv7.NewAt(now),
			TokenHash:   sha256Bytes(rawToken),
			Note:        "bootstrap single-node enrollment token",
			IsBootstrap: true,
			ExpiresAt:   now.Add(DefaultEnrollmentTokenTTL),
			CreatedAt:   now,
		}
		if err := s.nodes.CreateEnrollmentTokenTx(ctx, tx, tok); err != nil {
			return err
		}
		if s.auditSvc != nil {
			if err := s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
				ActorType:  store.AuditActorSystem,
				Action:     auth.AuditActionNodeEnrollmentTokenCreated,
				TargetType: "node_enrollment_token",
				TargetID:   tok.ID.String(),
				Metadata: map[string]any{
					"note":         tok.Note,
					"is_bootstrap": true,
					"expires_at":   tok.ExpiresAt.Format(time.RFC3339),
				},
			}); err != nil {
				return err
			}
		}
		created = true
		return nil
	})
	return created, err
}

// AuthenticateNode implements auth.NodeAuthenticator by verifying a sim_node_* Node Credential
// against its stored SHA-256 hash and rejecting revoked nodes.
func (s *Service) AuthenticateNode(ctx context.Context, rawCredential string) (*auth.Principal, error) {
	if !strings.HasPrefix(rawCredential, auth.NodeCredentialPrefix) {
		return nil, auth.ErrTokenInvalid
	}
	node, err := s.nodes.GetActiveOrDrainingByCredentialHash(ctx, sha256Bytes(rawCredential))
	if errors.Is(err, store.ErrNotFound) {
		return nil, auth.ErrTokenInvalid
	}
	if err != nil {
		return nil, err
	}
	return &auth.Principal{
		Type:     auth.PrincipalNode,
		NodeID:   node.ID,
		NodeName: node.Name,
	}, nil
}

// Enroll exchanges a single-use, unexpired Enrollment Token for a persistent Node Credential.
func (s *Service) Enroll(ctx context.Context, req *simulsysv1.EnrollRequest) (*simulsysv1.EnrollResponse, error) {
	if req == nil || strings.TrimSpace(req.GetEnrollmentToken()) == "" {
		return nil, status.Error(codes.Unauthenticated, "missing enrollment token")
	}

	rawEnroll := strings.TrimSpace(req.GetEnrollmentToken())
	enrollHash := sha256Bytes(rawEnroll)

	credSecret, err := randomSecret(32)
	if err != nil {
		return nil, status.Error(codes.Internal, "failed to generate node credential")
	}
	rawCred := auth.NodeCredentialPrefix + credSecret
	credHash := sha256Bytes(rawCred)

	now := s.clk.Now().UTC()
	nodeID := uuidv7.NewAt(now)
	nodeName := strings.TrimSpace(req.GetNodeName())
	if nodeName == "" {
		nodeName = strings.TrimSpace(req.GetHostname())
	}
	if nodeName == "" {
		nodeName = "node-" + nodeID.String()[:8]
	}

	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		tok, err := s.nodes.LockValidEnrollmentTokenForUpdateTx(ctx, tx, enrollHash, now)
		if err != nil {
			return err
		}

		node := store.JudgeNode{
			ID:             nodeID,
			Name:           nodeName,
			CredentialHash: credHash,
			Status:         store.NodeStatusActive,
			CreatedAt:      now,
			UpdatedAt:      now,
		}
		if err := s.nodes.CreateNodeTx(ctx, tx, node); err != nil {
			return err
		}
		if err := s.nodes.MarkEnrollmentTokenConsumedTx(ctx, tx, tok.ID, nodeID, now); err != nil {
			return err
		}
		if s.auditSvc != nil {
			if err := s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
				ActorType:  store.AuditActorNode,
				Action:     auth.AuditActionNodeEnrolled,
				TargetType: "judge_node",
				TargetID:   nodeID.String(),
				Metadata: map[string]any{
					"node_name":           nodeName,
					"host_arch":           strings.TrimSpace(req.GetHostArch()),
					"hostname":            strings.TrimSpace(req.GetHostname()),
					"enrollment_token_id": tok.ID.String(),
					"is_bootstrap":        tok.IsBootstrap,
				},
			}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return nil, status.Error(codes.Unauthenticated, "invalid, expired, or already used enrollment token")
		}
		return nil, status.Errorf(codes.Internal, "enroll node failed: %v", err)
	}

	return &simulsysv1.EnrollResponse{
		NodeId:         nodeID.String(),
		NodeCredential: rawCred,
	}, nil
}

func randomSecret(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(buf), nil
}

func sha256Bytes(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

var _ auth.NodeAuthenticator = (*Service)(nil)
var _ simulsysv1.NodeControlServiceServer = (*Service)(nil)
var _ = uuid.Nil
