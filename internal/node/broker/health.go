package broker

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"simulsys/internal/shared/clock"
)

const (
	// DefaultSidecarProbeInterval matches Judge Node's 5s heartbeat cadence.
	DefaultSidecarProbeInterval = 5 * time.Second
	sidecarProbeTimeout         = 2 * time.Second
)

// SidecarMonitor periodically probes the configured criyle/go-judge sidecar via Ping (Executor.FileList),
// tracks live health state for heartbeats and /readyz, and notifies callers on state transitions.
type SidecarMonitor struct {
	client   SidecarClient
	interval time.Duration
	clk      clock.Clock
	onChange func(healthy bool)

	healthy atomic.Bool

	mu      sync.Mutex
	started bool
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

// NewSidecarMonitor creates a periodic health monitor for a Tier 1 go-judge sidecar.
func NewSidecarMonitor(client SidecarClient, interval time.Duration, clk clock.Clock, onChange func(healthy bool)) *SidecarMonitor {
	if interval <= 0 {
		interval = DefaultSidecarProbeInterval
	}
	if clk == nil {
		clk = clock.NewReal()
	}
	return &SidecarMonitor{
		client:   client,
		interval: interval,
		clk:      clk,
		onChange: onChange,
	}
}

// Healthy returns the most recently observed health state of the go-judge sidecar.
func (m *SidecarMonitor) Healthy() bool {
	if m == nil {
		return true
	}
	return m.healthy.Load()
}

// ProbeOnce runs a single synchronous health probe and updates the cached health state.
func (m *SidecarMonitor) ProbeOnce(ctx context.Context) bool {
	if m == nil || m.client == nil {
		return true
	}
	probeCtx, cancel := context.WithTimeout(ctx, sidecarProbeTimeout)
	defer cancel()

	ok := m.client.Ping(probeCtx) == nil
	prev := m.healthy.Swap(ok)
	if prev != ok && m.onChange != nil {
		m.onChange(ok)
	}
	return ok
}

// Start performs an initial synchronous probe and launches the periodic background probe loop.
func (m *SidecarMonitor) Start(ctx context.Context) {
	if m == nil || m.client == nil {
		return
	}
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	runCtx, cancel := context.WithCancel(context.Background())
	m.cancel = cancel
	m.started = true
	m.mu.Unlock()

	// Initial probe establishes accurate state before initial NodeHello is sent.
	initCtx, initCancel := context.WithTimeout(ctx, sidecarProbeTimeout)
	ok := m.client.Ping(initCtx) == nil
	initCancel()
	m.healthy.Store(ok)

	m.wg.Add(1)
	go func() {
		defer m.wg.Done()
		ticker := m.clk.NewTicker(m.interval)
		defer ticker.Stop()
		for {
			select {
			case <-runCtx.Done():
				return
			case <-ticker.C():
				m.ProbeOnce(runCtx)
			}
		}
	}()
}

// Stop terminates the background sidecar health probe loop.
func (m *SidecarMonitor) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	if !m.started {
		m.mu.Unlock()
		return
	}
	cancel := m.cancel
	m.started = false
	m.cancel = nil
	m.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	m.wg.Wait()
}
