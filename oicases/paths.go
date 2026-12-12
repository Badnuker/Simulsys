// Package oicases defines the file layout shared by the OI Dataset Workspace and Problem Plugin.
package oicases

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Paths returns the two file bindings for a positive case position.
func Paths(position int) (input, output string) {
	stem := "cases/" + strconv.Itoa(position)
	return stem + ".in", stem + ".out"
}

const (
	caseInput uint8 = 1 << iota
	caseOutput
)

func parseCasePath(name string) (int, uint8) {
	file, ok := strings.CutPrefix(name, "cases/")
	if !ok {
		return 0, 0
	}
	id, ext, _ := strings.Cut(file, ".")
	n, err := strconv.Atoi(id)
	if err != nil || n < 1 || id[0] == '0' || id[0] == '+' {
		return 0, 0
	}
	switch ext {
	case "in":
		return n, caseInput
	case "out":
		return n, caseOutput
	default:
		return 0, 0
	}
}

// IsCasePath reports whether a path uses the canonical case naming convention.
func IsCasePath(name string) bool {
	_, kind := parseCasePath(name)
	return kind != 0
}

// IsReservedDescriptorPath reports whether any path component uses the
// descriptor name, which is reserved for the single root archive control file.
func IsReservedDescriptorPath(name string) bool {
	for name != "" {
		part, rest, _ := strings.Cut(name, "/")
		if strings.EqualFold(part, DescriptorPath) {
			return true
		}
		name = rest
	}
	return false
}

// ValidatePaths checks a set of slash-separated Dataset Manifest file paths.
// A workspace may have no cases. Otherwise every number from 1 through N must
// have exactly one input and one output, regardless of manifest order.
func ValidatePaths(paths []string) error {
	pairs := make(map[int]uint8)
	for _, name := range paths {
		n, kind := parseCasePath(name)
		if kind == 0 {
			if IsReservedDescriptorPath(name) {
				return fmt.Errorf("dataset path %q uses reserved name %s", name, DescriptorPath)
			}
			root, _, _ := strings.Cut(name, "/")
			ext := path.Ext(name)
			if strings.EqualFold(root, "cases") || strings.EqualFold(ext, ".in") || strings.EqualFold(ext, ".out") || strings.EqualFold(ext, ".ans") {
				return fmt.Errorf("unsupported OI case file %q: expected cases/1.in, cases/1.out, ...", name)
			}
			continue
		}
		if pairs[n]&kind != 0 {
			return fmt.Errorf("duplicate OI case file %q", name)
		}
		pairs[n] |= kind
	}
	// Bound the scan by actual entries, not the largest untrusted case number.
	for n := 1; n <= len(pairs); n++ {
		if pairs[n]&caseInput == 0 {
			return fmt.Errorf("unsupported OI case layout: missing cases/%d.in", n)
		}
		if pairs[n]&caseOutput == 0 {
			return fmt.Errorf("unsupported OI case layout: missing cases/%d.out", n)
		}
	}
	return nil
}
