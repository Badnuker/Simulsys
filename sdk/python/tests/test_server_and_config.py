"""Tests for Python SDK config parsing, PluginServer scaffold, and GrpcHostClient."""

from __future__ import annotations

import json
import os
import stat
import sys
import threading
import time
from concurrent import futures
from pathlib import Path

import grpc
import pytest
from grpc_health.v1 import health_pb2, health_pb2_grpc

from simulsys.v1 import (
    common_pb2,
    host_service_pb2,
    host_service_pb2_grpc,
    problem_plugin_pb2,
    problem_plugin_pb2_grpc,
)
from simulsys_sdk import (
    ENV_HOST_SERVICE_ADDR,
    ENV_LISTEN_ADDR,
    PLUGIN_SERVICE_NAME,
    BasePlugin,
    PluginConfig,
    PluginServer,
    dial_host_service,
    dial_local_grpc,
    parse_config,
)


class _RecordingHostServicer(host_service_pb2_grpc.HostServiceServicer):
    def __init__(self) -> None:
        self.progress: list[host_service_pb2.ReportProgressRequest] = []
        self.staged: list[host_service_pb2.StageFileRequest] = []
        self.run_reqs: list[host_service_pb2.RunProcessRequest] = []
        self.group_reqs: list[host_service_pb2.RunProcessGroupRequest] = []
        self.export_reqs: list[host_service_pb2.ExportArtifactRequest] = []

    def RunProcess(self, request, context):
        self.run_reqs.append(request)
        return host_service_pb2.RunProcessResponse(
            result=host_service_pb2.ProcessResult(
                name=request.process.name,
                status=host_service_pb2.PROCESS_STATUS_OK,
                exit_code=0,
                cpu_time_ms=12,
            )
        )

    def RunProcessGroup(self, request, context):
        self.group_reqs.append(request)
        return host_service_pb2.RunProcessGroupResponse(
            results=[
                host_service_pb2.ProcessResult(
                    name=p.name,
                    status=host_service_pb2.PROCESS_STATUS_OK,
                    exit_order=idx + 1,
                )
                for idx, p in enumerate(request.processes)
            ]
        )

    def StageFile(self, request, context):
        self.staged.append(request)
        return host_service_pb2.StageFileResponse(file_handle="fh-test-1")

    def ReportProgress(self, request, context):
        self.progress.append(request)
        return host_service_pb2.ReportProgressResponse()

    def ExportArtifact(self, request, context):
        self.export_reqs.append(request)
        return host_service_pb2.ExportArtifactResponse(
            artifact=common_pb2.ArtifactRef(
                artifact_id="art-test-1",
                name=request.name,
                sha256="a" * 64,
                size_bytes=5,
                kind=request.kind,
                purpose=request.purpose,
                visibility=request.visibility,
            )
        )


class _EchoPlugin(BasePlugin):
    def __init__(self, manifest: dict, host_client=None) -> None:
        super().__init__(manifest)
        self._host = host_client

    def ValidateProblem(self, request, context):
        return problem_plugin_pb2.PluginValidateProblemResponse(valid=True)

    def EvaluateSingleShot(self, request, context):
        if self._host is not None:
            self._host.report_progress(request.task_token, 1, 1, b"done")
        return problem_plugin_pb2.EvaluateSingleShotResponse(
            completion_mode=common_pb2.COMPLETION_MODE_COMPLETED,
            grade_report_json=b'{"verdict":"Accepted","normalized_score":1}',
        )


def test_parse_config_env_and_flag_override(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setenv(ENV_LISTEN_ADDR, "127.0.0.1:41000")
    monkeypatch.setenv(ENV_HOST_SERVICE_ADDR, "127.0.0.1:41001")

    cfg = parse_config([])
    assert cfg.listen_addr == "127.0.0.1:41000"
    assert cfg.host_addr == "127.0.0.1:41001"

    cfg_override = parse_config(
        ["--listen-addr=127.0.0.1:42000", "--host-addr", "127.0.0.1:42001"]
    )
    assert cfg_override.listen_addr == "127.0.0.1:42000"
    assert cfg_override.host_addr == "127.0.0.1:42001"


def test_parse_config_requires_listen_addr(monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.delenv(ENV_LISTEN_ADDR, raising=False)
    monkeypatch.delenv(ENV_HOST_SERVICE_ADDR, raising=False)
    with pytest.raises(ValueError, match="listen address"):
        parse_config([])


def test_plugin_server_health_manifest_host_callbacks_and_shutdown(tmp_path: Path) -> None:
    host_servicer = _RecordingHostServicer()
    host_grpc = grpc.server(futures.ThreadPoolExecutor(max_workers=4))
    host_service_pb2_grpc.add_HostServiceServicer_to_server(host_servicer, host_grpc)
    host_port = host_grpc.add_insecure_port("127.0.0.1:0")
    host_grpc.start()
    host_addr = f"127.0.0.1:{host_port}"

    try:
        with dial_host_service(host_addr) as host_client:
            # Verify all 5 HostClient RPC wrappers over real gRPC.
            run_res = host_client.run_process(
                "tok-1",
                host_service_pb2.ProcessSpec(name="sol", argv=["./sol"]),
            )
            assert run_res.name == "sol"
            assert run_res.cpu_time_ms == 12
            assert host_servicer.run_reqs[0].task_token == "tok-1"

            grp_res = host_client.run_process_group(
                "tok-1",
                host_service_pb2.RunProcessGroupRequest(
                    processes=[
                        host_service_pb2.ProcessSpec(name="sol"),
                        host_service_pb2.ProcessSpec(name="inter"),
                    ],
                    clock_limit_ms=5000,
                ),
            )
            assert len(grp_res.results) == 2
            assert host_servicer.group_reqs[0].task_token == "tok-1"

            fh = host_client.stage_file("tok-1", "/tmp/in.txt")
            assert fh == "fh-test-1"
            assert host_servicer.staged[0].source_path == "/tmp/in.txt"

            art_ref = host_client.export_artifact(
                "tok-1",
                host_service_pb2.ExportArtifactRequest(
                    name="bin",
                    source_path="/tmp/bin",
                    kind=common_pb2.ARTIFACT_KIND_BLOB,
                    purpose=common_pb2.ARTIFACT_PURPOSE_INTERMEDIATE,
                    visibility=common_pb2.VISIBILITY_HIDDEN,
                ),
            )
            assert art_ref.artifact_id == "art-test-1"
            assert host_servicer.export_reqs[0].task_token == "tok-1"

            manifest = {
                "plugin_id": "ext.py_echo",
                "version": "1.0.0",
                "plugin_api_version": "v1",
                "execution_mode": "single_shot",
            }
            plugin = _EchoPlugin(manifest, host_client=host_client)

            sock_path: Path | None = None
            if sys.platform != "win32":
                sock_path = tmp_path / "plugin.sock"
                listen_addr = f"unix://{sock_path}"
            else:
                listen_addr = "127.0.0.1:0"

            srv = PluginServer(
                PluginConfig(listen_addr=listen_addr, host_addr=host_addr, shutdown_grace=2.0),
                plugin,
            )
            stop_event = threading.Event()
            serve_exc: list[BaseException] = []

            def _run() -> None:
                try:
                    srv.serve(stop_event=stop_event)
                except BaseException as exc:  # pragma: no cover - test capture
                    serve_exc.append(exc)

            t = threading.Thread(target=_run, daemon=True)
            t.start()
            assert srv.wait_ready(timeout=3.0), "server did not become ready"

            if sock_path is not None:
                mode = stat.S_IMODE(os.stat(sock_path).st_mode)
                assert mode == 0o600

            with dial_local_grpc(srv.addr) as ch:
                health_stub = health_pb2_grpc.HealthStub(ch)
                for svc_name in ("", PLUGIN_SERVICE_NAME):
                    h_resp = health_stub.Check(
                        health_pb2.HealthCheckRequest(service=svc_name), timeout=2.0
                    )
                    assert h_resp.status == health_pb2.HealthCheckResponse.SERVING

                plugin_stub = problem_plugin_pb2_grpc.ProblemPluginServiceStub(ch)
                m_resp = plugin_stub.GetManifest(
                    problem_plugin_pb2.GetManifestRequest(), timeout=2.0
                )
                assert json.loads(m_resp.manifest_json) == manifest

                eval_resp = plugin_stub.EvaluateSingleShot(
                    problem_plugin_pb2.EvaluateSingleShotRequest(task_token="tok-e2e"),
                    timeout=2.0,
                )
                assert eval_resp.completion_mode == common_pb2.COMPLETION_MODE_COMPLETED
                assert len(host_servicer.progress) == 1
                assert host_servicer.progress[0].task_token == "tok-e2e"
                assert host_servicer.progress[0].log_chunk == b"done"

            stop_event.set()
            t.join(timeout=3.0)
            assert not t.is_alive()
            assert not serve_exc

            if sock_path is not None:
                assert not sock_path.exists()
    finally:
        host_grpc.stop(grace=0.5)
