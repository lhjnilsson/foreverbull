"""Parsing the pod JSON and the printed execution id. No cluster."""

import pytest

from framework.demo_record import parse_pod_json
from framework.demo_record import resolve_execution_id


def _payload() -> str:
    return (
        '{"results_object":"Storage.from_environment","transactions":[],"orders":[],'
        '"bars":[],"worker_closes":[],"worker_closes_error":null,"dividends":[],'
        '"sessions":["2021-01-04"],"spy_start_date":"2021-01-04"}'
    )


def test_parse_pod_json_reads_the_last_object():
    parsed = parse_pod_json("warning\n" + _payload() + "\n")
    assert parsed["results_object"] == "Storage.from_environment"
    assert parsed["sessions"] == ["2021-01-04"]


def test_parse_pod_json_rejects_a_missing_field():
    with pytest.raises(AssertionError, match="transactions"):
        parse_pod_json('{"results_object":"Storage.from_environment"}')


def test_resolve_execution_id_uses_the_printed_prefix():
    output = "fbull backtest execution abcdef12\n"
    assert resolve_execution_id(output, ["abcdef12-9999", "other"]) == "abcdef12-9999"
    with pytest.raises(AssertionError):
        resolve_execution_id(output, ["abcdef12-aaaa", "abcdef12-bbbb"])
    with pytest.raises(AssertionError):
        resolve_execution_id("no id", ["abcdef12-9999"])
