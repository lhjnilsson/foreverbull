"""Collection of the product scenarios. These do not install Kind."""

import importlib.util
import subprocess
import sys

from pathlib import Path


ROOT = Path(__file__).resolve().parents[2]
E2E = ROOT / "tests" / "e2e"

# The scenario function names are the collected ids. The module path is
# e2e/test_features.py because that is where test_features.py lives.
_DIVIDENDS = "e2e/test_features.py::test_dividends_are_credited_on_the_exdate"
_RERUN = "e2e/test_features.py::test_two_runs_of_the_demo_backtest_are_identical"
_DRY_RUN = (
    "e2e/test_features.py::test_a_dryrun_paper_deployment_starts_without_a_trading_profile_and_sends_no_orders"
)
_CLI_CREATE = "e2e/test_features.py::test_creating_a_strategy_with_fbull_strategy_create_works"
_RESTART = (
    "e2e/test_features.py::test_stopping_and_starting_foreverbull_keeps_the_demo_backtest_and_its_result"
)
_SMOKE = (
    "e2e/test_features.py::test_the_broker_reports_that_it_is_healthy",
    "e2e/test_features.py::test_the_demo_backtest_trades_and_reports_its_return",
    "e2e/test_features.py::test_the_demo_runs_cash_and_value_add_up_every_session",
    "e2e/test_features.py::test_the_demo_runs_total_and_price_returns_follow_from_its_value_and_dividends",
    "e2e/test_features.py::test_the_demo_runs_metrics_match_a_recomputation_from_its_daily_returns",
    "e2e/test_features.py::test_the_demo_run_has_one_period_per_nyse_session",
    "e2e/test_features.py::test_the_demo_runs_fills_come_on_the_next_session_at_the_close_with_slippage",
    "e2e/test_features.py::test_a_stale_bundle_rebuilds_exactly_once",
    "e2e/test_features.py::test_the_broker_keeps_working_through_a_zipline_restart",
    "e2e/test_features.py::test_the_grafana_dashboards_link_to_the_foreverbull_web_page",
    "e2e/test_features.py::test_remote_grpc_over_tls_through_traefik_works",
)
_READY = "e2e/test_features.py::test_a_registered_service_becomes_ready"
_BAD_IMAGE = "e2e/test_features.py::test_a_service_with_a_bad_image_goes_to_error_with_a_clear_reason"
_AGAIN = "e2e/test_features.py::test_a_service_in_error_can_be_registered_again"
_UNREACHABLE = (
    "e2e/test_features.py::test_signing_in_when_the_broker_doesnt_answer_says_foreverbull_couldnt_be_reached"
)
_IMPORT = (
    "e2e/test_features.py::test_running_a_backtest_whose_algorithm_file_cant_be_imported_"
    "says_which_line_failed"
)
_LIST = (
    "e2e/test_features.py::test_listing_backtests_when_the_broker_doesnt_answer_"
    "says_foreverbull_couldnt_be_reached"
)


def _collect(*extra: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [
            sys.executable,
            "-m",
            "pytest",
            str(E2E),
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


def _node_ids(completed: subprocess.CompletedProcess[str]) -> list[str]:
    return [line.strip() for line in completed.stdout.splitlines() if "::" in line]


def test_smoke_collects_the_marked_scenarios():
    completed = _collect("--smoke")
    assert completed.returncode == 0, completed.stdout + completed.stderr
    assert _node_ids(completed) == [_IMPORT, *_SMOKE, _UNREACHABLE, _LIST]
    assert _READY not in completed.stdout
    assert _BAD_IMAGE not in completed.stdout
    assert _AGAIN not in completed.stdout
    assert "test_start_stop" not in completed.stdout


def test_full_collection_includes_the_strict_xfails():
    completed = _collect()
    assert completed.returncode == 0, completed.stdout + completed.stderr
    assert _node_ids(completed) == [
        _IMPORT,
        _SMOKE[0],
        _DIVIDENDS,
        *_SMOKE[1:7],
        _RERUN,
        *_SMOKE[7:9],
        _CLI_CREATE,
        *_SMOKE[9:],
        _READY,
        _BAD_IMAGE,
        _AGAIN,
        _DRY_RUN,
        _UNREACHABLE,
        _LIST,
        _RESTART,
    ]


def test_retired_service_tag_falls_through():
    path = ROOT / "tests" / "conftest.py"
    spec = importlib.util.spec_from_file_location("product_tests_conftest", path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {path}")
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)

    assert set(module._XFAIL_REASONS) == {"xfail_experiment_empty_algorithm"}
    reason = module._XFAIL_REASONS["xfail_experiment_empty_algorithm"]
    assert reason == (
        "Observed: `fbull strategy experiment bdd-dry-run --backtest demo --rev 1` "
        "exited 1 with FailedPrecondition "
        '"The backtest run stopped early. Try again, or run `fbenv status`." '
        "Nightly run 47641262195."
    )

    def experiment():
        return None

    assert module.pytest_bdd_apply_tag("xfail_experiment_empty_algorithm", experiment) is None
    assert not hasattr(experiment, "pytestmark")
    assert "xfail_experiment_empty_algorithm" in module._STEP_XFAILS

    def scenario():
        return None

    assert module.pytest_bdd_apply_tag("xfail", scenario) is None
    assert not hasattr(scenario, "pytestmark")
    assert "xfail" not in module._XFAIL_REASONS

    def smoke():
        return None

    assert module.pytest_bdd_apply_tag("smoke", smoke) is None

    def removed_import():
        return None

    assert module.pytest_bdd_apply_tag("xfail_import_traceback", removed_import) is None
    assert "xfail_import_traceback" not in module._XFAIL_REASONS

    def removed_unreachable():
        return None

    assert module.pytest_bdd_apply_tag("xfail_unreachable_traceback", removed_unreachable) is None
    assert "xfail_unreachable_traceback" not in module._XFAIL_REASONS

    def removed_create():
        return None

    assert module.pytest_bdd_apply_tag("xfail_strategy_create_unimplemented", removed_create) is None
    assert not hasattr(removed_create, "pytestmark")
    assert "xfail_strategy_create_unimplemented" not in module._XFAIL_REASONS

    def removed_version():
        return None

    assert module.pytest_bdd_apply_tag("xfail_strategy_version_add_unimplemented", removed_version) is None
    assert not hasattr(removed_version, "pytestmark")
    assert "xfail_strategy_version_add_unimplemented" not in module._XFAIL_REASONS
