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
	exports, err := s.verifyReportExportedArtifactsTx(ctx, tx, eval.ID, wu.Kind, *wu.LeaseID, report, completed.GetExportedArtifacts(), now)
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
	if err := s.registerWorkUnitArtifactsTx(ctx, tx, eval.ID, exports); err != nil {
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
	if s.blobService != nil {
		expiresAt := now.UTC().Add(blobstore.DefaultIntermediateArtifactTTL)
		if _, err := s.blobService.Store().SetIntermediateArtifactExpiryTx(ctx, tx, eval.ID.String(), expiresAt); err != nil {
			return err
		}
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

type artifactExportKey struct {
	purpose string
	digest  string
}

type artifactPublication struct {
	digest     string
	size       int64
	purpose    string
	visibility string
	mediaType  string
	existing   bool
}

func (s *Scheduler) verifyWorkUnitArtifactsTx(
	ctx context.Context,
	tx pgx.Tx,
	evalID uuid.UUID,
	leaseID uuid.UUID,
	artifacts []*simulsysv1.ArtifactRef,
	namedOutputs map[string]*simulsysv1.ArtifactRef,
	now time.Time,
) (map[artifactExportKey]artifactPublication, map[string]gradereport.ArtifactRefReport, error) {
	if len(artifacts) == 0 && len(namedOutputs) == 0 {
		return nil, nil, nil
	}
	if s.blobService == nil {
		return nil, nil, fmt.Errorf("%w: blob service unavailable", errInvalidArtifact)
	}
	quotas := s.blobService.Quotas()
	exports := make(map[artifactExportKey]artifactPublication, len(artifacts)+len(namedOutputs))

	validateOne := func(art *simulsysv1.ArtifactRef) (artifactPublication, error) {
		if art == nil {
			return artifactPublication{}, fmt.Errorf("%w: nil artifact ref", errInvalidArtifact)
		}
		digest, err := blobstore.NormalizeSHA256(art.GetSha256())
		if err != nil || art.GetSizeBytes() < 0 {
			return artifactPublication{}, fmt.Errorf("%w: invalid digest or size", errInvalidArtifact)
		}
		var purpose string
		var sizeCap int64
		var visibility string
		switch art.GetPurpose() {
		case simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT:
			purpose = store.BlobOwnerReportAttachment
			sizeCap = quotas.MaxReportAttachment
			visibility = protoVisibilityToStore(art.GetVisibility())
			if visibility == "" {
				return artifactPublication{}, fmt.Errorf("%w: invalid visibility for report_attachment", errInvalidArtifact)
			}
		case simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE:
			purpose = store.BlobOwnerIntermediateArtifact
			sizeCap = quotas.MaxIntermediateArtifact
			visibility = store.BlobVisibilityHidden
		default:
			return artifactPublication{}, fmt.Errorf("%w: unsupported artifact purpose %v", errInvalidArtifact, art.GetPurpose())
		}

		key := artifactExportKey{purpose: purpose, digest: digest}
		if prior, ok := exports[key]; ok {
			if prior.size != art.GetSizeBytes() || prior.visibility != visibility {
				return artifactPublication{}, fmt.Errorf("%w: inconsistent declarations for one digest", errInvalidArtifact)
			}
			return prior, nil
		}

		obj, err := s.blobService.Store().GetLeaseArtifactTx(ctx, tx, leaseID.String(), digest, now)
		if errors.Is(err, store.ErrNotFound) || err == nil && (obj.Status != store.BlobStatusActive || obj.SizeBytes != art.GetSizeBytes()) {
			return artifactPublication{}, fmt.Errorf("%w: no matching upload from the completing lease", errInvalidArtifact)
		}
		if err != nil {
			return artifactPublication{}, err
		}
		if sizeCap > 0 && obj.SizeBytes > sizeCap {
			return artifactPublication{}, fmt.Errorf("%w: %s size %d exceeds limit %d", errInvalidArtifact, purpose, obj.SizeBytes, sizeCap)
		}
		pub := artifactPublication{
			digest:     digest,
			size:       obj.SizeBytes,
			purpose:    purpose,
			visibility: visibility,
			mediaType:  obj.MediaType,
		}
		exports[key] = pub
		return pub, nil
	}

	for _, art := range artifacts {
		if _, err := validateOne(art); err != nil {
			return nil, nil, err
		}
	}

	var canonicalNamed map[string]gradereport.ArtifactRefReport
	if len(namedOutputs) > 0 {
		canonicalNamed = make(map[string]gradereport.ArtifactRefReport, len(namedOutputs))
		for _, slot := range slices.Sorted(maps.Keys(namedOutputs)) {
			if strings.TrimSpace(slot) == "" {
				return nil, nil, fmt.Errorf("%w: empty named_output slot", errInvalidArtifact)
			}
			ref := namedOutputs[slot]
			pub, err := validateOne(ref)
			if err != nil {
				return nil, nil, err
			}
			rep := protoArtifactToReport(ref)
			rep.SHA256 = pub.digest
			rep.SizeBytes = pub.size
			rep.Purpose = pub.purpose
			rep.Visibility = pub.visibility
			rep.MediaType = pub.mediaType
			canonicalNamed[slot] = rep
		}
	}

	// Enforce cumulative per-evaluation intermediate artifact cap (1 GiB default).
	hasIntermediate := false
	for k := range exports {
		if k.purpose == store.BlobOwnerIntermediateArtifact {
			hasIntermediate = true
			break
		}
	}
	if hasIntermediate {
		existingMap, err := s.blobService.Store().ListIntermediateArtifactSizesTx(ctx, tx, evalID.String())
		if err != nil {
			return nil, nil, err
		}
		var totalBytes int64
		for _, sz := range existingMap {
			totalBytes += sz
		}
		for key, pub := range exports {
			if key.purpose != store.BlobOwnerIntermediateArtifact {
				continue
			}
			if _, exists := existingMap[pub.digest]; exists {
				pub.existing = true
				exports[key] = pub
				continue
			}
			totalBytes += pub.size
		}
		if quotas.MaxEvaluationIntermediateTotal > 0 && totalBytes > quotas.MaxEvaluationIntermediateTotal {
			return nil, nil, fmt.Errorf("%w: evaluation intermediate artifacts total %d exceeds limit %d", errInvalidArtifact, totalBytes, quotas.MaxEvaluationIntermediateTotal)
		}
	}

	return exports, canonicalNamed, nil
}

func (s *Scheduler) verifyReportExportedArtifactsTx(
	ctx context.Context,
	tx pgx.Tx,
	evalID uuid.UUID,
	workUnitKind string,
	leaseID uuid.UUID,
	report *gradereport.GradeReport,
	artifacts []*simulsysv1.ArtifactRef,
	now time.Time,
) (map[artifactExportKey]artifactPublication, error) {
	if len(artifacts) == 0 && len(report.Artifacts) == 0 {
		return nil, nil
	}
	exports, _, err := s.verifyWorkUnitArtifactsTx(ctx, tx, evalID, leaseID, artifacts, nil, now)
	if err != nil {
		return nil, err
	}
	for i := range report.Artifacts {
		ref := &report.Artifacts[i]
		digest, err := blobstore.NormalizeSHA256(ref.SHA256)
		vis := gradereport.NormalizeVisibility(ref.Visibility)
		if err != nil || vis == "" {
			return nil, fmt.Errorf("%w: report artifact has invalid digest or visibility", errInvalidArtifact)
		}
		published, ok := exports[artifactExportKey{purpose: store.BlobOwnerReportAttachment, digest: digest}]
		if ok {
			if published.size != ref.SizeBytes || published.visibility != vis {
				return nil, fmt.Errorf("%w: report artifact does not match its export", errInvalidArtifact)
			}
			ref.SHA256, ref.Visibility, ref.MediaType, ref.Purpose = digest, published.visibility, published.mediaType, store.BlobOwnerReportAttachment
			continue
		}
		// In Aggregate, allow referencing report_attachments already registered by upstream ExecuteUnits of this Evaluation.
		if workUnitKind == store.WorkUnitKindAggregate && s.blobService != nil {
			obj, err := s.blobService.Store().GetEvaluationReportAttachmentTx(ctx, tx, evalID.String(), digest, vis)
			if err == nil && obj.SizeBytes == ref.SizeBytes {
				ref.SHA256, ref.Visibility, ref.MediaType, ref.Purpose = digest, vis, obj.MediaType, store.BlobOwnerReportAttachment
				continue
			}
			if err != nil && !errors.Is(err, store.ErrNotFound) {
				return nil, err
			}
		}
		return nil, fmt.Errorf("%w: report artifact does not match its export", errInvalidArtifact)
	}
	return exports, nil
}

func (s *Scheduler) registerWorkUnitArtifactsTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID, exports map[artifactExportKey]artifactPublication) error {
	if len(exports) == 0 {
		return nil
	}
	// Roll back all registrations on a bad reference, without aborting the outer failure transition.
	nested, err := tx.Begin(ctx)
	if err != nil {
		return err
	}
	defer nested.Rollback(ctx)

	keys := slices.SortedFunc(maps.Keys(exports), func(a, b artifactExportKey) int {
		if a.purpose != b.purpose {
			return strings.Compare(a.purpose, b.purpose)
		}
		return strings.Compare(a.digest, b.digest)
	})
	for _, key := range keys {
		pub := exports[key]
		if pub.existing {
			continue
		}
		// Both report_attachment and in-flight intermediate_artifact start with expires_at = NULL.
		// When the Evaluation enters ANY terminal state, finalizeTx / CancelEvaluation sets
		// expires_at = finished_at + 24h on all intermediate_artifact references of evaluationID.
		_, err = s.blobService.RegisterReferenceTx(ctx, nested, blobstore.ReferenceSpec{
			BlobSHA256: pub.digest,
			OwnerType:  pub.purpose,
			OwnerID:    evaluationID.String(),
			Visibility: pub.visibility,
			Permanent:  true,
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
