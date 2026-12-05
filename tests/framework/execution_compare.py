"""Exact comparison of two stored executions.

Floats are compared with ==. Nothing is passed through JSON. Execution
ids and session ids are not fields of a period, so they are not compared.
"""

from framework.demo_checks import SESSION_COUNT


_SCALARS = (
    "PNL",
    "returns",
    "portfolio_value",
    "longs_count",
    "shorts_count",
    "long_value",
    "short_value",
    "starting_exposure",
    "ending_exposure",
    "long_exposure",
    "short_exposure",
    "capital_used",
    "gross_leverage",
    "net_leverage",
    "starting_value",
    "ending_value",
    "starting_cash",
    "ending_cash",
    "max_drawdown",
    "max_leverage",
    "excess_return",
    "treasury_period_return",
    "algorithm_period_return",
    "price_return",
    "dividends_earned",
)
_OPTIONAL = (
    "algo_volatility",
    "sharpe",
    "sortino",
    "benchmark_period_return",
    "benchmark_volatility",
    "alpha",
    "beta",
    "benchmark_price_return",
)


def _date_key(period) -> tuple[int, int, int] | None:
    day = period.date
    if day is None:
        return None
    return (int(day.year), int(day.month), int(day.day))


def _optional(period, name: str):
    """None when the field was not stored. A stored 0 stays 0."""
    if not period.has_field(name):
        return None
    return getattr(period, name)


def _stamp(position) -> tuple[int, int] | None:
    if not position.has_field("last_sale_date") or position.last_sale_date is None:
        return None
    stamp = position.last_sale_date
    return (int(stamp.seconds), int(stamp.nanos))


def _positions(period) -> list[tuple]:
    rows = []
    for position in period.positions:
        rows.append(
            (
                position.symbol,
                int(position.amount),
                position.cost_basis,
                position.last_sale_price,
                _stamp(position),
                position.isin,
            )
        )
    rows.sort(key=lambda row: (row[0], row[1], row[5]))
    return rows


def position_count(periods) -> int:
    return sum(len(list(period.positions)) for period in periods)


def _one_period(index: int, left, right) -> str | None:
    left_day = _date_key(left)
    right_day = _date_key(right)
    if left_day is None or right_day is None or left_day != right_day:
        return f"period {index} date {left_day} and {right_day}"
    label = f"{left_day[0]:04d}-{left_day[1]:02d}-{left_day[2]:02d}"
    for name in _SCALARS:
        left_value = getattr(left, name)
        right_value = getattr(right, name)
        if left_value != right_value:
            return f"{label} {name} {left_value!r} and {right_value!r}"
    for name in _OPTIONAL:
        left_value = _optional(left, name)
        right_value = _optional(right, name)
        if left_value != right_value:
            return f"{label} {name} {left_value!r} and {right_value!r}"
    left_positions = _positions(left)
    right_positions = _positions(right)
    if left_positions != right_positions:
        return f"{label} positions {left_positions!r} and {right_positions!r}"
    return None


def period_mismatches(left, right, *, count: int = SESSION_COUNT) -> str | None:
    """The first period field that is not ==, or None when every field matches.

    count is the demo's 61 sessions. Both runs have to be that long.
    """
    if len(left) != count or len(right) != count:
        return f"{len(left)} and {len(right)} periods wanted {count}"
    left_sorted = sorted(left, key=lambda period: _date_key(period) or (0, 0, 0))
    right_sorted = sorted(right, key=lambda period: _date_key(period) or (0, 0, 0))
    for index, pair in enumerate(zip(left_sorted, right_sorted, strict=True)):
        message = _one_period(index, pair[0], pair[1])
        if message:
            return message
    return None
