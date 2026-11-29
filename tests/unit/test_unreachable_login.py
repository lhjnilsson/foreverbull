"""fbull login when nothing answers. No cluster."""

from framework.cluster import invoke_cli
from steps.broker import nothing_was_saved
from steps.broker import sign_in_says_unreachable
from steps.broker import sign_in_unreachable


def test_sign_in_against_a_closed_port_says_the_sentence(tmp_path, nothing_saved):
    attempt = sign_in_unreachable(invoke_cli, nothing_saved, tmp_path)
    sign_in_says_unreachable(attempt)
    nothing_was_saved(nothing_saved, attempt)
