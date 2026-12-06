"""Service-pod checks. No cluster."""

import json

import pytest

from framework.service_pod import SERVICE_POD_LIMITS
from framework.service_pod import assert_service_pod
from framework.service_pod import failed_start_remaining
from framework.service_pod import oom_killed
from framework.service_pod import recorded_check_pod
from framework.service_pod import running_service_pod_names
from framework.service_pod import take_watch_events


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


def _watch_event(kind: str, name: str, image: str) -> dict:
    return {
        "type": kind,
        "object": {
            "metadata": {"name": name},
            "spec": {"containers": [{"name": "service", "image": image}]},
        },
    }


def test_watch_events_keep_the_first_added_spec_and_ignore_deleted():
    image = "ghcr.io/lhjnilsson/service:local"
    first = _watch_event("ADDED", "check-1", image)
    modified = _watch_event("MODIFIED", "check-1", image)
    deleted = _watch_event("DELETED", "check-1", image)
    other = _watch_event("ADDED", "other", "bdd/not-an-image:missing")
    text = json.dumps(first) + "\n" + json.dumps(modified) + "\n" + json.dumps(deleted) + json.dumps(other)
    pods, tail = take_watch_events(text)
    assert tail == ""
    assert [pod["metadata"]["name"] for pod in pods] == ["check-1", "check-1", "other"]
    assert recorded_check_pod(pods, image) is pods[0]
    assert recorded_check_pod(pods, image)["spec"]["containers"][0]["image"] == image


def test_watch_events_keep_an_incomplete_tail():
    pods, tail = take_watch_events('{"type":"ADDED","object":{"metadata":{"name":"a"}}} {"type":')
    assert len(pods) == 1
    assert tail.lstrip().startswith('{"type":')


def test_a_watch_that_saw_no_service_pod_fails_before_the_limit_check():
    with pytest.raises(AssertionError, match="the watch never saw a service pod"):
        recorded_check_pod([], "ghcr.io/lhjnilsson/service:local")


def test_running_names_are_only_the_running_phase():
    items = [
        {"metadata": {"name": "still-up"}, "status": {"phase": "Running"}},
        {"metadata": {"name": "gone"}, "status": {"phase": "Succeeded"}},
    ]
    assert running_service_pod_names(items) == ["still-up"]
    assert running_service_pod_names(items[1:]) == []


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
