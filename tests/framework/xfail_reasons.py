"""Observed expected-failure text. Not a conftest, so e2e can import it.

tests/e2e/conftest.py is the module named conftest while those tests
run. A step that imports conftest would read that file.
"""

# A tag in this map is a strict expected failure. The reason is the
# observed text. A step-level tag is listed in _STEP_XFAILS so
# pytest_bdd_apply_tag does not mark the whole scenario: a scenario
# xfail would also hide an earlier step.
_XFAIL_REASONS: dict[str, str] = {}

# Reasons a step reads. pytest_bdd_apply_tag must not turn these into
# a scenario xfail.
_STEP_XFAILS: frozenset[str] = frozenset()
