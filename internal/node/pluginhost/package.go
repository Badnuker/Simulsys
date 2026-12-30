package pluginhost

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"simulsys/internal/shared/semver"
)

const (
	DefaultStartupTimeoutMs = int64(10_000)
	MaxStartupTimeoutMs     = int64(60_000)

	WorkingDirPolicyPackageDir = "package_dir"
	WorkingDirPolicyWorkDir    = "work_dir"
)

var (
	packagePluginIDPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{1,63}$`)

	// forbiddenManifestKeys enforces strict separation between declarative manifest.json
	// (shared with Panel) and node-only runtime.json.
	forbiddenManifestKeys = []string{
		"command",
		"args",
		"env_allowlist",
		"working_dir_policy",
		"startup_timeout_ms",
		"runtime",
	}
)

// PackageManifest is the declarative Plugin Manifest parsed from <plugins_dir>/<plugin_id>/<version>/manifest.json.
// It is field-compatible with Panel's PluginManifest and MUST NOT contain node execution instructions.
type PackageManifest struct {
	PluginID                   string          `json:"plugin_id"`
	Version                    string          `json:"version"`
	PluginAPIVersion           string          `json:"plugin_api_version"`
	ExecutionMode              string          `json:"execution_mode"`
	DisplayName                string          `json:"display_name,omitempty"`
	Description                string          `json:"description,omitempty"`
	BaseCapabilities           []string        `json:"base_capabilities,omitempty"`
	RequiredCapabilities       []string        `json:"required_capabilities,omitempty"`
	ProblemConfigSchema        json.RawMessage `json:"problem_config_schema,omitempty"`
	AnswerPayloadSchema        json.RawMessage `json:"answer_payload_schema,omitempty"`
	GradeReportExtensionSchema json.RawMessage `json:"grade_report_extension_schema,omitempty"`
	DefaultScoring             json.RawMessage `json:"default_scoring,omitempty"`
	UISlots                    json.RawMessage `json:"ui_slots,omitempty"`
}

// PackageRuntime is the node-side executor descriptor parsed ONLY by Judge Node from runtime.json.
type PackageRuntime struct {
	Command          string   `json:"command"`
	Args             []string `json:"args,omitempty"`
	EnvAllowlist     []string `json:"env_allowlist,omitempty"`
	WorkingDirPolicy string   `json:"working_dir_policy,omitempty"`
	StartupTimeoutMs int64    `json:"startup_timeout_ms,omitempty"`
}

// EffectiveStartupTimeout returns the bounded startup handshake timeout for the plugin process.
func (r PackageRuntime) EffectiveStartupTimeout() time.Duration {
	ms := r.StartupTimeoutMs
	if ms <= 0 {
		ms = DefaultStartupTimeoutMs
	}
	if ms > MaxStartupTimeoutMs {
		ms = MaxStartupTimeoutMs
	}
	return time.Duration(ms) * time.Millisecond
}

// PluginPackage represents a validated external Plugin Package on disk.
type PluginPackage struct {
	Dir          string
	Manifest     PackageManifest
	SemVer       semver.Version
	Runtime      PackageRuntime
	RawManifest  []byte
	ResolvedExec string
}

// PackageRejection records an invalid or malformed package directory skipped during discovery.
type PackageRejection struct {
	Dir    string
	Reason string
}

// DiscoveryResult holds packages selected for activation (highest matching minor.patch per (plugin_id, major))
// along with any rejected malformed packages.
type DiscoveryResult struct {
	Selected  []PluginPackage
	Rejected  []PackageRejection
	available bool // Includes valid packages disabled by the operator.
}

type majorKey struct {
	pluginID string
	major    int
}

// DiscoverPackages scans <pluginsDir>/<plugin_id>/<version>/{manifest.json,runtime.json},
// enforces strict manifest/runtime separation, applies explicit EnabledPlugins filtering,
// and selects ONLY the highest matching minor.patch version per (plugin_id, major) while
// permitting multiple major versions of the same plugin_id to coexist concurrently.
func DiscoverPackages(pluginsDir string, enabledSelectors []string) (DiscoveryResult, error) {
	return discoverPackages(pluginsDir, enabledSelectors, nil)
}

func discoverPackages(pluginsDir string, enabledSelectors []string, reserve map[majorKey]bool) (DiscoveryResult, error) {
	pluginsDir = strings.TrimSpace(pluginsDir)
	if pluginsDir == "" {
		return DiscoveryResult{}, nil
	}
	absRoot, err := filepath.Abs(pluginsDir)
	if err != nil {
		return DiscoveryResult{}, fmt.Errorf("resolve plugins_dir %q: %w", pluginsDir, err)
	}
	info, err := os.Stat(absRoot)
	if err != nil {
		if os.IsNotExist(err) {
			return DiscoveryResult{}, nil
		}
		return DiscoveryResult{}, fmt.Errorf("stat plugins_dir %q: %w", absRoot, err)
	}
	if !info.IsDir() {
		return DiscoveryResult{}, fmt.Errorf("plugins_dir %q is not a directory", absRoot)
	}

	cleanedSelectors := make([]string, 0, len(enabledSelectors))
	for _, s := range enabledSelectors {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			cleanedSelectors = append(cleanedSelectors, trimmed)
		}
	}

	pluginDirs, err := os.ReadDir(absRoot)
	if err != nil {
		return DiscoveryResult{}, fmt.Errorf("read plugins_dir %q: %w", absRoot, err)
	}

	var available bool
	bestByMajor := make(map[majorKey]PluginPackage)
	var rejected []PackageRejection

	for _, idEntry := range pluginDirs {
		if !idEntry.IsDir() {
			continue
		}
		dirPluginID := idEntry.Name()
		idPath := filepath.Join(absRoot, dirPluginID)
		verEntries, err := os.ReadDir(idPath)
		if err != nil {
			rejected = append(rejected, PackageRejection{Dir: idPath, Reason: err.Error()})
			continue
		}
		for _, verEntry := range verEntries {
			if !verEntry.IsDir() {
				continue
			}
			dirVersion := verEntry.Name()
			pkgDir := filepath.Join(idPath, dirVersion)

			pkg, loadErr := loadPluginPackage(pkgDir, dirPluginID, dirVersion)
			if loadErr != nil {
				rejected = append(rejected, PackageRejection{Dir: pkgDir, Reason: loadErr.Error()})
				continue
			}

			available = true
			mk := majorKey{pluginID: pkg.Manifest.PluginID, major: pkg.SemVer.Major}
			// A selector can disable an image executor, never delegate its major to the volume.
			if reserve != nil {
				reserve[mk] = true
			}
			// Explicit enablement gate: packages not matched by EnabledPlugins are NEVER activated.
			if !matchesAnySelector(cleanedSelectors, pkg.Manifest.PluginID, pkg.Manifest.Version) {
				continue
			}

			if cur, exists := bestByMajor[mk]; !exists || semver.Compare(pkg.SemVer, cur.SemVer) > 0 {
				bestByMajor[mk] = pkg
			}
		}
	}

	selected := make([]PluginPackage, 0, len(bestByMajor))
	for _, pkg := range bestByMajor {
		selected = append(selected, pkg)
	}
	sort.Slice(selected, func(i, j int) bool {
		if selected[i].Manifest.PluginID != selected[j].Manifest.PluginID {
			return selected[i].Manifest.PluginID < selected[j].Manifest.PluginID
		}
		return semver.Compare(selected[i].SemVer, selected[j].SemVer) < 0
	})
	sort.Slice(rejected, func(i, j int) bool {
		return rejected[i].Dir < rejected[j].Dir
	})

	return DiscoveryResult{
		Selected:  selected,
		Rejected:  rejected,
		available: available,
	}, nil
}

func loadPluginPackage(pkgDir, expectedPluginID, expectedVersion string) (PluginPackage, error) {
	manifestPath := filepath.Join(pkgDir, "manifest.json")
	runtimePath := filepath.Join(pkgDir, "runtime.json")

	rawManifest, err := os.ReadFile(manifestPath)
	if err != nil {
		return PluginPackage{}, fmt.Errorf("read manifest.json: %w", err)
	}
	manifest, sv, err := parsePackageManifest(rawManifest)
	if err != nil {
		return PluginPackage{}, fmt.Errorf("invalid manifest.json: %w", err)
	}
	if manifest.PluginID != expectedPluginID {
		return PluginPackage{}, fmt.Errorf("manifest plugin_id %q does not match directory %q", manifest.PluginID, expectedPluginID)
	}
	if manifest.Version != expectedVersion {
		return PluginPackage{}, fmt.Errorf("manifest version %q does not match directory %q", manifest.Version, expectedVersion)
	}

	rawRuntime, err := os.ReadFile(runtimePath)
	if err != nil {
		return PluginPackage{}, fmt.Errorf("read runtime.json: %w", err)
	}
	rt, resolvedExec, err := parsePackageRuntime(pkgDir, rawRuntime)
	if err != nil {
		return PluginPackage{}, fmt.Errorf("invalid runtime.json: %w", err)
	}

	return PluginPackage{
		Dir:          pkgDir,
		Manifest:     manifest,
		SemVer:       sv,
		Runtime:      rt,
		RawManifest:  rawManifest,
		ResolvedExec: resolvedExec,
	}, nil
}

func parsePackageManifest(raw []byte) (PackageManifest, semver.Version, error) {
	if len(raw) == 0 {
		return PackageManifest{}, semver.Version{}, errors.New("empty manifest")
	}
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(raw, &rawMap); err != nil {
		return PackageManifest{}, semver.Version{}, err
	}
	for _, forbidden := range forbiddenManifestKeys {
		if _, exists := rawMap[forbidden]; exists {
			return PackageManifest{}, semver.Version{}, fmt.Errorf("manifest.json must not contain runtime field %q", forbidden)
		}
	}

	var m PackageManifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return PackageManifest{}, semver.Version{}, err
	}
	m.PluginID = strings.TrimSpace(m.PluginID)
	m.Version = strings.TrimSpace(m.Version)
	m.PluginAPIVersion = strings.TrimSpace(m.PluginAPIVersion)
	m.ExecutionMode = strings.TrimSpace(m.ExecutionMode)

	if !packagePluginIDPattern.MatchString(m.PluginID) {
		return PackageManifest{}, semver.Version{}, fmt.Errorf("invalid plugin_id %q", m.PluginID)
	}
	sv, err := semver.Parse(m.Version)
	if err != nil {
		return PackageManifest{}, semver.Version{}, err
	}
	if m.PluginAPIVersion != "v1" {
		return PackageManifest{}, semver.Version{}, fmt.Errorf("unsupported plugin_api_version %q", m.PluginAPIVersion)
	}
	if m.ExecutionMode != "single_shot" && m.ExecutionMode != "staged_dag" {
		return PackageManifest{}, semver.Version{}, fmt.Errorf("invalid execution_mode %q", m.ExecutionMode)
	}
	return m, sv, nil
}

func parsePackageRuntime(pkgDir string, raw []byte) (PackageRuntime, string, error) {
	if len(raw) == 0 {
		return PackageRuntime{}, "", errors.New("empty runtime.json")
	}
	var rt PackageRuntime
	if err := json.Unmarshal(raw, &rt); err != nil {
		return PackageRuntime{}, "", err
	}
	rt.Command = strings.TrimSpace(rt.Command)
	if rt.Command == "" {
		return PackageRuntime{}, "", errors.New("command is required")
	}
	rt.WorkingDirPolicy = strings.TrimSpace(rt.WorkingDirPolicy)
	if rt.WorkingDirPolicy == "" {
		rt.WorkingDirPolicy = WorkingDirPolicyPackageDir
	}
	switch rt.WorkingDirPolicy {
	case WorkingDirPolicyPackageDir, WorkingDirPolicyWorkDir:
	default:
		return PackageRuntime{}, "", fmt.Errorf("unsupported working_dir_policy %q", rt.WorkingDirPolicy)
	}
	if rt.StartupTimeoutMs < 0 {
		return PackageRuntime{}, "", fmt.Errorf("startup_timeout_ms must be non-negative")
	}

	resolved, err := resolvePackageCommand(pkgDir, rt.Command)
	if err != nil {
		return PackageRuntime{}, "", err
	}
	return rt, resolved, nil
}

func resolvePackageCommand(pkgDir, command string) (string, error) {
	if filepath.IsAbs(command) {
		return filepath.Clean(command), nil
	}
	// If command contains path separators or starts with '.', resolve strictly inside pkgDir (anti-traversal).
	if strings.ContainsAny(command, `/\`) || strings.HasPrefix(command, ".") {
		absPkg, err := filepath.Abs(pkgDir)
		if err != nil {
			return "", err
		}
		joined := filepath.Clean(filepath.Join(absPkg, command))
		rel, err := filepath.Rel(absPkg, joined)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("command %q escapes package directory", command)
		}
		return joined, nil
	}
	// Bare executable name (e.g. "python3", or local binary inside pkgDir).
	localCandidate := filepath.Join(pkgDir, command)
	if info, err := os.Stat(localCandidate); err == nil && !info.IsDir() {
		return localCandidate, nil
	}
	return command, nil
}
