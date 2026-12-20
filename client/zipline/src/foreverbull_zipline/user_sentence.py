"""Mark a fixed sentence on a gRPC status.

The broker reads google.rpc.ErrorInfo with this reason and domain. The
same bytes are checked in internal/grpc/user_sentence_test.go. A status
without the detail can carry a raw error, so the message alone is not enough.
"""

from typing import Any
from typing import NoReturn

import grpc


USER_COPY_REASON = "USER_COPY"
USER_COPY_DOMAIN = "foreverbull"
USER_COPY_TYPE = "type.googleapis.com/google.rpc.ErrorInfo"
STATUS_DETAILS_BIN = "grpc-status-details-bin"


class _MarkedStatus(grpc.Status):
    """A status whose trailing metadata carries the user-copy detail."""

    def __init__(
        self,
        code: grpc.StatusCode,
        details: str,
        trailing_metadata: tuple[tuple[str, bytes], ...],
    ) -> None:
        self.code = code
        self.details = details
        self.trailing_metadata = trailing_metadata


def abort_user_sentence(context: Any, code: grpc.StatusCode, sentence: str) -> NoReturn:
    """Abort with sentence as the status text and the user-copy detail."""
    context.abort_with_status(
        _MarkedStatus(
            code,
            sentence,
            ((STATUS_DETAILS_BIN, user_copy_status(_code_number(code), sentence)),),
        )
    )
    raise AssertionError("abort_with_status returned")


def user_copy_status(code: int, message: str) -> bytes:
    """google.rpc.Status for code and message, with one ErrorInfo detail."""
    info = _field_bytes(1, USER_COPY_REASON.encode()) + _field_bytes(2, USER_COPY_DOMAIN.encode())
    detail = _field_bytes(1, USER_COPY_TYPE.encode()) + _field_bytes(2, info)
    return _field_varint(1, code) + _field_bytes(2, message.encode()) + _field_bytes(3, detail)


def _code_number(code: grpc.StatusCode) -> int:
    value = code.value
    if isinstance(value, tuple):
        number = value[0]
        if isinstance(number, int):
            return number
    if isinstance(value, int):
        return value
    raise TypeError(f"status code {code!r} has no integer value")


def _field_varint(field: int, value: int) -> bytes:
    return _varint((field << 3) | 0) + _varint(value)


def _field_bytes(field: int, payload: bytes) -> bytes:
    return _varint((field << 3) | 2) + _varint(len(payload)) + payload


def _varint(value: int) -> bytes:
    out = bytearray()
    while True:
        bits = value & 0x7F
        value >>= 7
        if value:
            out.append(bits | 0x80)
            continue
        out.append(bits)
        return bytes(out)
