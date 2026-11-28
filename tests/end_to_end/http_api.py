"""Broker HTTP calls for the BDD steps. One request, then the status."""

import json
import urllib.error
import urllib.parse
import urllib.request

from foreverbull.broker.config import resolve_broker_url


# One call. A hung broker fails the step instead of waiting out the job.
HTTP_TIMEOUT_S = 30
# Registered by the xfail scenario. Create stores the image and does not start it.
SERVICE_IMAGE = "bdd/not-started:local"


def broker_json(method: str, path: str, body: dict | None = None) -> dict:
    """One broker HTTP call. A non-200 response or a non-object body fails the step."""
    url = resolve_broker_url() + path
    data = None
    headers = {}
    if body is not None:
        data = json.dumps(body).encode("utf-8")
        headers["Content-Type"] = "application/json"
    request = urllib.request.Request(url, data=data, headers=headers, method=method)
    try:
        with urllib.request.urlopen(request, timeout=HTTP_TIMEOUT_S) as response:
            raw = response.read()
    except urllib.error.HTTPError as exc:
        detail = exc.read().decode("utf-8", errors="replace")
        raise AssertionError(f"{method} {path} returned {exc.code}: {detail}") from exc
    parsed = json.loads(raw)
    assert isinstance(parsed, dict), f"{method} {path} returned {type(parsed).__name__}, want an object"
    return parsed


def service_has_status(body: dict, expected: str) -> bool:
    """True when any stored status entry is the expected enum name.

    protojson emits the enum name (`READY`, `CREATED`) on each `statuses` entry.
    The row order is not a contract, so the check looks at every entry.
    A missing list fails the step.
    """
    statuses = body.get("statuses")
    assert isinstance(statuses, list), f"service has no status list: {body}"
    found = [item.get("status") for item in statuses if isinstance(item, dict)]
    return expected in found
