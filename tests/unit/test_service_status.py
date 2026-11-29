"""Service status lookup. Registration stores CREATED and does not start the image."""

from framework.http_api import service_has_status


def test_created_service_has_not_reached_ready():
    created = {"Image": "bdd/not-started:local", "statuses": [{"status": "CREATED"}]}
    ready = {"Image": "bdd/not-started:local", "statuses": [{"status": "READY"}]}
    assert service_has_status(created, "READY") is False
    assert service_has_status(ready, "READY") is True
