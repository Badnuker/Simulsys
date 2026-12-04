package clock_test

import (
	"testing"
	"time"

	"simulsys/internal/shared/clock"
)

func TestFakeClock_AdvanceAndTimers(t *testing.T) {
	base := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	fc := clock.NewFake(base)

	if !fc.Now().Equal(base) {
		t.Fatalf("expected Now()=%v, got %v", base, fc.Now())
	}

	timer := fc.NewTimer(15 * time.Minute)
	ticker := fc.NewTicker(5 * time.Minute)
	defer ticker.Stop()

	// Advancing 4m should fire neither.
	fc.Advance(4 * time.Minute)
	select {
	case <-timer.C():
		t.Fatal("timer fired early")
	case <-ticker.C():
		t.Fatal("ticker fired early")
	default:
	}

	// Advancing 2m (total 6m) should fire ticker at +5m.
	fc.Advance(2 * time.Minute)
	select {
	case tickTime := <-ticker.C():
		want := base.Add(5 * time.Minute)
		if !tickTime.Equal(want) {
			t.Fatalf("expected tick at %v, got %v", want, tickTime)
		}
	default:
		t.Fatal("expected ticker to fire at +5m")
	}

	// Advancing 9m (total 15m) should fire timer at +15m.
	fc.Advance(9 * time.Minute)
	select {
	case fireTime := <-timer.C():
		want := base.Add(15 * time.Minute)
		if !fireTime.Equal(want) {
			t.Fatalf("expected timer at %v, got %v", want, fireTime)
		}
	default:
		t.Fatal("expected timer to fire at +15m")
	}

	if got := fc.Since(base); got != 15*time.Minute {
		t.Fatalf("expected Since=%v, got %v", 15*time.Minute, got)
	}
}
