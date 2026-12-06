package pool

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
)

var (
	ErrInsufficientCapacity   = errors.New("insufficient pool capacity for execution class")
	ErrNodeDraining           = errors.New("judge node is draining")
	ErrDiskRedline            = errors.New("judge node is in disk redline")
	ErrDuplicateLease         = errors.New("lease_id is already active in pool")
	ErrDuplicateValidation    = errors.New("validation_request_id is already active in pool")
	ErrNoAvailableIsolatedCPU = errors.New("no available isolated physical CPU core")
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

// Grant describes the resources atomically reserved for an active Work Unit lease.
type Grant struct {
	// CPUSet is the exclusive physical CPU core pinned to an isolated_single Work Unit,
	// or "" when SIMULSYS_ISOLATED_CPUS is unset or the class is not isolated_single.
	CPUSet string
}

type leaseReservation struct {
	class            simulsysv1.ExecutionClass
	lightweightSlots int32
	isolatedSlots    int32
	isolatedMemoryMB int64
	heavyCPUCores    int32
	heavyMemoryMB    int64
	cpuSet           string
}

// Pool tracks real-time capacity reservations across lightweight, isolated_single, and heavy_parallel
// Execution Classes, atomically pairs isolated_single slots with exclusive physical CPU cores when
// configured, and separates Work Unit leases from non-lease ValidateProblem reservations.
type Pool struct {
	mu           sync.Mutex
	total        Capacity
	isolatedCPUs []string
	cpuInUse     map[string]string // cpu -> leaseID

	usedLW      int32
	usedIsoSlot int32
	usedIsoMem  int64
	usedHeavyC  int32
	usedHeavyM  int64
	draining    bool
	diskRedline bool

	leases      map[string]leaseReservation
	validations map[string]struct{}
	idleCh      chan struct{}
}

// New creates a Pool without exclusive physical CPU pinning.
func New(cap Capacity) *Pool {
	return &Pool{
		total:       cap,
		leases:      make(map[string]leaseReservation),
		validations: make(map[string]struct{}),
	}
}

// NewWithIsolatedCPUs creates a Pool with optional SIMULSYS_ISOLATED_CPUS pinning (e.g. "0,2,4-7").
// When isolatedSpec is non-empty, it must provide at least cap.IsolatedSingleSlots distinct cores so
// every isolated_single slot reservation can atomically acquire an exclusive core.
func NewWithIsolatedCPUs(cap Capacity, isolatedSpec string) (*Pool, error) {
	cpus, err := ParseCPUList(isolatedSpec)
	if err != nil {
		return nil, fmt.Errorf("invalid SIMULSYS_ISOLATED_CPUS %q: %w", isolatedSpec, err)
	}
	if len(cpus) > 0 && len(cpus) < int(cap.IsolatedSingleSlots) {
		return nil, fmt.Errorf("SIMULSYS_ISOLATED_CPUS has %d core(s), fewer than isolated_single_slots (%d)",
			len(cpus), cap.IsolatedSingleSlots)
	}
	return &Pool{
		total:        cap,
		isolatedCPUs: cpus,
		cpuInUse:     make(map[string]string, len(cpus)),
		leases:       make(map[string]leaseReservation),
		validations:  make(map[string]struct{}),
	}, nil
}

// IsolatedCPUs returns a copy of the configured exclusive physical CPU list in deterministic order.
func (p *Pool) IsolatedCPUs() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.isolatedCPUs)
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
	if p.draining || p.diskRedline {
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

// Acquire atomically reserves Execution Class capacity (and an exclusive physical CPU core for
// isolated_single when SIMULSYS_ISOLATED_CPUS is configured) for a Work Unit lease.
func (p *Pool) Acquire(leaseID string, class simulsysv1.ExecutionClass, budget *simulsysv1.ResourceBudget) (Grant, error) {
	if strings.TrimSpace(leaseID) == "" {
		return Grant{}, errors.New("lease_id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.draining {
		return Grant{}, ErrNodeDraining
	}
	if p.diskRedline {
		return Grant{}, ErrDiskRedline
	}
	if _, exists := p.leases[leaseID]; exists {
		return Grant{}, ErrDuplicateLease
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
			return Grant{}, fmt.Errorf("%w: lightweight need %d have %d", ErrInsufficientCapacity, slots, p.total.LightweightSlots-p.usedLW)
		}
		p.usedLW += slots
		res.lightweightSlots = slots

	case simulsysv1.ExecutionClass_EXECUTION_CLASS_ISOLATED_SINGLE:
		memMB := int64(0)
		if budget != nil && budget.GetMemoryMb() > 0 {
			memMB = budget.GetMemoryMb()
		}
		if p.usedIsoSlot+1 > p.total.IsolatedSingleSlots || p.usedIsoMem+memMB > p.total.IsolatedSingleMemoryMB {
			return Grant{}, fmt.Errorf("%w: isolated_single", ErrInsufficientCapacity)
		}
		if len(p.isolatedCPUs) > 0 {
			cpu, ok := p.allocateCPULocked(leaseID)
			if !ok {
				return Grant{}, ErrNoAvailableIsolatedCPU
			}
			res.cpuSet = cpu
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
			return Grant{}, fmt.Errorf("%w: heavy_parallel", ErrInsufficientCapacity)
		}
		p.usedHeavyC += cores
		p.usedHeavyM += memMB
		res.heavyCPUCores = cores
		res.heavyMemoryMB = memMB

	default:
		return Grant{}, fmt.Errorf("unsupported execution class: %v", class)
	}

	p.leases[leaseID] = res
	return Grant{CPUSet: res.cpuSet}, nil
}

func (p *Pool) allocateCPULocked(leaseID string) (string, bool) {
	for _, cpu := range p.isolatedCPUs {
		if _, busy := p.cpuInUse[cpu]; !busy {
			p.cpuInUse[cpu] = leaseID
			return cpu, true
		}
	}
	return "", false
}

// Release frees the capacity and optional exclusive CPU core held by leaseID (idempotent).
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
	if res.cpuSet != "" {
		delete(p.cpuInUse, res.cpuSet)
	}
	p.signalIdleLocked()
	p.mu.Unlock()
}

// AcquireValidation reserves 1 lightweight Credit slot for a ValidateProblem request.
// Validation reservations deduct AvailableCredits and participate in InflightCount / WaitIdle
// during graceful Drain, but are NEVER reported as Work Unit leases in ActiveLeaseIDs or CreditSnapshot.
func (p *Pool) AcquireValidation(requestID string) error {
	if strings.TrimSpace(requestID) == "" {
		return errors.New("validation_request_id is required")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.draining {
		return ErrNodeDraining
	}
	if p.diskRedline {
		return ErrDiskRedline
	}
	if _, exists := p.validations[requestID]; exists {
		return ErrDuplicateValidation
	}
	if p.usedLW+1 > p.total.LightweightSlots {
		return fmt.Errorf("%w: lightweight need 1 have %d", ErrInsufficientCapacity, p.total.LightweightSlots-p.usedLW)
	}
	p.usedLW++
	p.validations[requestID] = struct{}{}
	return nil
}

// ReleaseValidation frees the lightweight Credit slot held by a ValidateProblem request (idempotent).
func (p *Pool) ReleaseValidation(requestID string) {
	p.mu.Lock()
	if _, ok := p.validations[requestID]; !ok {
		p.mu.Unlock()
		return
	}
	delete(p.validations, requestID)
	p.usedLW--
	p.signalIdleLocked()
	p.mu.Unlock()
}

func (p *Pool) signalIdleLocked() {
	if len(p.leases) == 0 && len(p.validations) == 0 && p.idleCh != nil {
		close(p.idleCh)
		p.idleCh = nil
	}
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

// SetDiskRedline toggles disk redline state (immediately drops AvailableCredits to 0 when true).
func (p *Pool) SetDiskRedline(redline bool) {
	p.mu.Lock()
	p.diskRedline = redline
	p.mu.Unlock()
}

// IsDiskRedline reports whether the pool is in disk redline.
func (p *Pool) IsDiskRedline() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.diskRedline
}

// CreditSnapshot captures available credits and active Work Unit leases from the same instant.
// Validation reservations reduce available lightweight credits without appearing in leases.
func (p *Pool) CreditSnapshot() (credits *simulsysv1.PoolCredits, leases []string, draining, diskRedline bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.availableCreditsLocked(), p.activeLeaseIDsLocked(), p.draining, p.diskRedline
}

// ActiveLeaseIDs returns a sorted snapshot of currently executing Work Unit lease IDs.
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

// InflightCount returns the total number of active reservations (Work Unit leases plus active validations).
func (p *Pool) InflightCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.leases) + len(p.validations)
}

// WaitIdle blocks until all in-flight Work Unit leases and active validations finish, or ctx is canceled.
func (p *Pool) WaitIdle(ctx context.Context) error {
	p.mu.Lock()
	if len(p.leases) == 0 && len(p.validations) == 0 {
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
