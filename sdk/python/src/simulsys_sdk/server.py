"""External Problem Plugin gRPC server scaffold with Health and graceful shutdown."""

from __future__ import annotations

import argparse
from concurrent import futures
from dataclasses import dataclass
import json
import os
import signal
import sys
import threading
from typing import Any, Mapping, Optional, Sequence

import grpc
from grpc_health.v1 import health, health_pb2, health_pb2_grpc

from simulsys.v1 import problem_plugin_pb2, problem_plugin_pb2_grpc

ENV_LISTEN_ADDR = "SIMULSYS_PLUGIN_LISTEN_ADDR"
ENV_HOST_SERVICE_ADDR = "SIMULSYS_HOST_SERVICE_ADDR"
ENV_STDIN_SHUTDOWN = "SIMULSYS_PLUGIN_STDIN_SHUTDOWN"

DEFAULT_SHUTDOWN_GRACE = 4.0
DEFAULT_GRPC_MAX_MSG_MB = 64
DEFAULT_MAX_WORKERS = 16
PLUGIN_SERVICE_NAME = "simulsys.v1.ProblemPluginService"


@dataclass
class PluginConfig:
    """Runtime startup configuration for an out-of-process Python Problem Plugin."""

    listen_addr: str
    host_addr: str = ""
    shutdown_grace: float = DEFAULT_SHUTDOWN_GRACE
    grpc_max_msg_mb: int = DEFAULT_GRPC_MAX_MSG_MB
    max_workers: int = DEFAULT_MAX_WORKERS


def parse_config(args: Optional[Sequence[str]] = None) -> PluginConfig:
    """Parse --listen-addr and --host-addr flags, falling back to Simulsys env vars."""
    default_listen = os.environ.get(ENV_LISTEN_ADDR, "").strip()
    default_host = os.environ.get(ENV_HOST_SERVICE_ADDR, "").strip()

    parser = argparse.ArgumentParser(prog="simulsys-plugin", add_help=False)
    parser.add_argument("--listen-addr", default=default_listen)
    parser.add_argument("--host-addr", default=default_host)

    argv = list(sys.argv[1:]) if args is None else list(args)
    parsed, _ = parser.parse_known_args(argv)

    listen_addr = (parsed.listen_addr or "").strip()
    host_addr = (parsed.host_addr or "").strip()
    if not listen_addr:
        raise ValueError(
            f"simulsys_sdk: listen address is required (--listen-addr or {ENV_LISTEN_ADDR})"
        )
    return PluginConfig(
        listen_addr=listen_addr,
        host_addr=host_addr,
        shutdown_grace=DEFAULT_SHUTDOWN_GRACE,
    )


class BasePlugin(problem_plugin_pb2_grpc.ProblemPluginServiceServicer):
    """Base ProblemPluginServiceServicer implementing GetManifest from declarative JSON."""

    def __init__(self, manifest: bytes | str | Mapping[str, Any]) -> None:
        if isinstance(manifest, bytes):
            self._manifest_json = bytes(manifest)
        elif isinstance(manifest, str):
            self._manifest_json = manifest.encode("utf-8")
        elif isinstance(manifest, Mapping):
            self._manifest_json = json.dumps(manifest, separators=(",", ":")).encode("utf-8")
        else:
            raise TypeError(f"unsupported manifest type: {type(manifest)!r}")

    def GetManifest(self, request, context):
        return problem_plugin_pb2.GetManifestResponse(manifest_json=self._manifest_json)


class PluginServer:
    """Hosts ProblemPluginService alongside grpc.health.v1.Health over UDS or loopback TCP."""

    def __init__(
        self,
        cfg: PluginConfig,
        plugin: problem_plugin_pb2_grpc.ProblemPluginServiceServicer,
        *,
        options: Optional[Sequence[tuple[str, object]]] = None,
    ) -> None:
        self._cfg = cfg
        self._plugin = plugin
        max_bytes = max(1, cfg.grpc_max_msg_mb or DEFAULT_GRPC_MAX_MSG_MB) * 1024 * 1024
        server_options: list[tuple[str, object]] = [
            ("grpc.max_send_message_length", max_bytes),
            ("grpc.max_receive_message_length", max_bytes),
        ]
        if options:
            server_options.extend(options)

        workers = max(1, cfg.max_workers or DEFAULT_MAX_WORKERS)
        self._executor = futures.ThreadPoolExecutor(max_workers=workers)
        self._grpc_server = grpc.server(self._executor, options=server_options)
        self._health_servicer = health.HealthServicer()

        problem_plugin_pb2_grpc.add_ProblemPluginServiceServicer_to_server(
            plugin, self._grpc_server
        )
        health_pb2_grpc.add_HealthServicer_to_server(
            self._health_servicer, self._grpc_server
        )

        self._ready = threading.Event()
        self._lock = threading.Lock()
        self._bound_addr = ""
        self._unix_path = ""
        self._started = False
        self._stopped = False

    @property
    def addr(self) -> str:
        """Return the bound listen address (with unix:// prefix for Unix sockets)."""
        with self._lock:
            return self._bound_addr

    def wait_ready(self, timeout: Optional[float] = None) -> bool:
        """Block until the server is bound, socket permissions are applied, and SERVING."""
        return self._ready.wait(timeout=timeout)

    def set_serving_status(self, serving: bool) -> None:
        """Update grpc.health.v1.Health status for both overall '' and ProblemPluginService."""
        status = (
            health_pb2.HealthCheckResponse.SERVING
            if serving
            else health_pb2.HealthCheckResponse.NOT_SERVING
        )
        self._health_servicer.set("", status)
        self._health_servicer.set(PLUGIN_SERVICE_NAME, status)

    def start(self) -> str:
        """Bind the configured address, apply 0600 permissions for Unix sockets, and start serving."""
        with self._lock:
            if self._started:
                return self._bound_addr

        bind_target, bound_addr, unix_path = self._prepare_bind(self._cfg.listen_addr)
        bound_port = self._grpc_server.add_insecure_port(bind_target)
        if not unix_path and bound_port == 0:
            raise RuntimeError(f"simulsys_sdk: failed to bind listen address {bind_target!r}")

        if unix_path:
            final_addr = f"unix://{unix_path}"
        else:
            host = bind_target.rsplit(":", 1)[0]
            final_addr = f"{host}:{bound_port}"

        self.set_serving_status(True)
        self._grpc_server.start()

        if unix_path and sys.platform != "win32":
            if os.path.exists(unix_path):
                os.chmod(unix_path, 0o600)

        with self._lock:
            self._bound_addr = final_addr
            self._unix_path = unix_path
            self._started = True
        self._ready.set()
        return final_addr

    def stop(self, grace: Optional[float] = None) -> None:
        """Mark NOT_SERVING, perform bounded graceful gRPC stop, and remove any UDS socket file."""
        with self._lock:
            if self._stopped:
                return
            self._stopped = True
            unix_path = self._unix_path
            started = self._started

        if started:
            self.set_serving_status(False)
            stop_grace = self._cfg.shutdown_grace if grace is None else grace
            if stop_grace <= 0:
                stop_grace = DEFAULT_SHUTDOWN_GRACE
            done_evt = self._grpc_server.stop(grace=stop_grace)
            done_evt.wait(timeout=stop_grace + 1.0)
        self._executor.shutdown(wait=False)
        if unix_path:
            try:
                os.unlink(unix_path)
            except FileNotFoundError:
                pass

    def serve(self, stop_event: Optional[threading.Event] = None) -> None:
        """Start serving and block until stop_event is set (or server terminates)."""
        self.start()
        try:
            if stop_event is None:
                self._grpc_server.wait_for_termination()
            else:
                while not stop_event.wait(timeout=0.1):
                    pass
        finally:
            self.stop()

    @staticmethod
    def _prepare_bind(raw_addr: str) -> tuple[str, str, str]:
        addr = (raw_addr or "").strip()
        if not addr:
            raise ValueError("simulsys_sdk: empty listen address")
        if addr.startswith("unix://"):
            sock_path = addr[len("unix://") :]
            if not sock_path:
                raise ValueError("simulsys_sdk: empty unix socket path")
            try:
                os.unlink(sock_path)
            except FileNotFoundError:
                pass
            return f"unix:{sock_path}", f"unix://{sock_path}", sock_path
        tcp_addr = addr[len("tcp://") :] if addr.startswith("tcp://") else addr
        if not tcp_addr:
            raise ValueError("simulsys_sdk: empty tcp listen address")
        return tcp_addr, tcp_addr, ""


def run_plugin(
    cfg: PluginConfig,
    plugin: problem_plugin_pb2_grpc.ProblemPluginServiceServicer,
    *,
    options: Optional[Sequence[tuple[str, object]]] = None,
) -> None:
    """Run an external Problem Plugin with SIGINT/SIGTERM and optional stdin-EOF shutdown."""
    stop_event = threading.Event()

    def _handle_signal(signum, frame) -> None:  # pragma: no cover - OS signal handler
        stop_event.set()

    if threading.current_thread() is threading.main_thread():
        for sig_name in ("SIGINT", "SIGTERM"):
            sig = getattr(signal, sig_name, None)
            if sig is not None:
                try:
                    signal.signal(sig, _handle_signal)
                except (OSError, ValueError):
                    pass

    if os.environ.get(ENV_STDIN_SHUTDOWN) == "1":
        def _watch_stdin() -> None:
            try:
                stream = sys.stdin.buffer if hasattr(sys.stdin, "buffer") else sys.stdin
                while True:
                    chunk = stream.read(16)
                    if not chunk:
                        break
            except Exception:
                pass
            finally:
                stop_event.set()

        threading.Thread(target=_watch_stdin, name="simulsys-stdin-watch", daemon=True).start()

    server = PluginServer(cfg, plugin, options=options)
    server.serve(stop_event=stop_event)
