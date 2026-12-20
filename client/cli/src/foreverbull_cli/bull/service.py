import logging

from typing import Annotated

import typer

from foreverbull.broker.config import resolve_broker_url
from foreverbull.broker.credentials import TokenFileError
from foreverbull.broker.credentials import resolve_token
from foreverbull.broker.service import stop as request_stop
from foreverbull_cli.bull.login import BrokerUnreachable
from foreverbull_cli.bull.login import SignInError
from foreverbull_cli.bull.login import request_json
from foreverbull_cli.output import console


log = logging.getLogger(__name__)

service_app = typer.Typer(help="Registered algorithm images.")


def checking_line(image: str) -> str:
    """What a queued check prints. The page shows INTERVIEW until the check finishes."""
    return (
        f"Checking '{image}' again. The Services page shows INTERVIEW until the check finishes. "
        "Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved. "
        "Wait until the Services page shows READY or ERROR."
    )


def refused_sign_in(image: str) -> str:
    return (
        f"Couldn't check '{image}' again because foreverbull didn't accept this request. "
        f"Run `fbull login` to sign in, then run `fbull service refresh {image}` again."
    )


def refused_account(image: str) -> str:
    return (
        f"Your account can't check '{image}' again, so nothing was checked. "
        "Only the account that registered it can check it again."
    )


def not_registered(image: str) -> str:
    return (
        f"'{image}' isn't registered, so it wasn't checked. "
        "Register it on the Services page instead, or check the image name and tag."
    )


def invalid_image() -> str:
    return (
        "The image reference isn't valid, so nothing was checked. "
        "Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, "
        "then run `fbull service refresh` again."
    )


def internal_failure(image: str) -> str:
    return (
        f"Couldn't check '{image}' again because foreverbull hit an internal error. "
        "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
    )


def stopping_line(image: str) -> str:
    """What a queued stop prints. The service stays registered."""
    return f"Stopping '{image}'. The service stays registered, with the algorithm it already has."


def stop_refused_sign_in(image: str) -> str:
    return (
        f"Couldn't stop '{image}' because foreverbull didn't accept this request. "
        f"Run `fbull login` to sign in, then run `fbull service stop {image}` again."
    )


def stop_refused_account(image: str) -> str:
    return f"Your account can't stop '{image}', so it wasn't stopped. Only the account that registered it can stop it."


def stop_not_registered(image: str) -> str:
    return f"'{image}' isn't registered, so it wasn't stopped. Check the image name and tag on the Services page."


def stop_invalid_image() -> str:
    return (
        "The image reference isn't valid, so nothing was stopped. "
        "Use the form registry/name:tag, for example ghcr.io/lhjnilsson/zipline:local, "
        "then run `fbull service stop` again."
    )


def stop_internal_failure(image: str) -> str:
    return (
        f"Couldn't stop '{image}' because foreverbull hit an internal error. "
        "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
    )


def stop_error(image: str, status: int, body: dict) -> str:
    """The line for a refused stop. A broker sentence is printed as sent. A status word is not."""
    message = body.get("error") if isinstance(body, dict) else None
    text = message if isinstance(message, str) else ""
    if status == 401 or text == "unauthorized":
        return stop_refused_sign_in(image)
    if status == 403 or text == "forbidden":
        return stop_refused_account(image)
    if status == 404 or text == "not found":
        return stop_not_registered(image)
    if text not in {"", "bad request", "internal", "unauthorized", "forbidden", "not found"}:
        return text
    if status == 400:
        return stop_invalid_image()
    log.info("service stop %s returned HTTP %s", image, status)
    return stop_internal_failure(image)


def shown_error(image: str, status: int, body: dict) -> str:
    """The line for a refused check. A broker sentence is printed as sent. A status word is not."""
    message = body.get("error") if isinstance(body, dict) else None
    text = message if isinstance(message, str) else ""
    if status == 401 or text == "unauthorized":
        return refused_sign_in(image)
    if status == 403 or text == "forbidden":
        return refused_account(image)
    if status == 404 or text == "not found":
        return not_registered(image)
    if text not in {"", "bad request", "internal", "unauthorized", "forbidden", "not found"}:
        return text
    if status == 400:
        return invalid_image()
    log.info("service refresh %s returned HTTP %s", image, status)
    return internal_failure(image)


def _fail(message: str) -> typer.Exit:
    console.print(message, style="red", highlight=False, soft_wrap=True)
    return typer.Exit(1)


# \b keeps the guide line on its own row. The help panel would otherwise
# wrap it into the sentence above.
@service_app.command("refresh")
def refresh(
    image: Annotated[str, typer.Argument(help="Image to check again, including its tag.")],
):
    """Check a READY service again after its image is rebuilt with the same tag.

    Strategy versions already saved keep the algorithm they were checked with, and a remote image keeps the digest that check resolved.

    \b
    See docs/strategy-service-image.md in the foreverbull repository.
    """
    image = image.strip()
    if not image:
        raise _fail(invalid_image())
    try:
        broker_url = resolve_broker_url()
        token = resolve_token()
        status, body = request_json(
            broker_url,
            "/api/services/refresh",
            method="POST",
            body={"image": image},
            bearer=token or None,
        )
    except (SignInError, BrokerUnreachable, TokenFileError, ValueError) as exc:
        raise _fail(str(exc)) from None
    if status != 200:
        raise _fail(shown_error(image, status, body))
    console.print(checking_line(image), highlight=False, soft_wrap=True)


@service_app.command("stop")
def stop(
    image: Annotated[str, typer.Argument(help="Image to stop, including its tag.")],
):
    """Stop a running service.

    The service stays registered. A service that isn't running is left as it is.

    \b
    See docs/strategy-service-image.md in the foreverbull repository.
    """
    image = image.strip()
    if not image:
        raise _fail(stop_invalid_image())
    try:
        broker_url = resolve_broker_url()
        token = resolve_token()

        def post(path: str, payload: dict) -> tuple[int, dict]:
            return request_json(broker_url, path, method="POST", body=payload, bearer=token or None)

        status, body = request_stop(image, post)
    except (SignInError, BrokerUnreachable, TokenFileError, ValueError) as exc:
        raise _fail(str(exc)) from None
    if status != 200:
        raise _fail(stop_error(image, status, body))
    console.print(stopping_line(image), highlight=False, soft_wrap=True)
