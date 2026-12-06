#!/usr/bin/env python3
"""Reference out-of-process Problem Plugin built with the official Simulsys Python SDK.

Demonstrates:
- Standard manifest.json loading & GetManifest handshake via BasePlugin
- ValidateProblem with structured PROBLEM_CONFIG_INVALID diagnostics
- staged_dag Plan -> ExecuteUnit -> implicit Aggregate
- High-level SDK helpers: batch_cases and run_with_checker
- Full HostService callback lifecycle: StageFile, RunProcess, ReportProgress, ExportArtifact
"""

from __future__ import annotations

import json
import os
from pathlib import Path
import sys
import time
from typing import Any, Optional

from simulsys.v1 import common_pb2, host_service_pb2, problem_plugin_pb2
from simulsys_sdk import (
    BasePlugin,
    CheckerConfig,
    HostClient,
    batch_cases,
    dial_host_service,
    parse_config,
    run_plugin,
    run_with_checker,
)

DEFAULT_CASES = [
    {"id": "c1", "input": "1 2\n", "expected": "3\n", "points": 50.0, "visibility": "public"},
    {"id": "c2", "input": "20 22\n", "expected": "42\n", "points": 50.0, "visibility": "public"},
]

VERDICT_PRIORITY = [
    "SystemError",
    "CompileError",
    "MemoryLimitExceeded",
    "TimeLimitExceeded",
    "OutputLimitExceeded",
    "RuntimeError",
    "WrongAnswer",
    "Partial",
    "Accepted",
]


def _parse_json_obj(raw: bytes) -> dict[str, Any]:
    if not raw:
        return {}
    data = json.loads(raw.decode("utf-8"))
    return data if isinstance(data, dict) else {}


class PythonReferencePlugin(BasePlugin):
    """Lightweight staged_dag reference plugin exercising the full Python SDK & HostService."""

    def __init__(
        self,
        manifest_bytes: bytes,
        host_client: Optional[HostClient] = None,
    ) -> None:
        super().__init__(manifest_bytes)
        manifest = json.loads(manifest_bytes.decode("utf-8"))
        self._plugin_id = str(manifest.get("plugin_id", "plugin.python_reference"))
        self._version = str(manifest.get("version", "1.0.0"))
        self._host = host_client

    def ValidateProblem(self, request, context):
        try:
            cfg = _parse_json_obj(request.problem_config_json)
        except Exception as exc:
            return problem_plugin_pb2.PluginValidateProblemResponse(
                valid=False,
                diagnostics=[
                    common_pb2.ValidationDiagnostic(
                        path="$",
                        code="INVALID_JSON",
                        message=f"malformed problem_config_json: {exc}",
                        severity="error",
                    )
                ],
                error=common_pb2.StructuredError(
                    code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                    category="PROBLEM_CONFIG_INVALID",
                    message=f"malformed problem_config_json: {exc}",
                ),
            )

        if cfg.get("invalid_config"):
            return problem_plugin_pb2.PluginValidateProblemResponse(
                valid=False,
                diagnostics=[
                    common_pb2.ValidationDiagnostic(
                        path="$.invalid_config",
                        code="INVALID_CONFIG",
                        message="problem config explicitly marked invalid",
                        severity="error",
                    )
                ],
                error=common_pb2.StructuredError(
                    code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                    category="PROBLEM_CONFIG_INVALID",
                    message="problem config explicitly marked invalid",
                ),
            )

        cases = cfg.get("cases", DEFAULT_CASES)
        if not isinstance(cases, list) or len(cases) == 0:
            return problem_plugin_pb2.PluginValidateProblemResponse(
                valid=False,
                diagnostics=[
                    common_pb2.ValidationDiagnostic(
                        path="$.cases",
                        code="EMPTY_CASES",
                        message="cases must be a non-empty list",
                        severity="error",
                    )
                ],
                error=common_pb2.StructuredError(
                    code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                    category="PROBLEM_CONFIG_INVALID",
                    message="cases must be a non-empty list",
                ),
            )

        diagnostics: list[common_pb2.ValidationDiagnostic] = []
        for idx, item in enumerate(cases):
            if not isinstance(item, dict) or not item.get("id") or "expected" not in item:
                diagnostics.append(
                    common_pb2.ValidationDiagnostic(
                        path=f"$.cases[{idx}]",
                        code="INVALID_CASE",
                        message="each case requires id and expected fields",
                        severity="error",
                    )
                )
        if diagnostics:
            return problem_plugin_pb2.PluginValidateProblemResponse(
                valid=False,
                diagnostics=diagnostics,
                error=common_pb2.StructuredError(
                    code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                    category="PROBLEM_CONFIG_INVALID",
                    message="one or more test cases are invalid",
                ),
            )

        summary = json.dumps(
            {
                "plugin_id": self._plugin_id,
                "version": self._version,
                "case_count": len(cases),
                "pid": os.getpid(),
            }
        ).encode("utf-8")
        return problem_plugin_pb2.PluginValidateProblemResponse(
            valid=True,
            derived_summary_json=summary,
        )

    def Plan(self, request, context):
        cfg = _parse_json_obj(request.problem_config_json)
        if cfg.get("invalid_config"):
            return problem_plugin_pb2.PlanResponse(
                error=common_pb2.StructuredError(
                    code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                    category="PROBLEM_CONFIG_INVALID",
                    message="invalid problem config in Plan",
                )
            )

        cases = cfg.get("cases") or DEFAULT_CASES
        batch_size = int(cfg.get("batch_size", 2) or 2)
        fail_fast = bool(cfg.get("fail_fast", False))
        batches = batch_cases(
            cases,
            batch_size=max(1, batch_size),
            subtask_id="main",
            stage_id="run",
            fail_fast=fail_fast,
        )
        units = [
            batch.to_stage_unit(
                execution_class="isolated_single",
                resource_budget={"cpu_cores": 1, "memory_mb": 128, "timeout_ms": 15000},
                required_capabilities=["sandbox:precision_sandbox"],
            )
            for batch in batches
        ]
        plan = {
            "stages": [
                {
                    "stage_id": "run",
                    "kind": "execute",
                    "gate_policy": "always",
                    "required_capabilities": ["sandbox:precision_sandbox"],
                    "units": units,
                }
            ]
        }
        return problem_plugin_pb2.PlanResponse(
            execution_plan_json=json.dumps(plan).encode("utf-8")
        )

    def ExecuteUnit(self, request, context):
        cfg = _parse_json_obj(request.problem_config_json)
        payload = _parse_json_obj(request.unit_payload_json)
        cases = payload.get("cases") or DEFAULT_CASES
        checker_mode = str(cfg.get("checker_mode", "token_ignore_ws"))

        # Deterministic crash/retry hook for cross-language resilience tests.
        started_file = str(cfg.get("started_file", "") or "")
        wait_file = str(cfg.get("wait_file", "") or "")
        if started_file:
            Path(started_file).write_text(str(os.getpid()), encoding="utf-8")
        if wait_file:
            while not os.path.exists(wait_file):
                if not context.is_active():
                    return problem_plugin_pb2.ExecuteUnitResponse(
                        error=common_pb2.StructuredError(
                            code=common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
                            category="TRANSIENT_INFRA_ERROR",
                            message="canceled while waiting on wait_file",
                        )
                    )
                time.sleep(0.015)

        if self._host is None:
            return problem_plugin_pb2.ExecuteUnitResponse(
                error=common_pb2.StructuredError(
                    code=common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
                    category="TRANSIENT_INFRA_ERROR",
                    message="HostService client is not configured",
                )
            )

        work_dir = Path(request.task_work_dir) if request.task_work_dir else Path.cwd()
        work_dir.mkdir(parents=True, exist_ok=True)

        # Stage a shared input manifest inside task_work_dir to exercise HostService.StageFile.
        staged_src = work_dir / f"unit-{request.unit_id}-meta.txt"
        staged_src.write_text(
            json.dumps({"unit_id": request.unit_id, "pid": os.getpid()}),
            encoding="utf-8",
        )
        meta_handle = self._host.stage_file(request.task_token, str(staged_src))

        case_runs: list[dict[str, Any]] = []
        all_passed = True
        total_cases = len(cases)

        for idx, case in enumerate(cases, start=1):
            case_id = str(case["id"])
            expected = str(case.get("expected", ""))
            max_score = float(case.get("points", 1.0))
            visibility = str(case.get("visibility", "public"))

            in_path = work_dir / f"{case_id}.in"
            out_path = work_dir / f"{case_id}.out"
            in_path.write_text(str(case.get("input", "")), encoding="utf-8")

            user_spec = host_service_pb2.ProcessSpec(
                name=f"case-{case_id}",
                sandbox_profile="precision_sandbox",
                argv=["./sol", case_id],
                stdin_path=str(in_path),
                stdout_path=str(out_path),
                cpu_limit_ms=1000,
                clock_limit_ms=3000,
                memory_limit_mb=128,
                copy_in={
                    "meta.txt": host_service_pb2.CopyInSource(file_handle=meta_handle)
                },
                copy_out_cached=["cached.out"],
            )
            outcome = run_with_checker(
                self._host,
                request.task_token,
                user_spec,
                checker=CheckerConfig(mode=checker_mode),
                expected_output=expected,
            )

            if outcome.error_code != common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED:
                return problem_plugin_pb2.ExecuteUnitResponse(
                    error=common_pb2.StructuredError(
                        code=outcome.error_code,
                        category=(
                            "PROBLEM_CONFIG_INVALID"
                            if outcome.error_code == common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID
                            else "TRANSIENT_INFRA_ERROR"
                        ),
                        message=outcome.message,
                    )
                )

            if outcome.verdict != common_pb2.VERDICT_ACCEPTED:
                all_passed = False

            score = round(max_score * outcome.score_ratio, 6)
            time_ms = outcome.user_result.cpu_time_ms if outcome.user_result else 0
            mem_kb = outcome.user_result.memory_peak_kb if outcome.user_result else 0

            case_runs.append(
                {
                    "case_id": case_id,
                    "verdict": outcome.verdict_name,
                    "visibility": visibility,
                    "dispatch_attempt": request.attempt_no,
                    "note": f"py-plugin pid={os.getpid()} attempt={request.attempt_no}",
                    "metrics": {
                        "score": score,
                        "max_score": max_score,
                        "time_ms": time_ms,
                        "memory_kb": mem_kb,
                    },
                }
            )
            self._host.report_progress(
                request.task_token,
                idx,
                total_cases,
                f"completed {case_id}: {outcome.verdict_name}\n".encode("utf-8"),
            )

        # Export a summary artifact via HostService.ExportArtifact.
        summary_file = work_dir / f"summary-{request.unit_id}.json"
        summary_file.write_text(
            json.dumps({"unit_id": request.unit_id, "case_runs": case_runs}),
            encoding="utf-8",
        )
        art_ref = self._host.export_artifact(
            request.task_token,
            host_service_pb2.ExportArtifactRequest(
                name=f"summary-{request.unit_id}",
                source_path=str(summary_file),
                kind=common_pb2.ARTIFACT_KIND_BLOB,
                purpose=common_pb2.ARTIFACT_PURPOSE_INTERMEDIATE,
                visibility=common_pb2.VISIBILITY_HIDDEN,
                media_type="application/json",
            ),
        )

        unit_outcome = (
            common_pb2.UNIT_OUTCOME_PASSED if all_passed else common_pb2.UNIT_OUTCOME_FAILED
        )
        return problem_plugin_pb2.ExecuteUnitResponse(
            unit_outcome=unit_outcome,
            unit_result_json=json.dumps({"case_runs": case_runs}).encode("utf-8"),
            named_outputs={art_ref.name: art_ref},
            exported_artifacts=[art_ref],
        )

    def Aggregate(self, request, context):
        stage_payload = _parse_json_obj(request.stage_results_json)
        all_cases: list[dict[str, Any]] = []
        stage_reports: list[dict[str, Any]] = []

        for stage in stage_payload.get("stages", []):
            stage_cases: list[dict[str, Any]] = []
            for unit in stage.get("units", []):
                ur = unit.get("unit_result") or {}
                if isinstance(ur, dict):
                    stage_cases.extend(ur.get("case_runs") or [])
            all_cases.extend(stage_cases)
            stage_reports.append(
                {
                    "stage_id": stage.get("stage_id", "run"),
                    "max_attempt_no": stage.get("max_attempt_no", 1),
                    "case_runs": stage_cases,
                }
            )

        total_score = 0.0
        total_max = 0.0
        for c in all_cases:
            metrics = c.get("metrics") if isinstance(c.get("metrics"), dict) else {}
            total_score += float(metrics.get("score", c.get("score", 0.0)))
            total_max += float(metrics.get("max_score", c.get("max_score", 0.0)))
        normalized = (total_score / total_max) if total_max > 0 else 0.0

        verdicts = {str(c.get("verdict", "SystemError")) for c in all_cases}
        if not all_cases:
            final_verdict = "SystemError"
        elif verdicts == {"Accepted"}:
            final_verdict = "Accepted"
        elif total_score > 0:
            final_verdict = "Partial"
        else:
            final_verdict = "WrongAnswer"
            for candidate in VERDICT_PRIORITY:
                if candidate in verdicts:
                    final_verdict = candidate
                    break

        report = {
            "verdict": final_verdict,
            "normalized_score": round(min(max(normalized, 0.0), 1.0), 6),
            "summary": f"cases={len(all_cases)} artifacts={len(request.artifact_refs)}",
            "stages": stage_reports,
            "score_items": [
                {
                    "id": "main",
                    "label": "Main",
                    "score": round(total_score, 6),
                    "max_score": round(total_max, 6),
                    "visibility": "public",
                }
            ],
            "metrics": {
                "artifact_refs_received": len(request.artifact_refs),
            },
        }
        return problem_plugin_pb2.AggregateResponse(
            completion_mode=common_pb2.COMPLETION_MODE_COMPLETED,
            grade_report_json=json.dumps(report).encode("utf-8"),
        )


def main() -> None:
    cfg = parse_config()
    manifest_path = Path(__file__).resolve().parent / "manifest.json"
    manifest_bytes = manifest_path.read_bytes()

    host_client = dial_host_service(cfg.host_addr) if cfg.host_addr else None
    try:
        plugin = PythonReferencePlugin(manifest_bytes, host_client=host_client)
        run_plugin(cfg, plugin)
    finally:
        if host_client is not None:
            host_client.close()


if __name__ == "__main__":
    main()
