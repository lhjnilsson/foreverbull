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


def test_zipline_bundle_appends_the_execution_id(monkeypatch):
    seen = {}

    def run(args, **kwargs):
        del kwargs
        seen["args"] = args
        return _failed(0, "{}\n", "")

    monkeypatch.setattr(cluster.subprocess, "run", run)
    assert cluster.zipline_bundle("run", "demo", "abc") == "{}\n"
    assert seen["args"][-3:] == ["run", "demo", "abc"]


def test_session_ids_reads_one_id_per_line(monkeypatch):
    seen = {}

    def run(args, **kwargs):
        del kwargs
        seen["args"] = args
        return _failed(0, "sess-b\nsess-a\n", "")

    monkeypatch.setattr(cluster.subprocess, "run", run)
    assert cluster.session_ids("demo") == ("sess-b", "sess-a")
    script = seen["args"][-1]
    assert "SELECT id FROM session" in script
    assert "demo" in script
    assert "ORDER BY id" in script


def test_session_ids_refuses_a_name_that_is_not_a_token():
    with pytest.raises(cluster.StoredReadError, match="refusing"):
        cluster.session_ids("demo;drop")


def test_session_ids_turns_a_kubectl_failure_into_a_read_error(monkeypatch):
    monkeypatch.setattr(cluster.subprocess, "run", lambda *args, **kwargs: _failed(1, "", "refused\n"))
    with pytest.raises(cluster.StoredReadError, match="refused"):
        cluster.session_ids("demo")
