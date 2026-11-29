"""Dial broker gRPC through Traefik TLS on the Kind cluster the demo started."""

import json
import os
import pathlib
import re
import socket
import ssl
import subprocess
import tempfile
import time

import grpc

from foreverbull.broker.credentials import CA_ENV
from foreverbull.broker.credentials import InsecureTransportError
from foreverbull.broker.credentials import broker_channel
from foreverbull.broker.credentials import set_cli_token


KIND_CONTEXT = "kind-foreverbull"
NAMESPACE = "foreverbull"
LOCAL_PORT = 18443
TOKEN = "fb_e2e_tls"
HEALTH = "/grpc.health.v1.Health/Check"
# HealthCheckResponse.status is field 1, a varint ServingStatus.
_STATUS_NAMES = {0: "UNKNOWN", 1: "SERVING", 2: "NOT_SERVING", 3: "SERVICE_UNKNOWN"}
# A protobuf varint is at most 10 bytes. A longer one is not a ServingStatus.
_MAX_VARINT_BYTES = 10
_CERT_MARKERS = ("certificate", "ssl", "handshake")
REPO_ROOT = pathlib.Path(__file__).resolve().parents[2]


def serving_status_name(payload: bytes) -> str:
    """The ServingStatus name encoded in one health response.

    Proto3 omits a field at its default, so an empty payload is UNKNOWN.
    An explicit zero (0x08 0x00) is UNKNOWN as well. The status varint is
    capped at 10 bytes.
    """
    if payload == b"":
        return "UNKNOWN"
    if payload[0] != 0x08:
        raise AssertionError(f"health response is not a status: {payload!r}")
    value = 0
    shift = 0
    index = 1
    for _ in range(_MAX_VARINT_BYTES):
        if index >= len(payload):
            raise AssertionError(f"health status varint is truncated: {payload!r}")
        byte = payload[index]
        index += 1
        value |= (byte & 0x7F) << shift
        if byte < 0x80:
            break
        shift += 7
    else:
        raise AssertionError(f"health status varint is over-long: {payload!r}")
    if index != len(payload):
        raise AssertionError(f"health response has trailing bytes: {payload!r}")
    name = _STATUS_NAMES.get(value)
    if name is None:
        raise AssertionError(f"health status {value} is not a known ServingStatus")
    return name


def _is_cert_error(exc: BaseException) -> bool:
    """True for a TLS handshake or certificate failure.

    A connection refused while Traefik is still starting is not one of
    these, so the SERVING wait can continue. A cert error must not.
    """
    parts = []
    details = getattr(exc, "details", None)
    if callable(details):
        parts.append(details() or "")
    debug = getattr(exc, "debug_error_string", None)
    if callable(debug):
        parts.append(debug() or "")
    text = "\n".join(parts).lower()
    return any(marker in text for marker in _CERT_MARKERS)


def _poll_serving(address: str) -> str:
    """The health status name, or a failure that includes the last error and logs.

    Other dial errors wait out the 60s SERVING deadline. A cert or SSL
    error raises on the attempt that saw it.
    """
    deadline = time.monotonic() + 60
    last = "no response"
    status_name = None
    while time.monotonic() < deadline:
        try:
            channel = broker_channel(address)
        except InsecureTransportError as exc:
            raise AssertionError(f"TLS health check failed ({exc})\n{_logs()}") from exc
        try:
            response = _health(channel, 10)
        except grpc.RpcError as exc:
            last = f"{exc.code()}: {exc.details()}"
            if _is_cert_error(exc):
                raise AssertionError(f"TLS health check failed ({last})\n{_logs()}") from exc
            time.sleep(2)
            continue
        except ssl.SSLError as exc:
            raise AssertionError(f"TLS health check failed ({exc})\n{_logs()}") from exc
        finally:
            channel.close()
        status_name = serving_status_name(response)
        if status_name == "SERVING":
            return status_name
        last = status_name
        time.sleep(2)
    if status_name is None:
        raise AssertionError(f"TLS health check got no status ({last})\n{_logs()}")
    return status_name


def exercise_broker_grpc_tls() -> str:
    """Install the route, trust its CA, and return the TLS health status name.

    Poll every 2s until the decoded status is SERVING or the 60s deadline
    passes. Return SERVING as soon as it is seen. If the deadline passes
    after a status was decoded, return that name. A cert or SSL error fails
    immediately. A dial that never decodes a health response fails. Both
    failures include the last error and the Traefik and broker logs.
    Plaintext to that host must fail.
    """
    ca_dir = pathlib.Path(tempfile.mkdtemp(prefix="foreverbull-grpc-tls-"))
    ca_path = ca_dir / "ca.pem"
    script = REPO_ROOT / "deploy" / "kind" / "grpc-tls.sh"
    completed = subprocess.run(
        ["bash", str(script), str(ca_path)],
        capture_output=True,
        text=True,
        timeout=900,
        check=False,
    )
    if completed.returncode != 0:
        raise AssertionError(completed.stdout + "\n" + completed.stderr)
    if not ca_path.is_file() or ca_path.stat().st_size == 0:
        raise AssertionError("grpc tls setup did not write a CA")

    route = _json("get", "ingressroute", "foreverbull-grpc", "-n", NAMESPACE, "-o", "json")
    match = route["spec"]["routes"][0]["match"]
    found = re.fullmatch(r"Host\(`([^`]+)`\)", match)
    if found is None:
        raise AssertionError(f"unexpected route match {match}")
    host = found.group(1)
    service = route["spec"]["routes"][0]["services"][0]
    if service.get("scheme") != "h2c":
        raise AssertionError(f"route scheme is {service.get('scheme')}, want h2c")

    _ensure_hosts(host)
    service_port = _websecure_port()
    forward = subprocess.Popen(
        [
            "kubectl",
            "--context",
            KIND_CONTEXT,
            "-n",
            "traefik",
            "port-forward",
            "svc/traefik",
            f"{LOCAL_PORT}:{service_port}",
        ],
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
    )
    previous_token = os.environ.get("FOREVERBULL_TOKEN")
    previous_ca = os.environ.get(CA_ENV)
    set_cli_token(None)
    os.environ["FOREVERBULL_TOKEN"] = TOKEN
    os.environ[CA_ENV] = str(ca_path)
    try:
        _wait_local(LOCAL_PORT, forward)
        address = f"{host}:{LOCAL_PORT}"
        status_name = _poll_serving(address)
        insecure = grpc.insecure_channel(address)
        try:
            try:
                _health(insecure, 5)
            except grpc.RpcError as exc:
                # Traefik answers plaintext HTTP/2 with 404. grpc reports that as UNIMPLEMENTED.
                refused = (
                    exc.code() == grpc.StatusCode.UNIMPLEMENTED
                    and exc.details() == "Received http2 header with status: 404"
                )
                if not refused:
                    raise AssertionError(f"plaintext gRPC failed with {exc.code()}: {exc.details()}") from exc
            else:
                raise AssertionError("plaintext gRPC reached the broker through Traefik")
        finally:
            insecure.close()
        return status_name
    finally:
        set_cli_token(None)
        if previous_token is None:
            os.environ.pop("FOREVERBULL_TOKEN", None)
        else:
            os.environ["FOREVERBULL_TOKEN"] = previous_token
        if previous_ca is None:
            os.environ.pop(CA_ENV, None)
        else:
            os.environ[CA_ENV] = previous_ca
        if forward.poll() is None:
            forward.terminate()
            try:
                forward.wait(timeout=5)
            except subprocess.TimeoutExpired:
                forward.kill()


def _health(channel: grpc.Channel, timeout: float) -> bytes:
    call = channel.unary_unary(
        HEALTH,
        request_serializer=lambda payload: payload,
        response_deserializer=lambda payload: payload,
    )
    return call(b"", timeout=timeout)


def _ensure_hosts(host: str) -> None:
    text = pathlib.Path("/etc/hosts").read_text(encoding="utf-8")
    if re.search(rf"(^|\s){re.escape(host)}(\s|$)", text):
        return
    completed = subprocess.run(
        ["sudo", "-n", "tee", "-a", "/etc/hosts"],
        input=f"127.0.0.1 {host}\n",
        text=True,
        capture_output=True,
        check=False,
    )
    if completed.returncode != 0:
        raise AssertionError(f"cannot add {host} to /etc/hosts: {completed.stderr}")


def _websecure_port() -> int:
    service = _json("get", "svc", "traefik", "-n", "traefik", "-o", "json")
    for port in service["spec"]["ports"]:
        if port.get("name") == "websecure":
            return int(port["port"])
    raise AssertionError("traefik service has no websecure port")


def _wait_local(port: int, proc: subprocess.Popen[str]) -> None:
    deadline = time.monotonic() + 30
    while time.monotonic() < deadline:
        if proc.poll() is not None:
            raise AssertionError(f"port-forward exited {proc.returncode}")
        try:
            with socket.create_connection(("127.0.0.1", port), timeout=1):
                return
        except OSError:
            time.sleep(0.5)
    raise AssertionError(f"port-forward did not open 127.0.0.1:{port}")


def _json(*args: str) -> dict:
    return json.loads(_kubectl(*args))


def _kubectl(*args: str) -> str:
    completed = subprocess.run(
        ["kubectl", "--context", KIND_CONTEXT, *args],
        capture_output=True,
        text=True,
        timeout=60,
        check=False,
    )
    if completed.returncode != 0:
        raise AssertionError(completed.stdout + completed.stderr)
    return completed.stdout


def _logs() -> str:
    parts = []
    for args in (
        ["-n", "traefik", "logs", "deploy/traefik", "--tail=40"],
        ["-n", NAMESPACE, "logs", "deploy/foreverbull", "--tail=40"],
    ):
        completed = subprocess.run(
            ["kubectl", "--context", KIND_CONTEXT, *args],
            capture_output=True,
            text=True,
            timeout=30,
            check=False,
        )
        parts.append(completed.stdout + completed.stderr)
    return "\n".join(parts)
