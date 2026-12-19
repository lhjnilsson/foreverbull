import pytest

from foreverbull.broker.service import STOP_PATH
from foreverbull.broker.service import stop


def test_stop_posts_the_trimmed_image():
    seen = {}

    def request(path, body):
        seen["path"] = path
        seen["body"] = body
        return 200, {"Image": body["image"]}

    status, payload = stop("  ghcr.io/acme/algo:local  ", request)
    assert status == 200
    assert payload == {"Image": "ghcr.io/acme/algo:local"}
    assert seen == {"path": STOP_PATH, "body": {"image": "ghcr.io/acme/algo:local"}}


def test_stop_refuses_a_blank_image_before_the_request():
    def request(path, body):
        raise AssertionError(path, body)

    with pytest.raises(ValueError, match="image is empty"):
        stop("   ", request)
