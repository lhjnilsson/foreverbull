"""Parquet bytes for a Zipline performance frame.

``orders``, ``transactions``, and ``positions``, and any other object
column that is not plain text or numbers, are JSON text. Each cell is a
JSON list of dicts. An Asset is stored as ``sid`` (int) with ``symbol``
(str) beside it: the Asset's symbol in the bundle; for a renamed asset,
its current ticker, not the ticker on each day. Enums are stored as their
value.
Timestamps are ISO 8601 strings. A float NaN stays NaN. None, ``pd.NA``,
and ``pd.NaT`` become null. The schema metadata key
``foreverbull.result_json_columns`` names the JSON columns.
``instrument_id`` and ``symbol_on_day`` are stored when a manifest stamped
the row. ``symbol`` stays the bundle ticker. A file without the new fields
still loads. Reading does not fill them: ``ApplyManifest`` in the broker
is a helper a caller can use, and this loader does not call it.

Order status values:

    0 OPEN
    1 FILLED
    2 CANCELLED
    3 REJECTED
    4 HELD

Nothing here unpickles. ``foreverbull_testing.models`` reads the same layout.
"""

import enum
import io
import json
import math

from datetime import date
from datetime import datetime
from typing import Any
from typing import TypedDict
from typing import cast

import numpy as np
import pandas as pd
import pyarrow as pa
import pyarrow.parquet as pq

from foreverbull.exceptions import ResultError
from foreverbull.exceptions import StoredResultFormatError
from foreverbull.exceptions import stored_result_damaged_message
from foreverbull.exceptions import stored_result_format_message


# A Parquet file starts with these four bytes. A pickle starts with b"\x80".
PARQUET_MAGIC = b"PAR1"
JSON_COLUMNS_KEY = b"foreverbull.result_json_columns"


def result_parquet_bytes(frame: pd.DataFrame) -> tuple[bytes, list[str]]:
    """Serialize ``frame``. The list is the columns stored as JSON text."""
    encoded, columns = _encode_object_columns(frame)
    table = pa.Table.from_pandas(encoded, preserve_index=True)
    metadata = dict(table.schema.metadata or {})
    metadata[JSON_COLUMNS_KEY] = json.dumps(columns).encode("utf-8")
    table = table.replace_schema_metadata(metadata)
    buffer = io.BytesIO()
    pq.write_table(table, buffer)
    return buffer.getvalue(), columns


def write_result_parquet(frame: pd.DataFrame, path: str) -> list[str]:
    """Write ``frame`` to ``path``. The list is the columns stored as JSON text."""
    payload, columns = result_parquet_bytes(frame)
    with open(path, "wb") as handle:
        handle.write(payload)
    return columns


def frame_from_parquet(raw: bytes, execution_id: str) -> pd.DataFrame:
    """Read a frame written by ``result_parquet_bytes``.

    Bytes that do not start with PAR1 raise StoredResultFormatError.
    Parquet that will not open or decode raises ResultError. Neither
    chains the parser error.
    """
    damaged = stored_result_damaged_message(execution_id)
    if not raw.startswith(PARQUET_MAGIC):
        raise StoredResultFormatError(stored_result_format_message(execution_id))
    try:
        table = pq.read_table(io.BytesIO(raw))
    except (pa.ArrowException, OSError, ValueError):
        raise ResultError(damaged) from None
    names = _json_column_names(table.schema.metadata, damaged)
    frame = table.to_pandas()
    if type(frame) is not pd.DataFrame:
        raise ResultError(damaged)
    return _decode_json_columns(frame, names, damaged)


def _encode_object_columns(frame: pd.DataFrame) -> tuple[pd.DataFrame, list[str]]:
    # A new frame so the caller's result, still used for the period rows, is unchanged.
    stored: dict[str, pd.Series] = {}
    columns: list[str] = []
    for name in frame.columns:
        series = cast(pd.Series, frame[name])
        key = str(name)
        if series.dtype != object:
            stored[key] = series
            continue
        kind = _object_kind(series)
        if kind == "timestamp":
            stored[key] = _as_datetime(series)
            continue
        if kind == "plain":
            stored[key] = series
            continue
        stored[key] = cast(pd.Series, series.map(_json_cell))
        columns.append(key)
    return pd.DataFrame(stored, index=frame.index), columns


def _object_kind(series: pd.Series) -> str:
    """plain, timestamp, or json. A value pyarrow cannot store is json."""
    saw_timestamp = False
    saw_plain = False
    for value in series:
        if _missing(value):
            continue
        if isinstance(value, enum.Enum) or _is_asset(value):
            return "json"
        if _is_timestamp(value):
            saw_timestamp = True
            continue
        if _is_plain_scalar(value):
            saw_plain = True
            continue
        return "json"
    if saw_timestamp and saw_plain:
        return "json"
    if saw_timestamp:
        return "timestamp"
    return "plain"


def _as_datetime(series: pd.Series) -> pd.Series:
    aware = False
    for value in series:
        if _missing(value):
            continue
        tzinfo = getattr(value, "tzinfo", None)
        if tzinfo is not None:
            aware = True
            break
    return pd.to_datetime(series, utc=aware)


def _json_cell(value: object) -> str | None:
    if _missing(value):
        return None
    return json.dumps(_plain(value), ensure_ascii=False, allow_nan=True)


def _plain(value: object) -> object:
    """A JSON value. An Asset's sid is an int. A float NaN stays a float."""
    if value is None or value is pd.NA or value is pd.NaT:
        return None
    if isinstance(value, bool):
        return bool(value)
    if isinstance(value, enum.Enum):
        return _enum_value(value)
    if _is_asset(value):
        return int(cast(Any, value).sid)
    if isinstance(value, (pd.Timestamp, datetime, np.datetime64)):
        return _iso(value)
    if isinstance(value, date):
        return value.isoformat()
    if isinstance(value, np.bool_):
        return bool(value)
    if isinstance(value, (np.integer, int)):
        return int(value)
    if isinstance(value, (np.floating, float)):
        return float(value)
    if isinstance(value, str):
        return value
    if isinstance(value, dict):
        return _plain_dict(value)
    if isinstance(value, (list, tuple)):
        return [_plain(item) for item in value]
    raise TypeError(f"cannot store a {type(value).__name__} in a backtest result")


def _plain_dict(value: dict[object, object]) -> dict[str, object]:
    plain: dict[str, object] = {}
    asset_symbol: str | None = None
    instrument_id: str | None = None
    symbol_on_day: str | None = None
    for key, item in value.items():
        if not isinstance(key, str):
            raise TypeError(f"cannot store a result field named {key!r}")
        if _is_asset(item):
            asset = cast(Any, item)
            # symbol is the Asset's symbol in the bundle; for a renamed asset,
            # its current ticker, not the ticker on each day.
            plain["sid"] = int(asset.sid)
            asset_symbol = str(asset.symbol)
            instrument_id = _optional_text(getattr(asset, "instrument_id", None))
            symbol_on_day = _optional_text(getattr(asset, "symbol_on_day", None))
            continue
        plain[key] = _plain(item)
    if asset_symbol is not None:
        plain["symbol"] = asset_symbol
    if instrument_id is not None:
        plain["instrument_id"] = instrument_id
    if symbol_on_day is not None:
        plain["symbol_on_day"] = symbol_on_day
    return plain


def _optional_text(value: object) -> str | None:
    if value is None:
        return None
    text = str(value).strip()
    if text == "":
        return None
    return text


def _enum_value(value: enum.Enum) -> object:
    raw = value.value
    if isinstance(raw, bool):
        return bool(raw)
    if isinstance(raw, int):
        return int(raw)
    if isinstance(raw, str):
        return raw
    raise TypeError(f"cannot store a {type(value).__name__} in a backtest result")


def _is_asset(value: object) -> bool:
    sid = getattr(value, "sid", None)
    if isinstance(sid, bool) or not isinstance(sid, (int, np.integer)):
        return False
    return hasattr(value, "symbol")


def _iso(value: pd.Timestamp | datetime | np.datetime64) -> str:
    rendered = cast(Any, pd.Timestamp(value)).isoformat()
    if not isinstance(rendered, str):
        raise TypeError("cannot store NaT in a backtest result")
    return rendered


def _is_timestamp(value: object) -> bool:
    if value is pd.NaT:
        return False
    return isinstance(value, (pd.Timestamp, datetime, np.datetime64))


def _is_plain_scalar(value: object) -> bool:
    if isinstance(value, bool):
        return True
    if isinstance(value, (str, int, float)):
        return True
    return isinstance(value, (np.bool_, np.integer, np.floating))


def _missing(value: object) -> bool:
    if value is None or value is pd.NA or value is pd.NaT:
        return True
    if isinstance(value, (float, np.floating)):
        return math.isnan(float(value))
    return False


def _json_column_names(metadata: dict[bytes, bytes] | None, damaged: str) -> list[str]:
    if metadata is None or JSON_COLUMNS_KEY not in metadata:
        raise ResultError(damaged)
    try:
        loaded = json.loads(metadata[JSON_COLUMNS_KEY].decode("utf-8"))
    except (UnicodeDecodeError, json.JSONDecodeError):
        raise ResultError(damaged) from None
    if isinstance(loaded, list) and all(isinstance(name, str) for name in loaded):
        return loaded
    raise ResultError(damaged)


def _decode_json_columns(frame: pd.DataFrame, names: list[str], unreadable: str) -> pd.DataFrame:
    decoded = frame.copy()
    for name in names:
        if name not in decoded.columns:
            raise ResultError(unreadable)
        decoded[name] = decoded[name].map(lambda value: _decode_cell(value, unreadable))
    return decoded


class TickerWindow(TypedDict):
    """One half-open ticker window on a manifest sid."""

    symbol: str
    valid_from: str | date | None
    valid_to: str | date | None


class ManifestSid(TypedDict):
    """One bundle sid in an execution manifest."""

    instrument_id: str
    listing_id: int
    tickers: list[TickerWindow]


class ExecutionManifest(TypedDict):
    """The sid map stamp_result_identity reads."""

    sids: dict[int, ManifestSid]


class _Stamped:
    """An asset plus the identity stored beside symbol."""

    def __init__(self, sid: int, symbol: str, instrument_id: str, symbol_on_day: str) -> None:
        self.sid = sid
        self.symbol = symbol
        self.instrument_id = instrument_id
        self.symbol_on_day = symbol_on_day


def stamp_stored_result(frame: pd.DataFrame, execution_id: str, manifest: ExecutionManifest) -> pd.DataFrame:
    """Stamp identity from the manifest the broker sent with the result.

    A request with no manifest stops the upload. The frame is not written
    without instrument ids. Zipline does not read Postgres for this.
    """
    return stamp_result_identity(frame, manifest, execution_id)


def manifest_from_request(rows: list[Any], execution_id: str) -> ExecutionManifest:
    """The manifest on a get_result request.

    An empty execution id or an empty manifest is refused by name. A sid
    that appears twice is refused by name. Nothing is read from Postgres.
    """
    execution_id = execution_id.strip()
    if execution_id == "":
        raise ResultError("the result has no execution id, so it was not stored")
    if len(rows) == 0:
        raise ResultError(f"execution {execution_id}: the result request has no manifest, so the result was not stored")
    sids: dict[int, ManifestSid] = {}
    for row in rows:
        sid = _manifest_int(getattr(row, "sid", None), execution_id, "sid")
        if sid in sids:
            raise ResultError(
                f"execution {execution_id}: sid {sid} is in the manifest more than once, so the result was not stored"
            )
        tickers: list[TickerWindow] = []
        for window in getattr(row, "tickers", None) or []:
            symbol = getattr(window, "symbol", None)
            if symbol is None or symbol == "":
                continue
            valid_to = getattr(window, "valid_to", None)
            tickers.append(
                TickerWindow(
                    symbol=_manifest_text(symbol, execution_id, "ticker"),
                    valid_from=_manifest_bound(getattr(window, "valid_from", None), execution_id),
                    valid_to=None if valid_to is None or valid_to == "" else _manifest_bound(valid_to, execution_id),
                )
            )
        sids[sid] = ManifestSid(
            instrument_id=_manifest_text(getattr(row, "instrument_id", None), execution_id, "instrument id"),
            listing_id=_manifest_int(getattr(row, "listing_id", None), execution_id, "listing id"),
            tickers=tickers,
        )
    return ExecutionManifest(sids=sids)


def _manifest_int(value: object, execution_id: str, what: str) -> int:
    if isinstance(value, bool) or not isinstance(value, int):
        raise ResultError(
            f"execution {execution_id}: the manifest {what} is not a number, so the result was not stored"
        )
    return value


def _manifest_text(value: object, execution_id: str, what: str) -> str:
    if isinstance(value, str) and value != "":
        return value
    raise ResultError(f"execution {execution_id}: the manifest {what} is not text, so the result was not stored")


def _manifest_bound(value: object, execution_id: str) -> str | date | None:
    if value is None:
        return None
    if isinstance(value, str):
        if value == "":
            return None
        return value
    if isinstance(value, datetime):
        return value.date()
    if isinstance(value, date):
        return value
    raise ResultError(f"execution {execution_id}: a ticker window date is not a date, so the result was not stored")


def stamp_result_identity(frame: pd.DataFrame, manifest: ExecutionManifest, execution_id: str) -> pd.DataFrame:
    """Fill instrument_id and symbol_on_day on orders, transactions, and positions.

    symbol stays the value already stored, which is the bundle ticker.
    A sid the manifest does not have, or a session no ticker window covers,
    raises ResultError and names every such row. The caller's frame is not
    changed.
    """
    sids = manifest["sids"]
    stamped = frame.copy()
    causes: list[str] = []
    for column in ("orders", "transactions", "positions"):
        if column not in stamped.columns:
            continue
        values: list[object] = []
        for label, cell in stamped[column].items():
            day = _row_day(label)
            values.append(_stamp_cell(cell, sids, day, causes))
        stamped[column] = values
    if causes:
        raise ResultError(f"execution {execution_id}: " + "; ".join(causes))
    return stamped


def _row_day(label: object) -> date:
    if isinstance(label, pd.Timestamp):
        stamp = label
    elif isinstance(label, datetime):
        stamp = pd.Timestamp(label)
    elif isinstance(label, date):
        return label
    elif isinstance(label, str):
        stamp = pd.Timestamp(label)
    else:
        raise ResultError(f"a result row date is {type(label).__name__}, so the result was not stored")
    if stamp.tzinfo is not None:
        stamp = stamp.tz_convert("UTC")
    if bool(pd.isna(stamp)):
        raise ResultError("a result row has no date, so the result was not stored")
    day = stamp.date()
    if not isinstance(day, date):
        raise ResultError("a result row has no date, so the result was not stored")
    return day


def _stamp_cell(cell: object, sids: dict[int, ManifestSid], day: date, causes: list[str]) -> object:
    if cell is None or (isinstance(cell, float) and math.isnan(cell)):
        return cell
    if isinstance(cell, list):
        return [_stamp_cell(item, sids, day, causes) for item in cell]
    if isinstance(cell, dict):
        return _stamp_dict(cell, sids, day, causes)
    if _is_asset(cell):
        return _stamp_asset(cell, sids, day, causes)
    return cell


def _stamp_dict(
    value: dict[object, object], sids: dict[int, ManifestSid], day: date, causes: list[str]
) -> dict[object, object]:
    out = {key: _stamp_cell(item, sids, day, causes) for key, item in value.items()}
    sid = out.get("sid")
    if isinstance(sid, bool) or not isinstance(sid, int):
        return out
    row = sids.get(sid)
    if row is None:
        causes.append(f"sid {sid} has no manifest row")
        return out
    instrument_id = row["instrument_id"]
    on_day = _ticker_on(row, day, sid, causes)
    stored = out.get("instrument_id")
    if isinstance(stored, str) and stored != "" and stored != instrument_id:
        causes.append(f"sid {sid} instrument {stored} does not match manifest {instrument_id}")
        return out
    symbol = out.get("symbol")
    if isinstance(symbol, str) and not _window_has(row, symbol):
        causes.append(f"sid {sid} symbol {symbol} is not in the manifest")
        return out
    out["instrument_id"] = instrument_id
    out["symbol_on_day"] = on_day
    out["listing_id"] = row["listing_id"]
    return out


def _stamp_asset(asset: object, sids: dict[int, ManifestSid], day: date, causes: list[str]) -> _Stamped:
    sid = int(cast(Any, asset).sid)
    symbol = str(cast(Any, asset).symbol)
    row = sids.get(sid)
    if row is None:
        causes.append(f"sid {sid} has no manifest row")
        return _Stamped(sid, symbol, "", "")
    instrument_id = row["instrument_id"]
    on_day = _ticker_on(row, day, sid, causes)
    if not _window_has(row, symbol):
        causes.append(f"sid {sid} symbol {symbol} is not in the manifest")
    return _Stamped(sid, symbol, instrument_id, on_day)


def _window_has(row: ManifestSid, symbol: str) -> bool:
    return any(window["symbol"] == symbol for window in row["tickers"])


def _ticker_on(row: ManifestSid, day: date, sid: int, causes: list[str]) -> str:
    hits = [window["symbol"] for window in row["tickers"] if _covers(window, day) and window["symbol"] != ""]
    if len(hits) == 1:
        return hits[0]
    if len(hits) == 0:
        causes.append(f"sid {sid} has no ticker on {day.isoformat()}")
    else:
        causes.append(f"sid {sid} has more than one ticker on {day.isoformat()}")
    return ""


def _covers(window: TickerWindow, day: date) -> bool:
    start = _window_date(window["valid_from"])
    end = _window_date(window["valid_to"])
    if start is None or day < start:
        return False
    return end is None or day < end


def _window_date(value: str | date | None) -> date | None:
    if value is None:
        return None
    if isinstance(value, str):
        if value == "":
            return None
        stamp = pd.Timestamp(value)
    elif isinstance(value, datetime):
        stamp = pd.Timestamp(value)
    else:
        return value
    if bool(pd.isna(stamp)):
        return None
    day = stamp.date()
    if not isinstance(day, date):
        raise ResultError("a ticker window date is not a date, so the result was not stored")
    return day


def _decode_cell(value: object, unreadable: str) -> object:
    if _missing(value):
        return None
    if not isinstance(value, str):
        raise ResultError(unreadable)
    try:
        return json.loads(value)
    except json.JSONDecodeError:
        raise ResultError(unreadable) from None
