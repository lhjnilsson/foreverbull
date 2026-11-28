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
    "end_to_end.steps.api",
    "end_to_end.steps.backtest",
    "end_to_end.steps.cluster",
    "end_to_end.steps.grafana",
    "end_to_end.steps.service",
    "end_to_end.steps.tls",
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


def pytest_collection_modifyitems(config: pytest.Config, items: list[pytest.Item]) -> None:
    """--smoke keeps marked tests and drops the rest from the run."""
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


def pytest_bdd_apply_tag(tag: str, function):
    """@xfail on a scenario is strict: a pass fails the suite.

    Returning True tells pytest-bdd this tag is handled. @smoke falls
    through and becomes the smoke marker.
    """
    if tag != "xfail":
        return None
    marker = pytest.mark.xfail(
        reason="tagged @xfail in the feature file; remove the tag once this scenario passes",
        strict=True,
        raises=AssertionError,
    )
    marker(function)
    return True


@pytest.fixture
def scenario_name(request: pytest.FixtureRequest) -> str:
    """Gherkin scenario title. Shared steps key snapshots with it."""
    template = scenario_wrapper_template_registry.get(request.node.obj)
    if template is None:
        raise RuntimeError(f"{request.node.nodeid} is not a pytest-bdd scenario")
    return template.name
