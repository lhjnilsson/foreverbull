"""The demo identities on a made-up book. No cluster and no Zipline."""

import numpy as np
import pytest

from framework.demo_checks import CAPITAL
from framework.demo_checks import check_cash
from framework.demo_checks import check_fill_instruments
from framework.demo_checks import check_fills
from framework.demo_checks import check_returns
from framework.demo_checks import metrics_at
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
        "algorithm_period_return": 0.0,
        "price_return": 0.0,
        "returns": 0.0,
        "max_drawdown": 0.0,
        "sharpe": None,
        "sortino": None,
        "benchmark_volatility": None,
        "benchmark_period_return": None,
        "benchmark_price_return": None,
        "alpha": None,
        "beta": None,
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
        algorithm_period_return=ending / CAPITAL - 1,
        price_return=ending / CAPITAL - 1,
        returns=ending / CAPITAL - 1,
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


def test_returns_follow_the_value(capsys):
    from framework.demo_checks import EX_DATE_NOTE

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


def test_metrics_match_the_golden_reference():
    values = np.array(
        [99_000, 99_500, 101_000, 100_200, 102_500, 101_800, 103_000, 102_100, 104_000, 104_200],
        dtype=float,
    )
    bench = np.array([-0.005, 0.003, 0.008, -0.004, 0.012, -0.006, 0.009, -0.007, 0.011, 0.001])
    bench_price = bench - 0.0001
    last = metrics_at(values, bench, bench_price)
    assert last["sharpe"] == pytest.approx(5.375627548227965, rel=1e-9, abs=1e-12)
    assert last["sortino"] == pytest.approx(12.446972772258556, rel=1e-9, abs=1e-12)
    assert last["max_drawdown"] == pytest.approx(-0.01, abs=1e-12)
    assert last["beta"] == pytest.approx(1.6389377962238696, rel=1e-9, abs=1e-12)
    assert last["alpha"] == pytest.approx(0.15895175228278036, rel=1e-9, abs=1e-12)
    assert last["benchmark_period_return"] == pytest.approx(0.02196595669641166, rel=1e-9, abs=1e-12)
    assert last["algo_volatility"] == pytest.approx(0.1964768251542068, rel=1e-9, abs=1e-12)
    first = metrics_at(values[:1], bench[:1], bench_price[:1])
    assert first["sharpe"] is None
    assert first["sortino"] is None
    assert first["algo_volatility"] is None
    assert first["benchmark_volatility"] is None


def test_first_benchmark_return_uses_the_open_when_the_prior_close_is_absent():
    from framework.demo_checks import benchmark_return

    bars = {("SPY", "2021-01-04"): {"open": 100.0, "close": 110.0, "session": "2021-01-04", "symbol": "SPY"}}
    point = benchmark_return("2021-01-04", ["2021-01-04"], bars, {}, open_to_close=True)
    assert point == (0.1, 0.1)
    later = {
        ("SPY", "2021-01-04"): {"open": 100.0, "close": 110.0},
        ("SPY", "2021-01-05"): {"open": 110.0, "close": 121.0},
    }
    point = benchmark_return(
        "2021-01-05",
        ["2021-01-04", "2021-01-05"],
        later,
        {"2021-01-05": 1.0},
        open_to_close=False,
    )
    assert point == ((121.0 + 1.0) / 110.0 - 1.0, 121.0 / 110.0 - 1.0)


def test_cash_fails_when_the_worker_close_cannot_be_read():
    record = _record([_period("2021-01-04")], worker_closes_error="DATABASE_URL is not set")
    with pytest.raises(AssertionError, match="DATABASE_URL is not set"):
        check_cash(record)


def test_last_session_order_stays_open_and_unfilled(capsys):
    from framework.demo_checks import check_fills

    record = _record(
        [_period("2021-03-31")],
        sessions=["2021-03-30", "2021-03-31"],
        orders=[
            {
                "id": "o-last",
                "created": "2021-03-31",
                "dt": "2021-03-31",
                "amount": 381,
                "filled": 0,
                "commission": 0.0,
                "status": "OPEN",
                "symbol": "AAPL",
            }
        ],
    )
    check_fills(record)
    assert "universe-drop closes: 0" in capsys.readouterr().out


def test_fill_price_is_the_next_close_plus_slippage(capsys):
    close = 100.0
    amount = 10
    record = _record(
        [_period("2021-01-04"), _period("2021-01-05")],
        sessions=["2021-01-04", "2021-01-05"],
        orders=[
            {
                "id": "o1",
                "created": "2021-01-04",
                "dt": "2021-01-05",
                "amount": amount,
                "filled": amount,
                "commission": 0.001 * amount,
                "symbol": "AAPL",
            }
        ],
        transactions=[
            {
                "order_id": "o1",
                "dt": "2021-01-05",
                "symbol": "AAPL",
                "amount": amount,
                "price": close * (1.0 + 0.0005),
            }
        ],
        bars=[{"symbol": "AAPL", "session": "2021-01-05", "open": close, "close": close, "volume": 1000}],
    )
    check_fills(record)
    assert "universe-drop closes: 0" in capsys.readouterr().out


def test_fill_rejects_a_same_session_price(capsys):
    record = _record(
        [_period("2021-01-04"), _period("2021-01-05")],
        sessions=["2021-01-04", "2021-01-05"],
        orders=[
            {
                "id": "o1",
                "created": "2021-01-04",
                "dt": "2021-01-04",
                "amount": 1,
                "filled": 1,
                "commission": 0.001,
                "symbol": "AAPL",
            }
        ],
        transactions=[
            {"order_id": "o1", "dt": "2021-01-04", "symbol": "AAPL", "amount": 1, "price": 1.0}
        ],
        bars=[{"symbol": "AAPL", "session": "2021-01-04", "open": 1.0, "close": 1.0, "volume": 1000}],
    )
    with pytest.raises(AssertionError, match="same-session"):
        check_fills(record)
    assert "universe-drop closes: 1" in capsys.readouterr().out


def test_fill_instruments_read_the_pod_transactions():
    record = _record([_period("2021-01-04")])
    record["transactions"] = [{"symbol": "AAPL", "instrument_id": "ins_aapl", "symbol_on_day": "AAPL"}]
    with pytest.raises(AssertionError, match="stored no fills"):
        check_fill_instruments(record)


def test_fill_instruments_reject_a_fill_with_no_id():
    record = _record(
        [_period("2021-01-04")],
        transactions=[
            {"symbol": "AAPL", "instrument_id": "ins_aapl", "symbol_on_day": "AAPL"},
            {"symbol": "MSFT", "instrument_id": "  ", "symbol_on_day": "MSFT"},
        ],
    )
    with pytest.raises(AssertionError, match="1 fills have no instrument id"):
        check_fill_instruments(record)


def test_fill_instruments_reject_a_fill_with_no_ticker_on_that_day():
    record = _record(
        [_period("2021-01-04")],
        transactions=[{"symbol": "AAPL", "instrument_id": "ins_aapl", "symbol_on_day": "  "}],
    )
    with pytest.raises(AssertionError, match="ins_aapl on None has no ticker on that day"):
        check_fill_instruments(record)


def test_fill_instruments_accept_a_stored_id():
    record = _record(
        [_period("2021-01-04")],
        transactions=[{"symbol": "AAPL", "instrument_id": "ins_aapl", "symbol_on_day": "AAPL"}],
    )
    check_fill_instruments(record)


def test_fill_instruments_accept_a_renamed_ticker():
    record = _record(
        [_period("2022-06-08")],
        transactions=[
            {"symbol": "META", "instrument_id": "ins_meta", "dt": "2022-06-08", "symbol_on_day": "FB"},
            {"symbol": "META", "instrument_id": "ins_meta", "dt": "2022-06-09", "symbol_on_day": "META"},
            {"symbol": "AAPL", "instrument_id": "ins_aapl", "dt": "2022-06-08", "symbol_on_day": "AAPL"},
        ],
    )
    check_fill_instruments(record)


def test_fill_instruments_reject_the_wrong_ticker_on_that_day():
    record = _record(
        [_period("2022-06-09")],
        transactions=[
            {"symbol": "META", "instrument_id": "ins_meta", "dt": "2022-06-09", "symbol_on_day": "FB"},
        ],
    )
    with pytest.raises(AssertionError, match="wanted META"):
        check_fill_instruments(record)
