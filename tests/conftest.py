"""Options shared by every test under tests/.

The product-e2e job passes --smoke. The nightly workflow does not, so it
runs every scenario. Step modules are plugins so a feature file can reuse
them without importing them from each test module.
"""

import os

import pytest

from pytest_bdd.scenario import scenario_wrapper_template_registry


# gRPC's c-ares resolver ignores /etc/hosts. Set this before any plugin
# import pulls grpc in. localhost still resolves for the rest of the demo.
os.environ.setdefault("GRPC_DNS_RESOLVER", "native")

pytest_plugins = [
    "framework.asserting",
    "steps.backtest",
    "steps.broker",
    "steps.cluster",
    "steps.grafana",
    "steps.environment",
    "steps.service",
    "steps.strategy",
    "steps.tls",
]

# report and short-report only print a diff. The others create, fix, or
# accept a rewrite, or they skip the comparison.
_COMPARE_ONLY_SNAPSHOT_MODES = frozenset({"report", "short-report"})


def pytest_addoption(parser: pytest.Parser) -> None:
    parser.addoption(
        "--smoke",
        action="store_true",
        default=False,
        help="run only tests and scenarios marked smoke",
    )


def pytest_configure(config: pytest.Config) -> None:
    config.addinivalue_line(
        "markers",
        "smoke: pull-request Kind check; one cluster, no extra backtest",
    )
    if not os.environ.get("CI"):
        return
    mode = config.getoption("inline_snapshot", default=None)
    flags = set()
    if mode is not None:
        flags = {part.strip() for part in str(mode).split(",") if part.strip()}
    rejected = sorted(flags - _COMPARE_ONLY_SNAPSHOT_MODES)
    if not flags:
        raise pytest.UsageError(
            "CI is set, but --inline-snapshot wasn't passed. "
            "In CI only report and short-report are allowed, because they compare snapshots "
            "and leave the files unchanged. Pass --inline-snapshot=report."
        )
    if rejected:
        named = ", ".join(rejected)
        raise pytest.UsageError(
            f"CI is set, so --inline-snapshot can't include {named}. "
            "In CI only report and short-report are allowed, because they compare snapshots "
            "and leave the files unchanged. Pass --inline-snapshot=report."
        )


# Stopping the environment scales every workload to zero. This scenario
# stays last so that stop cannot cut off a scenario collected after it.
_RESTART_LAST = "test_stopping_and_starting_foreverbull_keeps_the_demo_backtest_and_its_result"


# Registering the service image before the TLS helm upgrade leaves that
# pod owned by the broker pod TLS then replaces. The dry-run scenario
# runs after the service checks, which run after that upgrade.
_DRY_RUN_AFTER_SERVICE = (
    "test_a_dryrun_paper_deployment_starts_without_a_trading_profile_and_sends_no_orders"
)
_SERVICE_ANCHORS = (
    "test_a_registered_service_becomes_ready",
    "test_a_service_with_a_bad_image_goes_to_error_with_a_clear_reason",
)


def _named(item: pytest.Item, name: str) -> bool:
    return item.name == name or item.nodeid.endswith(name)


def _move_dry_run_after_service(items: list[pytest.Item]) -> None:
    dry = [item for item in items if _named(item, _DRY_RUN_AFTER_SERVICE)]
    if not dry:
        return
    rest = [item for item in items if item not in dry]
    last = -1
    for index, item in enumerate(rest):
        if any(_named(item, name) for name in _SERVICE_ANCHORS):
            last = index
    if last < 0:
        items[:] = [*rest, *dry]
        return
    items[:] = [*rest[: last + 1], *dry, *rest[last + 1 :]]


def _move_restart_last(items: list[pytest.Item]) -> None:
    restart = [item for item in items if _named(item, _RESTART_LAST)]
    if not restart:
        return
    rest = [item for item in items if item not in restart]
    items[:] = [*rest, *restart]


def pytest_collection_modifyitems(config: pytest.Config, items: list[pytest.Item]) -> None:
    """--smoke keeps marked tests and drops the rest from the run."""
    _move_dry_run_after_service(items)
    _move_restart_last(items)
    if not config.getoption("--smoke"):
        return
    selected = []
    deselected = []
    for item in items:
        if item.get_closest_marker("smoke") is not None:
            selected.append(item)
        else:
            deselected.append(item)
    if deselected:
        config.hook.pytest_deselected(items=deselected)
    items[:] = selected


# Observed in nightly runs 47572468366 and 47576940603, job product-e2e.
_XFAIL_REASONS = {
    "xfail_strategy_create_unimplemented": (
        "Observed: `fbull strategy create bdd-cli-create` exited 1 with "
        'UNIMPLEMENTED "method CreateStrategy not implemented". '
        "Nightly run 47572468366."
    ),
    "xfail_strategy_version_add_unimplemented": (
        "Observed: `fbull strategy version add bdd-dry-run` exited 1 with "
        'UNIMPLEMENTED "method CreateVersion not implemented". '
        "Nightly run 47576940603."
    ),
}


def pytest_bdd_apply_tag(tag: str, function):
    """A known xfail tag is strict: a pass fails the suite.

    Returning True tells pytest-bdd this tag is handled. @smoke falls
    through and becomes the smoke marker. The reason is the tag's own
    observed text.
    """
    reason = _XFAIL_REASONS.get(tag)
    if reason is None:
        return None
    marker = pytest.mark.xfail(reason=reason, strict=True, raises=AssertionError)
    marker(function)
    return True


@pytest.fixture
def scenario_name(request: pytest.FixtureRequest) -> str:
    """Gherkin scenario title. Shared steps key snapshots with it."""
    template = scenario_wrapper_template_registry.get(request.node.obj)
    if template is None:
        raise RuntimeError(f"{request.node.nodeid} is not a pytest-bdd scenario")
    return template.name
