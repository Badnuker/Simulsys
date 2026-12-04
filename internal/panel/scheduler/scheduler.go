package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/panel/blobstore"
	"simulsys/internal/panel/controlplane"
	"simulsys/internal/panel/dataplane"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/redact"
	"simulsys/internal/shared/uuidv7"
)

const (
	// MaxInlineReportBytes is the hard inline JSONB cap for evaluation_reports.report_json (4 MiB).
	MaxInlineReportBytes = 4 * 1024 * 1024
	// MaxDiagnosticSummaryBytes is the hard JSONB cap for work_units.diagnostic_summary_json (16 KiB).
	MaxDiagnosticSummaryBytes = 16 * 1024
	// DefaultWorkUnitDataTokenTTL is the short-lived scoped data-plane token lifetime for a dispatched Work Unit.
	DefaultWorkUnitDataTokenTTL = 10 * time.Minute
	// DefaultSingleShotTimeoutMs is the default lightweight single-shot execution timeout budget.
	DefaultSingleShotTimeoutMs = int64(30_000)
	// MaxReportArtifactUploadBytes is the upper bound for node artifact uploads per Work Unit.
	MaxReportArtifactUploadBytes = 64 * 1024 * 1024
)

// GradebookProjector is the Ticket 08 extension seam invoked inside the exact same PostgreSQL
// transaction as Evaluation finalization and Submission effective score projection, strictly
// BEFORE Panel sends WorkUnitAck(ACCEPTED).
type GradebookProjector interface {
	OnEvaluationFinalizedTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error
}

// GradebookProjectorFunc adapts a plain function to GradebookProjector.
type GradebookProjectorFunc func(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error

func (f GradebookProjectorFunc) OnEvaluationFinalizedTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error {
	return f(ctx, tx, sub, eval)
}

// DiagnosticSummary is the structured sanitized failure summary persisted on work_units (<= 16KB).
type DiagnosticSummary struct {
	EvaluationID  string              `json:"evaluation_id"`
	ErrorCategory string              `json:"error_category"`
	Message       string              `json:"message"`
	Details       any                 `json:"details,omitempty"`
	NodeID        string              `json:"node_id,omitempty"`
	LeaseID       string              `json:"lease_id,omitempty"`
	AttemptNo     int                 `json:"attempt_no,omitempty"`
	StderrTail    string              `json:"stderr_tail,omitempty"`
	Attempts      []DiagnosticAttempt `json:"attempts,omitempty"`
}

// DiagnosticAttempt records a single Work Unit dispatch attempt inside DiagnosticSummary.
type DiagnosticAttempt struct {
	AttemptNo     int       `json:"attempt_no"`
	NodeID        string    `json:"node_id,omitempty"`
	LeaseID       string    `json:"lease_id,omitempty"`
	ErrorCategory string    `json:"error_category,omitempty"`
	Message       string    `json:"message,omitempty"`
	RecordedAt    time.Time `json:"recorded_at"`
}

type leaseReservation struct {
	nodeID uuid.UUID
	class  simulsysv1.ExecutionClass
	budget *simulsysv1.ResourceBudget
}

// Scheduler coordinates two-step hard-filtered Work Unit dispatch, Write-Ahead Lease persistence,
// scoped sim_data_* token minting, dual-side output invariant validation, and Commit-Before-ACK
// terminal persistence over NodeControlService.
type Scheduler struct {
	pool          *pgxpool.Pool
	nodeControl   *controlplane.Service
	dataTokens    *dataplane.TokenEngine
	dataBaseURLFn func() string
	blobStore     *store.BlobStore
	submissions   *store.SubmissionStore
	evaluations   *store.EvaluationStore
	workUnits     *store.WorkUnitStore
	problems      *store.ProblemStore
	plugins       *store.PluginStore
	clk           clock.Clock
	logger        *slog.Logger

	mu                  sync.Mutex
	reservedByLease     map[string]leaseReservation
	gradebookProjectors []GradebookProjector
	wakeCh              chan struct{}
	dispatchMu          sync.Mutex
}

// New constructs a core Panel Scheduler.
func New(
	pool *pgxpool.Pool,
	nodeControl *controlplane.Service,
	dataTokens *dataplane.TokenEngine,
	dataBaseURLFn func() string,
	clk clock.Clock,
	logger *slog.Logger,
) *Scheduler {
	if clk == nil {
		clk = clock.NewReal()
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &Scheduler{
		pool:            pool,
		nodeControl:     nodeControl,
		dataTokens:      dataTokens,
		dataBaseURLFn:   dataBaseURLFn,
		blobStore:       store.NewBlobStore(pool),
		submissions:     store.NewSubmissionStore(pool),
		evaluations:     store.NewEvaluationStore(pool),
		workUnits:       store.NewWorkUnitStore(pool),
		problems:        store.NewProblemStore(pool),
		plugins:         store.NewPluginStore(pool),
		clk:             clk,
		logger:          logger,
		reservedByLease: make(map[string]leaseReservation),
		wakeCh:          make(chan struct{}, 1),
	}
}

// AddGradebookProjector registers a same-transaction gradebook projection hook (Ticket 08 seam).
func (s *Scheduler) AddGradebookProjector(p GradebookProjector) {
	if p == nil {
		return
	}
	s.mu.Lock()
	s.gradebookProjectors = append(s.gradebookProjectors, p)
	s.mu.Unlock()
}

// StreamHooks returns controlplane.StreamHooks wiring node connect, heartbeat, completion, and disconnect
// events into the Scheduler.
func (s *Scheduler) StreamHooks() controlplane.StreamHooks {
	return controlplane.StreamHooks{
		OnNodeHello: func(ctx context.Context, nodeID uuid.UUID, hello *simulsysv1.NodeHello) (keepLeaseIDs, cancelLeaseIDs []string) {
			s.clearNodeReservations(nodeID)
			s.Wake()
			return nil, nil
		},
		OnHeartbeat: func(nodeID uuid.UUID, hb *simulsysv1.CreditAndHeartbeat) {
			s.reconcileNodeReservations(nodeID, hb.GetActiveLeaseIds())
			s.Wake()
		},
		OnWorkUnitCompleted: func(nodeID uuid.UUID, completed *simulsysv1.WorkUnitCompleted) {
			go s.HandleWorkUnitCompleted(nodeID, completed)
		},
		OnNodeDisconnected: func(nodeID uuid.UUID) {
			s.clearNodeReservations(nodeID)
		},
	}
}

// Enqueue wakes the scheduler to dispatch newly created Work Unit(s) immediately.
func (s *Scheduler) Enqueue(_ uuid.UUID) {
	s.Wake()
}

// Wake schedules a non-blocking dispatch pass.
func (s *Scheduler) Wake() {
	select {
	case s.wakeCh <- struct{}{}:
	default:
	}
}

// Run runs the background dispatch loop until ctx is canceled.
func (s *Scheduler) Run(ctx context.Context) {
	// Initial pass for any queued work units already present in DB on startup.
	s.DispatchOnce(ctx)

	ticker := s.clk.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wakeCh:
			s.DispatchOnce(ctx)
		case <-ticker.C():
			s.DispatchOnce(ctx)
		}
	}
}

// DispatchOnce scans Queued Work Units, runs the two-step hard filter, performs Write-Ahead Lease
// persistence (work_units -> Dispatched, evaluations -> Running), mints a scoped sim_data_* token,
// and dispatches DispatchWorkUnit over NodeControlService.
func (s *Scheduler) DispatchOnce(ctx context.Context) {
	s.dispatchMu.Lock()
	defer s.dispatchMu.Unlock()

	queued, err := s.workUnits.ListQueued(ctx)
	if err != nil {
		if ctx.Err() == nil {
			s.logger.Error("scheduler list queued work units failed", "err", err)
		}
		return
	}
	if len(queued) == 0 {
		return
	}

	onlineNodes := s.nodeControl.OnlineNodes()
	if len(onlineNodes) == 0 {
		return
	}

	for _, wu := range queued {
		if ctx.Err() != nil {
			return
		}
		if err := s.tryDispatchWorkUnit(ctx, wu, onlineNodes); err != nil {
			s.logger.Warn("scheduler dispatch work unit failed", "work_unit_id", wu.ID.String(), "err", err)
		}
	}
}

func (s *Scheduler) tryDispatchWorkUnit(ctx context.Context, wu store.WorkUnit, onlineNodes []controlplane.LiveNodeSnapshot) error {
	eval, err := s.evaluations.GetByID(ctx, wu.EvaluationID)
	if err != nil {
		return fmt.Errorf("load evaluation %s: %w", wu.EvaluationID, err)
	}
	if eval.Status != gradereport.StatusPending && eval.Status != gradereport.StatusRunning {
		return nil
	}

	sub, err := s.submissions.GetByID(ctx, eval.SubmissionID)
	if err != nil {
		return fmt.Errorf("load submission %s: %w", eval.SubmissionID, err)
	}
	rev, err := s.problems.GetRevision(ctx, sub.ProblemRevisionID)
	if err != nil {
		return fmt.Errorf("load problem revision %s: %w", sub.ProblemRevisionID, err)
	}

	reqCaps := s.loadRequiredCapabilities(ctx, rev.PluginID, rev.PluginVersion)
	execClass := executionClassToProto(wu.ExecutionClass)
	budget := defaultBudgetForClass(execClass)

	resMap := s.snapshotReservedCredits()
	filterRes := SelectNode(onlineNodes, DispatchRequirement{
		PluginID:             rev.PluginID,
		PluginVersion:        rev.PluginVersion,
		RequiredCapabilities: reqCaps,
		ExecutionClass:       execClass,
		Budget:               budget,
	}, resMap)
	if filterRes.SelectedNode == nil {
		return nil
	}

	targetNodeID := filterRes.SelectedNode.NodeID
	now := s.clk.Now().UTC()
	leaseID := uuidv7.NewAt(now)
	attemptNo := wu.AttemptNo + 1

	// Write-Ahead Lease persistence BEFORE sending DispatchWorkUnit!
	err = store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		lockedSub, err := s.submissions.GetForUpdateTx(ctx, tx, sub.ID)
		if err != nil {
			return err
		}
		lockedEval, err := s.evaluations.GetForUpdateTx(ctx, tx, eval.ID)
		if err != nil {
			return err
		}
		if lockedEval.Status != gradereport.StatusPending && lockedEval.Status != gradereport.StatusRunning {
			return store.ErrConflict
		}
		if err := s.workUnits.MarkDispatchedTx(ctx, tx, wu.ID, targetNodeID, attemptNo, leaseID, now); err != nil {
			return err
		}
		if err := s.evaluations.MarkRunningTx(ctx, tx, eval.ID, now); err != nil {
			return err
		}
		if lockedSub.ActiveEvaluationID != nil && *lockedSub.ActiveEvaluationID == eval.ID && lockedSub.EffectiveStatus == gradereport.StatusPending {
			if err := s.submissions.UpdateEffectiveProjectionTx(ctx, tx, lockedSub.ID, gradereport.StatusRunning, nil, nil, nil); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			return nil
		}
		return fmt.Errorf("write-ahead persist dispatch: %w", err)
	}

	// Mint short-lived scoped sim_data_* token strictly bound to this node, dataset_digest, and unit attachments.
	var datasetDigest string
	if rev.DatasetDigest != nil {
		datasetDigest = *rev.DatasetDigest
	}
	attachmentSHAs := extractAnswerAttachmentSHA256s(sub.AnswerPayloadJSON)
	var dataToken, dataBaseURL string
	if s.dataBaseURLFn != nil {
		dataBaseURL = s.dataBaseURLFn()
	}
	if s.dataTokens != nil {
		tok, tokErr := s.dataTokens.Issue(dataplane.TokenClaims{
			NodeID:               targetNodeID.String(),
			AllowedDatasetDigest: datasetDigest,
			AllowedBlobSHA256s:   attachmentSHAs,
			AllowStagingCommit:   true,
			AllowBlobUpload:      true,
			MaxUploadBytes:       MaxReportArtifactUploadBytes,
		}, DefaultWorkUnitDataTokenTTL)
		if tokErr != nil {
			s.logger.Error("mint scoped work unit data token failed", "work_unit_id", wu.ID.String(), "err", tokErr)
			return tokErr
		}
		dataToken = tok
	}

	s.addReservation(leaseID.String(), leaseReservation{
		nodeID: targetNodeID,
		class:  execClass,
		budget: budget,
	})

	msg := &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Dispatch{
			Dispatch: &simulsysv1.DispatchWorkUnit{
				WorkUnitId:        wu.ID.String(),
				EvaluationId:      eval.ID.String(),
				SubmissionId:      sub.ID.String(),
				LeaseId:           leaseID.String(),
				AttemptNo:         int32(attemptNo),
				Kind:              workUnitKindToProto(wu.Kind),
				ExecutionClass:    execClass,
				PluginId:          rev.PluginID,
				PluginVersion:     rev.PluginVersion,
				ProblemConfigJson: append([]byte(nil), rev.ProblemConfigJSON...),
				DatasetDigest:     datasetDigest,
				AnswerPayloadJson: append([]byte(nil), sub.AnswerPayloadJSON...),
				UnitPayloadJson:   append([]byte(nil), wu.UnitPayloadJSON...),
				Budget:            budget,
				DataAccessToken:   dataToken,
				DataBaseUrl:       dataBaseURL,
			},
		},
	}

	if err := s.nodeControl.SendToNode(targetNodeID, msg); err != nil {
		s.removeReservation(leaseID.String())
		return fmt.Errorf("send DispatchWorkUnit to node %s: %w", targetNodeID, err)
	}
	return nil
}

// HandleWorkUnitCompleted processes a terminal WorkUnitCompleted message from a Judge Node.
// Hard Invariant: Panel MUST commit work_units + blob_references + evaluations + evaluation_reports
// + submissions score projection (+ gradebook hooks) BEFORE sending WorkUnitAck(ACCEPTED).
func (s *Scheduler) HandleWorkUnitCompleted(nodeID uuid.UUID, completed *simulsysv1.WorkUnitCompleted) {
	if completed == nil {
		return
	}
	leaseStr := strings.TrimSpace(completed.GetLeaseId())
	s.removeReservation(leaseStr)

	leaseID, err := uuid.Parse(leaseStr)
	if err != nil {
		s.sendAck(nodeID, leaseStr, completed.GetSeqNo(), simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE)
		s.sendCancel(nodeID, leaseStr, "invalid lease_id")
		return
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var (
		ackStatus  = simulsysv1.AckStatus_ACK_STATUS_ACCEPTED
		sendCancel bool
	)

	now := s.clk.Now().UTC()

	txErr := store.WithTx(ctx, s.pool, func(ctx context.Context, tx pgx.Tx) error {
		// 1. Idempotent post-commit replay check (survives Panel restart!).
		alreadyCommitted, err := s.workUnits.FindCommittedByLeaseSeqTx(ctx, tx, leaseID, completed.GetSeqNo())
		if err != nil {
			return err
		}
		if alreadyCommitted {
			ackStatus = simulsysv1.AckStatus_ACK_STATUS_ACCEPTED
			return nil
		}

		// 2. Lock work_unit by active lease_id; if missing or non-Dispatched -> STALE_LEASE fencing!
		wu, err := s.workUnits.GetByLeaseIDForUpdateTx(ctx, tx, leaseID)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				ackStatus = simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE
				sendCancel = true
				return nil
			}
			return err
		}
		if wu.Status != store.WorkUnitStatusDispatched || wu.NodeID == nil || *wu.NodeID != nodeID {
			ackStatus = simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE
			sendCancel = true
			return nil
		}

		// 3. Global locking order: ALWAYS lock submissions BEFORE evaluations.
		evalMeta, err := s.evaluations.GetByID(ctx, wu.EvaluationID)
		if err != nil {
			return err
		}
		sub, err := s.submissions.GetForUpdateTx(ctx, tx, evalMeta.SubmissionID)
		if err != nil {
			return err
		}
		eval, err := s.evaluations.GetForUpdateTx(ctx, tx, wu.EvaluationID)
		if err != nil {
			return err
		}

		// If evaluation was already finalized or canceled concurrently, fence the stale lease.
		if eval.Status != gradereport.StatusPending && eval.Status != gradereport.StatusRunning {
			ackStatus = simulsysv1.AckStatus_ACK_STATUS_STALE_LEASE
			sendCancel = true
			return nil
		}

		// 4. Panel-side dual output invariant validation!
		validReport, failCategory, failMsg, failDetails, failStderr := s.validateCompletedPayload(completed)

		if validReport == nil {
			// Attribute to Failed (SystemError); still commit and ACK(ACCEPTED)!
			diagBytes := buildDiagnosticSummaryJSON(DiagnosticSummary{
				EvaluationID:  eval.ID.String(),
				ErrorCategory: failCategory,
				Message:       failMsg,
				Details:       failDetails,
				NodeID:        nodeID.String(),
				LeaseID:       leaseID.String(),
				AttemptNo:     wu.AttemptNo,
				StderrTail:    failStderr,
				Attempts: []DiagnosticAttempt{
					{
						AttemptNo:     wu.AttemptNo,
						NodeID:        nodeID.String(),
						LeaseID:       leaseID.String(),
						ErrorCategory: failCategory,
						Message:       failMsg,
						RecordedAt:    now,
					},
				},
			})

			outcomeFailed := store.UnitOutcomeFailed
			if err := s.workUnits.MarkTerminalTx(ctx, tx, wu.ID, store.WorkUnitStatusFailed, leaseID, completed.GetSeqNo(), &outcomeFailed, diagBytes, now); err != nil {
				return err
			}
			sysErrVerdict := gradereport.VerdictSystemError
			if err := s.evaluations.CompleteAutoTx(ctx, tx, eval.ID, gradereport.StatusFailed, &sysErrVerdict, nil, failCategory+": "+failMsg, now); err != nil {
				return err
			}
			eval.Status = gradereport.StatusFailed
			eval.Verdict = &sysErrVerdict
			eval.AutoNormalizedScore = nil
			eval.EffectiveNormalizedScore = nil

			if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID == eval.ID {
				if err := s.submissions.UpdateEffectiveProjectionTx(ctx, tx, sub.ID, gradereport.StatusFailed, &sysErrVerdict, nil, nil); err != nil {
					return err
				}
				sub.EffectiveStatus = gradereport.StatusFailed
				sub.EffectiveVerdict = &sysErrVerdict
				sub.EffectiveNormalizedScore = nil
			}
			return s.runGradebookProjectorsTx(ctx, tx, sub, eval)
		}

		// Populate dispatch_attempt on Case Runs if plugin omitted it.
		for si := range validReport.Stages {
			for ci := range validReport.Stages[si].CaseRuns {
				if validReport.Stages[si].CaseRuns[ci].DispatchAttempt <= 0 {
					validReport.Stages[si].CaseRuns[ci].DispatchAttempt = int32(wu.AttemptNo)
				}
			}
		}

		// Register blob_references for any exported report attachments inside this SAME transaction.
		if err := s.registerExportedArtifactReferencesTx(ctx, tx, eval.ID, completed.GetExportedArtifacts(), now); err != nil {
			// If an exported artifact references an invalid/missing/deleting blob, reject as SystemError!
			diagBytes := buildDiagnosticSummaryJSON(DiagnosticSummary{
				EvaluationID:  eval.ID.String(),
				ErrorCategory: "INVALID_ARTIFACT_REF",
				Message:       err.Error(),
				NodeID:        nodeID.String(),
				LeaseID:       leaseID.String(),
				AttemptNo:     wu.AttemptNo,
				Attempts: []DiagnosticAttempt{
					{
						AttemptNo:     wu.AttemptNo,
						NodeID:        nodeID.String(),
						LeaseID:       leaseID.String(),
						ErrorCategory: "INVALID_ARTIFACT_REF",
						Message:       err.Error(),
						RecordedAt:    now,
					},
				},
			})
			outcomeFailed := store.UnitOutcomeFailed
			if mErr := s.workUnits.MarkTerminalTx(ctx, tx, wu.ID, store.WorkUnitStatusFailed, leaseID, completed.GetSeqNo(), &outcomeFailed, diagBytes, now); mErr != nil {
				return mErr
			}
			sysErrVerdict := gradereport.VerdictSystemError
			if cErr := s.evaluations.CompleteAutoTx(ctx, tx, eval.ID, gradereport.StatusFailed, &sysErrVerdict, nil, "INVALID_ARTIFACT_REF", now); cErr != nil {
				return cErr
			}
			eval.Status = gradereport.StatusFailed
			eval.Verdict = &sysErrVerdict
			if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID == eval.ID {
				if pErr := s.submissions.UpdateEffectiveProjectionTx(ctx, tx, sub.ID, gradereport.StatusFailed, &sysErrVerdict, nil, nil); pErr != nil {
					return pErr
				}
			}
			return s.runGradebookProjectorsTx(ctx, tx, sub, eval)
		}

		// Persist immutable evaluation_reports row ONCE.
		reportBytes, err := json.Marshal(validReport)
		if err != nil {
			return fmt.Errorf("marshal validated grade report: %w", err)
		}
		if err := s.evaluations.InsertReportOnceTx(ctx, tx, store.EvaluationReport{
			EvaluationID: eval.ID,
			ReportJSON:   reportBytes,
			CreatedAt:    now,
		}); err != nil {
			return err
		}

		outcomePassed := store.UnitOutcomePassed
		if err := s.workUnits.MarkTerminalTx(ctx, tx, wu.ID, store.WorkUnitStatusSucceeded, leaseID, completed.GetSeqNo(), &outcomePassed, nil, now); err != nil {
			return err
		}

		newEvalStatus := gradereport.StatusCompleted
		if completed.GetCompletionMode() == simulsysv1.CompletionMode_COMPLETION_MODE_AWAITING_REVIEW {
			newEvalStatus = gradereport.StatusAwaitingReview
		}

		if err := s.evaluations.CompleteAutoTx(ctx, tx, eval.ID, newEvalStatus, validReport.Verdict, validReport.NormalizedScore, validReport.Summary, now); err != nil {
			return err
		}
		eval.Status = newEvalStatus
		eval.Verdict = validReport.Verdict
		eval.AutoNormalizedScore = validReport.NormalizedScore
		eval.EffectiveNormalizedScore = validReport.NormalizedScore

		// Same-tx effective projection update on submissions when this evaluation is active.
		if sub.ActiveEvaluationID != nil && *sub.ActiveEvaluationID == eval.ID {
			if err := s.submissions.UpdateEffectiveProjectionTx(ctx, tx, sub.ID, newEvalStatus, validReport.Verdict, validReport.NormalizedScore, nil); err != nil {
				return err
			}
			sub.EffectiveStatus = newEvalStatus
			sub.EffectiveVerdict = validReport.Verdict
			sub.EffectiveNormalizedScore = validReport.NormalizedScore
		}

		return s.runGradebookProjectorsTx(ctx, tx, sub, eval)
	})

	if txErr != nil {
		// DB transaction did NOT commit -> MUST NOT send WorkUnitAck(ACCEPTED)!
		// Node retains its local retransmit cache and will retry cleanly.
		s.logger.Error("commit work unit completion failed; withholding WorkUnitAck", "lease_id", leaseStr, "err", txErr)
		return
	}

	// Hard Invariant satisfied: DB transaction committed -> NOW send WorkUnitAck!
	s.sendAck(nodeID, leaseStr, completed.GetSeqNo(), ackStatus)
	if sendCancel {
		s.sendCancel(nodeID, leaseStr, "stale_lease")
	}
	s.Wake()
}

func (s *Scheduler) validateCompletedPayload(completed *simulsysv1.WorkUnitCompleted) (rep *gradereport.GradeReport, failCategory, failMsg string, failDetails any, failStderr string) {
	if !completed.GetSucceeded() {
		cat := "PLUGIN_EXECUTION_FAILED"
		msg := "work unit failed on judge node"
		if se := completed.GetError(); se != nil {
			if strings.TrimSpace(se.GetCategory()) != "" {
				cat = strings.TrimSpace(se.GetCategory())
			}
			if strings.TrimSpace(se.GetMessage()) != "" {
				msg = se.GetMessage()
			}
			if strings.TrimSpace(se.GetDetailsJson()) != "" {
				var parsed any
				if err := json.Unmarshal([]byte(se.GetDetailsJson()), &parsed); err == nil {
					failDetails = parsed
				} else {
					failDetails = se.GetDetailsJson()
				}
			}
			failStderr = se.GetStderrTail()
		}
		return nil, cat, msg, failDetails, failStderr
	}

	rawReport := completed.GetGradeReportJson()
	if len(rawReport) > MaxInlineReportBytes {
		return nil, "REPORT_SIZE_EXCEEDED", fmt.Sprintf("grade_report_json size %d exceeds inline limit %d", len(rawReport), MaxInlineReportBytes), nil, ""
	}

	parsed, err := gradereport.ValidateAutoOutput(completed.GetCompletionMode(), rawReport)
	if err != nil {
		return nil, "INVALID_PLUGIN_OUTPUT", err.Error(), nil, ""
	}
	return parsed, "", "", nil, ""
}

func (s *Scheduler) registerExportedArtifactReferencesTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID, artifacts []*simulsysv1.ArtifactRef, now time.Time) error {
	for _, art := range artifacts {
		if art == nil {
			continue
		}
		digest, err := blobstore.NormalizeSHA256(art.GetSha256())
		if err != nil {
			return fmt.Errorf("invalid exported artifact sha256 %q: %w", art.GetSha256(), err)
		}
		obj, err := s.blobStore.LockObjectForUpdateTx(ctx, tx, digest)
		if err != nil {
			return fmt.Errorf("exported artifact blob %s not found: %w", digest, err)
		}
		if obj.Status == store.BlobStatusDeleting {
			return fmt.Errorf("exported artifact blob %s is deleting", digest)
		}

		vis := protoVisibilityToStore(art.GetVisibility())
		ownerType := store.BlobOwnerReportAttachment
		if art.GetPurpose() == simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE {
			ownerType = store.BlobOwnerIntermediateArtifact
		}
		if err := s.blobStore.InsertReferenceTx(ctx, tx, store.BlobReference{
			ID:         uuidv7.NewAt(now),
			BlobSHA256: digest,
			OwnerType:  ownerType,
			OwnerID:    evaluationID.String(),
			Visibility: vis,
			CreatedAt:  now,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) runGradebookProjectorsTx(ctx context.Context, tx pgx.Tx, sub store.Submission, eval store.Evaluation) error {
	s.mu.Lock()
	projectors := append([]GradebookProjector(nil), s.gradebookProjectors...)
	s.mu.Unlock()
	for _, proj := range projectors {
		if err := proj.OnEvaluationFinalizedTx(ctx, tx, sub, eval); err != nil {
			return err
		}
	}
	return nil
}

func (s *Scheduler) loadRequiredCapabilities(ctx context.Context, pluginID, version string) []string {
	rec, err := s.plugins.GetByIDVersion(ctx, pluginID, version)
	if err != nil {
		return nil
	}
	var m struct {
		BaseCapabilities     []string `json:"base_capabilities"`
		RequiredCapabilities []string `json:"required_capabilities"`
	}
	if err := json.Unmarshal(rec.ManifestJSON, &m); err != nil {
		return nil
	}
	seen := make(map[string]struct{})
	var out []string
	for _, list := range [][]string{m.BaseCapabilities, m.RequiredCapabilities} {
		for _, c := range list {
			c = strings.TrimSpace(c)
			if c == "" {
				continue
			}
			if _, ok := seen[c]; !ok {
				seen[c] = struct{}{}
				out = append(out, c)
			}
		}
	}
	return out
}

func (s *Scheduler) sendAck(nodeID uuid.UUID, leaseID string, seqNo int64, st simulsysv1.AckStatus) {
	_ = s.nodeControl.SendToNode(nodeID, &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_WorkUnitAck{
			WorkUnitAck: &simulsysv1.WorkUnitAck{
				LeaseId: leaseID,
				SeqNo:   seqNo,
				Status:  st,
			},
		},
	})
}

func (s *Scheduler) sendCancel(nodeID uuid.UUID, leaseID, reason string) {
	_ = s.nodeControl.SendToNode(nodeID, &simulsysv1.PanelToNodeMessage{
		Payload: &simulsysv1.PanelToNodeMessage_Cancel{
			Cancel: &simulsysv1.CancelWorkUnit{
				LeaseId: leaseID,
				Reason:  reason,
			},
		},
	})
}

func (s *Scheduler) addReservation(leaseID string, res leaseReservation) {
	s.mu.Lock()
	s.reservedByLease[leaseID] = res
	s.mu.Unlock()
}

func (s *Scheduler) removeReservation(leaseID string) {
	s.mu.Lock()
	delete(s.reservedByLease, leaseID)
	s.mu.Unlock()
}

func (s *Scheduler) clearNodeReservations(nodeID uuid.UUID) {
	s.mu.Lock()
	for lid, res := range s.reservedByLease {
		if res.nodeID == nodeID {
			delete(s.reservedByLease, lid)
		}
	}
	s.mu.Unlock()
}

// reconcileNodeReservations drops Panel-side speculative reservations once the Judge Node's heartbeat
// reports that lease as active (already deducted from AvailableCredits on the node).
func (s *Scheduler) reconcileNodeReservations(nodeID uuid.UUID, activeLeaseIDs []string) {
	if len(activeLeaseIDs) == 0 {
		return
	}
	activeSet := make(map[string]struct{}, len(activeLeaseIDs))
	for _, id := range activeLeaseIDs {
		activeSet[id] = struct{}{}
	}
	s.mu.Lock()
	for lid, res := range s.reservedByLease {
		if res.nodeID == nodeID {
			if _, ok := activeSet[lid]; ok {
				delete(s.reservedByLease, lid)
			}
		}
	}
	s.mu.Unlock()
}

func (s *Scheduler) snapshotReservedCredits() map[uuid.UUID]ReservedCredits {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.reservedByLease) == 0 {
		return nil
	}
	out := make(map[uuid.UUID]ReservedCredits)
	for _, res := range s.reservedByLease {
		cur := out[res.nodeID]
		switch res.class {
		case simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT:
			slots := int32(1)
			if res.budget != nil && res.budget.GetLightweightSlots() > 0 {
				slots = res.budget.GetLightweightSlots()
			}
			cur.LightweightSlots += slots
		case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
			cur.IsolatedSingleSlots++
			if res.budget != nil && res.budget.GetMemoryMb() > 0 {
				cur.IsolatedSingleMemoryMB += res.budget.GetMemoryMb()
			}
		case simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL:
			cores := int32(1)
			if res.budget != nil && res.budget.GetCpuCores() > 0 {
				cores = res.budget.GetCpuCores()
			}
			cur.HeavyParallelCPUCores += cores
			if res.budget != nil && res.budget.GetMemoryMb() > 0 {
				cur.HeavyParallelMemoryMB += res.budget.GetMemoryMb()
			}
		}
		out[res.nodeID] = cur
	}
	return out
}

func executionClassToProto(c string) simulsysv1.ExecutionClass {
	switch c {
	case store.ExecutionClassLightweight:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT
	case store.ExecutionClassIsolatedSingle:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE
	case store.ExecutionClassHeavyParallel:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL
	default:
		return simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT
	}
}

func workUnitKindToProto(k string) simulsysv1.WorkUnitKind {
	switch k {
	case store.WorkUnitKindSingleShot:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT
	case store.WorkUnitKindPlan:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_PLAN
	case store.WorkUnitKindExecuteUnit:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_EXECUTE_UNIT
	case store.WorkUnitKindAggregate:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_AGGREGATE
	default:
		return simulsysv1.WorkUnitKind_WORK_UNIT_KIND_SINGLE_SHOT
	}
}

func defaultBudgetForClass(c simulsysv1.ExecutionClass) *simulsysv1.ResourceBudget {
	switch c {
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT:
		return &simulsysv1.ResourceBudget{
			LightweightSlots: 1,
			TimeoutMs:        DefaultSingleShotTimeoutMs,
		}
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
		return &simulsysv1.ResourceBudget{
			CpuCores:  1,
			MemoryMb:  256,
			TimeoutMs: DefaultSingleShotTimeoutMs,
		}
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL:
		return &simulsysv1.ResourceBudget{
			CpuCores:  1,
			MemoryMb:  512,
			TimeoutMs: DefaultSingleShotTimeoutMs,
		}
	default:
		return &simulsysv1.ResourceBudget{
			LightweightSlots: 1,
			TimeoutMs:        DefaultSingleShotTimeoutMs,
		}
	}
}

func protoVisibilityToStore(v simulsysv1.Visibility) string {
	switch v {
	case simulsysv1.Visibility_VISIBILITY_PUBLIC:
		return store.BlobVisibilityPublic
	case simulsysv1.Visibility_VISIBILITY_AFTER_CLOSE:
		return store.BlobVisibilityAfterClose
	default:
		return store.BlobVisibilityHidden
	}
}

func extractAnswerAttachmentSHA256s(answerPayloadJSON []byte) []string {
	var env struct {
		Attachments []struct {
			SHA256 string `json:"sha256"`
		} `json:"attachments"`
	}
	if err := json.Unmarshal(answerPayloadJSON, &env); err != nil || len(env.Attachments) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(env.Attachments))
	out := make([]string, 0, len(env.Attachments))
	for _, a := range env.Attachments {
		if norm, err := blobstore.NormalizeSHA256(a.SHA256); err == nil {
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				out = append(out, norm)
			}
		}
	}
	return out
}

func buildDiagnosticSummaryJSON(d DiagnosticSummary) []byte {
	d.Message = redact.String(d.Message)
	d.StderrTail = redact.String(d.StderrTail)
	for i := range d.Attempts {
		d.Attempts[i].Message = redact.String(d.Attempts[i].Message)
	}
	if m, ok := d.Details.(map[string]any); ok {
		d.Details = redact.Map(m)
	}

	b, err := json.Marshal(d)
	if err == nil && len(b) <= MaxDiagnosticSummaryBytes {
		return b
	}
	// Truncate stderr_tail & details if over 16KB budget.
	if len(d.StderrTail) > 1024 {
		d.StderrTail = d.StderrTail[:1024] + "...[truncated]"
	}
	d.Details = nil
	if len(d.Message) > 2048 {
		d.Message = d.Message[:2048] + "...[truncated]"
	}
	b, _ = json.Marshal(d)
	if len(b) > MaxDiagnosticSummaryBytes {
		fallback, _ := json.Marshal(DiagnosticSummary{
			EvaluationID:  d.EvaluationID,
			ErrorCategory: d.ErrorCategory,
			Message:       "diagnostic summary truncated to fit 16KB limit",
			NodeID:        d.NodeID,
			LeaseID:       d.LeaseID,
			AttemptNo:     d.AttemptNo,
		})
		return fallback
	}
	return b
}
