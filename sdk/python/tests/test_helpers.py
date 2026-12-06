"""Tests for Python SDK high-level OI helpers: batch_cases, run_with_checker, run_interactive."""

from __future__ import annotations

from pathlib import Path

import pytest

from simulsys.v1 import common_pb2, host_service_pb2
from simulsys_sdk import (
    CheckerConfig,
    FakeHostService,
    batch_cases,
    compare_float_tolerance,
    compare_strict_bytes,
    compare_token_ignore_ws,
    run_interactive,
    run_with_checker,
)


# --- batch_cases ---


def test_batch_cases_balanced_split_and_fail_fast_group() -> None:
    cases = [{"id": f"c{i}"} for i in range(1, 6)]
    batches = batch_cases(
        cases,
        batch_size=4,
        subtask_id="sub1",
        stage_id="run_sub1",
        fail_fast=True,
    )
    assert len(batches) == 2
    assert [len(b.cases) for b in batches] == [3, 2]
    assert [c["id"] for b in batches for c in b.cases] == [f"c{i}" for i in range(1, 6)]
    assert [b.unit_id for b in batches] == ["sub1_b1", "sub1_b2"]
    assert batches[0].fail_fast_group == "ff:run_sub1:sub1"
    assert batches[1].fail_fast_group == "ff:run_sub1:sub1"

    unit_dict = batches[0].to_stage_unit(
        execution_class="isolated_single",
        resource_budget={"cpu_cores": 1, "memory_mb": 256, "timeout_ms": 10000},
    )
    assert unit_dict["unit_id"] == "sub1_b1"
    assert unit_dict["fail_fast_group"] == "ff:run_sub1:sub1"
    assert unit_dict["unit_payload"]["subtask_id"] == "sub1"
    assert len(unit_dict["unit_payload"]["cases"]) == 3


def test_batch_cases_edge_cases() -> None:
    assert batch_cases([], batch_size=4) == []
    with pytest.raises(ValueError, match="batch_size"):
        batch_cases([{"id": "c1"}], batch_size=0)

    non_ff = batch_cases([{"id": "c1"}, {"id": "c2"}], batch_size=2, subtask_id="s", fail_fast=False)
    assert len(non_ff) == 1
    assert non_ff[0].fail_fast_group == ""


# --- Built-in comparators ---


def test_builtin_comparators() -> None:
    assert compare_token_ignore_ws(b"1 2  \r\n3\n\n", b"1 2\n3\n")
    assert compare_token_ignore_ws("1   2\t3\n", "1 2 3")
    assert not compare_token_ignore_ws(b"1 2\n", b"1 3\n")

    assert compare_strict_bytes(b"hello\n", b"hello\n")
    assert not compare_strict_bytes(b"hello \n", b"hello\n")

    assert compare_float_tolerance("Case #1: 3.1415926", "Case #1: 3.1415927", abs_tol=1e-6, rel_tol=1e-6)
    assert compare_float_tolerance("1000000.5", "1000000.0", abs_tol=1e-9, rel_tol=1e-6)
    assert not compare_float_tolerance("3.14", "3.15", abs_tol=1e-6, rel_tol=1e-6)
    assert not compare_float_tolerance("nan", "nan", abs_tol=1e-6, rel_tol=1e-6)
    assert not compare_float_tolerance("1.0 2.0", "1.0", abs_tol=1e-6, rel_tol=1e-6)


# --- run_with_checker ---


@pytest.mark.parametrize(
    ("proc_kwargs", "want_verdict", "want_error_code"),
    [
        (
            {"status": host_service_pb2.PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED, "oom_killed": True},
            common_pb2.VERDICT_MEMORY_LIMIT_EXCEEDED,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        (
            {"status": host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED},
            common_pb2.VERDICT_TIME_LIMIT_EXCEEDED,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        (
            {"status": host_service_pb2.PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED, "ole": True},
            common_pb2.VERDICT_OUTPUT_LIMIT_EXCEEDED,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        (
            {"status": host_service_pb2.PROCESS_STATUS_SIGNALED, "signal": 11},
            common_pb2.VERDICT_RUNTIME_ERROR,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        (
            {"status": host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, "exit_code": 1},
            common_pb2.VERDICT_RUNTIME_ERROR,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        (
            {"status": host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR, "error_message": "sidecar boom"},
            common_pb2.VERDICT_SYSTEM_ERROR,
            common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
        ),
    ],
)
def test_run_with_checker_user_process_failures(
    proc_kwargs: dict,
    want_verdict: int,
    want_error_code: int,
) -> None:
    fake = FakeHostService()
    fake.on_run_process = lambda _tok, spec: host_service_pb2.ProcessResult(
        name=spec.name, **proc_kwargs
    )

    outcome = run_with_checker(
        fake,
        "tok-1",
        host_service_pb2.ProcessSpec(name="sol", argv=["./sol"]),
        checker=CheckerConfig(mode="token_ignore_ws"),
        expected_output=b"42\n",
        actual_output=b"42\n",
    )
    assert outcome.verdict == want_verdict
    assert outcome.error_code == want_error_code
    assert outcome.score_ratio == 0.0
    fake.assert_no_concurrency_violations()


def test_run_with_checker_builtin_modes(tmp_path: Path) -> None:
    fake = FakeHostService()
    out_file = tmp_path / "user.out"
    ans_file = tmp_path / "ans.out"
    ans_file.write_bytes(b"1.000000\n")

    def _run(_tok: str, spec: host_service_pb2.ProcessSpec):
        out_file.write_bytes(b"1.0000001  \r\n\n")
        return host_service_pb2.ProcessResult(
            name=spec.name, status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0
        )

    fake.on_run_process = _run

    spec = host_service_pb2.ProcessSpec(name="sol", argv=["./sol"], stdout_path=str(out_file))

    ac_float = run_with_checker(
        fake,
        "tok-1",
        spec,
        checker=CheckerConfig(mode="float_tolerance", abs_tol=1e-6, rel_tol=1e-6),
        expected_output_path=str(ans_file),
    )
    assert ac_float.verdict == common_pb2.VERDICT_ACCEPTED
    assert ac_float.score_ratio == 1.0

    wa_strict = run_with_checker(
        fake,
        "tok-1",
        spec,
        checker=CheckerConfig(mode="strict_bytes"),
        expected_output_path=str(ans_file),
    )
    assert wa_strict.verdict == common_pb2.VERDICT_WRONG_ANSWER
    assert wa_strict.score_ratio == 0.0


@pytest.mark.parametrize(
    ("exit_code", "status", "stderr_text", "want_verdict", "want_ratio", "want_err"),
    [
        (0, host_service_pb2.PROCESS_STATUS_OK, "ok answer is 42", common_pb2.VERDICT_ACCEPTED, 1.0, common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED),
        (1, host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, "wrong answer expected 42", common_pb2.VERDICT_WRONG_ANSWER, 0.0, common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED),
        (2, host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, "presentation error", common_pb2.VERDICT_WRONG_ANSWER, 0.0, common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED),
        (7, host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, "points 0.65 partial match", common_pb2.VERDICT_PARTIAL, 0.65, common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED),
        (7, host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, "malformed without score", common_pb2.VERDICT_SYSTEM_ERROR, 0.0, common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID),
        (3, host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, "FAIL invalid test data", common_pb2.VERDICT_SYSTEM_ERROR, 0.0, common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID),
        (0, host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED, "", common_pb2.VERDICT_SYSTEM_ERROR, 0.0, common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID),
        (0, host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR, "broker err", common_pb2.VERDICT_SYSTEM_ERROR, 0.0, common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR),
    ],
)
def test_run_with_checker_custom_testlib(
    tmp_path: Path,
    exit_code: int,
    status: int,
    stderr_text: str,
    want_verdict: int,
    want_ratio: float,
    want_err: int,
) -> None:
    fake = FakeHostService()
    chk_err = tmp_path / "checker.err"

    def _run(_tok: str, spec: host_service_pb2.ProcessSpec):
        if spec.name == "sol":
            return host_service_pb2.ProcessResult(
                name="sol", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0
            )
        chk_err.write_text(stderr_text, encoding="utf-8")
        return host_service_pb2.ProcessResult(
            name="checker", status=status, exit_code=exit_code
        )

    fake.on_run_process = _run
    outcome = run_with_checker(
        fake,
        "tok-spj",
        host_service_pb2.ProcessSpec(name="sol", argv=["./sol"]),
        checker=CheckerConfig(
            mode="custom_testlib",
            checker_spec=host_service_pb2.ProcessSpec(
                name="checker",
                argv=["./checker", "in.txt", "out.txt", "ans.txt"],
                stderr_path=str(chk_err),
            ),
        ),
    )
    assert outcome.verdict == want_verdict
    assert outcome.score_ratio == pytest.approx(want_ratio)
    assert outcome.error_code == want_err
    assert len(fake.process_calls()) == 2


# --- run_interactive ---


@pytest.mark.parametrize(
    ("sol_res", "inter_res", "inter_err", "want_verdict", "want_ratio", "want_err"),
    [
        # Normal AC
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, exit_order=1),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, exit_order=2),
            "ok 7 queries",
            common_pb2.VERDICT_ACCEPTED,
            1.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # Partial via testlib exit code 7
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, exit_order=1),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, exit_code=7, exit_order=2),
            "points 0.4 used too many queries",
            common_pb2.VERDICT_PARTIAL,
            0.4,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # User OOM -> MLE (even if interactor got SIGPIPE)
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED, oom_killed=True, exit_order=1),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_SIGNALED, signal=13, exit_order=2),
            "",
            common_pb2.VERDICT_MEMORY_LIMIT_EXCEEDED,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # Mutual deadlock hitting clock_limit -> TLE
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED, exit_order=1),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED, exit_order=2),
            "",
            common_pb2.VERDICT_TIME_LIMIT_EXCEEDED,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # User crashes BEFORE interactor -> interactor receives SIGPIPE -> MUST be RE (NOT SystemError!)
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_SIGNALED, signal=11, exit_order=1),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_SIGNALED, signal=13, exit_order=2),
            "",
            common_pb2.VERDICT_RUNTIME_ERROR,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # Interactor exits FIRST with WA (exit 1) -> user subsequently gets SIGPIPE -> MUST be WA!
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_SIGNALED, signal=13, exit_order=2),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, exit_code=1, exit_order=1),
            "wrong answer invalid query",
            common_pb2.VERDICT_WRONG_ANSWER,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # Interactor exits FIRST with AC (exit 0), but user then crashes with SIGSEGV -> RE!
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_SIGNALED, signal=11, exit_order=2),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, exit_order=1),
            "ok",
            common_pb2.VERDICT_RUNTIME_ERROR,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # Interactor testlib FAIL (exit 3) -> PROBLEM_CONFIG_INVALID
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, exit_order=2),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_NONZERO_EXIT, exit_code=3, exit_order=1),
            "FAIL broken generator",
            common_pb2.VERDICT_SYSTEM_ERROR,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
        ),
        # Interactor crashes unexpectedly with SIGSEGV while user exited cleanly -> non-config SystemError
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, exit_order=2),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_SIGNALED, signal=11, exit_order=1),
            "",
            common_pb2.VERDICT_SYSTEM_ERROR,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # User exits 0 early, interactor gets SIGPIPE -> WA (NEVER SystemError)
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, exit_order=1),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_SIGNALED, signal=13, exit_order=2),
            "",
            common_pb2.VERDICT_WRONG_ANSWER,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # Only interactor reports TLE while user ran to clock_limit -> deadlock TLE
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_OK, exit_code=0, clock_time_ms=5000, exit_order=1),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED, exit_order=2),
            "",
            common_pb2.VERDICT_TIME_LIMIT_EXCEEDED,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
        ),
        # Sidecar internal error -> TRANSIENT_INFRA_ERROR
        (
            host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR),
            host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_OK),
            "",
            common_pb2.VERDICT_SYSTEM_ERROR,
            0.0,
            common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
        ),
    ],
)
def test_run_interactive_verdict_precedence(
    tmp_path: Path,
    sol_res: host_service_pb2.ProcessResult,
    inter_res: host_service_pb2.ProcessResult,
    inter_err: str,
    want_verdict: int,
    want_ratio: float,
    want_err: int,
) -> None:
    fake = FakeHostService()
    err_path = tmp_path / "interactor.err"

    def _run_group(_tok: str, req: host_service_pb2.RunProcessGroupRequest):
        assert req.clock_limit_ms == 5000
        assert len(req.pipe_mappings) == 2
        err_path.write_text(inter_err, encoding="utf-8")
        return host_service_pb2.RunProcessGroupResponse(results=[sol_res, inter_res])

    fake.on_run_process_group = _run_group

    outcome = run_interactive(
        fake,
        "tok-inter",
        host_service_pb2.ProcessSpec(name="solution", argv=["./sol"]),
        host_service_pb2.ProcessSpec(
            name="interactor", argv=["./interactor"], stderr_path=str(err_path)
        ),
        clock_limit_ms=5000,
    )
    assert outcome.verdict == want_verdict
    assert outcome.score_ratio == pytest.approx(want_ratio)
    assert outcome.error_code == want_err
    fake.assert_no_concurrency_violations()


def test_run_interactive_requires_positive_clock_limit() -> None:
    fake = FakeHostService()
    with pytest.raises(ValueError, match="clock_limit_ms"):
        run_interactive(
            fake,
            "tok-inter",
            host_service_pb2.ProcessSpec(name="solution", argv=["./sol"]),
            host_service_pb2.ProcessSpec(name="interactor", argv=["./interactor"]),
            clock_limit_ms=0,
        )


def test_run_with_checker_config_error_edge_cases(tmp_path: Path) -> None:
    fake = FakeHostService()

    missing_exp = run_with_checker(
        fake,
        "tok-cfg",
        host_service_pb2.ProcessSpec(name="sol", argv=["./sol"]),
        checker=CheckerConfig(mode="token_ignore_ws"),
        expected_output_path=str(tmp_path / "does_not_exist.ans"),
    )
    assert missing_exp.verdict == common_pb2.VERDICT_SYSTEM_ERROR
    assert missing_exp.error_code == common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID

    missing_spj = run_with_checker(
        fake,
        "tok-cfg",
        host_service_pb2.ProcessSpec(name="sol", argv=["./sol"]),
        checker=CheckerConfig(mode="custom_testlib", checker_spec=None),
    )
    assert missing_spj.verdict == common_pb2.VERDICT_SYSTEM_ERROR
    assert missing_spj.error_code == common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID

    bad_mode = run_with_checker(
        fake,
        "tok-cfg",
        host_service_pb2.ProcessSpec(name="sol", argv=["./sol"]),
        checker=CheckerConfig(mode="unknown_mode"),
        expected_output=b"ok",
    )
    assert bad_mode.verdict == common_pb2.VERDICT_SYSTEM_ERROR
    assert bad_mode.error_code == common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID


def test_run_interactive_user_ole_and_interactor_only_tle() -> None:
    fake = FakeHostService()

    fake.on_run_process_group = lambda _tok, _req: host_service_pb2.RunProcessGroupResponse(
        results=[
            host_service_pb2.ProcessResult(
                name="solution",
                status=host_service_pb2.PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED,
                ole=True,
                exit_order=1,
            ),
            host_service_pb2.ProcessResult(
                name="interactor",
                status=host_service_pb2.PROCESS_STATUS_OK,
                exit_order=2,
            ),
        ]
    )
    ole_out = run_interactive(
        fake,
        "tok-ole",
        host_service_pb2.ProcessSpec(name="solution", argv=["./sol"]),
        host_service_pb2.ProcessSpec(name="interactor", argv=["./interactor"]),
        clock_limit_ms=5000,
    )
    assert ole_out.verdict == common_pb2.VERDICT_OUTPUT_LIMIT_EXCEEDED

    fake.on_run_process_group = lambda _tok, _req: host_service_pb2.RunProcessGroupResponse(
        results=[
            host_service_pb2.ProcessResult(
                name="solution",
                status=host_service_pb2.PROCESS_STATUS_OK,
                exit_code=0,
                exit_order=1,
            ),
            host_service_pb2.ProcessResult(
                name="interactor",
                status=host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED,
                exit_order=2,
            ),
        ]
    )
    inter_tle = run_interactive(
        fake,
        "tok-itle",
        host_service_pb2.ProcessSpec(name="solution", argv=["./sol"]),
        host_service_pb2.ProcessSpec(name="interactor", argv=["./interactor"]),
        clock_limit_ms=5000,
    )
    assert inter_tle.verdict == common_pb2.VERDICT_SYSTEM_ERROR
    assert inter_tle.error_code == common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED


def test_run_interactive_clears_stdio_paths_for_piped_fds() -> None:
    fake = FakeHostService()
    seen: dict[str, host_service_pb2.RunProcessGroupRequest] = {}

    def _run_group(_tok: str, req: host_service_pb2.RunProcessGroupRequest):
        seen["req"] = req
        return host_service_pb2.RunProcessGroupResponse(
            results=[
                host_service_pb2.ProcessResult(name="solution", status=host_service_pb2.PROCESS_STATUS_OK, exit_order=1),
                host_service_pb2.ProcessResult(name="interactor", status=host_service_pb2.PROCESS_STATUS_OK, exit_order=2),
            ]
        )

    fake.on_run_process_group = _run_group
    sol = host_service_pb2.ProcessSpec(name="solution", argv=["./sol"], stdin_path="/x/in", stdout_path="/x/out")
    inter = host_service_pb2.ProcessSpec(name="interactor", argv=["./i"], stdin_path="/x/in2", stdout_path="/x/out2")
    outcome = run_interactive(fake, "tok", sol, inter, clock_limit_ms=5000)
    assert outcome.verdict == common_pb2.VERDICT_ACCEPTED
    for p in seen["req"].processes:
        assert p.stdin_path == ""
        assert p.stdout_path == ""
    # Caller specs are not mutated.
    assert sol.stdin_path == "/x/in"
