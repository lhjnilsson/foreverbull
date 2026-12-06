"""The dry-run experiment step xfails only the observed stop."""

import sys
import types

import pytest

from framework.xfail_reasons import _XFAIL_REASONS
from steps.strategy import _EMPTY_ALGORITHM_FIXED
from steps.strategy import _EMPTY_ALGORITHM_SENTENCE
from steps.strategy import guard_empty_algorithm_experiment


class _Run:
    def __init__(self, exit_code: int, output: str) -> None:
        self.exit_code = exit_code
        self.output = output


def test_exact_sentence_is_an_xfail():
    output = (
        "✖ run execution: rpc error: code = FailedPrecondition desc = "
        + _EMPTY_ALGORITHM_SENTENCE
    )
    with pytest.raises(pytest.xfail.Exception) as raised:
        guard_empty_algorithm_experiment(_Run(1, output))
    assert str(raised.value) == _XFAIL_REASONS["xfail_experiment_empty_algorithm"]


def test_another_failure_fails_the_step():
    result = _Run(1, "Couldn't create strategy 'bdd-dry-run'.")
    guard_empty_algorithm_experiment(result)
    with pytest.raises(AssertionError) as raised:
        assert result.exit_code == 0, result.output
    assert result.output in str(raised.value)
    assert "looks fixed" not in str(raised.value)


def test_reason_survives_when_conftest_is_the_e2e_module(monkeypatch):
    """e2e/conftest.py is the module named conftest during the product run."""
    monkeypatch.setitem(sys.modules, "conftest", types.ModuleType("conftest"))
    output = "✖ " + _EMPTY_ALGORITHM_SENTENCE
    with pytest.raises(pytest.xfail.Exception) as raised:
        guard_empty_algorithm_experiment(_Run(1, output))
    assert str(raised.value) == _XFAIL_REASONS["xfail_experiment_empty_algorithm"]


def test_success_says_the_bug_looks_fixed():
    with pytest.raises(pytest.fail.Exception) as raised:
        guard_empty_algorithm_experiment(_Run(0, "experiment completed"))
    assert not isinstance(raised.value, pytest.xfail.Exception)
    assert str(raised.value) == _EMPTY_ALGORITHM_FIXED
