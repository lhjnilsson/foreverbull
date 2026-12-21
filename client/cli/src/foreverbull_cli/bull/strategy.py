import json

from collections.abc import Callable
from enum import Enum
from typing import Annotated
from typing import Literal
from typing import NoReturn

import grpc
import typer

from rich.console import Console
from rich.table import Table

from foreverbull import broker
from foreverbull.broker.config import resolve_broker_address
from foreverbull.models.finance import present_market_data_failure
from foreverbull.pb.foreverbull.strategy.v1 import strategy_pb
from foreverbull_cli.bull.backtest import _fail
from foreverbull_cli.bull.backtest import _rpc_details
from foreverbull_cli.bull.summary import format_drawdown
from foreverbull_cli.bull.summary import format_percent
from foreverbull_cli.bull.summary import format_ratio
from foreverbull_cli.bull.summary import format_usd
from foreverbull_cli.bull.unreachable import experiment_maybe_saved_sentence
from foreverbull_cli.bull.unreachable import is_unavailable
from foreverbull_cli.bull.unreachable import stderr_exit
from foreverbull_cli.output import LiveProgress
from foreverbull_cli.output import console
from foreverbull_cli.output import execution_link
from foreverbull_cli.output import format_date_field
from foreverbull_cli.usercopy import deployment_error_lines
from foreverbull_cli.usercopy import deployment_run_error


strategy = typer.Typer()
version_cli = typer.Typer()
strategy.add_typer(version_cli, name="version")


class DeployMode(str, Enum):
    PAPER = "paper"
    LIVE = "live"


def _optional_text(message, field: str) -> str:
    if not message.has_field(field):
        return ""
    return str(getattr(message, field))


def _enum_name(enum_cls, value) -> str:
    try:
        return enum_cls(value).name
    except ValueError:
        return str(value)


def _format_timestamp(message, field: str) -> str:
    if not message.has_field(field):
        return ""
    ts = getattr(message, field)
    try:
        return ts.to_datetime().isoformat()
    except (OverflowError, OSError, ValueError):
        return ""


def _parse_symbols(symbols: str | None) -> list[str]:
    if not symbols:
        return []
    return [item.strip() for item in symbols.split(",") if item.strip()]


def _parse_parameters(raw: str | None) -> dict | None:
    if not raw:
        return None
    try:
        loaded = json.loads(raw)
    except json.JSONDecodeError:
        _fail(f"--parameters {raw!r} isn't valid JSON. Pass a JSON object, for example '{{\"long_window\": 50}}'.")
    if not isinstance(loaded, dict):
        _fail("Parameters must be a JSON object, for example '{\"long_window\": 50}', not a list or a number.")
    return loaded


def _print_strategy(entity: strategy_pb.Strategy, title: str = "Strategy") -> None:
    table = Table(title=title)
    table.add_column("ID")
    table.add_column("Name")
    table.add_column("Description")
    table.add_column("Created")
    table.add_row(
        entity.id,
        entity.name,
        _optional_text(entity, "description"),
        _format_timestamp(entity, "created_at"),
    )
    console.print(table)


def _print_version(entity: strategy_pb.Version) -> None:
    table = Table(title="Version")
    table.add_column("ID")
    table.add_column("Strategy")
    table.add_column("Rev")
    table.add_column("Image")
    table.add_column("Created")
    table.add_row(
        entity.id,
        entity.strategy_name,
        str(entity.rev),
        entity.service_image,
        _format_timestamp(entity, "created_at"),
    )
    console.print(table)


def _print_experiment_links(experiments: list[strategy_pb.Experiment]) -> None:
    for experiment in experiments:
        execution_id = _optional_text(experiment, "execution_id")
        if execution_id:
            console.print(f"Link: {execution_link(execution_id)}")


def _format_version(experiment: strategy_pb.Experiment) -> str:
    return f"{experiment.version_rev} ({experiment.version_id})"


# The names ExperimentStats.has_field accepts. A plain str is not one of them.
_StatField = Literal[
    "algorithm_period_return",
    "benchmark_period_return",
    "max_drawdown",
    "portfolio_value",
    "sharpe",
]


def _format_stat(
    experiment: strategy_pb.Experiment,
    field: _StatField,
    formatter: Callable[[float], str],
    *,
    optional: bool = False,
) -> str:
    """One metric cell, in the same units as the backtest summary.

    No stored stats leaves the cell blank, so a queued experiment is not a
    row of zeros. An optional field that was not stored stays a dash. The
    summary formatters dash a non-finite number. A stored 0 is a real figure.
    """
    if not experiment.has_field("stats"):
        return ""
    stats = experiment.stats
    # has_field does not narrow the optional stats message, so it can still be None.
    if stats is None:
        return ""
    if optional and not stats.has_field(field):
        return "-"
    return formatter(getattr(stats, field))


_EXPERIMENT_TABLE_WIDTH = 160


def _print_compare_table(table: Table) -> None:
    # Dumb/piped terminals report width 80 and would crop Sharpe/drawdown.
    printer = Console(
        file=console.file,
        width=max(console.width, _EXPERIMENT_TABLE_WIDTH),
        height=max(console.height, 25),
        highlight=False,
    )
    printer.print(table)


def _print_experiments(experiments: list[strategy_pb.Experiment], title: str = "Experiments") -> None:
    table = Table(title=title)
    table.add_column("ID")
    table.add_column("Strategy")
    table.add_column("Version")
    table.add_column("Backtest")
    table.add_column("Status")
    table.add_column("Execution")
    table.add_column("Sharpe")
    table.add_column("Max drawdown")
    table.add_column("End value")
    table.add_column("Return")
    table.add_column("Benchmark")
    for experiment in experiments:
        table.add_row(
            experiment.id,
            experiment.strategy_name,
            _format_version(experiment),
            experiment.backtest_name,
            _enum_name(strategy_pb.Experiment.Status, experiment.status),
            _optional_text(experiment, "execution_id"),
            _format_stat(experiment, "sharpe", format_ratio, optional=True),
            _format_stat(experiment, "max_drawdown", format_drawdown),
            _format_stat(experiment, "portfolio_value", format_usd),
            _format_stat(experiment, "algorithm_period_return", format_percent),
            _format_stat(experiment, "benchmark_period_return", format_percent, optional=True),
        )
    _print_compare_table(table)
    _print_experiment_links(experiments)


def _print_deployment(entity: strategy_pb.Deployment, title: str = "Deployment") -> None:
    table = Table(title=title)
    table.add_column("ID")
    table.add_column("Strategy")
    table.add_column("Rev")
    table.add_column("Mode")
    table.add_column("Dry Run")
    table.add_column("Status")
    table.add_column("Calendar")
    table.add_column("Symbols", overflow="fold")
    table.add_column("Last Session")
    table.add_row(
        entity.id,
        entity.strategy_name,
        str(entity.version_rev),
        _enum_name(strategy_pb.Deployment.Mode, entity.mode),
        str(entity.dry_run).lower(),
        _enum_name(strategy_pb.Deployment.Status, entity.status),
        entity.calendar_code,
        ",".join(entity.symbols),
        format_date_field(entity, "last_session_date"),
    )
    console.print(table)


def _print_deployment_runs(runs: list[strategy_pb.DeploymentRun]) -> None:
    table = Table(title="Deployment Runs")
    table.add_column("ID")
    table.add_column("Deployment")
    table.add_column("Session")
    table.add_column("Orders")
    table.add_column("Skipped")
    table.add_column("Error", overflow="fold")
    for run in runs:
        table.add_row(
            run.id,
            run.deployment_id,
            format_date_field(run, "session_date"),
            str(len(run.orders)),
            "yes" if run.skipped else "no",
            deployment_run_error(_optional_text(run, "error")),
        )
    console.print(table)


def _report_rpc(exc: grpc.RpcError, *, opening: str) -> NoReturn:
    """Print one red line on stderr and exit 1.

    UNAVAILABLE and UNAUTHENTICATED are re-raised so the fbull entry point
    keeps its own sentences. INTERNAL and UNKNOWN are wrapped. Every other
    status is the broker's sentence, with URL passwords redacted.
    """
    if is_unavailable(exc):
        raise exc
    code = exc.code() if callable(getattr(exc, "code", None)) else None
    if code == grpc.StatusCode.UNAUTHENTICATED:
        raise exc
    details = _rpc_details(exc)
    if code in (grpc.StatusCode.INTERNAL, grpc.StatusCode.UNKNOWN):
        details = (
            f"{opening} {details}. "
            "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
        )
    Console(stderr=True, highlight=False).print(details, style="red", highlight=False, soft_wrap=True, markup=False)
    raise typer.Exit(1) from None


@strategy.command()
def create(
    name: Annotated[str, typer.Argument(help="name of the strategy")],
    description: Annotated[str | None, typer.Option(help="optional description")] = None,
):
    try:
        entity = broker.strategy.create_strategy(name, description=description)
    except grpc.RpcError as exc:
        _report_rpc(
            exc,
            opening=f"Couldn't create strategy '{name}' because foreverbull hit an internal error:",
        )
    _print_strategy(entity, title="Created Strategy")


@version_cli.command("add")
def add_version(
    name: Annotated[str, typer.Argument(help="name of the strategy")],
    image: Annotated[
        str,
        typer.Option(
            "--image",
            help="service image for this version; it must be READY before you run an experiment",
        ),
    ],
    parameters: Annotated[str | None, typer.Option(help="JSON object of function parameter overrides")] = None,
    strategy_owner: Annotated[
        str | None,
        typer.Option(
            "--strategy-owner",
            help="login of the strategy owner when several strategies share this name",
        ),
    ] = None,
    service_owner: Annotated[
        str | None,
        typer.Option(
            "--service-owner",
            help="login of the service owner when several services share this image",
        ),
    ] = None,
):
    parsed = _parse_parameters(parameters)
    try:
        entity = broker.strategy.create_version(
            name,
            image,
            parameters=parsed,
            strategy_owner=strategy_owner,
            service_owner=service_owner,
        )
    except grpc.RpcError as exc:
        _report_rpc(
            exc,
            opening=f"Couldn't add a version to '{name}' because foreverbull hit an internal error:",
        )
    _print_version(entity)


@strategy.command()
def experiment(
    name: Annotated[str, typer.Argument(help="name of the strategy")],
    backtest: Annotated[
        str,
        typer.Option("--backtest", help="backtest universe (spy, eu-small, commodities, ...)"),
    ],
    rev: Annotated[
        int | None,
        typer.Option("--rev", help="strategy version revision to run (required unless --version is given)"),
    ] = None,
    version: Annotated[str | None, typer.Option("--version", help="strategy version id")] = None,
):
    """Run a strategy version against an existing backtest.

    It needs --rev:

        fbull strategy experiment mean-rev --rev 1 --backtest spy
        fbull strategy experiment mean-rev --rev 1 --backtest eu-small
    """
    created: strategy_pb.Experiment | None = None
    failed: str | None = None
    received = False
    # Set when the stream drops after a response. Printed after the progress
    # display, which borrows stderr while it is open.
    dropped = False
    # A refusal before any response is the broker's sentence, as is.
    refused: grpc.RpcError | None = None
    with LiveProgress() as progress:
        try:
            for rsp in broker.strategy.create_experiment(
                strategy_name=name,
                backtest_name=backtest,
                version_id=version,
                version_rev=rev,
            ):
                received = True
                progress.update_from_message(rsp)
                if rsp.has_field("experiment"):
                    created = rsp.experiment
        except grpc.RpcError as exc:
            # UNAVAILABLE before any response is the entry point's sentence.
            # A response means the experiment may already be stored.
            if is_unavailable(exc):
                if received:
                    dropped = True
                else:
                    raise
            elif not received:
                progress.transient = True
                refused = exc
            else:
                # The failed step carries the launcher's error as is; the status
                # details wrap it in a "run experiment:" prefix.
                details = getattr(exc, "details", None)
                failed = progress.failure or (str(details()) if callable(details) else str(exc))
                progress.transient = True
        if refused is None and (dropped or (failed is None and created is None)):
            progress.transient = True

    if refused is not None:
        _report_rpc(
            refused,
            opening=f"Couldn't run experiment '{name}' because foreverbull hit an internal error:",
        )

    if dropped:
        raise stderr_exit(experiment_maybe_saved_sentence(resolve_broker_address(), name)) from None

    if failed is not None:
        console.print(
            f"✖ {present_market_data_failure(failed, backtest)}",
            markup=False,
            highlight=False,
            soft_wrap=True,
        )
        raise typer.Exit(code=1)
    if created is None:
        _fail(
            "Creating the experiment ended before it finished. "
            f"Run `fbull strategy experiments {name}` to see whether it was saved."
        )
    _print_experiments([created], title="Experiment")


@strategy.command()
def experiments(
    name: Annotated[str, typer.Argument(help="name of the strategy")],
    backtest: Annotated[str | None, typer.Option("--backtest", help="filter by backtest universe")] = None,
    version: Annotated[str | None, typer.Option("--version", help="filter by version id")] = None,
):
    rows = broker.strategy.list_experiments(
        strategy_name=name,
        version_id=version,
        backtest_name=backtest,
    )
    _print_experiments(rows)


@strategy.command()
def deploy(
    name: Annotated[str, typer.Argument(help="name of the strategy")],
    dry_run: Annotated[
        bool,
        typer.Option(
            "--dry-run/--no-dry-run",
            help="run Process but skip PlaceOrder (default true). --no-dry-run requires --yes and --backend",
        ),
    ] = True,
    mode: Annotated[DeployMode, typer.Option(help="paper (default). live is not supported")] = DeployMode.PAPER,
    yes: Annotated[
        bool,
        typer.Option("--yes", "--confirm", help="confirm paper PlaceOrder (required with --no-dry-run)"),
    ] = False,
    skip_missed: Annotated[
        bool,
        typer.Option(
            "--skip-missed",
            help=(
                "Skip missed closes and keep trading. Each skipped close is listed in `fbull strategy status`. "
                "Off by default, so a missed close stops the deployment with an error."
            ),
        ),
    ] = False,
    rev: Annotated[
        int | None,
        typer.Option("--rev", help="strategy version revision to deploy (required unless --version is given)"),
    ] = None,
    version: Annotated[str | None, typer.Option("--version", help="strategy version id")] = None,
    backend: Annotated[
        str | None,
        typer.Option(
            "--backend",
            help="trading profile name. Required with --no-dry-run. Dry-run may omit it",
        ),
    ] = None,
    calendar: Annotated[str | None, typer.Option(help="trading calendar code (e.g. XNYS)")] = None,
    symbols: Annotated[str | None, typer.Option(help="comma-separated symbols the deployment may trade")] = None,
):
    """Deploy a strategy version onto paper trading.

    Dry-run (default) records Process orders without PlaceOrder.
    It needs --rev and may omit --backend:

        fbull strategy deploy mean-rev --rev 1 --mode paper --dry-run

    Paper PlaceOrder requires TRADING_ENABLED, --backend <profile>, and --yes (or --confirm):

        fbull strategy deploy mean-rev --rev 1 --mode paper --no-dry-run --backend alpaca-paper --yes

    Live mode is not supported.
    """
    if mode == DeployMode.LIVE:
        _fail("Live mode isn't supported. Deploy with --mode paper.")
    if not dry_run and not yes:
        _fail("Paper PlaceOrder requires --yes or --confirm.")
    profile = backend.strip() if backend else ""
    if not dry_run and not profile:
        _fail("Paper PlaceOrder requires --backend <profile>.")

    try:
        entity = broker.strategy.deploy(
            strategy_name=name,
            version_id=version,
            version_rev=rev,
            dry_run=dry_run,
            confirm=yes,
            skip_missed=skip_missed,
            backend=profile or None,
            calendar_code=calendar,
            symbols=_parse_symbols(symbols),
        )
    except grpc.RpcError as exc:
        _report_rpc(
            exc,
            opening=f"Couldn't start deployment '{name}' because foreverbull hit an internal error:",
        )
    _print_deployment(entity)


@strategy.command()
def stop(
    name: Annotated[str, typer.Argument(help="name of the strategy")],
    deployment: Annotated[str | None, typer.Option(help="deployment id (defaults to the running one)")] = None,
):
    entity = broker.strategy.stop_deployment(name, deployment_id=deployment)
    _print_deployment(entity, title="Stopped Deployment")


@strategy.command()
def status(
    name: Annotated[str, typer.Argument(help="name of the strategy")],
):
    entity = broker.strategy.get_strategy(name)
    _print_strategy(entity)
    _print_experiments(broker.strategy.list_experiments(strategy_name=name))
    _print_deployment_runs(broker.strategy.list_deployment_runs(strategy_name=name))
    # Every deployment of the strategy, not one deployment id.
    for line in deployment_error_lines(broker.strategy.list_deployments(strategy_name=name)):
        console.print(line, markup=False, highlight=False, soft_wrap=True)
