package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
)

// DiagnosticOverflowArtifactRef describes a 14-day TTL diagnostic overflow blob downloadable by Admins.
type DiagnosticOverflowArtifactRef struct {
	Name        string     `json:"name"`
	SHA256      string     `json:"sha256"`
	SizeBytes   int64      `json:"size_bytes"`
	Kind        string     `json:"kind"`
	Purpose     string     `json:"purpose"`
	MediaType   string     `json:"media_type"`
	DownloadURL string     `json:"download_url"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
}

// AdminWorkUnitTimelineItem is a single Work Unit entry in the Admin evaluation troubleshooting timeline.
type AdminWorkUnitTimelineItem struct {
	WorkUnitID                 uuid.UUID                      `json:"work_unit_id"`
	StageID                    string                         `json:"stage_id"`
	UnitID                     string                         `json:"unit_id"`
	Kind                       string                         `json:"kind"`
	ExecutionClass             string                         `json:"execution_class"`
	Status                     string                         `json:"status"`
	NodeID                     *uuid.UUID                     `json:"node_id,omitempty"`
	LeaseID                    *uuid.UUID                     `json:"lease_id,omitempty"`
	AttemptNo                  int                            `json:"attempt_no"`
	MaxAttempts                int                            `json:"max_attempts"`
	UnitOutcome                *string                        `json:"unit_outcome,omitempty"`
	CreatedAt                  time.Time                      `json:"created_at"`
	DispatchedAt               *time.Time                     `json:"dispatched_at,omitempty"`
	FinishedAt                 *time.Time                     `json:"finished_at,omitempty"`
	DiagnosticSummary          any                            `json:"diagnostic_summary,omitempty"`
	DiagnosticOverflowArtifact *DiagnosticOverflowArtifactRef `json:"diagnostic_overflow_artifact,omitempty"`
}

// AdminEvaluationWorkUnitsView is returned by GET /api/v1/admin/evaluations/{evaluation_id}/work-units.
type AdminEvaluationWorkUnitsView struct {
	EvaluationID uuid.UUID                   `json:"evaluation_id"`
	SubmissionID uuid.UUID                   `json:"submission_id"`
	WorkUnits    []AdminWorkUnitTimelineItem `json:"work_units"`
}

// ListEvaluationWorkUnitsAdmin returns the full ordered Work Unit troubleshooting timeline for an Evaluation.
// Strictly restricted to Admin principals (returns ErrForbidden for all non-Admin roles).
func (s *SubmissionService) ListEvaluationWorkUnitsAdmin(
	ctx context.Context,
	actor *auth.Principal,
	evaluationID uuid.UUID,
) (AdminEvaluationWorkUnitsView, error) {
	if actor == nil || actor.User.GlobalRole != rbac.RoleAdmin || !actor.AllowsScope(rbac.ScopeAdmin) {
		return AdminEvaluationWorkUnitsView{}, ErrForbidden
	}

	ev, err := s.evaluations.GetByID(ctx, evaluationID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return AdminEvaluationWorkUnitsView{}, ErrNotFound
		}
		return AdminEvaluationWorkUnitsView{}, err
	}

	units, err := s.workUnits.ListByEvaluationTimeline(ctx, ev.ID)
	if err != nil {
		return AdminEvaluationWorkUnitsView{}, err
	}

	now := s.clk.Now().UTC()
	items := make([]AdminWorkUnitTimelineItem, 0, len(units))
	for _, wu := range units {
		item := AdminWorkUnitTimelineItem{
			WorkUnitID:     wu.ID,
			StageID:        wu.StageID,
			UnitID:         wu.UnitID,
			Kind:           wu.Kind,
			ExecutionClass: wu.ExecutionClass,
			Status:         wu.Status,
			NodeID:         wu.NodeID,
			LeaseID:        wu.LeaseID,
			AttemptNo:      wu.AttemptNo,
			MaxAttempts:    wu.MaxAttempts,
			UnitOutcome:    wu.UnitOutcome,
			CreatedAt:      wu.CreatedAt,
			DispatchedAt:   wu.DispatchedAt,
			FinishedAt:     wu.FinishedAt,
		}
		if len(wu.DiagnosticSummaryJSON) > 0 {
			var parsed map[string]any
			if err := json.Unmarshal(wu.DiagnosticSummaryJSON, &parsed); err == nil {
				item.DiagnosticSummary = parsed
			}
		}
		if wu.DiagnosticOverflowSHA256 != nil && s.blobs != nil {
			item.DiagnosticOverflowArtifact = s.resolveDiagnosticOverflowArtifact(ctx, ev.SubmissionID, wu.ID, *wu.DiagnosticOverflowSHA256, now)
		}
		items = append(items, item)
	}

	return AdminEvaluationWorkUnitsView{
		EvaluationID: ev.ID,
		SubmissionID: ev.SubmissionID,
		WorkUnits:    items,
	}, nil
}

func (s *SubmissionService) resolveDiagnosticOverflowArtifact(
	ctx context.Context,
	submissionID uuid.UUID,
	workUnitID uuid.UUID,
	sha256 string,
	now time.Time,
) *DiagnosticOverflowArtifactRef {
	refs, err := s.blobs.ListReferencesByOwner(ctx, store.BlobOwnerDiagnosticOverflow, workUnitID.String())
	if err != nil {
		return nil
	}
	var activeRef *store.BlobReference
	for i := len(refs) - 1; i >= 0; i-- {
		r := refs[i]
		if r.BlobSHA256 != sha256 || r.PrunedAt != nil {
			continue
		}
		if r.ExpiresAt != nil && !r.ExpiresAt.After(now) {
			continue
		}
		activeRef = &r
		break
	}
	if activeRef == nil {
		return nil
	}
	obj, err := s.blobs.CheckBlobStatus(ctx, sha256)
	if err != nil {
		return nil
	}
	return &DiagnosticOverflowArtifactRef{
		Name:        "diagnostic-overflow.json",
		SHA256:      obj.SHA256,
		SizeBytes:   obj.SizeBytes,
		Kind:        "blob",
		Purpose:     store.BlobOwnerDiagnosticOverflow,
		MediaType:   obj.MediaType,
		DownloadURL: fmt.Sprintf("/data/v1/submissions/%s/artifacts/%s", submissionID.String(), obj.SHA256),
		ExpiresAt:   activeRef.ExpiresAt,
	}
}
