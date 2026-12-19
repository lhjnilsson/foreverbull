import logging

from typing import Annotated

import typer

from foreverbull.broker.config import resolve_broker_url
from foreverbull.broker.credentials import TokenFileError
from foreverbull.broker.credentials import resolve_token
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
        "Strategy versions already saved keep the algorithm they were checked with. "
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

    Strategy versions already saved keep the algorithm they were checked with.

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
