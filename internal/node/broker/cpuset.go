package broker

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
)

var (
	// ErrNoAvailableIsolatedCPU is returned when all configured isolated physical CPU cores are currently leased.
	ErrNoAvailableIsolatedCPU = errors.New("no available isolated physical CPU core")
)

// CPUSetPool deterministically assigns exclusive physical CPU cores from SIMULSYS_ISOLATED_CPUS
// to active isolated_single Work Units (1 core per slot) and stores optional SIMULSYS_PIPE_PROXY_CPU.
// When SIMULSYS_ISOLATED_CPUS is empty, Acquire returns "" so go-judge cpuSetLimit is omitted.
type CPUSetPool struct {
	cpus         []string
	pipeProxyCPU string

	mu     sync.Mutex
	inUse  map[string]string // cpu -> leaseID
	leases map[string]string // leaseID -> cpu
}

// NewCPUSetPool parses SIMULSYS_ISOLATED_CPUS (e.g. "0,2,4-7") and optional SIMULSYS_PIPE_PROXY_CPU.
func NewCPUSetPool(isolatedSpec, pipeProxySpec string) (*CPUSetPool, error) {
	cpus, err := ParseCPUList(isolatedSpec)
	if err != nil {
		return nil, fmt.Errorf("invalid SIMULSYS_ISOLATED_CPUS %q: %w", isolatedSpec, err)
	}
	var pipeProxy string
	if trimmed := strings.TrimSpace(pipeProxySpec); trimmed != "" {
		proxyCPUs, err := ParseCPUList(trimmed)
		if err != nil || len(proxyCPUs) == 0 {
			return nil, fmt.Errorf("invalid SIMULSYS_PIPE_PROXY_CPU %q: %w", pipeProxySpec, err)
		}
		pipeProxy = strings.Join(proxyCPUs, ",")
	}
	return &CPUSetPool{
		cpus:         cpus,
		pipeProxyCPU: pipeProxy,
		inUse:        make(map[string]string, len(cpus)),
		leases:       make(map[string]string, len(cpus)),
	}, nil
}

// Enabled reports whether exclusive physical CPU pinning is configured.
func (p *CPUSetPool) Enabled() bool {
	return p != nil && len(p.cpus) > 0
}

// CPUs returns a copy of the configured isolated physical CPU core list in deterministic order.
func (p *CPUSetPool) CPUs() []string {
	if p == nil {
		return nil
	}
	return slices.Clone(p.cpus)
}

// PipeProxyCPU returns the configured optional pipe proxy CPU specification, or "" if unset.
func (p *CPUSetPool) PipeProxyCPU() string {
	if p == nil {
		return ""
	}
	return p.pipeProxyCPU
}

// Acquire deterministically allocates 1 exclusive physical CPU core for leaseID.
// If no isolated CPUs are configured, returns ("", nil) so cpuSetLimit is omitted.
func (p *CPUSetPool) Acquire(leaseID string) (string, error) {
	if p == nil || len(p.cpus) == 0 {
		return "", nil
	}
	if strings.TrimSpace(leaseID) == "" {
		return "", errors.New("lease_id is required for CPU acquisition")
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	if existing, ok := p.leases[leaseID]; ok {
		return existing, nil
	}
	for _, cpu := range p.cpus {
		if _, busy := p.inUse[cpu]; !busy {
			p.inUse[cpu] = leaseID
			p.leases[leaseID] = cpu
			return cpu, nil
		}
	}
	return "", ErrNoAvailableIsolatedCPU
}

// Release frees the physical CPU core held by leaseID (idempotent).
func (p *CPUSetPool) Release(leaseID string) {
	if p == nil || len(p.cpus) == 0 || strings.TrimSpace(leaseID) == "" {
		return
	}
	p.mu.Lock()
	if cpu, ok := p.leases[leaseID]; ok {
		delete(p.leases, leaseID)
		delete(p.inUse, cpu)
	}
	p.mu.Unlock()
}

// ParseCPUList parses a Linux cpuset-style list (e.g. "0,2,4-6") into individual non-negative core strings.
func ParseCPUList(spec string) ([]string, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, nil
	}
	seen := make(map[int]struct{})
	var out []string
	for _, token := range strings.Split(trimmed, ",") {
		part := strings.TrimSpace(token)
		if part == "" {
			return nil, errors.New("empty CPU entry")
		}
		if strings.Contains(part, "-") {
			bounds := strings.Split(part, "-")
			if len(bounds) != 2 {
				return nil, fmt.Errorf("malformed CPU range %q", part)
			}
			start, err1 := parseNonNegCPU(bounds[0])
			end, err2 := parseNonNegCPU(bounds[1])
			if err1 != nil || err2 != nil || start > end {
				return nil, fmt.Errorf("invalid CPU range %q", part)
			}
			if end-start > 4096 {
				return nil, fmt.Errorf("CPU range %q is unreasonably large", part)
			}
			for id := start; id <= end; id++ {
				if _, dup := seen[id]; dup {
					return nil, fmt.Errorf("duplicate CPU %d", id)
				}
				seen[id] = struct{}{}
				out = append(out, strconv.Itoa(id))
			}
			continue
		}
		id, err := parseNonNegCPU(part)
		if err != nil {
			return nil, err
		}
		if _, dup := seen[id]; dup {
			return nil, fmt.Errorf("duplicate CPU %d", id)
		}
		seen[id] = struct{}{}
		out = append(out, strconv.Itoa(id))
	}
	return out, nil
}

func parseNonNegCPU(s string) (int, error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, errors.New("empty CPU number")
	}
	v, err := strconv.Atoi(s)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("invalid CPU number %q", s)
	}
	return v, nil
}
