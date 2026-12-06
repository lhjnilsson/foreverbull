"""Service status lookup."""

import urllib.error

import pytest

from framework.http_api import ServiceStatusReadError
from framework.http_api import algorithm_function_names
from framework.http_api import fetch_service
from framework.http_api import latest_service_status
from framework.http_api import service_has_status
from framework.http_api import wait_for_service_status


def test_algorithm_function_names_are_the_stored_names():
    body = {"algorithm": {"filePath": "/app/algorithm.py", "functions": [{"name": "handle_data"}]}}
    assert algorithm_function_names(body) == ["handle_data"]


def test_algorithm_function_names_refuse_a_missing_algorithm():
    with pytest.raises(ServiceStatusReadError, match="no algorithm"):
        algorithm_function_names({"algorithm": None})
    with pytest.raises(ServiceStatusReadError, match="no functions"):
        algorithm_function_names({"algorithm": {"functions": []}})


def test_created_service_has_not_reached_ready():
    created = {"Image": "bdd/not-started:local", "statuses": [{"status": "CREATED"}]}
    ready = {"Image": "bdd/not-started:local", "statuses": [{"status": "READY"}]}
    assert service_has_status(created, "READY") is False
    assert service_has_status(ready, "READY") is True


def test_latest_status_is_the_newest_occurred_at():
    body = {
        "statuses": [
            {"status": "CREATED", "OccurredAt": "2024-01-01T00:00:00Z"},
            {"status": "ERROR", "OccurredAt": "2024-01-01T00:00:02Z"},
            {"status": "READY", "OccurredAt": "2024-01-01T00:00:01Z"},
        ]
    }
    assert latest_service_status(body) == "ERROR"


class _Clock:
    def __init__(self) -> None:
        self.t = 0.0
        self.slept: list[float] = []

    def now(self) -> float:
        return self.t

    def sleep(self, seconds: float) -> None:
        self.slept.append(seconds)
        self.t += seconds


def test_wait_returns_when_the_status_appears():
    clock = _Clock()
    seen = {"n": 0}

    def read(_image: str) -> dict:
        seen["n"] += 1
        status = "CREATED" if seen["n"] == 1 else "READY"
        return {"statuses": [{"status": status}]}

    wait_for_service_status("img", "READY", timeout_s=5, poll_s=1, now=clock.now, sleep=clock.sleep, read=read)
    assert seen["n"] == 2
    assert clock.slept == [1]


def test_wait_names_the_last_status_at_the_deadline():
    clock = _Clock()

    def read(_image: str) -> dict:
        return {"statuses": [{"status": "CREATED", "OccurredAt": "2024-01-01T00:00:00Z"}]}

    seen = wait_for_service_status("img", "READY", timeout_s=2, poll_s=1, now=clock.now, sleep=clock.sleep, read=read)
    assert seen == "CREATED after 2 seconds"
    assert clock.t == 2


def test_wait_names_no_status_when_none_was_read():
    clock = _Clock()

    def read(_image: str) -> dict:
        return {"statuses": []}

    seen = wait_for_service_status("img", "READY", timeout_s=2, poll_s=1, now=clock.now, sleep=clock.sleep, read=read)
    assert seen == "no status after 2 seconds"
    assert latest_service_status({"statuses": []}) == ""


def test_wait_raises_a_read_error_without_another_read():
    clock = _Clock()
    calls = {"n": 0}

    def read(_image: str) -> dict:
        calls["n"] += 1
        if calls["n"] == 1:
            return {"statuses": [{"status": "CREATED"}]}
        raise ServiceStatusReadError("GET /api/services returned 500: down")

    with pytest.raises(ServiceStatusReadError, match="500"):
        wait_for_service_status("img", "ERROR", timeout_s=10, poll_s=1, now=clock.now, sleep=clock.sleep, read=read)
    assert calls["n"] == 2
    assert clock.slept == [1]


def test_status_step_prints_the_same_text_it_raises(monkeypatch, capsys):
    from steps.service import service_status_is

    monkeypatch.setattr("steps.service.wait_for_service_status", lambda _image, _expected: "CREATED after 30 seconds")
    with pytest.raises(AssertionError) as raised:
        service_status_is("bdd/not-started:local", "READY")
    message = str(raised.value)
    assert capsys.readouterr().out == f"{message}\n"
    assert message == "saw:\nCREATED after 30 seconds\nwanted:\nREADY"


def test_reason_step_prints_the_same_text_it_raises(monkeypatch, capsys):
    from steps.service import service_reason_is

    monkeypatch.setattr(
        "steps.service.fetch_service",
        lambda _image: {"statuses": [{"status": "ERROR", "error": "pulled nothing"}]},
    )
    with pytest.raises(AssertionError) as raised:
        service_reason_is("bdd/not-an-image:missing", "Couldn't pull the image")
    message = str(raised.value)
    assert capsys.readouterr().out == f"{message}\n"
    assert message == "saw:\npulled nothing\nwanted:\nCouldn't pull the image"


def test_service_reason_reads_through_fetch_service(monkeypatch):
    from steps.service import service_reason_is

    def broken(image: str) -> dict:
        assert image == "bdd/not-an-image:missing"
        raise ServiceStatusReadError("GET /api/services returned 500: down")

    monkeypatch.setattr("steps.service.fetch_service", broken)
    with pytest.raises(ServiceStatusReadError, match="500"):
        service_reason_is("bdd/not-an-image:missing", "Couldn't pull the image")


def test_service_reason_rejects_a_missing_status_list(monkeypatch):
    from steps.service import service_reason_is

    monkeypatch.setattr("steps.service.fetch_service", lambda _image: {"Image": "bdd/not-an-image:missing"})
    with pytest.raises(ServiceStatusReadError, match="no status list"):
        service_reason_is("bdd/not-an-image:missing", "Couldn't pull the image")


def test_fetch_service_reports_an_http_error_as_a_read_error(monkeypatch):
    def broken(_method: str, _path: str, body: dict | None = None) -> dict:
        del body
        raise AssertionError("GET /api/services returned 500: down")

    monkeypatch.setattr("framework.http_api.broker_json", broken)
    with pytest.raises(ServiceStatusReadError, match="500"):
        fetch_service("bdd/not-an-image:missing")


def test_fetch_service_reports_a_connection_error_as_a_read_error(monkeypatch):
    def broken(_method: str, _path: str, body: dict | None = None) -> dict:
        del body
        raise urllib.error.URLError("connection refused")

    monkeypatch.setattr("framework.http_api.broker_json", broken)
    with pytest.raises(ServiceStatusReadError, match="connection refused"):
        fetch_service("bdd/not-started:local")
