"""Read cells out of a Rich table the CLI printed."""

import re

from contextlib import contextmanager


_ANSI = re.compile(r"\x1b\[[0-9;]*[A-Za-z]")


def _plain(output: str) -> str:
    return _ANSI.sub("", output).replace("\r", "")


def _cells(line: str, separator: str) -> list[str]:
    parts = line.split(separator)
    if parts and not parts[0].strip():
        parts = parts[1:]
    if parts and not parts[-1].strip():
        parts = parts[:-1]
    return [part.strip() for part in parts]


def table_rows(output: str, columns: tuple[str, ...]) -> list[dict[str, str]]:
    """Rows of the table whose header contains every named column.

    A header uses ┃ and a data row uses │. Wrapped output that splits a
    row across lines is not a row: the caller prints at a wide console.
    """
    header: list[str] | None = None
    rows: list[dict[str, str]] = []
    found: list[dict[str, str]] | None = None
    for line in _plain(output).splitlines():
        if "┃" in line:
            if header is not None and found is None and all(column in header for column in columns):
                found = rows
            header = _cells(line, "┃")
            rows = []
            continue
        if header is not None and "│" in line:
            cells = _cells(line, "│")
            if len(cells) == len(header):
                rows.append(dict(zip(header, cells, strict=True)))
    if found is None and header is not None and all(column in header for column in columns):
        found = rows
    if found is None:
        raise AssertionError(f"no table with columns {columns}\n{_plain(output)}")
    return found


def cell_failures(
    row: dict[str, str],
    exact: dict[str, str],
    *,
    prefixes: dict[str, str] | None = None,
) -> list[str]:
    """Cells that are not the exact text, or do not start with the prefix."""
    failures = [f"{name} {row.get(name)!r} wanted {value!r}" for name, value in exact.items() if row.get(name) != value]
    if prefixes is not None:
        for name, prefix in prefixes.items():
            got = row.get(name, "")
            if not got.startswith(prefix):
                failures.append(f"{name} {got!r} wanted a value starting with {prefix!r}")
    return failures


def row_where(output: str, columns: tuple[str, ...], key: str, value: str) -> dict[str, str]:
    """The one row whose key cell equals value."""
    found = [row for row in table_rows(output, columns) if row.get(key) == value]
    if len(found) != 1:
        raise AssertionError(f"{len(found)} rows with {key}={value!r}\n{_plain(output)}")
    return found[0]


@contextmanager
def wide_console(width: int = 240, height: int = 80):
    """Print CLI tables on one line per row, then put the console back."""
    from foreverbull_cli.output import console

    previous = console.size
    console.size = (width, height)
    try:
        yield
    finally:
        console.size = (previous.width, previous.height)
