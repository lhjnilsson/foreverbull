"""Identities for the demo run. Expected numbers come from its stored rows.

The snapshot file supplies the formatted summary phrases. Every other
figure is computed here from the periods and the pod JSON. Tolerances
are the ones named for each identity and are not widened.
"""

import re

from pathlib import Path

from foreverbull_cli.bull.summary import EX_DATE_NOTE
from foreverbull_cli.bull.summary import format_percent
from foreverbull_cli.bull.summary import format_usd

from framework.asserting import raise_shown


# E_0 in the cash identities, and the total-return denominator.
CAPITAL = 100_000.0
MONEY = 1e-6
RETURN_ABS = 1e-12
RETURN_REL = 1e-12
METRIC_REL = 1e-9
METRIC_ABS = 1e-12
PRICE_REL = 1e-12
COMMISSION_ABS = 1e-9
SLIPPAGE = 0.0005
COMMISSION_PER_SHARE = 0.001
RUN_START = "2021-01-01"
RUN_END = "2021-03-31"
# The sessions the spec names as absent, and the first session's date,
# which has no fill. These are the calendar facts the count is checked
# against, not prices.
ABSENT_SESSIONS = ("2021-01-01", "2021-01-18", "2021-02-15")
FIRST_SESSION = "2021-01-04"
LAST_SESSION = "2021-03-31"
SESSION_COUNT = 61
NO_FILL_ON = "2021-01-04"
HELD_SYMBOLS = ("AAPL", "MSFT")

_SNAPSHOT = (
    Path(__file__).resolve().parents[1]
    / "steps"
    / "__inline_snapshot__"
    / "backtest"
    / "summary_matches_snapshot"
    / "8973802d-5c45-42ec-b88a-2cabcb9f4c3f.txt"
)


def snapshot_text() -> str:
    return _SNAPSHOT.read_text(encoding="utf-8")


def snapshot_phrase(pattern: str) -> str:
    """One captured group from the recorded demo summary."""
    match = re.search(pattern, snapshot_text())
    if match is None:
        raise AssertionError(f"snapshot has no {pattern}\n{snapshot_text()}")
    return match.group(1)


def _fail(failures: list[str], wanted: str) -> None:
    if not failures:
        return
    raise_shown("\n".join(failures), wanted)


def _money(saw: float, wanted: float) -> bool:
    return abs(saw - wanted) <= MONEY


def _abs_close(saw: float, wanted: float, tol: float) -> bool:
    return abs(saw - wanted) <= tol


def _rel_close(saw: float, wanted: float, rel: float) -> bool:
    scale = abs(wanted) if wanted != 0 else 1.0
    return abs(saw - wanted) <= rel * scale


def _metric_close(saw, wanted) -> bool:
    if saw is None or wanted is None:
        return saw is None and wanted is None
    return abs(saw - wanted) <= METRIC_ABS + METRIC_REL * abs(wanted)


def run_sessions(sessions: list[str]) -> list[str]:
    """XNYS sessions that fall inside the demo window, in calendar order."""
    return [day for day in sessions if RUN_START <= day <= RUN_END]


def previous_session(day: str, sessions: list[str]) -> str | None:
    earlier = [item for item in sessions if item < day]
    if not earlier:
        return None
    return earlier[-1]


def next_session(day: str, sessions: list[str]) -> str | None:
    later = [item for item in sessions if item > day]
    if not later:
        return None
    return later[0]


def positions_after(transactions: list[dict], sessions: list[str]) -> dict[str, dict[str, int]]:
    """Shares held at each session close, from the fills up to and including that session."""
    by_day: dict[str, list[dict]] = {}
    for item in transactions:
        by_day.setdefault(item["dt"], []).append(item)
    running: dict[str, int] = {}
    held: dict[str, dict[str, int]] = {}
    for day in sessions:
        for item in by_day.get(day, []):
            symbol = item["symbol"]
            running[symbol] = running.get(symbol, 0) + int(item["amount"])
        held[day] = {symbol: amount for symbol, amount in running.items() if amount != 0}
    return held


def _index(rows: list[dict], key: str) -> dict[str, dict]:
    found: dict[str, dict] = {}
    for row in rows:
        found[row[key]] = row
    return found


def _dividend_on(day: str, symbol: str, dividends: list[dict], held_prev: dict[str, int]) -> float:
    total = 0.0
    for row in dividends:
        if row["ex_date"] != day or row.get("symbol") != symbol:
            continue
        total += held_prev.get(symbol, 0) * float(row["amount"])
    return total


def _ex_dates(dividends: list[dict]) -> set[str]:
    return {row["ex_date"] for row in dividends}


def _worker_close(record: dict, symbol: str, day: str, failures: list[str]) -> float | None:
    rows = [
        float(row["close"])
        for row in record["pod"]["worker_closes"]
        if row["symbol"] == symbol and row["session"] == day
    ]
    if not rows:
        failures.append(f"{day} {symbol} has no stored ohlc close")
        return None
    if any(row != rows[0] for row in rows):
        failures.append(f"{day} {symbol} stored closes disagree: {rows}")
        return None
    return rows[0]


def _bar(record: dict, symbol: str, day: str) -> dict | None:
    found = [
        row for row in record["pod"]["bars"] if row["symbol"] == symbol and row["session"] == day
    ]
    if len(found) != 1:
        return None
    return found[0]


def check_cash(record: dict) -> None:
    """Opening account, I1-I5, the ending value, and the sizing identity."""
    periods = record["periods"]
    pod = record["pod"]
    sessions = pod["sessions"]
    if not periods:
        raise_shown("no periods", "one period per session")
        return
    ending = [period["ending_cash"] for period in periods]
    leverage = [period["gross_leverage"] for period in periods]
    print(f"lowest ending_cash {min(ending)!r}")
    print(f"highest gross_leverage {max(leverage)!r}")
    failures: list[str] = []
    first = periods[0]
    opening = first["starting_cash"] + first["starting_value"]
    if not _money(opening, CAPITAL):
        failures.append(f"{first['date']} opening {opening!r} wanted {CAPITAL!r}")
    end_phrase = snapshot_phrase(r"End (\$[0-9,]+\.[0-9]{2})")
    if format_usd(periods[-1]["portfolio_value"]) != end_phrase:
        failures.append(
            f"ending portfolio {format_usd(periods[-1]['portfolio_value'])} wanted {end_phrase}"
        )
    held = positions_after(pod["transactions"], sessions)
    previous_cash = CAPITAL
    previous_dividend = 0.0
    orders_on: dict[str, list[dict]] = {}
    for order in pod["orders"]:
        orders_on.setdefault(order["created"], []).append(order)
    sizing_error = pod.get("worker_closes_error")
    if sizing_error:
        failures.append(f"worker closes could not be read: {sizing_error}")
    for period in periods:
        day = period["date"]
        dividend_change = period["dividends_earned"] - previous_dividend
        if not _money(period["ending_cash"], previous_cash + period["capital_used"]):
            failures.append(
                f"{day} I1 ending_cash {period['ending_cash']!r} "
                f"wanted {previous_cash + period['capital_used']!r}"
            )
        traded = [item for item in pod["transactions"] if item["dt"] == day]
        notion = sum(int(item["amount"]) * float(item["price"]) for item in traded)
        turnover = sum(abs(int(item["amount"])) for item in traded)
        wanted_used = -notion - COMMISSION_PER_SHARE * turnover + dividend_change
        if not _money(period["capital_used"], wanted_used):
            failures.append(f"{day} I2 capital_used {period['capital_used']!r} wanted {wanted_used!r}")
        if not _money(period["starting_cash"], previous_cash + dividend_change):
            failures.append(
                f"{day} I3 starting_cash {period['starting_cash']!r} "
                f"wanted {previous_cash + dividend_change!r}"
            )
        wanted_value = period["ending_cash"] + period["long_value"] + period["short_value"]
        if not _money(period["portfolio_value"], wanted_value):
            failures.append(f"{day} I4 portfolio_value {period['portfolio_value']!r} wanted {wanted_value!r}")
        if abs(period["short_value"]) > MONEY or period["shorts_count"] != 0:
            failures.append(
                f"{day} I5 short_value {period['short_value']!r} shorts_count {period['shorts_count']}"
            )
        # Sizing compares an order session with the holdings at the next close.
        # The last session has no next close, so there is nothing to size.
        if orders_on.get(day) and next_session(day, sessions) is not None:
            _sizing(record, period, held, sessions, failures)
        previous_cash = period["ending_cash"]
        previous_dividend = period["dividends_earned"]
    _fail(failures, "every cash and value identity holds")


def _sizing(record: dict, period: dict, held: dict[str, dict[str, int]], sessions: list[str], failures: list[str]) -> None:
    day = period["date"]
    nxt = next_session(day, sessions)
    if nxt is None:
        return
    names = held.get(nxt, {})
    if len(names) > 10:
        failures.append(f"{nxt} holds {len(names)} names, and the cap is 10")
    if not names:
        return
    weight = 0.95 / len(names)
    for symbol, shares in sorted(names.items()):
        close = _worker_close(record, symbol, day, failures)
        if close is None:
            continue
        if close == 0:
            failures.append(f"{day} {symbol} close is 0")
            continue
        gap = period["portfolio_value"] * weight / close - shares
        if not (0 <= gap < 1):
            failures.append(f"{day} {symbol} target gap {gap!r} shares {shares} close {close!r}")

def check_returns(record: dict) -> None:
    """Total and price return, daily return, and dividend cash on the ex-date."""
    periods = record["periods"]
    pod = record["pod"]
    sessions = pod["sessions"]
    held = positions_after(pod["transactions"], sessions)
    failures: list[str] = []
    if record["basis"] != "TOTAL":
        failures.append(f"return basis {record['basis']} wanted TOTAL")
    if EX_DATE_NOTE not in record["output"] or EX_DATE_NOTE not in snapshot_text():
        failures.append(f"summary does not show {EX_DATE_NOTE}")
    product = 1.0
    previous_dividend = 0.0
    previous_value = CAPITAL
    ex_dates = _ex_dates(pod["dividends"])
    held_notes = []
    for row in pod["dividends"]:
        if row.get("symbol") not in HELD_SYMBOLS:
            continue
        prev = previous_session(row["ex_date"], sessions)
        shares = 0 if prev is None else held.get(prev, {}).get(row["symbol"], 0)
        if shares:
            held_notes.append(f"{row['symbol']} {row['ex_date']} shares {shares}")
    print("ex-date positions: " + (", ".join(held_notes) if held_notes else "none"))
    for period in periods:
        day = period["date"]
        value = period["portfolio_value"]
        earned = period["dividends_earned"]
        total = value / CAPITAL - 1.0
        price = (value - earned) / CAPITAL - 1.0
        daily = value / previous_value - 1.0
        dividend_change = earned - previous_dividend
        if not _abs_close(period["algorithm_period_return"], total, RETURN_ABS):
            failures.append(f"{day} total return {period['algorithm_period_return']!r} wanted {total!r}")
        if not _abs_close(period["price_return"], price, RETURN_ABS):
            failures.append(f"{day} price return {period['price_return']!r} wanted {price!r}")
        if not _abs_close(period["returns"], daily, RETURN_ABS):
            failures.append(f"{day} daily return {period['returns']!r} wanted {daily!r}")
        if earned + RETURN_ABS < previous_dividend:
            failures.append(f"{day} dividends_earned {earned!r} fell from {previous_dividend!r}")
        prev = previous_session(day, sessions)
        held_prev = {} if prev is None else held.get(prev, {})
        computed = 0.0
        for symbol in HELD_SYMBOLS:
            computed += _dividend_on(day, symbol, pod["dividends"], held_prev)
        if not _abs_close(dividend_change, computed, RETURN_ABS):
            failures.append(f"{day} dividend change {dividend_change!r} wanted {computed!r}")
        if day not in ex_dates and not _abs_close(dividend_change, 0.0, RETURN_ABS):
            failures.append(f"{day} is not an ex-date and dividend change is {dividend_change!r}")
        product *= 1.0 + period["returns"]
        previous_dividend = earned
        previous_value = value
    last = periods[-1]
    compounded = product - 1.0
    if not _rel_close(compounded, last["algorithm_period_return"], RETURN_REL):
        failures.append(
            f"compounded return {compounded!r} wanted {last['algorithm_period_return']!r}"
        )
    if last["algorithm_period_return"] + RETURN_ABS < last["price_return"]:
        failures.append(
            f"total {last['algorithm_period_return']!r} is below price {last['price_return']!r}"
        )
    total_phrase = snapshot_phrase(r"Total return ([+-][0-9]+\.[0-9]%)")
    price_phrase = snapshot_phrase(r"Price return ([+-][0-9]+\.[0-9]%)")
    if format_percent(last["algorithm_period_return"]) != total_phrase:
        failures.append(
            f"total formats as {format_percent(last['algorithm_period_return'])} wanted {total_phrase}"
        )
    if format_percent(last["price_return"]) != price_phrase:
        failures.append(f"price formats as {format_percent(last['price_return'])} wanted {price_phrase}")
    _fail(failures, "every return identity holds")
