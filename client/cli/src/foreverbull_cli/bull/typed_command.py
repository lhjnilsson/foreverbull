"""The fbull command as the user typed it."""

import shlex
import sys

from pathlib import Path


def typed_command() -> str:
    """fbull plus its arguments. A path to the program is shown as fbull."""
    program = Path(sys.argv[0]).name
    return shlex.join([program, *sys.argv[1:]])
