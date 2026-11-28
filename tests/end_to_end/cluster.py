"""Kind and fbull helpers shared by the demo test and the BDD steps.

The kubectl helpers stay in this module so a unit test can patch
``subprocess.run`` on the module that issues the command.
"""

import importlib.util
import json
import os
import pathlib
import re
import subprocess
import time

import typer

from click.testing import Result
from typer.testing import CliRunner

from foreverbull import broker


REPO_ROOT = pathlib.Path(__file__).resolve().parents[2]
TEMPLATES = REPO_ROOT / "client" / "templates" / "simple"
ZIPLINE_BUNDLE_SCRIPT = pathlib.Path(__file__).with_name("zipline_bundle.py")
# fbenv's defaults: Kind cluster `foreverbull`, Helm namespace `foreverbull`.
KIND_CONTEXT = "kind-foreverbull"
NAMESPACE = "foreverbull"
# summary.print_run_summary prints this when no period closed with a position.
NO_TRADES_NOTICE = "No trades:"
# Ceiling for the old Zipline pod to finish terminating after a rollout.
POD_GONE_TIMEOUT_S = 180


def invoke_cli(app: typer.Typer, args: list[str] | str, env: dict[str, str] | None = None) -> Result:
    """Run one Typer command. ECHO prints the captured stdout, as the CI job does."""
    if env is None:
        env = {}
    result = CliRunner().invoke(app, args, env=env)
    if os.environ.get("ECHO"):
        print()
        print(result.stdout)
    return result


def _kubectl_output(completed: subprocess.CompletedProcess[str]) -> str:
    """Stdout from a kubectl command. A failure names the exit code, stderr, and stdout."""
    if completed.returncode != 0:
        stderr = completed.stderr.rstrip("\n")
        stdout = completed.stdout.rstrip("\n")
        raise AssertionError(f"kubectl exited {completed.returncode}\nstderr:\n{stderr}\nstdout:\n{stdout}")
    return completed.stdout


def zipline_bundle(action: str, backtest: str) -> str:
    """Run zipline_bundle.py in the Zipline pod, where the run reads its bundle."""
    completed = subprocess.run(
        [
            "kubectl",
            "--context",
            KIND_CONTEXT,
            "-n",
            NAMESPACE,
            "exec",
            "-i",
            "deploy/zipline",
            "--",
            "python",
            "-",
            action,
            backtest,
        ],
        input=ZIPLINE_BUNDLE_SCRIPT.read_text(encoding="utf-8"),
        capture_output=True,
        text=True,
        timeout=300,
        check=False,
    )
    return _kubectl_output(completed)


def kubectl(*args: str) -> str:
    completed = subprocess.run(
        ["kubectl", "--context", KIND_CONTEXT, "-n", NAMESPACE, *args],
        capture_output=True,
        text=True,
        timeout=330,
        check=False,
    )
    return _kubectl_output(completed)


def pod_names(app: str) -> set[str]:
    output = kubectl("get", "pods", "-l", f"app.kubernetes.io/name={app}", "-o", "jsonpath={.items[*].metadata.name}")
    return set(output.split())


def restart_zipline() -> None:
    """Roll deploy/zipline and wait until the old pod is deleted.

    The old pod has to be gone, not only Terminating, or a broker still
    holding its address could pass by reaching it.
    """
    old_pods = pod_names("zipline")
    assert old_pods, "no zipline pod before the restart"
    kubectl("rollout", "restart", "deploy/zipline")
    kubectl("rollout", "status", "deploy/zipline", "--timeout=300s")
    deadline = time.monotonic() + POD_GONE_TIMEOUT_S
    while old_pods & pod_names("zipline"):
        assert time.monotonic() < deadline, f"old zipline pods still present: {old_pods & pod_names('zipline')}"
        time.sleep(2)
    assert pod_names("zipline"), "no zipline pod after the restart"


def bundle_state(backtest: str) -> dict:
    return json.loads(zipline_bundle("state", backtest).strip().splitlines()[-1])


def exercise_broker_grpc_tls() -> str:
    """The ServingStatus name from the TLS health call through Traefik."""
    path = pathlib.Path(__file__).with_name("grpc_tls.py")
    spec = importlib.util.spec_from_file_location("foreverbull_e2e_grpc_tls", path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module.exercise_broker_grpc_tls()


def assert_run_traded(output: str, backtest: str = "demo") -> None:
    """The run made trades and measured a nonzero benchmark.

    Before the fix the demo held no position and its benchmark stayed at
    zero, so the summary printed the no-trades notice and +0.0%. The
    stored periods are read through the broker, as `fbull backtest
    execution` does, so a rounded summary cannot hide a zero.
    """
    assert NO_TRADES_NOTICE not in output, output
    assert re.search(r"Benchmark \(SPY\) total\s+[+-]\d+\.\d%", output) is not None, output
    match = re.search(r"fbull backtest execution ([0-9a-f]+)", output)
    assert match is not None, output
    ids = [current.id for current in broker.backtest.list_executions(backtest) if current.id.startswith(match.group(1))]
    assert len(ids) == 1, ids
    _, periods, _, _ = broker.backtest.get_execution(ids[0])
    assert periods, ids[0]
    # A daily fill moves cash on its session, so these are the days with trades.
    trade_days = [period for period in periods if period.capital_used != 0]
    assert len(trade_days) > 0, "no period has a fill"
    assert any(period.longs_count > 0 or period.shorts_count > 0 for period in periods)
    last = periods[-1]
    assert last.has_field("benchmark_period_return"), "benchmark return is missing"
    assert last.benchmark_period_return != 0, "benchmark return is zero"
