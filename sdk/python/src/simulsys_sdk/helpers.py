"""High-level OI helpers symmetric with Go SDK: batch_cases, run_with_checker, run_interactive."""

from __future__ import annotations

from dataclasses import dataclass
import math
import os
import re
from typing import Any, Mapping, Optional, Sequence

from simulsys.v1 import common_pb2, host_service_pb2
from simulsys_sdk.host_client import HostClient

_SIGPIPE = 13
_TESTLIB_POINTS_RE = re.compile(
    r"\bpoints\s+([+-]?(?:\d+(?:\.\d*)?|\.\d+)(?:[eE][+-]?\d+)?)",
    re.IGNORECASE,
)

VERDICT_NAMES: dict[int, str] = {
    common_pb2.VERDICT_UNSPECIFIED: "Unspecified",
    common_pb2.VERDICT_ACCEPTED: "Accepted",
    common_pb2.VERDICT_PARTIAL: "Partial",
    common_pb2.VERDICT_WRONG_ANSWER: "WrongAnswer",
    common_pb2.VERDICT_COMPILE_ERROR: "CompileError",
    common_pb2.VERDICT_TIME_LIMIT_EXCEEDED: "TimeLimitExceeded",
    common_pb2.VERDICT_MEMORY_LIMIT_EXCEEDED: "MemoryLimitExceeded",
    common_pb2.VERDICT_OUTPUT_LIMIT_EXCEEDED: "OutputLimitExceeded",
    common_pb2.VERDICT_RUNTIME_ERROR: "RuntimeError",
    common_pb2.VERDICT_SYSTEM_ERROR: "SystemError",
    common_pb2.VERDICT_SKIPPED: "Skipped",
    common_pb2.VERDICT_GRADED: "Graded",
}


def verdict_name(verdict: int) -> str:
    """Return the canonical GradeReport string name for a protobuf Verdict enum value."""
    return VERDICT_NAMES.get(verdict, "SystemError")


# --- BatchCases ---


@dataclass
class CaseBatch:
    """One balanced Stage Unit batch produced by batch_cases."""

    unit_id: str
    subtask_id: str
    batch_index: int
    total_batches: int
    cases: list[Any]
    fail_fast: bool
    fail_fast_group: str

    @property
    def payload(self) -> dict[str, Any]:
        """Return the canonical unit_payload dict for this batch."""
        return {
            "subtask_id": self.subtask_id,
            "batch_index": self.batch_index,
            "total_batches": self.total_batches,
            "fail_fast": self.fail_fast,
            "cases": list(self.cases),
        }

    def to_stage_unit(
        self,
        *,
        execution_class: str = "isolated_single",
        resource_budget: Optional[Mapping[str, Any]] = None,
        required_capabilities: Optional[Sequence[str]] = None,
        input_artifacts: Optional[Mapping[str, Mapping[str, Any]]] = None,
        output_slots: Optional[Sequence[str]] = None,
    ) -> dict[str, Any]:
        """Build a StageUnitSpec-compatible dictionary ready for ExecutionPlan JSON."""
        unit: dict[str, Any] = {
            "unit_id": self.unit_id,
            "execution_class": execution_class,
            "unit_payload": self.payload,
        }
        if resource_budget:
            unit["resource_budget"] = dict(resource_budget)
        if required_capabilities:
            unit["required_capabilities"] = list(required_capabilities)
        if input_artifacts:
            unit["input_artifacts"] = {k: dict(v) for k, v in input_artifacts.items()}
        if output_slots:
            unit["output_slots"] = list(output_slots)
        if self.fail_fast_group:
            unit["fail_fast_group"] = self.fail_fast_group
        return unit


def batch_cases(
    cases: Sequence[Any],
    *,
    batch_size: int = 4,
    subtask_id: str = "default",
    stage_id: str = "",
    fail_fast: bool = False,
    fail_fast_group: str = "",
) -> list[CaseBatch]:
    """Split cases into balanced Stage Unit batches with consistent fail_fast_group IDs."""
    if batch_size < 1:
        raise ValueError(f"simulsys_sdk: batch_size must be >= 1, got {batch_size}")
    total = len(cases)
    if total == 0:
        return []

    sub_key = (subtask_id or "default").strip() or "default"
    ff_group = ""
    if fail_fast:
        if fail_fast_group.strip():
            ff_group = fail_fast_group.strip()
        elif stage_id.strip():
            ff_group = f"ff:{stage_id.strip()}:{sub_key}"
        else:
            ff_group = f"ff:{sub_key}"

    num_batches = math.ceil(total / batch_size)
    base_size, remainder = divmod(total, num_batches)

    batches: list[CaseBatch] = []
    offset = 0
    for idx in range(num_batches):
        size = base_size + (1 if idx < remainder else 0)
        slice_cases = list(cases[offset : offset + size])
        offset += size
        batches.append(
            CaseBatch(
                unit_id=f"{sub_key}_b{idx + 1}",
                subtask_id=sub_key,
                batch_index=idx,
                total_batches=num_batches,
                cases=slice_cases,
                fail_fast=fail_fast,
                fail_fast_group=ff_group,
            )
        )
    return batches


# --- Built-in Comparators & testlib.h Result Parsing ---


def _as_bytes(data: bytes | str) -> bytes:
    if isinstance(data, bytes):
        return data
    return data.encode("utf-8")


def _as_text(data: bytes | str) -> str:
    if isinstance(data, str):
        return data
    return data.decode("utf-8", errors="replace")


def compare_token_ignore_ws(actual: bytes | str, expected: bytes | str) -> bool:
    """Compare outputs by whitespace-separated tokens (ignoring trailing whitespace/blank lines)."""
    return _as_bytes(actual).split() == _as_bytes(expected).split()


def compare_strict_bytes(actual: bytes | str, expected: bytes | str) -> bool:
    """Compare outputs strictly byte-for-byte."""
    return _as_bytes(actual) == _as_bytes(expected)


def compare_float_tolerance(
    actual: bytes | str,
    expected: bytes | str,
    *,
    abs_tol: float = 1e-6,
    rel_tol: float = 1e-6,
) -> bool:
    """Compare token-by-token, using abs_tol/rel_tol for finite floats and exact match otherwise."""
    actual_tokens = _as_text(actual).split()
    expected_tokens = _as_text(expected).split()
    if len(actual_tokens) != len(expected_tokens):
        return False

    for a_tok, e_tok in zip(actual_tokens, expected_tokens):
        try:
            e_val = float(e_tok)
        except ValueError:
            if a_tok != e_tok:
                return False
            continue

        try:
            a_val = float(a_tok)
        except ValueError:
            return False

        if not math.isfinite(a_val) or not math.isfinite(e_val):
            return False
        diff = abs(a_val - e_val)
        limit = max(abs_tol, rel_tol * abs(e_val))
        if diff > limit:
            return False
    return True


@dataclass
class CheckerConfig:
    """Configuration for run_with_checker (built-in or custom_testlib SPJ)."""

    mode: str = "token_ignore_ws"
    abs_tol: float = 1e-6
    rel_tol: float = 1e-6
    checker_spec: Optional[host_service_pb2.ProcessSpec] = None
    checker_stderr_path: str = ""
    max_points: float = 1.0


@dataclass
class JudgeOutcome:
    """Normalized verdict, score ratio, diagnostics, and error classification."""

    verdict: int
    score_ratio: float = 0.0
    parsed_points: Optional[float] = None
    message: str = ""
    error_code: int = common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED
    user_result: Optional[host_service_pb2.ProcessResult] = None
    checker_result: Optional[host_service_pb2.ProcessResult] = None

    @property
    def verdict_name(self) -> str:
        return verdict_name(self.verdict)


def _read_optional_text(path: str, fallback: str = "") -> str:
    if path and os.path.isfile(path):
        try:
            with open(path, "rb") as f:
                return f.read(64 * 1024).decode("utf-8", errors="replace").strip()
        except OSError:
            pass
    return (fallback or "").strip()


def _clone_spec(spec: host_service_pb2.ProcessSpec) -> host_service_pb2.ProcessSpec:
    copied = host_service_pb2.ProcessSpec()
    copied.CopyFrom(spec)
    return copied


def _classify_user_process(
    res: host_service_pb2.ProcessResult,
) -> Optional[JudgeOutcome]:
    """Return a terminal JudgeOutcome if user execution did not complete cleanly, else None."""
    st = res.status
    if st == host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_SYSTEM_ERROR,
            score_ratio=0.0,
            message=res.error_message or "sandbox internal error",
            error_code=common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
            user_result=res,
        )
    if res.oom_killed or st == host_service_pb2.PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_MEMORY_LIMIT_EXCEEDED,
            score_ratio=0.0,
            message=res.error_message or "memory limit exceeded",
            user_result=res,
        )
    if st == host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_TIME_LIMIT_EXCEEDED,
            score_ratio=0.0,
            message=res.error_message or "time limit exceeded",
            user_result=res,
        )
    if res.ole or st == host_service_pb2.PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_OUTPUT_LIMIT_EXCEEDED,
            score_ratio=0.0,
            message=res.error_message or "output limit exceeded",
            user_result=res,
        )
    if (
        st
        in (
            host_service_pb2.PROCESS_STATUS_RUNTIME_ERROR,
            host_service_pb2.PROCESS_STATUS_NONZERO_EXIT,
            host_service_pb2.PROCESS_STATUS_SIGNALED,
            host_service_pb2.PROCESS_STATUS_DANGEROUS_SYSCALL,
        )
        or res.exit_code != 0
        or res.signal != 0
    ):
        detail = res.error_message
        if not detail:
            if res.signal:
                detail = f"terminated by signal {res.signal}"
            else:
                detail = f"exited with code {res.exit_code}"
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_RUNTIME_ERROR,
            score_ratio=0.0,
            message=detail,
            user_result=res,
        )
    return None


def parse_testlib_result(
    result: host_service_pb2.ProcessResult,
    message: str = "",
    *,
    max_points: float = 1.0,
    user_result: Optional[host_service_pb2.ProcessResult] = None,
) -> JudgeOutcome:
    """Interpret a testlib.h checker/interactor ProcessResult and stderr message."""
    msg = (message or result.error_message or "").strip()
    st = result.status

    if st == host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_SYSTEM_ERROR,
            score_ratio=0.0,
            message=msg or "sandbox internal error running testlib binary",
            error_code=common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
            user_result=user_result,
            checker_result=result,
        )

    if st not in (
        host_service_pb2.PROCESS_STATUS_OK,
        host_service_pb2.PROCESS_STATUS_NONZERO_EXIT,
    ) or result.signal != 0:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_SYSTEM_ERROR,
            score_ratio=0.0,
            message=msg or f"testlib binary terminated abnormally (status={st}, signal={result.signal})",
            error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
            user_result=user_result,
            checker_result=result,
        )

    code = result.exit_code
    if code == 0 and st == host_service_pb2.PROCESS_STATUS_OK:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_ACCEPTED,
            score_ratio=1.0,
            message=msg,
            user_result=user_result,
            checker_result=result,
        )
    if code in (1, 2):
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_WRONG_ANSWER,
            score_ratio=0.0,
            message=msg,
            user_result=user_result,
            checker_result=result,
        )
    if code == 7:
        match = _TESTLIB_POINTS_RE.search(msg)
        if not match:
            return JudgeOutcome(
                verdict=common_pb2.VERDICT_SYSTEM_ERROR,
                score_ratio=0.0,
                message=f"testlib exit code 7 missing 'points <p>' in message: {msg!r}",
                error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                user_result=user_result,
                checker_result=result,
            )
        raw_points = float(match.group(1))
        denom = max_points if max_points > 0 else 1.0
        if not math.isfinite(raw_points) or raw_points < 0.0 or raw_points > denom:
            return JudgeOutcome(
                verdict=common_pb2.VERDICT_SYSTEM_ERROR,
                score_ratio=0.0,
                message=f"testlib exit code 7 invalid points value: {raw_points!r}",
                error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                user_result=user_result,
                checker_result=result,
            )
        ratio = raw_points / denom
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_PARTIAL,
            score_ratio=ratio,
            parsed_points=raw_points,
            message=msg,
            user_result=user_result,
            checker_result=result,
        )
    if code == 3:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_SYSTEM_ERROR,
            score_ratio=0.0,
            message=msg or "testlib reported FAIL (exit code 3)",
            error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
            user_result=user_result,
            checker_result=result,
        )
    return JudgeOutcome(
        verdict=common_pb2.VERDICT_SYSTEM_ERROR,
        score_ratio=0.0,
        message=msg or f"unexpected testlib exit code {code}",
        error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
        user_result=user_result,
        checker_result=result,
    )


def run_with_checker(
    host: HostClient,
    task_token: str,
    user_spec: host_service_pb2.ProcessSpec,
    *,
    checker: CheckerConfig,
    expected_output: bytes | str | None = None,
    expected_output_path: str = "",
    actual_output: bytes | str | None = None,
    actual_output_path: str = "",
    timeout: Optional[float] = None,
) -> JudgeOutcome:
    """Execute a user solution via HostClient and judge output with a built-in or testlib.h checker."""
    user_res = host.run_process(task_token, user_spec, timeout=timeout)
    early = _classify_user_process(user_res)
    if early is not None:
        return early

    mode = (checker.mode or "token_ignore_ws").strip()
    if mode in ("token_ignore_ws", "strict_bytes", "float_tolerance"):
        if expected_output is not None:
            exp_bytes = _as_bytes(expected_output)
        elif expected_output_path and os.path.isfile(expected_output_path):
            with open(expected_output_path, "rb") as f:
                exp_bytes = f.read()
        else:
            return JudgeOutcome(
                verdict=common_pb2.VERDICT_SYSTEM_ERROR,
                score_ratio=0.0,
                message=f"expected answer file not found: {expected_output_path!r}",
                error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                user_result=user_res,
            )

        if actual_output is not None:
            act_bytes = _as_bytes(actual_output)
        else:
            out_path = actual_output_path or user_spec.stdout_path
            if out_path and os.path.isfile(out_path):
                with open(out_path, "rb") as f:
                    act_bytes = f.read()
            else:
                act_bytes = b""

        if mode == "token_ignore_ws":
            ok = compare_token_ignore_ws(act_bytes, exp_bytes)
        elif mode == "strict_bytes":
            ok = compare_strict_bytes(act_bytes, exp_bytes)
        else:
            ok = compare_float_tolerance(
                act_bytes,
                exp_bytes,
                abs_tol=checker.abs_tol,
                rel_tol=checker.rel_tol,
            )
        if ok:
            return JudgeOutcome(
                verdict=common_pb2.VERDICT_ACCEPTED,
                score_ratio=1.0,
                message="ok",
                user_result=user_res,
            )
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_WRONG_ANSWER,
            score_ratio=0.0,
            message="wrong answer",
            user_result=user_res,
        )

    if mode == "custom_testlib":
        if checker.checker_spec is None:
            return JudgeOutcome(
                verdict=common_pb2.VERDICT_SYSTEM_ERROR,
                score_ratio=0.0,
                message="custom_testlib checker requires checker_spec",
                error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
                user_result=user_res,
            )
        chk_res = host.run_process(task_token, checker.checker_spec, timeout=timeout)
        stderr_path = checker.checker_stderr_path or checker.checker_spec.stderr_path
        msg = _read_optional_text(stderr_path, chk_res.error_message)
        return parse_testlib_result(
            chk_res,
            msg,
            max_points=checker.max_points,
            user_result=user_res,
        )

    return JudgeOutcome(
        verdict=common_pb2.VERDICT_SYSTEM_ERROR,
        score_ratio=0.0,
        message=f"unsupported checker mode: {mode!r}",
        error_code=common_pb2.PLUGIN_ERROR_CODE_PROBLEM_CONFIG_INVALID,
        user_result=user_res,
    )


# --- RunInteractive ---


def _is_sigpipe(res: host_service_pb2.ProcessResult) -> bool:
    return res.signal == _SIGPIPE or res.exit_code == 128 + _SIGPIPE


def _is_abnormal_user_exit(res: host_service_pb2.ProcessResult) -> bool:
    return (
        res.status
        in (
            host_service_pb2.PROCESS_STATUS_RUNTIME_ERROR,
            host_service_pb2.PROCESS_STATUS_NONZERO_EXIT,
            host_service_pb2.PROCESS_STATUS_SIGNALED,
            host_service_pb2.PROCESS_STATUS_DANGEROUS_SYSCALL,
        )
        or res.exit_code != 0
        or res.signal != 0
    )


def _is_valid_testlib_verdict(res: host_service_pb2.ProcessResult) -> bool:
    return (
        res.status
        in (
            host_service_pb2.PROCESS_STATUS_OK,
            host_service_pb2.PROCESS_STATUS_NONZERO_EXIT,
        )
        and res.signal == 0
        and res.exit_code in (0, 1, 2, 7)
    )


def run_interactive(
    host: HostClient,
    task_token: str,
    solution_spec: host_service_pb2.ProcessSpec,
    interactor_spec: host_service_pb2.ProcessSpec,
    *,
    clock_limit_ms: int,
    grace_period_ms: int = 2000,
    pipe_mappings: Optional[Sequence[host_service_pb2.PipeMapping]] = None,
    interactor_stderr_path: str = "",
    max_points: float = 1.0,
    timeout: Optional[float] = None,
) -> JudgeOutcome:
    """Execute a 2-process interactive test case via RunProcessGroup with canonical exit_order precedence."""
    if clock_limit_ms <= 0:
        raise ValueError(f"simulsys_sdk: clock_limit_ms must be > 0, got {clock_limit_ms}")

    sol = _clone_spec(solution_spec)
    inter = _clone_spec(interactor_spec)
    if not sol.name:
        sol.name = "solution"
    if not inter.name:
        inter.name = "interactor"
    if sol.name == inter.name:
        raise ValueError(f"simulsys_sdk: solution and interactor names must differ ({sol.name!r})")

    if pipe_mappings is None:
        pipes = [
            host_service_pb2.PipeMapping(
                from_process=sol.name, from_fd=1, to_process=inter.name, to_fd=0
            ),
            host_service_pb2.PipeMapping(
                from_process=inter.name, from_fd=1, to_process=sol.name, to_fd=0
            ),
        ]
    else:
        pipes = list(pipe_mappings)

    # Piped FDs 0/1 must not coexist with stdin_path/stdout_path (Broker rejects otherwise).
    for spec in (sol, inter):
        for pm in pipes:
            if pm.from_process == spec.name and pm.from_fd == 1:
                spec.stdout_path = ""
            if pm.to_process == spec.name and pm.to_fd == 0:
                spec.stdin_path = ""
            if pm.from_process == spec.name and pm.from_fd == 0:
                spec.stdin_path = ""
            if pm.to_process == spec.name and pm.to_fd == 1:
                spec.stdout_path = ""

    req = host_service_pb2.RunProcessGroupRequest(
        task_token=task_token,
        processes=[sol, inter],
        pipe_mappings=pipes,
        clock_limit_ms=clock_limit_ms,
        grace_period_ms=grace_period_ms,
    )
    resp = host.run_process_group(task_token, req, timeout=timeout)
    if len(resp.results) < 2:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_SYSTEM_ERROR,
            score_ratio=0.0,
            message=f"RunProcessGroup returned {len(resp.results)} results, expected 2",
            error_code=common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
        )

    by_name = {r.name: r for r in resp.results if r.name}
    user_res = by_name.get(sol.name, resp.results[0])
    inter_res = by_name.get(inter.name, resp.results[1])

    # 1. Infrastructure internal error takes highest precedence.
    if (
        user_res.status == host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR
        or inter_res.status == host_service_pb2.PROCESS_STATUS_INTERNAL_ERROR
    ):
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_SYSTEM_ERROR,
            score_ratio=0.0,
            message=user_res.error_message or inter_res.error_message or "sandbox internal error",
            error_code=common_pb2.PLUGIN_ERROR_CODE_TRANSIENT_INFRA_ERROR,
            user_result=user_res,
            checker_result=inter_res,
        )

    # 2. User OOM / MLE.
    if user_res.oom_killed or user_res.status == host_service_pb2.PROCESS_STATUS_MEMORY_LIMIT_EXCEEDED:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_MEMORY_LIMIT_EXCEEDED,
            score_ratio=0.0,
            message=user_res.error_message or "memory limit exceeded",
            user_result=user_res,
            checker_result=inter_res,
        )

    # 3. User OLE (takes precedence over TLE, matching Go SDK).
    if user_res.ole or user_res.status == host_service_pb2.PROCESS_STATUS_OUTPUT_LIMIT_EXCEEDED:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_OUTPUT_LIMIT_EXCEEDED,
            score_ratio=0.0,
            message=user_res.error_message or "output limit exceeded",
            user_result=user_res,
            checker_result=inter_res,
        )

    # 4. User TLE, or mutual deadlock where only the interactor is reported TLE
    #    while the user ran up to clock_limit_ms.
    if user_res.status == host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_TIME_LIMIT_EXCEEDED,
            score_ratio=0.0,
            message=user_res.error_message or "time limit exceeded",
            user_result=user_res,
            checker_result=inter_res,
        )
    if (
        inter_res.status == host_service_pb2.PROCESS_STATUS_TIME_LIMIT_EXCEEDED
        and clock_limit_ms > 0
        and user_res.clock_time_ms >= clock_limit_ms
    ):
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_TIME_LIMIT_EXCEEDED,
            score_ratio=0.0,
            message="interactive clock limit exceeded (deadlock)",
            user_result=user_res,
            checker_result=inter_res,
        )

    # 5. User abnormal exit vs interactor exit_order / SIGPIPE disambiguation.
    if _is_abnormal_user_exit(user_res):
        user_exited_first = user_res.exit_order > 0 and (
            inter_res.exit_order == 0 or user_res.exit_order < inter_res.exit_order
        )
        inter_exited_first = inter_res.exit_order > 0 and (
            user_res.exit_order == 0 or inter_res.exit_order < user_res.exit_order
        )

        # Preserve interactor verdict ONLY when interactor exited strictly first with a valid
        # testlib verdict AND user either received SIGPIPE or failed after interactor rejected it.
        preserve_interactor = (
            inter_exited_first
            and _is_valid_testlib_verdict(inter_res)
            and (_is_sigpipe(user_res) or inter_res.exit_code in (1, 2, 7))
        )
        if user_exited_first or not preserve_interactor:
            detail = user_res.error_message
            if not detail:
                if user_res.signal:
                    detail = f"solution terminated by signal {user_res.signal}"
                else:
                    detail = f"solution exited with code {user_res.exit_code}"
            return JudgeOutcome(
                verdict=common_pb2.VERDICT_RUNTIME_ERROR,
                score_ratio=0.0,
                message=detail,
                user_result=user_res,
                checker_result=inter_res,
            )

    # 5b. User exited 0 early before the interactor finished, so the interactor hit
    #     SIGPIPE -> WrongAnswer (never SystemError).
    user_exited_first_ok = (
        user_res.status == host_service_pb2.PROCESS_STATUS_OK
        and not _is_abnormal_user_exit(user_res)
        and user_res.exit_order > 0
        and (inter_res.exit_order == 0 or user_res.exit_order < inter_res.exit_order)
    )
    inter_sigpipe = (
        inter_res.status == host_service_pb2.PROCESS_STATUS_SIGNALED and _is_sigpipe(inter_res)
    )
    if user_exited_first_ok and inter_sigpipe:
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_WRONG_ANSWER,
            score_ratio=0.0,
            message="solution exited prematurely before completing interaction protocol",
            user_result=user_res,
            checker_result=inter_res,
        )

    # 6. Interactor testlib verdict (0=AC, 1/2=WA, 7=Partial, 3=PROBLEM_CONFIG_INVALID);
    #    unexpected interactor crash -> SystemError (non-config, non-transient), mirroring Go SDK.
    stderr_path = interactor_stderr_path or inter.stderr_path
    msg = _read_optional_text(stderr_path, inter_res.error_message)
    if (
        inter_res.status
        not in (
            host_service_pb2.PROCESS_STATUS_OK,
            host_service_pb2.PROCESS_STATUS_NONZERO_EXIT,
        )
        or inter_res.signal != 0
    ):
        crash = (
            f"interactor crashed unexpectedly (status={inter_res.status}, signal={inter_res.signal})"
        )
        return JudgeOutcome(
            verdict=common_pb2.VERDICT_SYSTEM_ERROR,
            score_ratio=0.0,
            message=f"{crash}: {msg}" if msg else crash,
            error_code=common_pb2.PLUGIN_ERROR_CODE_UNSPECIFIED,
            user_result=user_res,
            checker_result=inter_res,
        )
    return parse_testlib_result(
        inter_res,
        msg,
        max_points=max_points,
        user_result=user_res,
    )
