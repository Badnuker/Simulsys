package store

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Work Unit kinds.
const (
	WorkUnitKindSingleShot  = "single_shot"
	WorkUnitKindPlan        = "plan"
	WorkUnitKindExecuteUnit = "execute_unit"
	WorkUnitKindAggregate   = "aggregate"
)

// Execution Class labels stored in work_units.execution_class.
const (
	ExecutionClassLightweight    = "lightweight"
	ExecutionClassIsolatedSingle = "isolated_single"
	ExecutionClassHeavyParallel  = "heavy_parallel"
)

// 4-tier scheduling priorities stored in work_units.priority.
const (
	WorkUnitPriorityInteractiveRealtime = "interactive_realtime"
	WorkUnitPriorityNormalSubmission    = "normal_submission"
	WorkUnitPrioritySingleRejudge       = "single_rejudge"
	WorkUnitPriorityBatchRejudge        = "batch_rejudge"
)

// Work Unit discrete lifecycle statuses.
const (
	WorkUnitStatusQueued     = "Queued"
	WorkUnitStatusDispatched = "Dispatched"
	WorkUnitStatusSucceeded  = "Succeeded"
	WorkUnitStatusFailed     = "Failed"
	WorkUnitStatusCanceled   = "Canceled"
	WorkUnitStatusSkipped    = "Skipped"
)

// Unit outcomes.
const (
	UnitOutcomePassed = "PASSED"
	UnitOutcomeFailed = "FAILED"
)

// WorkUnit mirrors a row in work_units (discrete transitions only; zero 5s heartbeat DB writes).
type WorkUnit struct {
	ID                       uuid.UUID
	EvaluationID             uuid.UUID
	StageID                  string
	UnitID                   string
	Kind                     string
	ExecutionClass           string
	Priority                 string
	Status                   string
	NodeID                   *uuid.UUID
	AttemptNo                int
	MaxAttempts              int
	LeaseID                  *uuid.UUID
	CommittedLeaseID         *uuid.UUID
	CommittedSeqNo           *int64
	UnitPayloadJSON          []byte
	UnitOutcome              *string
	NamedOutputsJSON         []byte
	UnitResultJSON           []byte
	UnitMetadataJSON         []byte
	UnmatchableSince         *time.Time
	DiagnosticSummaryJSON    []byte
	DiagnosticOverflowSHA256 *string
	DispatchedAt             *time.Time
	FinishedAt               *time.Time
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

// WorkUnitStore provides typed SQL-first PostgreSQL access to work_units.
type WorkUnitStore struct {
	pool *pgxpool.Pool
}

func NewWorkUnitStore(pool *pgxpool.Pool) *WorkUnitStore {
	return &WorkUnitStore{pool: pool}
}

func (s *WorkUnitStore) CreateTx(ctx context.Context, tx pgx.Tx, wu WorkUnit) error {
	payload := wu.UnitPayloadJSON
	if len(payload) == 0 {
		payload = []byte(`{}`)
	}
	_, err := tx.Exec(ctx, `
		INSERT INTO work_units (
			id, evaluation_id, stage_id, unit_id, kind, execution_class, priority,
			status, node_id, attempt_no, max_attempts, lease_id,
			committed_lease_id, committed_seq_no, unit_payload_json,
			unit_outcome, named_outputs_json, unit_result_json, unit_metadata_json,
			unmatchable_since, diagnostic_summary_json, diagnostic_overflow_sha256,
			dispatched_at, finished_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11, $12,
			$13, $14, $15,
			$16, $17, $18, $19,
			$20, $21, $22,
			$23, $24, $25, $26
		)`,
		wu.ID, wu.EvaluationID, wu.StageID, wu.UnitID, wu.Kind, wu.ExecutionClass, wu.Priority,
		wu.Status, wu.NodeID, wu.AttemptNo, wu.MaxAttempts, wu.LeaseID,
		wu.CommittedLeaseID, wu.CommittedSeqNo, payload,
		wu.UnitOutcome, wu.NamedOutputsJSON, wu.UnitResultJSON, wu.UnitMetadataJSON,
		wu.UnmatchableSince, wu.DiagnosticSummaryJSON, wu.DiagnosticOverflowSHA256,
		wu.DispatchedAt, wu.FinishedAt, wu.CreatedAt, wu.UpdatedAt,
	)
	if IsUniqueViolation(err) {
		return ErrConflict
	}
	return err
}

// CreateIdempotentTx inserts a Work Unit keyed by (evaluation_id, stage_id, unit_id), returning
// (true, nil) if inserted or (false, nil) if already present.
func (s *WorkUnitStore) CreateIdempotentTx(ctx context.Context, tx pgx.Tx, wu WorkUnit) (bool, error) {
	payload := wu.UnitPayloadJSON
	if len(payload) == 0 {
		payload = []byte(`{}`)
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO work_units (
			id, evaluation_id, stage_id, unit_id, kind, execution_class, priority,
			status, node_id, attempt_no, max_attempts, lease_id,
			committed_lease_id, committed_seq_no, unit_payload_json,
			unit_outcome, named_outputs_json, unit_result_json, unit_metadata_json,
			unmatchable_since, diagnostic_summary_json, diagnostic_overflow_sha256,
			dispatched_at, finished_at, created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5, $6, $7,
			$8, $9, $10, $11, $12,
			$13, $14, $15,
			$16, $17, $18, $19,
			$20, $21, $22,
			$23, $24, $25, $26
		)
		ON CONFLICT (evaluation_id, stage_id, unit_id) DO NOTHING`,
		wu.ID, wu.EvaluationID, wu.StageID, wu.UnitID, wu.Kind, wu.ExecutionClass, wu.Priority,
		wu.Status, wu.NodeID, wu.AttemptNo, wu.MaxAttempts, wu.LeaseID,
		wu.CommittedLeaseID, wu.CommittedSeqNo, payload,
		wu.UnitOutcome, wu.NamedOutputsJSON, wu.UnitResultJSON, wu.UnitMetadataJSON,
		wu.UnmatchableSince, wu.DiagnosticSummaryJSON, wu.DiagnosticOverflowSHA256,
		wu.DispatchedAt, wu.FinishedAt, wu.CreatedAt, wu.UpdatedAt,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s *WorkUnitStore) GetByID(ctx context.Context, id uuid.UUID) (WorkUnit, error) {
	return scanWorkUnit(s.pool.QueryRow(ctx, selectWorkUnitCols+` WHERE id = $1`, id))
}

func (s *WorkUnitStore) GetForUpdateTx(ctx context.Context, tx pgx.Tx, id uuid.UUID) (WorkUnit, error) {
	return scanWorkUnit(tx.QueryRow(ctx, selectWorkUnitCols+` WHERE id = $1 FOR UPDATE`, id))
}

func (s *WorkUnitStore) GetByLeaseIDForUpdateTx(ctx context.Context, tx pgx.Tx, leaseID uuid.UUID) (WorkUnit, error) {
	return scanWorkUnit(tx.QueryRow(ctx, selectWorkUnitCols+` WHERE lease_id = $1 FOR UPDATE`, leaseID))
}

// FindCommittedByLeaseSeqTx checks whether (lease_id, seq_no) was already durably committed,
// enabling idempotent WorkUnitAck(ACCEPTED) replay even after Panel restart.
func (s *WorkUnitStore) FindCommittedByLeaseSeqTx(ctx context.Context, tx pgx.Tx, leaseID uuid.UUID, seqNo int64) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM work_units
			WHERE committed_lease_id = $1
			  AND committed_seq_no = $2
		)`, leaseID, seqNo).Scan(&exists)
	return exists, err
}

// HasReportReceiptTx recognizes a committed report only for the node that sent it.
func (s *WorkUnitStore) HasReportReceiptTx(ctx context.Context, tx pgx.Tx, nodeID, leaseID uuid.UUID, seqNo int64) (bool, error) {
	var exists bool
	err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM work_units
			WHERE committed_lease_id = $1 AND committed_seq_no = $2 AND node_id = $3
			UNION ALL
			SELECT 1 FROM work_unit_retry_receipts
			WHERE lease_id = $1 AND seq_no = $2 AND node_id = $3)`,
		leaseID, seqNo, nodeID,
	).Scan(&exists)
	return exists, err
}

// LockArtifactUploadLeaseTx fences data-plane publication against a terminal or reassigned Work Unit.
func LockArtifactUploadLeaseTx(ctx context.Context, tx pgx.Tx, workUnit, node, lease uuid.UUID) error {
	var id uuid.UUID
	err := tx.QueryRow(ctx, `
		SELECT id FROM work_units
		WHERE id = $1 AND node_id = $2 AND lease_id = $3 AND status = 'Dispatched'
		FOR SHARE`, workUnit, node, lease).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNotFound
	}
	return err
}

// RetryTx fences the old lease while retaining the attempt count and diagnostics.
func (s *WorkUnitStore) RetryTx(ctx context.Context, tx pgx.Tx, wu WorkUnit, seqNo *int64, diagnostic []byte, now time.Time) error {
	if seqNo != nil {
		if _, err := tx.Exec(ctx, `
			INSERT INTO work_unit_retry_receipts (lease_id, work_unit_id, node_id, seq_no)
			VALUES ($1, $2, $3, $4)`, wu.LeaseID, wu.ID, wu.NodeID, *seqNo); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `
		UPDATE work_units SET status = 'Queued', node_id = NULL, lease_id = NULL,
			dispatched_at = NULL, diagnostic_summary_json = $2, updated_at = $3
		WHERE id = $1`, wu.ID, diagnostic, now)
	return err
}

// DispatchCandidate is the narrow, resident view of a Queued Work Unit.
type DispatchCandidate struct {
	ID, EvaluationID, UserID, SubmissionID, RevisionID uuid.UUID
	StageID, UnitID                                    string
	Kind, ExecutionClass, Priority                     string
	AttemptNo                                          int
	UnitPayloadJSON                                    []byte
	UnmatchableSince                                   *time.Time
	UpdatedAt                                          time.Time
}

const selectDispatchCandidatesSQL = `
	SELECT w.id, w.evaluation_id, s.user_id, s.id AS submission_id,
		COALESCE(e.problem_revision_id, s.problem_revision_id) AS problem_revision_id,
		w.stage_id, w.unit_id,
		w.kind, w.execution_class, w.priority, w.attempt_no,
		w.unit_payload_json, w.unmatchable_since, w.updated_at
	FROM work_units w
	JOIN evaluations e ON e.id = w.evaluation_id
	JOIN submissions s ON s.id = e.submission_id`

func (s *WorkUnitStore) ListDispatchCandidates(ctx context.Context) ([]DispatchCandidate, error) {
	rows, err := s.pool.Query(ctx, selectDispatchCandidatesSQL+`
		WHERE w.status = 'Queued' AND e.status IN ('Pending', 'Running')
		ORDER BY w.updated_at, w.id`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DispatchCandidate])
}

func (s *WorkUnitStore) GetDispatchCandidates(ctx context.Context, ids []uuid.UUID) ([]DispatchCandidate, error) {
	rows, err := s.pool.Query(ctx, selectDispatchCandidatesSQL+`
		WHERE w.id = ANY($1::uuid[]) AND w.status = 'Queued' AND e.status IN ('Pending', 'Running')`, ids)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[DispatchCandidate])
}

// ListInFlight loads only leases needing reconciliation during startup.
func (s *WorkUnitStore) ListInFlight(ctx context.Context) ([]WorkUnit, error) {
	rows, err := s.pool.Query(ctx, selectWorkUnitCols+`
		WHERE w.status = 'Dispatched' AND EXISTS (
			SELECT 1 FROM evaluations e WHERE e.id = w.evaluation_id AND e.status IN ('Pending', 'Running'))`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkUnits(rows)
}

func (s *WorkUnitStore) SetUnmatchableSince(ctx context.Context, id uuid.UUID, since *time.Time) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE work_units SET unmatchable_since = $2
		WHERE id = $1 AND status = 'Queued' AND unmatchable_since IS DISTINCT FROM $2`, id, since)
	return err
}

func (s *WorkUnitStore) CountUnmatchableBefore(ctx context.Context, before time.Time) (int, error) {
	var count int
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM work_units w JOIN evaluations e ON e.id = w.evaluation_id
		WHERE w.status = 'Queued' AND w.unmatchable_since < $1 AND e.status IN ('Pending', 'Running')`, before).Scan(&count)
	return count, err
}

// FailUnreportedTx records a failure that has no committed node report to acknowledge.
func (s *WorkUnitStore) FailUnreportedTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, diagnostic []byte, now time.Time) error {
	_, err := tx.Exec(ctx, `
		UPDATE work_units SET status = 'Failed', unit_outcome = 'FAILED', diagnostic_summary_json = $2,
			unmatchable_since = NULL, finished_at = $3, updated_at = $3
		WHERE id = $1`, id, diagnostic, now)
	return err
}

func (s *WorkUnitStore) SetDiagnosticOverflowTx(ctx context.Context, tx pgx.Tx, id uuid.UUID, sha256 *string) error {
	_, err := tx.Exec(ctx, `UPDATE work_units SET diagnostic_overflow_sha256 = $2 WHERE id = $1`, id, sha256)
	return err
}

// CancelOpenForEvaluationTx cancels queued and dispatched units and returns the leases to notify.
func (s *WorkUnitStore) CancelOpenForEvaluationTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID, now time.Time) ([]WorkUnit, error) {
	rows, err := tx.Query(ctx, `
		UPDATE work_units AS w SET status = 'Canceled', unmatchable_since = NULL, finished_at = $2, updated_at = $2
		WHERE evaluation_id = $1 AND status IN ('Queued', 'Dispatched')
		RETURNING `+workUnitCols, evaluationID, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkUnits(rows)
}

// SkipOpenByIDsTx marks open (Queued or Dispatched) Work Units matching ids as Skipped and returns
// the updated rows (preserving node_id/lease_id for any previously Dispatched units so Panel can
// broadcast CancelWorkUnit post-commit).
func (s *WorkUnitStore) SkipOpenByIDsTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID, ids []uuid.UUID, now time.Time) ([]WorkUnit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `
		UPDATE work_units AS w
		SET status = 'Skipped',
		    unmatchable_since = NULL,
		    finished_at = $3,
		    updated_at = $3
		WHERE evaluation_id = $1
		  AND id = ANY($2::uuid[])
		  AND status IN ('Queued', 'Dispatched')
		RETURNING `+workUnitCols, evaluationID, ids, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkUnits(rows)
}

func (s *WorkUnitStore) PruneFinishedBefore(ctx context.Context, before time.Time) error {
	_, err := s.pool.Exec(ctx, `
		DELETE FROM work_units w USING evaluations e
		WHERE w.evaluation_id = e.id AND e.status IN ('Completed', 'Failed', 'Canceled')
			AND e.finished_at < $1`, before)
	return err
}

// ListByEvaluation returns all Work Units belonging to evaluationID ordered by created_at ASC.
func (s *WorkUnitStore) ListByEvaluation(ctx context.Context, evaluationID uuid.UUID) ([]WorkUnit, error) {
	rows, err := s.pool.Query(ctx, selectWorkUnitCols+` WHERE evaluation_id = $1 ORDER BY created_at ASC, id ASC`, evaluationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkUnits(rows)
}

// ListByEvaluationTimeline returns all Work Units for evaluationID ordered by stage_id, unit_id, attempt_no ASC
// for Admin troubleshooting timelines.
func (s *WorkUnitStore) ListByEvaluationTimeline(ctx context.Context, evaluationID uuid.UUID) ([]WorkUnit, error) {
	rows, err := s.pool.Query(ctx, selectWorkUnitCols+` WHERE evaluation_id = $1 ORDER BY stage_id ASC, unit_id ASC, attempt_no ASC, created_at ASC, id ASC`, evaluationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkUnits(rows)
}

// ListByEvaluationTx returns all Work Units belonging to evaluationID within an active transaction.
func (s *WorkUnitStore) ListByEvaluationTx(ctx context.Context, tx pgx.Tx, evaluationID uuid.UUID) ([]WorkUnit, error) {
	rows, err := tx.Query(ctx, selectWorkUnitCols+` WHERE evaluation_id = $1 ORDER BY created_at ASC, id ASC`, evaluationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkUnits(rows)
}

// ListQueued returns all currently Queued Work Units ordered by created_at ASC.
func (s *WorkUnitStore) ListQueued(ctx context.Context) ([]WorkUnit, error) {
	rows, err := s.pool.Query(ctx, selectWorkUnitCols+` WHERE status = 'Queued' ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanWorkUnits(rows)
}

// MarkDispatchedTx executes Write-Ahead Lease persistence BEFORE sending DispatchWorkUnit to a Judge Node.
func (s *WorkUnitStore) MarkDispatchedTx(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	nodeID uuid.UUID,
	attemptNo int,
	leaseID uuid.UUID,
	now time.Time,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE work_units
		SET status = 'Dispatched',
		    node_id = $2,
		    attempt_no = $3,
		    lease_id = $4,
		    unmatchable_since = NULL,
		    dispatched_at = $5,
		    updated_at = $5
		WHERE id = $1 AND status = 'Queued'`,
		id, nodeID, attemptNo, leaseID, now,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// MarkTerminalTx transitions a Dispatched Work Unit to Succeeded or Failed and records
// (committed_lease_id, committed_seq_no) for idempotent post-commit ACK replay.
func (s *WorkUnitStore) MarkTerminalTx(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	status string,
	leaseID uuid.UUID,
	seqNo int64,
	unitOutcome *string,
	diagnosticSummaryJSON []byte,
	now time.Time,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE work_units
		SET status = $2,
		    committed_lease_id = $3,
		    committed_seq_no = $4,
		    unit_outcome = $5,
		    diagnostic_summary_json = COALESCE($6, diagnostic_summary_json),
		    finished_at = $7,
		    updated_at = $7
		WHERE id = $1 AND status = 'Dispatched' AND lease_id = $3`,
		id, status, leaseID, seqNo, unitOutcome, diagnosticSummaryJSON, now,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

// MarkExecuteUnitTerminalTx transitions a Dispatched ExecuteUnit Work Unit to Succeeded,
// durably persisting its outcome, named_outputs_json, Panel-stamped unit_result_json, and unit_metadata_json.
func (s *WorkUnitStore) MarkExecuteUnitTerminalTx(
	ctx context.Context,
	tx pgx.Tx,
	id uuid.UUID,
	leaseID uuid.UUID,
	seqNo int64,
	unitOutcome string,
	namedOutputsJSON []byte,
	unitResultJSON []byte,
	unitMetadataJSON []byte,
	now time.Time,
) error {
	tag, err := tx.Exec(ctx, `
		UPDATE work_units
		SET status = 'Succeeded',
		    committed_lease_id = $2,
		    committed_seq_no = $3,
		    unit_outcome = $4,
		    named_outputs_json = $5,
		    unit_result_json = $6,
		    unit_metadata_json = $7,
		    finished_at = $8,
		    updated_at = $8
		WHERE id = $1 AND status = 'Dispatched' AND lease_id = $2`,
		id, leaseID, seqNo, unitOutcome, namedOutputsJSON, unitResultJSON, unitMetadataJSON, now,
	)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrConflict
	}
	return nil
}

const workUnitCols = `w.id, w.evaluation_id, w.stage_id, w.unit_id, w.kind, w.execution_class, w.priority,
	w.status, w.node_id, w.attempt_no, w.max_attempts, w.lease_id,
	w.committed_lease_id, w.committed_seq_no, w.unit_payload_json,
	w.unit_outcome, w.named_outputs_json, w.unit_result_json, w.unit_metadata_json,
	w.unmatchable_since, w.diagnostic_summary_json, w.diagnostic_overflow_sha256,
	w.dispatched_at, w.finished_at, w.created_at, w.updated_at`

const selectWorkUnitCols = `SELECT ` + workUnitCols + ` FROM work_units w`

func scanWorkUnit(row rowScanner) (WorkUnit, error) {
	return scanWorkUnitWith(row)
}

func scanWorkUnitWith(row rowScanner, extra ...any) (WorkUnit, error) {
	var wu WorkUnit
	values := []any{
		&wu.ID, &wu.EvaluationID, &wu.StageID, &wu.UnitID, &wu.Kind, &wu.ExecutionClass, &wu.Priority,
		&wu.Status, &wu.NodeID, &wu.AttemptNo, &wu.MaxAttempts, &wu.LeaseID,
		&wu.CommittedLeaseID, &wu.CommittedSeqNo, &wu.UnitPayloadJSON,
		&wu.UnitOutcome, &wu.NamedOutputsJSON, &wu.UnitResultJSON, &wu.UnitMetadataJSON,
		&wu.UnmatchableSince, &wu.DiagnosticSummaryJSON, &wu.DiagnosticOverflowSHA256,
		&wu.DispatchedAt, &wu.FinishedAt, &wu.CreatedAt, &wu.UpdatedAt,
	}
	err := row.Scan(append(values, extra...)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return WorkUnit{}, ErrNotFound
	}
	return wu, err
}

func scanWorkUnits(rows pgx.Rows) ([]WorkUnit, error) {
	var out []WorkUnit
	for rows.Next() {
		wu, err := scanWorkUnit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, wu)
	}
	return out, rows.Err()
}
