package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/migrations"
	"simulsys/internal/panel/store"
	"simulsys/internal/shared/clock"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/uuidv7"
	"simulsys/internal/testkit"
)

func TestStore_SubmissionsEvaluationsWorkUnits_SchemaAndInvariants(t *testing.T) {
	db := testkit.NewTestDB(t)
	ctx := context.Background()
	clk := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))

	if _, err := migrations.Run(ctx, db.Pool, clk); err != nil {
		t.Fatalf("migrations.Run: %v", err)
	}

	now := clk.Now().UTC()
	userID := uuidv7.NewAt(now)
	probID := uuidv7.NewAt(now)
	revID := uuidv7.NewAt(now)

	// Seed user, problem, and revision.
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO users (id, username, email, display_name, password_hash, global_role, is_active, created_at, updated_at)
		VALUES ($1, 'stu_store', 'stu_store@simulsys.local', 'Stu Store', 'hash', 'student', true, $2, $2)
	`, userID, now); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO problems (id, title, statement_md, visibility, plugin_id, plugin_version, draft_config_json, draft_version, created_by, created_at, updated_at)
		VALUES ($1, 'P1', '', 'public', 'builtin.objective', '1.0.0', '{}'::jsonb, 1, $2, $3, $3)
	`, probID, userID, now); err != nil {
		t.Fatalf("seed problem: %v", err)
	}
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO problem_revisions (id, problem_id, revision_no, title, statement_md, plugin_id, plugin_version, problem_config_json, default_scoring_json, published_by, created_at, visibility)
		VALUES ($1, $2, 1, 'P1', '', 'builtin.objective', '1.0.0', '{}'::jsonb, '{}'::jsonb, $3, $4, 'public')
	`, revID, probID, userID, now); err != nil {
		t.Fatalf("seed revision: %v", err)
	}

	subStore := store.NewSubmissionStore(db.Pool)
	evalStore := store.NewEvaluationStore(db.Pool)
	wuStore := store.NewWorkUnitStore(db.Pool)

	subID := uuidv7.NewAt(now)
	evalID := uuidv7.NewAt(now)
	wuID := uuidv7.NewAt(now)

	// Create submission + allocate eval_seq=1 + set active_evaluation_id + create queued work_unit in 1 tx.
	err := store.WithTx(ctx, db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := subStore.CreateTx(ctx, tx, store.Submission{
			ID:                subID,
			UserID:            userID,
			ProblemID:         probID,
			ProblemRevisionID: revID,
			AnswerPayloadJSON: []byte(`{"schema_version":"v1","content":{"q1":"4"},"attachments":[]}`),
			EffectiveStatus:   gradereport.StatusPending,
			CreatedAt:         now,
		}); err != nil {
			return err
		}
		seq, err := subStore.AllocateNextEvalSeqTx(ctx, tx, subID)
		if err != nil {
			return err
		}
		if seq != 1 {
			t.Fatalf("expected initial eval_seq=1, got %d", seq)
		}
		if err := evalStore.CreateTx(ctx, tx, store.Evaluation{
			ID:           evalID,
			SubmissionID: subID,
			EvalSeq:      seq,
			TriggerKind:  store.EvalTriggerInitial,
			Status:       gradereport.StatusPending,
			CreatedAt:    now,
			UpdatedAt:    now,
		}); err != nil {
			return err
		}
		if err := subStore.SetActiveEvaluationTx(ctx, tx, subID, evalID); err != nil {
			return err
		}
		return wuStore.CreateTx(ctx, tx, store.WorkUnit{
			ID:              wuID,
			EvaluationID:    evalID,
			StageID:         "single_shot",
			UnitID:          "single_shot",
			Kind:            store.WorkUnitKindSingleShot,
			ExecutionClass:  store.ExecutionClassLightweight,
			Priority:        store.WorkUnitPriorityNormalSubmission,
			Status:          store.WorkUnitStatusQueued,
			AttemptNo:       0,
			MaxAttempts:     3,
			UnitPayloadJSON: []byte(`{}`),
			CreatedAt:       now,
			UpdatedAt:       now,
		})
	})
	if err != nil {
		t.Fatalf("create submission/eval/wu tx: %v", err)
	}

	// Verify active_evaluation_id is immediately set and RevisionReferenceChecker reports true.
	sub, err := subStore.GetByID(ctx, subID)
	if err != nil {
		t.Fatalf("GetByID submission: %v", err)
	}
	if sub.ActiveEvaluationID == nil || *sub.ActiveEvaluationID != evalID {
		t.Fatalf("expected active_evaluation_id=%s, got %v", evalID, sub.ActiveEvaluationID)
	}

	err = store.WithTx(ctx, db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		referenced, err := subStore.IsRevisionReferenced(ctx, tx, revID)
		if err != nil {
			return err
		}
		if !referenced {
			t.Fatal("expected IsRevisionReferenced=true for submitted revision")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("check revision ref: %v", err)
	}

	// Verify DB CHECK constraint rejects Pending evaluation with non-null verdict!
	badVerdict := gradereport.VerdictAccepted
	err = store.WithTx(ctx, db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		return evalStore.CreateTx(ctx, tx, store.Evaluation{
			ID:           uuidv7.NewAt(now),
			SubmissionID: subID,
			EvalSeq:      2,
			TriggerKind:  store.EvalTriggerSingleRejudge,
			Status:       gradereport.StatusPending,
			Verdict:      &badVerdict,
			CreatedAt:    now,
			UpdatedAt:    now,
		})
	})
	if err == nil {
		t.Fatal("expected PostgreSQL CHECK constraint to reject Pending evaluation with non-null verdict")
	}

	// Verify evaluation_plans table exists (reserved for Slice 3).
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO evaluation_plans (evaluation_id, plan_json, created_at)
		VALUES ($1, '{"stages":[]}'::jsonb, $2)
	`, evalID, now); err != nil {
		t.Fatalf("insert evaluation_plans failed: %v", err)
	}

	// Verify ON DELETE RESTRICT blocks hard-deleting referenced problem_revision.
	if _, err := db.Pool.Exec(ctx, `DELETE FROM problem_revisions WHERE id = $1`, revID); err == nil {
		t.Fatal("expected ON DELETE RESTRICT to block deleting referenced problem_revision")
	} else if !store.IsForeignKeyViolation(err) {
		t.Fatalf("expected FK violation, got %v", err)
	}

	// Verify write-ahead dispatch + terminal commit + idempotent (committed_lease_id, committed_seq_no) lookup.
	leaseID := uuidv7.NewAt(now)
	var nodeID uuid.UUID = uuidv7.NewAt(now)
	if _, err := db.Pool.Exec(ctx, `
		INSERT INTO judge_nodes (id, name, credential_hash, status, created_at, updated_at)
		VALUES ($1, 'n1', $2, 'active', $3, $3)
	`, nodeID, []byte("hashbytes"), now); err != nil {
		t.Fatalf("seed judge_node: %v", err)
	}

	err = store.WithTx(ctx, db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := wuStore.MarkDispatchedTx(ctx, tx, wuID, nodeID, 1, leaseID, now); err != nil {
			return err
		}
		return evalStore.MarkRunningTx(ctx, tx, evalID, now)
	})
	if err != nil {
		t.Fatalf("write-ahead dispatch tx: %v", err)
	}

	score := 1.0
	verdict := gradereport.VerdictAccepted
	err = store.WithTx(ctx, db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		if err := wuStore.MarkTerminalTx(ctx, tx, wuID, store.WorkUnitStatusSucceeded, leaseID, 1, ptrStr(store.UnitOutcomePassed), nil, now); err != nil {
			return err
		}
		if err := evalStore.InsertReportOnceTx(ctx, tx, store.EvaluationReport{
			EvaluationID: evalID,
			ReportJSON:   []byte(`{"verdict":"Accepted","normalized_score":1}`),
			CreatedAt:    now,
		}); err != nil {
			return err
		}
		if err := evalStore.CompleteAutoTx(ctx, tx, evalID, gradereport.StatusCompleted, &verdict, &score, "ok", now); err != nil {
			return err
		}
		return subStore.UpdateEffectiveProjectionTx(ctx, tx, subID, gradereport.StatusCompleted, &verdict, &score, nil)
	})
	if err != nil {
		t.Fatalf("terminal commit tx: %v", err)
	}

	err = store.WithTx(ctx, db.Pool, func(ctx context.Context, tx pgx.Tx) error {
		found, err := wuStore.FindCommittedByLeaseSeqTx(ctx, tx, leaseID, 1)
		if err != nil {
			return err
		}
		if !found {
			t.Fatal("expected FindCommittedByLeaseSeqTx to recognize committed (lease_id, seq_no)")
		}
		return nil
	})
	if err != nil {
		t.Fatalf("FindCommittedByLeaseSeqTx: %v", err)
	}
}

func ptrStr(s string) *string { return &s }
