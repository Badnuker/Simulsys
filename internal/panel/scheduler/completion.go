package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/evaluation"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/redact"
	"simulsys/manualgrading"
)

const safeFailureMessage = "An internal evaluation error occurred."

// HandleWorkUnitCompleted acknowledges a report only after every consequence of that report commits.
// The receipt lookup precedes live-lease fencing so that a lost ACK remains replayable after restart,
// and an authoritative reconciling lease may still commit an uncommitted completion within the startup grace window.
func (s *Scheduler) HandleWorkUnitCompleted(streamCtx context.Context, nodeID uuid.UUID, completed *simulsysv1.WorkUnitCompleted) {
	id := completed.GetLeaseId()
	seq := completed.GetSeqNo()
	leaseID, err := uuid.Parse(id)
	if err != nil || seq <= 0 {
		s.rejectStale(nodeID, id, seq)
		return
	}

	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()
	ctx, cancel := context.WithTimeout(streamCtx, 15*time.Second)
	defer cancel()
	var accepted, finished, retried bool
	var finishedWork, evalID uuid.UUID
	var effects commitEffects
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		committed, err := s.workUnits.HasReportReceiptTx(ctx, tx, nodeID, leaseID, seq)
		if err != nil || committed {
			accepted = committed
			return err
		}
		lease, live := s.liveLease(nodeID, id)
		if !live || completed.GetWorkUnitId() != lease.workUnitID.String() {
			return nil
		}
		meta, err := s.evaluations.GetByID(ctx, lease.evaluationID)
		if err != nil {
			return err
		}
		sub, eval, err := s.lifecycle.LockTx(ctx, tx, meta.SubmissionID, meta.ID)
		if err != nil || !evaluation.ExecutionOpen(eval.Status) {
			return err
		}
		wu, err := s.workUnits.GetForUpdateTx(ctx, tx, lease.workUnitID)
		if err != nil {
			return err
		}
		if wu.Status != store.WorkUnitStatusDispatched || wu.NodeID == nil || *wu.NodeID != nodeID || wu.LeaseID == nil || *wu.LeaseID != leaseID || int32(wu.AttemptNo) != completed.GetAttemptNo() {
			return nil
		}
		accepted, finished = true, true
		finishedWork = wu.ID
		evalID = eval.ID
		retried = !completed.GetSucceeded() && wu.AttemptNo < wu.MaxAttempts &&
			completed.GetError().GetCode() == simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR
		effects, err = s.commitReportTx(ctx, tx, sub, eval, wu, completed, s.clk.Now().UTC())
		return err
	})
	if err != nil {
		s.logger.Error("commit work unit completion failed; withholding WorkUnitAck", "lease_id", id, "err", err)
		return
	}
	if !accepted {
		s.rejectStale(nodeID, id, seq)
		return
	}
	if finished {
		s.removeLease(id)
		if effects.evalTerminal && evalID != uuid.Nil {
			s.liveProgress.Delete(evalID)
			if obs := s.metricsObserver(); obs != nil {
				obs.RecordEvaluation(s.resolvePluginIDForSubmission(ctx, effects.revisionID), effects.verdict, effects.evalDuration)
			}
			s.publishEvaluationEvent(evalID, "terminal")
		} else if evalID != uuid.Nil {
			s.publishEvaluationEvent(evalID, "state")
		}
		if effects.parentEvalID != nil {
			s.publishEvaluationEvent(*effects.parentEvalID, "state")
		}
		if len(effects.canceledUnits) > 0 {
			reason := effects.cancelReason
			if reason == "" {
				reason = "evaluation_failed"
			}
			s.applyCanceledUnitsPostCommit(effects.canceledUnits, reason)
		}
		if retried {
			s.Enqueue(finishedWork)
		}
		for _, nextID := range effects.enqueueIDs {
			s.Enqueue(nextID)
		}
		if !retried && len(effects.enqueueIDs) == 0 {
			s.Wake()
		}
	}
	s.sendAck(nodeID, id, seq, simulsysv1.AckStatus_ACK_STATUS_ACCEPTED)
}

func (s *Scheduler) commitReportTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, wu store.WorkUnit, completed *simulsysv1.WorkUnitCompleted, now time.Time) (commitEffects, error) {
	seq := completed.GetSeqNo()
	if !completed.GetSucceeded() {
		failure, retry := pluginFailure(completed.GetError())
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure, retry, now)
	}

	switch wu.Kind {
	case store.WorkUnitKindPlan:
		return s.commitPlanTx(ctx, tx, sub, eval, wu, completed, now)
	case store.WorkUnitKindExecuteUnit:
		return s.commitExecuteUnitTx(ctx, tx, sub, eval, wu, completed, now)
	case store.WorkUnitKindSingleShot, store.WorkUnitKindAggregate:
		return s.commitGradeReportTx(ctx, tx, sub, eval, wu, completed, now)
	default:
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{
			category: "UNSUPPORTED_EXECUTION_MODE",
			message:  fmt.Sprintf("unsupported work unit kind %q", wu.Kind),
		}, false, now)
	}
}

func (s *Scheduler) commitGradeReportTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, wu store.WorkUnit, completed *simulsysv1.WorkUnitCompleted, now time.Time) (commitEffects, error) {
	seq := completed.GetSeqNo()
	report, err := gradereport.ValidateAutoOutput(completed.GetCompletionMode(), completed.GetGradeReportJson())
	if err != nil {
		category := "INVALID_PLUGIN_OUTPUT"
		if errors.Is(err, gradereport.ErrReportTooLarge) {
			category = "REPORT_SIZE_EXCEEDED"
		}
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: category, message: err.Error()}, false, now)
	}
	status := gradereport.StatusCompleted
	if completed.GetCompletionMode() == simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW {
		status = gradereport.StatusAwaitingReview
		if sub.AssessmentID == nil && eval.ParentEvaluationID == nil {
			rev, err := s.problems.GetRevisionTx(ctx, tx, effectiveRevisionID(sub, eval))
			if err != nil {
				return commitEffects{}, err
			}
			if selfCheck := practiceReport(rev); selfCheck != nil {
				status, report = gradereport.StatusCompleted, selfCheck
			}
		}
	}
	// Only Panel may assign the durable attempt number, overflow reference, and review overlay metadata.
	report.InternalFullReportRef = nil
	report.ScoreOverriddenBy = nil
	report.SelfCheck = nil
	if wu.Kind == store.WorkUnitKindAggregate {
		units, err := s.workUnits.ListByEvaluationTx(ctx, tx, eval.ID)
		if err != nil {
			return commitEffects{}, err
		}
		ApplyStagedAttemptAttribution(units, report)
	} else {
		for i := range report.Stages {
			for j := range report.Stages[i].CaseRuns {
				report.Stages[i].CaseRuns[j].DispatchAttempt = int32(wu.AttemptNo)
			}
		}
	}
	var prepared *blobstore.PreparedWorkUnitArtifacts
	if len(completed.GetExportedArtifacts()) > 0 || len(report.Artifacts) > 0 {
		if s.blobService == nil {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: "invalid exported artifact: blob service unavailable"}, false, now)
		}
		artReq, err := buildWorkUnitArtifactRequest(eval.ID, *wu.LeaseID, completed.GetExportedArtifacts(), nil, report, wu.Kind == store.WorkUnitKindAggregate, now)
		if errors.Is(err, blobstore.ErrInvalidArtifact) {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
		}
		prepared, err = s.blobService.PrepareWorkUnitArtifactsTx(ctx, tx, artReq)
		if errors.Is(err, blobstore.ErrInvalidArtifact) {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
		}
		if err != nil {
			return commitEffects{}, err
		}
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return commitEffects{}, err
	}
	if len(raw) > gradereport.MaxAutoReportBytes {
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "REPORT_SIZE_EXCEEDED", message: "Canonical Grade Report exceeds the report size limit."}, false, now)
	}
	if prepared != nil {
		if err := s.blobService.CommitWorkUnitArtifactsTx(ctx, tx, prepared); err != nil {
			if errors.Is(err, blobstore.ErrInvalidArtifact) {
				return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
			}
			return commitEffects{}, err
		}
	}

	inlineSummary := truncateUTF8(report.Summary, 4096)
	record := store.EvaluationReport{EvaluationID: eval.ID, ReportJSON: raw, CreatedAt: now}
	if len(raw) > MaxInlineReportBytes {
		object, err := s.putInternalJSON(ctx, tx, raw, store.BlobOwnerReportOverflow, eval.ID)
		if err != nil {
			return commitEffects{}, err
		}
		inline := gradereport.GradeReport{
			Verdict: report.Verdict, NormalizedScore: report.NormalizedScore,
			RawScore: report.RawScore, RawMaxScore: report.RawMaxScore, Summary: inlineSummary,
			InternalFullReportRef: &gradereport.ArtifactRefReport{
				Name: "grade-report.json", SHA256: object.SHA256, SizeBytes: object.SizeBytes,
				Kind: "blob", Purpose: store.BlobOwnerReportOverflow, Visibility: store.BlobVisibilityHidden, MediaType: object.MediaType,
			},
		}
		record.InternalFullReportSHA256 = &object.SHA256
		record.ReportJSON, err = json.Marshal(inline)
		if err != nil {
			return commitEffects{}, err
		}
	}
	if err := s.evaluations.InsertReportOnceTx(ctx, tx, record); err != nil {
		return commitEffects{}, err
	}
	outcome := store.UnitOutcomePassed
	if err := s.workUnits.MarkTerminalTx(ctx, tx, wu.ID, store.WorkUnitStatusSucceeded, *wu.LeaseID, seq, &outcome, nil, now); err != nil {
		return commitEffects{}, err
	}
	verdictLabel := status
	if report.Verdict != nil && strings.TrimSpace(*report.Verdict) != "" {
		verdictLabel = strings.TrimSpace(*report.Verdict)
	}
	return commitEffects{
		evalTerminal: true,
		parentEvalID: eval.ParentEvaluationID,
		revisionID:   effectiveRevisionID(sub, eval),
		verdict:      verdictLabel,
		evalDuration: now.Sub(eval.CreatedAt),
	}, s.lifecycle.FinalizeAutoTx(ctx, tx, sub, eval, status, report.Verdict, report.NormalizedScore, inlineSummary, now)
}

// Only the frozen manual grading contract opts into practice without a reviewer.
// A successful preflight is not a correctness verdict or a set of earned points.
func practiceReport(rev store.ProblemRevision) *gradereport.GradeReport {
	var cfg struct {
		Grading struct {
			Mode string `json:"mode"`
		} `json:"manual_grading"`
	}
	if json.Unmarshal(rev.ProblemConfigJSON, &cfg) != nil || (cfg.Grading.Mode != manualgrading.Holistic && cfg.Grading.Mode != manualgrading.Analytic) {
		return nil
	}
	verdict := gradereport.VerdictSelfCheck
	return &gradereport.GradeReport{Verdict: &verdict}
}

func (s *Scheduler) resolvePluginIDForSubmission(ctx context.Context, revisionID uuid.UUID) string {
	rev, err := s.problems.GetRevision(ctx, revisionID)
	if err != nil {
		return "unknown"
	}
	return rev.PluginID
}

func buildWorkUnitArtifactRequest(
	evalID uuid.UUID,
	leaseID uuid.UUID,
	artifacts []*simulsysv1.ArtifactRef,
	namedOutputs map[string]*simulsysv1.ArtifactRef,
	report *gradereport.GradeReport,
	allowPriorEvalReportAttachments bool,
	now time.Time,
) (blobstore.WorkUnitArtifactRequest, error) {
	req := blobstore.WorkUnitArtifactRequest{
		EvaluationID:                          evalID,
		LeaseID:                               leaseID,
		Report:                                report,
		AllowPriorEvaluationReportAttachments: allowPriorEvalReportAttachments,
		Now:                                   now,
	}
	if len(artifacts) > 0 {
		req.Exported = make([]gradereport.ArtifactRefReport, 0, len(artifacts))
		for _, art := range artifacts {
			rep, err := protoArtifactToClaim(art)
			if err != nil {
				return blobstore.WorkUnitArtifactRequest{}, err
			}
			req.Exported = append(req.Exported, rep)
		}
	}
	if len(namedOutputs) > 0 {
		req.NamedOutputs = make(map[string]gradereport.ArtifactRefReport, len(namedOutputs))
		for slot, ref := range namedOutputs {
			rep, err := protoArtifactToClaim(ref)
			if err != nil {
				return blobstore.WorkUnitArtifactRequest{}, err
			}
			req.NamedOutputs[slot] = rep
		}
	}
	return req, nil
}

func protoArtifactToClaim(a *simulsysv1.ArtifactRef) (gradereport.ArtifactRefReport, error) {
	if a == nil {
		return gradereport.ArtifactRefReport{}, fmt.Errorf("%w: nil artifact ref", blobstore.ErrInvalidArtifact)
	}
	rep := protoArtifactToReport(a)
	switch a.GetPurpose() {
	case simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT:
		rep.Purpose = store.BlobOwnerReportAttachment
	case simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE:
		rep.Purpose = store.BlobOwnerIntermediateArtifact
	default:
		rep.Purpose = a.GetPurpose().String()
	}
	return rep, nil
}

func (s *Scheduler) putInternalJSON(ctx context.Context, tx pgx.Tx, data []byte, owner string, id uuid.UUID) (blobstore.StoredBlobResult, error) {
	return s.blobService.PutBlobWithReferenceTx(ctx, tx, bytes.NewReader(data), blobstore.PutOptions{
		MediaType: "application/json", ExpectedSize: int64(len(data)), MaxSize: int64(len(data)),
	}, blobstore.ReferenceSpec{OwnerType: owner, OwnerID: id.String(), Visibility: store.BlobVisibilityHidden})
}

type failure struct {
	category string
	message  string
	details  any
	stderr   string
}

func pluginFailure(e *simulsysv1.StructuredError) (failure, bool) {
	cat := strings.TrimSpace(e.GetCategory())
	message := e.GetMessage()
	if message == "" {
		message = "Work Unit failed on Judge Node."
	}
	switch e.GetCode() {
	case simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID:
		cat = "PROBLEM_CONFIG_INVALID"
	case simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR:
		if cat == "" || cat == "PROBLEM_CONFIG_INVALID" {
			cat = "TRANSIENT_INFRA_ERROR"
		}
	default:
		if cat == "" || cat == "PROBLEM_CONFIG_INVALID" {
			cat = "PLUGIN_EXECUTION_FAILED"
		}
	}
	var details any
	if raw := e.GetDetailsJson(); raw != "" {
		if err := json.Unmarshal([]byte(raw), &details); err != nil {
			details = raw
		}
		details = redact.Map(map[string]any{"details": details})["details"]
	}
	return failure{truncateUTF8(redact.String(cat), 128), redact.String(message), details, redact.String(e.GetStderrTail())},
		e.GetCode() == simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR
}

func (s *Scheduler) failAttemptTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, wu store.WorkUnit, seq *int64, fail failure, retry bool, now time.Time) (commitEffects, error) {
	diagRes, err := BuildDiagnosticSummary(wu.DiagnosticSummaryJSON, eval.ID, wu.NodeID, wu.LeaseID, wu.AttemptNo, fail, now)
	if err != nil {
		return commitEffects{}, err
	}
	if diagRes.Overflowed {
		object, err := s.putInternalJSON(ctx, tx, diagRes.FullJSON, store.BlobOwnerDiagnosticOverflow, wu.ID)
		if err != nil {
			return commitEffects{}, err
		}
		if err := s.workUnits.SetDiagnosticOverflowTx(ctx, tx, wu.ID, &object.SHA256); err != nil {
			return commitEffects{}, err
		}
	} else if wu.DiagnosticOverflowSHA256 != nil {
		if err := s.workUnits.SetDiagnosticOverflowTx(ctx, tx, wu.ID, nil); err != nil {
			return commitEffects{}, err
		}
	}
	raw := diagRes.InlineJSON

	if retry && wu.AttemptNo < wu.MaxAttempts {
		return commitEffects{}, s.workUnits.RetryTx(ctx, tx, wu, seq, raw, now)
	}
	if seq == nil {
		if err := s.workUnits.FailUnreportedTx(ctx, tx, wu.ID, raw, now); err != nil {
			return commitEffects{}, err
		}
	} else {
		outcome := store.UnitOutcomeFailed
		if err := s.workUnits.MarkTerminalTx(ctx, tx, wu.ID, store.WorkUnitStatusFailed, *wu.LeaseID, *seq, &outcome, raw, now); err != nil {
			return commitEffects{}, err
		}
	}
	canceledUnits, err := s.workUnits.CancelOpenForEvaluationTx(ctx, tx, eval.ID, now)
	if err != nil {
		return commitEffects{}, err
	}
	verdict := gradereport.VerdictSystemError
	return commitEffects{
		canceledUnits: canceledUnits,
		cancelReason:  "evaluation_failed",
		evalTerminal:  true,
		parentEvalID:  eval.ParentEvaluationID,
		revisionID:    effectiveRevisionID(sub, eval),
		verdict:       verdict,
		evalDuration:  now.Sub(eval.CreatedAt),
	}, s.lifecycle.FinalizeAutoTx(ctx, tx, sub, eval, gradereport.StatusFailed, &verdict, nil, safeFailureMessage, now)
}
