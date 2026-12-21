from foreverbull.broker.strategy import create_version
from foreverbull.pb.foreverbull.strategy.service.v1 import strategy_service_pb
from foreverbull.pb.foreverbull.strategy.v1 import strategy_pb
from foreverbull.pb.pb_utils import protobuf_struct_to_dict


def test_create_version_sets_owner_fields_on_the_request(monkeypatch):
    requests = []

    class Stub:
        def __init__(self, channel):
            assert channel == "channel"

        def create_version(self, request):
            requests.append(request)
            return strategy_service_pb.CreateVersionResponse(version=strategy_pb.Version(id="ver-1"))

    monkeypatch.setattr("foreverbull.broker.strategy.strategy_service_pb_grpc.StrategyServicerClientSync", Stub)
    monkeypatch.setattr("foreverbull.broker.strategy.broker_channel", lambda address: "channel")
    monkeypatch.setattr("foreverbull.broker.strategy.resolve_broker_address", lambda: "127.0.0.1:50055")

    version = create_version(
        "mean-rev",
        "algo:local",
        parameters={"lookback": 20},
        strategy_owner="editor",
        service_owner="other",
    )
    assert version.id == "ver-1"
    assert len(requests) == 1
    sent = requests[0]
    assert sent.strategy_name == "mean-rev"
    assert sent.service_image == "algo:local"
    assert sent.strategy_owner == "editor"
    assert sent.service_owner == "other"
    assert protobuf_struct_to_dict(sent.parameters) == {"lookback": 20}

    create_version("mean-rev", "algo:local")
    omitted = requests[1]
    assert omitted.strategy_owner == ""
    assert omitted.service_owner == ""
    assert omitted.parameters is None
