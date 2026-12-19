"""A broker that does not answer is one sentence, for every fbull command."""

import shlex
import socket
import sys

from contextlib import contextmanager
from datetime import date
from pathlib import Path
from unittest.mock import MagicMock
from unittest.mock import patch

import grpc
import pytest

from foreverbull_cli.bull.cli import cli
from foreverbull_cli.bull.unreachable import run_disconnect_sentence
from foreverbull_cli.bull.unreachable import unreachable_sentence

from foreverbull.pb.foreverbull import common_pb
from foreverbull.pb.foreverbull.backtest.service.v1 import backtest_pb as backtest_service_pb
from foreverbull.pb.foreverbull.backtest.service.v1 import session_pb as session_service_pb
from foreverbull.pb.foreverbull.backtest.v1 import backtest_pb
from foreverbull.pb.foreverbull.backtest.v1 import session_pb
from foreverbull.pb.foreverbull.strategy.service.v1 import strategy_service_pb
from foreverbull.pb.pb_utils import from_pydate_to_proto_date


class _Rpc(grpc.RpcError):
    def __init__(self, details: str, code: grpc.StatusCode):
        self._details = details
        self._code = code

    def code(self):
        return self._code

    def details(self):
        return self._details


def _sentence(address: str, args: list[str]) -> str:
    return unreachable_sentence(address, "fbull " + shlex.join(args))


def _invoke(monkeypatch, tmp_path: Path, args: list[str], address: str):
    """Run fbull the way the script does, so the entry point sees the error."""
    monkeypatch.setattr(sys, "argv", ["fbull", *args])
    monkeypatch.setattr(sys, "excepthook", sys.__excepthook__)
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.setenv("FOREVERBULL_BROKER_ADDRESS", address)
    monkeypatch.delenv("FOREVERBULL_TOKEN", raising=False)
    monkeypatch.delenv("FOREVERBULL_CONFIG", raising=False)
    with pytest.raises(SystemExit) as raised:
        cli()
    return raised.value.code


def test_unreachable_sentence_names_the_address_and_the_typed_command():
    sentence = unreachable_sentence("127.0.0.1:9", "fbull backtest list")
    assert sentence == (
        "Couldn't reach foreverbull at 127.0.0.1:9. Check the address. For a local install, run "
        "`fbenv status` to check that the environment is running, then run `fbull backtest list` again."
    )


@pytest.mark.parametrize(
    "args",
    [
        ["backtest", "list"],
        ["backtest", "get", "demo"],
        ["backtest", "run", "demo", "algo.py"],
        ["strategy", "status", "mean-rev"],
    ],
)
def test_a_closed_port_is_one_sentence_on_stderr(monkeypatch, tmp_path, capsys, args):
    with socket.socket() as closed:
        closed.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{closed.getsockname()[1]}"
        code = _invoke(monkeypatch, tmp_path, args, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == _sentence(address, args) + "\n"
    assert "Traceback" not in captured.err
    assert "StatusCode" not in captured.err
    assert captured.out == ""
    assert not (tmp_path / ".foreverbull").exists()


def test_backtest_create_unavailable_is_the_same_sentence(monkeypatch, tmp_path, capsys):
    path = tmp_path / "backtest.yaml"
    path.write_text(
        "name: from_file\nbenchmark: QQQ\nprovider: yahoo\n"
        "periods:\n- start_date: '2021-01-01'\n  end_date: '2021-01-31'\n"
        "  assets:\n  - {symbol: AAPL, enabled: true}\n",
        encoding="utf-8",
    )
    args = ["backtest", "create", "--file", str(path), "--provider", "yahoo"]
    address = "127.0.0.1:9"
    broken = _Rpc("failed to connect to all addresses", grpc.StatusCode.UNAVAILABLE)
    with patch("foreverbull.broker.backtest.create", side_effect=broken):
        code = _invoke(monkeypatch, tmp_path, args, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == _sentence(address, args) + "\n"
    assert "✖" not in captured.out
    assert "failed to connect" not in captured.out
    assert "failed to connect" not in captured.err
    assert not (tmp_path / ".foreverbull").exists()


def _create_stored_then_drop(**_kwargs):
    yield backtest_service_pb.CreateBacktestResponse(
        CREATING=common_pb.Step(state=common_pb.State.COMPLETED),
    )
    raise _Rpc("failed to connect to all addresses", grpc.StatusCode.UNAVAILABLE)


def test_backtest_create_unavailable_after_save_names_the_partial_backtest(monkeypatch, tmp_path, capsys):
    path = tmp_path / "backtest.yaml"
    path.write_text(
        "name: from_file\nbenchmark: QQQ\nprovider: yahoo\n"
        "periods:\n- start_date: '2021-01-01'\n  end_date: '2021-01-31'\n"
        "  assets:\n  - {symbol: AAPL, enabled: true}\n",
        encoding="utf-8",
    )
    args = ["backtest", "create", "--file", str(path), "--provider", "yahoo"]
    address = "127.0.0.1:9"
    command = "fbull " + shlex.join(args)
    with (
        patch("foreverbull.broker.backtest.create", side_effect=_create_stored_then_drop),
        patch("foreverbull.broker.backtest.delete") as delete,
    ):
        code = _invoke(monkeypatch, tmp_path, args, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        f"Lost the connection to foreverbull at {address} after backtest 'from_file' was saved, "
        "so it may be only partly saved. Run `fbenv status` to check that the environment is running, "
        f"then delete it with `fbull backtest delete from_file` and run `{command}` again.\n"
    )
    delete.assert_not_called()
    assert not (tmp_path / ".foreverbull").exists()


def _experiment_then_drop(**_kwargs):
    yield strategy_service_pb.CreateExperimentResponse(
        QUEUED=common_pb.Step(state=common_pb.State.COMPLETED),
    )
    raise _Rpc("failed to connect to all addresses", grpc.StatusCode.UNAVAILABLE)


def test_strategy_experiment_unavailable_before_a_response_is_the_plain_sentence(monkeypatch, tmp_path, capsys):
    args = ["strategy", "experiment", "mean-rev", "--backtest", "spy"]
    address = "127.0.0.1:9"
    broken = _Rpc("failed to connect to all addresses", grpc.StatusCode.UNAVAILABLE)
    with patch("foreverbull.broker.strategy.create_experiment", side_effect=broken):
        code = _invoke(monkeypatch, tmp_path, args, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == _sentence(address, args) + "\n"


def test_strategy_experiment_unavailable_after_a_response_names_the_experiment(monkeypatch, tmp_path, capsys):
    args = ["strategy", "experiment", "mean-rev", "--backtest", "spy"]
    address = "127.0.0.1:9"
    with patch("foreverbull.broker.strategy.create_experiment", side_effect=_experiment_then_drop):
        code = _invoke(monkeypatch, tmp_path, args, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        f"Lost the connection to foreverbull at {address} while creating the experiment, "
        "so it may have been saved. Run `fbenv status` to check that the environment is running, "
        "then run `fbull strategy experiments mean-rev` to see whether it was saved.\n"
    )


_SESSION_ID = "11111111-2222-3333-4444-555555555555"
_EXECUTION_ID = "01234567-89ab-cdef-0123-456789abcdef"
_RUN_ARGS = ["backtest", "run", "demo", "algo.py"]


def _demo_backtest() -> backtest_pb.Backtest:
    start = date(2020, 1, 1)
    end = date(2020, 1, 31)
    return backtest_pb.Backtest(
        name="demo",
        benchmark="SPY",
        provider="yahoo",
        periods=[
            backtest_pb.Backtest.Period(
                start_date=from_pydate_to_proto_date(start),
                end_date=from_pydate_to_proto_date(end),
                assets=[backtest_pb.Backtest.Period.Asset(symbol="AAPL", enabled=True)],
            )
        ],
    )


def _period():
    return session_service_pb.RunExecutionResponse(num_current_period=1, num_total_periods=2)


def _drop():
    raise _Rpc("failed to connect to all addresses", grpc.StatusCode.UNAVAILABLE)


@contextmanager
def _patched_run(create_session):
    """Broker calls for one `fbull backtest run`, with the session left open to the test."""
    live = MagicMock()
    foreverbull = MagicMock()
    entered = foreverbull.return_value.backtest_session.return_value
    entered.__enter__.return_value = live
    entered.__exit__.return_value = False
    get_execution = MagicMock()
    with (
        patch("foreverbull.broker.backtest.get", return_value=_demo_backtest()),
        patch("foreverbull.models.Algorithm.from_file_path", return_value=True),
        patch("foreverbull.broker.backtest.create_session", side_effect=create_session) as create,
        patch("foreverbull_cli.bull.backtest.Foreverbull", foreverbull),
        patch("foreverbull.broker.backtest.get_execution", get_execution),
    ):
        yield {
            "create_session": create,
            "foreverbull": foreverbull,
            "run_execution": live.run_execution,
            "get_execution": get_execution,
            "live": live,
        }


def _creating_then_drop(*_args, **_kwargs):
    # Sent before the session row is inserted.
    yield backtest_service_pb.CreateSessionResponse(
        CREATING=common_pb.Step(state=common_pb.State.RUNNING),
    )
    _drop()


def test_backtest_run_unavailable_before_a_session_keeps_the_plain_sentence(monkeypatch, tmp_path, capsys):
    address = "127.0.0.1:9"
    with _patched_run(_creating_then_drop) as mocks:
        code = _invoke(monkeypatch, tmp_path, _RUN_ARGS, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == _sentence(address, _RUN_ARGS) + "\n"
    # The live display starts on the first frame and is cleared with the sentence.
    assert captured.out.strip() == ""
    assert "Creating" not in captured.out
    assert "Traceback" not in captured.err
    assert "Lost the connection" not in captured.err
    mocks["create_session"].assert_called_once()
    mocks["foreverbull"].assert_not_called()
    mocks["get_execution"].assert_not_called()
    assert not (tmp_path / ".foreverbull").exists()


def _session_stored(*_args, **_kwargs):
    yield backtest_service_pb.CreateSessionResponse(
        CREATING=common_pb.Step(state=common_pb.State.COMPLETED),
        session=session_pb.Session(id=_SESSION_ID, backtest="demo"),
    )
    _drop()


def test_backtest_run_unavailable_after_the_session_names_the_session(monkeypatch, tmp_path, capsys):
    address = "127.0.0.1:9"
    command = "fbull " + shlex.join(_RUN_ARGS)
    with _patched_run(_session_stored) as mocks:
        code = _invoke(monkeypatch, tmp_path, _RUN_ARGS, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        f"Lost the connection to foreverbull at {address} after backtest session {_SESSION_ID} was created, "
        "before an execution started. Run `fbenv status` to check that the environment is running, "
        f"then run `{command}` again.\n"
    )
    assert "Couldn't reach foreverbull" not in captured.err
    assert _EXECUTION_ID not in captured.err
    mocks["create_session"].assert_called_once()
    mocks["foreverbull"].assert_not_called()
    mocks["run_execution"].assert_not_called()
    mocks["get_execution"].assert_not_called()


def _session_stored_without_id(*_args, **_kwargs):
    yield backtest_service_pb.CreateSessionResponse(
        session=session_pb.Session(backtest="demo"),
    )
    _drop()


def test_backtest_run_unavailable_after_a_session_without_an_id(monkeypatch, tmp_path, capsys):
    address = "127.0.0.1:9"
    command = "fbull " + shlex.join(_RUN_ARGS)
    with _patched_run(_session_stored_without_id):
        code = _invoke(monkeypatch, tmp_path, _RUN_ARGS, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        f"Lost the connection to foreverbull at {address} after the backtest session was created, "
        "before an execution started. Run `fbenv status` to check that the environment is running, "
        f"then run `{command}` again.\n"
    )


def _session_ready(*_args, **_kwargs):
    yield backtest_service_pb.CreateSessionResponse(
        session=session_pb.Session(id=_SESSION_ID, port=7878, backtest="demo"),
    )


def test_backtest_run_unavailable_after_create_names_no_execution_id(monkeypatch, tmp_path, capsys):
    address = "127.0.0.1:9"

    def created_then_drop(*_args, **_kwargs):
        # The row exists, but no period has yielded the id to the command.
        mocks["live"].execution_created = True
        _drop()

    with _patched_run(_session_ready) as mocks:
        mocks["run_execution"].side_effect = created_then_drop
        code = _invoke(monkeypatch, tmp_path, _RUN_ARGS, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        f"Lost the connection to foreverbull at {address} after the run started, "
        "so the execution may still be saved or running. "
        "Run `fbenv status` to check that the environment is running, "
        "then run `fbull backtest executions --backtest demo` to see it.\n"
    )
    assert _EXECUTION_ID not in captured.err
    assert _SESSION_ID not in captured.err
    mocks["create_session"].assert_called_once()
    mocks["run_execution"].assert_called_once()
    mocks["get_execution"].assert_not_called()


def _yield_then_drop(*_args, **_kwargs):
    yield (_EXECUTION_ID, _period())
    _drop()


def test_backtest_run_unavailable_after_a_period_names_the_execution(monkeypatch, tmp_path, capsys):
    address = "127.0.0.1:9"
    with _patched_run(_session_ready) as mocks:
        mocks["run_execution"].side_effect = _yield_then_drop
        code = _invoke(monkeypatch, tmp_path, _RUN_ARGS, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        f"Lost the connection to foreverbull at {address} during execution {_EXECUTION_ID}, "
        "so it may still be saved or running. "
        "Run `fbenv status` to check that the environment is running, "
        f"then run `fbull backtest execution {_EXECUTION_ID}` to inspect it.\n"
    )
    mocks["run_execution"].assert_called_once()
    mocks["get_execution"].assert_not_called()
    mocks["create_session"].assert_called_once()


def _one_period(*_args, **_kwargs):
    yield (_EXECUTION_ID, _period())


def test_backtest_run_unavailable_reading_the_finished_execution_names_it(monkeypatch, tmp_path, capsys):
    address = "127.0.0.1:9"
    with _patched_run(_session_ready) as mocks:
        mocks["run_execution"].side_effect = _one_period
        mocks["get_execution"].side_effect = _Rpc("failed to connect to all addresses", grpc.StatusCode.UNAVAILABLE)
        code = _invoke(monkeypatch, tmp_path, _RUN_ARGS, address)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        f"Lost the connection to foreverbull at {address} while reading execution {_EXECUTION_ID}. "
        "The run finished on foreverbull and its result is saved. "
        "Run `fbenv status` to check that the environment is running, "
        f"then run `fbull backtest execution {_EXECUTION_ID}` to view it.\n"
    )
    assert "may still be saved" not in captured.err
    mocks["run_execution"].assert_called_once()
    mocks["get_execution"].assert_called_once_with(_EXECUTION_ID)
    mocks["create_session"].assert_called_once()


def test_run_disconnect_sentence_is_absent_before_anything_is_saved():
    assert (
        run_disconnect_sentence(
            address="127.0.0.1:9",
            command="fbull backtest run demo algo.py",
            backtest="demo",
            session_id=None,
            session_seen=False,
            execution_id=None,
            execution_created=False,
        )
        is None
    )


def test_another_grpc_status_is_not_the_unreachable_sentence(monkeypatch, tmp_path, capsys):
    monkeypatch.setattr(sys, "argv", ["fbull", "backtest", "list"])
    monkeypatch.setattr(sys, "excepthook", sys.__excepthook__)
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.setenv("FOREVERBULL_BROKER_ADDRESS", "127.0.0.1:9")
    broken = _Rpc("Socket closed", grpc.StatusCode.INTERNAL)
    with (
        patch("foreverbull.broker.backtest.list_backtests", side_effect=broken),
        pytest.raises(grpc.RpcError) as raised,
    ):
        cli()
    assert raised.value is broken
    captured = capsys.readouterr()
    assert "Couldn't reach foreverbull" not in captured.err
    assert "Couldn't reach foreverbull" not in captured.out
