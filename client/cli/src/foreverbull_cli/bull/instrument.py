import logging

from typing import Annotated

import grpc
import typer

from foreverbull.broker.config import resolve_broker_address
from foreverbull.broker.credentials import InsecureTransportError
from foreverbull.broker.credentials import broker_channel
from foreverbull.pb.foreverbull.finance.service.v1 import marketdata_pb as marketdata_service_pb
from foreverbull.pb.foreverbull.finance.service.v1 import marketdata_pb_grpc as marketdata_service_pb_grpc
from foreverbull_cli.output import console


instrument = typer.Typer(help="Security master identities.")
log = logging.getLogger().getChild(__name__)


def pin_instrument(symbol: str, share_class: str, composite: str, name: str = "") -> str:
    """Store a manual pin. The returned line names the instrument and the ticker."""
    channel = broker_channel(resolve_broker_address())
    stub = marketdata_service_pb_grpc.MarketdataClientSync(channel)
    response = stub.pin_instrument(
        marketdata_service_pb.PinInstrumentRequest(
            symbol=symbol,
            share_class_figi=share_class,
            composite_figi=composite,
            name=name,
        )
    )
    return f"Pinned {response.symbol} to share-class FIGI {response.share_class_figi}."


@instrument.command(
    "pin",
    help="Tell foreverbull which stock a ticker means. Needs the admin role when sign-in is on.",
)
def pin(
    symbol: Annotated[str, typer.Argument(help="Ticker to pin. A share class is stored as BRK-B.")],
    share_class: Annotated[str, typer.Option("--share-class", help="Share-class FIGI.")],
    composite: Annotated[str, typer.Option("--composite", help="Composite FIGI.")],
    name: Annotated[str, typer.Option("--name", help="Instrument name, when it has none yet.")] = "",
) -> None:
    """Pinning the same ticker again replaces this pin. foreverbull keeps the old one in its history."""
    try:
        console.print(pin_instrument(symbol, share_class, composite, name))
    except grpc.RpcError as exc:
        details = exc.details() if callable(getattr(exc, "details", None)) else ""
        log.info("pin failed: %s", details or exc)
        console.print(details or "Couldn't store the pin.", style="red", highlight=False)
        raise typer.Exit(1) from None
    except InsecureTransportError as exc:
        console.print(str(exc), style="red", highlight=False)
        raise typer.Exit(1) from None
