from foreverbull_cli.bull.cli import cli
from foreverbull_cli.bull.instrument import pin
from foreverbull_cli.bull.instrument import pin_instrument
from typer.testing import CliRunner

from foreverbull.pb.foreverbull.finance.service.v1 import marketdata_pb as marketdata_service_pb


class _Pinned:
    def __init__(self) -> None:
        self.request = None

    def pin_instrument(self, request, **_kwargs):
        self.request = request
        return marketdata_service_pb.PinInstrumentResponse(
            instrument_id="ins_brk",
            symbol="BRK-B",
            share_class_figi=request.share_class_figi,
            composite_figi=request.composite_figi,
        )


def test_instrument_pin_sends_a_manual_pin(monkeypatch) -> None:
    pinned = _Pinned()
    monkeypatch.setattr(
        "foreverbull_cli.bull.instrument.marketdata_service_pb_grpc.MarketdataClientSync",
        lambda _channel: pinned,
    )
    monkeypatch.setattr("foreverbull_cli.bull.instrument.broker_channel", lambda _address: object())
    monkeypatch.setattr("foreverbull_cli.bull.instrument.resolve_broker_address", lambda: "localhost:50055")

    result = CliRunner().invoke(
        cli,
        ["instrument", "pin", "BRK.B", "--share-class", "BBG001S90346", "--composite", "BBG000B9XRY4"],
    )
    assert result.exit_code == 0, result.output
    assert pinned.request is not None
    assert pinned.request.symbol == "BRK.B"
    assert pinned.request.share_class_figi == "BBG001S90346"
    assert pinned.request.composite_figi == "BBG000B9XRY4"
    assert result.output.strip() == "Pinned BRK-B to share-class FIGI BBG001S90346."
    assert "ins_brk" not in result.output
    assert pin_instrument.__doc__
    assert pin.__doc__ == (
        "Pinning the same ticker again replaces this pin. foreverbull keeps the old one in its history."
    )


def test_instrument_pin_help_says_it_needs_an_admin() -> None:
    result = CliRunner().invoke(cli, ["instrument", "pin", "--help"])
    assert result.exit_code == 0, result.output
    shown = " ".join(result.output.split())
    assert "Tell foreverbull which stock a ticker means. Needs the admin role when sign-in is on." in shown


def test_instrument_pin_prints_the_admin_refusal(monkeypatch) -> None:
    import grpc

    sentence = (
        "Your account can't pin tickers, so nothing was pinned. "
        "Ask a foreverbull admin to give your account the admin role."
    )

    class _Denied(grpc.RpcError):
        def details(self):
            return sentence

    class _Client:
        def pin_instrument(self, _request, **_kwargs):
            raise _Denied()

    monkeypatch.setattr(
        "foreverbull_cli.bull.instrument.marketdata_service_pb_grpc.MarketdataClientSync",
        lambda _channel: _Client(),
    )
    monkeypatch.setattr("foreverbull_cli.bull.instrument.broker_channel", lambda _address: object())
    monkeypatch.setattr("foreverbull_cli.bull.instrument.resolve_broker_address", lambda: "localhost:50055")
    result = CliRunner().invoke(
        cli,
        ["instrument", "pin", "BRK-B", "--share-class", "BBG001S90346", "--composite", "BBG000B9XRY4"],
    )
    assert result.exit_code == 1
    assert " ".join(result.output.split()) == sentence
