import io
import json
import math

from dataclasses import dataclass
from datetime import UTC
from datetime import datetime
from typing import Any

import pandas
import pyarrow as pa
import pyarrow.parquet as pq

from pandas import DataFrame
from pandas import read_sql_query
from sqlalchemy import Connection

from foreverbull import Asset as BaseAsset
from foreverbull import Assets as BaseAssets
from foreverbull import Portfolio
from foreverbull import models
from foreverbull.broker.backtest import get_execution_result
from foreverbull.exceptions import ResultError
from foreverbull.exceptions import StoredResultFormatError
from foreverbull.exceptions import stored_result_damaged_message
from foreverbull.exceptions import stored_result_format_message
from foreverbull.foreverbull import BacktestSession
from foreverbull.pb import pb_utils
from foreverbull.pb.foreverbull.backtest.v1 import backtest_pb
from foreverbull.pb.foreverbull.finance.v1 import marketdata_pb
from foreverbull_testing.bars import messages as ohlc_messages


@dataclass
class Position:
    symbol: str
    amount: int


class Asset(BaseAsset):
    def __init__(
        self,
        db: Connection,
        start: str | datetime,
        end: str | datetime,
        symbol: str,
        metrics: dict[str, Any] | None = None,
    ):
        self._start = start
        self._end = end
        self._symbol = symbol
        self._stock_data = read_sql_query(
            f"""Select symbol, time, high, low, open, close, volume
            FROM ohlc WHERE time BETWEEN '{start}' AND '{end}'
            AND symbol='{symbol}'""",
            db,
        )
        self.metrics = {} if metrics is None else metrics

    def get_metric[T: (int, float, bool, str)](self, key: str) -> T | None:
        try:
            return self.metrics[key]
        except KeyError:
            return None

    def set_metric[T: (int, float, bool, str)](self, key: str, value: T) -> None:
        self.metrics[key] = value

    @property
    def symbol(self) -> str:
        return self._symbol

    @property
    def stock_data(self) -> DataFrame:
        return self._stock_data


class Assets(BaseAssets):
    def __init__(
        self,
        db: Connection,
        start: str | datetime,
        end: str | datetime,
        symbols: list[str],
        metrics: dict[str, Any] | None = None,
    ):
        self._db = db
        self._start = start
        self._end = end
        self._symbols = symbols
        self._stock_data = read_sql_query(
            f"""Select symbol, time, high, low, open, close, volume
            FROM ohlc WHERE time BETWEEN '{start}' AND '{end}' AND symbol IN {tuple(symbols) if len(symbols) > 1 else f"('{symbols[0]}')"}""",
            db,
        )
        self._stock_data.set_index(["symbol", "time"], inplace=True)
        self._stock_data.sort_index(inplace=True)
        self.metrics = {} if metrics is None else metrics

    def get_metrics[T: (int, float, bool, str)](self, key: str) -> pandas.Series:
        try:
            return pandas.Series(self.metrics[key])
        except KeyError:
            return pandas.Series()

    def set_metrics[T: (int, float, bool, str)](self, key: str, value: dict[str, T]) -> None:
        self.metrics[key] = value

    @property
    def symbols(self) -> list[str]:
        return self._symbols

    def __iter__(self):
        for symbol in self._symbols:
            yield Asset(self._db, self._start, self._end, symbol)

    @property
    def stock_data(self) -> DataFrame:
        return self._stock_data


class AssetManager:
    def __init__(self, db: Connection, vop):
        self._db = db
        self._vop = vop

    def get_asset(self, start: str | datetime, end: str | datetime, symbol: str) -> Asset:
        self._vop(None, start, end, [symbol])
        return Asset(self._db, start, end, symbol)

    def get_assets(
        self,
        start: str | datetime,
        end: str | datetime,
        symbols: list[str],
        metrics: dict[str, Any] | None = None,
    ) -> Assets:
        self._vop(None, start, end, symbols)
        return Assets(self._db, start, end, symbols, metrics)


class PortfolioManager:
    def __init__(self, db: Connection):
        self._db = db

    def get_portfolio(
        self,
        dt: datetime | None = None,
        portfolio_value: float = 100_000,
        positions: list[Position] | None = None,
    ) -> Portfolio:
        if positions is None:
            positions = []
        proto_positions = []
        for position in positions:
            proto_positions.append(
                marketdata_pb.Position(
                    symbol=position.symbol,
                    amount=position.amount,
                )
            )

        if dt is not None:
            dt = dt.replace(tzinfo=UTC)  # Make sure its UTC, TODO: Replace datetime with date
        return Portfolio(
            marketdata_pb.Portfolio(
                timestamp=pb_utils.to_proto_timestamp(dt) if dt else None,
                positions=proto_positions,
                portfolio_value=portfolio_value,
            ),
            ohlc_messages(self._db, dt),
        )


# Same layout as foreverbull_zipline.result_frame. A pickle is not read.
_PARQUET_MAGIC = b"PAR1"
_JSON_COLUMNS_KEY = b"foreverbull.result_json_columns"


def _missing_cell(value: object) -> bool:
    if value is None or value is pandas.NA or value is pandas.NaT:
        return True
    if isinstance(value, float):
        return math.isnan(value)
    return False


def _load_result_frame(raw: bytes, execution_id: str) -> pandas.DataFrame:
    """Read the Parquet result. A pickle raises StoredResultFormatError."""
    older = stored_result_format_message(execution_id)
    damaged = stored_result_damaged_message(execution_id)
    if not raw.startswith(_PARQUET_MAGIC):
        raise StoredResultFormatError(older)
    try:
        table = pq.read_table(io.BytesIO(raw))
    except (pa.ArrowException, OSError, ValueError):
        raise ResultError(damaged) from None
    metadata = table.schema.metadata
    if metadata is None or _JSON_COLUMNS_KEY not in metadata:
        raise ResultError(damaged)
    try:
        loaded = json.loads(metadata[_JSON_COLUMNS_KEY].decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        raise ResultError(damaged) from None
    if not isinstance(loaded, list) or any(not isinstance(name, str) for name in loaded):
        raise ResultError(damaged)
    frame = table.to_pandas()
    if type(frame) is not pandas.DataFrame:
        raise ResultError(damaged)
    decoded = frame.copy()
    for name in loaded:
        if name not in decoded.columns:
            raise ResultError(damaged)
        decoded[name] = decoded[name].map(lambda value, text=damaged: _decode_cell(value, text))
    return decoded


def _decode_cell(value: object, damaged: str) -> object:
    if _missing_cell(value):
        return None
    if not isinstance(value, str):
        raise ResultError(damaged)
    try:
        return json.loads(value)
    except json.JSONDecodeError:
        raise ResultError(damaged) from None


def _result_detail(exc: BaseException) -> str:
    details = getattr(exc, "details", None)
    if callable(details):
        message = details()
        if message:
            return str(message)
    text = str(exc).strip()
    if text:
        return text
    return exc.__class__.__name__


class BacktestResult:
    def __init__(self, backtest: backtest_pb.Backtest, execution_id: str):
        self._backtest = backtest
        self._execution_id = execution_id
        self.__df = None

    @property
    def dataframe(self) -> pandas.DataFrame:
        if self.__df is not None:
            return self.__df
        try:
            raw = get_execution_result(self._execution_id)
        except ResultError:
            raise
        except Exception as exc:
            raise ResultError(
                f"Couldn't read the result for execution {self._execution_id}. {_result_detail(exc)}"
            ) from exc
        loaded = _load_result_frame(raw, self._execution_id)
        self.__df = loaded
        return loaded


class Backtest:
    def __init__(self, backtest_session: BacktestSession):
        self._backtest_session = backtest_session

    def get_default(self) -> backtest_pb.Backtest:
        return self._backtest_session.backtest

    def run_execution(self, algorithm: models.Algorithm, backtest: backtest_pb.Backtest) -> BacktestResult:
        self._backtest_session._algorithm = algorithm
        periods = []
        exc_id: str | None = None
        start = backtest.periods[0].start_date
        end = backtest.periods[-1].end_date
        if start is None or end is None:
            raise ValueError("backtest period is missing a date")
        for exc_id, period in self._backtest_session.run_execution(start, end):
            periods.append(period)
        assert exc_id is not None, "no execution id"
        return BacktestResult(backtest, exc_id)
