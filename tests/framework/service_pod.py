"""Checks on the pods a registered service starts. No cluster calls."""

from __future__ import annotations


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
    """The running pod has the chart limits, the service account, and the broker as owner.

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
