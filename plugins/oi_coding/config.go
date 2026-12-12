package oi_coding

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/oicases"
	"simulsys/sdk/go/pluginsdk"
)

const (
	PluginID         = "plugin.oi_coding"
	PluginVersion    = "1.0.0"
	PluginAPIVersion = "v1"
	ExecutionMode    = "staged_dag"
	BaseCapability   = "plugin:plugin.oi_coding@^1.0"

	JudgeModeStandard    = "standard"
	JudgeModeInteractive = "interactive"

	IOModeStdio = "stdio"
	IOModeFile  = "file"

	ScoringModeMin = "min"
	ScoringModeSum = "sum"

	DefaultCompileTimeLimitMs   = int64(10_000)
	DefaultCompileMemoryLimitMB = int64(1024)
	DefaultOutputLimitKB        = int64(16 * 1024) // 16 MiB
	MaxCompileStderrBytes       = 64 * 1024
	DefaultInteractiveLogBytes  = 64 * 1024
)

// ProblemConfig is the validated configuration schema for plugin.oi_coding.
type ProblemConfig struct {
	JudgeMode            string          `json:"judge_mode"`
	AllowedLanguages     []string        `json:"allowed_languages"`
	TimeLimitMs          int64           `json:"time_limit_ms"`
	MemoryLimitMB        int64           `json:"memory_limit_mb"`
	OutputLimitKB        int64           `json:"output_limit_kb,omitempty"`
	IOMode               string          `json:"io_mode,omitempty"`
	InputFilename        string          `json:"input_filename,omitempty"`
	OutputFilename       string          `json:"output_filename,omitempty"`
	ForbidPragmaOptimize bool            `json:"forbid_pragma_optimize,omitempty"`
	CompileTimeLimitMs   int64           `json:"compile_time_limit_ms,omitempty"`
	CompileMemoryLimitMB int64           `json:"compile_memory_limit_mb,omitempty"`
	BatchSize            int             `json:"batch_size,omitempty"`
	ExtraCompileFiles    []string        `json:"extra_compile_files,omitempty"`
	Checker              *CheckerSpec    `json:"checker,omitempty"`
	Interactor           *InteractorSpec `json:"interactor,omitempty"`
	Cases                []FlatCaseSpec  `json:"cases,omitempty"`
	Subtasks             []SubtaskSpec   `json:"subtasks,omitempty"`
}

// CheckerSpec configures standard-mode output checking (built-in or custom testlib.h SPJ).
type CheckerSpec struct {
	Kind          string  `json:"kind,omitempty"`
	AbsTol        float64 `json:"abs_tol,omitempty"`
	RelTol        float64 `json:"rel_tol,omitempty"`
	SourcePath    string  `json:"source_path,omitempty"`
	BinaryPath    string  `json:"binary_path,omitempty"`
	Language      string  `json:"language,omitempty"`
	TimeLimitMs   int64   `json:"time_limit_ms,omitempty"`
	MemoryLimitMB int64   `json:"memory_limit_mb,omitempty"`
}

// InteractorSpec configures interactive-mode interactor execution and bounded log export.
type InteractorSpec struct {
	SourcePath    string `json:"source_path,omitempty"`
	BinaryPath    string `json:"binary_path,omitempty"`
	Language      string `json:"language,omitempty"`
	ClockLimitMs  int64  `json:"clock_limit_ms,omitempty"`
	GracePeriodMs int64  `json:"grace_period_ms,omitempty"`
	TimeLimitMs   int64  `json:"time_limit_ms,omitempty"`
	MemoryLimitMB int64  `json:"memory_limit_mb,omitempty"`
	ExportLog     bool   `json:"export_log,omitempty"`
	LogVisibility string `json:"log_visibility,omitempty"`
	MaxLogBytes   int    `json:"max_log_bytes,omitempty"`
}

// FlatCaseSpec represents one test case in flat cases[] mode.
type FlatCaseSpec struct {
	ID         string  `json:"id"`
	Input      string  `json:"input"`
	Output     string  `json:"output"`
	Points     float64 `json:"points,omitempty"`
	Visibility string  `json:"visibility,omitempty"`
}

// SubtaskSpec represents one logical subtask group in subtasks[] mode.
type SubtaskSpec struct {
	ID          string         `json:"id"`
	Label       string         `json:"label,omitempty"`
	Points      float64        `json:"points"`
	ScoringMode string         `json:"scoring_mode,omitempty"`
	DependsOn   []string       `json:"depends_on,omitempty"`
	FailFast    bool           `json:"fail_fast,omitempty"`
	Visibility  string         `json:"visibility,omitempty"`
	Cases       []FlatCaseSpec `json:"cases"`
}

// NormalizedSubtask is the uniform internal representation for both flat cases[] and subtasks[].
type NormalizedSubtask struct {
	ID          string
	Label       string
	Points      float64
	ScoringMode string
	DependsOn   []string
	FailFast    bool
	Visibility  string
	IsFlat      bool
	Cases       []FlatCaseSpec
}

// AnswerContent is the canonical answer payload content submitted by a user.
type AnswerContent struct {
	Language   string `json:"language"`
	SourceCode string `json:"source_code"`
}

type answerEnvelope struct {
	SchemaVersion string          `json:"schema_version"`
	Content       json.RawMessage `json:"content"`
}

// ParseAnswerPayload parses either Panel's canonical AnswerPayload envelope
// {schema_version, content: {language, source_code}} or a direct {language, source_code} object.
func ParseAnswerPayload(raw []byte) (AnswerContent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return AnswerContent{}, fmt.Errorf("empty answer_payload_json")
	}
	var env answerEnvelope
	if err := json.Unmarshal(trimmed, &env); err == nil && len(bytes.TrimSpace(env.Content)) > 0 {
		var content AnswerContent
		if err := json.Unmarshal(env.Content, &content); err != nil {
			return AnswerContent{}, fmt.Errorf("invalid answer_payload.content: %w", err)
		}
		content.Language = strings.TrimSpace(content.Language)
		return content, nil
	}
	var direct AnswerContent
	if err := json.Unmarshal(trimmed, &direct); err != nil {
		return AnswerContent{}, fmt.Errorf("invalid answer_payload_json: %w", err)
	}
	direct.Language = strings.TrimSpace(direct.Language)
	return direct, nil
}

func (c ProblemConfig) EffectiveIOMode() string {
	if strings.TrimSpace(c.IOMode) == "" {
		return IOModeStdio
	}
	return strings.TrimSpace(c.IOMode)
}

func (c ProblemConfig) EffectiveBatchSize() int {
	if c.BatchSize <= 0 {
		return pluginsdk.DefaultBatchSize
	}
	return c.BatchSize
}

func (c ProblemConfig) EffectiveCompileTimeLimitMs() int64 {
	if c.CompileTimeLimitMs <= 0 {
		return DefaultCompileTimeLimitMs
	}
	return c.CompileTimeLimitMs
}

func (c ProblemConfig) EffectiveCompileMemoryLimitMB() int64 {
	if c.CompileMemoryLimitMB <= 0 {
		return DefaultCompileMemoryLimitMB
	}
	return c.CompileMemoryLimitMB
}

func (c ProblemConfig) EffectiveOutputLimitBytes() int64 {
	kb := c.OutputLimitKB
	if kb <= 0 {
		kb = DefaultOutputLimitKB
	}
	return kb * 1024
}

func (c ProblemConfig) EffectiveCheckerKind() string {
	if c.Checker == nil || strings.TrimSpace(c.Checker.Kind) == "" {
		return pluginsdk.CheckerTokenIgnoreWS
	}
	return strings.TrimSpace(c.Checker.Kind)
}

func (c ProblemConfig) NeedsCompileChecker() bool {
	return c.JudgeMode == JudgeModeStandard &&
		c.EffectiveCheckerKind() == pluginsdk.CheckerCustomTestlib &&
		c.Checker != nil &&
		strings.TrimSpace(c.Checker.SourcePath) != ""
}

func (c ProblemConfig) NeedsCompileInteractor() bool {
	return c.JudgeMode == JudgeModeInteractive &&
		c.Interactor != nil &&
		strings.TrimSpace(c.Interactor.SourcePath) != ""
}

// NormalizedSubtasks unifies flat cases[] and grouped subtasks[] into a deterministic slice.
func (c ProblemConfig) NormalizedSubtasks() []NormalizedSubtask {
	if len(c.Subtasks) > 0 {
		out := make([]NormalizedSubtask, 0, len(c.Subtasks))
		for _, st := range c.Subtasks {
			mode := strings.TrimSpace(st.ScoringMode)
			if mode == "" {
				mode = ScoringModeMin
			}
			label := strings.TrimSpace(st.Label)
			if label == "" {
				label = st.ID
			}
			out = append(out, NormalizedSubtask{
				ID:          strings.TrimSpace(st.ID),
				Label:       label,
				Points:      st.Points,
				ScoringMode: mode,
				DependsOn:   append([]string(nil), st.DependsOn...),
				FailFast:    st.FailFast,
				Visibility:  strings.TrimSpace(st.Visibility),
				Cases:       append([]FlatCaseSpec(nil), st.Cases...),
			})
		}
		return out
	}
	if len(c.Cases) == 0 {
		return nil
	}
	cases := make([]FlatCaseSpec, len(c.Cases))
	var total float64
	for i, tc := range c.Cases {
		if tc.Points <= 0 {
			tc.Points = 1
		}
		total += tc.Points
		cases[i] = tc
	}
	return []NormalizedSubtask{
		{
			ID:          "default",
			Label:       "All Test Cases",
			Points:      total,
			ScoringMode: ScoringModeSum,
			IsFlat:      true,
			Cases:       cases,
		},
	}
}

func parseAndValidateConfig(raw []byte, datasetDir string, langs *LanguageRegistry) (ProblemConfig, []*simulsysv1.ValidationDiagnostic, error) {
	var diags []*simulsysv1.ValidationDiagnostic
	addErr := func(p, code, msg string) {
		diags = append(diags, &simulsysv1.ValidationDiagnostic{
			Path:     p,
			Code:     code,
			Message:  msg,
			Severity: "error",
		})
	}

	if len(bytes.TrimSpace(raw)) == 0 {
		addErr("", "EMPTY_CONFIG", "problem_config_json must not be empty")
		return ProblemConfig{}, diags, nil
	}
	var cfg ProblemConfig
	if err := json.Unmarshal(raw, &cfg); err != nil {
		addErr("", "MALFORMED_JSON", fmt.Sprintf("invalid problem_config_json: %v", err))
		return ProblemConfig{}, diags, nil
	}

	cfg.JudgeMode = strings.TrimSpace(cfg.JudgeMode)
	if cfg.JudgeMode != JudgeModeStandard && cfg.JudgeMode != JudgeModeInteractive {
		addErr("judge_mode", "INVALID_JUDGE_MODE", fmt.Sprintf("judge_mode must be %q or %q, got %q", JudgeModeStandard, JudgeModeInteractive, cfg.JudgeMode))
	}

	if len(cfg.AllowedLanguages) == 0 {
		addErr("allowed_languages", "EMPTY_LANGUAGES", "allowed_languages must contain at least one language")
	} else {
		seenLang := make(map[string]struct{}, len(cfg.AllowedLanguages))
		for i, lang := range cfg.AllowedLanguages {
			trimmed := strings.TrimSpace(lang)
			if trimmed == "" {
				addErr(fmt.Sprintf("allowed_languages[%d]", i), "BLANK_LANGUAGE", "language identifier must not be blank")
				continue
			}
			if _, dup := seenLang[trimmed]; dup {
				addErr(fmt.Sprintf("allowed_languages[%d]", i), "DUPLICATE_LANGUAGE", fmt.Sprintf("duplicate language %q", trimmed))
				continue
			}
			seenLang[trimmed] = struct{}{}
			if langs != nil {
				if _, ok := langs.Get(trimmed); !ok {
					addErr(fmt.Sprintf("allowed_languages[%d]", i), "UNSUPPORTED_LANGUAGE", fmt.Sprintf("language %q is not configured on this judge node", trimmed))
				}
			}
		}
	}

	if cfg.TimeLimitMs < 100 || cfg.TimeLimitMs > 60_000 {
		addErr("time_limit_ms", "INVALID_TIME_LIMIT", "time_limit_ms must be between 100 and 60000")
	}
	if cfg.MemoryLimitMB < 16 || cfg.MemoryLimitMB > 4096 {
		addErr("memory_limit_mb", "INVALID_MEMORY_LIMIT", "memory_limit_mb must be between 16 and 4096")
	}
	if cfg.OutputLimitKB != 0 && (cfg.OutputLimitKB < 64 || cfg.OutputLimitKB > 262_144) {
		addErr("output_limit_kb", "INVALID_OUTPUT_LIMIT", "output_limit_kb must be between 64 and 262144")
	}
	if cfg.CompileTimeLimitMs != 0 && (cfg.CompileTimeLimitMs < 1000 || cfg.CompileTimeLimitMs > 60_000) {
		addErr("compile_time_limit_ms", "INVALID_COMPILE_TIME_LIMIT", "compile_time_limit_ms must be between 1000 and 60000")
	}
	if cfg.CompileMemoryLimitMB != 0 && (cfg.CompileMemoryLimitMB < 128 || cfg.CompileMemoryLimitMB > 4096) {
		addErr("compile_memory_limit_mb", "INVALID_COMPILE_MEMORY_LIMIT", "compile_memory_limit_mb must be between 128 and 4096")
	}
	if cfg.BatchSize < 0 || cfg.BatchSize > 256 {
		addErr("batch_size", "INVALID_BATCH_SIZE", "batch_size must be between 1 and 256")
	}

	ioMode := cfg.EffectiveIOMode()
	switch ioMode {
	case IOModeStdio:
	case IOModeFile:
		if cfg.JudgeMode == JudgeModeInteractive {
			addErr("io_mode", "INVALID_IO_MODE", "interactive mode requires io_mode = \"stdio\"")
		}
		if !isSafeSimpleFilename(cfg.InputFilename) {
			addErr("input_filename", "INVALID_FILENAME", "file io_mode requires a safe single input_filename")
		}
		if !isSafeSimpleFilename(cfg.OutputFilename) {
			addErr("output_filename", "INVALID_FILENAME", "file io_mode requires a safe single output_filename")
		}
		if cfg.InputFilename != "" && cfg.InputFilename == cfg.OutputFilename {
			addErr("output_filename", "DUPLICATE_FILENAME", "input_filename and output_filename must be distinct")
		}
	default:
		addErr("io_mode", "INVALID_IO_MODE", fmt.Sprintf("io_mode must be %q or %q, got %q", IOModeStdio, IOModeFile, ioMode))
	}

	// Helper files must not expose case data as compilation or runtime inputs.
	checkDatasetFile := func(diagPath, rel string) {
		clean, err := validateSafeRelPath(rel)
		if err != nil {
			addErr(diagPath, "INVALID_DATASET_PATH", err.Error())
			return
		}
		if strings.TrimSpace(datasetDir) == "" {
			addErr(diagPath, "MISSING_DATASET", fmt.Sprintf("dataset is required to locate %q", clean))
			return
		}
		full := filepath.Join(datasetDir, filepath.FromSlash(clean))
		info, err := os.Stat(full)
		if err != nil {
			addErr(diagPath, "MISSING_DATASET_FILE", fmt.Sprintf("dataset file %q not found", clean))
			return
		}
		if info.IsDir() {
			addErr(diagPath, "INVALID_DATASET_FILE", fmt.Sprintf("dataset path %q is a directory, expected regular file", clean))
		}
	}

	for i, extra := range cfg.ExtraCompileFiles {
		checkDatasetFile(fmt.Sprintf("extra_compile_files[%d]", i), extra)
	}

	// Validate checker (standard) or interactor (interactive).
	if cfg.JudgeMode == JudgeModeStandard {
		kind := cfg.EffectiveCheckerKind()
		switch kind {
		case pluginsdk.CheckerTokenIgnoreWS, pluginsdk.CheckerStrictBytes, pluginsdk.CheckerFloatTolerance:
			if cfg.Checker != nil && (cfg.Checker.AbsTol < 0 || cfg.Checker.RelTol < 0) {
				addErr("checker", "INVALID_CHECKER_TOLERANCE", "checker tolerances must be non-negative")
			}
		case pluginsdk.CheckerCustomTestlib:
			if cfg.Checker == nil {
				addErr("checker", "MISSING_CHECKER", "custom_testlib requires checker configuration")
			} else {
				hasSrc := strings.TrimSpace(cfg.Checker.SourcePath) != ""
				hasBin := strings.TrimSpace(cfg.Checker.BinaryPath) != ""
				if hasSrc == hasBin {
					addErr("checker", "INVALID_CHECKER_SOURCE", "custom_testlib requires exactly one of checker.source_path or checker.binary_path")
				} else if hasSrc {
					checkDatasetFile("checker.source_path", cfg.Checker.SourcePath)
				} else {
					checkDatasetFile("checker.binary_path", cfg.Checker.BinaryPath)
				}
			}
		default:
			addErr("checker.kind", "INVALID_CHECKER_KIND", fmt.Sprintf("unsupported checker kind %q", kind))
		}
	} else if cfg.JudgeMode == JudgeModeInteractive {
		if cfg.Interactor == nil {
			addErr("interactor", "MISSING_INTERACTOR", "interactive mode requires interactor configuration")
		} else {
			hasSrc := strings.TrimSpace(cfg.Interactor.SourcePath) != ""
			hasBin := strings.TrimSpace(cfg.Interactor.BinaryPath) != ""
			if hasSrc == hasBin {
				addErr("interactor", "INVALID_INTERACTOR_SOURCE", "interactive mode requires exactly one of interactor.source_path or interactor.binary_path")
			} else if hasSrc {
				checkDatasetFile("interactor.source_path", cfg.Interactor.SourcePath)
			} else {
				checkDatasetFile("interactor.binary_path", cfg.Interactor.BinaryPath)
			}
			if cfg.Interactor.ClockLimitMs != 0 && (cfg.Interactor.ClockLimitMs < 500 || cfg.Interactor.ClockLimitMs > 60_000) {
				addErr("interactor.clock_limit_ms", "INVALID_CLOCK_LIMIT", "interactor.clock_limit_ms must be between 500 and 60000")
			}
			if !pluginsdk.IsValidVisibility(cfg.Interactor.LogVisibility) {
				addErr("interactor.log_visibility", "INVALID_VISIBILITY", fmt.Sprintf("invalid interactor log_visibility %q", cfg.Interactor.LogVisibility))
			}
		}
	}

	// Validate cases[] vs subtasks[].
	if len(cfg.Cases) > 0 && len(cfg.Subtasks) > 0 {
		addErr("subtasks", "AMBIGUOUS_CASES", "specify either flat cases[] or grouped subtasks[], not both")
	} else if len(cfg.Cases) == 0 && len(cfg.Subtasks) == 0 {
		addErr("cases", "NO_TEST_CASES", "problem must define at least one test case in cases[] or subtasks[]")
	}

	// Case numbers follow declaration order across the whole problem, not the DAG.
	caseCount := 0
	checkCase := func(p string, tc FlatCaseSpec) {
		caseCount++
		id := strconv.Itoa(caseCount)
		if tc.ID != id {
			addErr(p+".id", "INVALID_CASE_ID", fmt.Sprintf("case id must be %q in declaration order", id))
		}
		input, output := oicases.Paths(caseCount)
		if tc.Input != input {
			addErr(p+".input", "INVALID_INPUT_PATH", fmt.Sprintf("case %s input must be %q", id, input))
		}
		if tc.Output != output {
			addErr(p+".output", "INVALID_OUTPUT_PATH", fmt.Sprintf("case %s output must be %q", id, output))
		}
		if !pluginsdk.IsValidVisibility(tc.Visibility) {
			addErr(p+".visibility", "INVALID_VISIBILITY", fmt.Sprintf("invalid visibility %q", tc.Visibility))
		}
	}

	var totalPoints float64
	for i, tc := range cfg.Cases {
		p := fmt.Sprintf("cases[%d]", i)
		checkCase(p, tc)
		pts := tc.Points
		if pts == 0 {
			pts = 1
		}
		if pts < 0 {
			addErr(p+".points", "INVALID_POINTS", "case points must be > 0")
		} else {
			totalPoints += pts
		}
	}

	if len(cfg.Subtasks) > 0 {
		subtaskByID := make(map[string]SubtaskSpec, len(cfg.Subtasks))
		for i, st := range cfg.Subtasks {
			p := fmt.Sprintf("subtasks[%d]", i)
			id := strings.TrimSpace(st.ID)
			if id == "" {
				addErr(p+".id", "EMPTY_SUBTASK_ID", "subtask id is required")
			} else if _, dup := subtaskByID[id]; dup {
				addErr(p+".id", "DUPLICATE_SUBTASK_ID", fmt.Sprintf("duplicate subtask id %q", id))
			} else {
				subtaskByID[id] = st
			}
			if st.Points <= 0 {
				addErr(p+".points", "INVALID_POINTS", "subtask points must be > 0")
			} else {
				totalPoints += st.Points
			}
			mode := strings.TrimSpace(st.ScoringMode)
			if mode != "" && mode != ScoringModeMin && mode != ScoringModeSum {
				addErr(p+".scoring_mode", "INVALID_SCORING_MODE", fmt.Sprintf("subtask scoring_mode must be %q or %q", ScoringModeMin, ScoringModeSum))
			}
			if !pluginsdk.IsValidVisibility(st.Visibility) {
				addErr(p+".visibility", "INVALID_VISIBILITY", fmt.Sprintf("invalid visibility %q", st.Visibility))
			}
			if len(st.Cases) == 0 {
				addErr(p+".cases", "EMPTY_SUBTASK_CASES", "subtask must contain at least one test case")
			}
			for j, tc := range st.Cases {
				checkCase(fmt.Sprintf("%s.cases[%d]", p, j), tc)
			}
		}

		// Check subtask depends_on references and acyclicity via Kahn's algorithm.
		inDegree := make(map[string]int, len(subtaskByID))
		dependents := make(map[string][]string, len(subtaskByID))
		for i, st := range cfg.Subtasks {
			id := strings.TrimSpace(st.ID)
			if id == "" {
				continue
			}
			seenDep := make(map[string]struct{}, len(st.DependsOn))
			for j, rawDep := range st.DependsOn {
				dep := strings.TrimSpace(rawDep)
				dp := fmt.Sprintf("subtasks[%d].depends_on[%d]", i, j)
				if dep == "" {
					addErr(dp, "EMPTY_DEPENDENCY", "depends_on entry must not be blank")
					continue
				}
				if dep == id {
					addErr(dp, "SELF_DEPENDENCY", fmt.Sprintf("subtask %q cannot depend on itself", id))
					continue
				}
				if _, exists := subtaskByID[dep]; !exists {
					addErr(dp, "UNKNOWN_DEPENDENCY", fmt.Sprintf("subtask %q depends on unknown subtask %q", id, dep))
					continue
				}
				if _, dup := seenDep[dep]; dup {
					continue
				}
				seenDep[dep] = struct{}{}
				dependents[dep] = append(dependents[dep], id)
				inDegree[id]++
			}
		}
		queue := make([]string, 0, len(subtaskByID))
		for id := range subtaskByID {
			if inDegree[id] == 0 {
				queue = append(queue, id)
			}
		}
		visited := 0
		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			visited++
			for _, nxt := range dependents[cur] {
				inDegree[nxt]--
				if inDegree[nxt] == 0 {
					queue = append(queue, nxt)
				}
			}
		}
		if visited != len(subtaskByID) {
			addErr("subtasks", "SUBTASK_DEPENDENCY_CYCLE", "subtasks depends_on graph contains a cycle")
		}
	}

	if totalPoints <= 0 {
		addErr("subtasks", "NON_POSITIVE_TOTAL_POINTS", "total problem points must be > 0")
	}

	if len(diags) == 0 {
		if strings.TrimSpace(datasetDir) == "" {
			addErr("cases", "MISSING_DATASET", "dataset is required for OI cases")
		} else if available, invalid, err := validateDataset(datasetDir); err != nil {
			return cfg, nil, err
		} else if invalid != nil {
			addErr("cases", "INVALID_DATASET_LAYOUT", invalid.Error())
		} else if available < caseCount {
			input, output := oicases.Paths(available + 1)
			addErr("cases", "MISSING_DATASET_FILE", fmt.Sprintf("dataset is missing %q and %q", input, output))
		}
	}

	return cfg, diags, nil
}

// Inspect the full dataset, including files not referenced by the config.
// With both sequences contiguous, a count suffices to verify all references.
func validateDataset(dir string) (int, error, error) {
	var paths []string
	caseFiles := 0
	var invalid error
	err := fs.WalkDir(os.DirFS(dir), ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil {
			return fmt.Errorf("cannot read dataset path %q: %w", name, err)
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			invalid = fmt.Errorf("dataset path %q is not a regular file", name)
			return fs.SkipAll
		}
		if strings.HasPrefix(name, "cases/") {
			caseFiles++
		}
		paths = append(paths, name)
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	if invalid != nil {
		return 0, invalid, nil
	}
	return caseFiles / 2, oicases.ValidatePaths(paths), nil
}

func isSafeSimpleFilename(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || trimmed == "." || trimmed == ".." {
		return false
	}
	if strings.ContainsAny(trimmed, `/\`) {
		return false
	}
	return true
}

func validateSafeRelPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", fmt.Errorf("path must not be empty")
	}
	if strings.HasPrefix(trimmed, "/") || strings.HasPrefix(trimmed, `\`) || filepath.IsAbs(trimmed) {
		return "", fmt.Errorf("path %q must be relative to dataset_dir", raw)
	}
	slashed := strings.ReplaceAll(trimmed, `\`, "/")
	for _, seg := range strings.Split(slashed, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path %q contains path traversal", raw)
		}
	}
	clean := path.Clean(slashed)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("path %q escapes dataset_dir", raw)
	}
	if root, _, _ := strings.Cut(clean, "/"); strings.EqualFold(root, "cases") {
		return "", fmt.Errorf("helper file %q must be outside cases/", raw)
	}
	return clean, nil
}

// --- Pragma optimize guard & compiler stderr sanitization ---

var (
	lineContinuationRe  = regexp.MustCompile(`\\\r?\n`)
	pragmaGCCOptimizeRe = regexp.MustCompile(`(?i)#\s*pragma\s+GCC\s+optimize\b`)
	attributeOptimizeRe = regexp.MustCompile(`(?i)__attribute__\s*\(\s*\([^)]*\b_{0,2}optimize_{0,2}\s*\(`)
	unixAbsPathRe       = regexp.MustCompile(`(?m)(^|[\s:'"(])(/(?:tmp|var|home|root|opt|srv|data|mnt|Users|private|etc|proc|run)/[^\s:'")\]]*)`)
	windowsAbsPathRe    = regexp.MustCompile(`(?m)(^|[\s:'"(])([A-Za-z]:[\\/][^\s:'")\]]*)`)
)

// DetectForbiddenPragma reports whether C/C++ source code contains forbidden
// `#pragma GCC optimize` or `__attribute__((optimize(...)))` directives.
func DetectForbiddenPragma(source string) (string, bool) {
	normalized := lineContinuationRe.ReplaceAllString(source, "")
	if m := pragmaGCCOptimizeRe.FindString(normalized); m != "" {
		return "forbidden directive detected: #pragma GCC optimize", true
	}
	if m := attributeOptimizeRe.FindString(normalized); m != "" {
		return "forbidden attribute detected: __attribute__((optimize(...)))", true
	}
	return "", false
}

// SanitizeCompilerOutput strips host absolute paths and truncates compiler diagnostics to maxBytes (64KB).
func SanitizeCompilerOutput(raw []byte, hostDirs []string, maxBytes int) string {
	s := string(raw)
	for _, dir := range hostDirs {
		d := strings.TrimSpace(dir)
		if d == "" {
			continue
		}
		for _, variant := range []string{d, filepath.ToSlash(d), filepath.Clean(d)} {
			if variant == "" || variant == "/" || variant == "." {
				continue
			}
			s = strings.ReplaceAll(s, variant+"/", "")
			s = strings.ReplaceAll(s, variant+`\`, "")
			s = strings.ReplaceAll(s, variant, "<sandbox>")
		}
	}
	s = unixAbsPathRe.ReplaceAllStringFunc(s, func(match string) string {
		loc := unixAbsPathRe.FindStringSubmatchIndex(match)
		if len(loc) < 6 {
			return match
		}
		prefix := match[loc[2]:loc[3]]
		absPath := match[loc[4]:loc[5]]
		return prefix + path.Base(absPath)
	})
	s = windowsAbsPathRe.ReplaceAllStringFunc(s, func(match string) string {
		loc := windowsAbsPathRe.FindStringSubmatchIndex(match)
		if len(loc) < 6 {
			return match
		}
		prefix := match[loc[2]:loc[3]]
		absPath := match[loc[4]:loc[5]]
		return prefix + path.Base(strings.ReplaceAll(absPath, `\`, "/"))
	})

	s = strings.TrimSpace(s)
	if maxBytes <= 0 {
		maxBytes = MaxCompileStderrBytes
	}
	if len(s) <= maxBytes {
		return s
	}
	const suffix = "\n... [truncated]"
	limit := max(0, maxBytes-len(suffix))
	for limit > 0 && !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit] + suffix
}
