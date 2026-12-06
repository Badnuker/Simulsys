"""Offline unit tests for plugins/python_reference using FakeHostService."""

from __future__ import annotations

import importlib.util
import json
from pathlib import Path

from simulsys.v1 import common_pb2, host_service_pb2, problem_plugin_pb2
from simulsys_sdk import FakeHostService

REPO_ROOT = Path(__file__).resolve().parents[3]
REF_PLUGIN_DIR = REPO_ROOT / "plugins" / "python_reference"


def _load_reference_plugin_module():
    spec = importlib.util.spec_from_file_location(
        "python_reference_plugin", REF_PLUGIN_DIR / "plugin.py"
    )
    assert spec and spec.loader
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def test_reference_plugin_manifest_runtime_strict_separation() -> None:
    manifest = json.loads((REF_PLUGIN_DIR / "manifest.json").read_text(encoding="utf-8"))
    runtime = json.loads((REF_PLUGIN_DIR / "runtime.json").read_text(encoding="utf-8"))

    for forbidden in ("command", "args", "env_allowlist", "working_dir_policy", "startup_timeout_ms", "runtime"):
        assert forbidden not in manifest

    assert manifest["plugin_id"] == "plugin.python_reference"
    assert manifest["version"] == "1.0.0"
    assert manifest["plugin_api_version"] == "v1"
    assert manifest["execution_mode"] == "staged_dag"
    assert runtime["command"]
    assert runtime["args"] == ["plugin.py"]


def test_reference_plugin_offline_staged_dag_flow(tmp_path: Path) -> None:
    mod = _load_reference_plugin_module()
    fake = FakeHostService()
    manifest_bytes = (REF_PLUGIN_DIR / "manifest.json").read_bytes()
    plugin = mod.PythonReferencePlugin(manifest_bytes, host_client=fake)

    # 1. GetManifest
    m_resp = plugin.GetManifest(problem_plugin_pb2.GetManifestRequest(), None)
    assert json.loads(m_resp.manifest_json)["plugin_id"] == "plugin.python_reference"

    # 2. ValidateProblem: invalid config returns PROBLEM_CONFIG_INVALID
    bad_resp = plugin.ValidateProblem(
        problem_plugin_pb2.ValidateProblemRequest(
            problem_config_json=json.dumps({"invalid_config": True}).encode("utf-8")
        ),
        None,
    )
    assert not bad_resp.valid
    assert bad_resp.error.code == common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID

    cfg = {
        "checker_mode": "token_ignore_ws",
        "batch_size": 2,
        "cases": [
            {"id": "c1", "input": "1 2\n", "expected": "3\n", "points": 50.0, "visibility": "public"},
            {"id": "c2", "input": "20 22\n", "expected": "42\n", "points": 50.0, "visibility": "public"},
        ],
    }
    cfg_bytes = json.dumps(cfg).encode("utf-8")

    ok_resp = plugin.ValidateProblem(
        problem_plugin_pb2.ValidateProblemRequest(problem_config_json=cfg_bytes),
        None,
    )
    assert ok_resp.valid

    # 3. Plan
    plan_resp = plugin.Plan(
        problem_plugin_pb2.PlanRequest(problem_config_json=cfg_bytes),
        None,
    )
    plan = json.loads(plan_resp.execution_plan_json)
    assert len(plan["stages"]) == 1
    assert len(plan["stages"][0]["units"]) == 1
    unit = plan["stages"][0]["units"][0]

    # 4. ExecuteUnit (stub stdout for each case)
    outputs = {"c1": b"3  \n", "c2": b"42\n"}

    def _run(_tok: str, spec: host_service_pb2.ProcessSpec):
        cid = spec.argv[1]
        Path(spec.stdout_path).write_bytes(outputs[cid])
        return host_service_pb2.ProcessResult(
            name=spec.name,
            status=host_service_pb2.PROCESS_STATUS_OK,
            exit_code=0,
            cpu_time_ms=10,
            memory_peak_kb=2048,
        )

    fake.on_run_process = _run
    exec_resp = plugin.ExecuteUnit(
        problem_plugin_pb2.ExecuteUnitRequest(
            stage_id="run",
            unit_id=unit["unit_id"],
            problem_config_json=cfg_bytes,
            unit_payload_json=json.dumps(unit["unit_payload"]).encode("utf-8"),
            task_token="tok-offline-1",
            attempt_no=1,
            task_work_dir=str(tmp_path),
        ),
        None,
    )
    assert exec_resp.unit_outcome == common_pb2.UNIT_OUTCOME_PASSED
    assert len(fake.progress_reports("tok-offline-1")) == 2
    assert len(fake.exported_artifacts("tok-offline-1")) == 1
    assert len(fake.active_file_handles("tok-offline-1")) >= 1
    fake.assert_no_concurrency_violations()

    # 5. Aggregate
    stage_results = {
        "stages": [
            {
                "stage_id": "run",
                "max_attempt_no": 1,
                "units": [
                    {
                        "unit_id": unit["unit_id"],
                        "status": "Succeeded",
                        "outcome": "PASSED",
                        "attempt_no": 1,
                        "unit_result": json.loads(exec_resp.unit_result_json),
                    }
                ],
            }
        ]
    }
    agg_resp = plugin.Aggregate(
        problem_plugin_pb2.AggregateRequest(
            problem_config_json=cfg_bytes,
            stage_results_json=json.dumps(stage_results).encode("utf-8"),
        ),
        None,
    )
    assert agg_resp.completion_mode == common_pb2.COMPLETION_MODE_COMPLETED
    report = json.loads(agg_resp.grade_report_json)
    assert report["verdict"] == "Accepted"
    assert report["normalized_score"] == 1.0
    assert [c["case_id"] for c in report["stages"][0]["case_runs"]] == ["c1", "c2"]
