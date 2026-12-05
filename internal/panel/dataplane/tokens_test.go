package dataplane_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"simulsys/internal/panel/dataplane"
	"simulsys/internal/shared/clock"
)

func TestTokenEngine_IssueVerify_Tamper_AndClockExpiry(t *testing.T) {
	fc := clock.NewFake(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	eng, err := dataplane.NewTokenEngine("test-secret", fc)
	if err != nil {
		t.Fatalf("NewTokenEngine: %v", err)
	}

	digest := strings.Repeat("a", 64)
	const nodeID = "018f381d-aa8f-711e-8ba0-386c82498761"
	tok, err := eng.Issue(dataplane.TokenClaims{
		NodeID:               nodeID,
		WorkUnitID:           "018f381d-aa8f-711e-8ba0-386c82498762",
		LeaseID:              "018f381d-aa8f-711e-8ba0-386c82498763",
		AllowedDatasetDigest: digest,
		AllowStagingCommit:   true,
	}, 5*time.Minute)
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if !strings.HasPrefix(tok, dataplane.DataTokenPrefix) {
		t.Fatalf("expected %s prefix, got %q", dataplane.DataTokenPrefix, tok)
	}

	claims, err := eng.Verify(tok)
	if err != nil {
		t.Fatalf("Verify valid: %v", err)
	}
	if claims.NodeID != nodeID || !claims.AllowsDataset(digest) || !claims.AllowStagingCommit || claims.AllowBlobUpload {
		t.Fatalf("unexpected verified claims: %+v", claims)
	}

	// Tampered signature MUST fail.
	tampered := tok[:len(tok)-1] + "X"
	if tampered == tok {
		tampered = tok[:len(tok)-1] + "Y"
	}
	if _, err := eng.Verify(tampered); !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("expected ErrTokenInvalid on tampered token, got %v", err)
	}

	// Different signing secret MUST fail.
	otherEng, _ := dataplane.NewTokenEngine("other-secret", fc)
	if _, err := otherEng.Verify(tok); !errors.Is(err, dataplane.ErrTokenInvalid) {
		t.Fatalf("expected ErrTokenInvalid with different secret, got %v", err)
	}

	// Advancing FakeClock past TTL expires the token deterministically.
	fc.Advance(5*time.Minute + time.Second)
	if _, err := eng.Verify(tok); !errors.Is(err, dataplane.ErrTokenExpired) {
		t.Fatalf("expected ErrTokenExpired after TTL, got %v", err)
	}
}
