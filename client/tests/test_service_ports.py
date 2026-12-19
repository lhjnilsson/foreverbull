"""ConfigureExecution accepts only the session ports the chart egress allows."""

from pathlib import Path

import grpc
import pytest

from foreverbull.exceptions import ConfigurationError
from foreverbull.models import Algorithm
from foreverbull.pb.foreverbull.service.service.v1 import worker_pb as worker_service_pb
from foreverbull.pb.foreverbull.service.service.v1 import worker_pb_grpc
from foreverbull.pb.foreverbull.service.v1 import worker_pb
from foreverbull.service_server import SESSION_PORT_MAX
from foreverbull.service_server import SESSION_PORT_MIN
from foreverbull.service_server import ServiceWorker
from foreverbull.service_server import listen
from foreverbull.service_server import session_ports


_SAMPLE = """
from foreverbull import Algorithm
from foreverbull import Asset
from foreverbull import Function
from foreverbull import Portfolio


def size(asset: Asset, portfolio: Portfolio) -> None:
    return None


algorithm = Algorithm(functions=[Function(callable=size)])
"""


def test_session_range_is_the_chart_egress():
    assert SESSION_PORT_MIN == 27000
    assert SESSION_PORT_MAX == 27015


@pytest.mark.parametrize(
    "broker_port, namespace_port",
    [
        (27000, 27000),
        (27015, 27015),
        (27000, 27015),
        (27015, 27000),
        (27007, 27008),
    ],
)
def test_session_ports_accepts_the_range_boundaries(broker_port: int, namespace_port: int):
    session_ports(broker_port, namespace_port)


@pytest.mark.parametrize(
    "broker_port, namespace_port, named",
    [
        (0, 27000, ["brokerPort 0"]),
        (-1, 27000, ["brokerPort -1"]),
        (26999, 27000, ["brokerPort 26999"]),
        (27016, 27000, ["brokerPort 27016"]),
        (65535, 27000, ["brokerPort 65535"]),
        (50055, 27000, ["brokerPort 50055"]),
        (27000, 0, ["namespacePort 0"]),
        (27000, -1, ["namespacePort -1"]),
        (27000, 26999, ["namespacePort 26999"]),
        (27000, 27016, ["namespacePort 27016"]),
        (27015, 80, ["namespacePort 80"]),
        (0, -1, ["brokerPort 0", "namespacePort -1"]),
        (26999, 27016, ["brokerPort 26999", "namespacePort 27016"]),
    ],
)
def test_session_ports_names_every_port_outside_the_range(broker_port: int, namespace_port: int, named: list[str]):
    with pytest.raises(ConfigurationError, match="outside 27000-27015") as raised:
        session_ports(broker_port, namespace_port)
    message = str(raised.value)
    for part in named:
        assert part in message
    if "brokerPort" not in "".join(named):
        assert "brokerPort" not in message
    if "namespacePort" not in "".join(named):
        assert "namespacePort" not in message


def _worker(tmp_path: Path) -> ServiceWorker:
    path = tmp_path / "algo.py"
    path.write_text(_SAMPLE, encoding="utf-8")
    return ServiceWorker(Algorithm.from_file_path(str(path)), str(path))


def _configure(worker: ServiceWorker, broker_port: int, namespace_port: int):
    server, port = listen(worker, 0)
    channel = grpc.insecure_channel(f"127.0.0.1:{port}")
    client = worker_pb_grpc.WorkerClientSync(channel)
    try:
        return client.configure_execution(
            worker_service_pb.ConfigureExecutionRequest(
                configuration=worker_pb.ExecutionConfiguration(
                    brokerPort=broker_port,
                    namespacePort=namespace_port,
                )
            )
        )
    finally:
        channel.close()
        server.stop(None)


def test_configure_execution_accepts_boundary_ports(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    seen: dict[str, int] = {}

    def fake(self, req: worker_pb.ExecutionConfiguration) -> None:
        del self
        seen["broker"] = req.brokerPort
        seen["namespace"] = req.namespacePort

    monkeypatch.setattr("foreverbull.service_server.WorkerInstance.configure_execution", fake)
    _configure(_worker(tmp_path), 27000, 27015)
    assert seen == {"broker": 27000, "namespace": 27015}


def test_configure_execution_rejects_out_of_range_ports_before_dial(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    def fake(self, req: worker_pb.ExecutionConfiguration) -> None:
        del self, req
        raise AssertionError("ConfigureExecution dialed before checking the ports")

    monkeypatch.setattr("foreverbull.service_server.WorkerInstance.configure_execution", fake)
    with pytest.raises(grpc.RpcError) as raised:
        _configure(_worker(tmp_path), 0, 27016)
    status = raised.value
    assert isinstance(status, grpc.Call)
    assert status.code() == grpc.StatusCode.FAILED_PRECONDITION
    details = status.details()
    assert details is not None
    assert "brokerPort 0 is outside 27000-27015" in details
    assert "namespacePort 27016 is outside 27000-27015" in details
