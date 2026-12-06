package scheduler

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/redact"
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
		sub, eval, err := s.lockEvaluation(ctx, tx, meta.SubmissionID, meta.ID)
		if err != nil || !executionOpen(eval.Status) {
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
	// Only Panel may assign the durable attempt number, overflow reference, and review overlay metadata.
	report.InternalFullReportRef = nil
	report.ScoreOverriddenBy = nil
	if wu.Kind == store.WorkUnitKindAggregate {
		if err := s.applyStagedAttemptAttributionTx(ctx, tx, eval.ID, report); err != nil {
			return commitEffects{}, err
		}
	} else {
		for i := range report.Stages {
			for j := range report.Stages[i].CaseRuns {
				report.Stages[i].CaseRuns[j].DispatchAttempt = int32(wu.AttemptNo)
			}
		}
	}
	exports, err := s.verifyExportedArtifactsTx(ctx, tx, *wu.LeaseID, report, completed.GetExportedArtifacts(), now)
	if errors.Is(err, errInvalidArtifact) {
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
	}
	if err != nil {
		return commitEffects{}, err
	}
	raw, err := json.Marshal(report)
	if err != nil {
		return commitEffects{}, err
	}
	if len(raw) > gradereport.MaxAutoReportBytes {
		return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "REPORT_SIZE_EXCEEDED", message: "Canonical Grade Report exceeds the report size limit."}, false, now)
	}
	if err := s.registerExportedArtifactsTx(ctx, tx, eval.ID, exports); err != nil {
		if errors.Is(err, errInvalidArtifact) {
			return s.failAttemptTx(ctx, tx, sub, eval, wu, &seq, failure{category: "INVALID_ARTIFACT_REF", message: err.Error()}, false, now)
		}
		return commitEffects{}, err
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
	status := gradereport.StatusCompleted
	if completed.GetCompletionMode() == simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW {
		status = gradereport.StatusAwaitingReview
	}
	return commitEffects{evalTerminal: true}, s.finalizeTx(ctx, tx, sub, eval, status, report.Verdict, report.NormalizedScore, inlineSummary, now)
}

func (s *Scheduler) finalizeTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation, status string, verdict *string, score *float64, summary string, now time.Time) error {
	if err := s.evaluations.CompleteAutoTx(ctx, tx, eval.ID, status, verdict, score, summary, now); err != nil {
		return err
	}
	eval.Status, eval.Verdict, eval.Summary = status, verdict, summary
	eval.AutoNormalizedScore, eval.EffectiveNormalizedScore = score, score
	eval.UpdatedAt, eval.FinishedAt = now, &now
	if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID != eval.ID &&
		(status == gradereport.StatusCompleted || status == gradereport.StatusAwaitingReview) &&
		(!sub.HasReviewRecord || eval.ForceOverrideReviewed) {
		switched, err := s.submissions.ActivateReadyRejudgeTx(ctx, tx, sub, eval)
		if err != nil {
			return err
		}
		if switched {
			sub.ActiveEvaluationID = &eval.ID
			sub.LateWaived = false
		}
	}
	return s.projectTx(ctx, tx, sub, eval)
}

func (s *Scheduler) projectTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error {
	if sub.ActiveEvaluationID == nil || *sub.ActiveEvaluationID != eval.ID {
		return nil
	}
	if err := s.submissions.UpdateEffectiveProjectionTx(ctx, tx, sub.ID, eval.Status, eval.Verdict, eval.EffectiveNormalizedScore, nil); err != nil {
		return err
	}
	sub.EffectiveStatus, sub.EffectiveVerdict, sub.EffectiveNormalizedScore = eval.Status, eval.Verdict, eval.EffectiveNormalizedScore
	sub.EffectivePoints = nil
	return s.runGradebookProjectorsTx(ctx, tx, sub, eval)
}

var errInvalidArtifact = errors.New("invalid exported artifact")

type artifactPublication struct {
	size       int64
	visibility string
	mediaType  string
}

func (s *Scheduler) verifyExportedArtifactsTx(ctx context.Context, tx pgx.Tx, leaseID uuid.UUID, report *gradereport.GradeReport, artifacts []*simulsysv1.ArtifactRef, now time.Time) (map[string]artifactPublication, error) {
	if len(artifacts) == 0 && len(report.Artifacts) == 0 {
		return nil, nil
	}
	exports := make(map[string]artifactPublication, len(artifacts))
	for _, art := range artifacts {
		digest, err := blobstore.NormalizeSHA256(art.GetSha256())
		visibility := protoVisibilityToStore(art.GetVisibility())
		if err != nil || art.GetSizeBytes() < 0 || visibility == "" ||
			art.GetPurpose() != simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT {
			return nil, fmt.Errorf("%w: invalid digest, size, visibility or purpose", errInvalidArtifact)
		}
		if prior, ok := exports[digest]; ok {
			if prior.size != art.GetSizeBytes() || prior.visibility != visibility {
				return nil, fmt.Errorf("%w: inconsistent declarations for one digest", errInvalidArtifact)
			}
			continue
		}
		obj, err := s.blobService.Store().GetLeaseArtifactTx(ctx, tx, leaseID.String(), digest, now)
		if errors.Is(err, store.ErrNotFound) || err == nil && (obj.Status != store.BlobStatusActive || obj.SizeBytes != art.GetSizeBytes()) {
			return nil, fmt.Errorf("%w: no matching upload from the completing lease", errInvalidArtifact)
		}
		if err != nil {
			return nil, err
		}
		exports[digest] = artifactPublication{obj.SizeBytes, visibility, obj.MediaType}
	}
	for i := range report.Artifacts {
		ref := &report.Artifacts[i]
		digest, err := blobstore.NormalizeSHA256(ref.SHA256)
		published, ok := exports[digest]
		if err != nil || !ok || published.size != ref.SizeBytes || published.visibility != gradereport.NormalizeVisibility(ref.Visibility) {
			return nil, fmt.Errorf("%w: report artifact does not match its export", errInvalidArtifact)
		}
		ref.SHA256, ref.Visibility, ref.MediaType, ref.Purpose = digest, published.visibility, published.mediaType, store.BlobOwnerReportAttachment
	}
	return exports, nil
}

func (s *Scheduler) registerExportedArtifactsTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID, exports map[string]artifactPublication) error {
	if len(exports) == 0 {
		return nil
	}
	// Roll back all registrations on a bad reference, without aborting the outer failure transition.
	nested, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer nested.Rollback(ctx)
	for _, digest := range slices.Sorted(maps.Keys(exports)) {
		_, err = s.blobService.RegisterReferenceTx(ctx, nested, blobstore.ReferenceSpec{
			BlobSHA256: digest, OwnerType: store.BlobOwnerReportAttachment, OwnerID: evaluationID.String(), Visibility: exports[digest].visibility,
		})
		if errors.Is(err, blobstore.ErrNotFound) || errors.Is(err, blobstore.ErrBlobDeleting) {
			return fmt.Errorf("%w: %v", errInvalidArtifact, err)
		}
		if err != nil {
			return err
		}
	}
	return nested.Commit(ctx)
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
	var previous DiagnosticSummary
	if len(wu.DiagnosticSummaryJSON) > 0 {
		if err := json.Unmarshal(wu.DiagnosticSummaryJSON, &previous); err != nil {
			return commitEffects{}, err
		}
	}
	diag := DiagnosticSummary{
		EvaluationID: eval.ID.String(), ErrorCategory: fail.category,
		Message: fail.message, Details: fail.details, StderrTail: fail.stderr,
		AttemptNo: wu.AttemptNo, Attempts: previous.Attempts,
	}
	if wu.NodeID != nil && wu.LeaseID != nil {
		diag.NodeID, diag.LeaseID = wu.NodeID.String(), wu.LeaseID.String()
		diag.Attempts = append(diag.Attempts, DiagnosticAttempt{
			AttemptNo: wu.AttemptNo, NodeID: diag.NodeID, LeaseID: diag.LeaseID,
			ErrorCategory: fail.category, Message: truncateUTF8(fail.message, 512), RecordedAt: now,
		})
	}
	raw, err := json.Marshal(diag)
	if err != nil {
		return commitEffects{}, err
	}
	if len(raw) > MaxDiagnosticSummaryBytes {
		object, err := s.putInternalJSON(ctx, tx, raw, store.BlobOwnerDiagnosticOverflow, wu.ID)
		if err != nil {
			return commitEffects{}, err
		}
		if err := s.workUnits.SetDiagnosticOverflowTx(ctx, tx, wu.ID, &object.SHA256); err != nil {
			return commitEffects{}, err
		}
		diag.Overflow = true
		diag.Details, diag.StderrTail = nil, ""
		diag.Message = truncateUTF8(diag.Message, 1024)
		// Unusually large configured attempt budgets can overflow the history as well.
		if len(diag.Attempts) > 3 {
			diag.Attempts = diag.Attempts[len(diag.Attempts)-3:]
		}
		for i := range diag.Attempts {
			diag.Attempts[i].Message = truncateUTF8(diag.Attempts[i].Message, 128)
		}
		raw, err = json.Marshal(diag)
		if err != nil {
			return commitEffects{}, err
		}
	} else if wu.DiagnosticOverflowSHA256 != nil {
		if err := s.workUnits.SetDiagnosticOverflowTx(ctx, tx, wu.ID, nil); err != nil {
			return commitEffects{}, err
		}
	}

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
	return commitEffects{canceledUnits: canceledUnits, cancelReason: "evaluation_failed", evalTerminal: true}, s.finalizeTx(ctx, tx, sub, eval, gradereport.StatusFailed, &verdict, nil, safeFailureMessage, now)
}

func truncateUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	end := limit - len("…")
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}
