package oi_coding

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

const (
	EnvLanguagesConfig = "SIMULSYS_OI_LANGUAGES_CONFIG"
	EnvLanguagesJSON   = "SIMULSYS_OI_LANGUAGES_JSON"
	EnvPython3Bin      = "SIMULSYS_OI_PYTHON3_BIN"
	EnvGCCBin          = "SIMULSYS_OI_GCC_BIN"
	EnvGPPBin          = "SIMULSYS_OI_GPP_BIN"

	defaultSandboxPATH = "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
)

// LanguageProfile describes compilation and runtime invocation for one language in precision_sandbox.
type LanguageProfile struct {
	ID                  string            `json:"id,omitempty"`
	Capability          string            `json:"capability"`
	SourceFilename      string            `json:"source_filename"`
	ArtifactName        string            `json:"artifact_name"`
	CompileArgv         []string          `json:"compile_argv"`
	RunArgv             []string          `json:"run_argv"`
	Env                 map[string]string `json:"env,omitempty"`
	ExtraSourceExts     []string          `json:"extra_source_exts,omitempty"`
	ExportSourceDirect  bool              `json:"export_source_direct,omitempty"`
	SupportsPragmaCheck bool              `json:"supports_pragma_check,omitempty"`
	CopyExtraToRuntime  bool              `json:"copy_extra_to_runtime,omitempty"`
}

// LanguageRegistry holds the enabled language profiles for plugin.oi_coding.
type LanguageRegistry struct {
	profiles map[string]LanguageProfile
}

// DefaultLanguageRegistry constructs the canonical ICPC concise language set:
// c (gcc gnu11 -O2), cpp (g++ gnu++20 -O2), and python3 (py_compile + python3/pypy3).
func DefaultLanguageRegistry() *LanguageRegistry {
	gccBin := strings.TrimSpace(os.Getenv(EnvGCCBin))
	if gccBin == "" {
		gccBin = "gcc"
	}
	gppBin := strings.TrimSpace(os.Getenv(EnvGPPBin))
	if gppBin == "" {
		gppBin = "g++"
	}
	pyBin := strings.TrimSpace(os.Getenv(EnvPython3Bin))
	if pyBin == "" {
		pyBin = "python3"
	}

	reg := &LanguageRegistry{
		profiles: map[string]LanguageProfile{
			"c": {
				ID:                  "c",
				Capability:          "lang:c",
				SourceFilename:      "main.c",
				ArtifactName:        "main",
				CompileArgv:         []string{gccBin, "-x", "c", "-O2", "-std=gnu11", "-Wall", "-DONLINE_JUDGE", "-I.", "main.c", "-o", "main", "-lm"},
				RunArgv:             []string{"./main"},
				Env:                 map[string]string{"ONLINE_JUDGE": "1", "PATH": defaultSandboxPATH},
				ExtraSourceExts:     []string{".c"},
				SupportsPragmaCheck: true,
			},
			"cpp": {
				ID:                  "cpp",
				Capability:          "lang:cpp",
				SourceFilename:      "main.cpp",
				ArtifactName:        "main",
				CompileArgv:         []string{gppBin, "-x", "c++", "-O2", "-std=gnu++20", "-Wall", "-DONLINE_JUDGE", "-I.", "main.cpp", "-o", "main", "-lm"},
				RunArgv:             []string{"./main"},
				Env:                 map[string]string{"ONLINE_JUDGE": "1", "PATH": defaultSandboxPATH},
				ExtraSourceExts:     []string{".cpp", ".cc", ".cxx", ".c"},
				SupportsPragmaCheck: true,
			},
			"python3": {
				ID:                 "python3",
				Capability:         "lang:python3",
				SourceFilename:     "main.py",
				ArtifactName:       "main.py",
				CompileArgv:        []string{pyBin, "-m", "py_compile", "main.py"},
				RunArgv:            []string{pyBin, "main.py"},
				Env:                map[string]string{"ONLINE_JUDGE": "1", "PATH": defaultSandboxPATH},
				ExportSourceDirect: true,
				CopyExtraToRuntime: true,
			},
		},
	}
	return reg
}

// LoadLanguageRegistryFromEnv creates the default registry and merges any node-local
// language extensions/overrides from SIMULSYS_OI_LANGUAGES_CONFIG or SIMULSYS_OI_LANGUAGES_JSON.
func LoadLanguageRegistryFromEnv() (*LanguageRegistry, error) {
	reg := DefaultLanguageRegistry()
	if cfgPath := strings.TrimSpace(os.Getenv(EnvLanguagesConfig)); cfgPath != "" {
		raw, err := os.ReadFile(cfgPath)
		if err != nil {
			return nil, fmt.Errorf("read %s (%q): %w", EnvLanguagesConfig, cfgPath, err)
		}
		if err := reg.MergeJSON(raw); err != nil {
			return nil, fmt.Errorf("parse %s: %w", EnvLanguagesConfig, err)
		}
	}
	if inline := strings.TrimSpace(os.Getenv(EnvLanguagesJSON)); inline != "" {
		if err := reg.MergeJSON([]byte(inline)); err != nil {
			return nil, fmt.Errorf("parse %s: %w", EnvLanguagesJSON, err)
		}
	}
	return reg, nil
}

// MergeJSON merges a JSON map of language_id -> LanguageProfile into the registry,
// allowing nodes to point python3 at pypy3 or add languages such as java/kotlin without code changes.
func (r *LanguageRegistry) MergeJSON(raw []byte) error {
	var overrides map[string]LanguageProfile
	if err := json.Unmarshal(raw, &overrides); err != nil {
		return err
	}
	for rawID, prof := range overrides {
		id := strings.TrimSpace(rawID)
		if id == "" {
			return fmt.Errorf("language id must not be blank")
		}
		prof.ID = id
		if strings.TrimSpace(prof.Capability) == "" {
			prof.Capability = "lang:" + id
		}
		if strings.TrimSpace(prof.SourceFilename) == "" || strings.TrimSpace(prof.ArtifactName) == "" {
			return fmt.Errorf("language %q requires source_filename and artifact_name", id)
		}
		if len(prof.RunArgv) == 0 {
			return fmt.Errorf("language %q requires non-empty run_argv", id)
		}
		env := map[string]string{
			"ONLINE_JUDGE": "1",
			"PATH":         defaultSandboxPATH,
		}
		maps.Copy(env, prof.Env)
		prof.Env = env
		r.profiles[id] = prof
	}
	return nil
}

// Register adds or replaces a LanguageProfile in the registry.
func (r *LanguageRegistry) Register(id string, prof LanguageProfile) {
	id = strings.TrimSpace(id)
	prof.ID = id
	if prof.Capability == "" {
		prof.Capability = "lang:" + id
	}
	env := map[string]string{
		"ONLINE_JUDGE": "1",
		"PATH":         defaultSandboxPATH,
	}
	maps.Copy(env, prof.Env)
	prof.Env = env
	r.profiles[id] = prof
}

// Get retrieves a copy of the LanguageProfile for id.
func (r *LanguageRegistry) Get(id string) (LanguageProfile, bool) {
	prof, ok := r.profiles[strings.TrimSpace(id)]
	if !ok {
		return LanguageProfile{}, false
	}
	prof.CompileArgv = append([]string(nil), prof.CompileArgv...)
	prof.RunArgv = append([]string(nil), prof.RunArgv...)
	prof.ExtraSourceExts = append([]string(nil), prof.ExtraSourceExts...)
	prof.Env = maps.Clone(prof.Env)
	return prof, true
}

// BuildCompileArgv returns the effective compile argv with any extra compile source files injected.
func (p LanguageProfile) BuildCompileArgv(extraFiles []string) []string {
	argv := append([]string(nil), p.CompileArgv...)
	if len(extraFiles) == 0 || len(p.ExtraSourceExts) == 0 {
		return argv
	}

	var extraSources []string
	for _, f := range extraFiles {
		ext := strings.ToLower(filepath.Ext(f))
		for _, allowed := range p.ExtraSourceExts {
			if ext == allowed {
				extraSources = append(extraSources, f)
				break
			}
		}
	}
	if len(extraSources) == 0 {
		return argv
	}

	// Insert extra source files right after the primary source filename (or before "-o").
	insertAt := len(argv)
	for i, arg := range argv {
		if arg == p.SourceFilename {
			insertAt = i + 1
			break
		}
		if arg == "-o" {
			insertAt = i
			break
		}
	}
	out := make([]string, 0, len(argv)+len(extraSources))
	out = append(out, argv[:insertAt]...)
	out = append(out, extraSources...)
	out = append(out, argv[insertAt:]...)
	return out
}

// BuildRunArgv returns the effective runtime argv with optional {memory_mb} substitution.
func (p LanguageProfile) BuildRunArgv(memoryLimitMB int64) []string {
	out := make([]string, len(p.RunArgv))
	memStr := strconv.FormatInt(memoryLimitMB, 10)
	for i, arg := range p.RunArgv {
		out[i] = strings.ReplaceAll(arg, "{memory_mb}", memStr)
	}
	return out
}

// HelperCompileArgv builds the g++ compile command for dataset checker.cpp or interactor.cpp.
func (r *LanguageRegistry) HelperCompileArgv(sourceName, outputName string) []string {
	gppBin := "g++"
	if cpp, ok := r.Get("cpp"); ok && len(cpp.CompileArgv) > 0 {
		gppBin = cpp.CompileArgv[0]
	}
	return []string{gppBin, "-x", "c++", "-O2", "-std=gnu++20", "-Wall", "-DONLINE_JUDGE", "-I.", sourceName, "-o", outputName, "-lm"}
}
