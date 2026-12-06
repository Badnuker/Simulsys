package semver

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ErrInvalidVersion indicates a malformed strict SemVer string (expected major.minor.patch).
var ErrInvalidVersion = errors.New("invalid semantic version")

// Version represents a strict major.minor.patch semantic version.
type Version struct {
	Major int
	Minor int
	Patch int
}

func (v Version) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// Compare returns -1 if a < b, 0 if a == b, and +1 if a > b.
func Compare(a, b Version) int {
	if a.Major != b.Major {
		if a.Major < b.Major {
			return -1
		}
		return 1
	}
	if a.Minor != b.Minor {
		if a.Minor < b.Minor {
			return -1
		}
		return 1
	}
	if a.Patch != b.Patch {
		if a.Patch < b.Patch {
			return -1
		}
		return 1
	}
	return 0
}

// Parse parses a strict "major.minor.patch" semantic version without leading zeros or prerelease tags.
func Parse(raw string) (Version, error) {
	s := strings.TrimSpace(raw)
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return Version{}, fmt.Errorf("%w: %q (expected major.minor.patch)", ErrInvalidVersion, raw)
	}
	nums := make([]int, 3)
	for i, part := range parts {
		if part == "" || (len(part) > 1 && part[0] == '0') {
			return Version{}, fmt.Errorf("%w: %q", ErrInvalidVersion, raw)
		}
		for j := 0; j < len(part); j++ {
			if part[j] < '0' || part[j] > '9' {
				return Version{}, fmt.Errorf("%w: %q", ErrInvalidVersion, raw)
			}
		}
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 {
			return Version{}, fmt.Errorf("%w: %q", ErrInvalidVersion, raw)
		}
		nums[i] = n
	}
	return Version{Major: nums[0], Minor: nums[1], Patch: nums[2]}, nil
}

// Matches checks whether version satisfies constraint ("^major.minor.patch", "^major.minor", or exact "major.minor.patch").
func Matches(constraint, version string) (bool, error) {
	v, err := Parse(version)
	if err != nil {
		return false, err
	}
	c := strings.TrimSpace(constraint)
	if strings.HasPrefix(c, "^") {
		base, err := parseCaretBase(strings.TrimPrefix(c, "^"))
		if err != nil {
			return false, err
		}
		return satisfiesCaret(base, v), nil
	}
	exact, err := Parse(c)
	if err != nil {
		return false, err
	}
	return v == exact, nil
}

// CaretConstraint returns the canonical "^major.minor.0" constraint for a version string.
func CaretConstraint(version string) (string, error) {
	v, err := Parse(version)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("^%d.%d.0", v.Major, v.Minor), nil
}

// PluginCapability returns the canonical Node Capability string "plugin:<plugin_id>@^<major>.<minor>".
func PluginCapability(pluginID, version string) string {
	v, err := Parse(version)
	if err != nil {
		return fmt.Sprintf("plugin:%s@%s", strings.TrimSpace(pluginID), strings.TrimSpace(version))
	}
	return fmt.Sprintf("plugin:%s@^%d.%d", strings.TrimSpace(pluginID), v.Major, v.Minor)
}

// NodeSatisfiesCapability checks whether a node's advertised capabilities satisfy required.
// Supports exact matches as well as caret plugin capability strings ("plugin:<id>@^M.m").
func NodeSatisfiesCapability(nodeCapabilities []string, required string) bool {
	req := strings.TrimSpace(required)
	if req == "" {
		return true
	}
	reqID, reqVer, isReqPlugin := parsePluginCapability(req)
	for _, adv := range nodeCapabilities {
		adv = strings.TrimSpace(adv)
		if adv == req {
			return true
		}
		if isReqPlugin {
			advID, advVer, isAdvPlugin := parsePluginCapability(adv)
			if isAdvPlugin && advID == reqID {
				if satisfiesCaret(reqVer, advVer) {
					return true
				}
			}
		}
	}
	return false
}

func parseCaretBase(s string) (Version, error) {
	parts := strings.Split(strings.TrimSpace(s), ".")
	if len(parts) == 2 {
		return Parse(parts[0] + "." + parts[1] + ".0")
	}
	return Parse(s)
}

func satisfiesCaret(base, candidate Version) bool {
	if base.Major > 0 {
		if candidate.Major != base.Major {
			return false
		}
		if candidate.Minor != base.Minor {
			return candidate.Minor > base.Minor
		}
		return candidate.Patch >= base.Patch
	}
	if candidate.Major != 0 {
		return false
	}
	if base.Minor > 0 {
		return candidate.Minor == base.Minor && candidate.Patch >= base.Patch
	}
	return candidate.Minor == 0 && candidate.Patch == base.Patch
}

func parsePluginCapability(capStr string) (pluginID string, ver Version, ok bool) {
	if !strings.HasPrefix(capStr, "plugin:") {
		return "", Version{}, false
	}
	rest := strings.TrimPrefix(capStr, "plugin:")
	at := strings.IndexByte(rest, '@')
	if at <= 0 || at == len(rest)-1 {
		return "", Version{}, false
	}
	id := rest[:at]
	verPart := strings.TrimPrefix(rest[at+1:], "^")
	v, err := parseCaretBase(verPart)
	if err != nil {
		return "", Version{}, false
	}
	return id, v, true
}
