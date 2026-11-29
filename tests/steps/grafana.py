"""Grafana dashboard link steps."""

from framework.asserting import assert_absent
from framework.asserting import assert_contains
from framework.cluster import kubectl
from pytest_bdd import then
from pytest_bdd import when


@when("I read the provisioned overview and execution dashboards", target_fixture="dashboards")
def read_dashboards():
    """Read the two provisioned dashboard files from the Grafana pod."""
    overview = kubectl(
        "exec",
        "deploy/grafana",
        "--",
        "cat",
        "/etc/grafana/provisioning/dashboards/backtest-overview.json",
    )
    execution = kubectl(
        "exec",
        "deploy/grafana",
        "--",
        "cat",
        "/etc/grafana/provisioning/dashboards/executions.json",
    )
    return overview, execution


@then("they link to the foreverbull web page")
def dashboards_link(dashboards):
    """The overview opens the backtests page and the execution dashboard uses that origin."""
    overview, execution = dashboards
    assert_contains(overview, "http://localhost:8080/backtests")
    assert_contains(execution, "http://localhost:8080${web_path}")


@then("no link placeholder is left")
def no_link_placeholder(dashboards):
    """The image entrypoint replaced the placeholder before Grafana started."""
    overview, execution = dashboards
    assert_absent(overview, "__FOREVERBULL_WEB_URL__")
    assert_absent(execution, "__FOREVERBULL_WEB_URL__")
