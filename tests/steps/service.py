"""Registration steps. The broker starts the image after it stores it."""

import json
import time

import pytest

from framework.asserting import saw_wanted
from framework.cluster import kubectl
from framework.http_api import BAD_SERVICE_IMAGE
from framework.http_api import SERVICE_IMAGE
from framework.http_api import ServiceStatusReadError
from framework.http_api import broker_json
from framework.http_api import fetch_service
from framework.http_api import wait_for_service_status
from framework.service_pod import assert_service_pod
from framework.service_pod import failed_start_remaining
from pytest_bdd import parsers
from pytest_bdd import then
from pytest_bdd import when


# How long a deleted service pod may stay visible after the status is stored.
_POD_GONE_TIMEOUT_S = 30


class _PodNames:
    before: set[str] | None = None


@pytest.fixture
def service_pod_names() -> _PodNames:
    return _PodNames()


def _service_pod_items() -> list[dict]:
    raw = kubectl("get", "pods", "-l", "platform=foreverbull,type=service", "-o", "json")
    parsed = json.loads(raw)
    items = parsed.get("items")
    if not isinstance(items, list):
        raise AssertionError("service pod list has no items")
    return items


def _service_pod_name_set() -> set[str]:
    names: set[str] = set()
    for item in _service_pod_items():
        name = (item.get("metadata") or {}).get("name")
        if isinstance(name, str):
            names.add(name)
    return names


def _image_is_stored(image: str) -> bool:
    """True when GET finds the image. A 404 is not stored. Any other read error is raised."""
    try:
        fetch_service(image)
    except ServiceStatusReadError as exc:
        if "returned 404" in str(exc):
            return False
        raise
    return True


@when("I register a service", target_fixture="service_image")
def register_service():
    """POST /api/services when the image is not stored yet.

    The image is the primary key. A later scenario that needs the same
    READY service does not register it a second time.
    """
    if not _image_is_stored(SERVICE_IMAGE):
        broker_json("POST", "/api/services", {"image": SERVICE_IMAGE})
    return SERVICE_IMAGE


@when("I register a service with a bad image", target_fixture="service_image")
def register_bad_image(service_pod_names: _PodNames):
    """POST /api/services with an image the cluster cannot pull.

    The names already running are kept: a ready service from an earlier
    scenario shares the label and must not be treated as this failure.
    """
    service_pod_names.before = _service_pod_name_set()
    broker_json("POST", "/api/services", {"image": BAD_SERVICE_IMAGE})
    return BAD_SERVICE_IMAGE


@then(parsers.parse('the service status is "{expected}"'))
def service_status_is(service_image, expected):
    """Poll until the service shows the status, or the wait ends.

    A read error fails the step at once. The timeout names the last status.
    """
    seen = wait_for_service_status(service_image, expected)
    if seen is not None:
        _show_mismatch(seen, expected)


def _stored_reason(body: dict) -> str:
    """The error text on the ERROR status.

    The page shows that field as written (web/src/routes/services.tsx:129).
    A missing list is a read error, not an empty reason.
    """
    statuses = body.get("statuses")
    if not isinstance(statuses, list):
        raise ServiceStatusReadError(f"service has no status list: {body}")
    for item in statuses:
        if not isinstance(item, dict) or item.get("status") != "ERROR":
            continue
        error = item.get("error")
        return error if isinstance(error, str) else ""
    raise ServiceStatusReadError(f"service has no ERROR status: {statuses}")


@then(parsers.parse('the service reason is "{expected}"'))
def service_reason_is(service_image, expected):
    """The whole error text on the service, not a phrase inside it.

    The read goes through fetch_service, so an HTTP error is not an
    AssertionError. The sentence in the scenario is the expected copy.
    """
    _show_mismatch(_stored_reason(fetch_service(service_image)), expected)


@then("the service pod has the resource limits, the service account, and an owner")
def service_pod_is_hardened():
    """The running service pod matches the chart: limits, account, broker owner."""
    items = [item for item in _service_pod_items() if (item.get("status") or {}).get("phase") == "Running"]
    if not items:
        raise AssertionError("no running service pod")
    raw = kubectl("get", "pods", "-l", "app.kubernetes.io/name=foreverbull", "-o", "json")
    brokers = [
        item for item in json.loads(raw).get("items", []) if (item.get("status") or {}).get("phase") == "Running"
    ]
    if len(brokers) != 1:
        raise AssertionError(f"expected one running broker pod, found {len(brokers)}")
    meta = brokers[0].get("metadata") or {}
    for pod in items:
        assert_service_pod(pod, meta.get("name", ""), meta.get("uid", ""))


@then("no pod from that failed start remains")
def no_failed_service_pod(service_pod_names: _PodNames):
    """Pods this registration added are gone. A pod that was already running stays."""
    if service_pod_names.before is None:
        raise AssertionError("the failed start was not registered")
    deadline = time.monotonic() + _POD_GONE_TIMEOUT_S
    problems = failed_start_remaining(service_pod_names.before, _service_pod_items(), BAD_SERVICE_IMAGE)
    while problems and time.monotonic() < deadline:
        time.sleep(1)
        problems = failed_start_remaining(service_pod_names.before, _service_pod_items(), BAD_SERVICE_IMAGE)
    if problems:
        raise AssertionError(f"service pods from the failed start remain: {problems}")


def _show_mismatch(saw: str, wanted: str) -> None:
    """Print the saw/wanted text, then raise that same string.

    The run uses -s, so a mismatch is in the log. A match does not
    print and does not raise.
    """
    if saw == wanted:
        return
    message = saw_wanted(saw, wanted)
    print(message)
    raise AssertionError(message)
