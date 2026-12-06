"""Synchronous HostService client interface and gRPC implementation."""

from __future__ import annotations

from abc import ABC, abstractmethod
from typing import Optional

import grpc

from simulsys.v1 import common_pb2, host_service_pb2, host_service_pb2_grpc

DEFAULT_GRPC_MAX_MSG_MB = 64


def normalize_grpc_target(raw_addr: str) -> str:
    """Normalize a Simulsys local gRPC address (unix:// or tcp:// or host:port) for grpcio."""
    addr = (raw_addr or "").strip()
    if not addr:
        raise ValueError("simulsys_sdk: empty gRPC target address")
    if addr.startswith("unix://"):
        sock_path = addr[len("unix://") :]
        if not sock_path:
            raise ValueError("simulsys_sdk: empty unix socket path")
        return f"unix:{sock_path}"
    if addr.startswith("tcp://"):
        target = addr[len("tcp://") :]
        if not target:
            raise ValueError("simulsys_sdk: empty tcp address")
        return target
    return addr


class HostServiceError(RuntimeError):
    """Typed error raised by HostClient implementations (mirroring gRPC Status codes)."""

    def __init__(self, code: grpc.StatusCode, message: str) -> None:
        super().__init__(f"{code.name}: {message}")
        self.code = code
        self.message = message


class HostClient(ABC):
    """Typed Python SDK interface for Judge Node's HostService callback surface.

    Implemented by both GrpcHostClient (production) and FakeHostService (offline unit tests).
    """

    @abstractmethod
    def run_process(
        self,
        task_token: str,
        spec: host_service_pb2.ProcessSpec,
        timeout: Optional[float] = None,
    ) -> host_service_pb2.ProcessResult:
        """Execute a single sandboxed process via HostService.RunProcess."""

    @abstractmethod
    def run_process_group(
        self,
        task_token: str,
        req: host_service_pb2.RunProcessGroupRequest,
        timeout: Optional[float] = None,
    ) -> host_service_pb2.RunProcessGroupResponse:
        """Execute an interconnected group of sandboxed processes via HostService.RunProcessGroup."""

    @abstractmethod
    def stage_file(
        self,
        task_token: str,
        source_path: str,
        timeout: Optional[float] = None,
    ) -> str:
        """Stage a whitelisted read-only host file into a task-scoped FileHandle."""

    @abstractmethod
    def report_progress(
        self,
        task_token: str,
        completed_cases: int,
        total_cases: int,
        log_chunk: bytes = b"",
        timeout: Optional[float] = None,
    ) -> None:
        """Emit an incremental progress update for the active Work Unit."""

    @abstractmethod
    def export_artifact(
        self,
        task_token: str,
        req: host_service_pb2.ExportArtifactRequest,
        timeout: Optional[float] = None,
    ) -> common_pb2.ArtifactRef:
        """Export an intermediate or report_attachment artifact via HostService.ExportArtifact."""


class GrpcHostClient(HostClient):
    """Synchronous HostService client over local UDS or loopback gRPC."""

    def __init__(self, channel: grpc.Channel) -> None:
        self._channel = channel
        self._stub = host_service_pb2_grpc.HostServiceStub(channel)

    @property
    def raw_stub(self) -> host_service_pb2_grpc.HostServiceStub:
        """Return the underlying generated HostServiceStub for advanced callers."""
        return self._stub

    def close(self) -> None:
        """Close the underlying gRPC channel."""
        self._channel.close()

    def __enter__(self) -> GrpcHostClient:
        return self

    def __exit__(self, exc_type, exc, tb) -> None:
        self.close()

    def run_process(
        self,
        task_token: str,
        spec: host_service_pb2.ProcessSpec,
        timeout: Optional[float] = None,
    ) -> host_service_pb2.ProcessResult:
        req = host_service_pb2.RunProcessRequest(task_token=task_token, process=spec)
        resp = self._stub.RunProcess(req, timeout=timeout)
        return resp.result

    def run_process_group(
        self,
        task_token: str,
        req: host_service_pb2.RunProcessGroupRequest,
        timeout: Optional[float] = None,
    ) -> host_service_pb2.RunProcessGroupResponse:
        if req is None:
            raise ValueError("simulsys_sdk: RunProcessGroupRequest is required")
        cloned = host_service_pb2.RunProcessGroupRequest()
        cloned.CopyFrom(req)
        cloned.task_token = task_token
        return self._stub.RunProcessGroup(cloned, timeout=timeout)

    def stage_file(
        self,
        task_token: str,
        source_path: str,
        timeout: Optional[float] = None,
    ) -> str:
        req = host_service_pb2.StageFileRequest(
            task_token=task_token,
            source_path=source_path,
        )
        resp = self._stub.StageFile(req, timeout=timeout)
        return resp.file_handle

    def report_progress(
        self,
        task_token: str,
        completed_cases: int,
        total_cases: int,
        log_chunk: bytes = b"",
        timeout: Optional[float] = None,
    ) -> None:
        req = host_service_pb2.ReportProgressRequest(
            task_token=task_token,
            completed_cases=completed_cases,
            total_cases=total_cases,
            log_chunk=bytes(log_chunk),
        )
        self._stub.ReportProgress(req, timeout=timeout)

    def export_artifact(
        self,
        task_token: str,
        req: host_service_pb2.ExportArtifactRequest,
        timeout: Optional[float] = None,
    ) -> common_pb2.ArtifactRef:
        if req is None:
            raise ValueError("simulsys_sdk: ExportArtifactRequest is required")
        cloned = host_service_pb2.ExportArtifactRequest()
        cloned.CopyFrom(req)
        cloned.task_token = task_token
        resp = self._stub.ExportArtifact(cloned, timeout=timeout)
        return resp.artifact


def dial_local_grpc(
    addr: str,
    *,
    max_msg_mb: int = DEFAULT_GRPC_MAX_MSG_MB,
    options: Optional[list[tuple[str, object]]] = None,
) -> grpc.Channel:
    """Create an insecure local gRPC channel to a UDS (unix://) or loopback TCP address."""
    target = normalize_grpc_target(addr)
    max_bytes = max(1, max_msg_mb) * 1024 * 1024
    channel_options: list[tuple[str, object]] = [
        ("grpc.enable_http_proxy", 0),
        ("grpc.max_send_message_length", max_bytes),
        ("grpc.max_receive_message_length", max_bytes),
    ]
    if options:
        channel_options.extend(options)
    return grpc.insecure_channel(target, options=channel_options)


def dial_host_service(
    addr: str,
    *,
    max_msg_mb: int = DEFAULT_GRPC_MAX_MSG_MB,
    options: Optional[list[tuple[str, object]]] = None,
) -> GrpcHostClient:
    """Dial Judge Node's local HostService endpoint and return a typed GrpcHostClient."""
    channel = dial_local_grpc(addr, max_msg_mb=max_msg_mb, options=options)
    return GrpcHostClient(channel)
