"""A broken algorithm file is named before a session exists."""

import sys

from datetime import date
from pathlib import Path
from unittest.mock import MagicMock
from unittest.mock import patch

import grpc
import pytest

from foreverbull_cli.bull.backtest import algorithm_import_failure
from foreverbull_cli.bull.backtest import algorithm_import_sentence
from foreverbull_cli.bull.backtest import algorithm_load_error
from foreverbull_cli.bull.backtest import backtest
from foreverbull_cli.bull.cli import cli
from foreverbull_cli.bull.typed_command import typed_command
from typer.testing import CliRunner

from foreverbull.models.service import Algorithm
from foreverbull.pb.foreverbull.backtest.service.v1 import backtest_pb as backtest_service_pb
from foreverbull.pb.foreverbull.backtest.service.v1 import session_pb as session_service_pb
from foreverbull.pb.foreverbull.backtest.v1 import backtest_pb
from foreverbull.pb.foreverbull.backtest.v1 import execution_pb
from foreverbull.pb.foreverbull.backtest.v1 import session_pb
from foreverbull.pb.pb_utils import from_pydate_to_proto_date


pytestmark = pytest.mark.usefixtures("fb_env")

START = date(2020, 1, 1)
END = date(2020, 1, 31)


class _MissingBacktest(grpc.RpcError):
    def __init__(self) -> None:
        self._code = grpc.StatusCode.NOT_FOUND

    def code(self):
        return self._code

    def details(self):
        return "backtest typo not found"


def _backtest() -> backtest_pb.Backtest:
    return backtest_pb.Backtest(
        name="demo",
        benchmark="SPY",
        provider="yahoo",
        periods=[
            backtest_pb.Backtest.Period(
                start_date=from_pydate_to_proto_date(START),
                end_date=from_pydate_to_proto_date(END),
            )
        ],
    )


def _period() -> execution_pb.Period:
    return execution_pb.Period(
        date=from_pydate_to_proto_date(END),
        portfolio_value=104200.0,
        starting_cash=100_000.0,
        starting_value=0.0,
        ending_value=90_000.0,
        algorithm_period_return=0.042,
        max_drawdown=-0.068,
        sharpe=1.35,
        sortino=1.1,
        benchmark_period_return=0.031,
        longs_count=2,
    )


def _load_error(path: str) -> BaseException:
    with pytest.raises(Exception) as caught:
        Algorithm.from_file_path(path)
    return caught.value


def _argv(path: str, *extra: str) -> list[str]:
    return ["/opt/venv/bin/fbull", "backtest", "run", "demo", path, *extra]


def test_typed_command_uses_the_program_name_not_its_path(monkeypatch):
    monkeypatch.setattr(
        sys,
        "argv",
        ["/opt/venv/bin/fbull", "backtest", "run", "demo", "crossover.py", "--start", "2020-01-10"],
    )
    assert typed_command() == "fbull backtest run demo crossover.py --start 2020-01-10"


def test_typed_command_quotes_a_path_that_contains_a_space(monkeypatch):
    monkeypatch.setattr(
        sys,
        "argv",
        ["/opt/venv/bin/fbull", "backtest", "run", "demo", "/tmp/my algo.py"],
    )
    assert typed_command() == "fbull backtest run demo '/tmp/my algo.py'"


def test_import_failure_names_a_missing_module(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("import not_a_real_module_bdd\n", encoding="utf-8")
    line, exception_type, message = algorithm_import_failure(str(path), _load_error(str(path)))
    assert line == 1
    assert exception_type == "ModuleNotFoundError"
    assert message == "No module named 'not_a_real_module_bdd'"


def test_import_failure_names_the_line_that_raised(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("\n\nraise ValueError('need a: number')\n", encoding="utf-8")
    line, exception_type, message = algorithm_import_failure(str(path), _load_error(str(path)))
    assert (line, exception_type, message) == (3, "ValueError", "need a: number")


def test_import_failure_keeps_the_line_inside_the_user_file(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("def inner():\n    raise RuntimeError('inside')\ninner()\n", encoding="utf-8")
    line, exception_type, message = algorithm_import_failure(str(path), _load_error(str(path)))
    assert (line, exception_type, message) == (2, "RuntimeError", "inside")


def test_import_failure_names_the_user_line_when_another_module_raises(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("import json\njson.loads('not-json')\n", encoding="utf-8")
    line, exception_type, message = algorithm_import_failure(str(path), _load_error(str(path)))
    assert line == 2
    assert exception_type == "JSONDecodeError"
    assert message == "Expecting value: line 1 column 1 (char 0)"


def test_import_failure_names_a_syntax_error_line(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("x = 1\n(\n", encoding="utf-8")
    sentence = algorithm_load_error(str(path), _load_error(str(path)), "fbull backtest run demo file.py")
    assert sentence == (
        f"Couldn't load the algorithm in {path}: line 2 raised SyntaxError: '(' was never closed. "
        "Fix that line, then run `fbull backtest run demo file.py` again."
    )


def test_import_failure_resolves_a_relative_path(tmp_path: Path, monkeypatch):
    monkeypatch.chdir(tmp_path)
    Path("broken_algorithm.py").write_text(
        "class BoomError(Exception):\n    pass\nraise BoomError('stop now')\n",
        encoding="utf-8",
    )
    line, exception_type, message = algorithm_import_failure("broken_algorithm.py", _load_error("broken_algorithm.py"))
    assert (line, exception_type, message) == (3, "BoomError", "stop now")


def test_sentence_strips_one_trailing_period(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("raise ValueError('need a number.')\n", encoding="utf-8")
    sentence = algorithm_load_error(str(path), _load_error(str(path)), "fbull backtest run demo file.py")
    assert sentence == (
        f"Couldn't load the algorithm in {path}: line 1 raised ValueError: need a number. "
        "Fix that line, then run `fbull backtest run demo file.py` again."
    )


def test_sentence_drops_the_colon_when_the_message_is_empty(tmp_path: Path):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("\n\nraise ValueError()\n", encoding="utf-8")
    sentence = algorithm_load_error(str(path), _load_error(str(path)), "fbull backtest run demo file.py")
    assert sentence == (
        f"Couldn't load the algorithm in {path}: line 3 raised ValueError. "
        "Fix that line, then run `fbull backtest run demo file.py` again."
    )


def test_sentence_without_a_line_strips_one_trailing_period():
    try:
        raise RuntimeError("stopped.")
    except RuntimeError as exc:
        sentence = algorithm_load_error("/tmp/algo.py", exc, "fbull backtest run demo /tmp/algo.py")
    assert sentence == (
        "Couldn't load the algorithm in /tmp/algo.py: RuntimeError: stopped. "
        "Fix the file, then run `fbull backtest run demo /tmp/algo.py` again."
    )


def test_sentence_without_a_line_drops_the_colon_when_the_message_is_empty():
    try:
        raise RuntimeError()
    except RuntimeError as exc:
        sentence = algorithm_load_error("/tmp/algo.py", exc, "fbull backtest run demo /tmp/algo.py")
    assert sentence == (
        "Couldn't load the algorithm in /tmp/algo.py: RuntimeError. "
        "Fix the file, then run `fbull backtest run demo /tmp/algo.py` again."
    )


def test_import_sentence_keeps_a_multiline_message():
    sentence = algorithm_import_sentence(
        "/tmp/broken_algorithm.py", 4, "ValueError", "a\nb", "fbull backtest run demo x"
    )
    assert sentence == (
        "Couldn't load the algorithm in /tmp/broken_algorithm.py: line 4 raised ValueError: a\nb. "
        "Fix that line, then run `fbull backtest run demo x` again."
    )


def _invoke_run(path: str, argv: list[str]):
    """The full fbull command, including its logging callback."""
    with (
        patch("foreverbull.broker.backtest.get", return_value=_backtest()) as get,
        patch("foreverbull.broker.backtest.create_session") as create_session,
        patch("foreverbull.broker.backtest.get_execution") as get_execution,
    ):
        result = CliRunner().invoke(cli, ["backtest", "run", "demo", path, *argv])
    return result, get, create_session, get_execution


def test_run_prints_the_import_sentence_and_opens_no_session(tmp_path: Path, monkeypatch):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("import not_a_real_module_bdd\n", encoding="utf-8")
    command_args = _argv(str(path))
    monkeypatch.setattr(sys, "argv", command_args)
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    result, get, create_session, get_execution = _invoke_run(str(path), [])
    assert result.exit_code == 1
    assert result.stderr == (
        f"Couldn't load the algorithm in {path}: line 1 raised ModuleNotFoundError: "
        "No module named 'not_a_real_module_bdd'. "
        f"Fix that line, then run `fbull backtest run demo {path}` again.\n"
    )
    assert result.stdout == ""
    assert "Traceback" not in result.stderr
    get.assert_called_once_with("demo")
    create_session.assert_not_called()
    get_execution.assert_not_called()


def test_run_names_any_exception_and_the_command_as_typed(tmp_path: Path, monkeypatch):
    path = tmp_path / "broken_algorithm.py"
    path.write_text("\n\nraise ValueError('need a: number')\n", encoding="utf-8")
    command_args = _argv(str(path), "--start", "2020-01-10")
    monkeypatch.setattr(sys, "argv", command_args)
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    result, _, create_session, get_execution = _invoke_run(str(path), ["--start", "2020-01-10"])
    assert result.exit_code == 1
    assert result.stderr == (
        f"Couldn't load the algorithm in {path}: line 3 raised ValueError: need a: number. "
        f"Fix that line, then run `fbull backtest run demo {path} --start 2020-01-10` again.\n"
    )
    assert result.stdout == ""
    create_session.assert_not_called()
    get_execution.assert_not_called()


def test_run_quotes_an_algorithm_path_that_contains_a_space(tmp_path: Path, monkeypatch):
    path = tmp_path / "my algo.py"
    path.write_text("import not_a_real_module_bdd\n", encoding="utf-8")
    monkeypatch.setattr(sys, "argv", ["/opt/venv/bin/fbull", "backtest", "run", "demo", str(path)])
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    result, _, create_session, get_execution = _invoke_run(str(path), [])
    assert result.exit_code == 1
    assert result.stderr == (
        f"Couldn't load the algorithm in {path}: line 1 raised ModuleNotFoundError: "
        "No module named 'not_a_real_module_bdd'. "
        f"Fix that line, then run `fbull backtest run demo '{path}'` again.\n"
    )
    assert result.stdout == ""
    create_session.assert_not_called()
    get_execution.assert_not_called()


def test_run_names_a_file_that_has_no_algorithm(tmp_path: Path, monkeypatch):
    path = tmp_path / "empty_algorithm.py"
    path.write_text("x = 1\n", encoding="utf-8")
    monkeypatch.setattr(sys, "argv", ["/opt/venv/bin/fbull", "backtest", "run", "demo", str(path)])
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    result, _, create_session, get_execution = _invoke_run(str(path), [])
    assert result.exit_code == 1
    assert result.stderr == (
        f"Couldn't load the algorithm in {path}: ConfigurationError: No algorithm found in {path}. "
        f"Fix the file, then run `fbull backtest run demo {path}` again.\n"
    )
    create_session.assert_not_called()
    get_execution.assert_not_called()


def test_run_names_a_missing_algorithm_file(tmp_path: Path, monkeypatch):
    path = tmp_path / "missing_algorithm.py"
    monkeypatch.setattr(sys, "argv", ["/opt/venv/bin/fbull", "backtest", "run", "demo", str(path)])
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    result, _, create_session, get_execution = _invoke_run(str(path), [])
    assert result.exit_code == 1
    assert result.stderr == (
        f"Couldn't find the algorithm file {path}. Check the path, then run `fbull backtest run demo {path}` again.\n"
    )
    create_session.assert_not_called()
    get_execution.assert_not_called()


def test_run_loads_a_valid_algorithm_before_opening_a_session(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    order: list[str] = []

    def load(path: str):
        order.append("load")
        assert path == "demo.py"
        return True

    def create_session(name: str):
        order.append("session")
        assert name == "demo"
        return iter([backtest_service_pb.CreateSessionResponse(session=session_pb.Session(port=7878))])

    session = MagicMock()
    session.backtest = _backtest()
    session.run_execution.return_value = iter(
        [("exec-1", session_service_pb.RunExecutionResponse(num_current_period=1, num_total_periods=1))]
    )
    with (
        patch("foreverbull_cli.bull.backtest.Foreverbull") as foreverbull,
        patch("foreverbull.models.Algorithm.from_file_path", side_effect=load),
        patch("foreverbull.broker.backtest.create_session", side_effect=create_session),
        patch("foreverbull.broker.backtest.get", return_value=_backtest()),
        patch(
            "foreverbull.broker.backtest.get_execution",
            return_value=(
                execution_pb.Execution(id="exec-1", backtest="demo", session="sess-1"),
                [_period()],
                [],
                "yahoo",
            ),
        ),
    ):
        foreverbull.return_value.backtest_session.return_value.__enter__.return_value = session
        result = CliRunner().invoke(backtest, ["run", "demo", "demo.py"])
    assert result.exit_code == 0, result.stdout + result.stderr
    assert order == ["load", "session"]
    foreverbull.assert_called_once_with(True)


def test_dry_run_does_not_import_the_algorithm():
    with (
        patch("foreverbull.broker.backtest.get", return_value=_backtest()),
        patch("foreverbull.broker.backtest.create_session") as create_session,
        patch("foreverbull.models.Algorithm.from_file_path") as from_file_path,
    ):
        result = CliRunner().invoke(backtest, ["run", "demo", "missing.py", "--dry"])
    assert result.exit_code == 0
    assert "Dry Run" in result.stdout
    from_file_path.assert_not_called()
    create_session.assert_not_called()


def test_missing_backtest_does_not_import_the_algorithm(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with (
        patch("foreverbull.broker.backtest.get", side_effect=_MissingBacktest()),
        patch("foreverbull.models.Algorithm.from_file_path") as from_file_path,
        patch("foreverbull.broker.backtest.create_session") as create_session,
    ):
        result = CliRunner().invoke(backtest, ["run", "typo", "missing.py"])
    assert result.exit_code == 1
    assert "no backtest named 'typo'" in result.stdout
    from_file_path.assert_not_called()
    create_session.assert_not_called()
