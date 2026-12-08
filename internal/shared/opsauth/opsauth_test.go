package opsauth

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuthorized(t *testing.T) {
	reqWith := func(authHeader string) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/metrics", nil)
		if authHeader != "" {
			r.Header.Set("Authorization", authHeader)
		}
		return r
	}

	if !Authorized(reqWith(""), "") {
		t.Fatal("empty expected token should allow unauthenticated request")
	}
	if Authorized(reqWith(""), "secret") {
		t.Fatal("missing header must fail when token is configured")
	}
	if Authorized(reqWith("Basic secret"), "secret") {
		t.Fatal("non-Bearer scheme must fail")
	}
	if Authorized(reqWith("Bearer   "), "secret") {
		t.Fatal("blank Bearer token must fail")
	}
	if Authorized(reqWith("Bearer wrong"), "secret") {
		t.Fatal("wrong Bearer token must fail")
	}
	if !Authorized(reqWith("bearer secret"), "secret") {
		t.Fatal("case-insensitive Bearer scheme with matching token should succeed")
	}
}
