"""Comparisons that name both sides.

An error scenario uses assert_message for the whole text. A refusal
Then uses assert_nothing_saved, or the nothing_saved fixture, so a
failed call cannot leave a new row behind.
"""

import re

import pytest


# CSI color sequences. Rich writes these when the console is a terminal.
_ANSI = re.compile(r"\x1b\[[0-9;]*[A-Za-z]")
# Typer's Error panel: a rounded border, the title on the top edge,
# and one padded line of text between vertical bars.
_PANEL_EDGE = re.compile(r"^[╭╰┌└].*[╮╯┐┘]\s*$")
_PANEL_LINE = re.compile(r"^│\s?(.*?)\s*│\s*$")


def saw_wanted(saw, wanted) -> str:
    """What the step observed, then what it required.

    Two strings are printed as text, so a line break in the message
    stays a line break. Anything else is shown with its Python form.
    """
    if isinstance(saw, str) and isinstance(wanted, str):
        return f"saw:\n{saw}\nwanted:\n{wanted}"
    return f"saw {saw!r}\nwanted {wanted!r}"


def assert_equal(saw, wanted) -> None:
    """Fail naming both sides. The message is the whole difference."""
    if saw != wanted:
        raise AssertionError(saw_wanted(saw, wanted))


def assert_message(saw: str, wanted: str) -> None:
    """The whole error text. A phrase inside a longer message is not a match."""
    assert_equal(saw, wanted)


def raise_shown(saw, wanted) -> None:
    """Build the saw/wanted text once, print it, and raise that same string.

    A match prints nothing and does not raise. Nightly pytest does not
    print an xfail assertion, and the run uses -s, so the printed line is
    the observed text.
    """
    if saw == wanted:
        return
    message = saw_wanted(saw, wanted)
    print(message)
    raise AssertionError(message)


def assert_contains(text: str, wanted: str) -> None:
    """The text includes wanted. The failure shows the text that was read."""
    if wanted not in text:
        raise AssertionError(f"saw:\n{text}\nwanted it to contain:\n{wanted}")


def cli_text(output: str) -> str:
    """The CLI error a user reads.

    ANSI codes are removed. A Typer Error panel keeps the text inside it
    and drops the border, including the Error title. Other lines stay,
    so a usage line printed above the panel is still part of the message.
    """
    text = _ANSI.sub("", output).replace("\r\n", "\n")
    lines: list[str] = []
    for line in text.split("\n"):
        if _PANEL_EDGE.match(line):
            continue
        side = _PANEL_LINE.match(line)
        if side is not None:
            lines.append(side.group(1))
            continue
        lines.append(line)
    return "\n".join(lines).strip("\n")


def assert_absent(text: str, unwanted: str) -> None:
    """The text does not include unwanted. The failure shows the text that was read."""
    if unwanted in text:
        raise AssertionError(f"saw:\n{text}\nwanted no {unwanted!r}")


def _stored_changed(before, after) -> str:
    return "the refused call changed what's stored\n" + saw_wanted(after, before)


def assert_nothing_saved(before, after) -> None:
    """The value read after the call is the one captured before it."""
    if after != before:
        raise AssertionError(_stored_changed(before, after))


class Captured:
    """A stored value taken before a call that a refusal must leave unchanged."""

    def __init__(self) -> None:
        self._before = None
        self._captured = False

    def capture(self, value):
        """Remember value. A second capture is a mistake, not a new baseline."""
        if self._captured:
            raise AssertionError("the value from before the call was already captured")
        self._before = value
        self._captured = True
        return value

    def assert_unchanged(self, after) -> None:
        """The read after the call still equals the captured value."""
        if not self._captured:
            raise AssertionError("capture the value before the call, then check it")
        if after != self._before:
            raise AssertionError(_stored_changed(self._before, after))


@pytest.fixture
def nothing_saved() -> Captured:
    """Capture a stored value before a refused call and check it afterwards."""
    return Captured()
