"""Saw-versus-wanted helpers for later scenarios. No cluster."""

import pytest

from framework.asserting import assert_absent
from framework.asserting import assert_contains
from framework.asserting import assert_equal
from framework.asserting import assert_message
from framework.asserting import assert_nothing_saved
from framework.asserting import cli_text
from framework.asserting import raise_shown
from inline_snapshot import snapshot


def test_assert_equal_compares_a_snapshot_value():
    body = {"ok": True}
    recorded = snapshot({"ok": True})
    assert_equal(body, recorded)


def test_assert_message_requires_the_whole_text():
    assert_message("amount must not be 0", "amount must not be 0")
    with pytest.raises(AssertionError) as raised:
        assert_message("error: amount must not be 0", "amount must not be 0")
    assert str(raised.value) == ("saw:\nerror: amount must not be 0\nwanted:\namount must not be 0")


def test_two_line_message_is_shown_as_two_lines():
    saw = "first line\nsecond line"
    wanted = "first line\nsecond line changed"
    with pytest.raises(AssertionError) as raised:
        assert_message(saw, wanted)
    assert str(raised.value) == ("saw:\nfirst line\nsecond line\nwanted:\nfirst line\nsecond line changed")


def test_assert_nothing_saved_rejects_a_new_row():
    before = [{"id": "a"}]
    assert_nothing_saved(before, [{"id": "a"}])
    with pytest.raises(AssertionError) as raised:
        assert_nothing_saved(before, [{"id": "a"}, {"id": "b"}])
    text = str(raised.value)
    assert text.startswith("the refused call changed what's stored\n")
    assert "saw [{'id': 'a'}, {'id': 'b'}]" in text
    assert "wanted [{'id': 'a'}]" in text


def test_nothing_saved_fixture_checks_the_captured_value(nothing_saved):
    nothing_saved.capture([{"id": "a"}])
    nothing_saved.assert_unchanged([{"id": "a"}])
    with pytest.raises(AssertionError) as raised:
        nothing_saved.assert_unchanged([{"id": "a"}, {"id": "b"}])
    text = str(raised.value)
    assert text.startswith("the refused call changed what's stored\n")
    assert "saw " in text
    assert "wanted " in text


def test_nothing_saved_refuses_a_second_capture(nothing_saved):
    nothing_saved.capture([])
    with pytest.raises(AssertionError, match="already captured"):
        nothing_saved.capture([])


def test_nothing_saved_requires_a_capture_first(nothing_saved):
    with pytest.raises(AssertionError, match="capture the value"):
        nothing_saved.assert_unchanged([])


def test_contains_and_absent_name_the_text():
    assert_contains("http://localhost:8080/backtests", "http://localhost:8080/backtests")
    with pytest.raises(AssertionError) as raised:
        assert_contains("no link", "http://localhost:8080/backtests")
    assert str(raised.value) == ("saw:\nno link\nwanted it to contain:\nhttp://localhost:8080/backtests")
    assert_absent("ready", "__FOREVERBULL_WEB_URL__")
    with pytest.raises(AssertionError) as raised:
        assert_absent("see __FOREVERBULL_WEB_URL__ here", "__FOREVERBULL_WEB_URL__")
    assert "wanted no '__FOREVERBULL_WEB_URL__'" in str(raised.value)


def test_raise_shown_prints_the_same_string_it_raises(capsys):
    raise_shown("same", "same")
    assert capsys.readouterr().out == ""
    with pytest.raises(AssertionError) as raised:
        raise_shown("traceback", "one sentence")
    message = str(raised.value)
    assert capsys.readouterr().out == f"{message}\n"
    assert message == "saw:\ntraceback\nwanted:\none sentence"


def test_cli_text_strips_ansi_and_the_error_panel():
    assert cli_text("\x1b[31mCouldn't reach\x1b[0m\n") == "Couldn't reach"
    panel = (
        "Usage: fbull login\n"
        "╭─ Error ──────────────────────────────────────────────────────────────────────╮\n"
        "│ Couldn't reach foreverbull at http://127.0.0.1:9.                            │\n"
        "╰──────────────────────────────────────────────────────────────────────────────╯\n"
    )
    assert cli_text(panel) == (
        "Usage: fbull login\nCouldn't reach foreverbull at http://127.0.0.1:9."
    )
