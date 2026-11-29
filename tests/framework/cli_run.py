"""Run fbull as a user would, so a crash's traceback is the captured text."""

import importlib.util
import os
import subprocess
import sys

from pathlib import Path


# A sentence of a few hundred characters stays one line. The login step
# widens the in-process console for the same reason.
_WIDE_COLUMNS = "10000"
_IMPORT_TIMEOUT_S = 900
_DIAL_TIMEOUT_S = 60


def fbull_executable() -> str:
    """The fbull next to this interpreter. pytest is already inside that env."""
    path = Path(sys.executable).with_name("fbull")
    if not path.is_file():
        raise RuntimeError(f"fbull is not installed next to {sys.executable}")
    return str(path)


def run_fbull(args: list[str], *, env: dict[str, str], timeout: float) -> subprocess.CompletedProcess[str]:
    """One fbull process. args is what follows the program name.

    COLUMNS is widened so a one-line sentence is not wrapped. The caller's
    env replaces those keys and leaves the rest.
    """
    merged = os.environ.copy()
    merged.update(env)
    merged["COLUMNS"] = _WIDE_COLUMNS
    merged["LINES"] = "50"
    return subprocess.run(
        [fbull_executable(), *args],
        capture_output=True,
        text=True,
        env=merged,
        timeout=timeout,
        check=False,
    )


def describe_import(path: Path) -> tuple[int, str, str]:
    """The line, exception type and message exec_module raises for path.

    The frame whose file is path is the line the sentence names. A file
    that imports is a test bug, not a missing exception.
    """
    spec = importlib.util.spec_from_file_location("broken_algorithm", path)
    if spec is None or spec.loader is None:
        raise RuntimeError(f"cannot load {path}")
    module = importlib.util.module_from_spec(spec)
    try:
        spec.loader.exec_module(module)
    except Exception as exc:
        line = 1
        cursor = exc.__traceback__
        while cursor is not None:
            if cursor.tb_frame.f_code.co_filename == str(path):
                line = cursor.tb_lineno
            cursor = cursor.tb_next
        return line, type(exc).__name__, str(exc)
    raise AssertionError(f"{path} imported")


def import_timeout() -> float:
    return _IMPORT_TIMEOUT_S


def dial_timeout() -> float:
    return _DIAL_TIMEOUT_S
