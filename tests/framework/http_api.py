"""Broker HTTP calls for the BDD steps. One request, then the status."""

import json
import time
import urllib.error
import urllib.parse
import urllib.request

from collections.abc import Callable

from foreverbull.broker.config import resolve_broker_url


# One call. A hung broker fails the step instead of waiting out the job.
HTTP_TIMEOUT_S = 30
# How long a status step waits for the enum name, and how often it reads.
SERVICE_STATUS_TIMEOUT_S = 30
SERVICE_STATUS_POLL_S = 1
# Strategy service image fbenv loads into Kind for VERSION=local.
# The Zipline engine image stays the backtest runtime.
SERVICE_IMAGE = "ghcr.io/lhjnilsson/service:local"
# Not an image the cluster can pull.
BAD_SERVICE_IMAGE = "bdd/not-an-image:missing"


# A stored execution's JSON stays under this. A larger body is refused.
_MAX_BODY_BYTES = 8 * 1024 * 1024


def broker_call(method: str, path: str) -> tuple[int, str]:
    """Status and body text of one broker HTTP call.

    A non-200 status is returned with its body. The caller decides whether
    that status is the failure. The read stops at the body cap.
    """
    url = resolve_broker_url() + path
    request = urllib.request.Request(url, method=method)
    try:
        with urllib.request.urlopen(request, timeout=HTTP_TIMEOUT_S) as response:
            status = response.status
            raw = response.read(_MAX_BODY_BYTES + 1)
    except urllib.error.HTTPError as exc:
        raw = exc.read(_MAX_BODY_BYTES + 1)
        if len(raw) > _MAX_BODY_BYTES:
            raise AssertionError(f"{method} {path} body exceeds {_MAX_BODY_BYTES} bytes")
        return exc.code, raw.decode("utf-8")
    if len(raw) > _MAX_BODY_BYTES:
        raise AssertionError(f"{method} {path} body exceeds {_MAX_BODY_BYTES} bytes")
    return status, raw.decode("utf-8")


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


def algorithm_function_names(body: dict) -> list[str]:
    """Function names on the stored algorithm, in order.

    A missing algorithm or a function without a name is a read error.
    The page shows these names on the service (web/src/routes/services.tsx).
    """
    algorithm = body.get("algorithm")
    if not isinstance(algorithm, dict):
        raise ServiceStatusReadError(f"service has no algorithm: {body}")
    functions = algorithm.get("functions")
    if not isinstance(functions, list) or not functions:
        raise ServiceStatusReadError(f"service algorithm has no functions: {algorithm}")
    names: list[str] = []
    for item in functions:
        if not isinstance(item, dict):
            raise ServiceStatusReadError(f"service algorithm function is not an object: {item!r}")
        name = item.get("name")
        if not isinstance(name, str) or name.strip() == "":
            raise ServiceStatusReadError(f"service algorithm function has no name: {item!r}")
        names.append(name)
    return names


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


class ServiceStatusReadError(Exception):
    """The service could not be read. This is not a status that is still waiting."""


def latest_service_status(body: dict) -> str:
    """The status with the latest OccurredAt. A missing list is a read error."""
    statuses = body.get("statuses")
    if not isinstance(statuses, list):
        raise ServiceStatusReadError(f"service has no status list: {body}")
    ranked: list[tuple[str, str]] = []
    for item in statuses:
        if not isinstance(item, dict):
            continue
        status = item.get("status")
        if not isinstance(status, str):
            continue
        occurred = item.get("OccurredAt")
        ranked.append((occurred if isinstance(occurred, str) else "", status))
    if not ranked:
        return ""
    ranked.sort(key=lambda pair: pair[0])
    return ranked[-1][1]


def service_shows_status(body: dict, expected: str) -> bool:
    """True when any status entry is the expected enum name."""
    statuses = body.get("statuses")
    if not isinstance(statuses, list):
        raise ServiceStatusReadError(f"service has no status list: {body}")
    return any(isinstance(item, dict) and item.get("status") == expected for item in statuses)


def fetch_service(image: str) -> dict:
    """GET one service. An HTTP or connection error is raised, not retried."""
    query = urllib.parse.urlencode({"image": image})
    try:
        return broker_json("GET", f"/api/services?{query}")
    except AssertionError as exc:
        raise ServiceStatusReadError(str(exc)) from exc
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        raise ServiceStatusReadError(str(exc)) from exc


def wait_for_service_status(
    image: str,
    expected: str,
    *,
    timeout_s: float = SERVICE_STATUS_TIMEOUT_S,
    poll_s: float = SERVICE_STATUS_POLL_S,
    now: Callable[[], float] = time.monotonic,
    sleep: Callable[[float], None] = time.sleep,
    read: Callable[[str], dict] | None = None,
) -> str | None:
    """Poll until the service shows expected, or the deadline passes.

    A read error is raised at once. At the deadline, return the saw line
    (the last status and how long the step waited). None means it matched.
    """
    fetch = fetch_service if read is None else read
    deadline = now() + timeout_s
    last = ""
    while True:
        body = fetch(image)
        last = latest_service_status(body)
        if service_shows_status(body, expected):
            return None
        if now() >= deadline:
            seen = last if last else "no status"
            number = int(timeout_s) if timeout_s == int(timeout_s) else timeout_s
            return f"{seen} after {number} seconds"
        remaining = deadline - now()
        sleep(poll_s if remaining > poll_s else remaining)
