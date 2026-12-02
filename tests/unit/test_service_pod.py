"""Service-pod checks. No cluster."""

import pytest

from framework.service_pod import SERVICE_POD_LIMITS
from framework.service_pod import assert_service_pod
from framework.service_pod import failed_start_remaining
from framework.service_pod import oom_killed


def _pod(**overrides: object) -> dict:
    pod = {
        "metadata": {
            "name": "worker-1",
            "ownerReferences": [
                {
                    "apiVersion": "v1",
                    "kind": "Pod",
                    "name": "foreverbull-abc",
                    "uid": "uid-1",
                }
            ],
        },
        "spec": {
            "serviceAccountName": "foreverbull-service",
            "automountServiceAccountToken": False,
            "containers": [
                {
                    "name": "service",
                    "image": "ghcr.io/lhjnilsson/zipline:local",
                    "resources": {"limits": dict(SERVICE_POD_LIMITS)},
                }
            ],
        },
        "status": {"phase": "Running"},
    }
    pod.update(overrides)
    return pod


def test_running_pod_matches_the_chart():
    assert_service_pod(_pod(), "foreverbull-abc", "uid-1")


def test_oom_killed_names_the_memory_limit():
    pod = _pod()
    pod["status"] = {"containerStatuses": [{"name": "service", "state": {"terminated": {"reason": "OOMKilled"}}}]}
    assert oom_killed(pod) == "service"
    with pytest.raises(AssertionError, match="1Gi"):
        assert_service_pod(pod, "foreverbull-abc", "uid-1")


def test_owner_and_account_are_required():
    pod = _pod()
    pod["spec"]["serviceAccountName"] = "default"
    with pytest.raises(AssertionError, match="serviceAccountName"):
        assert_service_pod(pod, "foreverbull-abc", "uid-1")


def test_failed_start_ignores_pods_that_were_already_running():
    before = {"worker-ready"}
    items = [
        {"metadata": {"name": "worker-ready"}, "spec": {"containers": [{"image": "ghcr.io/lhjnilsson/zipline:local"}]}},
        {
            "metadata": {"name": "worker-bad"},
            "spec": {"containers": [{"image": "bdd/not-an-image:missing"}]},
        },
    ]
    assert failed_start_remaining(before, items, "bdd/not-an-image:missing") == ["worker-bad"]
    assert failed_start_remaining(before, items[:1], "bdd/not-an-image:missing") == []
