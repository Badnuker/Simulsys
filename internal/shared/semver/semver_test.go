package semver_test

import (
	"testing"

	"simulsys/internal/shared/semver"
)

func TestSemVer_ParseAndCaretMatch(t *testing.T) {
	v, err := semver.Parse("1.2.3")
	if err != nil {
		t.Fatalf("Parse(1.2.3) unexpected err: %v", err)
	}
	if v.Major != 1 || v.Minor != 2 || v.Patch != 3 || v.String() != "1.2.3" {
		t.Fatalf("unexpected parsed version: %+v", v)
	}

	for _, bad := range []string{"", "1", "1.2", "v1.0.0", "1.0.0-alpha", "-1.0.0", "1.2.x", "01.0.0"} {
		if _, err := semver.Parse(bad); err == nil {
			t.Errorf("expected Parse(%q) to fail", bad)
		}
	}

	cases := []struct {
		constraint string
		version    string
		want       bool
	}{
		{"^1.0.0", "1.0.0", true},
		{"^1.0.0", "1.5.2", true},
		{"^1.2.0", "1.1.9", false},
		{"^1.2.0", "1.2.0", true},
		{"^1.2.0", "2.0.0", false},
		{"^1.0", "1.3.4", true},
		{"^1.0", "2.0.0", false},
		{"^0.2.0", "0.2.5", true},
		{"^0.2.0", "0.3.0", false},
		{"1.2.3", "1.2.3", true},
		{"1.2.3", "1.2.4", false},
	}
	for _, tc := range cases {
		got, err := semver.Matches(tc.constraint, tc.version)
		if err != nil {
			t.Fatalf("Matches(%q, %q) err: %v", tc.constraint, tc.version, err)
		}
		if got != tc.want {
			t.Errorf("Matches(%q, %q) = %v, want %v", tc.constraint, tc.version, got, tc.want)
		}
	}

	if got := semver.PluginCapability("builtin.objective", "1.2.3"); got != "plugin:builtin.objective@^1.2" {
		t.Errorf("PluginCapability = %q, want plugin:builtin.objective@^1.2", got)
	}
	if !semver.NodeSatisfiesCapability([]string{"arch:amd64", "plugin:builtin.objective@^1.2"}, "plugin:builtin.objective@^1.0") {
		t.Error("expected node advertising ^1.2 to satisfy required ^1.0")
	}
	if semver.NodeSatisfiesCapability([]string{"plugin:builtin.objective@^1.0"}, "plugin:builtin.objective@^1.2") {
		t.Error("expected node advertising ^1.0 NOT to satisfy required ^1.2")
	}
	if semver.NodeSatisfiesCapability([]string{"plugin:builtin.objective@^2.0"}, "plugin:builtin.objective@^1.0") {
		t.Error("expected node advertising ^2.0 NOT to satisfy required ^1.0")
	}
	if !semver.NodeSatisfiesCapability([]string{"sandbox:tier0", "arch:amd64"}, "sandbox:tier0") {
		t.Error("expected exact capability match")
	}

	v12, _ := semver.Parse("1.2.0")
	v110, _ := semver.Parse("1.10.0")
	v20, _ := semver.Parse("2.0.0")
	if semver.Compare(v110, v12) <= 0 || semver.Compare(v12, v110) >= 0 || semver.Compare(v110, v20) >= 0 || semver.Compare(v12, v12) != 0 {
		t.Fatalf("unexpected semver.Compare results for %v, %v, %v", v12, v110, v20)
	}
}
