"""Remote broker gRPC through Traefik."""

from pytest_bdd import then
from pytest_bdd import when

from end_to_end.cluster import exercise_broker_grpc_tls


@when("I dial the broker over gRPC with TLS through Traefik", target_fixture="tls_answer")
def dial_broker_tls():
    """Dial health over TLS through Traefik and return the status name from the response."""
    return exercise_broker_grpc_tls()


@then("the broker answers")
def broker_answers(tls_answer):
    """The status name from that TLS health call is SERVING."""
    assert tls_answer == "SERVING"
