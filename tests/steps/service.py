"""Registration steps. Start is not called: that path is not implemented."""

from framework.asserting import saw_wanted
from framework.http_api import BAD_SERVICE_IMAGE
from framework.http_api import SERVICE_IMAGE
from framework.http_api import ServiceStatusReadError
from framework.http_api import broker_json
from framework.http_api import fetch_service
from framework.http_api import wait_for_service_status
from pytest_bdd import parsers
from pytest_bdd import then
from pytest_bdd import when


@when("I register a service", target_fixture="service_image")
def register_service():
    """POST /api/services. The route stores the image and does not start it."""
    broker_json("POST", "/api/services", {"image": SERVICE_IMAGE})
    return SERVICE_IMAGE


@when("I register a service with a bad image", target_fixture="service_image")
def register_bad_image():
    """POST /api/services with an image the cluster cannot run.

    The route stores that image and does not start it, the same as a real image.
    """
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
    A missing list is a read error, not the status the xfail expects.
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


def _show_mismatch(saw: str, wanted: str) -> None:
    """Print the saw/wanted text, then raise that same string.

    Nightly pytest does not print an xfail assertion. The run uses -s,
    so this line is in the log. A match does not print and does not raise.
    """
    if saw == wanted:
        return
    message = saw_wanted(saw, wanted)
    print(message)
    raise AssertionError(message)
