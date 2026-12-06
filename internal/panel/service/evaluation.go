package service

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/google/uuid"

	"simulsys/internal/panel/auth"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/evaluation"
	"simulsys/internal/panel/rbac"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/stageddag"
)

type evaluationCanceler interface {
	CancelEvaluation(context.Context, uuid.UUID, auth.AuditEntry) (store.Evaluation, error)
	LiveProgress(uuid.UUID) *stageddag.LiveProgressSnapshot
}

type evaluationSupport struct {
	lifecycle *evaluation.Lifecycle
	canceler  evaluationCanceler
	artifacts *blobstore.Service
	audit     *auth.AuditService
}

// SetEvaluationSupport wires the shared Evaluation Lifecycle, execution cancellation,
// server-owned report artifacts, and fail-closed audit service.
func (s *SubmissionService) SetEvaluationSupport(lifecycle *evaluation.Lifecycle, canceler evaluationCanceler, artifacts *blobstore.Service, audit *auth.AuditService) {
	s.execution = evaluationSupport{lifecycle: lifecycle, canceler: canceler, artifacts: artifacts, audit: audit}
}

const failedEvaluationMessage = "An internal evaluation error occurred."

// CancelEvaluation permits Admins, Assessment Managers, and free-practice Problem Maintainers to stop an open Evaluation.
func (s *SubmissionService) CancelEvaluation(ctx context.Context, actor *auth.Principal, evaluationID uuid.UUID, ip string) (EvaluationView, error) {
	if !actor.AllowsScope(rbac.ScopeSubmissionsWrite) {
		return EvaluationView{}, ErrForbidden
	}
	ev, err := s.evaluations.GetByID(ctx, evaluationID)
	if errors.Is(err, store.ErrNotFound) {
		return EvaluationView{}, ErrNotFound
	}
	if err != nil {
		return EvaluationView{}, err
	}
	sub, err := s.submissions.GetByID(ctx, ev.SubmissionID)
	if err != nil {
		return EvaluationView{}, err
	}
	role, err := s.evaluationStaff(ctx, nil, actor, sub.AssessmentID, sub.ProblemID)
	if err != nil {
		return EvaluationView{}, err
	}
	if !role.CanManageEvaluation() {
		return EvaluationView{}, ErrForbidden
	}
	actorID, actorType := auth.ActorFromPrincipal(actor)
	canceled, err := s.execution.canceler.CancelEvaluation(ctx, evaluationID, auth.AuditEntry{
		ActorUserID: actorID,
		ActorType:   actorType,
		Action:      auth.AuditActionEvaluationCanceled,
		TargetType:  "evaluation",
		TargetID:    evaluationID.String(),
		IPAddress:   ip,
	})
	if errors.Is(err, store.ErrConflict) {
		return EvaluationView{}, ErrConflict
	}
	if err != nil {
		return EvaluationView{}, err
	}
	return toEvaluationView(canceled, nil, nil), nil
}

func (s *SubmissionService) loadGradeReport(ctx context.Context, evaluationID uuid.UUID) (*gradereport.GradeReport, error) {
	rec, err := s.evaluations.GetReport(ctx, evaluationID)
	if errors.Is(err, store.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var report gradereport.GradeReport
	if rec.InternalFullReportSHA256 != nil {
		err = s.decodeInternalJSON(ctx, *rec.InternalFullReportSHA256, &report)
	} else {
		err = json.Unmarshal(rec.ReportJSON, &report)
	}
	return &report, err
}

func (s *SubmissionService) decodeInternalJSON(ctx context.Context, digest string, dst any) error {
	reader, _, _, err := s.execution.artifacts.OpenBlob(ctx, digest)
	if err != nil {
		return err
	}
	defer reader.Close()
	return json.NewDecoder(reader).Decode(dst)
}
