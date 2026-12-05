"""Rich table cells, using the same box the CLI uses."""

from io import StringIO

from rich.console import Console
from rich.table import Table

from framework.rich_table import cell_failures
from framework.rich_table import row_where
from framework.rich_table import table_rows


def _render(title: str, columns: list[str], values: list[str]) -> str:
    buf = StringIO()
    console = Console(file=buf, width=240, force_terminal=False, color_system=None)
    table = Table(title=title)
    for column in columns:
        table.add_column(column)
    table.add_row(*values)
    console.print(table)
    return buf.getvalue()


def test_deployment_cells():
    output = _render(
        "Deployment",
        ["ID", "Strategy", "Rev", "Mode", "Dry Run", "Status", "Calendar", "Symbols", "Last Session"],
        ["abc", "bdd-dry-run", "1", "PAPER", "true", "RUNNING", "XNYS", "", ""],
    )
    rows = table_rows(output, ("Strategy", "Mode", "Dry Run", "Status"))
    assert rows == [
        {
            "ID": "abc",
            "Strategy": "bdd-dry-run",
            "Rev": "1",
            "Mode": "PAPER",
            "Dry Run": "true",
            "Status": "RUNNING",
            "Calendar": "XNYS",
            "Symbols": "",
            "Last Session": "",
        }
    ]


def test_version_rev_and_completed_experiment_cells():
    version = _render(
        "Version",
        ["ID", "Strategy", "Rev", "Image", "Created"],
        ["ver-1", "bdd-dry-run", "1", "ghcr.io/lhjnilsson/zipline:local", "2021-01-04"],
    )
    experiment = _render(
        "Experiment",
        [
            "ID",
            "Strategy",
            "Version",
            "Backtest",
            "Status",
            "Execution",
            "Sharpe",
            "Max Drawdown",
            "End Value",
            "Benchmark",
        ],
        ["exp-1", "bdd-dry-run", "1 (ver-1)", "demo", "COMPLETED", "exec-1", "", "", "", ""],
    )
    version_row = table_rows(version, ("Strategy", "Rev"))[0]
    experiment_row = table_rows(experiment, ("Strategy", "Version", "Backtest", "Status", "Execution"))[0]
    assert cell_failures(version_row, {"Strategy": "bdd-dry-run", "Rev": "1"}) == []
    assert (
        cell_failures(
            experiment_row,
            {"Strategy": "bdd-dry-run", "Backtest": "demo", "Status": "COMPLETED"},
            prefixes={"Version": "1 ("},
        )
        == []
    )
    assert experiment_row["Execution"]
    wrong = cell_failures(experiment_row, {"Status": "RUNNING"}, prefixes={"Version": "2 ("})
    assert any(line.startswith("Status ") for line in wrong)
    assert any("starting with '2 ('" in line for line in wrong)


def test_backtest_row_by_name():
    output = _render(
        "Backtests",
        ["Name", "Start", "End", "Benchmark", "Provider"],
        ["demo", "2021-01-01", "2021-03-31", "SPY", "yahoo"],
    )
    row = row_where(output, ("Name", "Start", "End", "Benchmark", "Provider"), "Name", "demo")
    assert row["Start"] == "2021-01-01"
    assert row["End"] == "2021-03-31"
    assert row["Benchmark"] == "SPY"
    assert row["Provider"] == "yahoo"
