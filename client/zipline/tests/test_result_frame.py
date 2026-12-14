from pathlib import Path

import pandas as pd
import pytest

from foreverbull_zipline.engine import Engine
from foreverbull_zipline.result_frame import ExecutionManifest
from foreverbull_zipline.result_frame import ManifestSid
from foreverbull_zipline.result_frame import TickerWindow
from foreverbull_zipline.result_frame import frame_from_parquet
from foreverbull_zipline.result_frame import result_parquet_bytes
from foreverbull_zipline.result_frame import stamp_result_identity
from foreverbull_zipline.returns import BenchmarkReturns
from protobuf import merge_from_binary
from zipline.assets import Equity
from zipline.assets.exchange_info import ExchangeInfo
from zipline.finance.order import ORDER_STATUS
from zipline.finance.order import Order
from zipline.finance.position import Position
from zipline.finance.transaction import Transaction

from foreverbull.exceptions import ResultError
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
    # Helm's URL. SQLAlchemy 2 rejects the postgres dialect. The result
    # path must not open it: the broker sends the manifest.
    monkeypatch.setenv("DATABASE_URL", "postgres://foreverbull:secret@postgres:5432/foreverbull")

    request = engine_service_pb.GetResultRequest(
        execution="exec-1",
        upload=engine_service_pb.GetResultRequest.Upload(bucket="results", object="exec-1"),
        manifest=[
            engine_service_pb.ResultManifestSid(
                sid=4,
                instrument_id="ins_aapl",
                listing_id=11,
                tickers=[engine_service_pb.ResultManifestWindow(symbol="AAPL", valid_from="2010-01-01")],
            )
        ],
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
    assert transaction["instrument_id"] == "ins_aapl"
    assert transaction["symbol_on_day"] == "AAPL"


def test_a_result_without_a_manifest_is_not_stored(monkeypatch: pytest.MonkeyPatch) -> None:
    uploaded: list[str] = []

    class _Storage:
        @staticmethod
        def from_environment():
            return _Storage()

        def upload_object(self, bucket: str, name: str, path: str) -> None:
            uploaded.append(name)

    monkeypatch.setattr("foreverbull_zipline.engine.Storage", _Storage)
    monkeypatch.setenv("DATABASE_URL", "postgres://foreverbull:secret@127.0.0.1:1/none")
    engine = Engine()
    engine.result = pd.DataFrame({"positions": [[{"sid": 0, "symbol": "AAPL", "amount": 1}]]})
    engine._capital_base = 100_000.0
    engine._has_benchmark = False
    sessions = pd.to_datetime(["2023-01-03"])
    engine._benchmark = BenchmarkReturns(total=pd.Series(0.0, index=sessions), price=pd.Series(0.0, index=sessions))

    def ask(execution: str, manifest: list[engine_service_pb.ResultManifestSid] | None = None) -> None:
        request = engine_service_pb.GetResultRequest(
            execution=execution,
            upload=engine_service_pb.GetResultRequest.Upload(bucket="results", object="exec-1"),
            manifest=manifest or [],
        )
        engine._get_execution_result(request.to_binary())

    with pytest.raises(ResultError, match="no execution id, so it was not stored"):
        ask(" ")
    with pytest.raises(ResultError, match="the result request has no manifest, so the result was not stored"):
        ask("exec-1")
    with pytest.raises(ResultError, match="sid 4 is in the manifest more than once"):
        ask(
            "exec-1",
            [
                engine_service_pb.ResultManifestSid(sid=4, instrument_id="ins_aapl", listing_id=11),
                engine_service_pb.ResultManifestSid(sid=4, instrument_id="ins_aapl", listing_id=11),
            ],
        )
    assert engine.result["positions"].iloc[0][0] == {"sid": 0, "symbol": "AAPL", "amount": 1}
    assert uploaded == []


def _window(symbol: str, start: str, end: str | None) -> TickerWindow:
    return {"symbol": symbol, "valid_from": start, "valid_to": end}


def _sid(instrument_id: str, listing_id: int, tickers: list[TickerWindow]) -> ManifestSid:
    return {"instrument_id": instrument_id, "listing_id": listing_id, "tickers": tickers}


def test_a_pre_p2_result_maps_positions_through_the_manifest() -> None:
    index = pd.DatetimeIndex([pd.Timestamp("2022-01-04")])
    frame = pd.DataFrame(
        {
            "positions": [[{"sid": 0, "symbol": "META", "amount": 10}, {"sid": 1, "symbol": "AAPL", "amount": 4}]],
            "orders": [[{"sid": 0, "symbol": "META", "amount": 10}]],
            "transactions": [[{"sid": 0, "symbol": "META", "amount": 10}]],
        },
        index=index,
    )
    raw, _columns = result_parquet_bytes(frame)
    loaded = frame_from_parquet(raw, "exec-old")
    assert "instrument_id" not in loaded["positions"].iloc[0][0]
    manifest: ExecutionManifest = {
        "sids": {
            0: _sid(
                "ins_meta",
                11,
                [_window("FB", "2012-05-18", "2022-06-09"), _window("META", "2022-06-09", None)],
            ),
            1: _sid("ins_aapl", 12, [_window("AAPL", "2010-01-01", None)]),
        }
    }
    stamped = stamp_result_identity(loaded, manifest, "exec-old")
    position = stamped["positions"].iloc[0][0]
    # symbol stays the bundle ticker. symbol_on_day is the ticker that day.
    assert position["symbol"] == "META"
    assert position["instrument_id"] == "ins_meta"
    assert position["listing_id"] == 11
    assert position["symbol_on_day"] == "FB"
    assert stamped["orders"].iloc[0][0]["instrument_id"] == "ins_meta"
    assert stamped["transactions"].iloc[0][0]["symbol_on_day"] == "FB"
    other = stamped["positions"].iloc[0][1]
    assert other["symbol"] == "AAPL"
    assert other["instrument_id"] == "ins_aapl"

    # A reader that only looks at symbol still sees the bundle ticker.
    again, _columns = result_parquet_bytes(stamped)
    reread = frame_from_parquet(again, "exec-old")
    assert reread["positions"].iloc[0][0]["symbol"] == "META"
    assert reread["positions"].iloc[0][0]["instrument_id"] == "ins_meta"


def test_a_renumbered_bundle_keeps_instrument_and_listing() -> None:
    index = pd.DatetimeIndex([pd.Timestamp("2024-01-02")])
    aapl = _sid("ins_aapl", 11, [_window("AAPL", "2010-01-01", None)])
    msft = _sid("ins_msft", 12, [_window("MSFT", "2010-01-01", None)])
    old: ExecutionManifest = {"sids": {0: aapl, 1: msft}}
    new: ExecutionManifest = {"sids": {0: msft, 1: aapl}}
    old_frame = pd.DataFrame(
        {"positions": [[{"sid": 0, "symbol": "AAPL", "amount": 1}, {"sid": 1, "symbol": "MSFT", "amount": 1}]]},
        index=index,
    )
    new_frame = pd.DataFrame(
        {"positions": [[{"sid": 0, "symbol": "MSFT", "amount": 1}, {"sid": 1, "symbol": "AAPL", "amount": 1}]]},
        index=index,
    )
    old_mapped = stamp_result_identity(old_frame, old, "exec-old")
    new_mapped = stamp_result_identity(new_frame, new, "exec-new")
    old_by_symbol = {row["symbol"]: row for row in old_mapped["positions"].iloc[0]}
    new_by_symbol = {row["symbol"]: row for row in new_mapped["positions"].iloc[0]}
    assert old_by_symbol["AAPL"]["sid"] != new_by_symbol["AAPL"]["sid"]
    assert old_by_symbol["AAPL"]["instrument_id"] == new_by_symbol["AAPL"]["instrument_id"] == "ins_aapl"
    assert old_by_symbol["AAPL"]["listing_id"] == new_by_symbol["AAPL"]["listing_id"] == 11
    assert old_by_symbol["MSFT"]["instrument_id"] == new_by_symbol["MSFT"]["instrument_id"] == "ins_msft"
    assert old_by_symbol["MSFT"]["listing_id"] == new_by_symbol["MSFT"]["listing_id"] == 12
