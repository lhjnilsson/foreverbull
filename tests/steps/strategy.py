"""Dry-run deployment. The service step registers the image."""

import grpc
import pytest

from foreverbull_cli.bull.strategy import strategy as strategy_cli
from framework.asserting import cli_text
from framework.asserting import raise_shown
from framework.cluster import StoredReadError
from framework.http_api import wait_for_service_status
from framework.rich_table import _plain
from framework.rich_table import cell_failures
from framework.rich_table import table_rows
from framework.rich_table import wide_console
from pytest_bdd import given
from pytest_bdd import then
from pytest_bdd import when

from foreverbull import broker
from steps.service import register_service


STRATEGY = "bdd-dry-run"
CLI_CREATE = "bdd-cli-create"
DEPLOY_NO_REV = "bdd-deploy-norev"
EXPERIMENT_NO_REV = "bdd-experiment-norev"
DEMO = "demo"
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


def _create_named_strategy(runner, name: str) -> None:
    """fbull strategy create. The name is the only argument."""
    with wide_console():
        created = runner(strategy_cli, f"create {name}")
    assert created.exit_code == 0, created.output
    row = _one_row(created.stdout, ("Name",))
    failures = cell_failures(row, {"Name": name})
    if failures:
        raise_shown("\n".join(failures) + "\n" + created.stdout, "Created Strategy")


def _stored_strategy(name: str) -> tuple[tuple[str, ...], tuple[str, ...]]:
    """Experiment ids and deployment ids. A refused command must leave both unchanged."""
    try:
        experiments = broker.strategy.list_experiments(strategy_name=name)
        deployments = broker.strategy.list_deployments(name)
    except (grpc.RpcError, OSError) as exc:
        raise StoredReadError(str(exc)) from exc
    return (
        tuple(sorted(row.id for row in experiments)),
        tuple(sorted(row.id for row in deployments)),
    )


def _revision_sentence(name: str, *, deploy: bool) -> str:
    if deploy:
        return (
            f"There's no version chosen for '{name}', so the deployment wasn't started. "
            f"Run `fbull strategy deploy {name}` again with the same options plus `--rev <n>`, "
            f"where <n> is the number in the Version column of `fbull strategy status {name}`."
        )
    return (
        f"There's no version chosen for '{name}', so the experiment wasn't run. "
        f"Run `fbull strategy experiment {name}` again with the same options plus `--rev <n>`, "
        f"where <n> is the Rev shown by `fbull strategy version add`."
    )


@given("the strategy bdd-dry-run is created with `fbull strategy create`")
def strategy_is_created(runner):
    """fbull strategy create. The name is the only argument."""
    _create_named_strategy(runner, STRATEGY)


@given("the strategy bdd-deploy-norev is created with `fbull strategy create`")
def deploy_norev_strategy_is_created(runner):
    """The strategy exists, and it has no version, so deploy can be refused for that."""
    _create_named_strategy(runner, DEPLOY_NO_REV)


@given("the strategy bdd-experiment-norev is created with `fbull strategy create`")
def experiment_norev_strategy_is_created(runner):
    """The strategy exists, and it has no version, so the experiment can be refused for that."""
    _create_named_strategy(runner, EXPERIMENT_NO_REV)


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


@when("the strategy has a completed experiment")
def completed_experiment(runner):
    """Run the version against the demo backtest. The CLI table is the result."""
    with wide_console():
        result = runner(strategy_cli, f"experiment {STRATEGY} --backtest {DEMO} --rev 1")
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


@when("I deploy bdd-deploy-norev without --rev", target_fixture="norev_deploy")
def deploy_without_rev(runner, nothing_saved):
    """fbull strategy deploy with no --rev and no --version. The broker refuses it."""
    nothing_saved.capture(_stored_strategy(DEPLOY_NO_REV))
    with wide_console():
        result = runner(strategy_cli, f"deploy {DEPLOY_NO_REV} --mode paper --dry-run")
    return {
        "exit_code": result.exit_code,
        "stdout": result.stdout,
        "stderr": result.stderr or "",
        "sentence": _revision_sentence(DEPLOY_NO_REV, deploy=True),
        "name": DEPLOY_NO_REV,
        "stored": nothing_saved,
    }


@then("the deployment is refused because no version was chosen")
def deployment_refused_for_no_version(norev_deploy):
    """Exit 1, and the broker's sentence is the whole of stderr."""
    raise_shown(norev_deploy["exit_code"], 1)
    raise_shown(cli_text(norev_deploy["stderr"]), norev_deploy["sentence"])
    raise_shown(norev_deploy["stdout"], "")


@then("the refused deployment stored nothing")
def refused_deployment_stored_nothing(norev_deploy):
    """No deployment and no experiment was stored."""
    try:
        norev_deploy["stored"].assert_unchanged(_stored_strategy(norev_deploy["name"]))
    except AssertionError as exc:
        print(str(exc))
        raise


@when("I run an experiment of bdd-experiment-norev without --rev", target_fixture="norev_experiment")
def experiment_without_rev(runner, nothing_saved):
    """fbull strategy experiment with a backtest and no --rev. The version check is first."""
    nothing_saved.capture(_stored_strategy(EXPERIMENT_NO_REV))
    with wide_console():
        result = runner(strategy_cli, f"experiment {EXPERIMENT_NO_REV} --backtest demo")
    return {
        "exit_code": result.exit_code,
        "stdout": result.stdout,
        "stderr": result.stderr or "",
        "sentence": _revision_sentence(EXPERIMENT_NO_REV, deploy=False),
        "name": EXPERIMENT_NO_REV,
        "stored": nothing_saved,
    }


@then("the experiment is refused because no version was chosen")
def experiment_refused_for_no_version(norev_experiment):
    """Exit 1, and the broker's sentence is the whole of stderr."""
    raise_shown(norev_experiment["exit_code"], 1)
    raise_shown(cli_text(norev_experiment["stderr"]), norev_experiment["sentence"])
    raise_shown(norev_experiment["stdout"], "")


@then("the refused experiment stored nothing")
def refused_experiment_stored_nothing(norev_experiment):
    """No experiment and no deployment was stored."""
    try:
        norev_experiment["stored"].assert_unchanged(_stored_strategy(norev_experiment["name"]))
    except AssertionError as exc:
        print(str(exc))
        raise


@then("the bdd-dry-run deployment is stopped")
def stop_bdd_dry_run(runner):
    """fbull strategy stop, so the deployment is not left running."""
    stopped = runner(strategy_cli, f"stop {STRATEGY}")
    assert stopped.exit_code == 0, stopped.output
