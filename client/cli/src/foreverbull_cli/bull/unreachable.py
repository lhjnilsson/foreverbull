"""One sentence when a broker command cannot connect. Other gRPC statuses stay with the command."""

import logging
import shlex
import sys

import grpc

from foreverbull.broker.config import resolve_broker_address


log = logging.getLogger(__name__)


def typed_command() -> str:
    """`fbull` plus the arguments this process was started with.

    The program name is `fbull` even when argv[0] is the script path.
    Arguments are quoted the way a shell would re-run them.
    """
    args = sys.argv[1:]
    if not args:
        return "fbull"
    return "fbull " + shlex.join(args)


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
