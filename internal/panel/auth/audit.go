package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/redact"
	"simulsys/internal/shared/uuidv7"
)

// Audit actions shared by control-plane services.
const (
	AuditActionUserDeactivated                 = "user.deactivated"
	AuditActionUserReactivated                 = "user.reactivated"
	AuditActionUserGlobalRoleChanged           = "user.global_role_changed"
	AuditActionUserBatchImported               = "user.batch_imported"
	AuditActionSettingsUpdated                 = "settings.updated"
	AuditActionNodeEnrollmentTokenCreated      = "node.enrollment_token_created"
	AuditActionNodeEnrolled                    = "node.enrolled"
	AuditActionNodeDrainingSet                 = "node.draining_set"
	AuditActionNodeCredentialRevoked           = "node.credential_revoked"
	AuditActionPluginRegistered                = "plugin.registered"
	AuditActionPluginEnabled                   = "plugin.enabled"
	AuditActionPluginDisabled                  = "plugin.disabled"
	AuditActionPluginUninstalled               = "plugin.uninstalled"
	AuditActionProblemMaintainerGranted        = "problem.maintainer_granted"
	AuditActionProblemMaintainerRevoked        = "problem.maintainer_revoked"
	AuditActionProblemRevisionPublished        = "problem.revision_published"
	AuditActionProblemRevisionArchived         = "problem.revision_archived"
	AuditActionProblemDatasetDownloaded        = "problem.dataset_downloaded"
	AuditActionProblemDraftDeleted             = "problem.draft_deleted"
	AuditActionProblemDraftReverted            = "problem.draft_reverted"
	AuditActionProblemGroupCreated             = "problem_group.created"
	AuditActionProblemGroupMembersUpdated      = "problem_group.members_updated"
	AuditActionProblemGroupInlineMemberCreated = "problem_group.inline_member_created"
	AuditActionProblemGroupMemberPromoted      = "problem_group.member_promoted"
	AuditActionProblemGroupMembersSynced       = "problem_group.members_synced"
	AuditActionEvaluationCanceled              = "evaluation.canceled"
	AuditActionReviewRecordCreated             = "review_record.created"
	AuditActionEvaluationRejudgeRequested      = "evaluation.rejudge_requested"
	AuditActionRejudgeBatchCreated             = "rejudge_batch.created"
	AuditActionAssessmentMemberRoleGranted     = "assessment.member_role_granted"
	AuditActionAssessmentMemberRoleRevoked     = "assessment.member_role_revoked"
)

// AuditEntry describes a high-privilege control-plane or sensitive data-access event.
type AuditEntry struct {
	ActorUserID *uuid.UUID
	ActorType   string
	Action      string
	TargetType  string
	TargetID    string
	Metadata    map[string]any
	IPAddress   string
}

// AuditService appends, queries and exports immutable audit records.
type AuditService struct {
	store *store.AuditStore
	clk   clock.Clock
}

func NewAuditService(pool *pgxpool.Pool, clk clock.Clock) *AuditService {
	if clk == nil {
		clk = clock.NewReal()
	}
	return &AuditService{
		store: store.NewAuditStore(pool),
		clk:   clk,
	}
}

// ActorFromPrincipal populates ActorUserID and ActorType on an AuditEntry from a Principal.
func ActorFromPrincipal(p *Principal) (actorUserID *uuid.UUID, actorType string) {
	if p == nil {
		return nil, store.AuditActorSystem
	}
	switch p.Type {
	case PrincipalHumanSession:
		id := p.User.ID
		return &id, store.AuditActorHumanSession
	case PrincipalPersonalAPIToken:
		id := p.User.ID
		return &id, store.AuditActorAPIToken
	case PrincipalNode:
		return nil, store.AuditActorNode
	default:
		return nil, store.AuditActorSystem
	}
}

// ErrAuditServiceUnavailable is returned when a mandatory Audit Log write cannot run because AuditService is nil.
var ErrAuditServiceUnavailable = errors.New("audit service unavailable")

// Record appends an immutable audit log entry outside a caller transaction.
func (s *AuditService) Record(ctx context.Context, entry AuditEntry) error {
	if s == nil {
		return ErrAuditServiceUnavailable
	}
	rec, err := s.buildRecord(entry)
	if err != nil {
		return err
	}
	return s.store.Insert(ctx, rec)
}

// RecordTx appends an immutable audit log entry inside an existing PostgreSQL transaction.
func (s *AuditService) RecordTx(ctx context.Context, tx pgx.Tx, entry AuditEntry) error {
	if s == nil {
		return ErrAuditServiceUnavailable
	}
	rec, err := s.buildRecord(entry)
	if err != nil {
		return err
	}
	return s.store.InsertTx(ctx, tx, rec)
}

// Query retrieves immutable audit logs matching the given filter.
func (s *AuditService) Query(ctx context.Context, filter store.AuditQueryFilter) ([]store.AuditLog, error) {
	return s.store.Query(ctx, filter)
}

func (s *AuditService) buildRecord(entry AuditEntry) (store.AuditLog, error) {
	actorType := strings.TrimSpace(entry.ActorType)
	if actorType == "" {
		actorType = store.AuditActorSystem
	}
	sanitized := redact.Map(entry.Metadata)
	metaJSON, err := json.Marshal(sanitized)
	if err != nil {
		return store.AuditLog{}, fmt.Errorf("marshal audit metadata: %w", err)
	}
	now := s.clk.Now().UTC()
	var ipPtr *string
	if ip := strings.TrimSpace(entry.IPAddress); ip != "" {
		ipPtr = &ip
	}
	return store.AuditLog{
		ID:           uuidv7.NewAt(now),
		ActorUserID:  entry.ActorUserID,
		ActorType:    actorType,
		Action:       strings.TrimSpace(entry.Action),
		TargetType:   strings.TrimSpace(entry.TargetType),
		TargetID:     strings.TrimSpace(entry.TargetID),
		MetadataJSON: metaJSON,
		IPAddress:    ipPtr,
		CreatedAt:    now,
	}, nil
}
