package clock

import (
	"sync"
	"time"
)

// Timer abstracts time.Timer for deterministic testing.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
	Reset(d time.Duration) bool
}

// Ticker abstracts time.Ticker for deterministic testing.
type Ticker interface {
	C() <-chan time.Time
	Stop()
	Reset(d time.Duration)
}

// Clock provides wall time and timer primitives.
type Clock interface {
	Now() time.Time
	Since(t time.Time) time.Duration
	NewTimer(d time.Duration) Timer
	NewTicker(d time.Duration) Ticker
}

// RealClock delegates directly to the standard library time package.
type RealClock struct{}

func NewReal() *RealClock {
	return &RealClock{}
}

func (RealClock) Now() time.Time {
	return time.Now().UTC()
}

func (c RealClock) Since(t time.Time) time.Duration {
	return c.Now().Sub(t)
}

func (RealClock) NewTimer(d time.Duration) Timer {
	return &realTimer{t: time.NewTimer(d)}
}

func (RealClock) NewTicker(d time.Duration) Ticker {
	return &realTicker{t: time.NewTicker(d)}
}

type realTimer struct {
	t *time.Timer
}

func (r *realTimer) C() <-chan time.Time        { return r.t.C }
func (r *realTimer) Stop() bool                 { return r.t.Stop() }
func (r *realTimer) Reset(d time.Duration) bool { return r.t.Reset(d) }

type realTicker struct {
	t *time.Ticker
}

func (r *realTicker) C() <-chan time.Time   { return r.t.C }
func (r *realTicker) Stop()                 { r.t.Stop() }
func (r *realTicker) Reset(d time.Duration) { r.t.Reset(d) }

// FakeClock is a thread-safe controllable Clock for deterministic tests.
type FakeClock struct {
	mu      sync.Mutex
	now     time.Time
	waiters []*fakeWaiter
}

type fakeWaiter struct {
	clock    *FakeClock
	ch       chan time.Time
	deadline time.Time
	period   time.Duration // 0 for timer, >0 for ticker
	active   bool
}

func NewFake(initial time.Time) *FakeClock {
	return &FakeClock{
		now: initial.UTC(),
	}
}

func (f *FakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now
}

func (f *FakeClock) Since(t time.Time) time.Duration {
	return f.Now().Sub(t)
}

func (f *FakeClock) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = t.UTC()
	f.fireLocked()
}

func (f *FakeClock) Advance(d time.Duration) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.now = f.now.Add(d)
	f.fireLocked()
}

func (f *FakeClock) fireLocked() {
	for _, w := range f.waiters {
		if !w.active || w.deadline.After(f.now) {
			continue
		}
		fireAt := w.deadline
		if w.period > 0 {
			for !w.deadline.After(f.now) {
				fireAt = w.deadline
				w.deadline = w.deadline.Add(w.period)
			}
			select {
			case w.ch <- fireAt:
			default:
			}
		} else {
			w.active = false
			select {
			case w.ch <- fireAt:
			default:
			}
		}
	}
}

func (f *FakeClock) NewTimer(d time.Duration) Timer {
	f.mu.Lock()
	defer f.mu.Unlock()
	w := &fakeWaiter{
		clock:    f,
		ch:       make(chan time.Time, 1),
		deadline: f.now.Add(d),
		active:   true,
	}
	f.waiters = append(f.waiters, w)
	if d <= 0 {
		f.fireLocked()
	}
	return &fakeTimer{w: w}
}

func (f *FakeClock) NewTicker(d time.Duration) Ticker {
	if d <= 0 {
		panic("clock: non-positive interval for NewTicker")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	w := &fakeWaiter{
		clock:    f,
		ch:       make(chan time.Time, 1),
		deadline: f.now.Add(d),
		period:   d,
		active:   true,
	}
	f.waiters = append(f.waiters, w)
	return &fakeTicker{w: w}
}

type fakeTimer struct {
	w *fakeWaiter
}

func (t *fakeTimer) C() <-chan time.Time { return t.w.ch }

func (t *fakeTimer) Stop() bool {
	t.w.clock.mu.Lock()
	defer t.w.clock.mu.Unlock()
	wasActive := t.w.active
	t.w.active = false
	return wasActive
}

func (t *fakeTimer) Reset(d time.Duration) bool {
	t.w.clock.mu.Lock()
	defer t.w.clock.mu.Unlock()
	wasActive := t.w.active
	t.w.deadline = t.w.clock.now.Add(d)
	t.w.active = true
	if d <= 0 {
		t.w.clock.fireLocked()
	}
	return wasActive
}

type fakeTicker struct {
	w *fakeWaiter
}

func (t *fakeTicker) C() <-chan time.Time { return t.w.ch }

func (t *fakeTicker) Stop() {
	t.w.clock.mu.Lock()
	defer t.w.clock.mu.Unlock()
	t.w.active = false
}

func (t *fakeTicker) Reset(d time.Duration) {
	if d <= 0 {
		panic("clock: non-positive interval for Ticker.Reset")
	}
	t.w.clock.mu.Lock()
	defer t.w.clock.mu.Unlock()
	t.w.period = d
	t.w.deadline = t.w.clock.now.Add(d)
	t.w.active = true
}
