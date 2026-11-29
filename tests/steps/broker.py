"""Broker HTTP steps that do not run a backtest."""

import socket

from pathlib import Path

from foreverbull_cli import output
from foreverbull_cli.bull.cli import cli as bull_cli
from framework.asserting import assert_equal
from framework.asserting import assert_message
from framework.asserting import cli_text
from framework.asserting import raise_shown
from framework.cli_run import dial_timeout
from framework.cli_run import run_fbull
from framework.http_api import broker_json
from framework.messages import broker_unreachable_sentence
from inline_snapshot import snapshot
from pytest_bdd import then
from pytest_bdd import when


# BrokerUnreachable in foreverbull_cli/bull/login.py. The sentence is built
# there, lines 61-63, and printed by fbull login when the HTTP call fails.
def _unreachable_sentence(url: str) -> str:
    return (
        f"Couldn't reach foreverbull at {url}. Check the address. For a local install, run "
        "`fbenv status` to check that the environment is running, then run `fbull login` again."
    )


def _stored_sign_in(home: Path) -> tuple[tuple[str, str], ...]:
    """Token files under home. An absent directory is nothing stored."""
    root = home / ".foreverbull"
    if not root.exists():
        return ()
    stored = []
    for path in sorted(root.rglob("*")):
        if path.is_file():
            stored.append((path.relative_to(home).as_posix(), path.read_text(encoding="utf-8")))
    return tuple(stored)


@when("I ask the broker for its health", target_fixture="health_body")
def request_health(kind_cluster):
    """GET /api/health once the session cluster is up. The fixture returns no handle."""
    assert kind_cluster is None
    return broker_json("GET", "/api/health")


@then("the broker says it is healthy")
def health_matches_snapshot(health_body, scenario_name):
    """Compare the health document. The scenario title is the snapshot key."""
    recorded = snapshot({"The broker reports that it is healthy": {"ok": True}})[scenario_name]
    assert_equal(health_body, recorded)


@when("I sign in and the broker doesn't answer", target_fixture="sign_in_attempt")
def sign_in_unreachable(runner, nothing_saved, tmp_path):
    """fbull login against a port that refuses the connection.

    FOREVERBULL_BROKER_URL points at that port. The session cluster stays up.
    The console is widened so the sentence is not wrapped, then restored.
    """
    home = tmp_path
    nothing_saved.capture(_stored_sign_in(home))
    with socket.socket() as closed:
        closed.bind(("127.0.0.1", 0))
        url = f"http://127.0.0.1:{closed.getsockname()[1]}"
        previous = (output.console._width, output.console._height)
        output.console.size = (10_000, 50)
        try:
            result = runner(
                bull_cli,
                ["login"],
                env={"HOME": str(home), "FOREVERBULL_BROKER_URL": url},
            )
        finally:
            output.console._width, output.console._height = previous
    return {"exit_code": result.exit_code, "output": result.output, "url": url, "home": home}


@then("the sign-in fails because the broker is unreachable")
def sign_in_says_unreachable(sign_in_attempt):
    """Exit 1, and the whole BrokerUnreachable sentence from login.py lines 61-63."""
    assert_equal(sign_in_attempt["exit_code"], 1)
    assert_message(cli_text(sign_in_attempt["output"]), _unreachable_sentence(sign_in_attempt["url"]))


@then("nothing was saved")
def nothing_was_saved(nothing_saved, sign_in_attempt):
    """The refused sign-in left no token file."""
    nothing_saved.assert_unchanged(_stored_sign_in(sign_in_attempt["home"]))


# ListBacktests is the read a user runs to see backtests. It dials the
# broker and does not create one, and it is not login.
_LIST_COMMAND = "fbull backtest list"


@when("I list backtests and the broker doesn't answer", target_fixture="list_attempt")
def list_backtests_unreachable(tmp_path, nothing_saved):
    """fbull backtest list against a port that refuses the connection.

    FOREVERBULL_BROKER_ADDRESS points at that port. The session cluster
    stays up and is not the address this command dials.
    """
    home = tmp_path
    nothing_saved.capture(_stored_sign_in(home))
    with socket.socket() as closed:
        closed.bind(("127.0.0.1", 0))
        address = f"127.0.0.1:{closed.getsockname()[1]}"
    sentence = broker_unreachable_sentence(address, _LIST_COMMAND)
    completed = run_fbull(
        ["backtest", "list"],
        env={"HOME": str(home), "FOREVERBULL_BROKER_ADDRESS": address},
        timeout=dial_timeout(),
    )
    return {
        "exit_code": completed.returncode,
        "stdout": completed.stdout,
        "stderr": completed.stderr,
        "sentence": sentence,
        "home": home,
    }


@then("the list fails because the broker is unreachable")
def list_says_unreachable(list_attempt):
    """Exit 1, and the whole unreachable sentence on stderr. Stdout is not the error."""
    raise_shown(list_attempt["exit_code"], 1)
    raise_shown(cli_text(list_attempt["stderr"]), list_attempt["sentence"])


@then("the refused command saved nothing")
def refused_command_saved_nothing(nothing_saved, list_attempt):
    """The refused list left no token file."""
    try:
        nothing_saved.assert_unchanged(_stored_sign_in(list_attempt["home"]))
    except AssertionError as exc:
        print(str(exc))
        raise
