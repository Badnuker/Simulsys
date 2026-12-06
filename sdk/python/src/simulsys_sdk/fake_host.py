"""Offline in-memory FakeHostService for sandbox-free Python Problem Plugin unit tests."""

from __future__ import annotations

from dataclasses import dataclass
import hashlib
import os
import threading
from typing import Callable, Optional

import grpc

from simulsys.v1 import common_pb2, host_service_pb2, host_service_pb2_grpc
from simulsys_sdk.host_client import HostClient, HostServiceError


@dataclass
class CapturedArtifact:
    """Records an artifact exported through FakeHostService."""

    task_token: str
    ref: common_pb2.ArtifactRef
    content: bytes
    request: host_service_pb2.ExportArtifactRequest


@dataclass
class _FakeHandle:
    task_token: str
    source_path: str
    content: bytes


def _clone_msg(msg):
    copied = type(msg)()
    copied.CopyFrom(msg)
    return copied


class _FakeHostGRPCServicer(host_service_pb2_grpc.HostServiceServicer):
    """Adapts FakeHostService to HostServiceServicer when mounted on a grpc.server."""

    def __init__(self, fake: FakeHostService) -> None:
        self._fake = fake

    def _run_or_abort(self, context, fn):
        try:
            return fn()
        except HostServiceError as exc:
            context.abort(exc.code, exc.message)

    def RunProcess(self, request, context):
        return self._run_or_abort(context, lambda: self._fake._run_process_internal(request))

    def RunProcessGroup(self, request, context):
        return self._run_or_abort(
            context, lambda: self._fake._run_process_group_internal(request)
        )

    def StageFile(self, request, context):
        return self._run_or_abort(context, lambda: self._fake._stage_file_internal(request))

    def ReportProgress(self, request, context):
        return self._run_or_abort(
            context, lambda: self._fake._report_progress_internal(request)
        )

    def ExportArtifact(self, request, context):
        return self._run_or_abort(
            context, lambda: self._fake._export_artifact_internal(request)
        )


class FakeHostService(HostClient):
    """Pure in-memory implementation of HostClient and HostServiceServicer.

    Supports process/process-group stubbing with arbitrary resource & exit_order injection,
    FileHandle lifecycle & cross-task isolation tracking, artifact capture, progress recording,
    and ADR-0005 single-concurrency-source enforcement per task_token.
    """

    def __init__(self) -> None:
        self.on_run_process: Optional[
            Callable[[str, host_service_pb2.ProcessSpec], Optional[host_service_pb2.ProcessResult]]
        ] = None
        self.on_run_process_group: Optional[
            Callable[
                [str, host_service_pb2.RunProcessGroupRequest],
                Optional[host_service_pb2.RunProcessGroupResponse],
            ]
        ] = None

        self._lock = threading.Lock()
        self._seq = 0
        self._active_exec_by_task: dict[str, int] = {}
        self._concurrency_violations = 0
        self._handles: dict[str, _FakeHandle] = {}
        self._released_handles: dict[str, str] = {}
        self._process_calls: list[host_service_pb2.RunProcessRequest] = []
        self._process_group_calls: list[host_service_pb2.RunProcessGroupRequest] = []
        self._progress_by_task: dict[str, list[host_service_pb2.ReportProgressRequest]] = {}
        self._artifacts_by_task: dict[str, list[CapturedArtifact]] = {}

    def grpc_servicer(self) -> host_service_pb2_grpc.HostServiceServicer:
        """Return a HostServiceServicer backed by this FakeHostService."""
        return _FakeHostGRPCServicer(self)

    # --- HostClient interface ---

    def run_process(
        self,
        task_token: str,
        spec: host_service_pb2.ProcessSpec,
        timeout: Optional[float] = None,
    ) -> host_service_pb2.ProcessResult:
        resp = self._run_process_internal(
            host_service_pb2.RunProcessRequest(task_token=task_token, process=spec)
        )
        return resp.result

    def run_process_group(
        self,
        task_token: str,
        req: host_service_pb2.RunProcessGroupRequest,
        timeout: Optional[float] = None,
    ) -> host_service_pb2.RunProcessGroupResponse:
        if req is None:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT, "RunProcessGroupRequest is required"
            )
        cloned = _clone_msg(req)
        cloned.task_token = task_token
        return self._run_process_group_internal(cloned)

    def stage_file(
        self,
        task_token: str,
        source_path: str,
        timeout: Optional[float] = None,
    ) -> str:
        resp = self._stage_file_internal(
            host_service_pb2.StageFileRequest(
                task_token=task_token, source_path=source_path
            )
        )
        return resp.file_handle

    def report_progress(
        self,
        task_token: str,
        completed_cases: int,
        total_cases: int,
        log_chunk: bytes = b"",
        timeout: Optional[float] = None,
    ) -> None:
        self._report_progress_internal(
            host_service_pb2.ReportProgressRequest(
                task_token=task_token,
                completed_cases=completed_cases,
                total_cases=total_cases,
                log_chunk=bytes(log_chunk),
            )
        )

    def export_artifact(
        self,
        task_token: str,
        req: host_service_pb2.ExportArtifactRequest,
        timeout: Optional[float] = None,
    ) -> common_pb2.ArtifactRef:
        if req is None:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT, "ExportArtifactRequest is required"
            )
        cloned = _clone_msg(req)
        cloned.task_token = task_token
        resp = self._export_artifact_internal(cloned)
        return resp.artifact

    # --- Internal logic ---

    def _next_seq_locked(self) -> int:
        self._seq += 1
        return self._seq

    def _acquire_exec_slot(self, task_token: str) -> None:
        if not task_token:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT, "task_token is required"
            )
        with self._lock:
            if self._active_exec_by_task.get(task_token, 0) > 0:
                self._concurrency_violations += 1
                raise HostServiceError(
                    grpc.StatusCode.FAILED_PRECONDITION,
                    f"concurrent RunProcess/RunProcessGroup on task_token {task_token!r} "
                    "violates single-concurrency-source invariant",
                )
            self._active_exec_by_task[task_token] = 1

    def _release_exec_slot(self, task_token: str) -> None:
        with self._lock:
            cur = self._active_exec_by_task.get(task_token, 0)
            if cur <= 1:
                self._active_exec_by_task.pop(task_token, None)
            else:
                self._active_exec_by_task[task_token] = cur - 1

    def _validate_spec_handles_locked(
        self, task_token: str, spec: Optional[host_service_pb2.ProcessSpec]
    ) -> None:
        if spec is None:
            return

        def _check(handle: str) -> None:
            if not handle:
                raise HostServiceError(
                    grpc.StatusCode.INVALID_ARGUMENT, "empty file_handle"
                )
            rec = self._handles.get(handle)
            if rec is None:
                if handle in self._released_handles:
                    raise HostServiceError(
                        grpc.StatusCode.NOT_FOUND,
                        f"file_handle {handle!r} was already released",
                    )
                raise HostServiceError(
                    grpc.StatusCode.NOT_FOUND, f"unknown file_handle {handle!r}"
                )
            if rec.task_token != task_token:
                raise HostServiceError(
                    grpc.StatusCode.PERMISSION_DENIED,
                    f"file_handle {handle!r} does not belong to task_token {task_token!r}",
                )

        for fh in spec.file_handles.values():
            _check(fh)
        for src in spec.copy_in.values():
            if src.WhichOneof("source") == "file_handle":
                _check(src.file_handle)

    def _run_process_internal(
        self, req: host_service_pb2.RunProcessRequest
    ) -> host_service_pb2.RunProcessResponse:
        if req is None or not req.HasField("process"):
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT, "process spec is required"
            )
        task_token = req.task_token
        self._acquire_exec_slot(task_token)
        try:
            with self._lock:
                self._validate_spec_handles_locked(task_token, req.process)
                self._process_calls.append(_clone_msg(req))
                stub = self.on_run_process

            res: Optional[host_service_pb2.ProcessResult] = None
            if stub is not None:
                res = stub(task_token, _clone_msg(req.process))
            if res is None:
                res = host_service_pb2.ProcessResult(
                    name=req.process.name,
                    status=host_service_pb2.PROCESS_STATUS_OK,
                )
            else:
                res = _clone_msg(res)

            if req.process.copy_out_cached:
                with self._lock:
                    for name in req.process.copy_out_cached:
                        handle = res.cached_file_handles.get(name, "")
                        if not handle:
                            handle = f"fh-cached-{self._next_seq_locked()}"
                            res.cached_file_handles[name] = handle
                        if handle not in self._handles:
                            self._handles[handle] = _FakeHandle(
                                task_token=task_token,
                                source_path=name,
                                content=f"cached:{name}".encode("utf-8"),
                            )
            return host_service_pb2.RunProcessResponse(result=res)
        finally:
            self._release_exec_slot(task_token)

    def _run_process_group_internal(
        self, req: host_service_pb2.RunProcessGroupRequest
    ) -> host_service_pb2.RunProcessGroupResponse:
        if req is None or len(req.processes) < 2:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT,
                "RunProcessGroup requires at least 2 processes",
            )
        task_token = req.task_token
        self._acquire_exec_slot(task_token)
        try:
            with self._lock:
                for proc in req.processes:
                    self._validate_spec_handles_locked(task_token, proc)
                self._process_group_calls.append(_clone_msg(req))
                stub = self.on_run_process_group

            if stub is not None:
                out = stub(task_token, _clone_msg(req))
                if out is not None:
                    return _clone_msg(out)

            return host_service_pb2.RunProcessGroupResponse(
                results=[
                    host_service_pb2.ProcessResult(
                        name=proc.name,
                        status=host_service_pb2.PROCESS_STATUS_OK,
                        exit_order=idx + 1,
                    )
                    for idx, proc in enumerate(req.processes)
                ]
            )
        finally:
            self._release_exec_slot(task_token)

    def _stage_file_internal(
        self, req: host_service_pb2.StageFileRequest
    ) -> host_service_pb2.StageFileResponse:
        if req is None or not req.task_token or not req.source_path:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT,
                "task_token and source_path are required",
            )
        content = b""
        if os.path.isfile(req.source_path):
            try:
                with open(req.source_path, "rb") as f:
                    content = f.read()
            except OSError as exc:
                raise HostServiceError(
                    grpc.StatusCode.INTERNAL, f"read stage file: {exc}"
                ) from exc

        with self._lock:
            handle = f"fh-{self._next_seq_locked()}"
            self._handles[handle] = _FakeHandle(
                task_token=req.task_token,
                source_path=req.source_path,
                content=content,
            )
        return host_service_pb2.StageFileResponse(file_handle=handle)

    def _report_progress_internal(
        self, req: host_service_pb2.ReportProgressRequest
    ) -> host_service_pb2.ReportProgressResponse:
        if req is None or not req.task_token:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT, "task_token is required"
            )
        with self._lock:
            self._progress_by_task.setdefault(req.task_token, []).append(_clone_msg(req))
        return host_service_pb2.ReportProgressResponse()

    def _export_artifact_internal(
        self, req: host_service_pb2.ExportArtifactRequest
    ) -> host_service_pb2.ExportArtifactResponse:
        if req is None or not req.task_token or not req.name:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT, "task_token and name are required"
            )

        if req.file_handle:
            with self._lock:
                rec = self._handles.get(req.file_handle)
                if rec is None:
                    raise HostServiceError(
                        grpc.StatusCode.NOT_FOUND,
                        f"unknown file_handle {req.file_handle!r}",
                    )
                if rec.task_token != req.task_token:
                    raise HostServiceError(
                        grpc.StatusCode.PERMISSION_DENIED,
                        f"file_handle {req.file_handle!r} does not belong to task_token {req.task_token!r}",
                    )
                content = bytes(rec.content)
        elif req.source_path:
            if not os.path.exists(req.source_path):
                raise HostServiceError(
                    grpc.StatusCode.NOT_FOUND,
                    f"artifact source_path not found: {req.source_path!r}",
                )
            if os.path.isdir(req.source_path):
                content = f"dir:{req.source_path}".encode("utf-8")
            else:
                try:
                    with open(req.source_path, "rb") as f:
                        content = f.read()
                except OSError as exc:
                    raise HostServiceError(
                        grpc.StatusCode.INTERNAL,
                        f"read artifact source_path {req.source_path!r}: {exc}",
                    ) from exc
        else:
            raise HostServiceError(
                grpc.StatusCode.INVALID_ARGUMENT,
                "either source_path or file_handle is required",
            )

        digest = hashlib.sha256(content).hexdigest()
        with self._lock:
            art_id = f"art-{self._next_seq_locked()}"
            ref = common_pb2.ArtifactRef(
                artifact_id=art_id,
                name=req.name,
                sha256=digest,
                size_bytes=len(content),
                kind=req.kind,
                purpose=req.purpose,
                visibility=req.visibility,
                media_type=req.media_type,
                label=req.label,
            )
            self._artifacts_by_task.setdefault(req.task_token, []).append(
                CapturedArtifact(
                    task_token=req.task_token,
                    ref=_clone_msg(ref),
                    content=content,
                    request=_clone_msg(req),
                )
            )
        return host_service_pb2.ExportArtifactResponse(artifact=ref)

    # --- Inspection & lifecycle helpers ---

    def release_task(self, task_token: str) -> None:
        """Release all active FileHandles owned by task_token (mirroring lease cleanup)."""
        with self._lock:
            to_remove = [
                h for h, rec in self._handles.items() if rec.task_token == task_token
            ]
            for h in to_remove:
                del self._handles[h]
                self._released_handles[h] = task_token

    def active_file_handles(self, task_token: str) -> list[str]:
        """Return sorted active FileHandles currently retained for task_token."""
        with self._lock:
            return sorted(
                h for h, rec in self._handles.items() if rec.task_token == task_token
            )

    def concurrency_violations(self) -> int:
        """Return count of single-concurrency-source violations detected."""
        with self._lock:
            return self._concurrency_violations

    def assert_no_concurrency_violations(self) -> None:
        """Raise AssertionError if any single-concurrency-source violation was recorded."""
        count = self.concurrency_violations()
        if count > 0:
            raise AssertionError(
                f"expected 0 single-concurrency-source violations, recorded {count}"
            )

    def progress_reports(self, task_token: str) -> list[host_service_pb2.ReportProgressRequest]:
        """Return copies of all ReportProgress requests recorded for task_token."""
        with self._lock:
            return [_clone_msg(r) for r in self._progress_by_task.get(task_token, [])]

    def exported_artifacts(self, task_token: str) -> list[CapturedArtifact]:
        """Return all captured artifacts exported under task_token."""
        with self._lock:
            return list(self._artifacts_by_task.get(task_token, []))

    def process_calls(self) -> list[host_service_pb2.RunProcessRequest]:
        """Return copies of all RunProcess requests seen by FakeHostService."""
        with self._lock:
            return [_clone_msg(r) for r in self._process_calls]

    def process_group_calls(self) -> list[host_service_pb2.RunProcessGroupRequest]:
        """Return copies of all RunProcessGroup requests seen by FakeHostService."""
        with self._lock:
            return [_clone_msg(r) for r in self._process_group_calls]
