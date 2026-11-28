"""Session cluster and the CLI fixtures the demo test and the steps share."""

import os

import pytest

from cookiecutter.main import cookiecutter
from foreverbull_cli.env import cli as env_cli

from end_to_end.cluster import TEMPLATES
from end_to_end.cluster import invoke_cli


# Kept next to the tests that dial the broker, in case this directory is
# collected without the parent conftest. setdefault leaves a value already set.
os.environ.setdefault("GRPC_DNS_RESOLVER", "native")


@pytest.fixture
def runner():
    """Typer runner that prints captured stdout when ECHO is set."""
    return invoke_cli


@pytest.fixture
def simple_algorithm(tmp_path):
    """The simple cookiecutter project: crossover.py and backtest.yaml."""
    cookiecutter(
        str(TEMPLATES),
        no_input=True,
        extra_context={
            "project_name": "simple",
            "project_slug": "simple",
            "install_dependencies": False,
            "run_setup": False,
        },
        output_dir=str(tmp_path),
        overwrite_if_exists=True,
    )
    project = tmp_path / "simple"
    return project / "crossover.py", project / "backtest.yaml"


@pytest.fixture(scope="session")
def kind_cluster() -> None:
    """Install one Kind cluster for the whole pytest session.

    fbenv purge, create, and start run here. The demo test and the BDD
    scenarios depend on this fixture, so none of them installs another cluster.
    """
    purged = invoke_cli(env_cli.cli, "stop --remove --purge")
    assert purged.exit_code == 0, purged.output
    created = invoke_cli(env_cli.cli, "create", env={"VERSION": "local"})
    assert created.exit_code == 0, created.output
    started = invoke_cli(env_cli.cli, "start", env={"VERSION": "local"})
    assert started.exit_code == 0, started.output
