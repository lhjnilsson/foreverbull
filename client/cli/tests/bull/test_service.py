import re

from unittest.mock import patch

import pytest

from foreverbull_cli.bull.cli import cli
from foreverbull_cli.bull.service import checking_line
from foreverbull_cli.bull.service import stopping_line
from typer.testing import CliRunner


pytestmark = pytest.mark.usefixtures("fb_env")

IMAGE = "ghcr.io/acme/algo:local"
READY = (
    f"'{IMAGE}' is already registered and READY, so it wasn't registered again. "
    f"To use it, run `fbull strategy version add <strategy> --image {IMAGE}`. "
    f"To check a rebuilt image with this same tag, run `fbull service refresh {IMAGE}`."
)
IN_ERROR = (
    f"'{IMAGE}' is in ERROR, so it wasn't checked again. "
    "Read the reason on the Services page, fix the image, then register it again."
)


def test_refresh_help_names_the_saved_versions():
    result = CliRunner().invoke(cli, ["service", "refresh", "--help"])
    assert result.exit_code == 0, result.output
    # Rich wraps the sentence at the terminal width and paints each row.
    # Color bytes sit on the break, so the check reads the plain words.
    plain = re.sub(r"\x1b\[[0-9;]*[A-Za-z]", "", result.output)
    text = " ".join(plain.replace("│", " ").split())
    assert "Check a READY service again after its image is rebuilt with the same tag." in text
    assert (
        "Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved."
        in text
    )
    assert "See docs/strategy-service-image.md in the foreverbull repository." in text


def test_refresh_queues_the_check_and_prints_the_line():
    with (
        patch("foreverbull_cli.bull.service.resolve_broker_url", return_value="http://127.0.0.1:8080"),
        patch("foreverbull_cli.bull.service.resolve_token", return_value=""),
        patch("foreverbull_cli.bull.service.request_json", return_value=(200, {"Image": IMAGE})) as request,
    ):
        result = CliRunner().invoke(cli, ["service", "refresh", IMAGE])
    assert result.exit_code == 0, result.output
    assert checking_line(IMAGE) == (
        f"Checking '{IMAGE}' again. The Services page shows INTERVIEW until the check finishes. "
        "Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved. "
        "Wait until the Services page shows READY or ERROR."
    )
    assert checking_line(IMAGE) in result.output.replace("\n", " ")
    assert request.call_args.kwargs["method"] == "POST"
    assert request.call_args.args[1] == "/api/services/refresh"
    assert request.call_args.kwargs["body"] == {"image": IMAGE}


NOT_REGISTERED = (
    f"'{IMAGE}' isn't registered, so it wasn't checked. "
    "Register it on the Services page instead, or check the image name and tag."
)
REFUSED_SIGN_IN = (
    f"Couldn't check '{IMAGE}' again because foreverbull didn't accept this request. "
    f"Run `fbull login` to sign in, then run `fbull service refresh {IMAGE}` again."
)
REFUSED_ACCOUNT = (
    f"Your account can't check '{IMAGE}' again, so nothing was checked. "
    "Only the account that registered it can check it again."
)
INVALID_IMAGE = (
    "The image reference isn't valid, so nothing was checked. "
    "Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, "
    "then run `fbull service refresh` again."
)
INTERNAL_FAILURE = (
    f"Couldn't check '{IMAGE}' again because foreverbull hit an internal error. "
    "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
)


@pytest.mark.parametrize(
    ("status", "body", "line"),
    [
        (401, {"error": "unauthorized"}, REFUSED_SIGN_IN),
        (403, {"error": "forbidden"}, REFUSED_ACCOUNT),
        (404, {"error": "not found"}, NOT_REGISTERED),
        (409, {"error": IN_ERROR}, IN_ERROR),
        (409, {"error": READY}, READY),
        (400, {"error": "bad request"}, INVALID_IMAGE),
        (500, {"error": "internal"}, INTERNAL_FAILURE),
    ],
)
def test_refresh_shows_the_sentence(status, body, line):
    with (
        patch("foreverbull_cli.bull.service.resolve_broker_url", return_value="http://127.0.0.1:8080"),
        patch("foreverbull_cli.bull.service.resolve_token", return_value=""),
        patch("foreverbull_cli.bull.service.request_json", return_value=(status, body)),
    ):
        result = CliRunner().invoke(cli, ["service", "refresh", IMAGE])
    assert result.exit_code == 1
    assert line in result.output.replace("\n", " ")
    assert "unauthorized" not in result.output
    assert "nats" not in result.output


def test_refresh_refuses_a_blank_image():
    result = CliRunner().invoke(cli, ["service", "refresh", "   "])
    assert result.exit_code == 1
    assert INVALID_IMAGE in result.output.replace("\n", " ")


NOT_RUNNING = (
    f"'{IMAGE}' isn't running, so it wasn't stopped. "
    "A READY or ERROR service only runs during a check or strategy run. If a check is in progress, the Services page shows INTERVIEW."
)
STOP_NOT_REGISTERED = (
    f"'{IMAGE}' isn't registered, so it wasn't stopped. Check the image name and tag on the Services page."
)
STOP_REFUSED_SIGN_IN = (
    f"Couldn't stop '{IMAGE}' because foreverbull didn't accept this request. "
    f"Run `fbull login` to sign in, then run `fbull service stop {IMAGE}` again."
)
STOP_REFUSED_ACCOUNT = (
    f"Your account can't stop '{IMAGE}', so it wasn't stopped. Only the account that registered it can stop it."
)
STOP_INVALID_IMAGE = (
    "The image reference isn't valid, so nothing was stopped. "
    "Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, "
    "then run `fbull service stop` again."
)
STOP_INTERNAL = (
    f"Couldn't stop '{IMAGE}' because foreverbull hit an internal error. "
    "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
)


def test_stop_help_names_the_registered_service():
    result = CliRunner().invoke(cli, ["service", "stop", "--help"])
    assert result.exit_code == 0, result.output
    text = result.output.replace("\n", " ")
    assert "Stop a running service." in text
    assert "The service stays registered. A service that isn't running is left as it is." in text
    assert "See docs/strategy-service-image.md in the foreverbull repository." in text


def test_stop_queues_the_stop_and_prints_the_line():
    with (
        patch("foreverbull_cli.bull.service.resolve_broker_url", return_value="http://127.0.0.1:8080"),
        patch("foreverbull_cli.bull.service.resolve_token", return_value=""),
        patch("foreverbull_cli.bull.service.request_json", return_value=(200, {"Image": IMAGE})) as request,
    ):
        result = CliRunner().invoke(cli, ["service", "stop", f"  {IMAGE}  "])
    assert result.exit_code == 0, result.output
    assert stopping_line(IMAGE) == (
        f"Stopping '{IMAGE}'. The service stays registered, with the algorithm it already has."
    )
    assert stopping_line(IMAGE) in result.output.replace("\n", " ")
    assert request.call_args.kwargs["method"] == "POST"
    assert request.call_args.args[1] == "/api/services/stop"
    assert request.call_args.kwargs["body"] == {"image": IMAGE}


@pytest.mark.parametrize(
    ("status", "body", "line"),
    [
        (401, {"error": "unauthorized"}, STOP_REFUSED_SIGN_IN),
        (403, {"error": "forbidden"}, STOP_REFUSED_ACCOUNT),
        (404, {"error": "not found"}, STOP_NOT_REGISTERED),
        (409, {"error": NOT_RUNNING}, NOT_RUNNING),
        (400, {"error": "bad request"}, STOP_INVALID_IMAGE),
        (500, {"error": "internal"}, STOP_INTERNAL),
    ],
)
def test_stop_shows_the_sentence(status, body, line):
    with (
        patch("foreverbull_cli.bull.service.resolve_broker_url", return_value="http://127.0.0.1:8080"),
        patch("foreverbull_cli.bull.service.resolve_token", return_value=""),
        patch("foreverbull_cli.bull.service.request_json", return_value=(status, body)),
    ):
        result = CliRunner().invoke(cli, ["service", "stop", IMAGE])
    assert result.exit_code == 1
    assert line in result.output.replace("\n", " ")
    assert "unauthorized" not in result.output
    assert "nats" not in result.output


def test_stop_refuses_a_blank_image():
    result = CliRunner().invoke(cli, ["service", "stop", "   "])
    assert result.exit_code == 1
    assert STOP_INVALID_IMAGE in result.output.replace("\n", " ")
