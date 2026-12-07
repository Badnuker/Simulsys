package blobstore

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"

	"simulsys/internal/panel/store"
)

// GCHealthSnapshot captures thread-safe in-memory telemetry of recent BlobStore GC runs
// for Panel's OpsStatus API and 5th red-flag alerting (ADR-0010).
type GCHealthSnapshot struct {
	LastRunAt           *time.Time `json:"last_run_at,omitempty"`
	LastOutcome         string     `json:"last_outcome"`
	ConsecutiveFailures int        `json:"consecutive_failures"`
}

// GCSweepStats summarizes the result of a single two-phase Mark-and-Sweep GC cycle.
type GCSweepStats struct {
	Marked         int  `json:"marked"`
	DeletedBlobs   int  `json:"deleted_blobs"`
	FailedDeletes  int  `json:"failed_deletes"`
	SkippedLocked  bool `json:"skipped_locked"`
}

// GC executes two-phase 'deleting' Mark-and-Sweep garbage collection for BlobStore.
type GC struct {
	svc         *Service
	gracePeriod time.Duration
	batchSize   int

	mu                  sync.RWMutex
	lastRunAt           *time.Time
	lastOutcome         string
	consecutiveFailures int
	onRun               func(outcome string)
}

// NewGC constructs a two-phase GC runner for svc with the specified orphan grace period (default 1h).
func NewGC(svc *Service, gracePeriod time.Duration) *GC {
	if gracePeriod <= 0 {
		gracePeriod = DefaultGCGracePeriod
	}
	return &GC{
		svc:         svc,
		gracePeriod: gracePeriod,
		batchSize:   200,
		lastOutcome: "never",
	}
}

// SetOnRun registers an optional callback invoked after each RunSweep with outcome ("ok", "error", "skipped_locked").
func (g *GC) SetOnRun(fn func(outcome string)) {
	g.mu.Lock()
	g.onRun = fn
	g.mu.Unlock()
}

// HealthSnapshot returns the latest thread-safe GC health telemetry.
func (g *GC) HealthSnapshot() GCHealthSnapshot {
	g.mu.RLock()
	defer g.mu.RUnlock()
	var ts *time.Time
	if g.lastRunAt != nil {
		t := *g.lastRunAt
		ts = &t
	}
	return GCHealthSnapshot{
		LastRunAt:           ts,
		LastOutcome:         g.lastOutcome,
		ConsecutiveFailures: g.consecutiveFailures,
	}
}

func (g *GC) recordRun(outcome string) {
	now := g.svc.clk.Now().UTC()
	g.mu.Lock()
	g.lastRunAt = &now
	g.lastOutcome = outcome
	switch outcome {
	case "ok":
		g.consecutiveFailures = 0
	case "error":
		g.consecutiveFailures++
	}
	cb := g.onRun
	g.mu.Unlock()
	if cb != nil {
		cb(outcome)
	}
}

// RunSweep executes both Phase 1 (Mark -> 'deleting') and Phase 2 (idempotent disk delete -> DB delete),
// serialized across the database via PostgreSQL advisory lock BlobGCLockKey.
func (g *GC) RunSweep(ctx context.Context) (stats GCSweepStats, retErr error) {
	defer func() {
		switch {
		case retErr != nil || stats.FailedDeletes > 0:
			g.recordRun("error")
		case stats.SkippedLocked:
			g.recordRun("skipped_locked")
		default:
			g.recordRun("ok")
		}
	}()

	conn, err := g.svc.pool.Acquire(ctx)
	if err != nil {
		return GCSweepStats{}, fmt.Errorf("gc acquire conn: %w", err)
	}
	defer conn.Release()

	var locked bool
	if err := conn.QueryRow(ctx, "SELECT pg_try_advisory_lock($1)", store.BlobGCLockKey).Scan(&locked); err != nil {
		return GCSweepStats{}, fmt.Errorf("gc acquire advisory lock: %w", err)
	}
	if !locked {
		return GCSweepStats{SkippedLocked: true}, nil
	}
	defer func() {
		unlockCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_, _ = conn.Exec(unlockCtx, "SELECT pg_advisory_unlock($1)", store.BlobGCLockKey)
	}()

	marked, err := g.RunMarkPhase(ctx)
	if err != nil {
		return GCSweepStats{}, err
	}

	deleted, failed, err := g.RunSweepDeletingPhase(ctx)
	return GCSweepStats{
		Marked:        len(marked),
		DeletedBlobs:  deleted,
		FailedDeletes: failed,
	}, err
}

// RunMarkPhase executes GC Phase 1: locks eligible unreferenced blob_objects older than gracePeriod
// with FOR UPDATE SKIP LOCKED and transitions them to status='deleting'.
func (g *GC) RunMarkPhase(ctx context.Context) ([]string, error) {
	now := g.svc.clk.Now().UTC()
	graceCutoff := now.Add(-g.gracePeriod)

	var allMarked []string
	for {
		if err := ctx.Err(); err != nil {
			return allMarked, err
		}
		batch, more, err := g.svc.dbStore.MarkGCTargets(ctx, graceCutoff, now, int32(g.batchSize))
		if err != nil {
			return allMarked, err
		}
		allMarked = append(allMarked, batch...)
		if !more {
			break
		}
	}
	return allMarked, nil
}

// RunSweepDeletingPhase executes GC Phase 2: scans all status='deleting' rows (including rows
// left behind by a prior Panel crash), idempotently deletes each disk object (ignoring ENOENT),
// and removes the blob_objects row only after disk deletion is confirmed.
func (g *GC) RunSweepDeletingPhase(ctx context.Context) (deleted int, failed int, err error) {
	now := g.svc.clk.Now().UTC()
	seenFailed := make(map[string]struct{})

	for {
		if err := ctx.Err(); err != nil {
			return deleted, failed, err
		}
		targets, err := g.svc.dbStore.ListDeletingObjects(ctx, g.batchSize)
		if err != nil {
			return deleted, failed, err
		}
		if len(targets) == 0 {
			break
		}

		progressed := false
		for _, sha := range targets {
			if _, skip := seenFailed[sha]; skip {
				continue
			}
			if err := ctx.Err(); err != nil {
				return deleted, failed, err
			}

			// Step 2a: Idempotently remove disk object first (ignores ENOENT).
			// Never delete DB row until physical deletion succeeds so crashes remain self-healing.
			if delErr := g.svc.backend.Delete(ctx, sha); delErr != nil {
				failed++
				seenFailed[sha] = struct{}{}
				continue
			}

			// Step 2b: Finalize DB row (preserves pruned_at tombstones, removes expired non-tombstones & stale manifests).
			var removedDatasets []string
			txErr := store.WithTx(ctx, g.svc.pool, func(ctx context.Context, tx pgx.Tx) error {
				var fErr error
				removedDatasets, fErr = g.svc.dbStore.FinalizeDeletingObjectTx(ctx, tx, sha, now)
				return fErr
			})
			if txErr != nil {
				failed++
				seenFailed[sha] = struct{}{}
				continue
			}

			// Step 2c: Clean up any single-node hardlink view for expired datasets whose manifest was swept.
			if g.svc.localFS != nil {
				for _, dsDigest := range removedDatasets {
					_ = g.svc.localFS.RemoveDatasetView(dsDigest)
				}
			}

			deleted++
			progressed = true
		}

		if !progressed || len(targets) < g.batchSize {
			break
		}
	}
	return deleted, failed, nil
}

// RunBackground runs periodic two-phase GC sweeps on interval using the injected Clock until ctx is canceled.
func (g *GC) RunBackground(ctx context.Context, interval time.Duration, logger *slog.Logger) {
	if interval <= 0 {
		return
	}
	if logger == nil {
		logger = slog.Default()
	}
	ticker := g.svc.clk.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C():
			stats, err := g.RunSweep(ctx)
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				logger.Warn("blobstore gc sweep failed", "err", err)
				continue
			}
			if stats.Marked > 0 || stats.DeletedBlobs > 0 || stats.FailedDeletes > 0 {
				logger.Info("blobstore gc sweep completed",
					"marked", stats.Marked,
					"deleted_blobs", stats.DeletedBlobs,
					"failed_deletes", stats.FailedDeletes,
				)
			}
		}
	}
}
