"""Sentences when a broker command cannot connect. Other gRPC statuses stay with the command."""

import logging
import sys

import grpc

from foreverbull.broker.config import resolve_broker_address
from foreverbull_cli.bull.typed_command import typed_command


log = logging.getLogger(__name__)


def unreachable_sentence(address: str, command: str) -> str:
    """The whole line. address is the broker host:port. command is what was typed."""
    return (
        f"Couldn't reach foreverbull at {address}. Check the address. For a local install, run "
        f"`fbenv status` to check that the environment is running, then run `{command}` again."
    )


def is_unavailable(exc: BaseException) -> bool:
    """True when exc is a gRPC UNAVAILABLE error. Any other error is false."""
    code = getattr(exc, "code", None)
    if not callable(code):
        return False
    return code() == grpc.StatusCode.UNAVAILABLE


def backtest_partly_saved_sentence(address: str, name: str, command: str) -> str:
    """The line when create stored the backtest and the stream then dropped."""
    return (
        f"Lost the connection to foreverbull at {address} after backtest '{name}' was saved, "
        "so it may be only partly saved. Run `fbenv status` to check that the environment is running, "
        f"then delete it with `fbull backtest delete {name}` and run `{command}` again."
    )


def experiment_maybe_saved_sentence(address: str, name: str) -> str:
    """The line when experiment got a response and the stream then dropped."""
    return (
        f"Lost the connection to foreverbull at {address} while creating the experiment, "
        "so it may have been saved. Run `fbenv status` to check that the environment is running, "
        f"then run `fbull strategy experiments {name}` to see whether it was saved."
    )


def run_session_saved_sentence(address: str, session_id: str | None, command: str) -> str:
    """The line when the session exists and no execution was started."""
    if session_id:
        created = f"after backtest session {session_id} was created"
    else:
        created = "after the backtest session was created"
    return (
        f"Lost the connection to foreverbull at {address} {created}, before an execution started. "
        "Run `fbenv status` to check that the environment is running, "
        f"then run `{command}` again."
    )


def run_started_sentence(address: str, backtest: str) -> str:
    """The line when the execution row exists and no period has yielded an id."""
    return (
        f"Lost the connection to foreverbull at {address} after the run started, "
        "so the execution may still be saved or running. "
        "Run `fbenv status` to check that the environment is running, "
        f"then run `fbull backtest executions --backtest {backtest}` to see it."
    )


def run_execution_known_sentence(address: str, execution_id: str) -> str:
    """The line when a period yielded the execution id and the connection then dropped."""
    return (
        f"Lost the connection to foreverbull at {address} during execution {execution_id}, "
        "so it may still be saved or running. "
        "Run `fbenv status` to check that the environment is running, "
        f"then run `fbull backtest execution {execution_id}` to inspect it."
    )


def run_result_saved_sentence(address: str, execution_id: str) -> str:
    """The line when the run finished and reading the saved execution then failed."""
    return (
        f"Lost the connection to foreverbull at {address} while reading execution {execution_id}. "
        "The run finished on foreverbull and its result is saved. "
        "Run `fbenv status` to check that the environment is running, "
        f"then run `fbull backtest execution {execution_id}` to view it."
    )


def run_disconnect_sentence(
    *,
    address: str,
    command: str,
    backtest: str,
    session_id: str | None,
    session_seen: bool,
    execution_id: str | None,
    execution_created: bool,
) -> str | None:
    """The line for a lost connection during the run, before it has finished.

    None means nothing was saved yet, so the caller keeps the plain
    unreachable sentence. There is no retry: the caller prints this and exits.
    A finished run that fails while it is read back uses run_result_saved_sentence.
    """
    execution = execution_id.strip() if isinstance(execution_id, str) else ""
    session = session_id.strip() if isinstance(session_id, str) else ""
    if execution:
        return run_execution_known_sentence(address, execution)
    if execution_created:
        return run_started_sentence(address, backtest)
    if session_seen:
        return run_session_saved_sentence(address, session or None, command)
    return None


def stderr_exit(sentence: str) -> SystemExit:
    """Exit 1 after the sentence. It is the whole of stderr."""
    print(sentence, file=sys.stderr)
    return SystemExit(1)


def unreachable_exit(exc: BaseException) -> SystemExit | None:
    """SystemExit for UNAVAILABLE. None leaves the error to the caller.

    The sentence goes to stderr and nothing is saved. The broker's own
    text is logged, not shown.
    """
    if not is_unavailable(exc):
        return None
    details = getattr(exc, "details", None)
    if callable(details):
        log.debug("broker unreachable: %s", details())
    address = resolve_broker_address()
    print(unreachable_sentence(address, typed_command()), file=sys.stderr)
    return SystemExit(1)
