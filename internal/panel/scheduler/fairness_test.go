package scheduler

import (
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"simulsys/internal/panel/store"
)

func TestDispatchPriority_AgingPreventsStarvation(t *testing.T) {
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	if got := DispatchPriority(store.WorkUnitPriorityInteractiveRealtime, base, base); got != 0 {
		t.Fatalf("interactive tier=%d, want 0", got)
	}
	if got := DispatchPriority(store.WorkUnitPriorityBatchRejudge, base, base); got != 3 {
		t.Fatalf("fresh batch rejudge tier=%d, want 3", got)
	}
	if got := DispatchPriority(store.WorkUnitPriorityBatchRejudge, base, base.Add(2*time.Minute)); got != 1 {
		t.Fatalf("2m-aged batch rejudge tier=%d, want 1", got)
	}
	if got := DispatchPriority(store.WorkUnitPriorityBatchRejudge, base, base.Add(10*time.Minute)); got != 0 {
		t.Fatalf("10m-aged batch rejudge tier=%d, want 0 (clamped)", got)
	}
}

func TestVisitFairly_RoundRobinAndCursorContinuity(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	uA := uuid.MustParse("00000000-0000-0000-0000-000000000001")
	uB := uuid.MustParse("00000000-0000-0000-0000-000000000002")

	type item struct {
		label string
		meta  FairCandidateMeta
	}
	items := []item{
		{label: "A1", meta: FairCandidateMeta{ID: uuid.MustParse("00000000-0000-0000-0000-000000000011"), UserID: uA, Priority: store.WorkUnitPriorityNormalSubmission, UpdatedAt: now}},
		{label: "A2", meta: FairCandidateMeta{ID: uuid.MustParse("00000000-0000-0000-0000-000000000012"), UserID: uA, Priority: store.WorkUnitPriorityNormalSubmission, UpdatedAt: now.Add(time.Second)}},
		{label: "B1", meta: FairCandidateMeta{ID: uuid.MustParse("00000000-0000-0000-0000-000000000013"), UserID: uB, Priority: store.WorkUnitPriorityNormalSubmission, UpdatedAt: now.Add(2 * time.Second)}},
		{label: "B2", meta: FairCandidateMeta{ID: uuid.MustParse("00000000-0000-0000-0000-000000000014"), UserID: uB, Priority: store.WorkUnitPriorityNormalSubmission, UpdatedAt: now.Add(3 * time.Second)}},
	}

	var cursor FairnessCursor
	var order []string
	VisitFairly(&cursor, items, func(it item) FairCandidateMeta { return it.meta }, now.Add(5*time.Second), func(it item) (bool, bool) {
		order = append(order, it.label)
		return true, false
	})
	if !slices.Equal(order, []string{"A1", "B1", "A2", "B2"}) {
		t.Fatalf("expected round-robin [A1 B1 A2 B2], got %v", order)
	}

	// Next pass with only 1 slot available starts after last served user (uB -> wraps to uA).
	var nextOrder []string
	VisitFairly(&cursor, items[:3], func(it item) FairCandidateMeta { return it.meta }, now.Add(5*time.Second), func(it item) (bool, bool) {
		nextOrder = append(nextOrder, it.label)
		return true, true // stop after first dispatch
	})
	if !slices.Equal(nextOrder, []string{"A1"}) {
		t.Fatalf("expected cursor wrap to A1, got %v", nextOrder)
	}
	// Pass after serving uA must now serve uB first!
	var thirdOrder []string
	VisitFairly(&cursor, items[:3], func(it item) FairCandidateMeta { return it.meta }, now.Add(5*time.Second), func(it item) (bool, bool) {
		thirdOrder = append(thirdOrder, it.label)
		return true, true
	})
	if !slices.Equal(thirdOrder, []string{"B1"}) {
		t.Fatalf("expected cursor continuity to B1, got %v", thirdOrder)
	}
}
