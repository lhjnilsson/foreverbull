"""Stop and start the same environment the other scenarios use."""

import re

from foreverbull import broker
from foreverbull_cli.bull.backtest import backtest as backtest_cli
from foreverbull_cli.env import cli as env_cli
from framework.asserting import raise_shown
from framework.cluster import invoke_cli
from framework.demo_record import resolve_execution_id
from framework.http_api import broker_call
from framework.rich_table import row_where
from framework.rich_table import wide_console
from pytest_bdd import then
from pytest_bdd import when


# The same short id the run summary prints.
_EXECUTION_ID = re.compile(r"fbull backtest execution ([0-9a-f]+)")
_LIST_COLUMNS = ("Name", "Start", "End", "Benchmark", "Provider")
_SHORT_ID_LENGTH = 8


def _short_id(output: str) -> str:
    match = _EXECUTION_ID.search(output)
    if match is None:
        raise AssertionError(output)
    short = match.group(1)
    if len(short) != _SHORT_ID_LENGTH:
        raise AssertionError(f"execution id {short!r} is not {_SHORT_ID_LENGTH} hex characters")
    return short


@when("I save the demo backtest list, execution and HTTP body", target_fixture="saved_demo")
def save_demo(runner, demo_backtest):
    """The shared demo run's list row, execution text, and execution JSON."""
    if demo_backtest.run is None:
        raise AssertionError("the demo backtest has not been run")
    ids = [item.id for item in broker.backtest.list_executions("demo")]
    full_id = resolve_execution_id(demo_backtest.run.output, ids)
    short_id = _short_id(demo_backtest.run.output)
    with wide_console():
        listed = runner(backtest_cli, "list")
        execution = runner(backtest_cli, f"execution {short_id}")
    assert listed.exit_code == 0, listed.output
    assert execution.exit_code == 0, execution.output
    status, body = broker_call("GET", f"/api/executions/{full_id}")
    if status != 200:
        raise_shown(f"{status}\n{body}", "200")
        return None
    return {
        "short_id": short_id,
        "full_id": full_id,
        "row": row_where(listed.stdout, _LIST_COLUMNS, "Name", "demo"),
        "execution": execution.stdout,
        "body": body,
    }


@when("I stop foreverbull")
def stop_foreverbull():
    """fbenv stop, without --remove, so the data volumes stay."""
    stopped = invoke_cli(env_cli.cli, "stop")
    assert stopped.exit_code == 0, stopped.output


@when("I start foreverbull")
def start_foreverbull():
    """fbenv start scales the workloads back to one replica."""
    started = invoke_cli(env_cli.cli, "start")
    assert started.exit_code == 0, started.output


@then("the demo backtest list row is unchanged")
def list_row_unchanged(runner, saved_demo):
    """The demo row's cells are the ones saved before the stop."""
    with wide_console():
        listed = runner(backtest_cli, "list")
    assert listed.exit_code == 0, listed.output
    row = row_where(listed.stdout, _LIST_COLUMNS, "Name", "demo")
    if row != saved_demo["row"]:
        raise_shown(str(row), str(saved_demo["row"]))


@then("the saved execution output is unchanged")
def execution_output_unchanged(runner, saved_demo):
    """fbull backtest execution prints the same text as before the stop."""
    with wide_console():
        execution = runner(backtest_cli, f"execution {saved_demo['short_id']}")
    assert execution.exit_code == 0, execution.output
    if execution.stdout != saved_demo["execution"]:
        raise_shown(execution.stdout, saved_demo["execution"])


@then("the saved execution HTTP body is unchanged")
def execution_body_unchanged(saved_demo):
    """GET /api/executions/<id> is 200 and the body is the one saved before the stop."""
    status, body = broker_call("GET", f"/api/executions/{saved_demo['full_id']}")
    if status != 200:
        raise_shown(f"{status}\n{body}", "200")
        return
    if body != saved_demo["body"]:
        raise_shown(body, saved_demo["body"])
