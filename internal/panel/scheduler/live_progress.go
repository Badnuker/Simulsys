package scheduler

import (
	"sync"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/shared/redact"
	"simulsys/internal/shared/stageddag"
)

type liveProgressTracker struct {
	mu    sync.RWMutex
	evals map[uuid.UUID]*evalLiveProgress
}

type evalLiveProgress struct {
	stageOrder []string
	stages     map[string]*stageLiveProgress
	updatedAt  time.Time
}

type stageLiveProgress struct {
	stageID   string
	unitOrder []string
	units     map[string]*unitLiveProgress
}

type unitLiveProgress struct {
	unitID         string
	leaseID        string
	lastSeqNo      int64
	completedCases int32
	totalCases     int32
	logBuf         []byte
	logTruncated   bool
	updatedAt      time.Time
}

func newLiveProgressTracker() *liveProgressTracker {
	return &liveProgressTracker{
		evals: make(map[uuid.UUID]*evalLiveProgress),
	}
}

func (t *liveProgressTracker) Record(
	evalID uuid.UUID,
	stageID, unitID, leaseID string,
	seqNo int64,
	completedCases, totalCases int32,
	logChunk []byte,
	now time.Time,
) {
	if evalID == uuid.Nil || seqNo <= 0 {
		return
	}
	if stageID == "" {
		stageID = "default"
	}
	if unitID == "" {
		unitID = "default"
	}

	var sanitized []byte
	if len(logChunk) > 0 {
		sanitized = []byte(redact.String(string(logChunk)))
	}

	t.mu.Lock()
	defer t.mu.Unlock()

	ev := t.evals[evalID]
	if ev == nil {
		ev = &evalLiveProgress{
			stages: make(map[string]*stageLiveProgress),
		}
		t.evals[evalID] = ev
	}
	st := ev.stages[stageID]
	if st == nil {
		st = &stageLiveProgress{
			stageID: stageID,
			units:   make(map[string]*unitLiveProgress),
		}
		ev.stages[stageID] = st
		ev.stageOrder = append(ev.stageOrder, stageID)
	}
	u := st.units[unitID]
	if u == nil {
		u = &unitLiveProgress{unitID: unitID}
		st.units[unitID] = u
		st.unitOrder = append(st.unitOrder, unitID)
	}
	// Reset per-unit progress if a new dispatch lease takes over after retry.
	if u.leaseID != leaseID {
		u.leaseID = leaseID
		u.lastSeqNo = 0
		u.completedCases = 0
		u.totalCases = 0
		u.logBuf = nil
		u.logTruncated = false
	}
	if seqNo <= u.lastSeqNo {
		return
	}
	u.lastSeqNo = seqNo
	if completedCases >= 0 {
		u.completedCases = completedCases
	}
	if totalCases >= 0 {
		u.totalCases = totalCases
	}
	if len(sanitized) > 0 {
		remaining := stageddag.MaxLiveProgressUnitLogBytes - len(u.logBuf)
		if remaining <= 0 {
			u.logTruncated = true
		} else {
			if len(sanitized) > remaining {
				sanitized = sanitized[:remaining]
				u.logTruncated = true
			}
			u.logBuf = append(u.logBuf, sanitized...)
		}
	}
	u.updatedAt = now
	ev.updatedAt = now
}

func (t *liveProgressTracker) Snapshot(evalID uuid.UUID) *stageddag.LiveProgressSnapshot {
	t.mu.RLock()
	defer t.mu.RUnlock()

	ev := t.evals[evalID]
	if ev == nil {
		return nil
	}
	snap := &stageddag.LiveProgressSnapshot{
		Stages:    make([]stageddag.LiveStageProgress, 0, len(ev.stageOrder)),
		UpdatedAt: ev.updatedAt,
	}
	for _, stageID := range ev.stageOrder {
		st := ev.stages[stageID]
		stSnap := stageddag.LiveStageProgress{
			StageID: st.stageID,
			Units:   make([]stageddag.LiveUnitProgress, 0, len(st.unitOrder)),
		}
		for _, unitID := range st.unitOrder {
			u := st.units[unitID]
			stSnap.CompletedCases += u.completedCases
			stSnap.TotalCases += u.totalCases
			stSnap.Units = append(stSnap.Units, stageddag.LiveUnitProgress{
				UnitID:         u.unitID,
				CompletedCases: u.completedCases,
				TotalCases:     u.totalCases,
				LogTail:        string(u.logBuf),
				LogTruncated:   u.logTruncated,
				UpdatedAt:      u.updatedAt,
			})
		}
		snap.CompletedCases += stSnap.CompletedCases
		snap.TotalCases += stSnap.TotalCases
		snap.Stages = append(snap.Stages, stSnap)
	}
	return snap
}

func (t *liveProgressTracker) Delete(evalID uuid.UUID) {
	t.mu.Lock()
	delete(t.evals, evalID)
	t.mu.Unlock()
}
