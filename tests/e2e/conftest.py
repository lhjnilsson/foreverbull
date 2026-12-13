"""Session cluster and the CLI fixtures the product steps share."""

import os

from pathlib import Path

import pytest

from cookiecutter.main import cookiecutter
from foreverbull_cli.env import cli as env_cli
from framework.cluster import TEMPLATES
from framework.cluster import invoke_cli
from framework.openfigi_key import place_openfigi_key


# Kept next to the tests that dial the broker, in case this directory is
# collected without the parent conftest. setdefault leaves a value already set.
os.environ.setdefault("GRPC_DNS_RESOLVER", "native")

# tests/e2e/conftest.py -> the repository root, then client/. Independent of
# the directory pytest was started in. fbenv reads this file when its cwd is client/.
_OPENFIGI_KEY = Path(__file__).resolve().parents[2] / "client" / ".foreverbull" / "openfigi-api-key"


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

    fbenv purge, create, and start run here. The scenarios depend on this
    fixture, so none of them installs another cluster. Purge deletes
    client/.foreverbull/openfigi-api-key, so the key file is written after
    purge when OPENFIGI_API_KEY is non-empty. An empty value removes a
    stale file and leaves the path absent.
    """
    purged = invoke_cli(env_cli.cli, "stop --remove --purge")
    assert purged.exit_code == 0, purged.output
    place_openfigi_key(_OPENFIGI_KEY)
    created = invoke_cli(env_cli.cli, "create", env={"VERSION": "local"})
    assert created.exit_code == 0, created.output
    started = invoke_cli(env_cli.cli, "start", env={"VERSION": "local"})
    assert started.exit_code == 0, started.output
