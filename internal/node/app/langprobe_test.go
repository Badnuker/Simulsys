package app_test

import (
	"errors"
	"slices"
	"testing"

	"simulsys/internal/node/app"
)

func TestProbeLanguageCapabilities(t *testing.T) {
	found := map[string]bool{"gcc": true, "pypy3": true}
	lookup := func(name string) (string, error) {
		if found[name] {
			return "/usr/bin/" + name, nil
		}
		return "", errors.New("not found")
	}
	noEnv := func(string) string { return "" }

	got := app.ProbeLanguageCapabilities(lookup, noEnv)
	if want := []string{"lang:c", "lang:python3"}; !slices.Equal(got, want) {
		t.Fatalf("probe = %v, want %v", got, want)
	}

	env := func(k string) string {
		if k == "SIMULSYS_OI_GPP_BIN" {
			return "clang++"
		}
		return ""
	}
	found["clang++"] = true
	got = app.ProbeLanguageCapabilities(lookup, env)
	if want := []string{"lang:c", "lang:cpp", "lang:python3"}; !slices.Equal(got, want) {
		t.Fatalf("probe with override = %v, want %v", got, want)
	}

	if got := app.ProbeLanguageCapabilities(func(string) (string, error) { return "", errors.New("x") }, noEnv); len(got) != 0 {
		t.Fatalf("expected no capabilities, got %v", got)
	}
}
