"""A broker that does not answer is one sentence, for every fbull command."""

import shlex
import socket
import sys

from pathlib import Path
from unittest.mock import patch

import grpc
import pytest

from foreverbull_cli.bull.cli import cli
from foreverbull_cli.bull.unreachable import unreachable_sentence

from foreverbull.pb.foreverbull import common_pb
from foreverbull.pb.foreverbull.backtest.service.v1 import backtest_pb as backtest_service_pb
from foreverbull.pb.foreverbull.strategy.service.v1 import strategy_service_pb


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
