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
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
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

// GroupDraftMemberView exposes a mutable draft member with hydrated source metadata and upstream revision info.
type GroupDraftMemberView struct {
	MemberID               string     `json:"member_id"`
	Ordinal                int        `json:"ordinal"`
	Points                 float64    `json:"points"`
	SourceProblemID        uuid.UUID  `json:"source_problem_id"`
	SourceSlug             *string    `json:"source_slug,omitempty"`
	SourceTitle            string     `json:"source_title"`
	SourceVisibility       string     `json:"source_visibility"`
	SourceVisibilityScope  string     `json:"source_visibility_scope"`
	SourcePluginID         string     `json:"source_plugin_id"`
	SourcePluginVersion    string     `json:"source_plugin_version"`
	PinnedSourceRevisionID *uuid.UUID `json:"pinned_source_revision_id,omitempty"`
	PinnedRevisionNo       int        `json:"pinned_revision_no"`
	LatestSourceRevisionID *uuid.UUID `json:"latest_source_revision_id,omitempty"`
	LatestRevisionNo       *int       `json:"latest_revision_no,omitempty"`
	HasUpstreamUpdate      bool       `json:"has_upstream_update"`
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

		srcProb, srcRev, err := s.resolveGroupSourceRevisionTx(ctx, tx, actor, groupID, item.SourceProblemID, item.PinnedSourceRevisionID)
		if err != nil {
			return nil, err
		}
		revID := srcRev.ID
		out = append(out, store.ProblemGroupDraftMember{
			GroupProblemID:         groupID,
			MemberID:               memberID,
			Ordinal:                idx + 1,
			Points:                 item.Points,
			SourceProblemID:        srcProb.ID,
			PinnedSourceRevisionID: &revID,
			CreatedAt:              now,
			UpdatedAt:              now,
		})
	}
	return out, nil
}

func (s *ProblemService) resolveGroupSourceRevisionTx(
	ctx context.Context,
	tx pgx.Tx,
	actor *auth.Principal,
	groupID uuid.UUID,
	sourceProblemID uuid.UUID,
	requestedRevisionID *uuid.UUID,
) (store.Problem, store.ProblemRevision, error) {
	srcProb, err := s.problems.GetProblemForUpdateTx(ctx, tx, sourceProblemID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Problem{}, store.ProblemRevision{}, fmt.Errorf("%w: source problem %s not found", ErrInvalidInput, sourceProblemID)
		}
		return store.Problem{}, store.ProblemRevision{}, err
	}
	if srcProb.ProblemKind != store.ProblemKindAtomic {
		return store.Problem{}, store.ProblemRevision{}, fmt.Errorf("%w: cannot nest problem group %s inside another problem group", ErrInvalidInput, srcProb.ID)
	}
	if srcProb.VisibilityScope == store.ProblemVisibilityScopeGroupPrivate && (srcProb.OwnerGroupID == nil || *srcProb.OwnerGroupID != groupID) {
		return store.Problem{}, store.ProblemRevision{}, ErrForbidden
	}
	if srcProb.Visibility != store.ProblemVisibilityPublic && actor.User.GlobalRole != rbac.RoleAdmin {
		isMaint, err := s.problems.IsMaintainerTx(ctx, tx, srcProb.ID, actor.User.ID)
		if err != nil {
			return store.Problem{}, store.ProblemRevision{}, err
		}
		if !isMaint {
			return store.Problem{}, store.ProblemRevision{}, ErrForbidden
		}
	}

	revID := requestedRevisionID
	if revID == nil {
		revID = srcProb.LatestRevisionID
	}
	if revID == nil {
		return store.Problem{}, store.ProblemRevision{}, fmt.Errorf("%w: source problem %s has no published revision", ErrInvalidInput, srcProb.ID)
	}
	rev, err := s.problems.GetRevisionForUpdateTx(ctx, tx, srcProb.ID, *revID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return store.Problem{}, store.ProblemRevision{}, fmt.Errorf("%w: source revision %s not found on problem %s", ErrInvalidInput, *revID, srcProb.ID)
		}
		return store.Problem{}, store.ProblemRevision{}, err
	}
	if rev.ArchivedAt != nil {
		return store.Problem{}, store.ProblemRevision{}, fmt.Errorf("%w: source revision %s is archived", ErrInvalidInput, rev.ID)
	}
	return srcProb, rev, nil
}

func (s *ProblemService) publishProblemGroup(
	ctx context.Context,
	actor *auth.Principal,
	snapshot store.Problem,
	in PublishRevisionInput,
	ip string,
) (PublishRevisionResult, error) {
	now := s.clk.Now().UTC()
	actorID, actorType := auth.ActorFromPrincipal(actor)

	var (
		createdRev    store.ProblemRevision
		frozenMembers []store.ProblemGroupRevisionMember
	)

	err := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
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
			srcProb, srcRev, err := s.resolveGroupSourceRevisionTx(ctx, tx, actor, locked.ID, dm.SourceProblemID, dm.PinnedSourceRevisionID)
			if err != nil {
				return err
			}
			totalPoints += dm.Points
			frozen = append(frozen, store.ProblemGroupRevisionMember{
				GroupRevisionID:        revID,
				MemberID:               dm.MemberID,
				Ordinal:                idx + 1,
				Points:                 dm.Points,
				ChildProblemID:         srcProb.ID,
				ChildProblemRevisionID: srcRev.ID,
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
				"problem_id":    locked.ID.String(),
				"problem_kind":  store.ProblemKindGroup,
				"revision_id":   rev.ID.String(),
				"revision_no":   rev.RevisionNo,
				"draft_version": locked.DraftVersion,
				"member_count":  len(frozen),
				"total_points":  totalPoints,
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
			if _, err := s.problems.UpdateProblemDraftTx(ctx, tx, locked); err != nil {
				if store.IsUniqueViolation(err) {
					return store.ErrConflict
				}
				return err
			}
		}

		createdRev = rev
		frozenMembers = frozen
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
	return PublishRevisionResult{
		Revision:       revView,
		DerivedSummary: derived,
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
		pinnedRevNo := 0
		if m.PinnedSourceRevisionID != nil {
			if pinnedRev, err := s.problems.GetRevision(ctx, *m.PinnedSourceRevisionID); err == nil {
				pinnedRevNo = pinnedRev.RevisionNo
			}
		}
		var latestRevNo *int
		hasUpdate := false
		if srcProb.LatestRevisionID != nil {
			if latestRev, err := s.problems.GetRevision(ctx, *srcProb.LatestRevisionID); err == nil {
				no := latestRev.RevisionNo
				latestRevNo = &no
			}
			if m.PinnedSourceRevisionID == nil || *m.PinnedSourceRevisionID != *srcProb.LatestRevisionID {
				hasUpdate = true
			}
		}

		totalPoints += m.Points
		pluginCounts[srcProb.PluginID]++
		views = append(views, GroupDraftMemberView{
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
			LatestSourceRevisionID: srcProb.LatestRevisionID,
			LatestRevisionNo:       latestRevNo,
			HasUpstreamUpdate:      hasUpdate,
		})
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
