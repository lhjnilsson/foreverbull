"""Buy AAPL and MSFT once, then hold them.

The first session of this window is 2021-01-04. Ordering again later
would rebalance, so a flag records that the orders were sent, and any
other session returns before it orders. Capital stays Zipline's default.
"""

from foreverbull import Algorithm
from foreverbull import Assets
from foreverbull import Function
from foreverbull import Portfolio


# The only session that sends orders. A later import of this file must not trade.
_ORDER_SESSION = "2021-01-04"
_ordered = False


def _session_day(assets: Assets) -> str:
    """Calendar day of the last bar.

    Iterating Assets resets each symbol's frame, so the index is an int.
    The bar clock is the time column, a datetime.
    """
    asset = next(iter(assets), None)
    if asset is None:
        raise RuntimeError("buy-and-hold was called with no symbols")
    frame = asset.stock_data
    columns = getattr(frame, "columns", [])
    if frame.empty or "time" not in columns:
        raise RuntimeError(f"{asset.symbol} has no bar time on this session")
    when = frame["time"].iloc[-1]
    to_date = getattr(when, "date", None)
    day = to_date() if callable(to_date) else when
    if not hasattr(day, "isoformat"):
        raise RuntimeError(f"{asset.symbol} bar time {when!r} is not a date")
    return day.isoformat()


def handle_data(assets: Assets, portfolio: Portfolio) -> None:
    global _ordered
    if _ordered:
        return
    if _session_day(assets) != _ORDER_SESSION:
        return
    _ordered = True
    for symbol in ("AAPL", "MSFT"):
        portfolio.order_target_percent(symbol, 0.5)


algo = Algorithm(functions=[Function(callable=handle_data)])
