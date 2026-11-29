"""fbull backtest list when nothing answers. The sentence is the requirement."""

import pytest

from framework.messages import broker_unreachable_sentence
from steps.broker import list_says_unreachable


def test_unreachable_sentence_names_the_typed_command():
    sentence = broker_unreachable_sentence("127.0.0.1:9", "fbull backtest list")
    assert sentence == (
        "Couldn't reach foreverbull at 127.0.0.1:9. Check the address. For a local install, run "
        "`fbenv status` to check that the environment is running, then run `fbull backtest list` again."
    )


def test_list_then_accepts_the_sentence_and_rejects_a_traceback(capsys):
    sentence = broker_unreachable_sentence("127.0.0.1:9", "fbull backtest list")
    list_says_unreachable(
        {"exit_code": 1, "stdout": "- Creating\n", "stderr": sentence + "\n", "sentence": sentence}
    )
    assert capsys.readouterr().out == ""
    with pytest.raises(AssertionError) as raised:
        list_says_unreachable(
            {
                "exit_code": 1,
                "stdout": "- Creating\n",
                "stderr": "_InactiveRpcError status = StatusCode.UNAVAILABLE Connection refused",
                "sentence": sentence,
            }
        )
    message = str(raised.value)
    assert capsys.readouterr().out == f"{message}\n"
    assert "StatusCode.UNAVAILABLE" in message
    assert sentence in message
