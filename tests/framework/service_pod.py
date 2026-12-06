"""Checks on the pods a registered service starts. No cluster calls."""

from __future__ import annotations

import json


SERVICE_ACCOUNT = "foreverbull-service"
SERVICE_POD_LIMITS = {
    "cpu": "1",
    "memory": "1Gi",
    "ephemeral-storage": "1Gi",
}


def oom_killed(pod: dict) -> str:
    """The container name when the kubelet recorded OOMKilled, else empty."""
    statuses = pod.get("status", {}).get("containerStatuses") or []
    if not isinstance(statuses, list):
        return ""
    for status in statuses:
        if not isinstance(status, dict):
            continue
        for slot in ("state", "lastState"):
            terminated = (status.get(slot) or {}).get("terminated") or {}
            if isinstance(terminated, dict) and terminated.get("reason") == "OOMKilled":
                name = status.get("name")
                return name if isinstance(name, str) and name else "service"
    return ""


def assert_service_pod(pod: dict, broker_name: str, broker_uid: str) -> None:
    """The pod object has the chart limits, the service account, and the broker as owner.

    The caller passes the object. This does not look up a Running pod.
    An OOMKilled container fails here so the memory limit can be raised.
    """
    killed = oom_killed(pod)
    if killed:
        raise AssertionError(f"container {killed} was OOMKilled; the memory limit is {SERVICE_POD_LIMITS['memory']}")
    spec = pod.get("spec")
    if not isinstance(spec, dict):
        raise AssertionError("service pod has no spec")
    if spec.get("serviceAccountName") != SERVICE_ACCOUNT:
        raise AssertionError(f"serviceAccountName is {spec.get('serviceAccountName')!r}, want {SERVICE_ACCOUNT}")
    if spec.get("automountServiceAccountToken") is not False:
        raise AssertionError("service pod must set automountServiceAccountToken false")
    containers = spec.get("containers")
    if not isinstance(containers, list):
        raise AssertionError("service pod has no containers")
    service = next((item for item in containers if isinstance(item, dict) and item.get("name") == "service"), None)
    if service is None:
        raise AssertionError("service pod has no service container")
    limits = (service.get("resources") or {}).get("limits")
    if limits != SERVICE_POD_LIMITS:
        raise AssertionError(f"limits are {limits!r}, want {SERVICE_POD_LIMITS!r}")
    refs = (pod.get("metadata") or {}).get("ownerReferences")
    if not isinstance(refs, list) or len(refs) != 1:
        raise AssertionError(f"ownerReferences are {refs!r}")
    ref = refs[0]
    if not isinstance(ref, dict):
        raise AssertionError(f"ownerReference is {ref!r}")
    if ref.get("apiVersion") != "v1" or ref.get("kind") != "Pod":
        raise AssertionError(f"ownerReference is {ref.get('apiVersion')!r} {ref.get('kind')!r}")
    if ref.get("name") != broker_name or ref.get("uid") != broker_uid:
        raise AssertionError(f"owner is {ref.get('name')!r} {ref.get('uid')!r}, want {broker_name!r} {broker_uid!r}")
    if ref.get("blockOwnerDeletion") is True:
        raise AssertionError("ownerReference must not set blockOwnerDeletion")


def take_watch_events(text: str) -> tuple[list[dict], str]:
    """Pod objects from a kubectl ``-w --output-watch-events -o json`` buffer.

    ADDED and MODIFIED events are kept, in order, including the first full
    spec. DELETED is not a spec to check. The second value is the incomplete
    tail, which the next read appends to.
    """
    decoder = json.JSONDecoder()
    pods: list[dict] = []
    index = 0
    length = len(text)
    while index < length:
        while index < length and text[index].isspace():
            index += 1
        if index >= length:
            break
        try:
            event, end = decoder.raw_decode(text, index)
        except json.JSONDecodeError:
            return pods, text[index:]
        index = end
        pod = _pod_from_watch_event(event)
        if pod is not None:
            pods.append(pod)
    return pods, text[index:]


def recorded_check_pod(pods: list[dict], image: str) -> dict:
    """The first watched service pod whose container image is image.

    A watch that never saw one fails here, before any limit check.
    """
    for pod in pods:
        if _service_image(pod) == image:
            return pod
    raise AssertionError(f"the watch never saw a service pod for {image}")


def _pod_from_watch_event(event: object) -> dict | None:
    if not isinstance(event, dict):
        return None
    if event.get("type") not in ("ADDED", "MODIFIED"):
        return None
    obj = event.get("object")
    if not isinstance(obj, dict):
        return None
    return obj


def _service_image(pod: dict) -> str | None:
    containers = (pod.get("spec") or {}).get("containers") or []
    if not isinstance(containers, list):
        return None
    for container in containers:
        if not isinstance(container, dict) or container.get("name") != "service":
            continue
        image = container.get("image")
        return image if isinstance(image, str) else None
    return None


def running_service_pod_names(items: list[dict]) -> list[str]:
    """Names of service pods whose phase is still Running."""
    names: list[str] = []
    for item in items:
        if (item.get("status") or {}).get("phase") != "Running":
            continue
        name = (item.get("metadata") or {}).get("name")
        if isinstance(name, str):
            names.append(name)
    return names


def failed_start_remaining(before: set[str], items: list[dict], image: str) -> list[str]:
    """Names still present that this failed start added, plus any pod still using image."""
    problems: list[str] = []
    for item in items:
        meta = item.get("metadata") or {}
        name = meta.get("name")
        if not isinstance(name, str):
            continue
        if name not in before:
            problems.append(name)
        containers = (item.get("spec") or {}).get("containers") or []
        for container in containers:
            if isinstance(container, dict) and container.get("image") == image and name not in problems:
                problems.append(name)
    return problems
