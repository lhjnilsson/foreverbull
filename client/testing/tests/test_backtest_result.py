import enum
import io
import json
import math
import os
import pickle

import pandas
import pyarrow as pa
import pyarrow.parquet as pq
import pytest

from foreverbull_testing.models import BacktestResult
from foreverbull_zipline.result_frame import JSON_COLUMNS_KEY
from foreverbull_zipline.result_frame import frame_from_parquet
from foreverbull_zipline.result_frame import result_parquet_bytes

from foreverbull.broker.backtest import RESULT_MAX_BYTES
from foreverbull.broker.backtest import _join_result
from foreverbull.exceptions import ResultError
from foreverbull.exceptions import StoredResultFormatError
from foreverbull.exceptions import stored_result_damaged_message
from foreverbull.exceptions import stored_result_format_message
from foreverbull.pb.foreverbull.backtest.v1 import backtest_pb


_EXECUTION = "01234567-89ab-cdef-0123-456789abcdef"


class _Asset:
    def __init__(self, sid: int, symbol: str) -> None:
        self.sid = sid
        self.symbol = symbol


class _Status(enum.IntEnum):
    OPEN = 0
    FILLED = 1


def _clear_storage_env(monkeypatch: pytest.MonkeyPatch) -> None:
    for name in list(os.environ):
        if name.startswith("STORAGE_"):
            monkeypatch.delenv(name, raising=False)


def _result(execution_id: str = _EXECUTION) -> BacktestResult:
    return BacktestResult(backtest_pb.Backtest(name="spy"), execution_id)


def _refuse_storage(*_args, **_kwargs):
    raise AssertionError("Storage.from_environment was called")


def _refuse_pickle(monkeypatch: pytest.MonkeyPatch) -> None:
    def refuse(*_args, **_kwargs):
        raise AssertionError("pickle was loaded")

    monkeypatch.setattr(pickle, "load", refuse)
    monkeypatch.setattr(pickle, "loads", refuse)
    monkeypatch.setattr(pandas, "read_pickle", refuse)


def _performance_frame() -> pandas.DataFrame:
    index = pandas.DatetimeIndex(["2021-01-04", "2021-01-05"], tz="UTC")
    asset = _Asset(7, "AAPL")
    created = pandas.Timestamp("2021-01-04T14:30:00", tz="UTC")
    filled_at = pandas.Timestamp("2021-01-05T14:30:00", tz="UTC")
    opened = pandas.Timestamp("2021-01-04T14:30:00", tz="UTC")
    next_open = pandas.Timestamp("2021-01-05T14:30:00", tz="UTC")
    return pandas.DataFrame(
        {
            "portfolio_value": pandas.Series([100.0, 101.5], dtype="float64", index=index),
            "longs_count": pandas.Series([0, 1], dtype="int64", index=index),
            "period_label": pandas.Series(["2021-01", "2021-01"], index=index),
            "period_open": pandas.Series([opened, next_open], index=index),
            "transactions": [
                [],
                [
                    {
                        "sid": asset,
                        "amount": 10,
                        "dt": filled_at,
                        "price": 150.25,
                        "order_id": "abc",
                        "commission": None,
                    }
                ],
            ],
            "orders": [
                [
                    {
                        "id": "abc",
                        "sid": asset,
                        "amount": 10,
                        "filled": 0,
                        "commission": 0.0,
                        "status": _Status.OPEN,
                        "created": created,
                        "dt": created,
                    }
                ],
                [
                    {
                        "id": "abc",
                        "sid": asset,
                        "amount": 10,
                        "filled": 10,
                        "commission": 0.05,
                        "status": _Status.FILLED,
                        "created": created,
                        "dt": filled_at,
                    }
                ],
            ],
            "positions": [
                [],
                [{"sid": asset, "amount": 10, "cost_basis": 150.25, "last_sale_price": 151.0}],
            ],
        },
        index=index,
    )


def test_dataframe_reads_the_broker_without_storage_env(monkeypatch: pytest.MonkeyPatch) -> None:
    _clear_storage_env(monkeypatch)
    frame = pandas.DataFrame(
        {"portfolio_value": [100.0, 101.5]},
        index=pandas.DatetimeIndex(["2021-01-04", "2021-01-05"], tz="UTC"),
    )
    raw, columns = result_parquet_bytes(frame)
    calls: list[str] = []

    def fetch(execution_id: str) -> bytes:
        calls.append(execution_id)
        return raw

    monkeypatch.setattr("foreverbull_testing.models.get_execution_result", fetch)
    monkeypatch.setattr("foreverbull.broker.storage.Storage.from_environment", _refuse_storage)

    result = _result()
    loaded = result.dataframe
    again = result.dataframe

    assert columns == []
    pandas.testing.assert_frame_equal(loaded, frame)
    assert again is loaded
    assert calls == [_EXECUTION]
    assert not any(name.startswith("STORAGE_") for name in os.environ)


def test_dataframe_round_trips_orders_transactions_and_positions(monkeypatch: pytest.MonkeyPatch) -> None:
    frame = _performance_frame()
    raw, columns = result_parquet_bytes(frame)
    assert raw.startswith(b"PAR1")
    assert columns == ["transactions", "orders", "positions"]

    table = pq.read_table(io.BytesIO(raw))
    assert table.schema.metadata is not None
    stored_columns = json.loads(table.schema.metadata[JSON_COLUMNS_KEY])
    assert stored_columns == columns
    wire = json.loads(table.column("transactions")[1].as_py())
    assert wire == [
        {
            "sid": 7,
            "amount": 10,
            "dt": "2021-01-05T14:30:00+00:00",
            "price": 150.25,
            "order_id": "abc",
            "commission": None,
            "symbol": "AAPL",
        }
    ]
    assert type(wire[0]["sid"]) is int
    assert wire[0]["symbol"] == "AAPL"
    order_wire = json.loads(table.column("orders")[0].as_py())
    assert order_wire[0]["status"] == 0
    assert type(order_wire[0]["status"]) is int

    monkeypatch.setattr("foreverbull_testing.models.get_execution_result", lambda _execution_id: raw)
    loaded = _result().dataframe

    assert loaded["portfolio_value"].dtype == frame["portfolio_value"].dtype
    assert loaded["longs_count"].dtype == frame["longs_count"].dtype
    pandas.testing.assert_index_equal(loaded.index, frame.index)
    assert loaded["period_label"].tolist() == ["2021-01", "2021-01"]
    pandas.testing.assert_series_equal(loaded["period_open"], frame["period_open"], check_freq=False)
    transaction = loaded["transactions"].iloc[1][0]
    assert transaction["sid"] == 7
    assert type(transaction["sid"]) is int
    assert transaction["symbol"] == "AAPL"
    assert transaction["dt"] == "2021-01-05T14:30:00+00:00"
    assert transaction["amount"] == 10
    assert transaction["price"] == 150.25
    assert transaction["commission"] is None
    assert loaded["transactions"].iloc[0] == []
    opened = loaded["orders"].iloc[0][0]
    assert opened["sid"] == 7
    assert type(opened["sid"]) is int
    assert opened["symbol"] == "AAPL"
    assert opened["status"] == 0
    assert type(opened["status"]) is int
    assert opened["created"] == "2021-01-04T14:30:00+00:00"
    position = loaded["positions"].iloc[1][0]
    assert position == {
        "sid": 7,
        "amount": 10,
        "cost_basis": 150.25,
        "last_sale_price": 151.0,
        "symbol": "AAPL",
    }
    assert type(position["sid"]) is int


def test_dataframe_failure_names_the_execution_and_does_not_try_storage(monkeypatch: pytest.MonkeyPatch) -> None:
    _clear_storage_env(monkeypatch)

    class BrokerFailure(Exception):
        def details(self) -> str:
            return "This execution has no stored result."

    def fetch(_execution_id: str) -> bytes:
        raise BrokerFailure("status")

    monkeypatch.setattr("foreverbull_testing.models.get_execution_result", fetch)
    monkeypatch.setattr("foreverbull.broker.storage.Storage.from_environment", _refuse_storage)

    with pytest.raises(
        ResultError,
        match="Couldn't read the result for execution exec-9. This execution has no stored result.",
    ) as raised:
        _ = _result("exec-9").dataframe

    assert "STORAGE_" not in str(raised.value)
    assert "minio" not in str(raised.value)


def _feed(monkeypatch: pytest.MonkeyPatch, raw: bytes) -> None:
    _refuse_pickle(monkeypatch)
    monkeypatch.setattr("foreverbull_testing.models.get_execution_result", lambda _execution_id: raw)


def _assert_older_format(monkeypatch: pytest.MonkeyPatch, raw: bytes) -> None:
    _feed(monkeypatch, raw)
    expected = stored_result_format_message(_EXECUTION)
    with pytest.raises(StoredResultFormatError) as raised:
        _ = _result().dataframe
    assert type(raised.value) is StoredResultFormatError
    assert str(raised.value) == expected
    assert raised.value.__cause__ is None


def _assert_damaged(monkeypatch: pytest.MonkeyPatch, raw: bytes) -> None:
    _feed(monkeypatch, raw)
    expected = stored_result_damaged_message(_EXECUTION)
    with pytest.raises(ResultError) as raised:
        _ = _result().dataframe
    assert type(raised.value) is ResultError
    assert str(raised.value) == expected
    assert raised.value.__cause__ is None


def _parquet_bytes(frame: pandas.DataFrame, columns: list[str] | None) -> bytes:
    table = pa.Table.from_pandas(frame, preserve_index=True)
    metadata = dict(table.schema.metadata or {})
    if columns is None:
        metadata.pop(JSON_COLUMNS_KEY, None)
    else:
        metadata[JSON_COLUMNS_KEY] = json.dumps(columns).encode("utf-8")
    buffer = io.BytesIO()
    pq.write_table(table.replace_schema_metadata(metadata), buffer)
    return buffer.getvalue()


def test_pickle_bytes_are_rejected_and_never_loaded(monkeypatch: pytest.MonkeyPatch) -> None:
    buf = io.BytesIO()
    pandas.DataFrame({"portfolio_value": [1.0]}).to_pickle(buf)
    raw = buf.getvalue()
    assert raw.startswith(b"\x80")
    _assert_older_format(monkeypatch, raw)


def test_garbage_bytes_are_an_older_format(monkeypatch: pytest.MonkeyPatch) -> None:
    _assert_older_format(monkeypatch, b"this is not parquet")


def test_corrupt_parquet_is_damaged(monkeypatch: pytest.MonkeyPatch) -> None:
    _assert_damaged(monkeypatch, b"PAR1this is not a parquet file")


def test_parquet_without_the_metadata_key_is_damaged(monkeypatch: pytest.MonkeyPatch) -> None:
    raw = _parquet_bytes(pandas.DataFrame({"portfolio_value": [1.0]}), None)
    assert raw.startswith(b"PAR1")
    _assert_damaged(monkeypatch, raw)


def test_a_listed_column_that_is_missing_is_damaged(monkeypatch: pytest.MonkeyPatch) -> None:
    raw = _parquet_bytes(pandas.DataFrame({"portfolio_value": [1.0]}), ["orders"])
    _assert_damaged(monkeypatch, raw)


def test_a_cell_that_is_not_json_is_damaged(monkeypatch: pytest.MonkeyPatch) -> None:
    raw = _parquet_bytes(pandas.DataFrame({"orders": ["{not json"]}), ["orders"])
    _assert_damaged(monkeypatch, raw)


def test_nested_nan_round_trips(monkeypatch: pytest.MonkeyPatch) -> None:
    index = pandas.DatetimeIndex(["2021-01-04"], tz="UTC")
    asset = _Asset(7, "AAPL")
    nan = float("nan")
    frame = pandas.DataFrame(
        {
            "orders": [[{"sid": asset, "stop": nan, "status": _Status.OPEN}]],
            "positions": [[{"sid": asset, "last_sale_price": nan, "amount": 1}]],
        },
        index=index,
    )
    raw, _columns = result_parquet_bytes(frame)
    assert "NaN" in pq.read_table(io.BytesIO(raw)).column("orders")[0].as_py()
    assert "NaN" in pq.read_table(io.BytesIO(raw)).column("positions")[0].as_py()
    _feed(monkeypatch, raw)
    loaded = _result().dataframe
    assert math.isnan(loaded["orders"].iloc[0][0]["stop"])
    assert math.isnan(loaded["positions"].iloc[0][0]["last_sale_price"])
    assert loaded["orders"].iloc[0][0]["symbol"] == "AAPL"
    assert loaded["positions"].iloc[0][0]["symbol"] == "AAPL"


def test_both_readers_return_the_same_frame(monkeypatch: pytest.MonkeyPatch) -> None:
    frame = _performance_frame()
    raw, _columns = result_parquet_bytes(frame)
    _feed(monkeypatch, raw)
    via_client = _result().dataframe
    via_engine = frame_from_parquet(raw, _EXECUTION)
    pandas.testing.assert_frame_equal(via_client, via_engine, check_exact=True)


def test_join_result_refuses_an_empty_or_oversized_stream() -> None:
    assert _join_result("exec-1", [b"ab", b"", b"c"]) == b"abc"
    with pytest.raises(ResultError, match="The broker returned an empty result."):
        _join_result("exec-1", [b"", b""])
    with pytest.raises(ResultError, match="too large to return"):
        _join_result("exec-1", [b"x" * (RESULT_MAX_BYTES + 1)])
