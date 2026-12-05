package pool

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"sync"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

var (
	ErrInsufficientCapacity = errors.New("insufficient pool capacity for execution class")
	ErrNodeDraining         = errors.New("judge node is draining")
	ErrDiskRedline          = errors.New("judge node is in disk redline")
	ErrDuplicateLease       = errors.New("lease_id is already active in pool")
)

// Capacity defines the static total capacity of a Judge Node across the three Execution Classes (ADR-0003).
type Capacity struct {
	LightweightSlots       int32
	IsolatedSingleSlots    int32
	IsolatedSingleMemoryMB int64
	HeavyParallelCPUCores  int32
	HeavyParallelMemoryMB  int64
}

// DefaultCapacity returns sensible single-node development/teaching defaults.
func DefaultCapacity() Capacity {
	return Capacity{
		LightweightSlots:       8,
		IsolatedSingleSlots:    1,
		IsolatedSingleMemoryMB: 1024,
		HeavyParallelCPUCores:  2,
		HeavyParallelMemoryMB:  4096,
	}
}

// ToProto converts Capacity into the frozen v1 PoolCapacity protobuf message.
func (c Capacity) ToProto() *simulsysv1.PoolCapacity {
	return &simulsysv1.PoolCapacity{
		LightweightSlots:       c.LightweightSlots,
		IsolatedSingleSlots:    c.IsolatedSingleSlots,
		IsolatedSingleMemoryMb: c.IsolatedSingleMemoryMB,
		HeavyParallelCpuCores:  c.HeavyParallelCPUCores,
		HeavyParallelMemoryMb:  c.HeavyParallelMemoryMB,
	}
}

type leaseReservation struct {
	class            simulsysv1.ExecutionClass
	lightweightSlots int32
	isolatedSlots    int32
	isolatedMemoryMB int64
	heavyCPUCores    int32
	heavyMemoryMB    int64
}

// Pool tracks real-time capacity reservations across lightweight, isolated_single, and heavy_parallel pools.
type Pool struct {
	mu          sync.Mutex
	total       Capacity
	usedLW      int32
	usedIsoSlot int32
	usedIsoMem  int64
	usedHeavyC  int32
	usedHeavyM  int64
	draining    bool
	diskRedline bool
	measuredDiskRedline bool
	leases      map[string]leaseReservation
	idleCh      chan struct{}
}

func New(cap Capacity) *Pool {
	return &Pool{
		total:  cap,
		leases: make(map[string]leaseReservation),
	}
}

// TotalCapacity returns the static total capacity of all three Execution Class pools.
func (p *Pool) TotalCapacity() *simulsysv1.PoolCapacity {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.total.ToProto()
}

// AvailableCredits returns currently available free credits across all three pools.
// When draining or in disk redline, all credits MUST be reported as 0.
func (p *Pool) AvailableCredits() *simulsysv1.PoolCredits {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.availableCreditsLocked()
}

func (p *Pool) availableCreditsLocked() *simulsysv1.PoolCredits {
	if p.draining || p.diskRedlineLocked() {
		return &simulsysv1.PoolCredits{}
	}
	return &simulsysv1.PoolCredits{
		LightweightSlots:       maxInt32(0, p.total.LightweightSlots-p.usedLW),
		IsolatedSingleSlots:    maxInt32(0, p.total.IsolatedSingleSlots-p.usedIsoSlot),
		IsolatedSingleMemoryMb: maxInt64(0, p.total.IsolatedSingleMemoryMB-p.usedIsoMem),
		HeavyParallelCpuCores:  maxInt32(0, p.total.HeavyParallelCPUCores-p.usedHeavyC),
		HeavyParallelMemoryMb:  maxInt64(0, p.total.HeavyParallelMemoryMB-p.usedHeavyM),
	}
}

// Acquire reserves resources for leaseID in the specified Execution Class.
func (p *Pool) Acquire(leaseID string, class simulsysv1.ExecutionClass, budget *simulsysv1.ResourceBudget) error {
	if leaseID == "" {
		return errors.New("lease_id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.draining {
		return ErrNodeDraining
	}
	if p.diskRedlineLocked() {
		return ErrDiskRedline
	}
	if _, exists := p.leases[leaseID]; exists {
		return ErrDuplicateLease
	}

	var res leaseReservation
	res.class = class
	switch class {
	case simulsysv1.ExecutionClass_EXECUTION_CLASS_LIGHTWEIGHT:
		slots := int32(1)
		if budget != nil && budget.GetLightweightSlots() > 0 {
			slots = budget.GetLightweightSlots()
		}
		if p.usedLW+slots > p.total.LightweightSlots {
			return fmt.Errorf("%w: lightweight need %d have %d", ErrInsufficientCapacity, slots, p.total.LightweightSlots-p.usedLW)
		}
		p.usedLW += slots
		res.lightweightSlots = slots

	case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
		memMB := int64(0)
		if budget != nil && budget.GetMemoryMb() > 0 {
			memMB = budget.GetMemoryMb()
		}
		if p.usedIsoSlot+1 > p.total.IsolatedSingleSlots || p.usedIsoMem+memMB > p.total.IsolatedSingleMemoryMB {
			return fmt.Errorf("%w: isolated_single", ErrInsufficientCapacity)
		}
		p.usedIsoSlot++
		p.usedIsoMem += memMB
		res.isolatedSlots = 1
		res.isolatedMemoryMB = memMB

	case simulsysv1.ExecutionClass_EXECUTION_CLASS_HEAVY_PARALLEL:
		cores := int32(1)
		memMB := int64(0)
		if budget != nil {
			if budget.GetCpuCores() > 0 {
				cores = budget.GetCpuCores()
			}
			if budget.GetMemoryMb() > 0 {
				memMB = budget.GetMemoryMb()
			}
		}
		if p.usedHeavyC+cores > p.total.HeavyParallelCPUCores || p.usedHeavyM+memMB > p.total.HeavyParallelMemoryMB {
			return fmt.Errorf("%w: heavy_parallel", ErrInsufficientCapacity)
		}
		p.usedHeavyC += cores
		p.usedHeavyM += memMB
		res.heavyCPUCores = cores
		res.heavyMemoryMB = memMB

	default:
		return fmt.Errorf("unsupported execution class: %v", class)
	}

	p.leases[leaseID] = res
	return nil
}

// Release frees the capacity reservation held by leaseID (idempotent).
func (p *Pool) Release(leaseID string) {
	p.mu.Lock()
	res, ok := p.leases[leaseID]
	if !ok {
		p.mu.Unlock()
		return
	}
	delete(p.leases, leaseID)
	p.usedLW -= res.lightweightSlots
	p.usedIsoSlot -= res.isolatedSlots
	p.usedIsoMem -= res.isolatedMemoryMB
	p.usedHeavyC -= res.heavyCPUCores
	p.usedHeavyM -= res.heavyMemoryMB

	if len(p.leases) == 0 && p.idleCh != nil {
		close(p.idleCh)
		p.idleCh = nil
	}
	p.mu.Unlock()
}

// SetDraining toggles draining state (immediately drops AvailableCredits to 0 when true).
func (p *Pool) SetDraining(draining bool) {
	p.mu.Lock()
	p.draining = draining
	p.mu.Unlock()
}

// IsDraining reports whether the pool is draining.
func (p *Pool) IsDraining() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.draining
}

// SetDiskRedline applies an explicit disk hard stop independently of free-space sampling.
func (p *Pool) SetDiskRedline(redline bool) {
	p.mu.Lock()
	p.diskRedline = redline
	p.mu.Unlock()
}

// SetMeasuredDiskRedline updates the free-space guard without clearing any explicit stop.
func (p *Pool) SetMeasuredDiskRedline(redline bool) {
	p.mu.Lock()
	p.measuredDiskRedline = redline
	p.mu.Unlock()
}

func (p *Pool) diskRedlineLocked() bool {
	return p.diskRedline || p.measuredDiskRedline
}

// IsDiskRedline reports whether the pool is in disk redline.
func (p *Pool) IsDiskRedline() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.diskRedlineLocked()
}

// CreditSnapshot captures the credits and lease deductions from the same instant.
func (p *Pool) CreditSnapshot() (credits *simulsysv1.PoolCredits, leases []string, draining, diskRedline bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.availableCreditsLocked(), p.activeLeaseIDsLocked(), p.draining, p.diskRedlineLocked()
}

// ActiveLeaseIDs returns a sorted snapshot of currently executing lease IDs.
func (p *Pool) ActiveLeaseIDs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.activeLeaseIDsLocked()
}

func (p *Pool) activeLeaseIDsLocked() []string {
	ids := make([]string, 0, len(p.leases))
	for id := range p.leases {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// InflightCount returns the number of currently executing leases.
func (p *Pool) InflightCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.leases)
}

// WaitIdle blocks until all in-flight leases are released or ctx is canceled.
func (p *Pool) WaitIdle(ctx context.Context) error {
	p.mu.Lock()
	if len(p.leases) == 0 {
		p.mu.Unlock()
		return nil
	}
	if p.idleCh == nil {
		p.idleCh = make(chan struct{})
	}
	ch := p.idleCh
	p.mu.Unlock()

	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func maxInt32(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
