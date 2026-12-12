package oi_coding_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	simulsysv1 "simulsys/gen/proto/simulsys/v1"
	"simulsys/internal/shared/stageddag"
	"simulsys/plugins/oi_coding"
	"simulsys/sdk/go/pluginsdk"
)

// planBatch plans cfgJSON for a cpp submission and returns the first case_batch Unit payload.
func planBatch(t *testing.T, p *oi_coding.Plugin, cfgJSON []byte, ds string) (stageID, unitID string, payload []byte) {
	t.Helper()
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
		t.Fatalf("ValidateExecutionPlan: %v", err)
	}
	st := plan.Stages[1]
	return st.StageID, st.Units[0].UnitID, st.Units[0].UnitPayload
}

func TestExecuteUnit_FailFast_PartialCaseShortCircuitsRemainingCasesAndFailsUnit(t *testing.T) {
	ds := writeDatasetFiles(t, map[string]string{
		"cases/1.in": "1\n", "cases/1.out": "1\n", "cases/2.in": "2\n", "cases/2.out": "2\n",
		"checker.cpp": "#include \"testlib.h\"\nint main(){}",
	})
	cfgJSON := []byte(`{
		"judge_mode": "standard", "allowed_languages": ["cpp"],
		"time_limit_ms": 1000, "memory_limit_mb": 256, "batch_size": 4,
		"checker": {"kind": "custom_testlib", "source_path": "checker.cpp"},
		"subtasks": [{"id": "st1", "points": 100, "scoring_mode": "sum", "fail_fast": true,
			"cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}, {"id": "2", "input": "cases/2.in", "output": "cases/2.out"}]}]
	}`)

	fake := pluginsdk.NewFakeHostService()
	p := oi_coding.New(fake)
	stageID, unitID, payload := planBatch(t, p, cfgJSON, ds)

	matDir := t.TempDir()
	solMat := filepath.Join(matDir, "solution_bin")
	chkMat := filepath.Join(matDir, "checker_bin")
	_ = os.WriteFile(solMat, []byte("ELF-SOL"), 0o755)
	_ = os.WriteFile(chkMat, []byte("ELF-CHK"), 0o755)

	userRuns := 0
	fake.OnRunProcess = func(_ context.Context, _ string, spec *simulsysv1.ProcessSpec) (*simulsysv1.ProcessResult, error) {
		switch spec.GetName() {
		case "user":
			userRuns++
			return &simulsysv1.ProcessResult{Name: "user", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK}, nil
		case "checker":
			_ = os.WriteFile(spec.GetStderrPath(), []byte("points 0.50 partial credit\n"), 0o600)
			return &simulsysv1.ProcessResult{Name: "checker", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_NONZERO_EXIT, ExitCode: 7}, nil
		}
		return &simulsysv1.ProcessResult{Name: spec.GetName(), Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK}, nil
	}

	resp, err := p.ExecuteUnit(context.Background(), &simulsysv1.ExecuteUnitRequest{
		StageId: stageID, UnitId: unitID, ProblemConfigJson: cfgJSON, UnitPayloadJson: payload,
		DatasetDir: ds, TaskToken: "tok-ff", TaskWorkDir: t.TempDir(),
		ResolvedInputPaths: map[string]string{"solution_bin": solMat, "checker_bin": chkMat},
	})
	if err != nil || resp.GetError() != nil {
		t.Fatalf("ExecuteUnit: err=%v resp=%+v", err, resp)
	}
	if resp.GetUnitOutcome() != simulsysv1.UnitOutcome_UNIT_OUTCOME_FAILED {
		t.Fatalf("expected FAILED unit outcome for Partial case, got %v", resp.GetUnitOutcome())
	}
	if userRuns != 1 {
		t.Fatalf("expected remaining cases short-circuited after Partial under fail_fast, user ran %d times", userRuns)
	}
}

func TestExecuteUnit_Interactive_InteractorCrashIsStructuredSystemError(t *testing.T) {
	ds := writeDatasetFiles(t, map[string]string{"cases/1.in": "1\n", "cases/1.out": "1\n", "inter.bin": "ELF-INTER"})
	cfgJSON := []byte(`{
		"judge_mode": "interactive", "allowed_languages": ["cpp"],
		"time_limit_ms": 1000, "memory_limit_mb": 256, "batch_size": 4,
		"interactor": {"binary_path": "inter.bin"},
		"subtasks": [{"id": "st1", "points": 100, "scoring_mode": "sum",
			"cases": [{"id": "1", "input": "cases/1.in", "output": "cases/1.out"}]}]
	}`)

	fake := pluginsdk.NewFakeHostService()
	p := oi_coding.New(fake)
	stageID, unitID, payload := planBatch(t, p, cfgJSON, ds)

	solMat := filepath.Join(t.TempDir(), "solution_bin")
	_ = os.WriteFile(solMat, []byte("ELF-SOL"), 0o755)

	fake.OnRunProcessGroup = func(_ context.Context, _ string, _ *simulsysv1.RunProcessGroupRequest) (*simulsysv1.RunProcessGroupResponse, error) {
		return &simulsysv1.RunProcessGroupResponse{Results: []*simulsysv1.ProcessResult{
			{Name: "user", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_OK, ExitOrder: 2},
			{Name: "interactor", Status: simulsysv1.ProcessStatus_PROCESS_STATUS_SIGNALED, Signal: 11, ExitOrder: 1},
		}}, nil
	}

	resp, err := p.ExecuteUnit(context.Background(), &simulsysv1.ExecuteUnitRequest{
		StageId: stageID, UnitId: unitID, ProblemConfigJson: cfgJSON, UnitPayloadJson: payload,
		DatasetDir: ds, TaskToken: "tok-crash", TaskWorkDir: t.TempDir(),
		ResolvedInputPaths: map[string]string{"solution_bin": solMat},
	})
	if err != nil {
		t.Fatalf("ExecuteUnit: %v", err)
	}
	se := resp.GetError()
	if se == nil || se.GetCategory() != "INTERACTOR_CRASHED" {
		t.Fatalf("expected INTERACTOR_CRASHED StructuredError, got %+v", resp)
	}
	if se.GetCode() == simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID ||
		se.GetCode() == simulsysv1.PluginErrorCode_PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR {
		t.Fatalf("interactor crash must be a non-config, non-transient error, got code %v", se.GetCode())
	}
}
