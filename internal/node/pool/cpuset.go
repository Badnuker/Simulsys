package pool

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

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

// NormalizeCPUList validates a Linux cpuset-style list and returns its normalized comma-separated form.
func NormalizeCPUList(spec string) (string, error) {
	cpus, err := ParseCPUList(spec)
	if err != nil {
		return "", err
	}
	return strings.Join(cpus, ","), nil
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
