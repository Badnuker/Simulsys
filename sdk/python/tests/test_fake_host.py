"""Tests for offline Python FakeHostService."""

from __future__ import annotations

import hashlib
import threading
from concurrent import futures
from pathlib import Path

import grpc
import pytest

from simulsys.v1 import common_pb2, host_service_pb2, host_service_pb2_grpc
from simulsys_sdk import (
    FakeHostService,
    HostServiceError,
    dial_host_service,
)


def test_fake_host_file_handles_process_stubs_artifacts_and_single_concurrency(
    tmp_path: Path,
) -> None:
    fake = FakeHostService()

    # 1. StageFile + FileHandle lifecycle & cross-task isolation.
    src_file = tmp_path / "solution.bin"
    payload = b"compiled-binary-bytes"
    src_file.write_bytes(payload)

    fh = fake.stage_file("task-1", str(src_file))
    assert fh
    assert fake.active_file_handles("task-1") == [fh]

    # Using task-1's handle from task-2 MUST fail with PERMISSION_DENIED.
    with pytest.raises(HostServiceError) as exc_info:
        fake.run_process(
            "task-2",
            host_service_pb2.ProcessSpec(
                name="run",
                argv=["./a.out"],
                file_handles={"a.out": fh},
            ),
        )
    assert exc_info.value.code == grpc.StatusCode.PERMISSION_DENIED

    # 2. Process stubbing + copy_out_cached handle registration.
    def _stub_run(task_token: str, spec: host_service_pb2.ProcessSpec):
        return host_service_pb2.ProcessResult(
            name=spec.name,
            status=host_service_pb2.PROCESS_STATUS_OK,
            exit_code=0,
            cpu_time_ms=42,
            clock_time_ms=55,
            memory_peak_kb=16384,
        )

    fake.on_run_process = _stub_run
    res = fake.run_process(
        "task-1",
        host_service_pb2.ProcessSpec(
            name="compile",
            argv=["g++", "main.cpp"],
            copy_out_cached=["a.out"],
            copy_in={"prev.bin": host_service_pb2.CopyInSource(file_handle=fh)},
        ),
    )
    assert res.cpu_time_ms == 42
    assert res.memory_peak_kb == 16384
    cached_handle = res.cached_file_handles["a.out"]
    assert cached_handle
    assert len(fake.active_file_handles("task-1")) == 2
    assert len(fake.process_calls()) == 1

    # 3. RunProcessGroup stubbing with exit_order.
    def _stub_group(task_token: str, req: host_service_pb2.RunProcessGroupRequest):
        return host_service_pb2.RunProcessGroupResponse(
            results=[
                host_service_pb2.ProcessResult(
                    name="solution",
                    status=host_service_pb2.PROCESS_STATUS_OK,
                    exit_order=1,
                    cpu_time_ms=10,
                ),
                host_service_pb2.ProcessResult(
                    name="interactor",
                    status=host_service_pb2.PROCESS_STATUS_OK,
                    exit_order=2,
                    cpu_time_ms=8,
                ),
            ]
        )

    fake.on_run_process_group = _stub_group
    grp_resp = fake.run_process_group(
        "task-1",
        host_service_pb2.RunProcessGroupRequest(
            processes=[
                host_service_pb2.ProcessSpec(name="solution", argv=["./sol"]),
                host_service_pb2.ProcessSpec(name="interactor", argv=["./interactor"]),
            ],
            pipe_mappings=[
                host_service_pb2.PipeMapping(
                    from_process="solution", from_fd=1, to_process="interactor", to_fd=0
                ),
                host_service_pb2.PipeMapping(
                    from_process="interactor", from_fd=1, to_process="solution", to_fd=0
                ),
            ],
            clock_limit_ms=5000,
        ),
    )
    assert [r.exit_order for r in grp_resp.results] == [1, 2]
    assert len(fake.process_group_calls()) == 1

    # 4. ExportArtifact from source_path and file_handle with SHA-256 verification.
    art_ref = fake.export_artifact(
        "task-1",
        host_service_pb2.ExportArtifactRequest(
            name="binary",
            source_path=str(src_file),
            kind=common_pb2.ARTIFACT_KIND_BLOB,
            purpose=common_pb2.ARTIFACT_PURPOSE_INTERMEDIATE,
            visibility=common_pb2.VISIBILITY_HIDDEN,
            media_type="application/octet-stream",
        ),
    )
    want_sha = hashlib.sha256(payload).hexdigest()
    assert art_ref.sha256 == want_sha
    assert art_ref.size_bytes == len(payload)

    fh_art_ref = fake.export_artifact(
        "task-1",
        host_service_pb2.ExportArtifactRequest(
            name="cached-bin",
            file_handle=cached_handle,
            kind=common_pb2.ARTIFACT_KIND_BLOB,
            purpose=common_pb2.ARTIFACT_PURPOSE_INTERMEDIATE,
            visibility=common_pb2.VISIBILITY_HIDDEN,
        ),
    )
    assert fh_art_ref.size_bytes == len(b"cached:a.out")
    captured = fake.exported_artifacts("task-1")
    assert len(captured) == 2
    assert captured[0].content == payload
    assert captured[1].content == b"cached:a.out"

    # 5. Single-concurrency-source violation assertion (ADR-0005).
    started = threading.Event()
    release = threading.Event()

    def _blocking_run(task_token: str, spec: host_service_pb2.ProcessSpec):
        if task_token == "task-1" and spec.name == "first":
            started.set()
            release.wait(timeout=5.0)
        return host_service_pb2.ProcessResult(
            name=spec.name, status=host_service_pb2.PROCESS_STATUS_OK
        )

    fake.on_run_process = _blocking_run
    worker_err: list[BaseException] = []

    def _worker() -> None:
        try:
            fake.run_process("task-1", host_service_pb2.ProcessSpec(name="first"))
        except BaseException as exc:  # pragma: no cover
            worker_err.append(exc)

    t = threading.Thread(target=_worker, daemon=True)
    t.start()
    assert started.wait(timeout=3.0)

    # Concurrent ReportProgress on same task_token MUST succeed.
    fake.report_progress("task-1", 1, 5, b"running")
    assert len(fake.progress_reports("task-1")) == 1

    # Concurrent RunProcess on DISTINCT task_token MUST succeed.
    other_res = fake.run_process("task-2", host_service_pb2.ProcessSpec(name="other"))
    assert other_res.status == host_service_pb2.PROCESS_STATUS_OK

    # Concurrent RunProcess on SAME task_token MUST fail with FAILED_PRECONDITION.
    with pytest.raises(HostServiceError) as conc_err:
        fake.run_process("task-1", host_service_pb2.ProcessSpec(name="second"))
    assert conc_err.value.code == grpc.StatusCode.FAILED_PRECONDITION
    assert fake.concurrency_violations() == 1
    with pytest.raises(AssertionError):
        fake.assert_no_concurrency_violations()

    release.set()
    t.join(timeout=3.0)
    assert not worker_err

    # 6. ReleaseTask cleans up handles and invalidates further use.
    fake.release_task("task-1")
    assert fake.active_file_handles("task-1") == []
    with pytest.raises(HostServiceError) as rel_err:
        fake.run_process(
            "task-1",
            host_service_pb2.ProcessSpec(
                name="after-release",
                file_handles={"a.out": fh},
            ),
        )
    assert rel_err.value.code == grpc.StatusCode.NOT_FOUND


def test_fake_host_mounted_as_grpc_servicer() -> None:
    fake = FakeHostService()
    srv = grpc.server(futures.ThreadPoolExecutor(max_workers=4))
    host_service_pb2_grpc.add_HostServiceServicer_to_server(fake.grpc_servicer(), srv)
    port = srv.add_insecure_port("127.0.0.1:0")
    srv.start()

    try:
        with dial_host_service(f"127.0.0.1:{port}") as client:
            res = client.run_process(
                "tok-grpc", host_service_pb2.ProcessSpec(name="ping", argv=["echo"])
            )
            assert res.status == host_service_pb2.PROCESS_STATUS_OK

            with pytest.raises(grpc.RpcError) as rpc_err:
                client.run_process(
                    "tok-grpc",
                    host_service_pb2.ProcessSpec(
                        name="bad-fh",
                        file_handles={"x": "fh-nonexistent"},
                    ),
                )
            assert rpc_err.value.code() == grpc.StatusCode.NOT_FOUND
    finally:
        srv.stop(grace=0.5)
