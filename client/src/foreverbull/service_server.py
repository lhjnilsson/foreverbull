"""gRPC server a strategy service image runs.

The broker dials the pod IP on port 50055. ``GetConnectionString`` in
``internal/container`` formats that address, and the service pod publishes
the same port. ``GetServiceInfo`` returns the algorithm loaded from
``FOREVERBULL_ALGORITHM``, the ``Algorithm`` message the broker's in-process
worker pool already uses.

During a run that pool listens on two ports in 27000–27015. It sends
``WorkerRequest`` on the broker socket and answers ``NamespaceRequest`` on
the namespace socket. ``ConfigureExecution`` dials those ports and rejects
any other port.
``RunExecution`` then handles requests until the process is stopped. The
service pod may open those ports on the broker and does not open Postgres.
"""

import logging
import os
import signal
import threading

from concurrent import futures

import grpc

from foreverbull.exceptions import ConfigurationError
from foreverbull.models import Algorithm
from foreverbull.pb.foreverbull.service.service.v1 import worker_pb as worker_service_pb
from foreverbull.pb.foreverbull.service.service.v1 import worker_pb_grpc
from foreverbull.worker import WorkerInstance


# internal/container grpcPort. GetConnectionString dials host:50055.
SERVICE_GRPC_PORT = 50055
# Session sockets the service pod may dial. The chart egress allows this range.
SESSION_PORT_MIN = 27000
SESSION_PORT_MAX = 27015
# The image sets this. The broker does not pass an algorithm path.
ALGORITHM_FILE = "FOREVERBULL_ALGORITHM"
NO_ALGORITHM = "No algorithm is loaded."
_NOT_CONFIGURED = "Worker not configured."
_ALREADY_RUNNING = "The worker is already running."
_MISSING_CONFIGURATION = "Execution configuration is missing."


def session_ports(broker_port: int, namespace_port: int) -> None:
    """Reject a port outside the session range. Every bad port is named."""
    problems: list[str] = []
    for name, port in (("brokerPort", broker_port), ("namespacePort", namespace_port)):
        if SESSION_PORT_MIN <= port <= SESSION_PORT_MAX:
            continue
        problems.append(f"{name} {port} is outside {SESSION_PORT_MIN}-{SESSION_PORT_MAX}")
    if problems:
        raise ConfigurationError(f"{'; '.join(problems)}.")


def algorithm_path(env: dict[str, str] | None = None) -> str:
    """The algorithm file this process reports. Unset is a startup failure."""
    source = os.environ if env is None else env
    path = source.get(ALGORITHM_FILE, "").strip()
    if path == "":
        raise SystemExit(f"{ALGORITHM_FILE} is not set, so this service has no algorithm to report.")
    return path


def load_algorithm(path: str) -> Algorithm:
    """Load the algorithm file. A file with no algorithm stops the process."""
    try:
        return Algorithm.from_file_path(path)
    except Exception as exc:
        raise SystemExit(f"Couldn't load the algorithm {path}: {exc}") from exc


def log_level(env: dict[str, str] | None = None) -> int:
    """LOGLEVEL, else LOGGING_LEVEL. Unset is INFO. Anything else stops startup."""
    source = os.environ if env is None else env
    raw = (source.get("LOGLEVEL") or source.get("LOGGING_LEVEL") or "INFO").strip()
    level = getattr(logging, raw.upper(), None)
    if not isinstance(level, int):
        raise SystemExit(f"LOGLEVEL must be debug, info, warning, or error, but it's set to '{raw}'.")
    return level


def _release(worker: WorkerInstance) -> None:
    """Close sockets configure opened. A later namespace failure leaves the broker socket open."""
    broker = worker._broker_socket
    namespace = worker._namespace_socket
    worker._broker_socket = None
    worker._namespace_socket = None
    if broker is not None:
        broker.close()
    if namespace is not None:
        namespace.close()


class ServiceWorker(worker_pb_grpc.WorkerServiceSync):
    """One loaded algorithm, served on the port the broker dials."""

    def __init__(self, algorithm: Algorithm | None, file_path: str | None = None):
        self._algorithm = algorithm
        self._file_path = file_path
        self._worker: WorkerInstance | None = None
        self._stop = threading.Event()
        self._runner: threading.Thread | None = None
        self._lock = threading.Lock()

    def get_service_info(
        self,
        request: worker_service_pb.GetServiceInfoRequest,
        context: grpc.ServicerContext,
    ) -> worker_service_pb.GetServiceInfoResponse:
        del request
        algorithm = self._algorithm
        if algorithm is None:
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, NO_ALGORITHM)
        assert algorithm is not None
        return worker_service_pb.GetServiceInfoResponse(algorithm=algorithm.get_definition())

    def configure_execution(
        self,
        request: worker_service_pb.ConfigureExecutionRequest,
        context: grpc.ServicerContext,
    ) -> worker_service_pb.ConfigureExecutionResponse:
        configuration = request.configuration
        if configuration is None:
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, _MISSING_CONFIGURATION)
        assert configuration is not None
        if not self._file_path or self._algorithm is None:
            context.abort(grpc.StatusCode.FAILED_PRECONDITION, NO_ALGORITHM)
        assert self._file_path is not None
        with self._lock:
            if self._running():
                context.abort(grpc.StatusCode.FAILED_PRECONDITION, _ALREADY_RUNNING)
            try:
                session_ports(configuration.brokerPort, configuration.namespacePort)
            except ConfigurationError as exc:
                message = str(exc).strip() or "Unable to configure the worker."
                context.abort(grpc.StatusCode.FAILED_PRECONDITION, message)
            worker = WorkerInstance(self._file_path)
            try:
                worker.configure_execution(configuration)
            except ConfigurationError as exc:
                _release(worker)
                message = str(exc).strip() or "Unable to configure the worker."
                context.abort(grpc.StatusCode.FAILED_PRECONDITION, message)
            self._worker = worker
        return worker_service_pb.ConfigureExecutionResponse()

    def run_execution(
        self,
        request: worker_service_pb.RunExecutionRequest,
        context: grpc.ServicerContext,
    ) -> worker_service_pb.RunExecutionResponse:
        del request
        with self._lock:
            worker = self._worker
            if worker is None or not worker.is_configured:
                context.abort(grpc.StatusCode.FAILED_PRECONDITION, _NOT_CONFIGURED)
            if self._running():
                context.abort(grpc.StatusCode.FAILED_PRECONDITION, _ALREADY_RUNNING)
            assert worker is not None
            self._stop.clear()
            runner = threading.Thread(target=self._run, args=(worker,), name="service-worker", daemon=True)
            runner.start()
            self._runner = runner
        return worker_service_pb.RunExecutionResponse()

    def _running(self) -> bool:
        return self._runner is not None and self._runner.is_alive()

    def _run(self, worker: WorkerInstance) -> None:
        try:
            worker.run_execution(self._stop)
        except ConfigurationError:
            logging.getLogger(__name__).exception("worker stopped")

    def stop(self) -> None:
        """Stop a running worker. A worker that was only configured closes its sockets."""
        self._stop.set()
        runner = self._runner
        if runner is not None:
            runner.join(timeout=5)
            return
        worker = self._worker
        if worker is not None:
            _release(worker)


def listen(worker: ServiceWorker, port: int) -> tuple[grpc.Server, int]:
    """Listen on port. Port 0 asks the OS for a free port. A busy port is an error."""
    server = grpc.server(futures.ThreadPoolExecutor(max_workers=4))
    worker.add_to_server(server)
    bound = server.add_insecure_port(f"0.0.0.0:{port}")
    if bound == 0:
        raise ConfigurationError(f"Couldn't listen on port {port}.")
    server.start()
    return server, bound


def main() -> None:
    logging.basicConfig(level=log_level())
    path = algorithm_path()
    worker = ServiceWorker(load_algorithm(path), path)
    try:
        server, _port = listen(worker, SERVICE_GRPC_PORT)
    except ConfigurationError as exc:
        raise SystemExit(str(exc)) from exc
    try:
        signal.sigwait([signal.SIGTERM, signal.SIGINT])
    finally:
        worker.stop()
        server.stop(None)


if __name__ == "__main__":
    main()
