"""The sentences a refusal is required to print, filled from the call."""


def algorithm_import_sentence(path: str, line: int, exception_type: str, message: str, command: str) -> str:
    """The whole line when an algorithm file's import raises.

    path, line, exception_type and message are the file that was run.
    command is the command the step typed.
    """
    return (
        f"Couldn't load the algorithm in {path}: line {line} raised {exception_type}: {message}. "
        f"Fix that line, then run `{command}` again."
    )


def broker_unreachable_sentence(address: str, command: str) -> str:
    """The whole line when a broker command cannot dial address.

    command is the command the step typed, not a fixed login line.
    """
    return (
        f"Couldn't reach foreverbull at {address}. Check the address. For a local install, run "
        f"`fbenv status` to check that the environment is running, then run `{command}` again."
    )
