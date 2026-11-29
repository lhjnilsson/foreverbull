"""The demo identities on a made-up book. No cluster and no Zipline."""

import pytest

from framework.demo_checks import CAPITAL
from framework.demo_checks import check_cash
from framework.demo_checks import positions_after
from framework.demo_checks import run_sessions


def _period(day: str, **overrides) -> dict:
    row = {
        "date": day,
        "ending_cash": CAPITAL,
        "starting_cash": CAPITAL,
        "capital_used": 0.0,
        "dividends_earned": 0.0,
        "portfolio_value": CAPITAL,
        "long_value": 0.0,
        "short_value": 0.0,
        "starting_value": 0.0,
        "shorts_count": 0,
        "longs_count": 0,
        "gross_leverage": 0.0,
    }
    row.update(overrides)
    return row


def _record(periods, **pod) -> dict:
    base = {
        "transactions": [],
        "orders": [],
        "bars": [],
        "worker_closes": [],
        "worker_closes_error": None,
        "dividends": [],
        "sessions": ["2021-01-04", "2021-01-05"],
    }
    base.update(pod)
    return {"periods": periods, "pod": base, "basis": "TOTAL", "output": ""}


def test_positions_after_applies_fills_at_the_close():
    sessions = ["2021-01-04", "2021-01-05"]
    transactions = [
        {"dt": "2021-01-05", "symbol": "AAPL", "amount": 10},
        {"dt": "2021-01-05", "symbol": "AAPL", "amount": -4},
    ]
    held = positions_after(transactions, sessions)
    assert held["2021-01-04"] == {}
    assert held["2021-01-05"] == {"AAPL": 6}


def test_run_sessions_keeps_the_demo_window():
    assert run_sessions(["2020-12-31", "2021-01-04", "2021-04-01"]) == ["2021-01-04"]


def test_cash_identities_hold_for_one_buy(capsys):
    price = 5408.679
    ending = 94_591.32
    used = ending - CAPITAL
    second = _period(
        "2021-01-05",
        ending_cash=ending,
        starting_cash=CAPITAL,
        capital_used=used,
        portfolio_value=ending,
    )
    record = _record(
        [_period("2021-01-04"), second],
        transactions=[{"dt": "2021-01-05", "symbol": "AAPL", "amount": 1, "price": price}],
    )
    check_cash(record)
    printed = capsys.readouterr().out
    assert "lowest ending_cash" in printed
    assert "highest gross_leverage" in printed


def test_cash_identity_names_the_broken_day(capsys):
    record = _record([_period("2021-01-04", ending_cash=CAPITAL - 1)])
    with pytest.raises(AssertionError) as raised:
        check_cash(record)
    assert "I1" in str(raised.value)
    assert capsys.readouterr().out.startswith("lowest ending_cash")


def test_cash_fails_when_the_worker_close_cannot_be_read():
    record = _record([_period("2021-01-04")], worker_closes_error="DATABASE_URL is not set")
    with pytest.raises(AssertionError, match="DATABASE_URL is not set"):
        check_cash(record)


def test_returns_follow_the_value(capsys):
    from framework.demo_checks import EX_DATE_NOTE
    from framework.demo_checks import check_returns

    value = 94_600.0
    daily = value / CAPITAL - 1.0
    period = _period(
        "2021-01-04",
        portfolio_value=value,
        ending_cash=value,
        starting_cash=CAPITAL,
        capital_used=value - CAPITAL,
        algorithm_period_return=daily,
        price_return=daily,
        returns=daily,
    )
    record = _record([period], sessions=["2020-12-31", "2021-01-04"])
    record["output"] = EX_DATE_NOTE
    check_returns(record)
    assert "ex-date positions: none" in capsys.readouterr().out
