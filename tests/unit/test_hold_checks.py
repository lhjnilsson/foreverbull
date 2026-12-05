"""Buy-and-hold identities on a made-up book. No cluster and no Zipline."""

import pytest

from framework.demo_checks import CAPITAL
from framework.hold_checks import check_cash_identities
from framework.hold_checks import check_cited_dividends
from framework.hold_checks import check_dividend_credit
from framework.hold_checks import check_ex_date_note
from framework.hold_checks import check_return_gap


# Two buys on 2021-01-05. AAPL then pays 10 * 0.205 on 2021-02-05.
_FILL_NOTION = 10 * 100.0 + 4 * 200.0
_FILL_COMMISSION = 0.001 * 14
_AFTER_FILL = CAPITAL - _FILL_NOTION - _FILL_COMMISSION
_AAPL_DIVIDEND = 10 * 0.205


def _period(day: str, **overrides) -> dict:
    row = {
        "date": day,
        "ending_cash": CAPITAL,
        "starting_cash": CAPITAL,
        "capital_used": 0.0,
        "dividends_earned": 0.0,
        "algorithm_period_return": 0.0,
        "price_return": 0.0,
    }
    row.update(overrides)
    return row


def _record() -> dict:
    after_dividend = _AFTER_FILL + _AAPL_DIVIDEND
    gap = _AAPL_DIVIDEND / CAPITAL
    return {
        "basis": "TOTAL",
        "output": "  Dividends paid on the ex-date: the cash lands then, not on the pay date.\n",
        "periods": [
            _period("2021-01-04"),
            _period(
                "2021-01-05",
                ending_cash=_AFTER_FILL,
                capital_used=-_FILL_NOTION - _FILL_COMMISSION,
            ),
            _period(
                "2021-02-05",
                ending_cash=after_dividend,
                starting_cash=after_dividend,
                capital_used=_AAPL_DIVIDEND,
                dividends_earned=_AAPL_DIVIDEND,
                algorithm_period_return=gap,
                price_return=0.0,
            ),
        ],
        "pod": {
            "sessions": [
                "2021-01-04",
                "2021-01-05",
                "2021-02-04",
                "2021-02-05",
                "2021-02-16",
                "2021-02-17",
            ],
            "transactions": [
                {"symbol": "AAPL", "dt": "2021-01-05", "amount": 10, "price": 100.0},
                {"symbol": "MSFT", "dt": "2021-01-05", "amount": 4, "price": 200.0},
            ],
            "orders": [
                {"created": "2021-01-04", "symbol": "AAPL"},
                {"created": "2021-01-04", "symbol": "MSFT"},
            ],
            "dividends": [
                {"symbol": "AAPL", "ex_date": "2021-02-05", "amount": 0.205},
                {"symbol": "MSFT", "ex_date": "2021-02-17", "amount": 0.56},
                {"symbol": "SPY", "ex_date": "2021-03-19", "amount": 1.278},
            ],
        },
    }


def test_cited_rows_ignore_spy_and_pay_date():
    record = _record()
    api = [
        {"symbol": "AAPL", "ex_date": "2021-02-05", "amount": 0.205, "pay_date": "2021-02-11"},
        {"symbol": "MSFT", "ex_date": "2021-02-17", "amount": 0.56, "pay_date": "2021-03-11"},
        {"symbol": "SPY", "ex_date": "2021-03-19", "amount": 1.278, "pay_date": "2021-03-19"},
    ]
    check_cited_dividends(record["pod"]["dividends"], api)


def test_cited_rows_reject_a_changed_amount():
    record = _record()
    api = [
        {"symbol": "AAPL", "ex_date": "2021-02-05", "amount": 0.20, "pay_date": "2021-02-11"},
        {"symbol": "MSFT", "ex_date": "2021-02-17", "amount": 0.56, "pay_date": "2021-03-11"},
    ]
    with pytest.raises(AssertionError, match="0.2"):
        check_cited_dividends(record["pod"]["dividends"], api)


def test_ex_date_cash_and_identities_hold():
    record = _record()
    check_dividend_credit(record)
    check_cash_identities(record)
    check_return_gap(record)
    check_ex_date_note(record["output"])


def test_starting_cash_without_the_dividend_fails():
    record = _record()
    record["periods"][2]["starting_cash"] = _AFTER_FILL
    with pytest.raises(AssertionError, match="I3"):
        check_cash_identities(record)


def test_a_later_order_fails():
    record = _record()
    record["pod"]["orders"].append({"created": "2021-02-01", "symbol": "AAPL"})
    with pytest.raises(AssertionError, match="2021-02-01"):
        check_dividend_credit(record)


def test_holiday_is_not_the_previous_session():
    record = _record()
    record["pod"]["sessions"] = [
        day for day in record["pod"]["sessions"] if day != "2021-02-16"
    ]
    with pytest.raises(AssertionError, match="2021-02-16"):
        check_dividend_credit(record)


def test_return_gap_uses_the_dividend_cash():
    record = _record()
    record["periods"][2]["price_return"] = record["periods"][2]["algorithm_period_return"]
    with pytest.raises(AssertionError, match="total minus price"):
        check_return_gap(record)
