import time

from concurrent import futures
from multiprocessing import get_start_method
from multiprocessing import set_start_method
from pathlib import Path

import grpc
import pytest

from cookiecutter.main import cookiecutter
from foreverbull_zipline.engine import Engine
from foreverbull_zipline.session_service import SessionServiceServicer

from foreverbull import models
from foreverbull.foreverbull import Foreverbull
from foreverbull.pb.foreverbull.backtest.service.v1 import backtest_pb_grpc as backtest_service_pb_grpc
from foreverbull.pb.foreverbull.backtest.service.v1 import engine_pb_grpc as engine_service_pb_grpc
from foreverbull.pb.foreverbull.backtest.service.v1 import session_pb_grpc as session_service_pb_grpc
from foreverbull.pb.foreverbull.backtest.v1 import backtest_pb
from foreverbull.pb.foreverbull.backtest.v1 import execution_pb
from foreverbull.pb.foreverbull.backtest.v1 import session_pb
from tests.session_broker import Broker


def _free_grpc_port(server: grpc.Server) -> int:
    port = server.add_insecure_port("[::]:0")
    if port == 0:
        raise RuntimeError("grpc server did not bind a port")
    return port


@pytest.fixture(scope="session")
def spawn_process():
    method = get_start_method()
    if method != "spawn":
        set_start_method("spawn", force=True)


@pytest.fixture
def engine_stub():
    engine = Engine()
    engine.start()
    assert engine.is_ready.wait(5.0), "engine never became ready"
    server = grpc.server(thread_pool=futures.ThreadPoolExecutor())
    servicer = SessionServiceServicer(engine)
    engine_service_pb_grpc.EngineSessionServiceSync.add_to_server(servicer, server)
    port = _free_grpc_port(server)
    server.start()
    time.sleep(1)
    yield engine_service_pb_grpc.EngineSessionClientSync(grpc.insecure_channel(f"localhost:{port}"))
    server.stop(None)
    engine.stop()
    engine.join()


@pytest.fixture
def broker_session_stub(engine_stub: engine_service_pb_grpc.EngineSessionClientSync, fb_database):
    connection, _ = fb_database
    server = grpc.server(thread_pool=futures.ThreadPoolExecutor())
    port = _free_grpc_port(server)
    bs = Broker(engine_stub, connection=connection, port=port)
    backtest_service_pb_grpc.BacktestServicerServiceSync.add_to_server(bs, server)
    session_service_pb_grpc.SessionServicerServiceSync.add_to_server(bs, server)
    server.start()
    yield backtest_service_pb_grpc.BacktestServicerClientSync(grpc.insecure_channel(f"localhost:{port}"))
    server.stop(None)


@pytest.fixture(scope="session")
def simple_crossover_path(tmp_path_factory):
    output = tmp_path_factory.mktemp("simple")
    cookiecutter(
        str(Path(__file__).resolve().parents[2] / "templates" / "simple"),
        no_input=True,
        extra_context={
            "project_name": "simple",
            "project_slug": "simple",
            "install_dependencies": False,
            "run_setup": False,
        },
        output_dir=str(output),
        overwrite_if_exists=True,
    )
    return output / "simple" / "crossover.py"


def test_baseline_performance(
    spawn_process,
    broker_session_stub: backtest_service_pb_grpc.BacktestServicerClientSync,
    simple_crossover_path,
    execution: execution_pb.Execution,
    foreverbull_bundle,
    baseline_performance,
):
    foreverbull = Foreverbull(models.Algorithm.from_file_path(str(simple_crossover_path)))
    with foreverbull.backtest_session(backtest_pb.Backtest(), session_pb.Session()) as backtest:
        periods = [
            p
            for p in backtest.run_execution(
                start=execution.start_date,
                end=execution.end_date,
            )
        ]
        assert periods

        _, df = foreverbull.get_execution("demo")

        baseline_performance = baseline_performance[df.columns]
        if not baseline_performance.equals(df):
            baseline_performance.to_json("baseline.json")
            df.to_json("result.json")

        assert baseline_performance.equals(df), "Baseline performance does not match."
