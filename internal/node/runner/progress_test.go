package runner_test

import (
	"bytes"
	"sync"
	"testing"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/runner"
	"simulsys/internal/shared/clock"
)

func TestProgressCoalescer_200msWindow_And64KBLogCap(t *testing.T) {
	fc := clock.NewFake(time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC))

	var mu sync.Mutex
	var emitted []*simulsysv1.WorkUnitProgress
	c := runner.NewProgressCoalescer("lease-1", fc, func(p *simulsysv1.WorkUnitProgress) {
		mu.Lock()
		emitted = append(emitted, p)
		mu.Unlock()
	})
	defer c.Close()

	// Multiple rapid updates inside a single 200ms window must coalesce into 1 progress message.
	c.Record(1, 10, []byte("line-1\n"))
	fc.Advance(50 * time.Millisecond)
	c.Record(2, 10, []byte("line-2\n"))
	fc.Advance(50 * time.Millisecond)
	c.Record(3, 10, []byte("line-3\n"))

	mu.Lock()
	if len(emitted) != 0 {
		mu.Unlock()
		t.Fatalf("expected 0 emissions before 200ms window elapses, got %d", len(emitted))
	}
	mu.Unlock()

	fc.Advance(100 * time.Millisecond)
	waitCondition(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(emitted) == 1
	})

	mu.Lock()
	first := emitted[0]
	mu.Unlock()
	if first.LeaseId != "lease-1" || first.SeqNo != 1 || first.CompletedCases != 3 || first.TotalCases != 10 {
		t.Fatalf("unexpected coalesced progress: %+v", first)
	}
	if string(first.LogChunk) != "line-1\nline-2\nline-3\n" {
		t.Fatalf("unexpected coalesced log_chunk: %q", string(first.LogChunk))
	}

	// Cumulative log_chunk across multiple flushes MUST NEVER exceed 64KB (65536 bytes).
	bigChunk := bytes.Repeat([]byte("A"), 40*1024)
	c.Record(4, 10, bigChunk)
	fc.Advance(200 * time.Millisecond)
	waitCondition(t, 2*time.Second, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return len(emitted) == 2
	})

	c.Record(5, 10, bigChunk)
	c.Flush()

	mu.Lock()
	totalBytes := 0
	for _, msg := range emitted {
		totalBytes += len(msg.LogChunk)
	}
	mu.Unlock()
	if totalBytes != runner.MaxWorkUnitLogBytes {
		t.Fatalf("expected cumulative log_chunk capped at exactly %d bytes, got %d", runner.MaxWorkUnitLogBytes, totalBytes)
	}

	// Further log writes after cap is reached produce empty log_chunk while still reporting case progress.
	c.Record(10, 10, []byte("overflow-ignored"))
	c.Flush()
	mu.Lock()
	last := emitted[len(emitted)-1]
	mu.Unlock()
	if last.CompletedCases != 10 || len(last.LogChunk) != 0 {
		t.Fatalf("expected progress without overflow log after 64KB cap, got cases=%d logLen=%d", last.CompletedCases, len(last.LogChunk))
	}
}

func waitCondition(t *testing.T, timeout time.Duration, fn func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s", timeout)
}
