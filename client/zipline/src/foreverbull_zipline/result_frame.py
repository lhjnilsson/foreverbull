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
    for key, item in value.items():
        if not isinstance(key, str):
            raise TypeError(f"cannot store a result field named {key!r}")
        if _is_asset(item):
            asset = cast(Any, item)
            # symbol is the Asset's symbol in the bundle; for a renamed asset,
            # its current ticker, not the ticker on each day.
            plain["sid"] = int(asset.sid)
            asset_symbol = str(asset.symbol)
            continue
        plain[key] = _plain(item)
    if asset_symbol is not None:
        plain["symbol"] = asset_symbol
    return plain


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


def _decode_cell(value: object, unreadable: str) -> object:
    if _missing(value):
        return None
    if not isinstance(value, str):
        raise ResultError(unreadable)
    try:
        return json.loads(value)
    except json.JSONDecodeError:
        raise ResultError(unreadable) from None
