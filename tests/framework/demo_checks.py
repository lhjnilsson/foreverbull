"""Identities for the demo run. Expected numbers come from its stored rows.

The snapshot file supplies the formatted summary phrases. Every other
figure is computed here from the periods and the pod JSON. Tolerances
are the ones named for each identity and are not widened.
"""

import math
import re

from datetime import date
from pathlib import Path

import numpy as np

from foreverbull_cli.bull.summary import EX_DATE_NOTE
from foreverbull_cli.bull.summary import format_active_days
from foreverbull_cli.bull.summary import format_drawdown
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


def _finite(value) -> float | None:
    if value is None:
        return None
    number = float(value)
    if not math.isfinite(number):
        return None
    return number


def metrics_at(values: np.ndarray, bench: np.ndarray, bench_price: np.ndarray) -> dict:
    """Risk metrics over sessions 1..t. One session leaves the ratios unset.

    values are the portfolio values. Daily returns are value over the
    previous value, starting from CAPITAL, not the stored returns column.
    """
    wealth = np.concatenate([[CAPITAL], np.asarray(values, dtype=float)])
    returns = wealth[1:] / wealth[:-1] - 1.0
    peak = np.maximum.accumulate(wealth)
    drawdown = float(np.min(wealth / peak - 1.0))
    bench_return = float(np.prod(1.0 + bench) - 1.0)
    bench_price_return = float(np.prod(1.0 + bench_price) - 1.0)
    sharpe = None
    sortino = None
    bench_vol = None
    algo_volatility = None
    beta = None
    alpha = None
    if len(returns) >= 2:
        sigma = float(np.std(returns, ddof=1))
        algo_volatility = _finite(sigma * math.sqrt(252))
        if sigma != 0.0:
            sharpe = _finite(float(np.mean(returns) / sigma * np.sqrt(252)))
        downside = float(np.sqrt(np.mean(np.minimum(returns, 0.0) ** 2)))
        if downside != 0.0:
            sortino = _finite(float(252.0 * np.mean(returns) / (downside * np.sqrt(252))))
        bench_vol = _finite(float(np.std(bench, ddof=1) * np.sqrt(252)))
        centered_bench = bench - np.mean(bench)
        denom = float(np.sum(centered_bench**2))
        if denom != 0.0:
            beta = _finite(float(np.sum(centered_bench * (returns - np.mean(returns))) / denom))
        if beta is not None:
            alpha = _finite(float((1.0 + np.mean(returns - beta * bench)) ** 252 - 1.0))
    return {
        "sharpe": sharpe,
        "sortino": sortino,
        "algo_volatility": algo_volatility,
        "max_drawdown": drawdown,
        "beta": beta,
        "alpha": alpha,
        "benchmark_period_return": bench_return,
        "benchmark_price_return": bench_price_return,
        "benchmark_volatility": bench_vol,
    }


def benchmark_return(
    day: str,
    sessions: list[str],
    bars: dict[tuple[str, str], dict],
    dividends: dict[str, float],
    *,
    open_to_close: bool,
) -> tuple[float, float] | None:
    """One SPY total return and price return, as engine.benchmark_returns does.

    open_to_close is only the first session when the bundle's SPY starts on
    that session. The return is then close over open, and the dividend is
    left out. Every other session is (close + dividend) / previous close - 1,
    and a missing previous close is a missing bar.
    """
    current = bars.get(("SPY", day))
    if current is None or current.get("close") is None:
        return None
    close = float(current["close"])
    if open_to_close:
        if current.get("open") in (None, 0):
            return None
        price = (close - float(current["open"])) / float(current["open"])
        return price, price
    prev = previous_session(day, sessions)
    previous = None if prev is None else bars.get(("SPY", prev))
    if previous is None or previous.get("close") in (None, 0):
        return None
    before = float(previous["close"])
    paid = dividends.get(day, 0.0)
    return (close + paid) / before - 1.0, close / before - 1.0


def _benchmark(record: dict, failures: list[str]) -> tuple[np.ndarray, np.ndarray] | None:
    sessions = record["pod"]["sessions"]
    bars = {
        (row["symbol"], row["session"]): row
        for row in record["pod"]["bars"]
        if row["symbol"] == "SPY"
    }
    dividends: dict[str, float] = {}
    for row in record["pod"]["dividends"]:
        if row.get("symbol") != "SPY":
            continue
        dividends[row["ex_date"]] = dividends.get(row["ex_date"], 0.0) + float(row["amount"])
    start = record["pod"].get("spy_start_date")
    if not isinstance(start, str) or not start:
        failures.append(f"pod JSON SPY start_date {start!r} wanted a session date")
        return None
    first_day = record["periods"][0]["date"]
    # Open-to-close only when the run starts on SPY's first bundle session.
    open_to_close = start == first_day
    total = []
    price = []
    for index, period in enumerate(record["periods"]):
        day = period["date"]
        point = benchmark_return(
            day,
            sessions,
            bars,
            dividends,
            open_to_close=open_to_close and index == 0,
        )
        if point is None:
            prev = previous_session(day, sessions)
            failures.append(f"SPY close missing on {prev} or {day}")
            return None
        total.append(point[0])
        price.append(point[1])
    return np.array(total, dtype=float), np.array(price, dtype=float)


def _period1_benchmark(record: dict) -> None:
    """Period 1's stored benchmark returns are the first session's close over open."""
    bar = _bar(record, "SPY", FIRST_SESSION)
    if bar is None or bar.get("open") in (None, 0) or bar.get("close") is None:
        raise_shown(
            f"SPY bundle bar on {FIRST_SESSION}: {bar}",
            f"an open and a close on {FIRST_SESSION}",
        )
        return
    ratio = float(bar["close"]) / float(bar["open"]) - 1.0
    first = record["periods"][0]
    start = record["pod"].get("spy_start_date")
    print(
        f"SPY start_date {start} period 1 benchmark_period_return {first['benchmark_period_return']!r} "
        f"benchmark_price_return {first['benchmark_price_return']!r} C/O-1 {ratio!r}"
    )
    failures = []
    if not _metric_close(first["benchmark_period_return"], ratio):
        failures.append(
            f"benchmark_period_return {first['benchmark_period_return']!r} wanted {ratio!r}"
        )
    if not _metric_close(first["benchmark_price_return"], ratio):
        failures.append(f"benchmark_price_return {first['benchmark_price_return']!r} wanted {ratio!r}")
    _fail(failures, f"period 1 benchmark returns equal the {FIRST_SESSION} close over open minus 1")


def check_metrics(record: dict) -> None:
    """Each period's risk metrics, recomputed from that day's history."""
    failures: list[str] = []
    _period1_benchmark(record)
    built = _benchmark(record, failures)
    if built is None:
        _fail(failures, "every metric matches the recomputation")
        return
    bench, bench_price = built
    values = np.array([period["portfolio_value"] for period in record["periods"]], dtype=float)
    fields = (
        "sharpe",
        "sortino",
        "algo_volatility",
        "max_drawdown",
        "beta",
        "alpha",
        "benchmark_period_return",
        "benchmark_price_return",
        "benchmark_volatility",
    )
    for index, period in enumerate(record["periods"]):
        wanted = metrics_at(values[: index + 1], bench[: index + 1], bench_price[: index + 1])
        for field in fields:
            if not _metric_close(period[field], wanted[field]):
                failures.append(f"{period['date']} {field} {period[field]!r} wanted {wanted[field]!r}")
    last = record["periods"][-1]
    sharpe = snapshot_phrase(r"Sharpe (-?[0-9]+\.[0-9]{2})")
    sortino = snapshot_phrase(r"Sortino (-?[0-9]+\.[0-9]{2})")
    drawdown = snapshot_phrase(r"Max drawdown (-?[0-9]+\.[0-9]%)")
    bench_total = snapshot_phrase(r"Benchmark \(SPY\) total ([+-][0-9]+\.[0-9]%)")
    bench_price_phrase = snapshot_phrase(r"Benchmark \(SPY\) price ([+-][0-9]+\.[0-9]%)")
    active_phrase = snapshot_phrase(r"Active days ([0-9]+ of [0-9]+)")
    if last["sharpe"] is None or f"{last['sharpe']:.2f}" != sharpe:
        failures.append(f"Sharpe formats as {last['sharpe']} wanted {sharpe}")
    if last["sortino"] is None or f"{last['sortino']:.2f}" != sortino:
        failures.append(f"Sortino formats as {last['sortino']} wanted {sortino}")
    if format_drawdown(last["max_drawdown"]) != drawdown:
        failures.append(f"drawdown formats as {format_drawdown(last['max_drawdown'])} wanted {drawdown}")
    if format_percent(last["benchmark_period_return"]) != bench_total:
        failures.append(
            f"benchmark total formats as {format_percent(last['benchmark_period_return'])} wanted {bench_total}"
        )
    if format_percent(last["benchmark_price_return"]) != bench_price_phrase:
        failures.append(
            "benchmark price formats as "
            f"{format_percent(last['benchmark_price_return'])} wanted {bench_price_phrase}"
        )
    active = sum(1 for period in record["periods"] if period["longs_count"] or period["shorts_count"])
    shown = format_active_days(active, len(record["periods"]))
    if shown != active_phrase:
        failures.append(f"active days {shown} wanted {active_phrase}")
    _fail(failures, "every metric matches the recomputation")


def check_sessions(record: dict) -> None:
    """One stored period per XNYS session in the demo window, and no fill on the first."""
    calendar = run_sessions(record["pod"]["sessions"])
    dates = [period["date"] for period in record["periods"]]
    failures: list[str] = []
    if dates != calendar:
        failures.append(f"period dates {dates} wanted {calendar}")
    if len(dates) != SESSION_COUNT:
        failures.append(f"{len(dates)} sessions wanted {SESSION_COUNT}")
    if not dates or dates[0] != FIRST_SESSION or dates[-1] != LAST_SESSION:
        failures.append(f"sessions run {dates[:1]} to {dates[-1:]} wanted {FIRST_SESSION} to {LAST_SESSION}")
    for day in ABSENT_SESSIONS:
        if day in dates:
            failures.append(f"{day} is a session and the spec says it is absent")
    for day in dates:
        if _weekday(day) >= 5:
            failures.append(f"{day} is a weekend")
    if "of 61" not in snapshot_text() or "of 61" not in record["output"]:
        failures.append("summary does not show of 61")
    period_set = set(dates)
    for item in record["pod"]["transactions"]:
        if item["dt"] not in period_set:
            failures.append(f"transaction on {item['dt']} is not a period")
        if item["dt"] == NO_FILL_ON:
            failures.append(f"fill on {NO_FILL_ON}")
    for order in record["pod"]["orders"]:
        if order["created"] not in period_set:
            failures.append(f"order created on {order['created']} is not a period")
    _fail(failures, "the periods are the NYSE sessions")


def _weekday(day: str) -> int:
    """Monday is 0. A Saturday or Sunday is 5 or 6."""
    return date.fromisoformat(day).weekday()


def _sign(amount: int) -> int:
    if amount > 0:
        return 1
    if amount < 0:
        return -1
    return 0


# Facebook class A became META on this session. The bundle symbol stays META.
# A fill of that instrument before the day is FB, and from the day is META.
_META_RENAME = "2022-06-09"
_META_INSTRUMENT = "ins_meta"


def ticker_on_day(fill: dict) -> str:
    """The ticker that fill's instrument used on the fill's day.

    symbol is the bundle ticker. An instrument with no rename uses it.
    """
    instrument = str(fill.get("instrument_id") or "").strip()
    day = str(fill.get("dt") or "")
    if instrument == _META_INSTRUMENT:
        if day < _META_RENAME:
            return "FB"
        return "META"
    return str(fill.get("symbol") or "").strip()


def check_fill_instruments(record: dict) -> None:
    """Every stored fill names an instrument and the ticker on that day.

    Fills are the pod's transactions, the same list the fill checks use.
    symbol stays the bundle ticker. symbol_on_day has to be the ticker that
    instrument used on the fill's day.
    """
    fills = record["pod"]["transactions"]
    if not fills:
        raise AssertionError("the demo run stored no fills")
    missing = [fill for fill in fills if not str(fill.get("instrument_id") or "").strip()]
    if missing:
        raise AssertionError(f"{len(missing)} fills have no instrument id")
    wrong = []
    for fill in fills:
        got = str(fill.get("symbol_on_day") or "").strip()
        want = ticker_on_day(fill)
        if got == want:
            continue
        if not got:
            wrong.append(f"{fill.get('instrument_id')} on {fill.get('dt')} has no ticker on that day")
            continue
        wrong.append(
            f"{fill.get('instrument_id')} on {fill.get('dt')} has {got!r}, wanted {want}"
        )
    if wrong:
        raise AssertionError("; ".join(wrong))


def check_fills(record: dict) -> None:
    """Fills land on the next session at the bundle close plus slippage.

    An order created on the last session has no next bar. It stays open,
    with filled 0 and no transaction, and is not a next-session fill.
    Every earlier order is fully filled by exactly one transaction.
    """
    if not record["periods"]:
        raise_shown("no periods", "one period per session")
        return
    sessions = record["pod"]["sessions"]
    orders = record["pod"]["orders"]
    transactions = record["pod"]["transactions"]
    last_session = record["periods"][-1]["date"]
    failures: list[str] = []
    by_order: dict[str, list[dict]] = {}
    for item in transactions:
        by_order.setdefault(str(item["order_id"]), []).append(item)
    same_session = []
    for order in orders:
        fills = by_order.get(str(order["id"]), [])
        if order["created"] == last_session:
            if int(order["filled"]) != 0:
                failures.append(f"last-session order filled {order['filled']} wanted 0")
            if fills:
                failures.append(f"last-session order has {len(fills)} transactions, wanted 0")
            status = str(order.get("status", "")).casefold()
            if status != "open":
                failures.append(f"last-session order status {order.get('status')!r} wanted open")
            continue
        if int(order["filled"]) != int(order["amount"]):
            failures.append(
                f"order created {order['created']} filled {order['filled']} wanted {order['amount']}"
            )
        if len(fills) != 1:
            failures.append(
                f"order created {order['created']} has {len(fills)} transactions, wanted 1"
            )
            continue
        nxt = next_session(order["created"], sessions)
        fill = fills[0]
        if fill["dt"] == order["created"]:
            same_session.append(order["id"])
        if nxt is None or fill["dt"] != nxt:
            failures.append(f"order {order['id']} filled on {fill['dt']} wanted {nxt}")
        if fill["dt"] == order["created"]:
            failures.append(f"order {order['id']} filled on its created session {order['created']}")
        wanted_commission = COMMISSION_PER_SHARE * abs(int(order["filled"]))
        if not _abs_close(float(order["commission"]), wanted_commission, COMMISSION_ABS):
            failures.append(
                f"order {order['id']} commission {order['commission']!r} wanted {wanted_commission!r}"
            )
        bar = _bar(record, fill["symbol"], fill["dt"])
        if bar is None or bar["close"] is None:
            failures.append(f"no bundle close for {fill['symbol']} on {fill['dt']}")
            continue
        sign = _sign(int(fill["amount"]))
        wanted_price = float(bar["close"]) * (1.0 + SLIPPAGE * sign)
        if not _rel_close(float(fill["price"]), wanted_price, PRICE_REL):
            failures.append(f"{fill['dt']} {fill['symbol']} price {fill['price']!r} wanted {wanted_price!r}")
    print(f"universe-drop closes: {len(same_session)}")
    if same_session:
        failures.append(f"same-session fills {same_session}, and the demo expects none")
    used: dict[tuple[str, str], int] = {}
    for item in transactions:
        key = (item["symbol"], item["dt"])
        used[key] = used.get(key, 0) + abs(int(item["amount"]))
    for (symbol, day), amount in sorted(used.items()):
        bar = _bar(record, symbol, day)
        if bar is None or bar["volume"] is None:
            failures.append(f"no bundle volume for {symbol} on {day}")
            continue
        cap = int(0.1 * float(bar["volume"]))
        if amount > cap:
            failures.append(f"{day} {symbol} traded {amount} and the cap is {cap}")
    _fail(failures, "every fill is the next close plus slippage")
