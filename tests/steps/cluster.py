"""The cluster step. The session fixture does the install."""

from pytest_bdd import given


@given("foreverbull is running")
def kind_cluster_is_up(kind_cluster):
    """Require the session Kind install. The step does not call fbenv again."""
    return kind_cluster
