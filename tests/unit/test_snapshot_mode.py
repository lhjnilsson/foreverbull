"""CI may compare snapshots. A writing mode is a usage error."""

import os
import subprocess
import sys

from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
E2E = ROOT / "tests" / "e2e"
_COMPARE_ONLY = frozenset({"report", "short-report"})

_NO_FLAG = (
    "CI is set, but --inline-snapshot wasn't passed. "
    "In CI only report and short-report are allowed, because they compare snapshots "
    "and leave the files unchanged. Pass --inline-snapshot=report."
)


def _collect_in_ci(*extra: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, "-m", "pytest", str(E2E), "--collect-only", "-q", *extra],
        cwd=ROOT / "client",
        capture_output=True,
        text=True,
        check=False,
        env={**os.environ, "CI": "true"},
    )


def _collect_without_ci(*extra: str) -> subprocess.CompletedProcess[str]:
    env = {key: value for key, value in os.environ.items() if key != "CI"}
    return subprocess.run(
        [sys.executable, "-m", "pytest", str(E2E), "--collect-only", "-q", *extra],
        cwd=ROOT / "client",
        capture_output=True,
        text=True,
        check=False,
        env=env,
        timeout=60,
    )


def _rejected_mode(named: str) -> str:
    return (
        f"CI is set, so --inline-snapshot can't include {named}. "
        "In CI only report and short-report are allowed, because they compare snapshots "
        "and leave the files unchanged. Pass --inline-snapshot=report."
    )


def _lines(completed: subprocess.CompletedProcess[str]) -> list[str]:
    return (completed.stdout + "\n" + completed.stderr).splitlines()


def _assert_usage_error(completed: subprocess.CompletedProcess[str], expected: str) -> None:
    # pytest.UsageError exits 4. The ERROR line alone can be a failed assertion.
    assert completed.returncode == 4, completed.stdout + completed.stderr
    assert f"ERROR: {expected}" in _lines(completed), completed.stdout + completed.stderr


def _rejection(mode: str) -> str:
    flags = {part.strip() for part in mode.split(",") if part.strip()}
    named = ", ".join(sorted(flags - _COMPARE_ONLY))
    return _rejected_mode(named)


def test_ci_accepts_compare_only_snapshot_modes_and_rejects_writes():
    report = _collect_in_ci("--inline-snapshot=report")
    short = _collect_in_ci("--inline-snapshot=short-report")
    assert report.returncode == 0, report.stdout + report.stderr
    assert short.returncode == 0, short.stdout + short.stderr

    _assert_usage_error(_collect_in_ci(), _NO_FLAG)
    for mode in ("disable", "create", "fix", "trim", "update", "review", "report,create"):
        _assert_usage_error(_collect_in_ci(f"--inline-snapshot={mode}"), _rejection(mode))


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
