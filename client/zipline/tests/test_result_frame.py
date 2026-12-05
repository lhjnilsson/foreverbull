from pathlib import Path

import pandas as pd
import pytest

from foreverbull_zipline.engine import Engine
from foreverbull_zipline.result_frame import frame_from_parquet
from foreverbull_zipline.result_frame import result_parquet_bytes
from foreverbull_zipline.returns import BenchmarkReturns
from protobuf import merge_from_binary
from zipline.assets import Equity
from zipline.assets.exchange_info import ExchangeInfo
from zipline.finance.order import ORDER_STATUS
from zipline.finance.order import Order
from zipline.finance.position import Position
from zipline.finance.transaction import Transaction

from foreverbull.pb.foreverbull.backtest.service.v1 import engine_pb as engine_service_pb


class _Asset:
    def __init__(self, sid: int, symbol: str) -> None:
        self.sid = sid
        self.symbol = symbol


class _Mystery:
    pass


def test_zipline_order_transaction_and_position_round_trip() -> None:
    asset = Equity(7, ExchangeInfo("NEW YORK STOCK EXCHANGE", "NYSE", "US"), symbol="AAPL")
    created = pd.Timestamp("2021-01-04T14:30:00", tz="UTC")
    filled_at = pd.Timestamp("2021-01-05T14:30:00", tz="UTC")
    order = Order(dt=created, asset=asset, amount=10, filled=10)
    order.status = ORDER_STATUS.FILLED
    txn = Transaction(asset=asset, amount=10, dt=filled_at, price=150.25, order_id=order.id)
    position = Position(asset, amount=10, cost_basis=150.25, last_sale_price=151.0)
    index = pd.DatetimeIndex([filled_at], tz="UTC")
    frame = pd.DataFrame(
        {
            "portfolio_value": pd.Series([101.5], dtype="float64", index=index),
            "period_label": pd.Series(["2021-01"], index=index),
            "orders": [[order.to_dict()]],
            "transactions": [[txn.to_dict()]],
            "positions": [[position.to_dict()]],
        },
        index=index,
    )

    raw, columns = result_parquet_bytes(frame)
    loaded = frame_from_parquet(raw, "exec-1")

    assert columns == ["orders", "transactions", "positions"]
    assert loaded["period_label"].tolist() == ["2021-01"]
    pd.testing.assert_index_equal(loaded.index, frame.index)
    stored_order = loaded["orders"].iloc[0][0]
    assert stored_order["sid"] == 7
    assert type(stored_order["sid"]) is int
    assert stored_order["symbol"] == "AAPL"
    assert stored_order["status"] == int(ORDER_STATUS.FILLED)
    assert type(stored_order["status"]) is int
    assert stored_order["created"] == "2021-01-04T14:30:00+00:00"
    assert stored_order["dt"] == "2021-01-04T14:30:00+00:00"
    assert stored_order["stop_reached"] is False
    stored_txn = loaded["transactions"].iloc[0][0]
    assert stored_txn["sid"] == 7
    assert type(stored_txn["sid"]) is int
    assert stored_txn["symbol"] == "AAPL"
    assert stored_txn["dt"] == "2021-01-05T14:30:00+00:00"
    assert stored_txn["price"] == 150.25
    assert stored_txn["commission"] is None
    assert stored_txn["order_id"] == order.id
    stored_position = loaded["positions"].iloc[0][0]
    assert stored_position == {
        "sid": 7,
        "symbol": "AAPL",
        "amount": 10,
        "cost_basis": 150.25,
        "last_sale_price": 151.0,
    }


@pytest.mark.parametrize("status", list(ORDER_STATUS))
def test_each_order_status_round_trips_as_its_value(status: ORDER_STATUS) -> None:
    asset = Equity(7, ExchangeInfo("NEW YORK STOCK EXCHANGE", "NYSE", "US"), symbol="AAPL")
    created = pd.Timestamp("2021-01-04T14:30:00", tz="UTC")
    order = Order(dt=created, asset=asset, amount=1)
    order.status = status
    index = pd.DatetimeIndex([created], tz="UTC")
    frame = pd.DataFrame({"orders": [[order.to_dict()]]}, index=index)
    _raw, columns = result_parquet_bytes(frame)
    loaded = frame_from_parquet(_raw, "exec-1")
    assert columns == ["orders"]
    stored = loaded["orders"].iloc[0][0]
    assert stored["status"] == int(status)
    assert type(stored["status"]) is int
    assert stored["symbol"] == "AAPL"
    assert stored["sid"] == 7


def test_an_unknown_object_is_not_stringified() -> None:
    frame = pd.DataFrame({"notes": [_Mystery()]})
    with pytest.raises(TypeError, match="cannot store a _Mystery in a backtest result"):
        result_parquet_bytes(frame)


def test_upload_writes_parquet_and_does_not_pickle(monkeypatch: pytest.MonkeyPatch) -> None:
    sessions = pd.to_datetime(["2023-01-03", "2023-01-04"])
    engine = Engine()
    engine._capital_base = 100_000.0
    engine._has_benchmark = False
    engine._benchmark = BenchmarkReturns(
        total=pd.Series(0.0, index=sessions),
        price=pd.Series(0.0, index=sessions),
    )
    rows = []
    for session in sessions:
        rows.append(
            {
                "period_close": session,
                "longs_count": 0,
                "shorts_count": 0,
                "long_value": 0.0,
                "short_value": 0.0,
                "starting_exposure": 0.0,
                "ending_exposure": 0.0,
                "long_exposure": 0.0,
                "short_exposure": 0.0,
                "capital_used": 0.0,
                "gross_leverage": 0.0,
                "net_leverage": 0.0,
                "starting_value": 0.0,
                "ending_value": 0.0,
                "starting_cash": 100_000.0,
                "ending_cash": 100_000.0,
                "max_leverage": 0.0,
                "excess_return": 0.0,
                "treasury_period_return": 0.0,
                "portfolio_value": 100_000.0,
                "dividends_earned": 0.0,
            }
        )
    frame = pd.DataFrame(rows, index=sessions)
    frame["transactions"] = [
        [],
        [
            {
                "sid": _Asset(4, "AAPL"),
                "amount": 3,
                "dt": sessions[1],
                "price": 10.5,
                "order_id": "o",
                "commission": None,
            }
        ],
    ]
    engine.result = frame

    captured: dict[str, object] = {}

    class _Storage:
        @staticmethod
        def from_environment():
            return _Storage()

        def upload_object(self, bucket: str, name: str, path: str) -> None:
            captured["bucket"] = bucket
            captured["name"] = name
            captured["path"] = path
            captured["bytes"] = Path(path).read_bytes()

    def fail_pickle(*_args, **_kwargs):
        raise AssertionError("to_pickle was called")

    monkeypatch.setattr("foreverbull_zipline.engine.Storage", _Storage)
    monkeypatch.setattr(pd.DataFrame, "to_pickle", fail_pickle)

    request = engine_service_pb.GetResultRequest(
        execution="exec-1",
        upload=engine_service_pb.GetResultRequest.Upload(bucket="results", object="exec-1"),
    )
    payload = engine._get_execution_result(request.to_binary())
    response = engine_service_pb.GetResultResponse()
    merge_from_binary(response, payload)
    assert len(response.periods) == 2

    raw = captured["bytes"]
    assert isinstance(raw, bytes)
    assert raw.startswith(b"PAR1")
    assert str(captured["path"]).endswith(".parquet")
    assert captured["bucket"] == "results"
    assert captured["name"] == "exec-1"
    loaded = frame_from_parquet(raw, "exec-1")
    transaction = loaded["transactions"].iloc[1][0]
    assert transaction["sid"] == 4
    assert type(transaction["sid"]) is int
    assert transaction["amount"] == 3
    assert transaction["dt"] == "2023-01-04T00:00:00"
