"""Grafana dashboard link steps."""

from pytest_bdd import then
from pytest_bdd import when

from end_to_end.cluster import kubectl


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
    assert "http://localhost:8080/backtests" in overview
    assert "http://localhost:8080${web_path}" in execution


@then("no link placeholder is left")
def no_link_placeholder(dashboards):
    """The image entrypoint replaced the placeholder before Grafana started."""
    overview, execution = dashboards
    assert "__FOREVERBULL_WEB_URL__" not in overview
    assert "__FOREVERBULL_WEB_URL__" not in execution
