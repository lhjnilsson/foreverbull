"""Dry-run deployment. The service step registers the image."""

import pytest

from foreverbull_cli.bull.strategy import strategy as strategy_cli
from framework.asserting import raise_shown
from framework.http_api import wait_for_service_status
from framework.rich_table import _plain
from framework.rich_table import cell_failures
from framework.rich_table import table_rows
from framework.rich_table import wide_console
from pytest_bdd import given
from pytest_bdd import then
from pytest_bdd import when

from steps.service import register_service


STRATEGY = "bdd-dry-run"
CLI_CREATE = "bdd-cli-create"
DEMO = "demo"
# The observed FailedPrecondition sentence. Exit 1 plus this text is
# the only xfail. The reason text lives in _XFAIL_REASONS.
_EMPTY_ALGORITHM_SENTENCE = "The backtest run stopped early. Try again, or run `fbenv status`."
_EMPTY_ALGORITHM_FIXED = "The empty-algorithm bug looks fixed and the guard should be removed."
_DEPLOYMENT_COLUMNS = ("Strategy", "Mode", "Dry Run", "Status")
_VERSION_COLUMNS = ("Strategy", "Rev")
_EXPERIMENT_COLUMNS = ("Strategy", "Version", "Backtest", "Status", "Execution")


@pytest.fixture
def bdd_dry_run_stopped(runner):
    """Stop the deployment after the scenario, including when a step fails."""
    yield
    runner(strategy_cli, f"stop {STRATEGY}")


def _one_row(output: str, columns: tuple[str, ...]) -> dict[str, str]:
    rows = table_rows(output, columns)
    if len(rows) != 1:
        raise_shown(output, "one table row")
    return rows[0]


@given("a service is registered", target_fixture="service_image")
def service_is_registered():
    """Register SERVICE_IMAGE, the same way `I register a service` does, and wait until READY."""
    image = register_service()
    seen = wait_for_service_status(image, "READY")
    if seen is not None:
        raise_shown(seen, "READY")
    return image


@given("the strategy bdd-dry-run is created with `fbull strategy create`")
def strategy_is_created(runner):
    """fbull strategy create. The name is the only argument."""
    with wide_console():
        created = runner(strategy_cli, f"create {STRATEGY}")
    assert created.exit_code == 0, created.output
    row = _one_row(created.stdout, ("Name",))
    failures = cell_failures(row, {"Name": STRATEGY})
    if failures:
        raise_shown("\n".join(failures) + "\n" + created.stdout, "Created Strategy")


@when("I add a version of bdd-dry-run from the service image")
def add_version_from_service_image(runner, service_image):
    """fbull strategy version add. There is no HTTP route for a version."""
    with wide_console():
        added = runner(strategy_cli, f"version add {STRATEGY} --image {service_image}")
    assert added.exit_code == 0, added.output
    row = _one_row(added.stdout, _VERSION_COLUMNS)
    failures = cell_failures(row, {"Strategy": STRATEGY, "Rev": "1"})
    if failures:
        raise_shown("\n".join(failures) + "\n" + added.stdout, "version rev 1")


def guard_empty_algorithm_experiment(result) -> None:
    """Xfail only the observed stop. A success means this guard is stale.

    Any other result returns. The step's own assertions then fail it.
    """
    from framework.xfail_reasons import _XFAIL_REASONS

    if result.exit_code == 1 and _EMPTY_ALGORITHM_SENTENCE in result.output:
        pytest.xfail(_XFAIL_REASONS["xfail_experiment_empty_algorithm"])
    if result.exit_code == 0:
        pytest.fail(_EMPTY_ALGORITHM_FIXED)


@when("the strategy has a completed experiment")
def completed_experiment(runner):
    """Run the version against the demo backtest. The CLI table is the result."""
    with wide_console():
        result = runner(strategy_cli, f"experiment {STRATEGY} --backtest {DEMO} --rev 1")
    guard_empty_algorithm_experiment(result)
    assert result.exit_code == 0, result.output
    row = _one_row(result.stdout, _EXPERIMENT_COLUMNS)
    failures = cell_failures(
        row,
        {"Strategy": STRATEGY, "Backtest": DEMO, "Status": "COMPLETED"},
        prefixes={"Version": "1 ("},
    )
    if not row.get("Execution"):
        failures.append(f"Execution {row.get('Execution')!r} wanted a non-empty id")
    if failures:
        raise_shown("\n".join(failures) + "\n" + result.stdout, "a completed experiment")


@when("I deploy it as a dry run on paper", target_fixture="dry_run_deploy")
def deploy_dry_run(runner, bdd_dry_run_stopped):
    """fbull strategy deploy --rev 1 --mode paper --dry-run, with no --backend."""
    del bdd_dry_run_stopped
    with wide_console():
        deployed = runner(strategy_cli, f"deploy {STRATEGY} --rev 1 --mode paper --dry-run")
    assert deployed.exit_code == 0, deployed.output
    return deployed


@then("the Deployment table shows Strategy bdd-dry-run, Mode PAPER, Dry Run true, Status RUNNING")
def deployment_table_is_running(dry_run_deploy):
    """The Deployment table cells Deploy printed."""
    row = _one_row(dry_run_deploy.stdout, _DEPLOYMENT_COLUMNS)
    print(f"Deploy status cell: {row.get('Status')}")
    failures = cell_failures(
        row,
        {"Strategy": STRATEGY, "Mode": "PAPER", "Dry Run": "true", "Status": "RUNNING"},
    )
    if failures:
        raise_shown("\n".join(failures) + "\n" + dry_run_deploy.stdout, "paper dry-run running")


@then("fbull strategy status bdd-dry-run exits 0 with no warning line")
def status_has_no_warning(runner):
    """No output line starts with the warning mark."""
    with wide_console():
        status = runner(strategy_cli, f"status {STRATEGY}")
    assert status.exit_code == 0, status.output
    warned = [line for line in _plain(status.stdout).splitlines() if line.startswith("⚠ ")]
    if warned:
        raise_shown("\n".join(warned), "no line starting with a warning mark")


@when("I run fbull strategy create bdd-cli-create", target_fixture="cli_create_result")
def run_cli_create(runner):
    """Run create. The Then reads the exit code and the Created Strategy table."""
    with wide_console():
        return runner(strategy_cli, f"create {CLI_CREATE}")


@then("the command exits 0 and shows the Created Strategy table for bdd-cli-create")
def cli_create_shows_table(cli_create_result):
    """Exit 0, and the Name cell is bdd-cli-create."""
    assert cli_create_result.exit_code == 0, cli_create_result.output
    row = _one_row(cli_create_result.stdout, ("Name",))
    failures = cell_failures(row, {"Name": CLI_CREATE})
    if failures:
        raise_shown("\n".join(failures) + "\n" + cli_create_result.stdout, "Created Strategy")


@then("the bdd-dry-run deployment is stopped")
def stop_bdd_dry_run(runner):
    """fbull strategy stop, so the deployment is not left running."""
    stopped = runner(strategy_cli, f"stop {STRATEGY}")
    assert stopped.exit_code == 0, stopped.output
