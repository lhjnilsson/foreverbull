"""Broker calls for a registered service image."""

from collections.abc import Callable


STOP_PATH = "/api/services/stop"


def stop(image: str, request: Callable[[str, dict], tuple[int, dict]]) -> tuple[int, dict]:
    """POST /api/services/stop for image.

    request(path, body) performs the HTTP call and returns the status and JSON object.
    A blank image is refused here so the broker is not asked to stop nothing.
    """
    cleaned = image.strip()
    if not cleaned:
        raise ValueError("image is empty")
    return request(STOP_PATH, {"image": cleaned})
