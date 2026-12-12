package oi_coding

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/oicases"
	"simulsys/sdk/go/pluginsdk"
)

//go:embed manifest.json
var embeddedManifestJSON []byte

//go:embed runtime.json
var embeddedRuntimeJSON []byte

//go:embed testlib.h
var embeddedTestlibH []byte

// ManifestJSON returns a copy of the immutable declarative Plugin Manifest for plugin.oi_coding.
func ManifestJSON() []byte {
	return append([]byte(nil), embeddedManifestJSON...)
}

// RuntimeJSON returns a copy of the node-only runtime.json template for plugin.oi_coding.
func RuntimeJSON() []byte {
	return append([]byte(nil), embeddedRuntimeJSON...)
}

// BundledTestlibH returns a copy of the bundled standard Polygon/CF-compatible testlib.h header.
func BundledTestlibH() []byte {
	return append([]byte(nil), embeddedTestlibH...)
}

// Option customizes Plugin construction.
type Option func(*Plugin)

// WithLanguageRegistry overrides the language registry (for testing or node-specific extensions).
func WithLanguageRegistry(reg *LanguageRegistry) Option {
	return func(p *Plugin) {
		if reg != nil {
			p.langs = reg
		}
	}
}

// Plugin implements ProblemPluginService for unified OI coding, SPJ, file I/O, and dual-process interactive problems.
type Plugin struct {
	pluginsdk.BasePlugin
	host  pluginsdk.HostClient
	langs *LanguageRegistry
}

// New constructs a plugin.oi_coding v1.0.0 ProblemPluginService instance.
func New(host pluginsdk.HostClient, opts ...Option) *Plugin {
	p := &Plugin{
		BasePlugin: pluginsdk.NewBasePlugin(embeddedManifestJSON),
		host:       host,
		langs:      DefaultLanguageRegistry(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// --- Internal Stage Unit payloads & unit result schemas ---

type unitPayload struct {
	Kind              string               `json:"kind"` // "build" | "case_batch"
	Language          string               `json:"language"`
	CompileChecker    bool                 `json:"compile_checker,omitempty"`
	CompileInteractor bool                 `json:"compile_interactor,omitempty"`
	SubtaskID         string               `json:"subtask_id,omitempty"`
	SubtaskVisibility string               `json:"subtask_visibility,omitempty"`
	Batch             *pluginsdk.CaseBatch `json:"batch,omitempty"`
}

type unitResultPayload struct {
	StageKind      string                        `json:"stage_kind"`
	SubtaskID      string                        `json:"subtask_id,omitempty"`
	Verdict        string                        `json:"verdict,omitempty"`
	CompileMessage string                        `json:"compile_message,omitempty"`
	CaseRuns       []pluginsdk.CaseRunReport     `json:"case_runs,omitempty"`
	Artifacts      []pluginsdk.ArtifactRefReport `json:"artifacts,omitempty"`
}

func datasetReadFailure(err error) *simulsysv1.StructuredError {
	return &simulsysv1.StructuredError{
		Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
		Category: "DATASET_READ_FAILED",
		Message:  err.Error(),
	}
}

// ValidateProblem validates language whitelist, resource limits, acyclic subtasks, total points > 0,
// and verifies that all case files, extra_compile_files, and custom checker/interactor files exist in dataset_dir.
func (p *Plugin) ValidateProblem(_ context.Context, req *simulsysv1.ValidateProblemRequest) (*simulsysv1.PluginValidateProblemResponse, error) {
	cfg, diags, readErr := parseAndValidateConfig(req.GetProblemConfigJson(), req.GetDatasetDir(), p.langs)
	if readErr != nil {
		return &simulsysv1.PluginValidateProblemResponse{Error: datasetReadFailure(readErr)}, nil
	}
	if len(diags) > 0 {
		msg := diags[0].GetMessage()
		if len(diags) > 1 {
			msg = fmt.Sprintf("%s (+%d more validation errors)", msg, len(diags)-1)
		}
		return &simulsysv1.PluginValidateProblemResponse{
			Valid:       false,
			Diagnostics: diags,
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  msg,
			},
		}, nil
	}

	subtasks := cfg.NormalizedSubtasks()
	totalCases := 0
	var totalPoints float64
	for _, st := range subtasks {
		totalCases += len(st.Cases)
		totalPoints += st.Points
	}
	summary, _ := json.Marshal(map[string]any{
		"judge_mode":        cfg.JudgeMode,
		"io_mode":           cfg.EffectiveIOMode(),
		"allowed_languages": cfg.AllowedLanguages,
		"subtask_count":     len(subtasks),
		"case_count":        totalCases,
		"total_points":      totalPoints,
	})
	return &simulsysv1.PluginValidateProblemResponse{
		Valid:              true,
		DerivedSummaryJson: summary,
	}, nil
}

// Plan builds the declarative staged_dag Execution Plan: build stage followed by batched subtask stages.
func (p *Plugin) Plan(_ context.Context, req *simulsysv1.PlanRequest) (*simulsysv1.PlanResponse, error) {
	cfg, diags, readErr := parseAndValidateConfig(req.GetProblemConfigJson(), req.GetDatasetDir(), p.langs)
	if readErr != nil {
		return &simulsysv1.PlanResponse{Error: datasetReadFailure(readErr)}, nil
	}
	if len(diags) > 0 {
		return &simulsysv1.PlanResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  diags[0].GetMessage(),
			},
		}, nil
	}

	answer, err := ParseAnswerPayload(req.GetAnswerPayloadJson())
	if err != nil {
		return &simulsysv1.PlanResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "INVALID_ANSWER_PAYLOAD",
				Message:  err.Error(),
			},
		}, nil
	}

	if !slices.Contains(cfg.AllowedLanguages, answer.Language) {
		return &simulsysv1.PlanResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "LANGUAGE_NOT_ALLOWED",
				Message:  fmt.Sprintf("language %q is not in problem allowed_languages %v", answer.Language, cfg.AllowedLanguages),
			},
		}, nil
	}

	langProf, ok := p.langs.Get(answer.Language)
	if !ok {
		return &simulsysv1.PlanResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  fmt.Sprintf("language %q is not configured on judge node", answer.Language),
			},
		}, nil
	}

	compileChecker := cfg.NeedsCompileChecker()
	compileInteractor := cfg.NeedsCompileInteractor()

	buildCaps := []string{"sandbox:precision_sandbox", langProf.Capability}
	if (compileChecker || compileInteractor) && !slices.Contains(buildCaps, "lang:cpp") {
		buildCaps = append(buildCaps, "lang:cpp")
	}

	buildOutputSlots := []string{"solution_bin"}
	if compileChecker {
		buildOutputSlots = append(buildOutputSlots, "checker_bin")
	}
	if compileInteractor {
		buildOutputSlots = append(buildOutputSlots, "interactor_bin")
	}

	buildPayloadRaw, err := json.Marshal(unitPayload{
		Kind:              "build",
		Language:          answer.Language,
		CompileChecker:    compileChecker,
		CompileInteractor: compileInteractor,
	})
	if err != nil {
		return nil, err
	}

	compileTimeoutMs := cfg.EffectiveCompileTimeLimitMs()*2 + 10_000
	if compileChecker || compileInteractor {
		compileTimeoutMs += cfg.EffectiveCompileTimeLimitMs() * 2
	}

	stages := []pluginsdk.StageSpec{
		{
			StageID:              "build",
			Kind:                 "compile",
			GatePolicy:           pluginsdk.GatePolicyAllUnitsPassed,
			RequiredCapabilities: buildCaps,
			OutputSlots:          buildOutputSlots,
			Units: []pluginsdk.StageUnitSpec{
				{
					UnitID:         "compile",
					ExecutionClass: pluginsdk.ExecutionClassIsolatedSingle,
					ResourceBudget: &pluginsdk.ResourceBudgetSpec{
						CPUCores:  1,
						MemoryMB:  cfg.EffectiveCompileMemoryLimitMB(),
						TimeoutMS: compileTimeoutMs,
					},
					RequiredCapabilities: buildCaps,
					OutputSlots:          buildOutputSlots,
					UnitPayload:          buildPayloadRaw,
				},
			},
		},
	}

	runCaps := []string{"sandbox:precision_sandbox", langProf.Capability}
	runMemMB := max(cfg.MemoryLimitMB, int64(64))
	if cfg.JudgeMode == JudgeModeInteractive && cfg.Interactor != nil && cfg.Interactor.MemoryLimitMB > 0 {
		runMemMB = max(runMemMB, cfg.MemoryLimitMB+cfg.Interactor.MemoryLimitMB)
	}

	subtasks := cfg.NormalizedSubtasks()
	for _, st := range subtasks {
		stageID := subtaskStageID(st.ID)
		deps := make([]string, 0, 1+len(st.DependsOn))
		deps = append(deps, "build")
		for _, dep := range st.DependsOn {
			deps = append(deps, subtaskStageID(dep))
		}

		items := make([]pluginsdk.CaseItem, len(st.Cases))
		for i, tc := range st.Cases {
			items[i] = pluginsdk.CaseItem{
				CaseID:     tc.ID,
				InputPath:  tc.Input,
				OutputPath: tc.Output,
				Visibility: tc.Visibility,
				Points:     tc.Points,
			}
		}

		batches := pluginsdk.BatchCases(items, pluginsdk.BatchOptions{
			StageID:    stageID,
			UnitPrefix: "batch",
			BatchSize:  cfg.EffectiveBatchSize(),
			FailFast:   st.FailFast,
		})

		units := make([]pluginsdk.StageUnitSpec, 0, len(batches))
		for _, b := range batches {
			bCopy := b
			payloadRaw, err := json.Marshal(unitPayload{
				Kind:              "case_batch",
				Language:          answer.Language,
				SubtaskID:         st.ID,
				SubtaskVisibility: st.Visibility,
				Batch:             &bCopy,
			})
			if err != nil {
				return nil, err
			}

			inputArts := map[string]pluginsdk.ArtifactInputSpec{
				"solution_bin": {FromStage: "build", FromUnit: "compile", OutputName: "solution_bin"},
			}
			if compileChecker {
				inputArts["checker_bin"] = pluginsdk.ArtifactInputSpec{FromStage: "build", FromUnit: "compile", OutputName: "checker_bin"}
			}
			if compileInteractor {
				inputArts["interactor_bin"] = pluginsdk.ArtifactInputSpec{FromStage: "build", FromUnit: "compile", OutputName: "interactor_bin"}
			}

			perCaseBudgetMs := cfg.TimeLimitMs*2 + 5_000
			if cfg.JudgeMode == JudgeModeInteractive && cfg.Interactor != nil && cfg.Interactor.ClockLimitMs > 0 {
				perCaseBudgetMs = max(perCaseBudgetMs, cfg.Interactor.ClockLimitMs+5_000)
			}
			batchTimeoutMs := int64(len(b.Cases))*perCaseBudgetMs + 10_000

			units = append(units, pluginsdk.StageUnitSpec{
				UnitID:         b.UnitID,
				ExecutionClass: pluginsdk.ExecutionClassIsolatedSingle,
				ResourceBudget: &pluginsdk.ResourceBudgetSpec{
					CPUCores:  1,
					MemoryMB:  runMemMB,
					TimeoutMS: batchTimeoutMs,
				},
				RequiredCapabilities: runCaps,
				InputArtifacts:       inputArts,
				FailFastGroup:        b.FailFastGroup,
				UnitPayload:          payloadRaw,
			})
		}

		stages = append(stages, pluginsdk.StageSpec{
			StageID:              stageID,
			Kind:                 "run",
			DependsOn:            deps,
			GatePolicy:           pluginsdk.GatePolicyAllUnitsPassed,
			RequiredCapabilities: runCaps,
			Units:                units,
		})
	}

	planJSON, err := json.Marshal(pluginsdk.ExecutionPlan{Stages: stages})
	if err != nil {
		return nil, err
	}
	return &simulsysv1.PlanResponse{ExecutionPlanJson: planJSON}, nil
}

// ExecuteUnit runs either the sandboxed build unit or a case_batch execution unit.
func (p *Plugin) ExecuteUnit(ctx context.Context, req *simulsysv1.ExecuteUnitRequest) (*simulsysv1.ExecuteUnitResponse, error) {
	if p.host == nil {
		return &simulsysv1.ExecuteUnitResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
				Category: "HOST_CLIENT_UNAVAILABLE",
				Message:  "HostService client is not configured",
			},
		}, nil
	}

	var cfg ProblemConfig
	if err := json.Unmarshal(req.GetProblemConfigJson(), &cfg); err != nil {
		return problemConfigInvalidExecResp(fmt.Sprintf("invalid problem_config_json: %v", err)), nil
	}

	var payload unitPayload
	if err := json.Unmarshal(req.GetUnitPayloadJson(), &payload); err != nil {
		return &simulsysv1.ExecuteUnitResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "INVALID_UNIT_PAYLOAD",
				Message:  fmt.Sprintf("invalid unit_payload_json: %v", err),
			},
		}, nil
	}

	switch payload.Kind {
	case "build":
		return p.executeBuild(ctx, req, cfg, payload)
	case "case_batch":
		return p.executeCaseBatch(ctx, req, cfg, payload)
	default:
		return &simulsysv1.ExecuteUnitResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "UNKNOWN_UNIT_KIND",
				Message:  fmt.Sprintf("unsupported unit kind %q", payload.Kind),
			},
		}, nil
	}
}

func (p *Plugin) executeBuild(ctx context.Context, req *simulsysv1.ExecuteUnitRequest, cfg ProblemConfig, payload unitPayload) (*simulsysv1.ExecuteUnitResponse, error) {
	answer, err := ParseAnswerPayload(req.GetAnswerPayloadJson())
	if err != nil {
		return &simulsysv1.ExecuteUnitResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "INVALID_ANSWER_PAYLOAD",
				Message:  err.Error(),
			},
		}, nil
	}

	langID := payload.Language
	if langID == "" {
		langID = answer.Language
	}
	langProf, ok := p.langs.Get(langID)
	if !ok {
		return problemConfigInvalidExecResp(fmt.Sprintf("unsupported language %q", langID)), nil
	}

	// Enforce forbid_pragma_optimize before invoking compiler.
	if cfg.ForbidPragmaOptimize && langProf.SupportsPragmaCheck {
		if reason, forbidden := DetectForbiddenPragma(answer.SourceCode); forbidden {
			return compileErrorExecResp(reason), nil
		}
	}

	workDir := req.GetTaskWorkDir()
	datasetDir := req.GetDatasetDir()
	hostDirs := []string{workDir, datasetDir}

	srcHostPath := filepath.Join(workDir, langProf.SourceFilename)
	if err := os.WriteFile(srcHostPath, []byte(answer.SourceCode), 0o600); err != nil {
		return nil, fmt.Errorf("write source file: %w", err)
	}

	copyIn := map[string]*simulsysv1.CopyInSource{
		langProf.SourceFilename: {Source: &simulsysv1.CopyInSource_HostPath{HostPath: srcHostPath}},
	}
	extraSandboxNames := make([]string, 0, len(cfg.ExtraCompileFiles))
	for _, rawExtra := range cfg.ExtraCompileFiles {
		clean, err := validateSafeRelPath(rawExtra)
		if err != nil {
			return problemConfigInvalidExecResp(fmt.Sprintf("invalid extra_compile_files entry %q: %v", rawExtra, err)), nil
		}
		extraHostPath := filepath.Join(datasetDir, filepath.FromSlash(clean))
		copyIn[clean] = &simulsysv1.CopyInSource{
			Source: &simulsysv1.CopyInSource_HostPath{HostPath: extraHostPath},
		}
		extraSandboxNames = append(extraSandboxNames, clean)
	}

	compileStdoutPath := filepath.Join(workDir, "compile.stdout")
	compileStderrPath := filepath.Join(workDir, "compile.stderr")
	compiledOutHostPath := filepath.Join(workDir, "compiled", langProf.ArtifactName)

	var copyOut map[string]string
	if !langProf.ExportSourceDirect {
		copyOut = map[string]string{
			langProf.ArtifactName: compiledOutHostPath,
		}
	}

	compileCPU := cfg.EffectiveCompileTimeLimitMs()
	compileClock := max(compileCPU*2, compileCPU+5_000)
	compileMem := cfg.EffectiveCompileMemoryLimitMB()

	compileRes, err := p.host.RunProcess(ctx, req.GetTaskToken(), &simulsysv1.ProcessSpec{
		Name:            "compile",
		SandboxProfile:  "precision_sandbox",
		Argv:            langProf.BuildCompileArgv(extraSandboxNames),
		Env:             langProf.Env,
		StdoutPath:      compileStdoutPath,
		StderrPath:      compileStderrPath,
		CpuLimitMs:      compileCPU,
		ClockLimitMs:    compileClock,
		MemoryLimitMb:   compileMem,
		PidsLimit:       64,
		MaxOutputBytes:  MaxCompileStderrBytes,
		CopyIn:          copyIn,
		CopyOut:         copyOut,
		CopyOutMaxBytes: 128 * 1024 * 1024,
	})
	if err != nil {
		return nil, err
	}

	if compileRes.GetStatus() != simulsysv1.ProcessStatus_PROCESS_STATUS_OK {
		diag := readAndSanitizeCompileDiag(compileStderrPath, compileStdoutPath, hostDirs)
		switch {
		case compileRes.GetOomKilled() || compileRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED:
			if diag == "" {
				diag = "compilation memory limit exceeded"
			} else {
				diag = "compilation memory limit exceeded: " + diag
			}
		case compileRes.GetStatus() == simulsysv1.ProcessStatus_PROCESS_STATUS_TIME_LIMIT_EXCEEDED:
			if diag == "" {
				diag = "compilation time limit exceeded"
			} else {
				diag = "compilation time limit exceeded: " + diag
			}
		case diag == "":
			diag = fmt.Sprintf("compilation failed (status=%v, exit_code=%d, signal=%d)", compileRes.GetStatus(), compileRes.GetExitCode(), compileRes.GetSignal())
		}
		return compileErrorExecResp(diag), nil
	}

	exportSrcPath := srcHostPath
	mediaType := "text/x-python"
	if !langProf.ExportSourceDirect {
		exportSrcPath = compiledOutHostPath
		mediaType = "application/octet-stream"
		if _, err := os.Stat(exportSrcPath); err != nil {
			diag := readAndSanitizeCompileDiag(compileStderrPath, compileStdoutPath, hostDirs)
			if diag == "" {
				diag = fmt.Sprintf("compiler did not produce expected output %q", langProf.ArtifactName)
			}
			return compileErrorExecResp(diag), nil
		}
	}

	solRef, err := p.host.ExportArtifact(ctx, req.GetTaskToken(), &simulsysv1.ExportArtifactRequest{
		Name:       langProf.ArtifactName,
		SourcePath: exportSrcPath,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		MediaType:  mediaType,
	})
	if err != nil {
		return nil, err
	}

	namedOutputs := map[string]*simulsysv1.ArtifactRef{
		"solution_bin": solRef,
	}
	exported := []*simulsysv1.ArtifactRef{solRef}

	// Optional: compile custom testlib.h checker in precision_sandbox.
	if payload.CompileChecker && cfg.Checker != nil {
		chkRef, errResp, err := p.compileDatasetHelper(ctx, req, cfg, "checker", cfg.Checker.SourcePath, hostDirs)
		if err != nil {
			return nil, err
		}
		if errResp != nil {
			return errResp, nil
		}
		namedOutputs["checker_bin"] = chkRef
		exported = append(exported, chkRef)
	}

	// Optional: compile custom testlib.h interactor in precision_sandbox.
	if payload.CompileInteractor && cfg.Interactor != nil {
		intRef, errResp, err := p.compileDatasetHelper(ctx, req, cfg, "interactor", cfg.Interactor.SourcePath, hostDirs)
		if err != nil {
			return nil, err
		}
		if errResp != nil {
			return errResp, nil
		}
		namedOutputs["interactor_bin"] = intRef
		exported = append(exported, intRef)
	}

	warnings := readAndSanitizeCompileDiag(compileStderrPath, "", hostDirs)
	resJSON, err := json.Marshal(unitResultPayload{
		StageKind:      "build",
		Verdict:        pluginsdk.VerdictAccepted,
		CompileMessage: warnings,
		CaseRuns: []pluginsdk.CaseRunReport{
			{
				CaseID:     "compile",
				Verdict:    pluginsdk.VerdictAccepted,
				Visibility: pluginsdk.VisibilityPublic,
				Note:       warnings,
				Metrics: map[string]any{
					"cpu_time_ms":    compileRes.GetCpuTimeMs(),
					"clock_time_ms":  compileRes.GetClockTimeMs(),
					"memory_peak_kb": compileRes.GetMemoryPeakKb(),
				},
			},
		},
	})
	if err != nil {
		return nil, err
	}

	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome:       simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED,
		UnitResultJson:    resJSON,
		NamedOutputs:      namedOutputs,
		ExportedArtifacts: exported,
	}, nil
}

func (p *Plugin) compileDatasetHelper(
	ctx context.Context,
	req *simulsysv1.ExecuteUnitRequest,
	cfg ProblemConfig,
	role string, // "checker" | "interactor"
	rawSourcePath string,
	hostDirs []string,
) (*simulsysv1.ArtifactRef, *simulsysv1.ExecuteUnitResponse, error) {
	cleanRel, err := validateSafeRelPath(rawSourcePath)
	if err != nil {
		return nil, problemConfigInvalidExecResp(fmt.Sprintf("invalid %s source_path: %v", role, err)), nil
	}
	datasetDir := req.GetDatasetDir()
	workDir := req.GetTaskWorkDir()
	srcHostPath := filepath.Join(datasetDir, filepath.FromSlash(cleanRel))
	if _, err := os.Stat(srcHostPath); err != nil {
		return nil, problemConfigInvalidExecResp(fmt.Sprintf("%s source file %q not found in dataset", role, cleanRel)), nil
	}

	sandboxSrcName := role + ".cpp"
	copyIn := map[string]*simulsysv1.CopyInSource{
		sandboxSrcName: {Source: &simulsysv1.CopyInSource_HostPath{HostPath: srcHostPath}},
	}

	// Auto-inject bundled testlib.h when dataset omits testlib.h.
	datasetTestlibRoot := filepath.Join(datasetDir, "testlib.h")
	datasetTestlibSibling := filepath.Join(filepath.Dir(srcHostPath), "testlib.h")
	switch {
	case isRegularFile(datasetTestlibSibling):
		copyIn["testlib.h"] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_HostPath{HostPath: datasetTestlibSibling}}
	case isRegularFile(datasetTestlibRoot):
		copyIn["testlib.h"] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_HostPath{HostPath: datasetTestlibRoot}}
	default:
		copyIn["testlib.h"] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_Content{Content: embeddedTestlibH}}
	}

	outHostPath := filepath.Join(workDir, "compiled", role)
	stderrPath := filepath.Join(workDir, role+"_compile.stderr")
	stdoutPath := filepath.Join(workDir, role+"_compile.stdout")

	compileCPU := cfg.EffectiveCompileTimeLimitMs()
	res, err := p.host.RunProcess(ctx, req.GetTaskToken(), &simulsysv1.ProcessSpec{
		Name:           "compile_" + role,
		SandboxProfile: "precision_sandbox",
		Argv:           p.langs.HelperCompileArgv(sandboxSrcName, role),
		Env: map[string]string{
			"ONLINE_JUDGE": "1",
			"PATH":         defaultSandboxPATH,
		},
		StdoutPath:      stdoutPath,
		StderrPath:      stderrPath,
		CpuLimitMs:      compileCPU,
		ClockLimitMs:    max(compileCPU*2, compileCPU+5_000),
		MemoryLimitMb:   cfg.EffectiveCompileMemoryLimitMB(),
		PidsLimit:       64,
		MaxOutputBytes:  MaxCompileStderrBytes,
		CopyIn:          copyIn,
		CopyOut:         map[string]string{role: outHostPath},
		CopyOutMaxBytes: 128 * 1024 * 1024,
	})
	if err != nil {
		return nil, nil, err
	}
	if res.GetStatus() != simulsysv1.ProcessStatus_PROCESS_STATUS_OK {
		diag := readAndSanitizeCompileDiag(stderrPath, stdoutPath, hostDirs)
		return nil, problemConfigInvalidExecResp(fmt.Sprintf("failed to compile %s %q: %s", role, cleanRel, diag)), nil
	}
	if _, err := os.Stat(outHostPath); err != nil {
		return nil, problemConfigInvalidExecResp(fmt.Sprintf("compiled %s binary not produced", role)), nil
	}

	ref, err := p.host.ExportArtifact(ctx, req.GetTaskToken(), &simulsysv1.ExportArtifactRequest{
		Name:       role,
		SourcePath: outHostPath,
		Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
		Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_INTERMEDIATE,
		Visibility: simulsysv1.Visibility_VISIBILITY_HIDDEN,
		MediaType:  "application/octet-stream",
	})
	if err != nil {
		return nil, nil, err
	}
	return ref, nil, nil
}

func (p *Plugin) executeCaseBatch(ctx context.Context, req *simulsysv1.ExecuteUnitRequest, cfg ProblemConfig, payload unitPayload) (*simulsysv1.ExecuteUnitResponse, error) {
	if payload.Batch == nil {
		return &simulsysv1.ExecuteUnitResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "MISSING_BATCH_PAYLOAD",
				Message:  "case_batch unit requires non-null batch payload",
			},
		}, nil
	}

	langProf, ok := p.langs.Get(payload.Language)
	if !ok {
		return problemConfigInvalidExecResp(fmt.Sprintf("unsupported language %q", payload.Language)), nil
	}

	solPath := req.GetResolvedInputPaths()["solution_bin"]
	if solPath == "" {
		return &simulsysv1.ExecuteUnitResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "MISSING_SOLUTION_ARTIFACT",
				Message:  "resolved_input_paths missing solution_bin",
			},
		}, nil
	}

	// Stage solution once per batch and reuse FileHandle across every case in the batch.
	solHandle, err := p.host.StageFile(ctx, req.GetTaskToken(), solPath)
	if err != nil {
		return nil, err
	}

	var extraHandles map[string]string
	if langProf.CopyExtraToRuntime && len(cfg.ExtraCompileFiles) > 0 {
		extraHandles = make(map[string]string, len(cfg.ExtraCompileFiles))
		for _, rawExtra := range cfg.ExtraCompileFiles {
			clean, err := validateSafeRelPath(rawExtra)
			if err != nil {
				return problemConfigInvalidExecResp(fmt.Sprintf("invalid extra_compile_files entry %q: %v", rawExtra, err)), nil
			}
			fh, err := p.host.StageFile(ctx, req.GetTaskToken(), filepath.Join(req.GetDatasetDir(), filepath.FromSlash(clean)))
			if err != nil {
				return nil, err
			}
			extraHandles[clean] = fh
		}
	}

	var checkerHandle string
	if cfg.JudgeMode == JudgeModeStandard && cfg.EffectiveCheckerKind() == pluginsdk.CheckerCustomTestlib {
		var chkPath string
		if cfg.NeedsCompileChecker() {
			chkPath = req.GetResolvedInputPaths()["checker_bin"]
		} else if cfg.Checker != nil && strings.TrimSpace(cfg.Checker.BinaryPath) != "" {
			clean, err := validateSafeRelPath(cfg.Checker.BinaryPath)
			if err != nil {
				return problemConfigInvalidExecResp(fmt.Sprintf("invalid checker.binary_path: %v", err)), nil
			}
			chkPath = filepath.Join(req.GetDatasetDir(), filepath.FromSlash(clean))
		}
		if chkPath == "" {
			return problemConfigInvalidExecResp("custom_testlib checker binary path is unavailable"), nil
		}
		checkerHandle, err = p.host.StageFile(ctx, req.GetTaskToken(), chkPath)
		if err != nil {
			return nil, err
		}
	}

	var interactorHandle string
	if cfg.JudgeMode == JudgeModeInteractive {
		var intPath string
		if cfg.NeedsCompileInteractor() {
			intPath = req.GetResolvedInputPaths()["interactor_bin"]
		} else if cfg.Interactor != nil && strings.TrimSpace(cfg.Interactor.BinaryPath) != "" {
			clean, err := validateSafeRelPath(cfg.Interactor.BinaryPath)
			if err != nil {
				return problemConfigInvalidExecResp(fmt.Sprintf("invalid interactor.binary_path: %v", err)), nil
			}
			intPath = filepath.Join(req.GetDatasetDir(), filepath.FromSlash(clean))
		}
		if intPath == "" {
			return problemConfigInvalidExecResp("interactive interactor binary path is unavailable"), nil
		}
		interactorHandle, err = p.host.StageFile(ctx, req.GetTaskToken(), intPath)
		if err != nil {
			return nil, err
		}
	}

	batch := payload.Batch
	totalCases := int32(len(batch.Cases))
	caseRuns := make([]pluginsdk.CaseRunReport, 0, len(batch.Cases))
	var exportedArtifacts []*simulsysv1.ArtifactRef
	var reportArtifacts []pluginsdk.ArtifactRefReport

	rc := caseRunContext{
		taskToken:    req.GetTaskToken(),
		cfg:          cfg,
		langProf:     langProf,
		solHandle:    solHandle,
		extraHandles: extraHandles,
	}
	allPassed := true
	shortCircuited := false

	for idx, tc := range batch.Cases {
		effVis := effectiveCaseVisibility(tc.Visibility, payload.SubtaskVisibility)
		if shortCircuited {
			caseRuns = append(caseRuns, pluginsdk.CaseRunReport{
				CaseID:     tc.CaseID,
				Verdict:    pluginsdk.VerdictSkipped,
				Visibility: effVis,
				Note:       "skipped due to fail_fast",
			})
			_ = p.host.ReportProgress(ctx, req.GetTaskToken(), int32(idx+1), totalCases, []byte(fmt.Sprintf("case %s: Skipped", tc.CaseID)))
			continue
		}

		n, err := strconv.Atoi(tc.CaseID)
		if err != nil || n < 1 || strconv.Itoa(n) != tc.CaseID {
			return problemConfigInvalidExecResp(fmt.Sprintf("invalid case id %q", tc.CaseID)), nil
		}
		input, output := oicases.Paths(n)
		if tc.InputPath != input || tc.OutputPath != output {
			return problemConfigInvalidExecResp(fmt.Sprintf("case %s requires %q and %q", tc.CaseID, input, output)), nil
		}
		inAbsPath := filepath.Join(req.GetDatasetDir(), filepath.FromSlash(input))
		ansAbsPath := filepath.Join(req.GetDatasetDir(), filepath.FromSlash(output))

		caseDir := filepath.Join(req.GetTaskWorkDir(), fmt.Sprintf("case_%03d", idx))
		if err := os.MkdirAll(caseDir, 0o700); err != nil {
			return nil, fmt.Errorf("create case dir: %w", err)
		}

		ci := caseInput{tc: tc, effVis: effVis, inAbsPath: inAbsPath, ansAbsPath: ansAbsPath, caseDir: caseDir}

		var (
			verdict string
			note    string
			metrics map[string]any
		)

		if cfg.JudgeMode == JudgeModeInteractive {
			cr, artProto, artRep, errResp, err := p.runInteractiveCase(ctx, rc, interactorHandle, ci)
			if err != nil {
				return nil, err
			}
			if errResp != nil {
				return errResp, nil
			}
			verdict = cr.Verdict
			note = cr.Note
			metrics = cr.Metrics
			if artProto != nil {
				exportedArtifacts = append(exportedArtifacts, artProto)
				reportArtifacts = append(reportArtifacts, artRep)
			}
		} else {
			cr, errResp, err := p.runStandardCase(ctx, rc, checkerHandle, ci)
			if err != nil {
				return nil, err
			}
			if errResp != nil {
				return errResp, nil
			}
			verdict = cr.Verdict
			note = cr.Note
			metrics = cr.Metrics
		}

		caseRuns = append(caseRuns, pluginsdk.CaseRunReport{
			CaseID:     tc.CaseID,
			Verdict:    verdict,
			Visibility: effVis,
			Note:       note,
			Metrics:    metrics,
		})

		_ = p.host.ReportProgress(ctx, req.GetTaskToken(), int32(idx+1), totalCases, []byte(fmt.Sprintf("case %s: %s", tc.CaseID, verdict)))

		if verdict != pluginsdk.VerdictAccepted {
			allPassed = false
			// Any non-full-score case (including Partial) fails the unit, so under
			// fail_fast the remaining cases are short-circuited consistently with
			// the group-level cancel of sibling batches.
			if batch.FailFast {
				shortCircuited = true
			}
		}
	}

	outcome := simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED
	if !allPassed {
		outcome = simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED
	}

	resJSON, err := json.Marshal(unitResultPayload{
		StageKind: "case_batch",
		SubtaskID: payload.SubtaskID,
		CaseRuns:  caseRuns,
		Artifacts: reportArtifacts,
	})
	if err != nil {
		return nil, err
	}

	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome:       outcome,
		UnitResultJson:    resJSON,
		ExportedArtifacts: exportedArtifacts,
	}, nil
}

// caseRunContext holds the per-unit state shared by every case in a batch.
type caseRunContext struct {
	taskToken    string
	cfg          ProblemConfig
	langProf     LanguageProfile
	solHandle    string
	extraHandles map[string]string
}

// caseInput holds the per-case inputs and host paths.
type caseInput struct {
	tc         pluginsdk.CaseItem
	effVis     string
	inAbsPath  string
	ansAbsPath string
	caseDir    string
}

func (p *Plugin) runStandardCase(
	ctx context.Context,
	rc caseRunContext,
	checkerHandle string,
	ci caseInput,
) (pluginsdk.CaseRunReport, *simulsysv1.ExecuteUnitResponse, error) {
	taskToken, cfg, langProf, solHandle, extraHandles := rc.taskToken, rc.cfg, rc.langProf, rc.solHandle, rc.extraHandles
	tc, effVis, inAbsPath, ansAbsPath, caseDir := ci.tc, ci.effVis, ci.inAbsPath, ci.ansAbsPath, ci.caseDir
	copyIn := map[string]*simulsysv1.CopyInSource{
		langProf.ArtifactName: {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: solHandle}},
	}
	for name, fh := range extraHandles {
		copyIn[name] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: fh}}
	}

	userOutPath := filepath.Join(caseDir, "user.out")
	userErrPath := filepath.Join(caseDir, "user.err")
	outLimitBytes := cfg.EffectiveOutputLimitBytes()

	userSpec := &simulsysv1.ProcessSpec{
		Name:           "user",
		SandboxProfile: "precision_sandbox",
		Argv:           langProf.BuildRunArgv(cfg.MemoryLimitMB),
		Env:            langProf.Env,
		StderrPath:     userErrPath,
		CpuLimitMs:     cfg.TimeLimitMs,
		ClockLimitMs:   max(cfg.TimeLimitMs*2+1000, cfg.TimeLimitMs+2000),
		MemoryLimitMb:  cfg.MemoryLimitMB,
		PidsLimit:      64,
		MaxOutputBytes: outLimitBytes,
		CopyIn:         copyIn,
	}

	if cfg.EffectiveIOMode() == IOModeFile {
		copyIn[cfg.InputFilename] = &simulsysv1.CopyInSource{
			Source: &simulsysv1.CopyInSource_HostPath{HostPath: inAbsPath},
		}
		userSpec.CopyOut = map[string]string{
			cfg.OutputFilename: userOutPath,
		}
		userSpec.CopyOutMaxBytes = outLimitBytes
	} else {
		userSpec.StdinPath = inAbsPath
		userSpec.StdoutPath = userOutPath
	}

	chkCfg := pluginsdk.CheckerConfig{
		Kind:       cfg.EffectiveCheckerKind(),
		FileHandle: checkerHandle,
	}
	if cfg.Checker != nil {
		chkCfg.AbsTol = cfg.Checker.AbsTol
		chkCfg.RelTol = cfg.Checker.RelTol
		chkCfg.CPULimitMs = cfg.Checker.TimeLimitMs
		chkCfg.MemoryLimitMB = cfg.Checker.MemoryLimitMB
	}

	outcome, err := pluginsdk.RunWithChecker(ctx, p.host, taskToken, pluginsdk.RunWithCheckerRequest{
		UserProcess:       userSpec,
		InputPath:         inAbsPath,
		ExpectedPath:      ansAbsPath,
		ActualOutputPath:  userOutPath,
		CheckerStderrPath: filepath.Join(caseDir, "checker.err"),
		Checker:           chkCfg,
	})
	if err != nil {
		return pluginsdk.CaseRunReport{}, nil, err
	}
	if outcome.ProblemConfigInvalid {
		return pluginsdk.CaseRunReport{}, problemConfigInvalidExecResp(fmt.Sprintf("case %s checker error: %s", tc.CaseID, outcome.Note)), nil
	}

	metrics := map[string]any{
		"score": outcome.Score,
	}
	if ur := outcome.UserResult; ur != nil {
		metrics["cpu_time_ms"] = ur.GetCpuTimeMs()
		metrics["clock_time_ms"] = ur.GetClockTimeMs()
		metrics["memory_peak_kb"] = ur.GetMemoryPeakKb()
		metrics["exit_code"] = ur.GetExitCode()
		metrics["signal"] = ur.GetSignal()
	}

	return pluginsdk.CaseRunReport{
		CaseID:     tc.CaseID,
		Verdict:    outcome.Verdict,
		Visibility: effVis,
		Note:       outcome.Note,
		Metrics:    metrics,
	}, nil, nil
}

func (p *Plugin) runInteractiveCase(
	ctx context.Context,
	rc caseRunContext,
	interactorHandle string,
	ci caseInput,
) (pluginsdk.CaseRunReport, *simulsysv1.ArtifactRef, pluginsdk.ArtifactRefReport, *simulsysv1.ExecuteUnitResponse, error) {
	taskToken, cfg, langProf, solHandle, extraHandles := rc.taskToken, rc.cfg, rc.langProf, rc.solHandle, rc.extraHandles
	tc, effVis, inAbsPath, ansAbsPath, caseDir := ci.tc, ci.effVis, ci.inAbsPath, ci.ansAbsPath, ci.caseDir
	userCopyIn := map[string]*simulsysv1.CopyInSource{
		langProf.ArtifactName: {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: solHandle}},
	}
	for name, fh := range extraHandles {
		userCopyIn[name] = &simulsysv1.CopyInSource{Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: fh}}
	}

	outLimitBytes := cfg.EffectiveOutputLimitBytes()
	userErrPath := filepath.Join(caseDir, "user.err")
	interErrPath := filepath.Join(caseDir, "interactor.err")
	toutHostPath := filepath.Join(caseDir, "tout.txt")

	clockLimitMs := max(cfg.TimeLimitMs*2+2000, int64(5_000))
	var graceMs int64 = 2_000
	interCPU := max(cfg.TimeLimitMs*2, int64(5_000))
	var interMem int64 = 512
	if cfg.Interactor != nil {
		if cfg.Interactor.ClockLimitMs > 0 {
			clockLimitMs = cfg.Interactor.ClockLimitMs
		}
		if cfg.Interactor.GracePeriodMs > 0 {
			graceMs = cfg.Interactor.GracePeriodMs
		}
		if cfg.Interactor.TimeLimitMs > 0 {
			interCPU = cfg.Interactor.TimeLimitMs
		}
		if cfg.Interactor.MemoryLimitMB > 0 {
			interMem = cfg.Interactor.MemoryLimitMB
		}
	}

	userSpec := &simulsysv1.ProcessSpec{
		Name:           "user",
		SandboxProfile: "precision_sandbox",
		Argv:           langProf.BuildRunArgv(cfg.MemoryLimitMB),
		Env:            langProf.Env,
		StderrPath:     userErrPath,
		CpuLimitMs:     cfg.TimeLimitMs,
		ClockLimitMs:   clockLimitMs,
		MemoryLimitMb:  cfg.MemoryLimitMB,
		PidsLimit:      64,
		MaxOutputBytes: outLimitBytes,
		CopyIn:         userCopyIn,
	}

	interCopyIn := map[string]*simulsysv1.CopyInSource{
		"interactor": {Source: &simulsysv1.CopyInSource_FileHandle{FileHandle: interactorHandle}},
		"input.in":   {Source: &simulsysv1.CopyInSource_HostPath{HostPath: inAbsPath}},
		"answer.out": {Source: &simulsysv1.CopyInSource_HostPath{HostPath: ansAbsPath}},
	}

	interSpec := &simulsysv1.ProcessSpec{
		Name:           "interactor",
		SandboxProfile: "precision_sandbox",
		Argv:           []string{"./interactor", "input.in", "tout.txt", "answer.out"},
		Env: map[string]string{
			"ONLINE_JUDGE": "1",
			"PATH":         defaultSandboxPATH,
		},
		StderrPath:      interErrPath,
		CpuLimitMs:      interCPU,
		ClockLimitMs:    clockLimitMs,
		MemoryLimitMb:   interMem,
		PidsLimit:       32,
		MaxOutputBytes:  64 * 1024,
		CopyIn:          interCopyIn,
		CopyOut:         map[string]string{"tout.txt": toutHostPath},
		CopyOutMaxBytes: 64 * 1024,
	}

	outcome, err := pluginsdk.RunInteractive(ctx, p.host, taskToken, pluginsdk.RunInteractiveRequest{
		UserProcess:       userSpec,
		InteractorProcess: interSpec,
		ClockLimitMs:      clockLimitMs,
		GracePeriodMs:     graceMs,
	})
	if err != nil {
		return pluginsdk.CaseRunReport{}, nil, pluginsdk.ArtifactRefReport{}, nil, err
	}
	if outcome.ProblemConfigInvalid {
		return pluginsdk.CaseRunReport{}, nil, pluginsdk.ArtifactRefReport{}, problemConfigInvalidExecResp(fmt.Sprintf("case %s interactor error: %s", tc.CaseID, outcome.Note)), nil
	}
	if outcome.InteractorCrashed {
		// Interactor crash not caused by user early exit is a platform/problem-author
		// fault: end the Evaluation as Failed (SystemError) with no Aggregate.
		return pluginsdk.CaseRunReport{}, nil, pluginsdk.ArtifactRefReport{}, interactorCrashedExecResp(fmt.Sprintf("case %s: %s", tc.CaseID, outcome.Note)), nil
	}

	metrics := map[string]any{
		"score": outcome.Score,
	}
	if ur := outcome.UserResult; ur != nil {
		metrics["cpu_time_ms"] = ur.GetCpuTimeMs()
		metrics["clock_time_ms"] = ur.GetClockTimeMs()
		metrics["memory_peak_kb"] = ur.GetMemoryPeakKb()
		metrics["exit_code"] = ur.GetExitCode()
		metrics["signal"] = ur.GetSignal()
		metrics["exit_order"] = ur.GetExitOrder()
	}
	if ir := outcome.InteractorResult; ir != nil {
		metrics["interactor_exit_order"] = ir.GetExitOrder()
		metrics["interactor_exit_code"] = ir.GetExitCode()
		metrics["interactor_signal"] = ir.GetSignal()
	}

	var artProto *simulsysv1.ArtifactRef
	var artRep pluginsdk.ArtifactRefReport
	if cfg.Interactor != nil && cfg.Interactor.ExportLog {
		maxBytes := cfg.Interactor.MaxLogBytes
		if maxBytes <= 0 {
			maxBytes = DefaultInteractiveLogBytes
		}
		toutBytes, _ := os.ReadFile(toutHostPath)
		logContent := buildBoundedInteractiveLog(tc.CaseID, outcome, toutBytes, maxBytes)
		logHostPath := filepath.Join(caseDir, "interactive_log.txt")
		if err := os.WriteFile(logHostPath, logContent, 0o600); err != nil {
			return pluginsdk.CaseRunReport{}, nil, pluginsdk.ArtifactRefReport{}, nil, fmt.Errorf("write interactive log: %w", err)
		}
		logVis := strings.TrimSpace(cfg.Interactor.LogVisibility)
		if logVis == "" {
			logVis = effVis
		}
		artName := fmt.Sprintf("interactive-%s.log", sanitizeArtifactName(tc.CaseID))
		exportedRef, err := p.host.ExportArtifact(ctx, taskToken, &simulsysv1.ExportArtifactRequest{
			Name:       artName,
			SourcePath: logHostPath,
			Kind:       simulsysv1.ArtifactKind_ARTIFACT_KIND_BLOB,
			Purpose:    simulsysv1.ArtifactPurpose_ARTIFACT_PURPOSE_REPORT_ATTACHMENT,
			Visibility: stringToProtoVisibility(logVis),
			MediaType:  "text/plain",
			Label:      "Interactive Log (" + tc.CaseID + ")",
		})
		if err != nil {
			return pluginsdk.CaseRunReport{}, nil, pluginsdk.ArtifactRefReport{}, nil, err
		}
		artProto = exportedRef
		artRep = pluginsdk.ArtifactRefReport{
			ArtifactID: exportedRef.GetArtifactId(),
			Name:       exportedRef.GetName(),
			SHA256:     exportedRef.GetSha256(),
			SizeBytes:  exportedRef.GetSizeBytes(),
			Kind:       "blob",
			Purpose:    "report_attachment",
			Visibility: pluginsdk.NormalizeVisibility(logVis),
			MediaType:  "text/plain",
			Label:      exportedRef.GetLabel(),
		}
	}

	return pluginsdk.CaseRunReport{
		CaseID:     tc.CaseID,
		Verdict:    outcome.Verdict,
		Visibility: effVis,
		Note:       outcome.Note,
		Metrics:    metrics,
	}, artProto, artRep, nil, nil
}

// Aggregate merges all settled/skipped Stage results into the canonical Grade Report,
// Score Items, normalized score, and top-level Verdict (zero large file downloads during aggregation).
func (p *Plugin) Aggregate(_ context.Context, req *simulsysv1.AggregateRequest) (*simulsysv1.AggregateResponse, error) {
	var cfg ProblemConfig
	if err := json.Unmarshal(req.GetProblemConfigJson(), &cfg); err != nil {
		return &simulsysv1.AggregateResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
				Category: "PROBLEM_CONFIG_INVALID",
				Message:  fmt.Sprintf("invalid problem_config_json: %v", err),
			},
		}, nil
	}

	var stageResults pluginsdk.StageResultsPayload
	if err := json.Unmarshal(req.GetStageResultsJson(), &stageResults); err != nil {
		return &simulsysv1.AggregateResponse{
			Error: &simulsysv1.StructuredError{
				Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_INVALID_REQUEST,
				Category: "INVALID_STAGE_RESULTS",
				Message:  fmt.Sprintf("invalid stage_results_json: %v", err),
			},
		}, nil
	}

	stageByID := make(map[string]pluginsdk.StageResultSummary, len(stageResults.Stages))
	for _, st := range stageResults.Stages {
		stageByID[st.StageID] = st
	}

	subtasks := cfg.NormalizedSubtasks()
	var rawMaxScore float64
	for _, st := range subtasks {
		rawMaxScore += st.Points
	}

	// Check build stage first.
	var buildStageRep pluginsdk.StageReport
	buildFailed := false
	compileMsg := ""
	if buildSummary, ok := stageByID["build"]; ok {
		buildStageRep = pluginsdk.StageReport{
			StageID:      "build",
			Kind:         "compile",
			Verdict:      pluginsdk.VerdictAccepted,
			MaxAttemptNo: buildSummary.MaxAttemptNo,
		}
		for _, u := range buildSummary.Units {
			var ur unitResultPayload
			if len(u.UnitResult) > 0 {
				_ = json.Unmarshal(u.UnitResult, &ur)
			}
			buildStageRep.CaseRuns = append(buildStageRep.CaseRuns, ur.CaseRuns...)
			if u.Outcome == "FAILED" || ur.Verdict == pluginsdk.VerdictCompileError {
				buildFailed = true
				buildStageRep.Verdict = pluginsdk.VerdictCompileError
				compileMsg = ur.CompileMessage
			}
		}
	}

	if buildFailed {
		verdict := pluginsdk.VerdictCompileError
		norm := 0.0
		raw := 0.0
		stages := []pluginsdk.StageReport{buildStageRep}
		scoreItems := make([]pluginsdk.ScoreItemReport, 0, len(subtasks))
		for _, st := range subtasks {
			skippedCases := make([]pluginsdk.CaseRunReport, 0, len(st.Cases))
			for _, tc := range st.Cases {
				skippedCases = append(skippedCases, pluginsdk.CaseRunReport{
					CaseID:     tc.ID,
					Verdict:    pluginsdk.VerdictSkipped,
					Visibility: effectiveCaseVisibility(tc.Visibility, st.Visibility),
					Note:       "skipped due to compile error",
				})
			}
			stages = append(stages, pluginsdk.StageReport{
				StageID:  subtaskStageID(st.ID),
				Kind:     "run",
				Verdict:  pluginsdk.VerdictSkipped,
				CaseRuns: skippedCases,
			})
			zero := 0.0
			v := pluginsdk.VerdictCompileError
			scoreItems = append(scoreItems, pluginsdk.ScoreItemReport{
				ID:         st.ID,
				Label:      st.Label,
				Score:      &zero,
				MaxScore:   st.Points,
				Verdict:    &v,
				Visibility: pluginsdk.NormalizeVisibility(st.Visibility),
			})
		}
		rep := pluginsdk.GradeReport{
			Verdict:         &verdict,
			NormalizedScore: &norm,
			RawScore:        &raw,
			RawMaxScore:     &rawMaxScore,
			Summary:         compileMsg,
			Stages:          stages,
			ScoreItems:      scoreItems,
		}
		repBytes, err := json.Marshal(rep)
		if err != nil {
			return nil, err
		}
		return &simulsysv1.AggregateResponse{
			CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
			GradeReportJson: repBytes,
		}, nil
	}

	// Build succeeded -> aggregate all subtask stages in config order.
	stages := make([]pluginsdk.StageReport, 0, 1+len(subtasks))
	if buildStageRep.StageID != "" {
		stages = append(stages, buildStageRep)
	}
	scoreItems := make([]pluginsdk.ScoreItemReport, 0, len(subtasks))
	var artifacts []pluginsdk.ArtifactRefReport
	seenArt := make(map[string]struct{})

	var (
		totalRawScore    float64
		totalCases       int
		passedCases      int
		maxCPUMs         int64
		maxClockMs       int64
		maxMemKB         int64
		hasSystemError   bool
		allCasesAccepted = true
		firstFailVerdict string
	)

	for _, st := range subtasks {
		stageID := subtaskStageID(st.ID)
		summary, hasSummary := stageByID[stageID]

		byCaseID := make(map[string]pluginsdk.CaseRunReport, len(st.Cases))
		if hasSummary {
			for _, u := range summary.Units {
				if len(u.UnitResult) == 0 {
					continue
				}
				var ur unitResultPayload
				if err := json.Unmarshal(u.UnitResult, &ur); err != nil {
					continue
				}
				for _, cr := range ur.CaseRuns {
					byCaseID[cr.CaseID] = cr
				}
				for _, art := range ur.Artifacts {
					key := art.SHA256 + "\x00" + art.Name
					if _, dup := seenArt[key]; !dup {
						seenArt[key] = struct{}{}
						artifacts = append(artifacts, art)
					}
				}
			}
		}

		orderedRuns := make([]pluginsdk.CaseRunReport, 0, len(st.Cases))
		caseScores := make([]float64, 0, len(st.Cases))
		subtaskAllSkipped := true
		subtaskAllAccepted := true
		subtaskFirstFail := ""

		for _, tc := range st.Cases {
			totalCases++
			cr, found := byCaseID[tc.ID]
			if !found {
				cr = pluginsdk.CaseRunReport{
					CaseID:     tc.ID,
					Verdict:    pluginsdk.VerdictSkipped,
					Visibility: effectiveCaseVisibility(tc.Visibility, st.Visibility),
					Note:       "skipped",
				}
			} else if cr.Visibility == "" {
				cr.Visibility = effectiveCaseVisibility(tc.Visibility, st.Visibility)
			}

			cScore := extractCaseScore(cr)
			caseScores = append(caseScores, cScore)
			orderedRuns = append(orderedRuns, cr)

			if cr.Verdict != pluginsdk.VerdictSkipped {
				subtaskAllSkipped = false
			}
			if cr.Verdict == pluginsdk.VerdictAccepted {
				passedCases++
			} else {
				subtaskAllAccepted = false
				allCasesAccepted = false
				if cr.Verdict == pluginsdk.VerdictSystemError {
					hasSystemError = true
				}
				if cr.Verdict != pluginsdk.VerdictSkipped {
					if subtaskFirstFail == "" {
						subtaskFirstFail = cr.Verdict
					}
					if firstFailVerdict == "" {
						firstFailVerdict = cr.Verdict
					}
				}
			}

			if v := extractInt64Metric(cr.Metrics, "cpu_time_ms"); v > maxCPUMs {
				maxCPUMs = v
			}
			if v := extractInt64Metric(cr.Metrics, "clock_time_ms"); v > maxClockMs {
				maxClockMs = v
			}
			if v := extractInt64Metric(cr.Metrics, "memory_peak_kb"); v > maxMemKB {
				maxMemKB = v
			}
		}

		var subtaskRaw float64
		if len(st.Cases) > 0 {
			switch st.ScoringMode {
			case ScoringModeSum:
				if st.IsFlat {
					for i, tc := range st.Cases {
						pts := tc.Points
						if pts <= 0 {
							pts = 1
						}
						subtaskRaw += pts * caseScores[i]
					}
				} else {
					var sumNorm float64
					for _, s := range caseScores {
						sumNorm += s
					}
					subtaskRaw = st.Points * (sumNorm / float64(len(st.Cases)))
				}
			default: // ScoringModeMin (bundled)
				minNorm := 1.0
				for _, s := range caseScores {
					if s < minNorm {
						minNorm = s
					}
				}
				subtaskRaw = st.Points * minNorm
			}
		}
		totalRawScore += subtaskRaw

		var subtaskVerdict string
		switch {
		case subtaskAllSkipped:
			subtaskVerdict = pluginsdk.VerdictSkipped
		case subtaskAllAccepted:
			subtaskVerdict = pluginsdk.VerdictAccepted
		case subtaskRaw > 0:
			subtaskVerdict = pluginsdk.VerdictPartial
		case subtaskFirstFail != "":
			subtaskVerdict = subtaskFirstFail
		default:
			subtaskVerdict = pluginsdk.VerdictWrongAnswer
		}

		var maxAttempt int32
		if hasSummary {
			maxAttempt = summary.MaxAttemptNo
		}
		stages = append(stages, pluginsdk.StageReport{
			StageID:      stageID,
			Kind:         "run",
			Verdict:      subtaskVerdict,
			MaxAttemptNo: maxAttempt,
			CaseRuns:     orderedRuns,
		})

		subScore := subtaskRaw
		subV := subtaskVerdict
		scoreItems = append(scoreItems, pluginsdk.ScoreItemReport{
			ID:         st.ID,
			Label:      st.Label,
			Score:      &subScore,
			MaxScore:   st.Points,
			Verdict:    &subV,
			Visibility: pluginsdk.NormalizeVisibility(st.Visibility),
		})
	}

	var normScore float64
	if rawMaxScore > 0 {
		normScore = totalRawScore / rawMaxScore
		if normScore < 0 {
			normScore = 0
		}
		if normScore > 1 {
			normScore = 1
		}
	}

	var topVerdict string
	switch {
	case hasSystemError:
		topVerdict = pluginsdk.VerdictSystemError
	case allCasesAccepted && totalCases > 0 && math.Abs(totalRawScore-rawMaxScore) <= 1e-6:
		topVerdict = pluginsdk.VerdictAccepted
	case totalRawScore > 0:
		topVerdict = pluginsdk.VerdictPartial
	case firstFailVerdict != "":
		topVerdict = firstFailVerdict
	default:
		topVerdict = pluginsdk.VerdictWrongAnswer
	}

	summaryText := fmt.Sprintf("%s: %.2f / %.2f (%d/%d cases passed)", topVerdict, totalRawScore, rawMaxScore, passedCases, totalCases)
	rep := pluginsdk.GradeReport{
		Verdict:         &topVerdict,
		NormalizedScore: &normScore,
		RawScore:        &totalRawScore,
		RawMaxScore:     &rawMaxScore,
		Summary:         summaryText,
		Stages:          stages,
		ScoreItems:      scoreItems,
		Metrics: map[string]any{
			"max_cpu_time_ms":    maxCPUMs,
			"max_clock_time_ms":  maxClockMs,
			"max_memory_peak_kb": maxMemKB,
			"passed_cases":       passedCases,
			"total_cases":        totalCases,
		},
		Artifacts: artifacts,
	}

	repBytes, err := json.Marshal(rep)
	if err != nil {
		return nil, err
	}
	return &simulsysv1.AggregateResponse{
		CompletionMode:  simulsysv1.CompletionMode_COMPLETION_MODE_COMPLETED,
		GradeReportJson: repBytes,
	}, nil
}

// --- Helpers ---

func subtaskStageID(id string) string {
	return "subtask_" + strings.TrimSpace(id)
}

func effectiveCaseVisibility(caseVis, subtaskVis string) string {
	if strings.TrimSpace(caseVis) != "" {
		return strings.TrimSpace(caseVis)
	}
	if strings.TrimSpace(subtaskVis) != "" {
		return strings.TrimSpace(subtaskVis)
	}
	return pluginsdk.VisibilityPublic
}

func problemConfigInvalidExecResp(msg string) *simulsysv1.ExecuteUnitResponse {
	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		Error: &simulsysv1.StructuredError{
			Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
			Category: "PROBLEM_CONFIG_INVALID",
			Message:  msg,
		},
	}
}

// interactorCrashedExecResp reports a non-config, non-transient system error so the
// scheduler fails the Evaluation as SystemError without retry or Aggregate.
func interactorCrashedExecResp(msg string) *simulsysv1.ExecuteUnitResponse {
	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome: simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		Error: &simulsysv1.StructuredError{
			Code:     simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_UNSPECIFIED,
			Category: "INTERACTOR_CRASHED",
			Message:  msg,
		},
	}
}

func compileErrorExecResp(diag string) *simulsysv1.ExecuteUnitResponse {
	raw, _ := json.Marshal(unitResultPayload{
		StageKind:      "build",
		Verdict:        pluginsdk.VerdictCompileError,
		CompileMessage: diag,
		CaseRuns: []pluginsdk.CaseRunReport{
			{
				CaseID:     "compile",
				Verdict:    pluginsdk.VerdictCompileError,
				Visibility: pluginsdk.VisibilityPublic,
				Note:       diag,
			},
		},
	})
	return &simulsysv1.ExecuteUnitResponse{
		UnitOutcome:    simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED,
		UnitResultJson: raw,
	}
}

func readAndSanitizeCompileDiag(stderrPath, stdoutPath string, hostDirs []string) string {
	var buf bytes.Buffer
	if stderrPath != "" {
		if b, err := os.ReadFile(stderrPath); err == nil && len(bytes.TrimSpace(b)) > 0 {
			buf.Write(b)
		}
	}
	if buf.Len() == 0 && stdoutPath != "" {
		if b, err := os.ReadFile(stdoutPath); err == nil && len(bytes.TrimSpace(b)) > 0 {
			buf.Write(b)
		}
	}
	if buf.Len() == 0 {
		return ""
	}
	return SanitizeCompilerOutput(buf.Bytes(), hostDirs, MaxCompileStderrBytes)
}

func isRegularFile(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

func extractCaseScore(cr pluginsdk.CaseRunReport) float64 {
	if cr.Verdict == pluginsdk.VerdictAccepted {
		return 1.0
	}
	if cr.Verdict == pluginsdk.VerdictPartial && cr.Metrics != nil {
		if raw, ok := cr.Metrics["score"]; ok {
			switch v := raw.(type) {
			case float64:
				if !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1 {
					return v
				}
			}
		}
	}
	return 0.0
}

func extractInt64Metric(metrics map[string]any, key string) int64 {
	if metrics == nil {
		return 0
	}
	raw, ok := metrics[key]
	if !ok {
		return 0
	}
	switch v := raw.(type) {
	case float64:
		return int64(v)
	case int64:
		return v
	case int:
		return int64(v)
	default:
		return 0
	}
}

func buildBoundedInteractiveLog(caseID string, outcome pluginsdk.InteractiveOutcome, toutBytes []byte, maxBytes int) []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "case_id: %s\nverdict: %s\nscore: %.4f\n", caseID, outcome.Verdict, outcome.Score)
	if ur := outcome.UserResult; ur != nil {
		fmt.Fprintf(&b, "user: status=%v exit_code=%d signal=%d exit_order=%d cpu_ms=%d mem_kb=%d\n",
			ur.GetStatus(), ur.GetExitCode(), ur.GetSignal(), ur.GetExitOrder(), ur.GetCpuTimeMs(), ur.GetMemoryPeakKb())
	}
	if ir := outcome.InteractorResult; ir != nil {
		fmt.Fprintf(&b, "interactor: status=%v exit_code=%d signal=%d exit_order=%d\n",
			ir.GetStatus(), ir.GetExitCode(), ir.GetSignal(), ir.GetExitOrder())
	}
	if len(bytes.TrimSpace(outcome.InteractorStderr)) > 0 {
		b.WriteString("\n--- interactor stderr ---\n")
		b.Write(bytes.TrimSpace(outcome.InteractorStderr))
		b.WriteByte('\n')
	}
	if len(bytes.TrimSpace(toutBytes)) > 0 {
		b.WriteString("\n--- interactor tout ---\n")
		b.Write(bytes.TrimSpace(toutBytes))
		b.WriteByte('\n')
	}
	out := b.String()
	if len(out) > maxBytes {
		const trunc = "\n... [truncated]\n"
		if maxBytes > len(trunc) {
			out = out[:maxBytes-len(trunc)] + trunc
		} else {
			out = out[:maxBytes]
		}
	}
	return []byte(out)
}

func sanitizeArtifactName(s string) string {
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "case"
	}
	return path.Clean(b.String())
}

func stringToProtoVisibility(vis string) simulsysv1.Visibility {
	switch strings.TrimSpace(vis) {
	case pluginsdk.VisibilityPublic:
		return simulsysv1.Visibility_VISIBILITY_PUBLIC
	case pluginsdk.VisibilityAfterClose:
		return simulsysv1.Visibility_VISIBILITY_AFTER_CLOSE
	default:
		return simulsysv1.Visibility_VISIBILITY_HIDDEN
	}
}
