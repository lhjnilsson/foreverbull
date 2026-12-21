"""Period equality on protobuf values, and stored result fields beside them. No cluster."""

import pandas as pd
import pytest

import e2e.zipline_bundle as bundle

from foreverbull.pb.foreverbull.backtest.v1.execution_pb import Period
from foreverbull.pb.foreverbull.common_pb import Date
from foreverbull.pb.foreverbull.finance.v1.marketdata_pb import Position
from foreverbull_zipline.result_frame import frame_from_parquet
from foreverbull_zipline.result_frame import result_parquet_bytes
from protobuf.wkt import Timestamp

from framework.execution_compare import period_mismatches
from framework.execution_compare import position_count


def _period(**overrides) -> Period:
    period = Period(date=Date(year=2021, month=1, day=4), PNL=1.5, ending_cash=100_000.0)
    for name, value in overrides.items():
        setattr(period, name, value)
    return period


def test_equal_periods_match_when_the_count_is_the_demo_length():
    period = _period()
    assert period_mismatches([period], [period], count=1) is None
    assert position_count([period]) == 0


def test_demo_length_is_required():
    period = _period()
    message = period_mismatches([period], [period])
    assert message is not None
    assert "61" in message


def test_float_fields_use_equality():
    left = _period()
    right = _period(PNL=1.5 + 1e-15)
    message = period_mismatches([left], [right], count=1)
    assert message is not None
    assert "PNL" in message


def test_optional_unset_matches_unset_and_not_a_stored_zero():
    left = _period()
    right = _period()
    assert period_mismatches([left], [right], count=1) is None
    right.sharpe = 0.0
    message = period_mismatches([left], [right], count=1)
    assert message is not None
    assert "sharpe" in message


class _Asset:
    def __init__(self, sid: int, symbol: str):
        self.sid = sid
        self.symbol = symbol


def test_pickle_orders_drop_only_the_id():
    left = {
        "id": "one",
        "created": "2021-01-04",
        "dt": "2021-01-04",
        "amount": 3,
        "asset": _Asset(1, "AAPL"),
    }
    right = {
        "id": "two",
        "created": "2021-01-04",
        "dt": "2021-01-04",
        "amount": 3,
        "asset": _Asset(1, "AAPL"),
    }
    assert bundle._bundle_mismatch("orders", [left], [right], bundle._ORDER_SKIP) is None
    right["dt"] = "2021-01-05"
    message = bundle._bundle_mismatch("orders", [left], [right], bundle._ORDER_SKIP)
    assert message is not None
    assert "dt" in message


def test_run_transactions_keep_the_stored_instrument_id():
    present = pd.DataFrame(
        {
            "transactions": [
                [
                    {
                        "amount": 10,
                        "dt": "2021-01-05T00:00:00",
                        "price": 1.25,
                        "order_id": "a",
                        "sid": 1,
                        "symbol": "AAPL",
                        "instrument_id": "ins_aapl",
                    }
                ]
            ]
        }
    )
    assert bundle._transactions(present) == [
        {
            "amount": 10,
            "dt": "2021-01-05",
            "price": 1.25,
            "order_id": "a",
            "sid": 1,
            "symbol": "AAPL",
            "instrument_id": "ins_aapl",
            "symbol_on_day": "",
        }
    ]
    missing = pd.DataFrame(
        {
            "transactions": [
                [
                    {
                        "amount": 10,
                        "dt": "2021-01-05T00:00:00",
                        "price": 1.25,
                        "order_id": "a",
                        "sid": 1,
                        "symbol": "AAPL",
                    }
                ]
            ]
        }
    )
    assert bundle._transactions(missing)[0]["instrument_id"] == ""
    assert bundle._transactions(missing)[0]["symbol_on_day"] == ""
    renamed = pd.DataFrame(
        {
            "transactions": [
                [
                    {
                        "amount": 10,
                        "dt": "2021-06-01T00:00:00",
                        "price": 1.25,
                        "order_id": "a",
                        "sid": 1,
                        "symbol": "META",
                        "instrument_id": "ins_meta",
                        "symbol_on_day": "FB",
                    }
                ]
            ]
        }
    )
    got = bundle._transactions(renamed)[0]
    assert got["symbol"] == "META"
    assert got["symbol_on_day"] == "FB"


def test_pickle_transactions_drop_only_the_order_id():
    left = {
        "amount": 10,
        "dt": "2021-01-05",
        "price": 1.25,
        "order_id": "a",
        "sid": _Asset(1, "AAPL"),
        "commission": None,
    }
    right = dict(left)
    right["order_id"] = "b"
    right["sid"] = _Asset(1, "AAPL")
    assert bundle._bundle_mismatch("transactions", [left], [right], bundle._TRANSACTION_SKIP) is None
    right["price"] = 1.26
    message = bundle._bundle_mismatch("transactions", [left], [right], bundle._TRANSACTION_SKIP)
    assert message is not None
    assert "price" in message


def _parquet_frame(data: dict) -> pd.DataFrame:
    raw, _columns = result_parquet_bytes(pd.DataFrame(data))
    return frame_from_parquet(raw, "exec-test")


def test_stored_positions_match_by_symbol():
    aapl = {"sid": _Asset(1, "AAPL"), "amount": 10, "cost_basis": 1.0, "last_sale_price": 1.5}
    msft = {"sid": _Asset(2, "MSFT"), "amount": 4, "cost_basis": 2.0, "last_sale_price": 3.0}
    day = [pd.Timestamp("2021-01-04")]
    left = _parquet_frame({"period_close": day, "positions": [[msft, aapl]]})
    right = _parquet_frame({"period_close": day, "positions": [[aapl, msft]]})
    stored = left["positions"].iloc[0][0]
    assert stored["symbol"] == "MSFT"
    assert stored["sid"] == 2
    assert type(stored["sid"]) is int
    assert bundle._positions_mismatch(left, right) is None
    changed = dict(aapl)
    changed["cost_basis"] = 1.0 + 1e-15
    message = bundle._positions_mismatch(
        _parquet_frame({"period_close": day, "positions": [[changed]]}),
        _parquet_frame({"period_close": day, "positions": [[aapl]]}),
    )
    assert message is not None
    assert "cost_basis" in message


def test_stored_positions_fail_when_every_session_is_empty():
    frame = _parquet_frame(
        {
            "period_close": [pd.Timestamp("2021-01-04"), pd.Timestamp("2021-01-05")],
            "positions": [[], []],
        }
    )
    with pytest.raises(AssertionError, match="empty"):
        bundle._positions_mismatch(frame, frame)


def test_stored_positions_column_is_required():
    frame = _parquet_frame({"period_close": [pd.Timestamp("2021-01-04")]})
    with pytest.raises(AssertionError, match="positions"):
        bundle._positions_mismatch(frame, frame)


def test_positions_align_by_symbol():
    left = _period()
    right = _period()
    first = Position(symbol="MSFT", amount=4, cost_basis=2.0, last_sale_price=3.0, isin="US5949181045")
    second = Position(
        symbol="AAPL",
        amount=10,
        cost_basis=1.0,
        last_sale_price=1.5,
        last_sale_date=Timestamp(seconds=1612483200, nanos=0),
        isin="US0378331005",
    )
    left.positions.extend([first, second])
    right.positions.extend(
        [
            Position(
                symbol="AAPL",
                amount=10,
                cost_basis=1.0,
                last_sale_price=1.5,
                last_sale_date=Timestamp(seconds=1612483200, nanos=0),
                isin="US0378331005",
            ),
            Position(symbol="MSFT", amount=4, cost_basis=2.0, last_sale_price=3.0, isin="US5949181045"),
        ]
    )
    assert period_mismatches([left], [right], count=1) is None
    assert position_count([left]) == 2
    right.positions[1].amount = 11
    message = period_mismatches([left], [right], count=1)
    assert message is not None
    assert "positions" in message
