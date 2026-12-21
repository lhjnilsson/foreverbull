import re
import sys

from datetime import UTC
from datetime import date
from datetime import datetime
from io import StringIO
from unittest.mock import patch

import grpc
import pytest

from foreverbull_cli.bull.cli import cli
from foreverbull_cli.bull.strategy import strategy
from foreverbull_cli.bull.summary import format_drawdown
from foreverbull_cli.bull.summary import format_percent
from foreverbull_cli.bull.summary import format_ratio
from foreverbull_cli.bull.summary import format_usd
from foreverbull_cli.bull.summary import metrics_table
from foreverbull_cli.output import execution_link
from protobuf.wkt import Timestamp
from rich.console import Console
from typer.testing import CliRunner

from foreverbull.models.finance import WORKER_MARKET_DATA_DENIED
from foreverbull.models.finance import market_data_denied_line
from foreverbull.pb.foreverbull import common_pb
from foreverbull.pb.foreverbull.backtest.v1 import execution_pb
from foreverbull.pb.foreverbull.finance.v1 import marketdata_pb
from foreverbull.pb.foreverbull.strategy.service.v1 import strategy_service_pb
from foreverbull.pb.foreverbull.strategy.v1 import strategy_pb
from foreverbull.pb.pb_utils import from_pydate_to_proto_date


pytestmark = pytest.mark.usefixtures("fb_env")


def _timestamp(when: datetime | None = None) -> Timestamp:
    dt = when or datetime(2024, 3, 4, 12, 0, 0)
    if dt.tzinfo is None:
        dt = dt.replace(tzinfo=UTC)
    return Timestamp.from_datetime(dt)


def _sample_strategy(name="mean-rev") -> strategy_pb.Strategy:
    return strategy_pb.Strategy(
        id="strat-1",
        name=name,
        description="mean reversion",
        created_at=_timestamp(),
    )


def _sample_version(name="mean-rev", rev=1) -> strategy_pb.Version:
    return strategy_pb.Version(
        id="ver-1",
        strategy_id="strat-1",
        strategy_name=name,
        rev=rev,
        service_image="lhjnilsson/my-algo:local",
        created_at=_timestamp(),
    )


def _sample_stats(
    portfolio_value=1100.0,
    max_drawdown=-0.2,
    sharpe: float | None = 1.25,
    algorithm_period_return=0.05,
    benchmark_period_return: float | None = 0.03,
) -> strategy_pb.ExperimentStats:
    stats = strategy_pb.ExperimentStats(
        portfolio_value=portfolio_value,
        max_drawdown=max_drawdown,
        algorithm_period_return=algorithm_period_return,
    )
    if sharpe is not None:
        stats.sharpe = sharpe
    if benchmark_period_return is not None:
        stats.benchmark_period_return = benchmark_period_return
    return stats


def _sample_experiment(
    experiment_id="exp-1",
    backtest_name="spy",
    execution_id="exec-1",
    status=strategy_pb.Experiment.Status.COMPLETED,
    stats: strategy_pb.ExperimentStats | None = None,
) -> strategy_pb.Experiment:
    kwargs = {}
    if execution_id:
        kwargs["execution_id"] = execution_id
    if stats is not None:
        kwargs["stats"] = stats
    return strategy_pb.Experiment(
        id=experiment_id,
        strategy_id="strat-1",
        strategy_name="mean-rev",
        version_id="ver-1",
        version_rev=1,
        backtest_name=backtest_name,
        status=status,
        created_at=_timestamp(),
        **kwargs,
    )


def _sample_deployment(status=strategy_pb.Deployment.Status.RUNNING) -> strategy_pb.Deployment:
    return strategy_pb.Deployment(
        id="dep-1",
        strategy_id="strat-1",
        strategy_name="mean-rev",
        version_id="ver-1",
        version_rev=1,
        mode=strategy_pb.Deployment.Mode.PAPER,
        backend="default",
        calendar_code="XNYS",
        symbols=["SPY"],
        schedule_kind=strategy_pb.Deployment.ScheduleKind.SESSION_CLOSE,
        dry_run=True,
        status=status,
        last_session_date=from_pydate_to_proto_date(date(2024, 3, 4)),
    )


def _sample_run() -> strategy_pb.DeploymentRun:
    return strategy_pb.DeploymentRun(
        id="run-1",
        deployment_id="dep-1",
        session_date=from_pydate_to_proto_date(date(2024, 3, 4)),
        started_at=_timestamp(),
        orders=[marketdata_pb.Order(symbol="SPY", amount=1)],
        skipped=False,
    )


def _experiment_stream(entity: strategy_pb.Experiment):
    return iter(
        [
            strategy_service_pb.CreateExperimentResponse(
                QUEUED=common_pb.Step(state=common_pb.State.COMPLETED),
                RUNNING=common_pb.Step(state=common_pb.State.COMPLETED),
                COMPLETED=common_pb.Step(state=common_pb.State.COMPLETED),
                experiment=entity,
            )
        ]
    )


def test_strategy_create(runner):
    with patch("foreverbull.broker.strategy.create_strategy") as mock_create:
        mock_create.return_value = _sample_strategy()
        result = runner(strategy, ["create", "mean-rev", "--description", "mean reversion"])

    assert result.exit_code == 0
    mock_create.assert_called_once_with("mean-rev", description="mean reversion")
    assert "mean-rev" in result.stdout
    assert "strat-1" in result.stdout
    assert "mean reversion" in result.stdout


class _Rpc(grpc.RpcError):
    def __init__(self, details: str, code: grpc.StatusCode):
        self._details = details
        self._code = code

    def code(self):
        return self._code

    def details(self):
        return self._details


_ISSUES = "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
_CREATE_INTERNAL = (
    "Couldn't create strategy 'mean-rev' because foreverbull hit an internal error: "
    "postgresql://foreverbull:***@postgres:5432/foreverbull. " + _ISSUES
)
_VERSION_INTERNAL = (
    "Couldn't add a version to 'mean-rev' because foreverbull hit an internal error: the worker failed. " + _ISSUES
)
_STRATEGY_AMBIGUOUS = (
    "Several strategies named 'mean-rev' are visible to your account, so nothing was added. "
    "Run the command again with --strategy-owner <login> to choose one."
)
_SERVICE_AMBIGUOUS = (
    "Several services with image 'algo:local' are visible to your account, so nothing was added to 'mean-rev'. "
    "Run the command again with --service-owner <login> to choose one."
)
_BROKER_SENTENCE = "There's already a strategy named 'mean-rev', so nothing was created."


def test_strategy_create_via_root_cli(runner):
    with patch("foreverbull.broker.strategy.create_strategy") as mock_create:
        mock_create.return_value = _sample_strategy()
        result = runner(cli, ["strategy", "create", "mean-rev"])

    assert result.exit_code == 0
    mock_create.assert_called_once_with("mean-rev", description=None)
    assert "mean-rev" in result.stdout


def _invoke_root(monkeypatch, tmp_path, args, broken):
    monkeypatch.setattr(sys, "argv", ["fbull", *args])
    monkeypatch.setattr(sys, "excepthook", sys.__excepthook__)
    monkeypatch.setenv("HOME", str(tmp_path))
    monkeypatch.setenv("FOREVERBULL_BROKER_ADDRESS", "127.0.0.1:9")
    monkeypatch.delenv("FOREVERBULL_TOKEN", raising=False)
    monkeypatch.delenv("FOREVERBULL_CONFIG", raising=False)
    with pytest.raises(SystemExit) as raised:
        cli()
    return raised.value.code


def test_create_unavailable_is_the_entry_point_sentence(monkeypatch, tmp_path, capsys):
    broken = _Rpc("dial failed", grpc.StatusCode.UNAVAILABLE)
    with patch("foreverbull.broker.strategy.create_strategy", side_effect=broken):
        code = _invoke_root(monkeypatch, tmp_path, ["strategy", "create", "mean-rev"], broken)
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        "Couldn't reach foreverbull at 127.0.0.1:9. Check the address. For a local install, run "
        "`fbenv status` to check that the environment is running, "
        "then run `fbull strategy create mean-rev` again.\n"
    )
    assert "Traceback" not in captured.err
    assert captured.out == ""


def test_version_add_unavailable_is_the_entry_point_sentence(monkeypatch, tmp_path, capsys):
    broken = _Rpc("dial failed", grpc.StatusCode.UNAVAILABLE)
    with patch("foreverbull.broker.strategy.create_version", side_effect=broken):
        code = _invoke_root(
            monkeypatch,
            tmp_path,
            ["strategy", "version", "add", "mean-rev", "--image", "algo:local"],
            broken,
        )
    captured = capsys.readouterr()
    assert code == 1
    assert captured.err == (
        "Couldn't reach foreverbull at 127.0.0.1:9. Check the address. For a local install, run "
        "`fbenv status` to check that the environment is running, "
        "then run `fbull strategy version add mean-rev --image algo:local` again.\n"
    )
    assert "Traceback" not in captured.err
    assert captured.out == ""


def test_create_unauthenticated_is_the_entry_point_sentence(monkeypatch, tmp_path, capsys):
    broken = _Rpc("unauthorized", grpc.StatusCode.UNAUTHENTICATED)
    with patch("foreverbull.broker.strategy.create_strategy", side_effect=broken):
        code = _invoke_root(monkeypatch, tmp_path, ["strategy", "create", "mean-rev"], broken)
    captured = capsys.readouterr()
    assert code == 1
    assert "foreverbull didn't accept your token" in (captured.out + captured.err)
    assert "Traceback" not in captured.err
    assert "Traceback" not in captured.out


def test_version_add_unauthenticated_is_the_entry_point_sentence(monkeypatch, tmp_path, capsys):
    broken = _Rpc("unauthorized", grpc.StatusCode.UNAUTHENTICATED)
    with patch("foreverbull.broker.strategy.create_version", side_effect=broken):
        code = _invoke_root(
            monkeypatch,
            tmp_path,
            ["strategy", "version", "add", "mean-rev", "--image", "algo:local"],
            broken,
        )
    captured = capsys.readouterr()
    assert code == 1
    assert "foreverbull didn't accept your token" in (captured.out + captured.err)
    assert "Traceback" not in captured.err


@pytest.mark.parametrize(
    ("command", "target", "code", "details", "expected"),
    [
        (
            ["create", "mean-rev"],
            "foreverbull.broker.strategy.create_strategy",
            grpc.StatusCode.ALREADY_EXISTS,
            _BROKER_SENTENCE,
            _BROKER_SENTENCE,
        ),
        (
            ["create", "mean-rev"],
            "foreverbull.broker.strategy.create_strategy",
            grpc.StatusCode.INVALID_ARGUMENT,
            "A strategy needs a name, so nothing was created.",
            "A strategy needs a name, so nothing was created.",
        ),
        (
            ["create", "mean-rev"],
            "foreverbull.broker.strategy.create_strategy",
            grpc.StatusCode.PERMISSION_DENIED,
            "Your account can view strategies but not create them, so nothing was created.",
            "Your account can view strategies but not create them, so nothing was created.",
        ),
        (
            ["create", "mean-rev"],
            "foreverbull.broker.strategy.create_strategy",
            grpc.StatusCode.INTERNAL,
            "postgresql://foreverbull:s3cret@postgres:5432/foreverbull",
            _CREATE_INTERNAL,
        ),
        (
            ["create", "mean-rev"],
            "foreverbull.broker.strategy.create_strategy",
            grpc.StatusCode.UNKNOWN,
            "postgresql://foreverbull:s3cret@postgres:5432/foreverbull",
            _CREATE_INTERNAL,
        ),
        (
            ["version", "add", "mean-rev", "--image", "algo:local"],
            "foreverbull.broker.strategy.create_version",
            grpc.StatusCode.NOT_FOUND,
            "There's no strategy named 'mean-rev', so nothing was added.",
            "There's no strategy named 'mean-rev', so nothing was added.",
        ),
        (
            ["version", "add", "mean-rev", "--image", "algo:local"],
            "foreverbull.broker.strategy.create_version",
            grpc.StatusCode.FAILED_PRECONDITION,
            "There's no service with image 'algo:local', so nothing was added to 'mean-rev'.",
            "There's no service with image 'algo:local', so nothing was added to 'mean-rev'.",
        ),
        (
            ["version", "add", "mean-rev", "--image", "algo:local"],
            "foreverbull.broker.strategy.create_version",
            grpc.StatusCode.FAILED_PRECONDITION,
            _STRATEGY_AMBIGUOUS,
            _STRATEGY_AMBIGUOUS,
        ),
        (
            ["version", "add", "mean-rev", "--image", "algo:local"],
            "foreverbull.broker.strategy.create_version",
            grpc.StatusCode.FAILED_PRECONDITION,
            _SERVICE_AMBIGUOUS,
            _SERVICE_AMBIGUOUS,
        ),
        (
            ["version", "add", "mean-rev", "--image", "algo:local"],
            "foreverbull.broker.strategy.create_version",
            grpc.StatusCode.INTERNAL,
            "the worker failed",
            _VERSION_INTERNAL,
        ),
        (
            ["version", "add", "mean-rev", "--image", "algo:local"],
            "foreverbull.broker.strategy.create_version",
            grpc.StatusCode.UNKNOWN,
            "the worker failed",
            _VERSION_INTERNAL,
        ),
    ],
)
def test_create_and_version_add_print_the_status_on_stderr(monkeypatch, command, target, code, details, expected):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    monkeypatch.setenv("NO_COLOR", "1")
    with patch(target, side_effect=_Rpc(details, code)):
        result = CliRunner().invoke(strategy, command)
    assert result.exit_code == 1
    assert result.stderr == expected + "\n"
    assert result.stdout == ""
    assert "Traceback" not in result.stderr
    assert "s3cret" not in result.stderr


def test_version_add_help_says_ready_is_for_the_experiment(runner):
    result = runner(strategy, ["version", "add", "--help"])
    assert result.exit_code == 0
    plain = re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", result.stdout)
    help_text = " ".join(plain.replace("│", " ").split())
    assert "service image for this version; it must be READY before you run an experiment" in help_text
    assert "READY service image" not in help_text
    assert "--strategy-owner" in help_text
    assert "login of the strategy owner when several strategies share this name" in help_text
    assert "--service-owner" in help_text
    assert "login of the service owner when several services share this image" in help_text


def test_strategy_version_add(runner):
    with patch("foreverbull.broker.strategy.create_version") as mock_create:
        mock_create.return_value = _sample_version()
        result = runner(
            strategy,
            ["version", "add", "mean-rev", "--image", "lhjnilsson/my-algo:local"],
        )

    assert result.exit_code == 0
    mock_create.assert_called_once_with(
        "mean-rev",
        "lhjnilsson/my-algo:local",
        parameters=None,
        strategy_owner=None,
        service_owner=None,
    )
    assert "ver-1" in result.stdout
    assert "lhjnilsson/my-algo:local" in result.stdout
    assert "1" in result.stdout


def test_strategy_version_add_parameters(runner):
    with patch("foreverbull.broker.strategy.create_version") as mock_create:
        mock_create.return_value = _sample_version()
        result = runner(
            strategy,
            [
                "version",
                "add",
                "mean-rev",
                "--image",
                "lhjnilsson/my-algo:local",
                "--parameters",
                '{"lookback": 20}',
            ],
        )

    assert result.exit_code == 0
    mock_create.assert_called_once_with(
        "mean-rev",
        "lhjnilsson/my-algo:local",
        parameters={"lookback": 20},
        strategy_owner=None,
        service_owner=None,
    )


def test_strategy_version_add_passes_owners(runner):
    with patch("foreverbull.broker.strategy.create_version") as mock_create:
        mock_create.return_value = _sample_version()
        result = runner(
            strategy,
            [
                "version",
                "add",
                "mean-rev",
                "--image",
                "lhjnilsson/my-algo:local",
                "--strategy-owner",
                "editor",
                "--service-owner",
                "other",
            ],
        )

    assert result.exit_code == 0
    mock_create.assert_called_once_with(
        "mean-rev",
        "lhjnilsson/my-algo:local",
        parameters=None,
        strategy_owner="editor",
        service_owner="other",
    )
    assert "ver-1" in result.stdout
    assert result.stderr == ""


def test_strategy_version_add_invalid_parameters(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.create_version") as mock_create:
        result = CliRunner().invoke(
            strategy,
            [
                "version",
                "add",
                "mean-rev",
                "--image",
                "lhjnilsson/my-algo:local",
                "--parameters",
                "not-json",
            ],
        )

    assert result.exit_code == 1
    assert result.output == (
        "✖ --parameters 'not-json' isn't valid JSON. Pass a JSON object, for example '{\"long_window\": 50}'.\n"
    )
    mock_create.assert_not_called()


def test_strategy_version_add_parameters_must_be_an_object(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.create_version") as mock_create:
        result = CliRunner().invoke(
            strategy,
            ["version", "add", "mean-rev", "--image", "lhjnilsson/my-algo:local", "--parameters", "[]"],
        )

    assert result.exit_code == 1
    assert isinstance(result.exception, SystemExit)
    assert result.output == (
        "✖ Parameters must be a JSON object, for example '{\"long_window\": 50}', not a list or a number.\n"
    )
    mock_create.assert_not_called()


def test_strategy_experiment_backtest(runner):
    with patch("foreverbull.broker.strategy.create_experiment") as mock_create:
        mock_create.return_value = _experiment_stream(_sample_experiment(backtest_name="spy"))
        result = runner(strategy, ["experiment", "mean-rev", "--backtest", "spy", "--rev", "1"])

    assert result.exit_code == 0
    mock_create.assert_called_once_with(
        strategy_name="mean-rev",
        backtest_name="spy",
        version_id=None,
        version_rev=1,
    )
    assert "spy" in result.stdout
    assert "exp-1" in result.stdout
    assert "COMPLETED" in result.stdout
    assert f"Link: {execution_link('exec-1')}" in result.stdout


_EXPERIMENT_ENDED = (
    "✖ Creating the experiment ended before it finished. "
    "Run `fbull strategy experiments mean-rev` to see whether it was saved."
)


@pytest.mark.parametrize(
    "frames",
    [
        [],
        [
            strategy_service_pb.CreateExperimentResponse(
                QUEUED=common_pb.Step(state=common_pb.State.COMPLETED),
                RUNNING=common_pb.Step(state=common_pb.State.RUNNING),
            )
        ],
    ],
    ids=["empty", "running"],
)
def test_strategy_experiment_fails_when_the_stream_ends_early(monkeypatch, frames):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")

    def stream(**_kwargs):
        yield from frames

    with patch("foreverbull.broker.strategy.create_experiment", side_effect=stream):
        result = CliRunner().invoke(strategy, ["experiment", "mean-rev", "--backtest", "spy", "--rev", "1"])

    assert result.exit_code == 1
    assert isinstance(result.exception, SystemExit)
    assert result.output == f"{_EXPERIMENT_ENDED}\n"
    assert "Traceback" not in result.stdout


_NO_DATA = (
    "backtest 'empty' has no data to run. Experiments don't load data on their own, "
    "so delete it with `fbull backtest delete empty`, then create it again with `fbull backtest create`."
)


class _ExperimentFailed(grpc.RpcError):
    def __init__(self, details: str, code: grpc.StatusCode = grpc.StatusCode.INTERNAL):
        self._details = details
        self._code = code

    def details(self):
        return self._details

    def code(self):
        return self._code


def _experiment_stream_failing(message: str):
    running = strategy_service_pb.CreateExperimentResponse(
        QUEUED=common_pb.Step(state=common_pb.State.COMPLETED),
        RUNNING=common_pb.Step(state=common_pb.State.RUNNING),
    )
    yield running
    yield running
    yield strategy_service_pb.CreateExperimentResponse(
        QUEUED=common_pb.Step(state=common_pb.State.COMPLETED),
        RUNNING=common_pb.Step(state=common_pb.State.FAILED, message=message),
        experiment=_sample_experiment(
            backtest_name="empty", execution_id="", status=strategy_pb.Experiment.Status.FAILED
        ),
    )
    raise _ExperimentFailed(f"run experiment: {message}")


# The launcher's refusal is the whole error: one ✖ line and exit 1, no traceback.
@pytest.mark.parametrize(
    "sentence",
    [
        (
            "foreverbull couldn't record the task as finished. Run it again. If it repeats, "
            "please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
        ),
        (
            "foreverbull couldn't confirm whether the task finished. Don't assume it completed. "
            "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
        ),
    ],
)
def test_strategy_experiment_prints_the_task_outcome_after_the_mark(monkeypatch, sentence):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.create_experiment") as mock_create:
        mock_create.return_value = _experiment_stream_failing(sentence)
        result = CliRunner().invoke(strategy, ["experiment", "mean-rev", "--backtest", "spy", "--rev", "1"])
    assert result.exit_code == 1
    assert isinstance(result.exception, SystemExit)
    assert result.stdout.count("✖") == 1
    assert result.stdout.endswith(f"✖ {sentence}\n")
    assert "run experiment:" not in result.stdout
    assert "ingest it first" not in result.stdout
    assert "Traceback" not in result.stdout


def test_strategy_experiment_backtest_without_data_fails_with_one_line(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.create_experiment") as mock_create:
        mock_create.return_value = _experiment_stream_failing(_NO_DATA)
        result = CliRunner().invoke(strategy, ["experiment", "mean-rev", "--backtest", "empty", "--rev", "1"])
    assert result.exit_code == 1
    assert isinstance(result.exception, SystemExit)
    assert result.stdout.count("✖") == 1
    assert f"✖ {_NO_DATA}" in " ".join(result.stdout.split())
    assert "run experiment:" not in result.stdout
    assert "auto-ingest" not in result.stdout
    assert "Traceback" not in result.stdout


def test_strategy_experiment_permission_denied_uses_the_backtest_line(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    wrapped = "run execution: rpc error: code = FailedPrecondition desc = " + WORKER_MARKET_DATA_DENIED
    with patch("foreverbull.broker.strategy.create_experiment") as mock_create:
        mock_create.return_value = _experiment_stream_failing(wrapped)
        result = CliRunner().invoke(strategy, ["experiment", "mean-rev", "--backtest", "spy", "--rev", "1"])
    assert result.exit_code == 1
    assert isinstance(result.exception, SystemExit)
    assert result.stdout.count("✖") == 1
    assert f"✖ {market_data_denied_line('spy')}" in " ".join(result.stdout.split())
    assert "run experiment:" not in result.stdout
    assert "run execution:" not in result.stdout
    assert "SQLAlchemy" not in result.stdout
    assert "worker" not in result.stdout.lower()
    assert "database" not in result.stdout.lower()
    assert "table" not in result.stdout.lower()
    assert "Traceback" not in result.stdout


def test_strategy_experiment_same_version_many_backtests(runner):
    with patch("foreverbull.broker.strategy.create_experiment") as mock_create:
        mock_create.side_effect = [
            _experiment_stream(
                _sample_experiment(experiment_id="exp-spy", backtest_name="spy", execution_id="exec-spy")
            ),
            _experiment_stream(
                _sample_experiment(experiment_id="exp-eu", backtest_name="eu-small", execution_id="exec-eu")
            ),
            _experiment_stream(
                _sample_experiment(
                    experiment_id="exp-cmdty",
                    backtest_name="commodities",
                    execution_id="exec-cmdty",
                )
            ),
        ]
        spy = runner(strategy, ["experiment", "mean-rev", "--backtest", "spy", "--version", "ver-1"])
        eu = runner(strategy, ["experiment", "mean-rev", "--backtest", "eu-small", "--version", "ver-1"])
        cmdty = runner(strategy, ["experiment", "mean-rev", "--backtest", "commodities", "--version", "ver-1"])

    assert spy.exit_code == eu.exit_code == cmdty.exit_code == 0
    assert mock_create.call_count == 3
    assert [call.kwargs["backtest_name"] for call in mock_create.call_args_list] == [
        "spy",
        "eu-small",
        "commodities",
    ]
    assert "spy" in spy.stdout
    assert "eu-small" in eu.stdout
    assert "commodities" in cmdty.stdout
    assert f"Link: {execution_link('exec-spy')}" in spy.stdout
    assert f"Link: {execution_link('exec-eu')}" in eu.stdout


def test_strategy_experiments(runner):
    with patch("foreverbull.broker.strategy.list_experiments") as mock_list:
        mock_list.return_value = [
            _sample_experiment(
                experiment_id="exp-spy",
                backtest_name="spy",
                execution_id="exec-spy",
                stats=_sample_stats(portfolio_value=1100.0, max_drawdown=-0.2, sharpe=1.25),
            ),
            _sample_experiment(
                experiment_id="exp-eu",
                backtest_name="eu-small",
                execution_id="exec-eu",
                stats=_sample_stats(
                    portfolio_value=980.0,
                    max_drawdown=-0.15,
                    sharpe=0.8,
                    benchmark_period_return=None,
                ),
            ),
        ]
        result = runner(strategy, ["experiments", "mean-rev"])

    assert result.exit_code == 0
    mock_list.assert_called_once_with(strategy_name="mean-rev", version_id=None, backtest_name=None)
    assert "Max drawdown" in result.stdout
    assert "Max Drawdown" not in result.stdout
    assert "End value" in result.stdout
    assert "End Value" not in result.stdout
    assert "Return" in result.stdout
    assert "Strategy" in result.stdout
    assert "mean-rev" in result.stdout
    assert "1 (ver-1)" in result.stdout
    assert "spy" in result.stdout
    assert "eu-small" in result.stdout
    assert "exec-spy" in result.stdout
    assert "exec-eu" in result.stdout
    assert "1.25" in result.stdout
    assert "1.25000" not in result.stdout
    assert "-20.0%" in result.stdout
    assert "-0.20000" not in result.stdout
    assert "$1,100.00" in result.stdout
    assert "1100.00000" not in result.stdout
    assert "0.80" in result.stdout
    assert "0.80000" not in result.stdout
    assert "-15.0%" in result.stdout
    assert "-0.15000" not in result.stdout
    assert "$980.00" in result.stdout
    assert "980.00000" not in result.stdout
    assert "+5.0%" in result.stdout
    assert "+3.0%" in result.stdout
    assert "0.05000" not in result.stdout
    assert "0.03000" not in result.stdout
    assert f"Link: {execution_link('exec-spy')}" in result.stdout
    assert f"Link: {execution_link('exec-eu')}" in result.stdout


def test_strategy_experiments_compare_one_version_two_backtests(runner):
    with patch("foreverbull.broker.strategy.list_experiments") as mock_list:
        mock_list.return_value = [
            _sample_experiment(
                experiment_id="exp-spy",
                backtest_name="spy",
                execution_id="exec-spy",
                stats=_sample_stats(portfolio_value=1100.0, max_drawdown=-0.2, sharpe=1.25),
            ),
            _sample_experiment(
                experiment_id="exp-eu",
                backtest_name="eu-small",
                execution_id="exec-eu",
                stats=_sample_stats(
                    portfolio_value=980.0,
                    max_drawdown=-0.15,
                    sharpe=0.8,
                    benchmark_period_return=0.01,
                ),
            ),
        ]
        result = runner(strategy, ["experiments", "mean-rev", "--version", "ver-1"])

    assert result.exit_code == 0
    mock_list.assert_called_once_with(strategy_name="mean-rev", version_id="ver-1", backtest_name=None)
    assert "spy" in result.stdout
    assert "eu-small" in result.stdout
    assert "1.25" in result.stdout
    assert "1.25000" not in result.stdout
    assert "0.80" in result.stdout
    assert "0.80000" not in result.stdout
    assert "$1,100.00" in result.stdout
    assert "1100.00000" not in result.stdout
    assert "$980.00" in result.stdout
    assert "980.00000" not in result.stdout
    assert "+1.0%" in result.stdout
    assert "+5.0%" in result.stdout
    assert f"Link: {execution_link('exec-spy')}" in result.stdout
    assert f"Link: {execution_link('exec-eu')}" in result.stdout


def test_strategy_experiments_filter_backtest(runner):
    with patch("foreverbull.broker.strategy.list_experiments") as mock_list:
        mock_list.return_value = [
            _sample_experiment(
                experiment_id="exp-spy",
                backtest_name="spy",
                execution_id="exec-spy",
                stats=_sample_stats(),
            ),
        ]
        result = runner(strategy, ["experiments", "mean-rev", "--backtest", "spy"])

    assert result.exit_code == 0
    mock_list.assert_called_once_with(strategy_name="mean-rev", version_id=None, backtest_name="spy")
    assert "spy" in result.stdout
    assert "eu-small" not in result.stdout


def test_strategy_experiments_empty_stats_without_execution(runner):
    with patch("foreverbull.broker.strategy.list_experiments") as mock_list:
        mock_list.return_value = [
            _sample_experiment(
                experiment_id="exp-queued",
                backtest_name="spy",
                execution_id="",
                status=strategy_pb.Experiment.Status.QUEUED,
            ),
        ]
        result = runner(strategy, ["experiments", "mean-rev"])

    assert result.exit_code == 0
    mock_list.assert_called_once_with(strategy_name="mean-rev", version_id=None, backtest_name=None)
    assert "QUEUED" in result.stdout
    assert "1.25" not in result.stdout
    assert "%" not in result.stdout
    assert "$" not in result.stdout
    assert "Link:" not in result.stdout


def _experiment_rows(stdout: str) -> dict[str, dict[str, str]]:
    """Data rows of the experiments table, keyed by the ID cell.

    Rich draws the header with a heavy rule and the body with a light one.
    """
    header: list[str] | None = None
    rows: dict[str, dict[str, str]] = {}
    for line in stdout.splitlines():
        if header is None:
            if "┃" not in line or "Sharpe" not in line:
                continue
            header = [cell.strip() for cell in line.strip().strip("┃").split("┃")]
            continue
        if "│" not in line:
            continue
        cells = [cell.strip() for cell in line.strip().strip("│").split("│")]
        if len(cells) != len(header):
            continue
        rows[cells[0]] = dict(zip(header, cells, strict=True))
    return rows


def test_strategy_experiments_formats_metrics_like_the_backtest_summary(runner):
    """Positive, negative, zero, missing, and non-finite figures use the summary formatters."""
    with patch("foreverbull.broker.strategy.list_experiments") as mock_list:
        mock_list.return_value = [
            _sample_experiment(
                experiment_id="exp-pos",
                backtest_name="spy",
                execution_id="exec-pos",
                stats=_sample_stats(
                    portfolio_value=104_200,
                    max_drawdown=-0.068,
                    sharpe=1.35,
                    algorithm_period_return=0.042,
                    benchmark_period_return=0.031,
                ),
            ),
            _sample_experiment(
                experiment_id="exp-neg",
                backtest_name="down",
                execution_id="exec-neg",
                stats=_sample_stats(
                    portfolio_value=-12.3,
                    max_drawdown=-0.01,
                    sharpe=-0.5,
                    algorithm_period_return=-0.068,
                    benchmark_period_return=-0.01,
                ),
            ),
            _sample_experiment(
                experiment_id="exp-zero",
                backtest_name="flat",
                execution_id="exec-zero",
                stats=_sample_stats(
                    portfolio_value=0.0,
                    max_drawdown=0.0,
                    sharpe=0.0,
                    algorithm_period_return=0.0,
                    benchmark_period_return=0.0,
                ),
            ),
            _sample_experiment(
                experiment_id="exp-missing",
                backtest_name="queued",
                execution_id="",
                status=strategy_pb.Experiment.Status.QUEUED,
            ),
            _sample_experiment(
                experiment_id="exp-unset",
                backtest_name="short",
                execution_id="exec-unset",
                stats=_sample_stats(
                    portfolio_value=100.0,
                    max_drawdown=0.0,
                    sharpe=None,
                    algorithm_period_return=0.0,
                    benchmark_period_return=None,
                ),
            ),
            _sample_experiment(
                experiment_id="exp-bad",
                backtest_name="broken",
                execution_id="exec-bad",
                stats=_sample_stats(
                    portfolio_value=float("inf"),
                    max_drawdown=float("nan"),
                    sharpe=float("nan"),
                    algorithm_period_return=float("-inf"),
                    benchmark_period_return=float("nan"),
                ),
            ),
        ]
        result = runner(strategy, ["experiments", "mean-rev"])

    assert result.exit_code == 0
    rows = _experiment_rows(result.stdout)
    positive = rows["exp-pos"]
    assert positive["Sharpe"] == format_ratio(1.35) == "1.35"
    assert positive["Max drawdown"] == format_drawdown(-0.068) == "-6.8%"
    assert positive["End value"] == format_usd(104_200) == "$104,200.00"
    assert positive["Return"] == format_percent(0.042) == "+4.2%"
    assert positive["Benchmark"] == format_percent(0.031) == "+3.1%"

    negative = rows["exp-neg"]
    assert negative["Sharpe"] == format_ratio(-0.5) == "-0.50"
    assert negative["Max drawdown"] == format_drawdown(-0.01) == "-1.0%"
    assert negative["End value"] == format_usd(-12.3) == "-$12.30"
    assert negative["Return"] == format_percent(-0.068) == "-6.8%"
    assert negative["Benchmark"] == format_percent(-0.01) == "-1.0%"

    zero = rows["exp-zero"]
    assert zero["Sharpe"] == "0.00"
    assert zero["Max drawdown"] == "0.0%"
    assert "+0.0%" not in zero["Max drawdown"]
    assert zero["End value"] == "$0.00"
    assert zero["Return"] == "+0.0%"
    assert zero["Benchmark"] == "+0.0%"

    missing = rows["exp-missing"]
    assert missing["Sharpe"] == ""
    assert missing["Max drawdown"] == ""
    assert missing["End value"] == ""
    assert missing["Return"] == ""
    assert missing["Benchmark"] == ""

    unset = rows["exp-unset"]
    assert unset["Sharpe"] == "-"
    assert unset["Max drawdown"] == "0.0%"
    assert unset["End value"] == "$100.00"
    assert unset["Return"] == "+0.0%"
    assert unset["Benchmark"] == "-"
    assert "0.00" not in unset["Sharpe"]

    non_finite = rows["exp-bad"]
    assert non_finite["Sharpe"] == "-"
    assert non_finite["Max drawdown"] == "-"
    assert non_finite["End value"] == "-"
    assert non_finite["Return"] == "-"
    assert non_finite["Benchmark"] == "-"
    assert "nan" not in result.stdout.lower()
    assert "inf" not in result.stdout.lower()


def _render_summary(renderable) -> str:
    buf = StringIO()
    Console(file=buf, width=120, force_terminal=False, color_system=None).print(renderable)
    return buf.getvalue()


def _summary_pair(rendered: str, left_label: str, right_label: str) -> tuple[str, str]:
    """The two values on one backtest-summary row, after their labels."""
    line = next(line for line in rendered.splitlines() if left_label in line and right_label in line)
    left, right = line.split(right_label, 1)
    return left.replace(left_label, "", 1).strip(), right.strip()


def test_strategy_experiments_return_matches_summary_return_cell(runner):
    """A total-basis session prints the same Return and Benchmark in both tables."""
    period = execution_pb.Period(
        starting_cash=6_002,
        portfolio_value=6_771,
        algorithm_period_return=0.128124,
        price_return=0.111963,
        benchmark_period_return=0.0912,
        benchmark_price_return=0.0805,
        max_drawdown=-0.05,
        sharpe=1.2,
        longs_count=1,
    )
    with patch("foreverbull.broker.strategy.list_experiments") as mock_list:
        mock_list.return_value = [
            _sample_experiment(
                experiment_id="exp-total",
                backtest_name="spy",
                execution_id="exec-total",
                stats=_sample_stats(
                    portfolio_value=period.portfolio_value,
                    max_drawdown=period.max_drawdown,
                    sharpe=period.sharpe,
                    algorithm_period_return=period.algorithm_period_return,
                    benchmark_period_return=period.benchmark_period_return,
                ),
            )
        ]
        result = runner(strategy, ["experiments", "mean-rev"])

    assert result.exit_code == 0
    row = _experiment_rows(result.stdout)["exp-total"]
    summary = _render_summary(metrics_table("SPY", [period], execution_pb.ReturnBasis.TOTAL))
    summary_return, summary_benchmark = _summary_pair(summary, "Total return", "Benchmark (SPY) total")
    assert row["Return"] == summary_return == "+12.8%"
    assert row["Benchmark"] == summary_benchmark == "+9.1%"
    price_return, price_benchmark = _summary_pair(summary, "Price return", "Benchmark (SPY) price")
    assert row["Return"] != price_return
    assert row["Benchmark"] != price_benchmark


def test_strategy_experiments_running_row_shows_last_stored_figures(runner):
    """A running row with a stored session shows those figures next to Status."""
    with patch("foreverbull.broker.strategy.list_experiments") as mock_list:
        mock_list.return_value = [
            _sample_experiment(
                experiment_id="exp-run",
                backtest_name="spy",
                execution_id="exec-run",
                status=strategy_pb.Experiment.Status.RUNNING,
                stats=_sample_stats(
                    portfolio_value=104_200,
                    max_drawdown=-0.068,
                    sharpe=1.35,
                    algorithm_period_return=0.042,
                    benchmark_period_return=0.031,
                ),
            ),
            _sample_experiment(
                experiment_id="exp-fail",
                backtest_name="eu-small",
                execution_id="exec-fail",
                status=strategy_pb.Experiment.Status.FAILED,
                stats=_sample_stats(
                    portfolio_value=980,
                    max_drawdown=-0.15,
                    sharpe=0.8,
                    algorithm_period_return=-0.02,
                    benchmark_period_return=0.01,
                ),
            ),
        ]
        result = runner(strategy, ["experiments", "mean-rev"])

    assert result.exit_code == 0
    rows = _experiment_rows(result.stdout)
    running = rows["exp-run"]
    assert running["Status"] == "RUNNING"
    assert running["Sharpe"] == "1.35"
    assert running["Max drawdown"] == "-6.8%"
    assert running["End value"] == "$104,200.00"
    assert running["Return"] == "+4.2%"
    assert running["Benchmark"] == "+3.1%"
    failed = rows["exp-fail"]
    assert failed["Status"] == "FAILED"
    assert failed["Sharpe"] == "0.80"
    assert failed["Max drawdown"] == "-15.0%"
    assert failed["End value"] == "$980.00"
    assert failed["Return"] == "-2.0%"
    assert failed["Benchmark"] == "+1.0%"


def test_strategy_deploy_dry_run(runner):
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        mock_deploy.return_value = _sample_deployment()
        result = runner(
            strategy,
            [
                "deploy",
                "mean-rev",
                "--dry-run",
                "--mode",
                "paper",
                "--rev",
                "1",
                "--symbols",
                "SPY,QQQ",
                "--calendar",
                "XNYS",
            ],
        )

    assert result.exit_code == 0
    mock_deploy.assert_called_once_with(
        strategy_name="mean-rev",
        version_id=None,
        version_rev=1,
        dry_run=True,
        confirm=False,
        skip_missed=False,
        backend=None,
        calendar_code="XNYS",
        symbols=["SPY", "QQQ"],
    )
    assert "dep-1" in result.stdout
    assert "PAPER" in result.stdout
    assert "true" in result.stdout
    assert "RUNNING" in result.stdout
    assert "XNYS" in result.stdout


def test_strategy_deploy_skip_missed_is_opt_in(runner):
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        mock_deploy.return_value = _sample_deployment()
        result = runner(strategy, ["deploy", "mean-rev", "--skip-missed"])

    assert result.exit_code == 0
    mock_deploy.assert_called_once_with(
        strategy_name="mean-rev",
        version_id=None,
        version_rev=None,
        dry_run=True,
        confirm=False,
        skip_missed=True,
        backend=None,
        calendar_code=None,
        symbols=[],
    )


def test_strategy_deploy_refuses_live(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        result = CliRunner().invoke(strategy, ["deploy", "mean-rev", "--mode", "live", "--dry-run"])

    assert result.exit_code == 1
    assert isinstance(result.exception, SystemExit)
    assert result.output == "✖ Live mode isn't supported. Deploy with --mode paper.\n"
    mock_deploy.assert_not_called()


def test_strategy_deploy_refuses_live_with_yes(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        result = CliRunner().invoke(strategy, ["deploy", "mean-rev", "--mode", "live", "--no-dry-run", "--yes"])

    assert result.exit_code == 1
    assert result.output == "✖ Live mode isn't supported. Deploy with --mode paper.\n"
    mock_deploy.assert_not_called()


def test_strategy_deploy_refuses_non_dry_run_without_yes(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        result = CliRunner().invoke(strategy, ["deploy", "mean-rev", "--no-dry-run"])

    assert result.exit_code == 1
    assert result.output == "✖ Paper PlaceOrder requires --yes or --confirm.\n"
    mock_deploy.assert_not_called()


def test_strategy_deploy_paper_place_order_yes(runner):
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        mock_deploy.return_value = _sample_deployment()
        result = runner(
            strategy,
            ["deploy", "mean-rev", "--mode", "paper", "--no-dry-run", "--backend", "alpaca-paper", "--yes"],
        )

    assert result.exit_code == 0
    mock_deploy.assert_called_once_with(
        strategy_name="mean-rev",
        version_id=None,
        version_rev=None,
        dry_run=False,
        confirm=True,
        skip_missed=False,
        backend="alpaca-paper",
        calendar_code=None,
        symbols=[],
    )


def test_strategy_deploy_paper_place_order_confirm(runner):
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        mock_deploy.return_value = _sample_deployment()
        result = runner(
            strategy,
            ["deploy", "mean-rev", "--mode", "paper", "--no-dry-run", "--backend", "alpaca-paper", "--confirm"],
        )

    assert result.exit_code == 0
    mock_deploy.assert_called_once_with(
        strategy_name="mean-rev",
        version_id=None,
        version_rev=None,
        dry_run=False,
        confirm=True,
        skip_missed=False,
        backend="alpaca-paper",
        calendar_code=None,
        symbols=[],
    )


def test_strategy_deploy_no_dry_run_requires_backend(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        result = CliRunner().invoke(strategy, ["deploy", "mean-rev", "--no-dry-run", "--yes"])

    assert result.exit_code == 1
    assert result.output == "✖ Paper PlaceOrder requires --backend <profile>.\n"
    mock_deploy.assert_not_called()


def test_strategy_deploy_no_dry_run_rejects_blank_backend(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    with patch("foreverbull.broker.strategy.deploy") as mock_deploy:
        result = CliRunner().invoke(strategy, ["deploy", "mean-rev", "--no-dry-run", "--backend", "  ", "--yes"])

    assert result.exit_code == 1
    assert result.output == "✖ Paper PlaceOrder requires --backend <profile>.\n"
    mock_deploy.assert_not_called()


_DEPLOY_NO_REV = (
    "There's no version chosen for 'mean-rev', so the deployment wasn't started. "
    "Run `fbull strategy deploy mean-rev` again with the same options plus `--rev <n>`, "
    "where <n> is the number in the Version column of `fbull strategy status mean-rev`."
)
_EXPERIMENT_NO_REV = (
    "There's no version chosen for 'mean-rev', so the experiment wasn't run. "
    "Run `fbull strategy experiment mean-rev` again with the same options plus `--rev <n>`, "
    "where <n> is the Rev shown by `fbull strategy version add`."
)


def test_strategy_deploy_without_rev_prints_the_broker_sentence(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    monkeypatch.setenv("NO_COLOR", "1")
    with patch(
        "foreverbull.broker.strategy.deploy", side_effect=_Rpc(_DEPLOY_NO_REV, grpc.StatusCode.INVALID_ARGUMENT)
    ):
        result = CliRunner().invoke(strategy, ["deploy", "mean-rev", "--mode", "paper", "--dry-run"])

    assert result.exit_code == 1
    assert result.stderr == _DEPLOY_NO_REV + "\n"
    assert result.stdout == ""
    assert "Traceback" not in result.stderr
    assert "version_id or version_rev is required" not in result.stderr


def test_strategy_experiment_without_rev_prints_the_broker_sentence(monkeypatch):
    monkeypatch.setenv("TTY_COMPATIBLE", "0")
    monkeypatch.setenv("NO_COLOR", "1")
    with patch(
        "foreverbull.broker.strategy.create_experiment",
        side_effect=_Rpc(_EXPERIMENT_NO_REV, grpc.StatusCode.INVALID_ARGUMENT),
    ):
        result = CliRunner().invoke(strategy, ["experiment", "mean-rev", "--backtest", "spy"])

    assert result.exit_code == 1
    assert result.stderr == _EXPERIMENT_NO_REV + "\n"
    assert result.stdout == ""
    assert "Traceback" not in result.stderr
    assert "version_id or version_rev is required" not in result.stderr


def test_strategy_experiment_help_requires_rev(runner):
    result = runner(strategy, ["experiment", "--help"])

    assert result.exit_code == 0
    plain = re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", result.stdout)
    help_text = " ".join(plain.replace("│", " ").split())
    assert "strategy version revision to run (required unless --version is given)" in help_text
    assert "It needs --rev:" in help_text
    assert "fbull strategy experiment mean-rev --rev 1 --backtest spy" in help_text
    assert "fbull strategy experiment mean-rev --rev 1 --backtest eu-small" in help_text


def test_strategy_deploy_help_refuses_live(runner):
    result = runner(strategy, ["deploy", "--help"])

    assert result.exit_code == 0
    # Colored help (forced on GitHub Actions) puts ANSI codes between wrapped
    # words and inside highlighted options such as --backend.
    plain = re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", result.stdout)
    help_text = " ".join(plain.replace("│", " ").split())
    assert "Live mode is not supported" in help_text
    assert "live is not supported" in help_text
    assert "--backend" in help_text
    assert "Required with --no-dry-run" in help_text
    assert "strategy version revision to deploy (required unless --version is given)" in help_text
    assert "It needs --rev and may omit --backend:" in help_text
    assert "fbull strategy deploy mean-rev --rev 1 --mode paper --dry-run" in help_text
    assert "fbull strategy deploy mean-rev --rev 1 --mode paper --no-dry-run --backend alpaca-paper --yes" in help_text
    assert (
        "Skip missed closes and keep trading. Each skipped close is listed in `fbull strategy status`. "
        "Off by default, so a missed close stops the deployment with an error."
    ) in help_text


def test_strategy_stop(runner):
    with patch("foreverbull.broker.strategy.stop_deployment") as mock_stop:
        mock_stop.return_value = _sample_deployment(status=strategy_pb.Deployment.Status.STOPPED)
        result = runner(strategy, ["stop", "mean-rev"])

    assert result.exit_code == 0
    mock_stop.assert_called_once_with("mean-rev", deployment_id=None)
    assert "dep-1" in result.stdout
    assert "STOPPED" in result.stdout


def test_strategy_status(runner):
    with (
        patch("foreverbull.broker.strategy.get_strategy") as mock_get,
        patch("foreverbull.broker.strategy.list_experiments") as mock_experiments,
        patch("foreverbull.broker.strategy.list_deployment_runs") as mock_runs,
        patch("foreverbull.broker.strategy.list_deployments", return_value=[]),
    ):
        mock_get.return_value = _sample_strategy()
        mock_experiments.return_value = [
            _sample_experiment(backtest_name="spy"),
            _sample_experiment(experiment_id="exp-eu", backtest_name="eu-small", execution_id="exec-eu"),
        ]
        mock_runs.return_value = [_sample_run()]
        result = runner(strategy, ["status", "mean-rev"])

    assert result.exit_code == 0
    mock_get.assert_called_once_with("mean-rev")
    mock_experiments.assert_called_once_with(strategy_name="mean-rev")
    mock_runs.assert_called_once_with(strategy_name="mean-rev")
    assert "mean-rev" in result.stdout
    assert "spy" in result.stdout
    assert "eu-small" in result.stdout
    assert "run-1" in result.stdout
    assert "2024-03-04" in result.stdout
    assert f"Link: {execution_link('exec-1')}" in result.stdout


def test_strategy_status_maps_only_skipped_missed_close(runner):
    skipped = strategy_pb.DeploymentRun(
        id="run-1",
        deployment_id="dep-1",
        session_date=from_pydate_to_proto_date(date(2024, 3, 4)),
        started_at=_timestamp(),
        orders=[marketdata_pb.Order(symbol="SPY", amount=1)],
        skipped=True,
        error="skipped_missed_close",
    )
    other = strategy_pb.DeploymentRun(
        id="run-2",
        deployment_id="dep-1",
        session_date=from_pydate_to_proto_date(date(2024, 3, 5)),
        started_at=_timestamp(),
        skipped=False,
        error="broker down",
    )
    with (
        patch("foreverbull.broker.strategy.get_strategy") as mock_get,
        patch("foreverbull.broker.strategy.list_experiments") as mock_experiments,
        patch("foreverbull.broker.strategy.list_deployment_runs") as mock_runs,
        patch("foreverbull.broker.strategy.list_deployments", return_value=[]),
    ):
        mock_get.return_value = _sample_strategy()
        mock_experiments.return_value = []
        mock_runs.return_value = [skipped, other]
        result = runner(strategy, ["status", "mean-rev"])

    assert result.exit_code == 0
    # A folded cell keeps the sentence; the table rules are not part of it.
    shown = " ".join(result.stdout.replace("│", " ").split())
    assert "Missed the close. Skipped because of --skip-missed." in shown
    assert "skipped_missed_close" not in shown
    assert "broker down" in shown
    assert "yes" in shown
    assert "no" in shown


def test_strategy_status_prints_stored_deployment_errors(runner):
    missed = (
        "Deployment 'mean-rev' missed the close on 2024-03-04, so it didn't trade that session "
        "and stopped with an error. Run `fbull strategy deploy mean-rev` again with the same options plus "
        "--skip-missed to skip missed closes and keep trading."
    )
    dry = (
        "Dry run for deployment 'mean-rev' couldn't read the portfolio for trading profile 'alpaca-paper', "
        "so it didn't trade that session and stopped with an error. Check that the account for 'alpaca-paper' "
        "is reachable and its keys are right, then run `fbull strategy deploy mean-rev` again with the same options."
    )
    blank = (
        "A deployment missed the close on 2024-03-05, so it didn't trade that session and stopped with an error. "
        "Run `fbull strategy deploy` again with the same options plus --skip-missed to skip missed closes and keep trading."
    )
    empty = strategy_pb.Deployment(id="42", status=strategy_pb.Deployment.Status.ERROR)
    failed = [
        strategy_pb.Deployment(id="7", status=strategy_pb.Deployment.Status.ERROR, error=missed),
        strategy_pb.Deployment(id="8", status=strategy_pb.Deployment.Status.ERROR, error=dry),
        empty,
        strategy_pb.Deployment(id="9", status=strategy_pb.Deployment.Status.ERROR, error=blank),
    ]
    with (
        patch("foreverbull.broker.strategy.get_strategy") as mock_get,
        patch("foreverbull.broker.strategy.list_experiments", return_value=[]),
        patch("foreverbull.broker.strategy.list_deployment_runs", return_value=[]),
        patch("foreverbull.broker.strategy.list_deployments", return_value=failed),
    ):
        mock_get.return_value = _sample_strategy()
        result = runner(strategy, ["status", "mean-rev"])

    assert result.exit_code == 0
    shown = " ".join(result.stdout.replace("│", " ").split())
    assert f"⚠ {missed}" in shown
    assert f"⚠ {dry}" in shown
    assert (
        "⚠ Deployment 42 stopped with an error, but foreverbull didn't save why. "
        "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
    ) in shown
    assert f"⚠ Deployment 9: a{blank[1:]}" in shown
