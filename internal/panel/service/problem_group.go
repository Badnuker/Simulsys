package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/builtinmanifests"
	"simulsys/internal/shared/uuidv7"
)

// ErrProblemKindImmutable is returned when a caller tries to change a Problem's container kind after creation.
var ErrProblemKindImmutable = errors.New("problem kind is immutable after creation")

// GroupPluginCount summarizes how many members in a Problem Group belong to a given Problem Plugin.
type GroupPluginCount struct {
	PluginID string `json:"plugin_id"`
	Count    int    `json:"count"`
}

// GroupSummaryView provides lightweight composition metadata for Problem Group list rows and headers.
type GroupSummaryView struct {
	MemberCount     int                `json:"member_count"`
	TotalPoints     float64            `json:"total_points"`
	PluginBreakdown []GroupPluginCount `json:"plugin_breakdown"`
}

// GroupMemberUpstreamDiff provides a concise pinned-vs-latest comparison for a library member
// that has an upstream revision update available.
type GroupMemberUpstreamDiff struct {
	PinnedTitle       string `json:"pinned_title"`
	LatestTitle       string `json:"latest_title"`
	PinnedStatementMD string `json:"pinned_statement_md"`
	LatestStatementMD string `json:"latest_statement_md"`
	ConfigChanged     bool   `json:"config_changed"`
}

// GroupDraftMemberView exposes a mutable draft member with hydrated source metadata and upstream revision info.
type GroupDraftMemberView struct {
	MemberID               string                   `json:"member_id"`
	Ordinal                int                      `json:"ordinal"`
	Points                 float64                  `json:"points"`
	SourceProblemID        uuid.UUID                `json:"source_problem_id"`
	SourceSlug             *string                  `json:"source_slug,omitempty"`
	SourceTitle            string                   `json:"source_title"`
	SourceStatementMD      string                   `json:"source_statement_md,omitempty"`
	SourceDraftConfig      json.RawMessage          `json:"source_draft_config,omitempty"`
	SourcePublicConfig     json.RawMessage          `json:"source_public_config,omitempty"`
	SourceDraftVersion     int64                    `json:"source_draft_version,omitempty"`
	SourceVisibility       string                   `json:"source_visibility"`
	SourceVisibilityScope  string                   `json:"source_visibility_scope"`
	SourcePluginID         string                   `json:"source_plugin_id"`
	SourcePluginVersion    string                   `json:"source_plugin_version"`
	PinnedSourceRevisionID *uuid.UUID               `json:"pinned_source_revision_id,omitempty"`
	PinnedRevisionNo       int                      `json:"pinned_revision_no"`
	PinnedRevisionTitle    string                   `json:"pinned_revision_title,omitempty"`
	LatestSourceRevisionID *uuid.UUID               `json:"latest_source_revision_id,omitempty"`
	LatestRevisionNo       *int                     `json:"latest_revision_no,omitempty"`
	LatestRevisionTitle    string                   `json:"latest_revision_title,omitempty"`
	HasUpstreamUpdate      bool                     `json:"has_upstream_update"`
	UpstreamChanges        []string                 `json:"upstream_changes,omitempty"`
	UpstreamDiff           *GroupMemberUpstreamDiff `json:"upstream_diff,omitempty"`
	NeedsInlinePublish     bool                     `json:"needs_inline_publish"`
}

// GroupRevisionMemberAuthorView exposes a frozen member snapshot inside a published Problem Group Revision to authors.
type GroupRevisionMemberAuthorView struct {
	MemberID               string    `json:"member_id"`
	Ordinal                int       `json:"ordinal"`
	Points                 float64   `json:"points"`
	ChildProblemID         uuid.UUID `json:"child_problem_id"`
	ChildProblemRevisionID uuid.UUID `json:"child_problem_revision_id"`
	ChildRevisionNo        int       `json:"child_revision_no"`
	Title                  string    `json:"title"`
	PluginID               string    `json:"plugin_id"`
	PluginVersion          string    `json:"plugin_version"`
}

// GroupRevisionMemberPublicView exposes a frozen member's x-student-visible projected view within an authorized
// Problem Group or Assessment context without leaking private configs, answer keys, or explanations.
type GroupRevisionMemberPublicView struct {
	MemberID               string          `json:"member_id"`
	Ordinal                int             `json:"ordinal"`
	Points                 float64         `json:"points"`
	ChildProblemID         uuid.UUID       `json:"child_problem_id"`
	ChildProblemRevisionID uuid.UUID       `json:"child_problem_revision_id"`
	ChildRevisionNo        int             `json:"child_revision_no"`
	Title                  string          `json:"title"`
	StatementMD            string          `json:"statement_md"`
	PluginID               string          `json:"plugin_id"`
	PluginVersion          string          `json:"plugin_version"`
	PublicProblemConfig    json.RawMessage `json:"public_problem_config"`
	ProblemConfig          json.RawMessage `json:"problem_config,omitempty"`
	DefaultScoring         json.RawMessage `json:"default_scoring"`
}

// GroupMemberInput describes a single member entry in a Problem Group draft mutation request.
type GroupMemberInput struct {
	MemberID               string     `json:"member_id"`
	SourceProblemID        uuid.UUID  `json:"source_problem_id"`
	PinnedSourceRevisionID *uuid.UUID `json:"pinned_source_revision_id,omitempty"`
	Points                 float64    `json:"points"`
}

// ReplaceGroupMembersInput replaces the ordered draft member list of a Problem Group with optimistic locking.
type ReplaceGroupMembersInput struct {
	ExpectedDraftVersion *int64             `json:"expected_draft_version,omitempty"`
	Members              []GroupMemberInput `json:"members"`
}

// CreateInlineGroupMemberItem describes a single inline group_private Problem to create and attach to a Problem Group.
type CreateInlineGroupMemberItem struct {
	MemberID      string          `json:"member_id,omitempty"`
	Title         string          `json:"title"`
	StatementMD   string          `json:"statement_md"`
	PluginID      string          `json:"plugin_id"`
	PluginVersion string          `json:"plugin_version"`
	DraftConfig   json.RawMessage `json:"draft_config,omitempty"`
	Points        float64         `json:"points"`
}

// CreateInlineGroupMembersInput creates one or more inline group_private members atomically.
type CreateInlineGroupMembersInput struct {
	ExpectedDraftVersion *int64                        `json:"expected_draft_version,omitempty"`
	Items                []CreateInlineGroupMemberItem `json:"items"`
}

// CreateInlineGroupMembersResult returns the updated Problem Group view and the created member IDs.
type CreateInlineGroupMembersResult struct {
	Problem          ProblemAuthoringView `json:"problem"`
	CreatedMemberIDs []string             `json:"created_member_ids"`
}

// PromoteGroupMemberInput configures promoting an inline group_private member to a standalone library Problem.
type PromoteGroupMemberInput struct {
	ExpectedDraftVersion *int64  `json:"expected_draft_version,omitempty"`
	Visibility           string  `json:"visibility,omitempty"`
	Slug                 *string `json:"slug,omitempty"`
	Title                *string `json:"title,omitempty"`
}

// PromoteGroupMemberResult returns both the updated Problem Group and the promoted standalone library Problem.
type PromoteGroupMemberResult struct {
	Problem         ProblemAuthoringView `json:"problem"`
	PromotedProblem ProblemAuthoringView `json:"promoted_problem"`
}

// SyncGroupMembersInput syncs one or more (or all, when MemberIDs is empty) library members to their latest revisions.
type SyncGroupMembersInput struct {
	ExpectedDraftVersion *int64   `json:"expected_draft_version,omitempty"`
	MemberIDs            []string `json:"member_ids,omitempty"`
}

// SyncGroupMembersResult returns the updated Problem Group view and how many members were synced.
type SyncGroupMembersResult struct {
	Problem     ProblemAuthoringView `json:"problem"`
	SyncedCount int                  `json:"synced_count"`
}

// ReplaceGroupDraftMembers atomically replaces the ordered member list of a Problem Group draft,
// validating no nesting, source read/maintain authorization, published atomic revisions, positive points,
// draft_version optimistic concurrency, and Fail-Closed Audit Log persistence.
func (s *ProblemService) ReplaceGroupDraftMembers(
	ctx context.Context,
	actor *auth.Principal,
	groupID uuid.UUID,
	in ReplaceGroupMembersInput,
	ip string,
) (ProblemAuthoringView, error) {
	if err := s.authorizeProblemWrite(ctx, actor, groupID); err != nil {
		return ProblemAuthoringView{}, err
	}
	if s.auditSvc == nil {
		return ProblemAuthoringView{}, auth.ErrAuditServiceUnavailable
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	var updated store.Problem

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.problems.GetProblemForUpdateTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		if cur.ProblemKind != store.ProblemKindGroup {
			return fmt.Errorf("%w: target problem is not a problem group", ErrInvalidInput)
		}
		if in.ExpectedDraftVersion != nil && cur.DraftVersion != *in.ExpectedDraftVersion {
			return ErrDraftVersionConflict
		}

		draftMembers, err := s.validateGroupMembersTx(ctx, tx, actor, groupID, in.Members)
		if err != nil {
			return err
		}
		if err := s.problems.ReplaceGroupDraftMembersTx(ctx, tx, groupID, draftMembers); err != nil {
			return err
		}
		updated, err = s.problems.BumpDraftVersionTx(ctx, tx, groupID, now)
		if err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemGroupMembersUpdated,
			TargetType:  "problem",
			TargetID:    groupID.String(),
			Metadata: map[string]any{
				"problem_id":    groupID.String(),
				"member_count":  len(draftMembers),
				"draft_version": updated.DraftVersion,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ProblemAuthoringView{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return ProblemAuthoringView{}, ErrConflict
		}
		return ProblemAuthoringView{}, err
	}

	return s.hydrateProblemAuthoringView(ctx, updated, true)
}

// AppendGroupDraftMembers appends one or more atomic Problems to the end of a Problem Group draft.
func (s *ProblemService) AppendGroupDraftMembers(
	ctx context.Context,
	actor *auth.Principal,
	groupID uuid.UUID,
	in ReplaceGroupMembersInput,
	ip string,
) (ProblemAuthoringView, error) {
	if err := s.authorizeProblemWrite(ctx, actor, groupID); err != nil {
		return ProblemAuthoringView{}, err
	}
	if s.auditSvc == nil {
		return ProblemAuthoringView{}, auth.ErrAuditServiceUnavailable
	}
	if len(in.Members) == 0 {
		return ProblemAuthoringView{}, fmt.Errorf("%w: members must not be empty", ErrInvalidInput)
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	var updated store.Problem

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.problems.GetProblemForUpdateTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		if cur.ProblemKind != store.ProblemKindGroup {
			return fmt.Errorf("%w: target problem is not a problem group", ErrInvalidInput)
		}
		if in.ExpectedDraftVersion != nil && cur.DraftVersion != *in.ExpectedDraftVersion {
			return ErrDraftVersionConflict
		}

		existing, err := s.problems.ListGroupDraftMembersTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		combined := make([]GroupMemberInput, 0, len(existing)+len(in.Members))
		for _, m := range existing {
			combined = append(combined, GroupMemberInput{
				MemberID:               m.MemberID,
				SourceProblemID:        m.SourceProblemID,
				PinnedSourceRevisionID: m.PinnedSourceRevisionID,
				Points:                 m.Points,
			})
		}
		combined = append(combined, in.Members...)

		draftMembers, err := s.validateGroupMembersTx(ctx, tx, actor, groupID, combined)
		if err != nil {
			return err
		}
		if err := s.problems.ReplaceGroupDraftMembersTx(ctx, tx, groupID, draftMembers); err != nil {
			return err
		}
		updated, err = s.problems.BumpDraftVersionTx(ctx, tx, groupID, now)
		if err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemGroupMembersUpdated,
			TargetType:  "problem",
			TargetID:    groupID.String(),
			Metadata: map[string]any{
				"problem_id":    groupID.String(),
				"member_count":  len(draftMembers),
				"appended":      len(in.Members),
				"draft_version": updated.DraftVersion,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ProblemAuthoringView{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return ProblemAuthoringView{}, ErrConflict
		}
		return ProblemAuthoringView{}, err
	}

	return s.hydrateProblemAuthoringView(ctx, updated, true)
}

func (s *ProblemService) validateGroupMembersTx(
	ctx context.Context,
	tx pgx.Tx,
	actor *auth.Principal,
	groupID uuid.UUID,
	inputs []GroupMemberInput,
) ([]store.ProblemGroupDraftMember, error) {
	now := s.clk.Now().UTC()
	seenIDs := make(map[string]struct{}, len(inputs))
	out := make([]store.ProblemGroupDraftMember, 0, len(inputs))

	for idx, item := range inputs {
		if math.IsNaN(item.Points) || math.IsInf(item.Points, 0) || item.Points <= 0 {
			return nil, fmt.Errorf("%w: member %d points must be a positive number", ErrInvalidInput, idx+1)
		}
		if item.SourceProblemID == uuid.Nil {
			return nil, fmt.Errorf("%w: member %d source_problem_id is required", ErrInvalidInput, idx+1)
		}
		if item.SourceProblemID == groupID {
			return nil, fmt.Errorf("%w: cannot nest a problem group inside itself", ErrInvalidInput)
		}

		memberID := strings.TrimSpace(item.MemberID)
		if memberID == "" {
			memberID = "m_" + uuidv7.NewAt(now).String()
		}
		if len(memberID) > 64 {
			return nil, fmt.Errorf("%w: member_id exceeds 64 characters", ErrInvalidInput)
		}
		if _, dup := seenIDs[memberID]; dup {
			return nil, fmt.Errorf("%w: duplicate member_id %q", ErrInvalidInput, memberID)
		}
		seenIDs[memberID] = struct{}{}

		srcProb, srcRev, err := s.resolveGroupSourceRevisionTx(ctx, tx, actor, groupID, item.SourceProblemID, item.PinnedSourceRevisionID, true)
		if err != nil {
			return nil, err
		}
		var pinnedRevID *uuid.UUID
		if srcRev != nil {
			revID := srcRev.ID
			pinnedRevID = &revID
		}
		out = append(out, store.ProblemGroupDraftMember{
			GroupProblemID:         groupID,
			MemberID:               memberID,
			Ordinal:                idx + 1,
			Points:                 item.Points,
			SourceProblemID:        srcProb.ID,
			PinnedSourceRevisionID: pinnedRevID,
			CreatedAt:              now,
			UpdatedAt:              now,
		})
	}
	return out, nil
}

func isOwnedGroupPrivate(prob store.Problem, groupID uuid.UUID) bool {
	return prob.VisibilityScope == store.ProblemVisibilityScopeGroupPrivate &&
		prob.OwnerGroupID != nil &&
		*prob.OwnerGroupID == groupID
}

func (s *ProblemService) resolveGroupSourceRevisionTx(
	ctx context.Context,
	tx pgx.Tx,
	actor *auth.Principal,
	groupID uuid.UUID,
	sourceProblemID uuid.UUID,
	requestedRevisionID *uuid.UUID,
	allowUnpublishedOwnedInline bool,
) (store.Problem, *store.ProblemRevision, error) {
	srcProb, err := s.problems.GetProblemForUpdateTx(ctx, tx, sourceProblemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Problem{}, nil, fmt.Errorf("%w: source problem %s not found", ErrInvalidInput, sourceProblemID)
		}
		return store.Problem{}, nil, err
	}
	if srcProb.ProblemKind != store.ProblemKindAtomic {
		return store.Problem{}, nil, fmt.Errorf("%w: cannot nest problem group %s inside another problem group", ErrInvalidInput, srcProb.ID)
	}
	if srcProb.VisibilityScope == store.ProblemVisibilityScopeGroupPrivate && (srcProb.OwnerGroupID == nil || *srcProb.OwnerGroupID != groupID) {
		return store.Problem{}, nil, ErrForbidden
	}
	if srcProb.Visibility != store.ProblemVisibilityPublic && actor.User.GlobalRole != rbac.RoleAdmin {
		isMaint, err := s.problems.IsMaintainerTx(ctx, tx, srcProb.ID, actor.User.ID)
		if err != nil {
			return store.Problem{}, nil, err
		}
		if !isMaint && isOwnedGroupPrivate(srcProb, groupID) {
			isMaint, err = s.problems.IsMaintainerTx(ctx, tx, groupID, actor.User.ID)
			if err != nil {
				return store.Problem{}, nil, err
			}
		}
		if !isMaint {
			return store.Problem{}, nil, ErrForbidden
		}
	}

	revID := requestedRevisionID
	if revID == nil {
		revID = srcProb.LatestRevisionID
	}
	if revID == nil {
		if allowUnpublishedOwnedInline && isOwnedGroupPrivate(srcProb, groupID) {
			return srcProb, nil, nil
		}
		return store.Problem{}, nil, fmt.Errorf("%w: source problem %s has no published revision", ErrInvalidInput, srcProb.ID)
	}
	rev, err := s.problems.GetRevisionForUpdateTx(ctx, tx, srcProb.ID, *revID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Problem{}, nil, fmt.Errorf("%w: source revision %s not found on problem %s", ErrInvalidInput, *revID, srcProb.ID)
		}
		return store.Problem{}, nil, err
	}
	if rev.ArchivedAt != nil {
		return store.Problem{}, nil, fmt.Errorf("%w: source revision %s is archived", ErrInvalidInput, rev.ID)
	}
	return srcProb, &rev, nil
}

// CreateInlineGroupMembers atomically creates one or more group_private atomic Problems for
// declaratively eligible lightweight native plugins and appends them to the Problem Group draft.
func (s *ProblemService) CreateInlineGroupMembers(
	ctx context.Context,
	actor *auth.Principal,
	groupID uuid.UUID,
	in CreateInlineGroupMembersInput,
	ip string,
) (CreateInlineGroupMembersResult, error) {
	if err := s.authorizeProblemWrite(ctx, actor, groupID); err != nil {
		return CreateInlineGroupMembersResult{}, err
	}
	if s.auditSvc == nil {
		return CreateInlineGroupMembersResult{}, auth.ErrAuditServiceUnavailable
	}
	if len(in.Items) == 0 {
		return CreateInlineGroupMembersResult{}, fmt.Errorf("%w: items must not be empty", ErrInvalidInput)
	}

	type preparedItem struct {
		memberID      string
		title         string
		statementMD   string
		pluginID      string
		pluginVersion string
		draftConfig   []byte
		points        float64
	}

	now := s.clk.Now().UTC()
	prepared := make([]preparedItem, 0, len(in.Items))
	seenNewIDs := make(map[string]struct{}, len(in.Items))
	for idx, item := range in.Items {
		if math.IsNaN(item.Points) || math.IsInf(item.Points, 0) || item.Points <= 0 {
			return CreateInlineGroupMembersResult{}, fmt.Errorf("%w: item %d points must be a positive number", ErrInvalidInput, idx+1)
		}
		pluginRec, manifest, err := s.requireEnabledPlugin(ctx, item.PluginID, item.PluginVersion)
		if err != nil {
			return CreateInlineGroupMembersResult{}, err
		}
		if !manifest.SupportsInlineGroupAuthoring() {
			return CreateInlineGroupMembersResult{}, fmt.Errorf("%w: plugin %s@%s does not support inline group authoring", ErrInvalidInput, pluginRec.PluginID, pluginRec.Version)
		}

		draftCfg := initialDraftConfig(item.DraftConfig, manifest.DefaultTemplate)
		if err := validateDraftConfig(draftCfg); err != nil {
			return CreateInlineGroupMembersResult{}, err
		}

		memberID := strings.TrimSpace(item.MemberID)
		if memberID == "" {
			memberID = "m_" + uuidv7.NewAt(now).String()
		}
		if len(memberID) > 64 {
			return CreateInlineGroupMembersResult{}, fmt.Errorf("%w: member_id exceeds 64 characters", ErrInvalidInput)
		}
		if _, dup := seenNewIDs[memberID]; dup {
			return CreateInlineGroupMembersResult{}, fmt.Errorf("%w: duplicate member_id %q", ErrInvalidInput, memberID)
		}
		seenNewIDs[memberID] = struct{}{}

		title := strings.TrimSpace(item.Title)
		if title == "" && !builtinmanifests.RequiresTitleAtPublish(pluginRec.PluginID) {
			title = "Untitled Inline Question"
		}
		prepared = append(prepared, preparedItem{
			memberID:      memberID,
			title:         title,
			statementMD:   item.StatementMD,
			pluginID:      pluginRec.PluginID,
			pluginVersion: pluginRec.Version,
			draftConfig:   draftCfg,
			points:        item.Points,
		})
	}

	actorID, actorType := auth.ActorFromPrincipal(actor)
	var (
		updatedGroup     store.Problem
		createdMemberIDs []string
	)

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.problems.GetProblemForUpdateTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		if cur.ProblemKind != store.ProblemKindGroup {
			return fmt.Errorf("%w: target problem is not a problem group", ErrInvalidInput)
		}
		if in.ExpectedDraftVersion != nil && cur.DraftVersion != *in.ExpectedDraftVersion {
			return ErrDraftVersionConflict
		}

		existing, err := s.problems.ListGroupDraftMembersTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		existingIDs := make(map[string]struct{}, len(existing))
		for _, m := range existing {
			existingIDs[m.MemberID] = struct{}{}
		}

		combined := make([]store.ProblemGroupDraftMember, 0, len(existing)+len(prepared))
		combined = append(combined, existing...)
		createdMemberIDs = make([]string, 0, len(prepared))
		createdProblemIDs := make([]string, 0, len(prepared))
		ownerGroupID := groupID
		grantedBy := actor.User.ID

		for _, item := range prepared {
			if _, dup := existingIDs[item.memberID]; dup {
				return fmt.Errorf("%w: duplicate member_id %q", ErrInvalidInput, item.memberID)
			}
			existingIDs[item.memberID] = struct{}{}

			childProb := store.Problem{
				ID:              uuidv7.NewAt(now),
				Title:           item.title,
				StatementMD:     item.statementMD,
				Visibility:      store.ProblemVisibilityPrivate,
				ProblemKind:     store.ProblemKindAtomic,
				VisibilityScope: store.ProblemVisibilityScopeGroupPrivate,
				OwnerGroupID:    &ownerGroupID,
				PluginID:        item.pluginID,
				PluginVersion:   item.pluginVersion,
				DraftConfigJSON: item.draftConfig,
				DraftVersion:    1,
				CreatedBy:       actor.User.ID,
				CreatedAt:       now,
				UpdatedAt:       now,
			}
			if err := s.problems.CreateProblemTx(ctx, tx, childProb); err != nil {
				return err
			}
			if err := s.syncDraftImages(ctx, tx, childProb); err != nil {
				return err
			}
			if err := s.problems.AddMaintainerTx(ctx, tx, store.ProblemMaintainer{
				ProblemID: childProb.ID,
				UserID:    actor.User.ID,
				GrantedBy: &grantedBy,
				CreatedAt: now,
			}); err != nil {
				return err
			}

			combined = append(combined, store.ProblemGroupDraftMember{
				GroupProblemID:         groupID,
				MemberID:               item.memberID,
				Ordinal:                len(combined) + 1,
				Points:                 item.points,
				SourceProblemID:        childProb.ID,
				PinnedSourceRevisionID: nil,
				CreatedAt:              now,
				UpdatedAt:              now,
			})
			createdMemberIDs = append(createdMemberIDs, item.memberID)
			createdProblemIDs = append(createdProblemIDs, childProb.ID.String())
		}

		if err := s.problems.ReplaceGroupDraftMembersTx(ctx, tx, groupID, combined); err != nil {
			return err
		}
		updatedGroup, err = s.problems.BumpDraftVersionTx(ctx, tx, groupID, now)
		if err != nil {
			return err
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemGroupInlineMemberCreated,
			TargetType:  "problem",
			TargetID:    groupID.String(),
			Metadata: map[string]any{
				"problem_id":          groupID.String(),
				"created_count":       len(createdMemberIDs),
				"created_member_ids":  createdMemberIDs,
				"created_problem_ids": createdProblemIDs,
				"draft_version":       updatedGroup.DraftVersion,
			},
			IPAddress: ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return CreateInlineGroupMembersResult{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return CreateInlineGroupMembersResult{}, ErrConflict
		}
		return CreateInlineGroupMembersResult{}, err
	}

	view, err := s.hydrateProblemAuthoringView(ctx, updatedGroup, true)
	if err != nil {
		return CreateInlineGroupMembersResult{}, err
	}
	return CreateInlineGroupMembersResult{
		Problem:          view,
		CreatedMemberIDs: createdMemberIDs,
	}, nil
}

func (s *ProblemService) inlineMemberNeedsPublish(ctx context.Context, prob store.Problem) (bool, error) {
	if prob.LatestRevisionID == nil {
		return true, nil
	}
	latestRev, err := s.problems.GetRevision(ctx, *prob.LatestRevisionID)
	if err != nil {
		return false, err
	}
	return prob.Title != latestRev.Title ||
		prob.StatementMD != latestRev.StatementMD ||
		!jsonBytesEqual(prob.DraftConfigJSON, latestRev.ProblemConfigJSON), nil
}

func jsonBytesEqual(a, b []byte) bool {
	var va, vb any
	if err := json.Unmarshal(a, &va); err != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	if err := json.Unmarshal(b, &vb); err != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	na, err1 := json.Marshal(va)
	nb, err2 := json.Marshal(vb)
	if err1 != nil || err2 != nil {
		return bytes.Equal(bytes.TrimSpace(a), bytes.TrimSpace(b))
	}
	return bytes.Equal(na, nb)
}

func (s *ProblemService) publishProblemGroup(
	ctx context.Context,
	actor *auth.Principal,
	snapshot store.Problem,
	in PublishRevisionInput,
	ip string,
) (PublishRevisionResult, error) {
	// Step 1: Read draft members and snapshot any owned group_private inline members that need
	// ValidateProblem + publishing BEFORE opening the PostgreSQL write transaction.
	preDraftMembers, err := s.problems.ListGroupDraftMembers(ctx, snapshot.ID)
	if err != nil {
		return PublishRevisionResult{}, err
	}
	if len(preDraftMembers) == 0 {
		return PublishRevisionResult{}, fmt.Errorf("%w: problem group must contain at least one member before publishing", ErrInvalidInput)
	}

	type validatedInlineMember struct {
		memberID string
		prob     store.Problem
		manifest PluginManifest
		valRes   controlplane.ValidateProblemResult
	}
	validatedByProblemID := make(map[uuid.UUID]validatedInlineMember)
	validatedOrder := make([]uuid.UUID, 0)

	// Step 2: Validate every dirty/unpublished owned group_private inline member via Judge Node.
	// If ANY inline member fails validation, return immediately with ZERO DB writes (clean rollback).
	for _, dm := range preDraftMembers {
		srcProb, err := s.problems.GetProblem(ctx, dm.SourceProblemID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return PublishRevisionResult{}, fmt.Errorf("%w: source problem %s not found", ErrInvalidInput, dm.SourceProblemID)
			}
			return PublishRevisionResult{}, err
		}
		if !isOwnedGroupPrivate(srcProb, snapshot.ID) {
			continue
		}
		// A child edit does not advance the group's draft version. Never validate
		// a replacement for the draft the author reviewed in the group dialog.
		if in.ExpectedInlineVersions != nil && in.ExpectedInlineVersions[dm.MemberID] != srcProb.DraftVersion {
			return PublishRevisionResult{}, ErrDraftVersionConflict
		}
		if _, already := validatedByProblemID[srcProb.ID]; already {
			continue
		}
		needsPub, err := s.inlineMemberNeedsPublish(ctx, srcProb)
		if err != nil {
			return PublishRevisionResult{}, err
		}
		if !needsPub {
			continue
		}
		_, manifest, err := s.requireEnabledPlugin(ctx, srcProb.PluginID, srcProb.PluginVersion)
		if err != nil {
			return PublishRevisionResult{}, err
		}
		valRes, err := s.validateProblemOnNode(ctx, srcProb, manifest, in.Deadline)
		if err != nil {
			var cfgErr *ProblemConfigInvalidError
			if errors.As(err, &cfgErr) {
				return PublishRevisionResult{}, &ProblemConfigInvalidError{
					Message:     fmt.Sprintf("inline member %s (%s): %s", dm.MemberID, srcProb.Title, cfgErr.Message),
					Diagnostics: cfgErr.Diagnostics,
					Details: map[string]any{
						"member_id":  dm.MemberID,
						"problem_id": srcProb.ID.String(),
						"details":    cfgErr.Details,
					},
				}
			}
			return PublishRevisionResult{}, err
		}
		validatedByProblemID[srcProb.ID] = validatedInlineMember{
			memberID: dm.MemberID,
			prob:     srcProb,
			manifest: manifest,
			valRes:   valRes,
		}
		validatedOrder = append(validatedOrder, srcProb.ID)
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)

	var (
		createdRev    store.ProblemRevision
		frozenMembers []store.ProblemGroupRevisionMember
		result        PublishRevisionResult
	)

	// Step 3: Single atomic transaction publishing all validated inline children and freezing the group revision.
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		locked, err := s.problems.GetProblemForUpdateTx(ctx, tx, snapshot.ID)
		if err != nil {
			return err
		}
		if locked.DraftVersion != snapshot.DraftVersion {
			return ErrDraftVersionConflict
		}
		draftMembers, err := s.problems.ListGroupDraftMembersTx(ctx, tx, locked.ID)
		if err != nil {
			return err
		}
		if len(draftMembers) == 0 {
			return fmt.Errorf("%w: problem group must contain at least one member before publishing", ErrInvalidInput)
		}

		// Atomically publish each validated inline child problem inside this same transaction.
		publishedInlineRevByProbID := make(map[uuid.UUID]store.ProblemRevision, len(validatedOrder))
		for _, childID := range validatedOrder {
			v := validatedByProblemID[childID]
			childLocked, err := s.problems.GetProblemForUpdateTx(ctx, tx, childID)
			if err != nil {
				return err
			}
			if childLocked.DraftVersion != v.prob.DraftVersion {
				return ErrDraftVersionConflict
			}
			childNextRevNo, err := s.problems.NextRevisionNoTx(ctx, tx, childID)
			if err != nil {
				return err
			}
			childDefaultScoring := normalizeJSONObject(v.manifest.DefaultScoring)
			childRev := store.ProblemRevision{
				ID:                 uuidv7.NewAt(now),
				ProblemID:          childID,
				RevisionNo:         childNextRevNo,
				Title:              childLocked.Title,
				StatementMD:        childLocked.StatementMD,
				Visibility:         childLocked.Visibility,
				ProblemKind:        store.ProblemKindAtomic,
				PluginID:           childLocked.PluginID,
				PluginVersion:      childLocked.PluginVersion,
				ProblemConfigJSON:  append([]byte(nil), childLocked.DraftConfigJSON...),
				DatasetDigest:      childLocked.DraftDatasetDigest,
				DefaultScoringJSON: childDefaultScoring,
				PublishedBy:        actor.User.ID,
				CreatedAt:          now,
			}
			if err := s.createRevisionWithImages(ctx, tx, childRev, v.manifest); err != nil {
				return err
			}
			if err := s.problems.SetLatestRevisionTx(ctx, tx, childID, &childRev.ID, now); err != nil {
				return err
			}
			if err := s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
				ActorUserID: actorID,
				ActorType:   actorType,
				Action:      auth.AuditActionProblemRevisionPublished,
				TargetType:  "problem_revision",
				TargetID:    childRev.ID.String(),
				Metadata: map[string]any{
					"problem_id":            childID.String(),
					"owner_group_id":        locked.ID.String(),
					"visibility_scope":      store.ProblemVisibilityScopeGroupPrivate,
					"revision_id":           childRev.ID.String(),
					"revision_no":           childRev.RevisionNo,
					"draft_version":         childLocked.DraftVersion,
					"plugin_id":             childRev.PluginID,
					"plugin_version":        childRev.PluginVersion,
					"validation_request_id": v.valRes.ValidationRequestID,
					"validated_by_node_id":  v.valRes.NodeID.String(),
				},
				IPAddress: ip,
			}); err != nil {
				return err
			}
			publishedInlineRevByProbID[childID] = childRev
		}

		nextRevNo, err := s.problems.NextRevisionNoTx(ctx, tx, locked.ID)
		if err != nil {
			return err
		}
		revID := uuidv7.NewAt(now)

		totalPoints := 0.0
		frozen := make([]store.ProblemGroupRevisionMember, 0, len(draftMembers))
		for idx, dm := range draftMembers {
			if math.IsNaN(dm.Points) || math.IsInf(dm.Points, 0) || dm.Points <= 0 {
				return fmt.Errorf("%w: member %s points must be positive", ErrInvalidInput, dm.MemberID)
			}
			var (
				childProbID uuid.UUID
				childRevID  uuid.UUID
			)
			if pubRev, ok := publishedInlineRevByProbID[dm.SourceProblemID]; ok {
				childProbID = dm.SourceProblemID
				childRevID = pubRev.ID
				if err := s.problems.UpdateGroupDraftMemberPinnedRevisionTx(ctx, tx, locked.ID, dm.MemberID, &childRevID, now); err != nil {
					return err
				}
			} else {
				srcProb, srcRev, err := s.resolveGroupSourceRevisionTx(ctx, tx, actor, locked.ID, dm.SourceProblemID, dm.PinnedSourceRevisionID, false)
				if err != nil {
					return err
				}
				if in.ExpectedInlineVersions != nil && isOwnedGroupPrivate(srcProb, locked.ID) && in.ExpectedInlineVersions[dm.MemberID] != srcProb.DraftVersion {
					return ErrDraftVersionConflict
				}
				childProbID = srcProb.ID
				childRevID = srcRev.ID
			}
			totalPoints += dm.Points
			frozen = append(frozen, store.ProblemGroupRevisionMember{
				GroupRevisionID:        revID,
				MemberID:               dm.MemberID,
				Ordinal:                idx + 1,
				Points:                 dm.Points,
				ChildProblemID:         childProbID,
				ChildProblemRevisionID: childRevID,
			})
		}

		defaultScoring := normalizeJSONObject(in.DefaultScoring)
		if len(bytes.TrimSpace(in.DefaultScoring)) == 0 {
			encoded, err := json.Marshal(map[string]any{"total_points": totalPoints})
			if err != nil {
				return err
			}
			defaultScoring = encoded
		}

		rev := store.ProblemRevision{
			ID:                 revID,
			ProblemID:          locked.ID,
			RevisionNo:         nextRevNo,
			Title:              locked.Title,
			StatementMD:        locked.StatementMD,
			Visibility:         locked.Visibility,
			ProblemKind:        store.ProblemKindGroup,
			PluginID:           "",
			PluginVersion:      "",
			ProblemConfigJSON:  []byte("{}"),
			DefaultScoringJSON: defaultScoring,
			PublishedBy:        actor.User.ID,
			CreatedAt:          now,
		}
		if err := s.problems.CreateRevisionTx(ctx, tx, rev); err != nil {
			return err
		}
		if err := s.problems.CreateGroupRevisionMembersTx(ctx, tx, rev.ID, frozen); err != nil {
			return err
		}
		if err := s.problems.SetLatestRevisionTx(ctx, tx, locked.ID, &rev.ID, now); err != nil {
			return err
		}

		if err := s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemRevisionPublished,
			TargetType:  "problem_revision",
			TargetID:    rev.ID.String(),
			Metadata: map[string]any{
				"problem_id":               locked.ID.String(),
				"problem_kind":             store.ProblemKindGroup,
				"revision_id":              rev.ID.String(),
				"revision_no":              rev.RevisionNo,
				"draft_version":            locked.DraftVersion,
				"member_count":             len(frozen),
				"inline_members_published": len(publishedInlineRevByProbID),
				"total_points":             totalPoints,
			},
			IPAddress: ip,
		}); err != nil {
			return err
		}

		if locked.LatestRevisionID == nil && locked.Slug == nil {
			code, err := s.problems.NextProblemGroupCodeTx(ctx, tx)
			if err != nil {
				return err
			}
			locked.Slug = &code
			locked.UpdatedAt = now
			locked, err = s.problems.UpdateProblemDraftTx(ctx, tx, locked)
			if err != nil {
				if store.IsUniqueViolation(err) {
					return store.ErrConflict
				}
				return err
			}
		}

		createdRev = rev
		frozenMembers = frozen
		result.DraftVersion, result.Slug = locked.DraftVersion, locked.Slug
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PublishRevisionResult{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return PublishRevisionResult{}, ErrConflict
		}
		return PublishRevisionResult{}, err
	}

	revView, err := s.hydrateRevisionAuthorView(ctx, createdRev)
	if err != nil {
		return PublishRevisionResult{}, err
	}
	derived, _ := json.Marshal(map[string]any{
		"member_count": len(frozenMembers),
	})
	result.Revision = revView
	result.DerivedSummary = derived
	return result, nil
}

// PromoteGroupMember converts a group_private inline member into a standalone reusable library Problem
// while preserving the Problem Group draft's reference to the promoted problem's latest revision.
// Enforces Fail-Closed Audit Log persistence.
func (s *ProblemService) PromoteGroupMember(
	ctx context.Context,
	actor *auth.Principal,
	groupID uuid.UUID,
	memberID string,
	in PromoteGroupMemberInput,
	ip string,
) (PromoteGroupMemberResult, error) {
	if err := s.authorizeProblemWrite(ctx, actor, groupID); err != nil {
		return PromoteGroupMemberResult{}, err
	}
	if s.auditSvc == nil {
		return PromoteGroupMemberResult{}, auth.ErrAuditServiceUnavailable
	}
	memberID = strings.TrimSpace(memberID)
	if memberID == "" {
		return PromoteGroupMemberResult{}, fmt.Errorf("%w: member_id is required", ErrInvalidInput)
	}

	vis := strings.TrimSpace(in.Visibility)
	if vis == "" {
		vis = store.ProblemVisibilityPrivate
	}
	if vis != store.ProblemVisibilityPrivate && vis != store.ProblemVisibilityPublic {
		return PromoteGroupMemberResult{}, fmt.Errorf("%w: visibility must be 'private' or 'public'", ErrInvalidInput)
	}

	// Step 1: Locate member & check if the inline child needs Judge Node validation + publishing before tx.
	groupProb, err := s.problems.GetProblem(ctx, groupID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PromoteGroupMemberResult{}, ErrNotFound
		}
		return PromoteGroupMemberResult{}, err
	}
	if groupProb.ProblemKind != store.ProblemKindGroup {
		return PromoteGroupMemberResult{}, fmt.Errorf("%w: target problem is not a problem group", ErrInvalidInput)
	}
	if in.ExpectedDraftVersion != nil && groupProb.DraftVersion != *in.ExpectedDraftVersion {
		return PromoteGroupMemberResult{}, ErrDraftVersionConflict
	}

	preMembers, err := s.problems.ListGroupDraftMembers(ctx, groupID)
	if err != nil {
		return PromoteGroupMemberResult{}, err
	}
	var targetDM *store.ProblemGroupDraftMember
	for i := range preMembers {
		if preMembers[i].MemberID == memberID {
			targetDM = &preMembers[i]
			break
		}
	}
	if targetDM == nil {
		return PromoteGroupMemberResult{}, ErrNotFound
	}

	childSnapshot, err := s.problems.GetProblem(ctx, targetDM.SourceProblemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PromoteGroupMemberResult{}, ErrNotFound
		}
		return PromoteGroupMemberResult{}, err
	}
	if !isOwnedGroupPrivate(childSnapshot, groupID) {
		return PromoteGroupMemberResult{}, fmt.Errorf("%w: member %s is not an inline group_private problem owned by this group", ErrInvalidInput, memberID)
	}

	needsPub, err := s.inlineMemberNeedsPublish(ctx, childSnapshot)
	if err != nil {
		return PromoteGroupMemberResult{}, err
	}
	var (
		childManifest PluginManifest
		childValRes   controlplane.ValidateProblemResult
	)
	if needsPub {
		_, childManifest, err = s.requireEnabledPlugin(ctx, childSnapshot.PluginID, childSnapshot.PluginVersion)
		if err != nil {
			return PromoteGroupMemberResult{}, err
		}
		childValRes, err = s.validateProblemOnNode(ctx, childSnapshot, childManifest, 0)
		if err != nil {
			return PromoteGroupMemberResult{}, err
		}
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	var (
		updatedGroup    store.Problem
		promotedProblem store.Problem
	)

	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		curGroup, err := s.problems.GetProblemForUpdateTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		if curGroup.ProblemKind != store.ProblemKindGroup {
			return fmt.Errorf("%w: target problem is not a problem group", ErrInvalidInput)
		}
		if in.ExpectedDraftVersion != nil && curGroup.DraftVersion != *in.ExpectedDraftVersion {
			return ErrDraftVersionConflict
		}

		childLocked, err := s.problems.GetProblemForUpdateTx(ctx, tx, childSnapshot.ID)
		if err != nil {
			return err
		}
		if !isOwnedGroupPrivate(childLocked, groupID) {
			return fmt.Errorf("%w: member %s is already promoted", ErrConflict, memberID)
		}
		if childLocked.DraftVersion != childSnapshot.DraftVersion {
			return ErrDraftVersionConflict
		}

		latestRevID := childLocked.LatestRevisionID
		if needsPub {
			nextRevNo, err := s.problems.NextRevisionNoTx(ctx, tx, childLocked.ID)
			if err != nil {
				return err
			}
			revTitle := childLocked.Title
			if in.Title != nil && strings.TrimSpace(*in.Title) != "" {
				revTitle = strings.TrimSpace(*in.Title)
			}
			childRev := store.ProblemRevision{
				ID:                 uuidv7.NewAt(now),
				ProblemID:          childLocked.ID,
				RevisionNo:         nextRevNo,
				Title:              revTitle,
				StatementMD:        childLocked.StatementMD,
				Visibility:         vis,
				ProblemKind:        store.ProblemKindAtomic,
				PluginID:           childLocked.PluginID,
				PluginVersion:      childLocked.PluginVersion,
				ProblemConfigJSON:  append([]byte(nil), childLocked.DraftConfigJSON...),
				DatasetDigest:      childLocked.DraftDatasetDigest,
				DefaultScoringJSON: normalizeJSONObject(childManifest.DefaultScoring),
				PublishedBy:        actor.User.ID,
				CreatedAt:          now,
			}
			if err := s.createRevisionWithImages(ctx, tx, childRev, childManifest); err != nil {
				return err
			}
			if err := s.problems.SetLatestRevisionTx(ctx, tx, childLocked.ID, &childRev.ID, now); err != nil {
				return err
			}
			latestRevID = &childRev.ID
			if err := s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
				ActorUserID: actorID,
				ActorType:   actorType,
				Action:      auth.AuditActionProblemRevisionPublished,
				TargetType:  "problem_revision",
				TargetID:    childRev.ID.String(),
				Metadata: map[string]any{
					"problem_id":            childLocked.ID.String(),
					"revision_id":           childRev.ID.String(),
					"revision_no":           childRev.RevisionNo,
					"draft_version":         childLocked.DraftVersion,
					"validation_request_id": childValRes.ValidationRequestID,
					"validated_by_node_id":  childValRes.NodeID.String(),
					"promoted_from_group":   groupID.String(),
				},
				IPAddress: ip,
			}); err != nil {
				return err
			}
		}

		if in.Title != nil {
			trimmed := strings.TrimSpace(*in.Title)
			if trimmed == "" {
				return fmt.Errorf("%w: title cannot be empty", ErrInvalidInput)
			}
			childLocked.Title = trimmed
		}
		if in.Slug != nil {
			trimmed := strings.TrimSpace(*in.Slug)
			if trimmed != "" {
				childLocked.Slug = &trimmed
			}
		}
		if childLocked.Slug == nil && latestRevID != nil {
			code, err := s.problems.NextProblemCodeTx(ctx, tx)
			if err != nil {
				return err
			}
			childLocked.Slug = &code
		}
		childLocked.Visibility = vis
		childLocked.UpdatedAt = now
		promotedProblem, err = s.problems.PromoteGroupPrivateProblemTx(ctx, tx, childLocked)
		if err != nil {
			return err
		}
		promotedProblem.LatestRevisionID = latestRevID

		if err := s.problems.UpdateGroupDraftMemberPinnedRevisionTx(ctx, tx, groupID, memberID, latestRevID, now); err != nil {
			return err
		}
		updatedGroup, err = s.problems.BumpDraftVersionTx(ctx, tx, groupID, now)
		if err != nil {
			return err
		}

		meta := map[string]any{
			"group_problem_id":    groupID.String(),
			"member_id":           memberID,
			"promoted_problem_id": promotedProblem.ID.String(),
			"visibility":          promotedProblem.Visibility,
			"draft_version":       updatedGroup.DraftVersion,
		}
		if promotedProblem.Slug != nil {
			meta["slug"] = *promotedProblem.Slug
		}
		if latestRevID != nil {
			meta["pinned_revision_id"] = latestRevID.String()
		}
		return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
			ActorUserID: actorID,
			ActorType:   actorType,
			Action:      auth.AuditActionProblemGroupMemberPromoted,
			TargetType:  "problem",
			TargetID:    promotedProblem.ID.String(),
			Metadata:    meta,
			IPAddress:   ip,
		})
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return PromoteGroupMemberResult{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return PromoteGroupMemberResult{}, ErrConflict
		}
		return PromoteGroupMemberResult{}, err
	}

	groupView, err := s.hydrateProblemAuthoringView(ctx, updatedGroup, true)
	if err != nil {
		return PromoteGroupMemberResult{}, err
	}
	promotedView, err := s.hydrateProblemAuthoringView(ctx, promotedProblem, true)
	if err != nil {
		return PromoteGroupMemberResult{}, err
	}
	return PromoteGroupMemberResult{
		Problem:         groupView,
		PromotedProblem: promotedView,
	}, nil
}

// SyncGroupMembers updates one or more (or all, when MemberIDs is empty) referenced library members
// in a Problem Group draft to their source Problem's latest published Problem Revision,
// protected by draft_version optimistic locking and Fail-Closed Audit Log persistence.
func (s *ProblemService) SyncGroupMembers(
	ctx context.Context,
	actor *auth.Principal,
	groupID uuid.UUID,
	in SyncGroupMembersInput,
	ip string,
) (SyncGroupMembersResult, error) {
	if err := s.authorizeProblemWrite(ctx, actor, groupID); err != nil {
		return SyncGroupMembersResult{}, err
	}
	if s.auditSvc == nil {
		return SyncGroupMembersResult{}, auth.ErrAuditServiceUnavailable
	}

	targetSet := make(map[string]struct{}, len(in.MemberIDs))
	for _, id := range in.MemberIDs {
		trimmed := strings.TrimSpace(id)
		if trimmed != "" {
			targetSet[trimmed] = struct{}{}
		}
	}

	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)
	var (
		updatedGroup store.Problem
		syncedCount  int
	)

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		cur, err := s.problems.GetProblemForUpdateTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		if cur.ProblemKind != store.ProblemKindGroup {
			return fmt.Errorf("%w: target problem is not a problem group", ErrInvalidInput)
		}
		if in.ExpectedDraftVersion != nil && cur.DraftVersion != *in.ExpectedDraftVersion {
			return ErrDraftVersionConflict
		}

		draftMembers, err := s.problems.ListGroupDraftMembersTx(ctx, tx, groupID)
		if err != nil {
			return err
		}
		if len(targetSet) > 0 {
			existingSet := make(map[string]struct{}, len(draftMembers))
			for _, m := range draftMembers {
				existingSet[m.MemberID] = struct{}{}
			}
			for id := range targetSet {
				if _, ok := existingSet[id]; !ok {
					return fmt.Errorf("%w: member %s not found in problem group", ErrNotFound, id)
				}
			}
		}

		syncedIDs := make([]string, 0)
		for _, m := range draftMembers {
			if len(targetSet) > 0 {
				if _, ok := targetSet[m.MemberID]; !ok {
					continue
				}
			}
			srcProb, latestRev, err := s.resolveGroupSourceRevisionTx(ctx, tx, actor, groupID, m.SourceProblemID, nil, true)
			if err != nil {
				return err
			}
			if isOwnedGroupPrivate(srcProb, groupID) || latestRev == nil {
				continue
			}
			if m.PinnedSourceRevisionID == nil || *m.PinnedSourceRevisionID != latestRev.ID {
				revID := latestRev.ID
				if err := s.problems.UpdateGroupDraftMemberPinnedRevisionTx(ctx, tx, groupID, m.MemberID, &revID, now); err != nil {
					return err
				}
				syncedCount++
				syncedIDs = append(syncedIDs, m.MemberID)
			}
		}

		if syncedCount > 0 {
			updatedGroup, err = s.problems.BumpDraftVersionTx(ctx, tx, groupID, now)
			if err != nil {
				return err
			}
			return s.auditSvc.RecordTx(ctx, tx, auth.AuditEntry{
				ActorUserID: actorID,
				ActorType:   actorType,
				Action:      auth.AuditActionProblemGroupMembersSynced,
				TargetType:  "problem",
				TargetID:    groupID.String(),
				Metadata: map[string]any{
					"problem_id":        groupID.String(),
					"synced_count":      syncedCount,
					"synced_member_ids": syncedIDs,
					"draft_version":     updatedGroup.DraftVersion,
				},
				IPAddress: ip,
			})
		}

		updatedGroup = cur
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return SyncGroupMembersResult{}, ErrNotFound
		}
		if errors.Is(err, store.ErrConflict) {
			return SyncGroupMembersResult{}, ErrConflict
		}
		return SyncGroupMembersResult{}, err
	}

	view, err := s.hydrateProblemAuthoringView(ctx, updatedGroup, true)
	if err != nil {
		return SyncGroupMembersResult{}, err
	}
	return SyncGroupMembersResult{
		Problem:     view,
		SyncedCount: syncedCount,
	}, nil
}

func (s *ProblemService) hydrateProblemAuthoringView(ctx context.Context, prob store.Problem, isMaintainer bool) (ProblemAuthoringView, error) {
	var latestRevView *RevisionAuthorView
	if prob.LatestRevisionID != nil {
		if rev, err := s.problems.GetRevision(ctx, *prob.LatestRevisionID); err == nil {
			v, err := s.hydrateRevisionAuthorView(ctx, rev)
			if err == nil {
				latestRevView = &v
			}
		}
	}

	view := toProblemAuthoringView(prob, latestRevView, isMaintainer)
	if prob.ProblemKind == store.ProblemKindGroup {
		members, summary, err := s.loadGroupDraftMembersView(ctx, prob.ID)
		if err != nil {
			return ProblemAuthoringView{}, err
		}
		view.GroupMembers = members
		view.GroupSummary = &summary
	}
	return view, nil
}

func (s *ProblemService) hydrateRevisionAuthorView(ctx context.Context, rev store.ProblemRevision) (RevisionAuthorView, error) {
	view := toRevisionAuthorView(rev)
	if rev.ProblemKind != store.ProblemKindGroup {
		return view, nil
	}
	members, err := s.problems.ListGroupRevisionMembers(ctx, rev.ID)
	if err != nil {
		return RevisionAuthorView{}, err
	}
	out := make([]GroupRevisionMemberAuthorView, 0, len(members))
	for _, m := range members {
		childRev, err := s.problems.GetRevision(ctx, m.ChildProblemRevisionID)
		if err != nil {
			return RevisionAuthorView{}, err
		}
		out = append(out, GroupRevisionMemberAuthorView{
			MemberID:               m.MemberID,
			Ordinal:                m.Ordinal,
			Points:                 m.Points,
			ChildProblemID:         m.ChildProblemID,
			ChildProblemRevisionID: m.ChildProblemRevisionID,
			ChildRevisionNo:        childRev.RevisionNo,
			Title:                  childRev.Title,
			PluginID:               childRev.PluginID,
			PluginVersion:          childRev.PluginVersion,
		})
	}
	view.GroupMembers = out
	return view, nil
}

func (s *ProblemService) loadGroupDraftMembersView(ctx context.Context, groupID uuid.UUID) ([]GroupDraftMemberView, GroupSummaryView, error) {
	raw, err := s.problems.ListGroupDraftMembers(ctx, groupID)
	if err != nil {
		return nil, GroupSummaryView{}, err
	}
	views := make([]GroupDraftMemberView, 0, len(raw))
	pluginCounts := make(map[string]int)
	totalPoints := 0.0

	for _, m := range raw {
		srcProb, err := s.problems.GetProblem(ctx, m.SourceProblemID)
		if err != nil {
			return nil, GroupSummaryView{}, err
		}
		var (
			pinnedRev     *store.ProblemRevision
			pinnedRevNo   int
			pinnedTitle   string
			latestRev     *store.ProblemRevision
			latestRevNo   *int
			latestTitle   string
			hasUpdate     bool
			upstreamDiffs []string
			upstreamDiff  *GroupMemberUpstreamDiff
		)
		if m.PinnedSourceRevisionID != nil {
			if rev, err := s.problems.GetRevision(ctx, *m.PinnedSourceRevisionID); err == nil {
				pinnedRev = &rev
				pinnedRevNo = rev.RevisionNo
				pinnedTitle = rev.Title
			}
		}
		if srcProb.LatestRevisionID != nil {
			if rev, err := s.problems.GetRevision(ctx, *srcProb.LatestRevisionID); err == nil {
				latestRev = &rev
				no := rev.RevisionNo
				latestRevNo = &no
				latestTitle = rev.Title
			}
		}

		isInline := isOwnedGroupPrivate(srcProb, groupID)
		needsInlinePub := false
		if isInline {
			if needs, err := s.inlineMemberNeedsPublish(ctx, srcProb); err == nil {
				needsInlinePub = needs
			}
		} else if srcProb.LatestRevisionID != nil && (m.PinnedSourceRevisionID == nil || *m.PinnedSourceRevisionID != *srcProb.LatestRevisionID) {
			hasUpdate = true
			if pinnedRev != nil && latestRev != nil {
				if pinnedRev.Title != latestRev.Title {
					upstreamDiffs = append(upstreamDiffs, "title")
				}
				if pinnedRev.StatementMD != latestRev.StatementMD {
					upstreamDiffs = append(upstreamDiffs, "statement")
				}
				configChanged := !jsonBytesEqual(pinnedRev.ProblemConfigJSON, latestRev.ProblemConfigJSON)
				if configChanged {
					upstreamDiffs = append(upstreamDiffs, "config")
				}
				upstreamDiff = &GroupMemberUpstreamDiff{
					PinnedTitle:       pinnedRev.Title,
					LatestTitle:       latestRev.Title,
					PinnedStatementMD: pinnedRev.StatementMD,
					LatestStatementMD: latestRev.StatementMD,
					ConfigChanged:     configChanged,
				}
			}
		}

		totalPoints += m.Points
		pluginCounts[srcProb.PluginID]++
		mv := GroupDraftMemberView{
			MemberID:               m.MemberID,
			Ordinal:                m.Ordinal,
			Points:                 m.Points,
			SourceProblemID:        srcProb.ID,
			SourceSlug:             srcProb.Slug,
			SourceTitle:            srcProb.Title,
			SourceVisibility:       srcProb.Visibility,
			SourceVisibilityScope:  srcProb.VisibilityScope,
			SourcePluginID:         srcProb.PluginID,
			SourcePluginVersion:    srcProb.PluginVersion,
			PinnedSourceRevisionID: m.PinnedSourceRevisionID,
			PinnedRevisionNo:       pinnedRevNo,
			PinnedRevisionTitle:    pinnedTitle,
			LatestSourceRevisionID: srcProb.LatestRevisionID,
			LatestRevisionNo:       latestRevNo,
			LatestRevisionTitle:    latestTitle,
			HasUpstreamUpdate:      hasUpdate,
			UpstreamChanges:        upstreamDiffs,
			UpstreamDiff:           upstreamDiff,
			NeedsInlinePublish:     needsInlinePub,
		}
		if isInline {
			mv.SourceStatementMD = srcProb.StatementMD
			mv.SourceDraftConfig = json.RawMessage(srcProb.DraftConfigJSON)
			mv.SourceDraftVersion = srcProb.DraftVersion
		} else if pinnedRev != nil {
			mv.SourceStatementMD = pinnedRev.StatementMD
			if pub, err := s.projectRevisionForStudent(ctx, *pinnedRev); err == nil {
				mv.SourcePublicConfig = pub.PublicProblemConfig
			}
		}
		views = append(views, mv)
	}

	return views, buildGroupSummary(len(views), totalPoints, pluginCounts), nil
}

func (s *ProblemService) buildGroupRevisionSummary(members []GroupRevisionMemberPublicView) GroupSummaryView {
	pluginCounts := make(map[string]int)
	totalPoints := 0.0
	for _, m := range members {
		totalPoints += m.Points
		pluginCounts[m.PluginID]++
	}
	return buildGroupSummary(len(members), totalPoints, pluginCounts)
}

func buildGroupSummary(memberCount int, totalPoints float64, pluginCounts map[string]int) GroupSummaryView {
	breakdown := make([]GroupPluginCount, 0, len(pluginCounts))
	for pid, cnt := range pluginCounts {
		breakdown = append(breakdown, GroupPluginCount{PluginID: pid, Count: cnt})
	}
	sort.Slice(breakdown, func(i, j int) bool {
		if breakdown[i].Count != breakdown[j].Count {
			return breakdown[i].Count > breakdown[j].Count
		}
		return breakdown[i].PluginID < breakdown[j].PluginID
	})
	return GroupSummaryView{
		MemberCount:     memberCount,
		TotalPoints:     totalPoints,
		PluginBreakdown: breakdown,
	}
}
