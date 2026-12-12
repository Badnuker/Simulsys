package oi_coding_test

import (
	"context"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/node/pluginhost"
	"simulsys/internal/shared/gradereport"
	"simulsys/internal/shared/jsonschema"
	"simulsys/internal/shared/stageddag"
	"simulsys/plugins/oi_coding"
	"simulsys/sdk/go/pluginsdk"
)

func writeDatasetFiles(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestManifest_DefaultTemplateLanguages(t *testing.T) {
	var manifest struct {
		DefaultTemplate struct {
			AllowedLanguages []string `json:"allowed_languages"`
		} `json:"default_template"`
	}
	if err := json.Unmarshal(oi_coding.ManifestJSON(), &manifest); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(manifest.DefaultTemplate.AllowedLanguages, []string{"cpp", "c", "python3"}) {
		t.Fatalf("unexpected default languages: %v", manifest.DefaultTemplate.AllowedLanguages)
	}
}

func TestManifest_RuntimeSeparation_SchemaCompile_AndStudentVisibleProjection(t *testing.T) {
	// 1. Validate manifest.json & runtime.json adhere strictly to Plugin Package separation via pluginhost.DiscoverPackages.
	pluginsDir := t.TempDir()
	pkgDir := filepath.Join(pluginsDir, oi_coding.PluginID, oi_coding.PluginVersion)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "manifest.json"), oi_coding.ManifestJSON(), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, "runtime.json"), oi_coding.RuntimeJSON(), 0o644); err != nil {
		t.Fatal(err)
	}
	disc, err := pluginhost.DiscoverPackages(pluginsDir, []string{oi_coding.PluginID})
	if err != nil {
		t.Fatalf("DiscoverPackages: %v", err)
	}
	if len(disc.Rejected) != 0 || len(disc.Selected) != 1 {
		t.Fatalf("expected 1 valid package and 0 rejected, got selected=%d rejected=%+v", len(disc.Selected), disc.Rejected)
	}

	// 2. Compile both Draft 2020-12 schemas and verify x-student-visible strips all secret fields.
	var manifest struct {
		ProblemConfigSchema json.RawMessage `json:"problem_config_schema"`
		AnswerPayloadSchema json.RawMessage `json:"answer_payload_schema"`
	}
	if err := json.Unmarshal(oi_coding.ManifestJSON(), &manifest); err != nil {
		t.Fatalf("unmarshal manifest: %v", err)
	}
	probSchema, err := jsonschema.CompileDraft202012(manifest.ProblemConfigSchema)
	if err != nil {
		t.Fatalf("compile problem_config_schema: %v", err)
	}
	ansSchema, err := jsonschema.CompileDraft202012(manifest.AnswerPayloadSchema)
	if err != nil {
		t.Fatalf("compile answer_payload_schema: %v", err)
	}

	fullConfig := []byte(`{
		"judge_mode": "standard",
		"allowed_languages": ["c", "cpp", "python3"],
		"time_limit_ms": 1000,
		"memory_limit_mb": 256,
		"output_limit_kb": 4096,
		"io_mode": "file",
		"input_filename": "aplusb.in",
		"output_filename": "aplusb.out",
		"forbid_pragma_optimize": true,
		"batch_size": 4,
		"extra_compile_files": ["grader.cpp", "grader.h"],
		"checker": {"kind": "custom_testlib", "source_path": "spj/checker.cpp"},
		"interactor": {"source_path": "secret/interactor.cpp", "clock_limit_ms": 5000},
		"subtasks": [
			{
				"id": "st1",
				"label": "Small N",
				"points": 40,
				"scoring_mode": "min",
				"depends_on": [],
				"fail_fast": true,
				"visibility": "public",
				"cases": [
					{"id": "1", "input": "cases/1.in", "output": "cases/1.out", "visibility": "hidden"}
				]
			}
		]
	}`)
	if err := probSchema.ValidateJSON(fullConfig); err != nil {
		t.Fatalf("problem_config failed schema validation: %v", err)
	}
	if err := ansSchema.ValidateJSON([]byte(`{"language":"cpp","source_code":"int main(){}"}`)); err != nil {
		t.Fatalf("answer_payload failed schema validation: %v", err)
	}

	projected, err := jsonschema.ProjectStudentVisible(manifest.ProblemConfigSchema, fullConfig)
	if err != nil {
		t.Fatalf("ProjectStudentVisible: %v", err)
	}
	projStr := string(projected)
	// Secret fields MUST NEVER leak to students.
	for _, secret := range []string{
		"batch_size", "extra_compile_files", "grader.cpp",
		"checker", "spj/checker.cpp", "interactor", "secret/interactor.cpp",
		"cases/1.in", "cases/1.out", `"cases"`,
	} {
		if strings.Contains(projStr, secret) {
			t.Errorf("student projection leaked forbidden field %q in %s", secret, projStr)
		}
	}
	// Public fields MUST survive.
	for _, pub := range []string{
		`"judge_mode":"standard"`, `"time_limit_ms":1000`, `"memory_limit_mb":256`,
		`"io_mode":"file"`, `"input_filename":"aplusb.in"`, `"forbid_pragma_optimize":true`,
		`"id":"st1"`, `"points":40`, `"scoring_mode":"min"`, `"fail_fast":true`,
	} {
		if !strings.Contains(projStr, pub) {
			t.Errorf("student projection missing expected visible field %q in %s", pub, projStr)
		}
	}
}

func TestValidateProblem_TableDriven(t *testing.T) {
	ds := writeDatasetFiles(t, map[string]string{
		"cases/1.in":     "1 2\n",
		"cases/1.out":    "3\n",
		"cases/2.in":     "10 20\n",
		"cases/2.out":    "30\n",
		"checker.cpp":    "// spj",
		"interactor.cpp": "// interactor",
		"grader.h":       "// grader",
	})

	p := oi_coding.New(pluginsdk.NewFakeHostService())

	tests := []struct {
		name      string
		cfg       string
		dsDir     string
		wantValid bool
		wantCode  string
	}{
		{
			name: "valid standard subtasks problem",
			cfg: `{
				"judge_mode": "standard",
				"allowed_languages": ["c", "cpp", "python3"],
				"time_limit_ms": 1000,
				"memory_limit_mb": 256,
				"extra_compile_files": ["grader.h"],
				"checker": {"kind": "custom_testlib", "source_path": "checker.cpp"},
				"subtasks": [
					{"id": "s1", "points": 30, "scoring_mode": "min", "cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]},
					{"id": "s2", "points": 70, "scoring_mode": "sum", "depends_on": ["s1"], "cases": [{"id": "2", "input": "cases/2.in", "output": "cases/2.out"}]}
				]
			}`,
			dsDir:     ds,
			wantValid: true,
		},
		{
			name: "valid interactive problem",
			cfg: `{
				"judge_mode": "interactive",
				"allowed_languages": ["cpp"],
				"time_limit_ms": 1000,
				"memory_limit_mb": 256,
				"interactor": {"source_path": "interactor.cpp", "clock_limit_ms": 5000},
				"cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]
			}`,
			dsDir:     ds,
			wantValid: true,
		},
		{
			name: "missing case input file rejected with PROBLEM_CONFIG_INVALID",
			cfg: `{
				"judge_mode": "standard",
				"allowed_languages": ["cpp"],
				"time_limit_ms": 1000,
				"memory_limit_mb": 256,
				"cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]
			}`,
			dsDir:     t.TempDir(),
			wantValid: false,
			wantCode:  "MISSING_DATASET_FILE",
		},
		{
			name: "missing custom checker file rejected",
			cfg: `{
				"judge_mode": "standard",
				"allowed_languages": ["cpp"],
				"time_limit_ms": 1000,
				"memory_limit_mb": 256,
				"checker": {"kind": "custom_testlib", "source_path": "nope.cpp"},
				"cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]
			}`,
			dsDir:     ds,
			wantValid: false,
			wantCode:  "MISSING_DATASET_FILE",
		},
		{
			name: "cyclic subtask dependency rejected",
			cfg: `{
				"judge_mode": "standard",
				"allowed_languages": ["cpp"],
				"time_limit_ms": 1000,
				"memory_limit_mb": 256,
				"subtasks": [
					{"id": "a", "points": 50, "depends_on": ["b"], "cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]},
					{"id": "b", "points": 50, "depends_on": ["a"], "cases": [{"id": "2", "input": "cases/2.in", "output": "cases/2.out"}]}
				]
			}`,
			dsDir:     ds,
			wantValid: false,
			wantCode:  "SUBTASK_DEPENDENCY_CYCLE",
		},
		{
			name: "unsupported language rejected",
			cfg: `{
				"judge_mode": "standard",
				"allowed_languages": ["rust_unknown"],
				"time_limit_ms": 1000,
				"memory_limit_mb": 256,
				"cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]
			}`,
			dsDir:     ds,
			wantValid: false,
			wantCode:  "UNSUPPORTED_LANGUAGE",
		},
		{
			name: "non-positive subtask points rejected",
			cfg: `{
				"judge_mode": "standard",
				"allowed_languages": ["cpp"],
				"time_limit_ms": 1000,
				"memory_limit_mb": 256,
				"subtasks": [
					{"id": "s1", "points": 0, "cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]}
				]
			}`,
			dsDir:     ds,
			wantValid: false,
			wantCode:  "INVALID_POINTS",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, err := p.ValidateProblem(context.Background(), &simulsysv1.ValidateProblemRequest{
				ProblemConfigJson: []byte(tc.cfg),
				DatasetDir:        tc.dsDir,
			})
			if err != nil {
				t.Fatalf("ValidateProblem error: %v", err)
			}
			if resp.GetValid() != tc.wantValid {
				t.Fatalf("Valid=%v, want %v (diags=%+v err=%+v)", resp.GetValid(), tc.wantValid, resp.GetDiagnostics(), resp.GetError())
			}
			if !tc.wantValid {
				if resp.GetError() == nil || resp.GetError().GetCode() != simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID {
					t.Fatalf("expected PROBLEM_CONFIG_INVALID error, got %+v", resp.GetError())
				}
				found := false
				for _, d := range resp.GetDiagnostics() {
					if d.GetCode() == tc.wantCode {
						found = true
						break
					}
				}
				if !found {
					t.Fatalf("expected diagnostic code %q, got %+v", tc.wantCode, resp.GetDiagnostics())
				}
			}
		})
	}
}

func TestMissingDatasetDirectoryIsRetryable(t *testing.T) {
	p := oi_coding.New(pluginsdk.NewFakeHostService())
	cfg := []byte(`{"judge_mode":"standard","allowed_languages":["cpp"],"time_limit_ms":1000,"memory_limit_mb":256,"cases":[{"id":"1","input":"cases/1.in","output":"cases/1.out","points":100}]}`)
	dir := filepath.Join(t.TempDir(), "unavailable")
	v, err := p.ValidateProblem(t.Context(), &simulsysv1.ValidateProblemRequest{ProblemConfigJson: cfg, DatasetDir: dir})
	if err != nil || v.GetError().GetCode() != simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR {
		t.Fatalf("validate should classify missing materialized directory as infrastructure failure: %v %v", v, err)
	}
	plan, err := p.Plan(t.Context(), &simulsysv1.PlanRequest{ProblemConfigJson: cfg, DatasetDir: dir})
	if err != nil || plan.GetError().GetCode() != simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR {
		t.Fatalf("plan should classify missing materialized directory as infrastructure failure: %v %v", plan, err)
	}
}

func TestCaseFormatRejectedAtValidationAndPlanning(t *testing.T) {
	ds := writeDatasetFiles(t, map[string]string{
		"cases/1.in": "a", "cases/1.out": "A",
		"cases/2.in": "b", "cases/2.out": "B",
		"helper.cpp": "// helper",
	})
	withStrayFile := writeDatasetFiles(t, map[string]string{
		"cases/1.in": "a", "cases/1.out": "A", "old/2.ans": "B",
	})
	const standard = `"judge_mode":"standard",`
	const first = `{"id":"1","input":"cases/1.in","output":"cases/1.out"}`
	const second = `{"id":"2","input":"cases/2.in","output":"cases/2.out"}`
	p := oi_coding.New(pluginsdk.NewFakeHostService())
	for _, tt := range []struct {
		name, config, dir, path string
	}{
		{"custom ID", standard + `"cases":[{"id":"c1","input":"cases/1.in","output":"cases/1.out"}]`, ds, "cases[0].id"},
		{"untrimmed ID", standard + `"cases":[{"id":" 1","input":"cases/1.in","output":"cases/1.out"}]`, ds, "cases[0].id"},
		{"reordered pairs", standard + `"cases":[` + second + `,` + first + `]`, ds, "cases[0].id"},
		{"misaligned input", standard + `"cases":[{"id":"1","input":"cases/2.in","output":"cases/1.out"}]`, ds, "cases[0].input"},
		{"normalized path", standard + `"cases":[{"id":"1","input":"./cases/1.in","output":"cases/1.out"}]`, ds, "cases[0].input"},
		{"misaligned output", standard + `"cases":[{"id":"1","input":"cases/1.in","output":"cases/2.out"}]`, ds, "cases[0].output"},
		{"output omitted for SPJ", standard + `"checker":{"kind":"custom_testlib","source_path":"helper.cpp"},"cases":[{"id":"1","input":"cases/1.in"}]`, ds, "cases[0].output"},
		{"output omitted for interactor", `"judge_mode":"interactive","interactor":{"source_path":"helper.cpp"},"cases":[{"id":"1","input":"cases/1.in"}]`, ds, "cases[0].output"},
		{"subtask restarts numbering", standard + `"subtasks":[{"id":"a","points":1,"cases":[` + first + `]},{"id":"b","points":1,"cases":[` + first + `]}]`, ds, "subtasks[1].cases[0].id"},
		{"case used as a helper", standard + `"extra_compile_files":["cases/1.out"],"cases":[` + first + `]`, ds, "extra_compile_files[0]"},
		{"unreferenced legacy path", standard + `"cases":[` + first + `]`, withStrayFile, "cases"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := []byte(`{"allowed_languages":["cpp"],"time_limit_ms":1000,"memory_limit_mb":256,` + tt.config + `}`)
			resp, err := p.ValidateProblem(t.Context(), &simulsysv1.ValidateProblemRequest{ProblemConfigJson: cfg, DatasetDir: tt.dir})
			if err != nil || resp.GetValid() || len(resp.GetDiagnostics()) == 0 || resp.GetDiagnostics()[0].GetPath() != tt.path {
				t.Fatalf("expected rejection at %s, got %+v, err=%v", tt.path, resp, err)
			}
			plan, err := p.Plan(t.Context(), &simulsysv1.PlanRequest{
				ProblemConfigJson: cfg,
				DatasetDir:        tt.dir,
				AnswerPayloadJson: []byte(`{"language":"cpp","source_code":"int main(){}"}`),
			})
			if err != nil || plan.GetError().GetCode() != simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID {
				t.Fatalf("expected invalid configuration, got %+v, err=%v", plan, err)
			}
		})
	}
}

func TestLanguageRegistry_ICPCDefaultsAndExtensibleConfig(t *testing.T) {
	reg := oi_coding.DefaultLanguageRegistry()

	// Verify c & cpp default flags (no -static, -O2, -DONLINE_JUDGE, -lm, ONLINE_JUDGE=1).
	cProf, ok := reg.Get("c")
	if !ok || cProf.Capability != "lang:c" || cProf.Env["ONLINE_JUDGE"] != "1" {
		t.Fatalf("unexpected c profile: %+v", cProf)
	}
	if !slices.Contains(cProf.CompileArgv, "-std=gnu11") || !slices.Contains(cProf.CompileArgv, "-DONLINE_JUDGE") || slices.Contains(cProf.CompileArgv, "-static") {
		t.Fatalf("unexpected c compile argv: %v", cProf.CompileArgv)
	}

	cppProf, ok := reg.Get("cpp")
	if !ok || cppProf.Capability != "lang:cpp" || cppProf.Env["ONLINE_JUDGE"] != "1" {
		t.Fatalf("unexpected cpp profile: %+v", cppProf)
	}
	if !slices.Contains(cppProf.CompileArgv, "-std=gnu++20") || !slices.Contains(cppProf.CompileArgv, "-O2") || slices.Contains(cppProf.CompileArgv, "-static") {
		t.Fatalf("unexpected cpp compile argv: %v", cppProf.CompileArgv)
	}

	// Verify extensible node-side config can override python3 -> pypy3 and add java without code changes.
	err := reg.MergeJSON([]byte(`{
		"python3": {
			"capability": "lang:python3",
			"source_filename": "main.py",
			"artifact_name": "main.py",
			"compile_argv": ["pypy3", "-m", "py_compile", "main.py"],
			"run_argv": ["pypy3", "main.py"],
			"export_source_direct": true
		},
		"java": {
			"capability": "lang:java",
			"source_filename": "Main.java",
			"artifact_name": "Main.class",
			"compile_argv": ["javac", "Main.java"],
			"run_argv": ["java", "-Xmx{memory_mb}m", "Main"]
		}
	}`))
	if err != nil {
		t.Fatalf("MergeJSON: %v", err)
	}
	pyProf, _ := reg.Get("python3")
	if pyProf.CompileArgv[0] != "pypy3" || pyProf.RunArgv[0] != "pypy3" {
		t.Fatalf("expected python3 overridden to pypy3, got %+v", pyProf)
	}
	javaProf, ok := reg.Get("java")
	if !ok || javaProf.Capability != "lang:java" {
		t.Fatalf("expected java profile registered, got %+v", javaProf)
	}
	if got := javaProf.BuildRunArgv(256); !slices.Equal(got, []string{"java", "-Xmx256m", "Main"}) {
		t.Fatalf("unexpected java run argv: %v", got)
	}
}

func TestPragmaGuardAndCompilerSanitization(t *testing.T) {
	if _, bad := oi_coding.DetectForbiddenPragma("#pragma GCC optimize(\"O3\")\nint main(){}"); !bad {
		t.Fatal("expected #pragma GCC optimize to be detected")
	}
	if _, bad := oi_coding.DetectForbiddenPragma("__attribute__((optimize(\"Ofast\"))) int f(){return 0;}"); !bad {
		t.Fatal("expected __attribute__((optimize(...))) to be detected")
	}
	if _, bad := oi_coding.DetectForbiddenPragma("#pragma once\nint main(){return 0;}"); bad {
		t.Fatal("benign #pragma once must not be flagged")
	}

	// Verify host path stripping + 64KB truncation.
	raw := []byte("/tmp/node-work/tasks/lease-123/main.cpp:4:5: error: undeclared\n" + strings.Repeat("x", 70*1024))
	sanitized := oi_coding.SanitizeCompilerOutput(raw, []string{"/tmp/node-work/tasks/lease-123"}, oi_coding.MaxCompileStderrBytes)
	if strings.Contains(sanitized, "/tmp/node-work") {
		t.Fatalf("expected host absolute path stripped, got prefix %q", sanitized[:80])
	}
	if len(sanitized) > oi_coding.MaxCompileStderrBytes {
		t.Fatalf("expected sanitized len <= %d, got %d", oi_coding.MaxCompileStderrBytes, len(sanitized))
	}
	if !strings.HasSuffix(sanitized, "... [truncated]") {
		t.Fatalf("expected truncation marker")
	}
}

func TestExecuteUnit_Build_PragmaReject_ExtraFiles_TestlibAutoInject_AndFileHandleReuse(t *testing.T) {
	ds := writeDatasetFiles(t, map[string]string{
		"cases/1.in":  "1 2\n",
		"cases/1.out": "3\n",
		"cases/2.in":  "4 5\n",
		"cases/2.out": "9\n",
		"grader.cpp":  "int helper(){return 1;}",
		"grader.h":    "int helper();",
		"checker.cpp": "#include \"testlib.h\"\nint main(){}",
	})

	cfgJSON := []byte(`{
		"judge_mode": "standard",
		"allowed_languages": ["cpp", "python3"],
		"time_limit_ms": 1000,
		"memory_limit_mb": 256,
		"io_mode": "file",
		"input_filename": "sum.in",
		"output_filename": "sum.out",
		"forbid_pragma_optimize": true,
		"batch_size": 4,
		"extra_compile_files": ["grader.cpp", "grader.h"],
		"checker": {"kind": "custom_testlib", "source_path": "checker.cpp"},
		"subtasks": [
			{
				"id": "st1",
				"points": 100,
				"scoring_mode": "min",
				"fail_fast": true,
				"cases": [
					{"id": "1", "input": "cases/1.in", "output": "cases/1.out"},
					{"id": "2", "input": "cases/2.in", "output": "cases/2.out"}
				]
			}
		]
	}`)

	fake := pluginsdk.NewFakeHostService()
	p := oi_coding.New(fake)

	// 1. Pragma optimize MUST fail build as CompileError without calling RunProcess.
	pragmaAnswer := []byte(`{"schema_version":"v1","content":{"language":"cpp","source_code":"#pragma GCC optimize(\"O3\")\nint main(){}"}}`)
	buildWork := t.TempDir()
	resp, err := p.ExecuteUnit(context.Background(), &simulsysv1.ExecuteUnitRequest{
		StageId:           "build",
		UnitId:            "compile",
		ProblemConfigJson: cfgJSON,
		UnitPayloadJson:   []byte(`{"kind":"build","language":"cpp","compile_checker":true}`),
		DatasetDir:        ds,
		AnswerPayloadJson: pragmaAnswer,
		TaskToken:         "tok-pragma",
		TaskWorkDir:       buildWork,
	})
	if err != nil {
		t.Fatalf("ExecuteUnit(pragma): %v", err)
	}
	if resp.GetUnitOutcome() != simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED {
		t.Fatalf("expected FAILED outcome on forbidden pragma, got %v", resp.GetUnitOutcome())
	}
	if len(fake.ProcessCalls()) != 0 {
		t.Fatalf("expected 0 RunProcess calls when pragma rejected, got %d", len(fake.ProcessCalls()))
	}

	// 2. Normal build compiles solution with extra_compile_files AND checker with auto-injected testlib.h!
	planResp, err := p.Plan(context.Background(), &simulsysv1.PlanRequest{
		ProblemConfigJson: cfgJSON,
		DatasetDir:        ds,
		AnswerPayloadJson: []byte(`{"schema_version":"v1","content":{"language":"cpp","source_code":"int main(){return 0;}"}}`),
	})
	if err != nil || planResp.GetError() != nil {
		t.Fatalf("Plan failed: err=%v plugErr=%+v", err, planResp.GetError())
	}
	plan, err := stageddag.ValidateExecutionPlan(planResp.GetExecutionPlanJson())
	if err != nil {
		t.Fatalf("Plan output failed ValidateExecutionPlan: %v", err)
	}
	if len(plan.Stages) != 2 || plan.Stages[0].StageID != "build" || plan.Stages[1].StageID != "subtask_st1" {
		t.Fatalf("unexpected plan stages: %+v", plan.Stages)
	}
	if plan.Stages[1].Units[0].FailFastGroup == "" {
		t.Fatalf("expected non-empty fail_fast_group for fail_fast subtask")
	}

	var sawExtraGrader, sawInjectedTestlib bool
	fake.OnRunProcess = func(_ context.Context, _ string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
		switch spec.GetName() {
		case "compile":
			if slices.Contains(spec.GetArgv(), "grader.cpp") && spec.GetCopyIn()["grader.h"] != nil {
				sawExtraGrader = true
			}
			for _, dst := range spec.GetCopyOut() {
				_ = os.MkdirAll(filepath.Dir(dst), 0o755)
				_ = os.WriteFile(dst, []byte("ELF-SOL"), 0o755)
			}
		case "compile_checker":
			if src := spec.GetCopyIn()["testlib.h"]; src != nil && len(src.GetContent()) > 0 {
				sawInjectedTestlib = true
			}
			for _, dst := range spec.GetCopyOut() {
				_ = os.MkdirAll(filepath.Dir(dst), 0o755)
				_ = os.WriteFile(dst, []byte("ELF-CHK"), 0o755)
			}
		}
		return &simulsysv1.ProcessResult{Name: spec.GetName(), Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK, CpuTimeMs: 50}, nil
	}

	buildResp, err := p.ExecuteUnit(context.Background(), &simulsysv1.ExecuteUnitRequest{
		StageId:           "build",
		UnitId:            "compile",
		ProblemConfigJson: cfgJSON,
		UnitPayloadJson:   plan.Stages[0].Units[0].UnitPayload,
		DatasetDir:        ds,
		AnswerPayloadJson: []byte(`{"schema_version":"v1","content":{"language":"cpp","source_code":"int main(){return 0;}"}}`),
		TaskToken:         "tok-build",
		TaskWorkDir:       t.TempDir(),
	})
	if err != nil || buildResp.GetError() != nil || buildResp.GetUnitOutcome() != simulsysv1.UnitOutcome_UNIT_OUTCOME_PASSED {
		t.Fatalf("build failed: err=%v resp=%+v", err, buildResp)
	}
	if !sawExtraGrader {
		t.Fatal("expected extra_compile_files (grader.cpp & grader.h) injected into compile spec")
	}
	if !sawInjectedTestlib {
		t.Fatal("expected bundled testlib.h auto-injected into compile_checker spec")
	}
	if buildResp.GetNamedOutputs()["solution_bin"] == nil || buildResp.GetNamedOutputs()["checker_bin"] == nil {
		t.Fatalf("expected solution_bin and checker_bin named_outputs, got %+v", buildResp.GetNamedOutputs())
	}

	// 3. Case batch reuses FileHandle across both cases, uses file I/O copy_in/copy_out, and pushes ReportProgress.
	matDir := t.TempDir()
	solMat := filepath.Join(matDir, "solution_bin")
	chkMat := filepath.Join(matDir, "checker_bin")
	_ = os.WriteFile(solMat, []byte("ELF-SOL"), 0o755)
	_ = os.WriteFile(chkMat, []byte("ELF-CHK"), 0o755)

	var seenSolHandles []string
	var sawFileIO bool
	fake.OnRunProcess = func(_ context.Context, _ string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
		if spec.GetName() == "user" {
			seenSolHandles = append(seenSolHandles, spec.GetCopyIn()["main"].GetFileHandle())
			if spec.GetCopyIn()["sum.in"] != nil && spec.GetCopyOut()["sum.out"] != "" {
				sawFileIO = true
				_ = os.WriteFile(spec.GetCopyOut()["sum.out"], []byte("3\n"), 0o600)
			}
			return &simulsysv1.ProcessResult{Name: "user", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK, CpuTimeMs: 12, MemoryPeakKb: 2048}, nil
		}
		if spec.GetName() == "checker" {
			_ = os.WriteFile(spec.GetStderrPath(), []byte("points 0.50 partial credit\n"), 0o600)
			return &simulsysv1.ProcessResult{Name: "checker", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT, ExitCode: 7}, nil
		}
		return &simulsysv1.ProcessResult{Name: spec.GetName(), Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK}, nil
	}

	// Re-plan without fail_fast: a Partial case under fail_fast now short-circuits the rest of the
	// batch, while this step verifies FileHandle reuse across both cases.
	cfgNoFF := []byte(strings.Replace(string(cfgJSON), `"fail_fast": true`, `"fail_fast": false`, 1))
	planNoFF, err := p.Plan(context.Background(), &simulsysv1.PlanRequest{
		ProblemConfigJson: cfgNoFF,
		DatasetDir:        ds,
		AnswerPayloadJson: []byte(`{"schema_version":"v1","content":{"language":"cpp","source_code":"int main(){return 0;}"}}`),
	})
	if err != nil || planNoFF.GetError() != nil {
		t.Fatalf("Plan(no fail_fast) failed: err=%v plugErr=%+v", err, planNoFF.GetError())
	}
	planNF, err := stageddag.ValidateExecutionPlan(planNoFF.GetExecutionPlanJson())
	if err != nil {
		t.Fatalf("ValidateExecutionPlan(no fail_fast): %v", err)
	}

	batchResp, err := p.ExecuteUnit(context.Background(), &simulsysv1.ExecuteUnitRequest{
		StageId:           "subtask_st1",
		UnitId:            planNF.Stages[1].Units[0].UnitID,
		ProblemConfigJson: cfgNoFF,
		UnitPayloadJson:   planNF.Stages[1].Units[0].UnitPayload,
		DatasetDir:        ds,
		TaskToken:         "tok-batch",
		TaskWorkDir:       t.TempDir(),
		ResolvedInputPaths: map[string]string{
			"solution_bin": solMat,
			"checker_bin":  chkMat,
		},
	})
	if err != nil || batchResp.GetError() != nil {
		t.Fatalf("case_batch failed: err=%v resp=%+v", err, batchResp)
	}
	if !sawFileIO {
		t.Fatal("expected file I/O copy_in sum.in and copy_out sum.out")
	}
	if len(seenSolHandles) != 2 || seenSolHandles[0] == "" || seenSolHandles[0] != seenSolHandles[1] {
		t.Fatalf("expected solution FileHandle reused across both cases, got %v", seenSolHandles)
	}
	if len(fake.ProgressReports("tok-batch")) != 2 {
		t.Fatalf("expected 2 ReportProgress calls, got %d", len(fake.ProgressReports("tok-batch")))
	}

	// 4. Aggregate produces valid GradeReport with Partial score 50 / 100 (0.5 normalized).
	stagePayload, _ := json.Marshal(stageddag.StageResultsPayload{
		Stages: []stageddag.StageResultSummary{
			{
				StageID: "build",
				Kind:    "compile",
				Status:  "Succeeded",
				Units: []stageddag.UnitResultSummary{
					{UnitID: "compile", Status: "Succeeded", Outcome: "PASSED", AttemptNo: 1, UnitResult: buildResp.GetUnitResultJson()},
				},
			},
			{
				StageID: "subtask_st1",
				Kind:    "run",
				Status:  "Succeeded",
				Units: []stageddag.UnitResultSummary{
					{UnitID: plan.Stages[1].Units[0].UnitID, Status: "Succeeded", Outcome: "FAILED", AttemptNo: 1, UnitResult: batchResp.GetUnitResultJson()},
				},
			},
		},
	})
	aggResp, err := p.Aggregate(context.Background(), &simulsysv1.AggregateRequest{
		ProblemConfigJson: cfgJSON,
		StageResultsJson:  stagePayload,
	})
	if err != nil || aggResp.GetError() != nil {
		t.Fatalf("Aggregate failed: err=%v resp=%+v", err, aggResp)
	}
	rep, err := gradereport.ValidateAutoOutput(aggResp.GetCompletionMode(), aggResp.GetGradeReportJson())
	if err != nil {
		t.Fatalf("Aggregate output failed ValidateAutoOutput: %v", err)
	}
	if *rep.Verdict != gradereport.VerdictPartial || math.Abs(*rep.NormalizedScore-0.5) > 1e-6 {
		t.Fatalf("expected Partial 0.5, got verdict=%q score=%v", *rep.Verdict, *rep.NormalizedScore)
	}
	if fake.ConcurrencyViolations() != 0 {
		t.Fatalf("unexpected concurrency violations: %d", fake.ConcurrencyViolations())
	}
}
