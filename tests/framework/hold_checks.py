"""Cash and dividend checks for the buy-and-hold run.

The cited amounts are the numbers the run has to store. AAPL 0.205 on
2021-02-05 and MSFT 0.56 on 2021-02-17 come from Yahoo chart v8
events=div (AAPL event 1612535400, MSFT event 1613572200), Apple's
2021-01-27 dividend (payable 2021-02-11), and Microsoft's 2020-12-02
dividend (ex-dividend 2021-02-17, payable 2021-03-11).

https://query1.finance.yahoo.com/v8/finance/chart/AAPL?events=div
https://query1.finance.yahoo.com/v8/finance/chart/MSFT?events=div

Share counts come from the run's transactions. The cited dividend
amounts use ==. Cash identities stay within 1e-6 USD and returns
within 1e-12. Those tolerances are not widened.
"""

from framework.asserting import raise_shown
from framework.demo_checks import CAPITAL
from framework.demo_checks import COMMISSION_PER_SHARE
from framework.demo_checks import HELD_SYMBOLS
from framework.demo_checks import MONEY
from framework.demo_checks import RETURN_ABS
from framework.demo_checks import RUN_END
from framework.demo_checks import RUN_START
from framework.demo_checks import positions_after
from framework.demo_checks import previous_session


# symbol, ex-date, amount. The amount is the stored number, not a display string.
CITED = (
    ("AAPL", "2021-02-05", 0.205),
    ("MSFT", "2021-02-17", 0.56),
)
# The session before each ex-date. 2021-02-15 is an NYSE holiday, so the
# session before 2021-02-17 is 2021-02-16.
PREVIOUS_CLOSE = {
    "2021-02-05": "2021-02-04",
    "2021-02-17": "2021-02-16",
}
_ORDER_DAY = "2021-01-04"
_FILL_DAY = "2021-01-05"


def _fail(failures: list[str], wanted: str) -> None:
    if not failures:
        return
    raise_shown("\n".join(failures), wanted)


def _money(saw: float, wanted: float) -> bool:
    return abs(saw - wanted) <= MONEY


def _held_rows(rows: list[dict]) -> list[tuple[str, str, float]]:
    """AAPL and MSFT rows inside the run window, as (symbol, ex_date, amount)."""
    found = []
    for row in rows:
        symbol = row.get("symbol")
        if symbol not in HELD_SYMBOLS:
            continue
        ex_date = row.get("ex_date")
        if not isinstance(ex_date, str) or ex_date < RUN_START or ex_date > RUN_END:
            continue
        found.append((str(symbol), ex_date, float(row["amount"])))
    found.sort()
    return found


def _same_rows(saw: list[tuple[str, str, float]], wanted: list[tuple[str, str, float]]) -> list[str]:
    if len(saw) != len(wanted):
        return [f"{len(saw)} rows {saw} wanted {len(wanted)} rows {wanted}"]
    failures = []
    for got, expect in zip(saw, wanted, strict=True):
        if got[0] != expect[0] or got[1] != expect[1] or got[2] != expect[2]:
            failures.append(f"{got} wanted {expect}")
    return failures


def check_cited_dividends(pod_dividends: list[dict], api_dividends: list[dict]) -> None:
    """Pod payouts and the dividends API both equal the cited table.

    Rows for other symbols, including SPY, are ignored. pay_date is not
    compared: the API keeps the provider pay date.
    """
    wanted = sorted(CITED)
    failures = []
    pod = _held_rows(pod_dividends)
    api = _held_rows(api_dividends)
    for source, rows in (("bundle", pod), ("api", api)):
        for line in _same_rows(rows, wanted):
            failures.append(f"{source} {line}")
    _fail(failures, "AAPL and MSFT dividends equal the cited ex-dates and amounts")


def _cited_cash(day: str, held_prev: dict[str, int]) -> float:
    total = 0.0
    for symbol, ex_date, amount in CITED:
        if ex_date == day:
            total += held_prev.get(symbol, 0) * amount
    return total


def check_dividend_credit(record: dict) -> None:
    """Each ex-date's cash is the shares held at the previous close times the cited amount.

    The book is two buys, both filled on 2021-01-05, and no later order.
    """
    pod = record["pod"]
    sessions = pod["sessions"]
    transactions = pod["transactions"]
    orders = pod["orders"]
    held = positions_after(transactions, sessions)
    failures: list[str] = []
    if len(transactions) != 2:
        failures.append(f"{len(transactions)} transactions wanted 2")
    for item in transactions:
        if item["dt"] != _FILL_DAY:
            failures.append(f"transaction on {item['dt']} wanted {_FILL_DAY}")
    symbols = sorted(item["symbol"] for item in transactions)
    if symbols != ["AAPL", "MSFT"]:
        failures.append(f"transaction symbols {symbols} wanted AAPL and MSFT")
    if len(orders) != 2:
        failures.append(f"{len(orders)} orders wanted 2")
    for order in orders:
        if order["created"] != _ORDER_DAY:
            failures.append(f"order created on {order['created']} wanted {_ORDER_DAY}")
    if held.get(_ORDER_DAY):
        failures.append(f"{_ORDER_DAY} holds {held.get(_ORDER_DAY)} and the open has no shares")
    for ex_date, previous in PREVIOUS_CLOSE.items():
        found = previous_session(ex_date, sessions)
        if found != previous:
            failures.append(f"session before {ex_date} is {found} wanted {previous}")
    previous_dividend = 0.0
    ex_dates = {ex_date for _, ex_date, _ in CITED}
    for period in record["periods"]:
        day = period["date"]
        change = period["dividends_earned"] - previous_dividend
        prev = previous_session(day, sessions)
        held_prev = {} if prev is None else held.get(prev, {})
        wanted = _cited_cash(day, held_prev)
        if day in PREVIOUS_CLOSE:
            print(f"{day} previous {prev} shares {held_prev}")
        if not _money(change, wanted):
            failures.append(f"{day} dividend change {change!r} wanted {wanted!r}")
        if day not in ex_dates and not _money(change, 0.0):
            failures.append(f"{day} is not an ex-date and dividend change is {change!r}")
        previous_dividend = period["dividends_earned"]
    _fail(failures, "dividend cash equals the previous close's shares times the cited amount")


def check_cash_identities(record: dict) -> None:
    """I1, I2, and I3 on every session, including both ex-dates.

    I1 is ending cash equals the previous ending cash plus capital used.
    I2 is capital used equals the fills, the per-share commission, and the
    dividend change. I3 is starting cash equals the previous ending cash
    plus the dividend change. Starting cash is not the previous ending
    cash on an ex-date, and that equality is not checked.
    """
    periods = record["periods"]
    transactions = record["pod"]["transactions"]
    if not periods:
        raise_shown("no periods", "one period per session")
        return
    failures: list[str] = []
    previous_cash = CAPITAL
    previous_dividend = 0.0
    for period in periods:
        day = period["date"]
        change = period["dividends_earned"] - previous_dividend
        if not _money(period["ending_cash"], previous_cash + period["capital_used"]):
            failures.append(
                f"{day} I1 ending_cash {period['ending_cash']!r} wanted {previous_cash + period['capital_used']!r}"
            )
        traded = [item for item in transactions if item["dt"] == day]
        notion = sum(int(item["amount"]) * float(item["price"]) for item in traded)
        turnover = sum(abs(int(item["amount"])) for item in traded)
        wanted_used = -notion - COMMISSION_PER_SHARE * turnover + change
        if not _money(period["capital_used"], wanted_used):
            failures.append(f"{day} I2 capital_used {period['capital_used']!r} wanted {wanted_used!r}")
        if not _money(period["starting_cash"], previous_cash + change):
            failures.append(
                f"{day} I3 starting_cash {period['starting_cash']!r} wanted {previous_cash + change!r}"
            )
        previous_cash = period["ending_cash"]
        previous_dividend = period["dividends_earned"]
    _fail(failures, "ending cash, capital used, and starting cash include the dividend cash")


def check_return_gap(record: dict) -> None:
    """Total return exceeds price return by the dividend cash over starting capital."""
    periods = record["periods"]
    if not periods:
        raise_shown("no periods", "one period per session")
        return
    failures: list[str] = []
    if record["basis"] != "TOTAL":
        failures.append(f"return basis {record['basis']} wanted TOTAL")
    for period in periods:
        gap = period["algorithm_period_return"] - period["price_return"]
        wanted = period["dividends_earned"] / CAPITAL
        if abs(gap - wanted) > RETURN_ABS:
            failures.append(f"{period['date']} total minus price {gap!r} wanted {wanted!r}")
    last = periods[-1]
    if not last["dividends_earned"] > 0:
        failures.append(f"dividends_earned {last['dividends_earned']!r} wanted more than 0")
    if not last["algorithm_period_return"] > last["price_return"]:
        failures.append(
            f"total {last['algorithm_period_return']!r} is not above price {last['price_return']!r}"
        )
    _fail(failures, "total return exceeds price return by the dividend cash")


def check_ex_date_note(output: str) -> None:
    """The summary says the cash lands on the ex-date."""
    sentence = "Dividends paid on the ex-date: the cash lands then, not on the pay date."
    assert sentence in output, output
