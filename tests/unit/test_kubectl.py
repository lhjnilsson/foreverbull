"""kubectl failures name the exit code and both streams. No cluster."""

import subprocess

import pytest

from framework import cluster


def _failed(returncode: int, stdout: str, stderr: str) -> subprocess.CompletedProcess[str]:
    return subprocess.CompletedProcess(args=["kubectl"], returncode=returncode, stdout=stdout, stderr=stderr)


def test_kubectl_failure_names_the_exit_code_and_stderr(monkeypatch):
    monkeypatch.setattr(
        cluster.subprocess,
        "run",
        lambda *args, **kwargs: _failed(3, "", "The connection to the server was refused\n"),
    )

    with pytest.raises(AssertionError) as raised:
        cluster.kubectl("get", "pods")

    assert str(raised.value) == ("kubectl exited 3\nstderr:\nThe connection to the server was refused\nstdout:\n")


def test_kubectl_failure_keeps_stdout_beside_stderr(monkeypatch):
    monkeypatch.setattr(cluster.subprocess, "run", lambda *args, **kwargs: _failed(1, "partial\n", "denied\n"))

    with pytest.raises(AssertionError) as raised:
        cluster.zipline_bundle("state", "demo")

    assert str(raised.value) == "kubectl exited 1\nstderr:\ndenied\nstdout:\npartial"


def test_kubectl_returns_stdout_when_the_command_exits_zero(monkeypatch):
    monkeypatch.setattr(cluster.subprocess, "run", lambda *args, **kwargs: _failed(0, "pod-a\n", "warning\n"))

    assert cluster.kubectl("get", "pods") == "pod-a\n"
