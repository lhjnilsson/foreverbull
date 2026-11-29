"""Registration steps. Start is not called: that path is not implemented."""

import urllib.parse

from framework.asserting import saw_wanted
from framework.http_api import SERVICE_IMAGE
from framework.http_api import broker_json
from framework.http_api import service_has_status
from pytest_bdd import parsers
from pytest_bdd import then
from pytest_bdd import when


@when("I register a service", target_fixture="service_image")
def register_service():
    """POST /api/services. The route stores the image and does not start it."""
    broker_json("POST", "/api/services", {"image": SERVICE_IMAGE})
    return SERVICE_IMAGE


@then(parsers.parse('the service status is "{expected}"'))
def service_status_is(service_image, expected):
    """Read the service back and require the status enum name.

    One GET. There is no wait: a status that is still CREATED fails the step.
    """
    query = urllib.parse.urlencode({"image": service_image})
    body = broker_json("GET", f"/api/services?{query}")
    assert service_has_status(body, expected), saw_wanted(body.get("statuses"), expected)
