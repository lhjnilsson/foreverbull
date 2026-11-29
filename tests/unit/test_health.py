"""Health-status varint and the TLS wait. No cluster."""

import ssl

import framework.grpc_tls as tls
import grpc
import pytest

from framework.grpc_tls import serving_status_name

from foreverbull.broker.credentials import InsecureTransportError


class _Channel:
    def __init__(self) -> None:
        self.closed = False

    def close(self) -> None:
        self.closed = True


class _Rpc(grpc.RpcError):
    def __init__(self, details: str) -> None:
        self._details = details

    def code(self):
        return grpc.StatusCode.UNAVAILABLE

    def details(self) -> str:
        return self._details

    def debug_error_string(self) -> str:
        return ""


def test_empty_and_explicit_zero_are_unknown():
    assert serving_status_name(b"") == "UNKNOWN"
    assert serving_status_name(b"\x08\x00") == "UNKNOWN"


def test_serving_status():
    assert serving_status_name(b"\x08\x01") == "SERVING"


def test_truncated_varint():
    with pytest.raises(AssertionError, match="truncated"):
        serving_status_name(b"\x08")
    with pytest.raises(AssertionError, match="truncated"):
        serving_status_name(b"\x08\x80")


def test_wrong_tag_is_not_a_status():
    with pytest.raises(AssertionError, match="not a status"):
        serving_status_name(b"\x10\x01")


def test_trailing_bytes():
    with pytest.raises(AssertionError, match="trailing bytes"):
        serving_status_name(b"\x08\x01\x00")


def test_over_long_varint():
    payload = bytes([0x08]) + bytes([0x80]) * tls._MAX_VARINT_BYTES
    with pytest.raises(AssertionError, match="over-long"):
        serving_status_name(payload)


def test_unknown_enum():
    with pytest.raises(AssertionError, match="not a known ServingStatus"):
        serving_status_name(b"\x08\x04")


def test_cert_error_is_not_a_connection_refusal():
    cert = _Rpc("Ssl handshake failed: certificate verify failed")
    refused = _Rpc("failed to connect to all addresses; last error: connect: connection refused")
    assert tls._is_cert_error(cert) is True
    assert tls._is_cert_error(refused) is False


def _patch_wait(monkeypatch, health):
    sleeps: list[float] = []
    channels: list[_Channel] = []

    monkeypatch.setattr(tls, "_logs", lambda: "traefik log\nbroker log")
    monkeypatch.setattr(tls.time, "sleep", lambda seconds: sleeps.append(seconds))
    monkeypatch.setattr(tls, "_health", health)

    def open_channel(address: str) -> _Channel:
        channel = _Channel()
        channels.append(channel)
        return channel

    monkeypatch.setattr(tls, "broker_channel", open_channel)
    return sleeps, channels


def test_cert_error_fails_immediately_with_logs(monkeypatch):
    def health(channel, timeout):
        raise _Rpc("Ssl handshake failed: certificate verify failed")

    sleeps, channels = _patch_wait(monkeypatch, health)
    with pytest.raises(AssertionError) as raised:
        tls._poll_serving("grpc.example.test:18443")
    message = str(raised.value)
    assert "certificate verify failed" in message
    assert "traefik log" in message
    assert "broker log" in message
    assert sleeps == []
    assert channels[0].closed is True


def test_refused_dial_waits_then_includes_the_last_error_and_logs(monkeypatch):
    clock = {"now": 0.0}
    calls = {"n": 0}

    def health(channel, timeout):
        calls["n"] += 1
        raise _Rpc("failed to connect to all addresses; last error: connect: connection refused")

    sleeps, _channels = _patch_wait(monkeypatch, health)

    def monotonic() -> float:
        return clock["now"]

    def sleep(seconds: float) -> None:
        sleeps.append(seconds)
        clock["now"] += seconds

    monkeypatch.setattr(tls.time, "monotonic", monotonic)
    monkeypatch.setattr(tls.time, "sleep", sleep)
    with pytest.raises(AssertionError) as raised:
        tls._poll_serving("grpc.example.test:18443")
    message = str(raised.value)
    assert "connection refused" in message
    assert "traefik log" in message
    assert calls["n"] > 1
    assert sum(sleeps) >= 60


def test_ssl_error_fails_immediately_with_logs(monkeypatch):
    def health(channel, timeout):
        raise ssl.SSLError("certificate verify failed")

    sleeps, channels = _patch_wait(monkeypatch, health)
    with pytest.raises(AssertionError) as raised:
        tls._poll_serving("grpc.example.test:18443")
    message = str(raised.value)
    assert "certificate verify failed" in message
    assert "traefik log" in message
    assert sleeps == []
    assert channels[0].closed is True


def test_bad_ca_fails_immediately_with_logs(monkeypatch):
    sleeps, _channels = _patch_wait(monkeypatch, lambda channel, timeout: b"")

    def open_channel(address: str):
        raise InsecureTransportError("FOREVERBULL_BROKER_CA at /tmp/ca.pem is not a PEM certificate.")

    monkeypatch.setattr(tls, "broker_channel", open_channel)
    with pytest.raises(AssertionError) as raised:
        tls._poll_serving("grpc.example.test:18443")
    message = str(raised.value)
    assert "not a PEM certificate" in message
    assert "traefik log" in message
    assert sleeps == []
