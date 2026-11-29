"""Kind and fbull helpers shared by the product steps.

The kubectl helpers stay in this module so a unit test can patch
``subprocess.run`` on the module that issues the command.
"""

import json
import os
import pathlib
import re
import shlex
import subprocess
import time

import grpc
import typer

from click.testing import Result
from typer.testing import CliRunner

from foreverbull import broker


REPO_ROOT = pathlib.Path(__file__).resolve().parents[2]
TEMPLATES = REPO_ROOT / "client" / "templates" / "simple"
# Piped to `python -` in the Zipline pod. The file stays next to the e2e
# tests; this module only sends those bytes.
ZIPLINE_BUNDLE_SCRIPT = pathlib.Path(__file__).resolve().parents[1] / "e2e" / "zipline_bundle.py"
# fbenv's defaults: Kind cluster `foreverbull`, Helm namespace `foreverbull`.
KIND_CONTEXT = "kind-foreverbull"
NAMESPACE = "foreverbull"
# summary.print_run_summary prints this when no period closed with a position.
NO_TRADES_NOTICE = "No trades:"
# Ceiling for the old Zipline pod to finish terminating after a rollout.
POD_GONE_TIMEOUT_S = 180
# A backtest name interpolated into SQL. Anything else is refused.
_BACKTEST_NAME = re.compile(r"[A-Za-z0-9][A-Za-z0-9_-]{0,62}")


class StoredReadError(Exception):
    """Stored rows could not be read. This is not the refusal assertion."""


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


def zipline_bundle(action: str, backtest: str, *extra: str) -> str:
    """Run zipline_bundle.py in the Zipline pod, where the run reads its bundle.

    extra is appended after the backtest name. The run action passes the
    execution id there.
    """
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
            *extra,
        ],
        input=ZIPLINE_BUNDLE_SCRIPT.read_text(encoding="utf-8"),
        capture_output=True,
        text=True,
        timeout=300,
        check=False,
    )
    return _kubectl_output(completed)


def execution_ids(backtest: str) -> tuple[str, ...]:
    """Execution ids stored for one backtest, in id order."""
    try:
        rows = broker.backtest.list_executions(backtest)
    except (grpc.RpcError, OSError) as exc:
        raise StoredReadError(str(exc)) from exc
    return tuple(sorted(row.id for row in rows))


def session_ids(backtest: str) -> tuple[str, ...]:
    """Session ids stored for one backtest, in id order.

    There is no list-sessions call. The row is inserted by CreateSession,
    so the check reads the table in the postgres pod.
    """
    if _BACKTEST_NAME.fullmatch(backtest) is None:
        raise StoredReadError(f"refusing to list sessions for {backtest!r}")
    sql = f"SELECT id FROM session WHERE backtest = '{backtest}' ORDER BY id"
    script = (
        'PGPASSWORD="$POSTGRES_PASSWORD" psql -U "$POSTGRES_USER" -d "$POSTGRES_DB" '
        "-v ON_ERROR_STOP=1 -tAc " + shlex.quote(sql)
    )
    try:
        output = kubectl("exec", "deploy/postgres", "--", "sh", "-c", script)
    except AssertionError as exc:
        raise StoredReadError(str(exc)) from exc
    return tuple(line.strip() for line in output.splitlines() if line.strip())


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
