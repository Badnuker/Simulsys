package pluginhost_test

import (
	"os"
	"path/filepath"
	"testing"

	"simulsys/internal/node/pluginhost"
)

func writePackage(t *testing.T, root, dirPluginID, dirVersion, manifestJSON, runtimeJSON string) string {
	t.Helper()
	pkgDir := filepath.Join(root, dirPluginID, dirVersion)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if manifestJSON != "" {
		if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), []byte(manifestJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if runtimeJSON != "" {
		if err := os.WriteFile(filepath.Join(pkgDir, "runtime.json"), []byte(runtimeJSON), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return pkgDir
}

func TestDiscoverPackages_ExplicitEnablement_HighestPerMajor_AndMultiMajor(t *testing.T) {
	dir := t.TempDir()
	validRT := `{"command":"./plugin-bin","args":["--mode=prod"],"env_allowlist":["PATH","FOO"],"working_dir_policy":"package_dir","startup_timeout_ms":5000}`

	// ext.demo: 1.2.0, 1.10.0, 2.0.0, 2.1.3
	writePackage(t, dir, "ext.demo", "1.2.0",
		`{"plugin_id":"ext.demo","version":"1.2.0","plugin_api_version":"v1","execution_mode":"single_shot","base_capabilities":["plugin:ext.demo@^1.2"]}`, validRT)
	writePackage(t, dir, "ext.demo", "1.10.0",
		`{"plugin_id":"ext.demo","version":"1.10.0","plugin_api_version":"v1","execution_mode":"single_shot","base_capabilities":["plugin:ext.demo@^1.10"]}`, validRT)
	writePackage(t, dir, "ext.demo", "2.0.0",
		`{"plugin_id":"ext.demo","version":"2.0.0","plugin_api_version":"v1","execution_mode":"staged_dag","base_capabilities":["plugin:ext.demo@^2.0"]}`, validRT)
	writePackage(t, dir, "ext.demo", "2.1.3",
		`{"plugin_id":"ext.demo","version":"2.1.3","plugin_api_version":"v1","execution_mode":"staged_dag","base_capabilities":["plugin:ext.demo@^2.1"]}`, validRT)

	// ext.unenabled: must NEVER be selected when not in EnabledPlugins!
	writePackage(t, dir, "ext.unenabled", "1.0.0",
		`{"plugin_id":"ext.unenabled","version":"1.0.0","plugin_api_version":"v1","execution_mode":"single_shot"}`, validRT)

	// 1. Empty EnabledPlugins -> zero packages activated.
	res, err := pluginhost.DiscoverPackages(dir, nil)
	if err != nil {
		t.Fatalf("DiscoverPackages(nil) failed: %v", err)
	}
	if len(res.Selected) != 0 {
		t.Fatalf("expected 0 selected packages with empty EnabledPlugins, got %d", len(res.Selected))
	}

	// 2. Enable ext.demo -> picks highest minor.patch per major: 1.10.0 AND 2.1.3 (coexisting!), never ext.unenabled.
	res, err = pluginhost.DiscoverPackages(dir, []string{"ext.demo"})
	if err != nil {
		t.Fatalf("DiscoverPackages(ext.demo) failed: %v", err)
	}
	if len(res.Selected) != 2 {
		t.Fatalf("expected 2 selected packages (one per major), got %d: %+v", len(res.Selected), res.Selected)
	}
	if res.Selected[0].Manifest.Version != "1.10.0" || res.Selected[1].Manifest.Version != "2.1.3" {
		t.Fatalf("expected [1.10.0, 2.1.3], got [%s, %s]", res.Selected[0].Manifest.Version, res.Selected[1].Manifest.Version)
	}

	// 3. Version-constrained selector ext.demo@^1.0.0 -> only major 1 (1.10.0).
	res, err = pluginhost.DiscoverPackages(dir, []string{"ext.demo@^1.0.0"})
	if err != nil {
		t.Fatalf("DiscoverPackages(^1.0.0) failed: %v", err)
	}
	if len(res.Selected) != 1 || res.Selected[0].Manifest.Version != "1.10.0" {
		t.Fatalf("expected only 1.10.0, got %+v", res.Selected)
	}
}

func TestDiscoverPackages_StrictSeparation_AndValidation(t *testing.T) {
	dir := t.TempDir()

	// 1. manifest.json attempting to embed runtime "command" field MUST be rejected.
	writePackage(t, dir, "ext.badmanifest", "1.0.0",
		`{"plugin_id":"ext.badmanifest","version":"1.0.0","plugin_api_version":"v1","execution_mode":"single_shot","command":"./hack"}`,
		`{"command":"./plugin"}`)

	// 2. runtime.json with path traversal command MUST be rejected.
	writePackage(t, dir, "ext.traversal", "1.0.0",
		`{"plugin_id":"ext.traversal","version":"1.0.0","plugin_api_version":"v1","execution_mode":"single_shot"}`,
		`{"command":"../../outside"}`)

	// 3. Directory name mismatch against manifest.json MUST be rejected.
	writePackage(t, dir, "ext.dirmismatch", "1.0.0",
		`{"plugin_id":"ext.other","version":"1.0.0","plugin_api_version":"v1","execution_mode":"single_shot"}`,
		`{"command":"./plugin"}`)

	// 4. Invalid working_dir_policy MUST be rejected.
	writePackage(t, dir, "ext.badpolicy", "1.0.0",
		`{"plugin_id":"ext.badpolicy","version":"1.0.0","plugin_api_version":"v1","execution_mode":"single_shot"}`,
		`{"command":"./plugin","working_dir_policy":"host_root"}`)

	res, err := pluginhost.DiscoverPackages(dir, []string{"ext.badmanifest", "ext.traversal", "ext.dirmismatch", "ext.badpolicy"})
	if err != nil {
		t.Fatalf("DiscoverPackages should collect per-package rejections rather than aborting: %v", err)
	}
	if len(res.Selected) != 0 {
		t.Fatalf("expected 0 valid packages, got %d", len(res.Selected))
	}
	if len(res.Rejected) != 4 {
		t.Fatalf("expected 4 rejected packages, got %d: %+v", len(res.Rejected), res.Rejected)
	}
}
