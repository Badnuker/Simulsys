package redact

import (
	"regexp"
	"strings"
)

const RedactedPlaceholder = "[REDACTED]"

var (
	tokenPattern          = regexp.MustCompile(`(sim_(?:pat|node|data|enroll)_[A-Za-z0-9_\-]+)`)
	bearerPattern         = regexp.MustCompile(`(?i)\b(Bearer)\s+[A-Za-z0-9._\-+/=]+`)
	sensitiveKeyFragments = []string{
		"password",
		"secret",
		"token",
		"credential",
		"authorization",
		"cookie",
	}
)

// String masks known Simulsys credential prefixes and Bearer tokens inside arbitrary log or metadata strings.
func String(s string) string {
	if s == "" {
		return s
	}
	s = tokenPattern.ReplaceAllString(s, RedactedPlaceholder)
	return bearerPattern.ReplaceAllString(s, "$1 "+RedactedPlaceholder)
}

// Map recursively redacts sensitive keys and credential values in a JSON-compatible map.
func Map(in map[string]any) map[string]any {
	if len(in) == 0 {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		if isSensitiveKey(k) {
			out[k] = RedactedPlaceholder
			continue
		}
		out[k] = sanitizeValue(v)
	}
	return out
}

func sanitizeValue(v any) any {
	switch val := v.(type) {
	case string:
		return String(val)
	case map[string]any:
		return Map(val)
	case []any:
		cp := make([]any, len(val))
		for i, item := range val {
			cp[i] = sanitizeValue(item)
		}
		return cp
	case []string:
		cp := make([]string, len(val))
		for i, item := range val {
			cp[i] = String(item)
		}
		return cp
	default:
		return v
	}
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	for _, frag := range sensitiveKeyFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}
