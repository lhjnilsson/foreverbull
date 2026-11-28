"""Broker HTTP steps that do not run a backtest."""

from inline_snapshot import snapshot
from pytest_bdd import then
from pytest_bdd import when

from end_to_end.http_api import broker_json


@when("I ask the broker for its health", target_fixture="health_body")
def request_health(kind_cluster):
    """GET /api/health once the session cluster is up. The fixture returns no handle."""
    assert kind_cluster is None
    return broker_json("GET", "/api/health")


@then("the broker says it is healthy")
def health_matches_snapshot(health_body, scenario_name):
    """Compare the health document. The scenario title is the snapshot key."""
    assert health_body == snapshot({"The broker reports that it is healthy": {"ok": True}})[scenario_name]
