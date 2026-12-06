"""Worker/GetServiceInfo returns the loaded algorithm, or an error when there is none."""

from pathlib import Path

import grpc
import pytest

from foreverbull.models import Algorithm
from foreverbull.pb.foreverbull.service.service.v1 import worker_pb as worker_service_pb
from foreverbull.pb.foreverbull.service.service.v1 import worker_pb_grpc
from foreverbull.service_server import ALGORITHM_FILE
from foreverbull.service_server import NO_ALGORITHM
from foreverbull.service_server import SERVICE_GRPC_PORT
from foreverbull.service_server import ServiceWorker
from foreverbull.service_server import algorithm_path
from foreverbull.service_server import listen


_SAMPLE = """
from foreverbull import Algorithm
from foreverbull import Asset
from foreverbull import Assets
from foreverbull import Function
from foreverbull import Portfolio


def screen(assets: Assets, minimum: int = 2) -> None:
    return None


def size(asset: Asset, portfolio: Portfolio, weight: float = 0.1, label: str = "core") -> None:
    return None


algorithm = Algorithm(
    functions=[
        Function(callable=screen, run_first=True),
        Function(callable=size, run_last=True),
    ],
    namespaces=["score"],
)
"""


def _serve(worker: ServiceWorker):
    server, port = listen(worker, 0)
    channel = grpc.insecure_channel(f"127.0.0.1:{port}")
    client = worker_pb_grpc.WorkerClientSync(channel)
    return server, channel, client


def _info(worker: ServiceWorker) -> worker_service_pb.GetServiceInfoResponse:
    server, channel, client = _serve(worker)
    try:
        return client.get_service_info(worker_service_pb.GetServiceInfoRequest())
    finally:
        channel.close()
        server.stop(None)


def test_broker_dials_port_50055():
    assert SERVICE_GRPC_PORT == 50055


def test_get_service_info_returns_the_loaded_algorithm(tmp_path: Path):
    path = tmp_path / "sample_algo.py"
    path.write_text(_SAMPLE, encoding="utf-8")
    algorithm = Algorithm.from_file_path(str(path))
    response = _info(ServiceWorker(algorithm, str(path)))
    reported = response.algorithm
    assert reported is not None
    assert reported.to_binary() == algorithm.get_definition().to_binary()
    assert reported.file_path == algorithm.get_definition().file_path
    assert list(reported.namespaces) == ["score"]
    assert [(fn.name, fn.parallelExecution, fn.runFirst, fn.runLast) for fn in reported.functions] == [
        ("screen", False, True, False),
        ("size", True, False, True),
    ]


def test_get_service_info_returns_function_parameters(tmp_path: Path):
    path = tmp_path / "sample_algo.py"
    path.write_text(_SAMPLE, encoding="utf-8")
    algorithm = Algorithm.from_file_path(str(path))
    response = _info(ServiceWorker(algorithm, str(path)))
    reported = response.algorithm
    assert reported is not None
    screen, size = reported.functions
    assert [(p.key, p.valueType, p.defaultValue) for p in screen.parameters] == [("minimum", "int", "2")]
    assert [(p.key, p.valueType, p.defaultValue) for p in size.parameters] == [
        ("weight", "float", "0.1"),
        ("label", "string", "core"),
    ]


def test_get_service_info_errors_when_no_algorithm_is_loaded():
    server, channel, client = _serve(ServiceWorker(None))
    try:
        with pytest.raises(grpc.RpcError) as raised:
            client.get_service_info(worker_service_pb.GetServiceInfoRequest())
    finally:
        channel.close()
        server.stop(None)
    status = raised.value
    assert isinstance(status, grpc.Call)
    assert status.code() == grpc.StatusCode.FAILED_PRECONDITION
    assert status.details() == NO_ALGORITHM


def test_startup_refuses_a_missing_algorithm_path():
    with pytest.raises(SystemExit, match=ALGORITHM_FILE):
        algorithm_path({})


def test_service_image_algorithm_names_handle_data():
    path = Path(__file__).resolve().parents[1] / "service" / "algorithm.py"
    algorithm = Algorithm.from_file_path(str(path))
    response = _info(ServiceWorker(algorithm, str(path)))
    reported = response.algorithm
    assert reported is not None
    assert [fn.name for fn in reported.functions] == ["handle_data"]
    assert reported.functions[0].parallelExecution is False
    assert [(p.key, p.valueType, p.defaultValue) for p in reported.functions[0].parameters] == [
        ("short_window", "int", "10"),
        ("long_window", "int", "30"),
        ("cash_reserve", "float", "0.05"),
        ("max_positions", "int", "10"),
    ]
