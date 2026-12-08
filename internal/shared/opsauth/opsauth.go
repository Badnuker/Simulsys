package opsauth

import (
	"crypto/subtle"
	"net/http"
	"strings"
)

// ExtractBearerToken extracts a non-empty Bearer token from the Authorization header.
func ExtractBearerToken(r *http.Request) (string, bool) {
	hdr := strings.TrimSpace(r.Header.Get("Authorization"))
	if hdr == "" {
		return "", false
	}
	parts := strings.SplitN(hdr, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	tok := strings.TrimSpace(parts[1])
	return tok, tok != ""
}

// Authorized validates r against expectedToken using constant-time comparison.
// When expectedToken is empty, access is allowed without authentication.
func Authorized(r *http.Request, expectedToken string) bool {
	if expectedToken == "" {
		return true
	}
	got, ok := ExtractBearerToken(r)
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(got), []byte(expectedToken)) == 1
}
