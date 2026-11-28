"""Collection and summary redaction for the root tests/ suite.

These do not install Kind. The product job is what runs the cluster.
"""

import importlib.util
import os
import subprocess
import sys

from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
TESTS = ROOT / "tests"


def _load(name: str, filename: str):
    path = TESTS / "end_to_end" / filename
    spec = importlib.util.spec_from_file_location(name, path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def _collect(*extra: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [
            sys.executable,
            "-m",
            "pytest",
            str(TESTS),
            "--collect-only",
            "-q",
            "--inline-snapshot=report",
            *extra,
        ],
        cwd=ROOT / "client",
        capture_output=True,
        text=True,
        check=False,
    )


_SMOKE = (
    "test_the_broker_reports_that_it_is_healthy",
    "test_the_demo_backtest_trades_and_reports_its_return",
    "test_the_grafana_dashboards_link_to_the_foreverbull_web_page",
    "test_remote_grpc_over_tls_through_traefik_works",
    "test_a_stale_bundle_rebuilds_exactly_once",
    "test_the_broker_keeps_working_through_a_zipline_restart",
)


def test_smoke_collects_the_demo_coverage():
    completed = _collect("--smoke")
    assert completed.returncode == 0, completed.stdout + completed.stderr
    node_ids = completed.stdout
    for name in _SMOKE:
        assert name in node_ids
    assert "test_a_registered_service_becomes_ready" not in node_ids
    assert "test_start_stop" not in node_ids


def test_full_collection_includes_the_nightly_scenarios():
    completed = _collect()
    assert completed.returncode == 0, completed.stdout + completed.stderr
    node_ids = completed.stdout
    for name in _SMOKE:
        assert name in node_ids
    assert "test_a_registered_service_becomes_ready" in node_ids


def _collect_in_ci(*extra: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, "-m", "pytest", str(TESTS), "--collect-only", "-q", *extra],
        cwd=ROOT / "client",
        capture_output=True,
        text=True,
        check=False,
        env={**os.environ, "CI": "true"},
    )


_NO_FLAG = (
    "CI is set, but --inline-snapshot wasn't passed. "
    "In CI only report and short-report are allowed, because they compare snapshots "
    "and leave the files unchanged. Pass --inline-snapshot=report."
)


def _rejected_mode(named: str) -> str:
    return (
        f"CI is set, so --inline-snapshot can't include {named}. "
        "In CI only report and short-report are allowed, because they compare snapshots "
        "and leave the files unchanged. Pass --inline-snapshot=report."
    )


def _lines(completed: subprocess.CompletedProcess[str]) -> list[str]:
    return (completed.stdout + "\n" + completed.stderr).splitlines()


def _assert_error_line(completed: subprocess.CompletedProcess[str], expected: str) -> None:
    assert f"ERROR: {expected}" in _lines(completed), completed.stdout + completed.stderr


def test_ci_accepts_compare_only_snapshot_modes_and_rejects_writes():
    report = _collect_in_ci("--inline-snapshot=report")
    short = _collect_in_ci("--inline-snapshot=short-report")
    assert report.returncode == 0, report.stdout + report.stderr
    assert short.returncode == 0, short.stdout + short.stderr

    missing = _collect_in_ci()
    _assert_error_line(missing, _NO_FLAG)
    _assert_error_line(_collect_in_ci("--inline-snapshot=disable"), _rejected_mode("disable"))
    _assert_error_line(_collect_in_ci("--inline-snapshot=report,create"), _rejected_mode("create"))

    for mode in ("disable", "create", "fix", "trim", "update", "review", "report,create"):
        refused = _collect_in_ci(f"--inline-snapshot={mode}")
        assert refused.returncode != 0, refused.stdout + refused.stderr


def _collect_without_ci(*extra: str) -> subprocess.CompletedProcess[str]:
    env = {key: value for key, value in os.environ.items() if key != "CI"}
    return subprocess.run(
        [sys.executable, "-m", "pytest", str(TESTS), "--collect-only", "-q", *extra],
        cwd=ROOT / "client",
        capture_output=True,
        text=True,
        check=False,
        env=env,
        timeout=60,
    )


def test_snapshot_hook_stays_off_when_ci_is_unset():
    cases: list[list[str]] = [[]]
    cases.extend(
        [[f"--inline-snapshot={mode}"] for mode in ("create", "fix", "trim", "update", "review", "disable", "report")]
    )
    for extra in cases:
        completed = _collect_without_ci(*extra)
        lines = _lines(completed)
        assert not any(line.startswith("ERROR: CI is set") for line in lines), completed.stdout + completed.stderr
        assert completed.returncode != 4, completed.stdout + completed.stderr


def test_stable_summary_drops_ids_and_keeps_the_metric_lines():
    summary = _load("foreverbull_e2e_summary", "summary.py")
    raw = (
        "execution, : 100% (61 of 61 steps done)\r"
        "✔ Backtest finished: demo · 2021-01-01 → 2021-03-31 · provider: yahoo\n"
        "\n"
        "  Start         $100,000.00  End                    $94,591.32\n"
        "  Total return        -5.4%  Benchmark (SPY) total       +5.9%\n"
        "  Price return        -5.4%  Benchmark (SPY) price       +5.6%\n"
        "  Sharpe              -2.02  Sortino                     -2.37\n"
        "  Max drawdown        -6.8%  Active days              12 of 61\n"
        "\n"
        "  Dividends paid on the ex-date: the cash lands then, not on the pay date.\n"
        "\n"
        "  Details: uv run fbull backtest execution 6e433940\n"
        "  Charts:  http://localhost:3000/d/ee9ep4jxtwkcgf?var-execution=6e433940-68a9-44b0-ba83-93123afeaabc\n"
    )
    assert summary.stable_run_summary(raw) == (
        "✔ Backtest finished: demo · 2021-01-01 → 2021-03-31 · provider: yahoo\n"
        "Start $100,000.00 End $94,591.32\n"
        "Total return -5.4% Benchmark (SPY) total +5.9%\n"
        "Price return -5.4% Benchmark (SPY) price +5.6%\n"
        "Sharpe -2.02 Sortino -2.37\n"
        "Max drawdown -6.8% Active days 12 of 61\n"
        "Dividends paid on the ex-date: the cash lands then, not on the pay date.\n"
    )


def test_created_service_has_not_reached_ready():
    http_api = _load("foreverbull_e2e_http_api", "http_api.py")
    created = {"Image": "bdd/not-started:local", "statuses": [{"status": "CREATED"}]}
    ready = {"Image": "bdd/not-started:local", "statuses": [{"status": "READY"}]}
    assert http_api.service_has_status(created, "READY") is False
    assert http_api.service_has_status(ready, "READY") is True
