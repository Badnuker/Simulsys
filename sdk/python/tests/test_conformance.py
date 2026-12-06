"""Cross-language SDK conformance tests shared with Go SDK (testdata/sdk_conformance)."""

from __future__ import annotations

import json
from pathlib import Path
import pytest

from simulsys.v1 import common_pb2, host_service_pb2
from simulsys_sdk.fake_host import FakeHostService
from simulsys_sdk.helpers import (
    compare_float_tolerance,
    compare_strict_bytes,
    compare_token_ignore_ws,
    run_interactive,
)

_FIXTURE_PATH = (
    Path(__file__).resolve().parents[3]
    / "testdata"
    / "sdk_conformance"
    / "interactive_and_checker.json"
)
_SUITE = json.loads(_FIXTURE_PATH.read_text(encoding="utf-8"))

_STATUS_MAP = {
    "OK": host_service_pb2.PROCESS_STATUS_OK,
    "TIME_LIMIT_EXCEEDED": host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
    "MEMORY_LIMIT_EXCEEDED": host_service_pb2.PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED,
    "OUTPUT_LIMIT_EXCEEDED": host_service_pb2.PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED,
    "RUNTIME_ERROR": host_service_pb2.PROCESS_STATUS_RUNTIME_ERROR,
    "NONZERO_EXIT": host_service_pb2.PROCESS_STATUS_NONZERO_EXIT,
    "SIGNALED": host_service_pb2.PROCESS_STATUS_SIGNALED,
    "DANGEROUS_SYSCALL": host_service_pb2.PROCESS_STATUS_DANGEROUS_SYSCALL,
    "INTERNAL_ERROR": host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR,
}


def _to_proto_result(name: str, data: dict) -> host_service_pb2.ProcessResult:
    return host_service_pb2.ProcessResult(
        name=name,
        status=_STATUS_MAP[data["status"]],
        exit_code=data.get("exit_code", 0),
        signal=data.get("signal", 0),
        oom_killed=data.get("oom_killed", False),
        ole=data.get("ole", False),
        exit_order=data.get("exit_order", 0),
        clock_time_ms=data.get("clock_time_ms", 0),
    )


@pytest.mark.parametrize(
    "case",
    _SUITE["builtin_checker_cases"],
    ids=lambda c: c["name"],
)
def test_conformance_builtin_checker(case: dict) -> None:
    mode = case["mode"]
    if mode == "token_ignore_ws":
        ok = compare_token_ignore_ws(case["actual"], case["expected"])
    elif mode == "strict_bytes":
        ok = compare_strict_bytes(case["actual"], case["expected"])
    elif mode == "float_tolerance":
        ok = compare_float_tolerance(
            case["actual"],
            case["expected"],
            abs_tol=case.get("abs_tol", 1e-6),
            rel_tol=case.get("rel_tol", 1e-6),
        )
    else:
        pytest.fail(f"unexpected checker mode {mode!r}")

    verdict = "Accepted" if ok else "WrongAnswer"
    assert verdict == case["expected_verdict"]


@pytest.mark.parametrize(
    "case",
    _SUITE["interactive_cases"],
    ids=lambda c: c["name"],
)
def test_conformance_interactive(case: dict, tmp_path: Path) -> None:
    stderr_path = tmp_path / "interactor.stderr"
    stderr_path.write_text(case.get("interactor_stderr", ""), encoding="utf-8")

    fake = FakeHostService()

    def _handler(_tok: str, req: host_service_pb2.RunProcessGroupRequest) -> host_service_pb2.RunProcessGroupResponse:
        for proc in req.processes:
            assert proc.stdin_path == "", f"piped process {proc.name!r} kept stdin_path={proc.stdin_path!r}"
            assert proc.stdout_path == "", f"piped process {proc.name!r} kept stdout_path={proc.stdout_path!r}"
        return host_service_pb2.RunProcessGroupResponse(
            results=[
                _to_proto_result("user", case["user"]),
                _to_proto_result("interactor", case["interactor"]),
            ]
        )

    fake.on_run_process_group = _handler

    outcome = run_interactive(
        fake,
        "tok-conformance",
        host_service_pb2.ProcessSpec(
            name="user",
            argv=["./sol"],
            stdin_path="/should/be/cleared.in",
            stdout_path="/should/be/cleared.out",
        ),
        host_service_pb2.ProcessSpec(
            name="interactor",
            argv=["./interactor"],
            stdin_path="/should/be/cleared.in",
            stdout_path="/should/be/cleared.out",
            stderr_path=str(stderr_path),
        ),
        clock_limit_ms=case["clock_limit_ms"],
    )

    assert outcome.verdict_name == case["expected_verdict"]
    assert outcome.score_ratio == pytest.approx(case["expected_score"])
    is_config_invalid = outcome.error_code == common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID
    assert is_config_invalid == case["expected_problem_config_invalid"]
