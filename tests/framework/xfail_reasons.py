"""Observed expected-failure text. Not a conftest, so e2e can import it.

tests/e2e/conftest.py is the module named conftest while those tests
run. A step that imports conftest would read that file.
"""

# A tag in this map is a strict expected failure. The reason is the
# observed text. xfail_experiment_empty_algorithm is read by the
# experiment step. It is not a scenario tag: a scenario xfail would
# also hide a failed strategy create or version add.
_XFAIL_REASONS = {
    "xfail_experiment_empty_algorithm": (
        "Observed: `fbull strategy experiment bdd-dry-run --backtest demo --rev 1` "
        "exited 1 with FailedPrecondition "
        '"The backtest run stopped early. Try again, or run `fbenv status`." '
        "Nightly run 47641262195."
    ),
}

# Reasons the experiment step reads. pytest_bdd_apply_tag must not
# turn these into a scenario xfail.
_STEP_XFAILS = frozenset({"xfail_experiment_empty_algorithm"})
