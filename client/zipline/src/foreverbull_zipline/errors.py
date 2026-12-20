class PlainSentence(Exception):
    """A failure whose message is the whole sentence the user sees.

    The message is the gRPC status text. A refused run uses
    FAILED_PRECONDITION and a status detail that marks the text as a fixed
    sentence, so a raw error with the same code is not shown in its place.
    A failed ingest is ABORTED and is still the message alone. The cause,
    when there is one, is logged where it is raised. The broker shows the
    message to `fbull` unchanged.
    """
