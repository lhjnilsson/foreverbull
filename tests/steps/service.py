"""Registration steps. The broker starts the image after it stores it."""

import json
import subprocess
import threading
import time

import pytest

from framework.asserting import saw_wanted
from framework.cluster import KIND_CONTEXT
from framework.cluster import NAMESPACE
from framework.cluster import kubectl
from framework.http_api import BAD_SERVICE_IMAGE
from framework.http_api import SERVICE_IMAGE
from framework.http_api import ServiceStatusReadError
from framework.http_api import algorithm_function_names
from framework.http_api import broker_call
from framework.http_api import broker_json
from framework.http_api import fetch_service
from framework.http_api import latest_service_status
from framework.http_api import wait_for_service_status
from framework.service_pod import assert_service_pod
from framework.service_pod import failed_start_remaining
from framework.service_pod import recorded_check_pod
from framework.service_pod import running_service_pod_names
from framework.service_pod import take_watch_events
from pytest_bdd import parsers
from pytest_bdd import then
from pytest_bdd import when


# How long a deleted service pod may stay visible after the status is stored.
_POD_GONE_TIMEOUT_S = 30
# How long the watch may take to connect before the register POST.
_WATCH_CONNECT_S = 2
# The same selector the list uses. The interview pod carries these labels.
_SERVICE_POD_SELECTOR = "platform=foreverbull,type=service"

# The watch for the register that is in progress. Closed at the end of the scenario.
_service_pod_watch: "ServicePodWatch | None" = None


class ServicePodWatch:
    """kubectl get -w for service pods, started before a register POST.

    The process uses the same context, namespace, and selector as the list.
    It stays up until the scenario ends, so a pod that is deleted before
    READY is still in the recorded ADDED event. close() is safe to call twice.
    """

    def __init__(self) -> None:
        self._proc: subprocess.Popen[str] | None = None
        self._stdout_thread: threading.Thread | None = None
        self._stderr_thread: threading.Thread | None = None
        self._lock = threading.Lock()
        self._buffer = ""
        self.pods: list[dict] = []
        self.stderr = ""

    def start(self) -> None:
        self._proc = subprocess.Popen(
            [
                "kubectl",
                "--context",
                KIND_CONTEXT,
                "-n",
                NAMESPACE,
                "get",
                "pods",
                "-l",
                _SERVICE_POD_SELECTOR,
                "-w",
                "--output-watch-events",
                "-o",
                "json",
            ],
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            text=True,
        )
        self._stdout_thread = threading.Thread(target=self._read_stdout, name="service-pod-watch", daemon=True)
        self._stderr_thread = threading.Thread(target=self._read_stderr, name="service-pod-watch-err", daemon=True)
        self._stdout_thread.start()
        self._stderr_thread.start()
        deadline = time.monotonic() + _WATCH_CONNECT_S
        while time.monotonic() < deadline:
            if self._proc.poll() is not None:
                code = self._proc.returncode
                self.close()
                raise AssertionError(f"service pod watch exited {code}\n{self.stderr}")
            time.sleep(0.05)

    def _read_stdout(self) -> None:
        proc = self._proc
        if proc is None or proc.stdout is None:
            return
        while True:
            chunk = proc.stdout.read(4096)
            if chunk == "":
                break
            with self._lock:
                self._buffer += chunk
                found, self._buffer = take_watch_events(self._buffer)
                self.pods.extend(found)

    def _read_stderr(self) -> None:
        proc = self._proc
        if proc is None or proc.stderr is None:
            return
        self.stderr = proc.stderr.read() or ""

    def close(self) -> list[dict]:
        proc = self._proc
        if proc is None:
            with self._lock:
                return list(self.pods)
        if proc.poll() is None:
            proc.terminate()
            try:
                proc.wait(timeout=5)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait(timeout=5)
        if self._stdout_thread is not None:
            self._stdout_thread.join(timeout=5)
        if self._stderr_thread is not None:
            self._stderr_thread.join(timeout=5)
        with self._lock:
            found, self._buffer = take_watch_events(self._buffer)
            self.pods.extend(found)
            recorded = list(self.pods)
        self._proc = None
        return recorded


def _stop_service_pod_watch() -> list[dict]:
    global _service_pod_watch
    watch = _service_pod_watch
    if watch is None:
        return []
    recorded = watch.close()
    _service_pod_watch = None
    return recorded


@pytest.fixture(autouse=True)
def service_pod_watch_cleanup():
    """Stop a register watch if the scenario ends before the check step."""
    yield
    _stop_service_pod_watch()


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
        global _service_pod_watch
        _service_pod_watch = ServicePodWatch()
        _service_pod_watch.start()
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


@then(parsers.parse('the service algorithm has the function "{name}"'))
def service_algorithm_has_function(service_image, name):
    """The stored algorithm's function names are exactly name.

    GET /api/services returns the algorithm the interview stored.
    """
    names = algorithm_function_names(fetch_service(service_image))
    _show_mismatch(", ".join(names), name)


@then("no service pod is left running")
def no_service_pod_left_running():
    """The interview pod is gone. Register deletes it before READY."""
    deadline = time.monotonic() + _POD_GONE_TIMEOUT_S
    running = running_service_pod_names(_service_pod_items())
    while running and time.monotonic() < deadline:
        time.sleep(1)
        running = running_service_pod_names(_service_pod_items())
    if running:
        raise AssertionError(f"service pods are still running: {running}")


@when("I register the same service again")
def register_same_service_again(service_image):
    """POST /api/services for an image that is already stored.

    Waits until the latest status is ERROR so a check still in progress
    is not asked to start a second time.
    """
    deadline = time.monotonic() + _POD_GONE_TIMEOUT_S
    latest = latest_service_status(fetch_service(service_image))
    while latest != "ERROR" and time.monotonic() < deadline:
        time.sleep(1)
        latest = latest_service_status(fetch_service(service_image))
    if latest != "ERROR":
        raise AssertionError(f"service is {latest}, wanted ERROR before registering again")
    broker_json("POST", "/api/services", {"image": service_image})


@then("the service is stored once")
def service_is_stored_once(service_image):
    """The image is one row. A second register does not insert another."""
    status, raw = broker_call("GET", "/api/services")
    if status != 200:
        raise ServiceStatusReadError(f"GET /api/services returned {status}: {raw}")
    parsed = json.loads(raw)
    if not isinstance(parsed, list):
        raise ServiceStatusReadError(f"service list is not a list: {raw}")
    matches = [
        item.get("Image") for item in parsed if isinstance(item, dict) and item.get("Image") == service_image
    ]
    if matches != [service_image]:
        raise AssertionError(f"stored rows for {service_image}: {matches}")


@then("the service was checked again and is in ERROR")
def service_checked_again(service_image):
    """The second check passed through INTERVIEW and ended ERROR."""
    deadline = time.monotonic() + _POD_GONE_TIMEOUT_S
    body = fetch_service(service_image)
    while time.monotonic() < deadline:
        names = _status_names(body)
        if "INTERVIEW" in names and latest_service_status(body) == "ERROR":
            return
        time.sleep(1)
        body = fetch_service(service_image)
    raise AssertionError(
        f"service statuses are {_status_names(body)}, latest {latest_service_status(body)}; "
        "wanted INTERVIEW and a latest ERROR"
    )


def _status_names(body: dict) -> list[str]:
    statuses = body.get("statuses")
    if not isinstance(statuses, list):
        raise ServiceStatusReadError(f"service has no status list: {body}")
    return [item.get("status") for item in statuses if isinstance(item, dict) and isinstance(item.get("status"), str)]


@then("the service's check pod had the resource limits, the service account, and an owner")
def service_check_pod_was_hardened():
    """The interview pod recorded by the watch matches the chart, and it is not still running.

    assert_service_pod checks the recorded object. It does not look up a Running pod.
    """
    recorded = _stop_service_pod_watch()
    pod = recorded_check_pod(recorded, SERVICE_IMAGE)
    raw = kubectl("get", "pods", "-l", "app.kubernetes.io/name=foreverbull", "-o", "json")
    brokers = [
        item for item in json.loads(raw).get("items", []) if (item.get("status") or {}).get("phase") == "Running"
    ]
    if len(brokers) != 1:
        raise AssertionError(f"expected one running broker pod, found {len(brokers)}")
    meta = brokers[0].get("metadata") or {}
    assert_service_pod(pod, meta.get("name", ""), meta.get("uid", ""))
    no_service_pod_left_running()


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
