package agent

import (
	"sync"
	"time"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/shared/clock"
)

const (
	// ProgressCoalesceWindow bounds WorkUnitProgress emission cadence to limit control stream traffic.
	ProgressCoalesceWindow = 200 * time.Millisecond
	// MaxWorkUnitLogBytes enforces the cumulative 64KB log_chunk hard cap per Work Unit.
	MaxWorkUnitLogBytes = 64 * 1024
)

// ProgressCoalescer batches rapid WorkUnitProgress updates over 200ms windows and enforces
// the hard 64KB cumulative LogChunk limit for a single Work Unit.
type ProgressCoalescer struct {
	leaseID string
	clk     clock.Clock
	emit    func(*simulsysv1.WorkUnitProgress)

	mu             sync.Mutex
	closed         bool
	dirty          bool
	seqNo          int64
	completedCases int32
	totalCases     int32
	pendingLog     []byte
	totalLogBytes  int
	timer          clock.Timer
	timerCancel    chan struct{}
	stopCh         chan struct{}
}

func NewProgressCoalescer(leaseID string, clk clock.Clock, emit func(*simulsysv1.WorkUnitProgress)) *ProgressCoalescer {
	if clk == nil {
		clk = clock.NewReal()
	}
	c := &ProgressCoalescer{
		leaseID: leaseID,
		clk:     clk,
		emit:    emit,
		stopCh:  make(chan struct{}),
	}
	return c
}

// Record buffers a progress update and appends logChunk up to the 64KB cumulative cap.
func (c *ProgressCoalescer) Record(completedCases, totalCases int32, logChunk []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return
	}

	c.completedCases = completedCases
	c.totalCases = totalCases
	c.dirty = true

	if len(logChunk) > 0 && c.totalLogBytes < MaxWorkUnitLogBytes {
		remaining := MaxWorkUnitLogBytes - c.totalLogBytes
		if len(logChunk) > remaining {
			logChunk = logChunk[:remaining]
		}
		c.pendingLog = append(c.pendingLog, logChunk...)
		c.totalLogBytes += len(logChunk)
	}

	if c.timer == nil {
		t := c.clk.NewTimer(ProgressCoalesceWindow)
		cancel := make(chan struct{})
		c.timer = t
		c.timerCancel = cancel
		go c.waitTimer(t, cancel)
	}
}

func (c *ProgressCoalescer) waitTimer(t clock.Timer, cancel <-chan struct{}) {
	select {
	case <-t.C():
		c.Flush()
	case <-cancel:
		t.Stop()
	case <-c.stopCh:
		t.Stop()
	}
}

// Flush immediately emits any buffered progress update.
func (c *ProgressCoalescer) Flush() {
	c.mu.Lock()
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if c.timerCancel != nil {
		close(c.timerCancel)
		c.timerCancel = nil
	}
	if !c.dirty || c.emit == nil {
		c.mu.Unlock()
		return
	}
	c.seqNo++
	msg := &simulsysv1.WorkUnitProgress{
		LeaseId:        c.leaseID,
		SeqNo:          c.seqNo,
		CompletedCases: c.completedCases,
		TotalCases:     c.totalCases,
		LogChunk:       append([]byte(nil), c.pendingLog...),
	}
	c.pendingLog = nil
	c.dirty = false
	emit := c.emit
	c.mu.Unlock()

	emit(msg)
}

// Close flushes any pending progress and stops background timers.
func (c *ProgressCoalescer) Close() {
	c.Flush()
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		if c.timer != nil {
			c.timer.Stop()
			c.timer = nil
		}
		close(c.stopCh)
	}
	c.mu.Unlock()
}
