"""Inspect or age a backtest bundle inside the Zipline pod.

The Kind demo pipes this file to `python -` in the Zipline pod, which has
Zipline, the foreverbull client, and the Minio credentials. It is not a
pytest module.

    python - stale <backtest>              rewrite the newest ingest the
                                           way the pre-alignment ingester
                                           left it and store it as that
                                           backtest's ingestion object
    python - state <backtest>              print the ingest count, the
                                           newest ingest's version, and
                                           whether its asset dates are
                                           misaligned, as JSON
    python - run <backtest> <execution>    print the execution's stored
                                           result, bundle bars, dividends
                                           and XNYS sessions as JSON
"""

import json
import math
import os
import shutil
import sqlite3
import sys
import tarfile

from contextlib import closing
from pathlib import Path

import pandas as pd

from sqlalchemy import text
from zipline.data import bundles
from zipline.finance.order import ORDER_STATUS
from zipline.utils.calendar_utils import get_calendar
from zipline.utils.paths import data_path


# The image copies foreverbull_zipline to /app and runs it from there; the
# import must not depend on the working directory kubectl exec starts in.
sys.path.insert(0, "/app")

from foreverbull.broker.storage import Storage
from foreverbull.exceptions import ResultError
from foreverbull.exceptions import StoredResultFormatError
from foreverbull_zipline.data_bundles.bundle_alignment import BUNDLE_VERSION_MARKER
from foreverbull_zipline.data_bundles.bundle_alignment import bundle_dates_misaligned
from foreverbull_zipline.data_bundles.bundle_alignment import bundle_version
from foreverbull_zipline.data_bundles.bundle_alignment import latest_ingest_dir
from foreverbull_zipline.database import get_engine
from foreverbull_zipline.result_frame import frame_from_parquet


# The stored order status is the enum's int. The checks want the name.
_ORDER_STATUS_NAMES = {int(status): status.name for status in ORDER_STATUS}


# internal/storage: storage.IngestionsBucket. A run downloads the object
# stored under the backtest id.
INGESTIONS_BUCKET = "ingestions"
# internal/storage: storage.ResultsBucket. The object name is the execution id.
RESULTS_BUCKET = "results"
_BAR_SYMBOLS = ("AAPL", "MSFT", "SPY")
_SESSION_START = "2020-12-31"
_SESSION_END = "2021-03-31"
# The old ingester kept Yahoo's 09:30 ET (14:30 UTC) bar stamps as the
# asset dates instead of the midnight session label.
SESSION_OPEN_NS = (14 * 60 + 30) * 60 * 1_000_000_000
STALE_DATE_COLUMNS = {
    "equities": ("start_date", "end_date", "auto_close_date"),
    "equity_symbol_mappings": ("start_date", "end_date"),
}


def ingest_dirs(backtest: str) -> list[Path]:
    bundle_dir = Path(data_path([backtest]))
    if not bundle_dir.is_dir():
        return []
    return sorted(entry for entry in bundle_dir.iterdir() if entry.is_dir() and not entry.name.startswith("."))


def make_stale(backtest: str) -> None:
    newest = latest_ingest_dir(backtest)
    if newest is None:
        sys.exit(f"backtest {backtest!r} has no ingest in this pod")
    # Only the aged ingest may stay, or the rebuild check reads a newer one.
    for ingest in ingest_dirs(backtest):
        if ingest != newest:
            shutil.rmtree(ingest)
    (newest / BUNDLE_VERSION_MARKER).unlink(missing_ok=True)
    db_paths = sorted(newest.glob("assets-*.sqlite"))
    if not db_paths:
        sys.exit(f"backtest {backtest!r} has no asset database in {newest}")
    with closing(sqlite3.connect(db_paths[0])) as connection:
        for table, columns in STALE_DATE_COLUMNS.items():
            for column in columns:
                # Dates before 1970 are Zipline's no-date sentinel, not a session.
                connection.execute(
                    f"UPDATE {table} SET {column} = {column} + ? WHERE {column} > 0",
                    (SESSION_OPEN_NS,),
                )
        connection.commit()
    if not bundle_dates_misaligned(backtest):
        sys.exit(f"backtest {backtest!r} still reads as session aligned after aging")
    archive = f"/tmp/{backtest}-stale.tar.gz"
    with tarfile.open(archive, "w:gz") as tar:
        tar.add(data_path([backtest]), arcname=backtest)
    Storage.from_environment().upload_object(INGESTIONS_BUCKET, ingestion_key(backtest), archive)


def ingestion_key(backtest: str) -> str:
    """The object key a run downloads, which is the backtest id."""
    database_url = os.environ.get("DATABASE_URL")
    if not database_url:
        sys.exit("DATABASE_URL is not set")
    db = get_engine(database_url)
    with db.connect() as connection:
        row = connection.execute(text("SELECT id FROM backtest WHERE name = :name"), {"name": backtest}).first()
    if row is None or not str(row[0]).strip():
        sys.exit(f"backtest {backtest!r} has no id")
    return str(row[0]).strip()


def print_state(backtest: str) -> None:
    state = {
        "ingests": len(ingest_dirs(backtest)),
        "version": bundle_version(backtest),
        "misaligned": bundle_dates_misaligned(backtest),
    }
    print(json.dumps(state))


def _safe_error(exc: BaseException) -> str:
    """An error string with credential values removed."""
    text_value = f"{type(exc).__name__}: {exc}"
    for name in ("DATABASE_URL", "POSTGRES_PASSWORD", "STORAGE_SECRET_KEY", "STORAGE_ACCESS_KEY"):
        secret = os.environ.get(name) or ""
        if secret:
            text_value = text_value.replace(secret, name)
    return text_value


def _day(value) -> str:
    stamp = pd.Timestamp(value)
    if stamp.tzinfo is not None:
        stamp = stamp.tz_convert("UTC").tz_localize(None)
    return stamp.normalize().strftime("%Y-%m-%d")


def _num(value):
    if value is None:
        return None
    try:
        number = float(value)
    except (TypeError, ValueError):
        sys.exit(f"bar value {value!r} is not a number")
    if math.isnan(number) or math.isinf(number):
        return None
    return number


def _has(obj, name: str) -> bool:
    if isinstance(obj, dict):
        return name in obj
    return hasattr(obj, name)


def _get(obj, name: str):
    if not _has(obj, name):
        sys.exit(f"{type(obj).__name__} has no {name}")
    if isinstance(obj, dict):
        return obj[name]
    return getattr(obj, name)


def _record_sid(item: dict) -> int:
    if not isinstance(item, dict) or "sid" not in item:
        sys.exit("result record has no sid")
    sid = item["sid"]
    if isinstance(sid, bool) or not isinstance(sid, int):
        sys.exit(f"result sid is {type(sid).__name__}, want an int")
    return sid


def _record_symbol(item: dict) -> str:
    if not isinstance(item, dict) or "symbol" not in item:
        sys.exit("result record has no symbol")
    symbol = item["symbol"]
    if not isinstance(symbol, str) or not symbol:
        sys.exit(f"result symbol is {type(symbol).__name__}, want a str")
    return symbol


def _cell_list(value) -> list:
    if value is None:
        return []
    if isinstance(value, float) and math.isnan(value):
        return []
    if isinstance(value, list):
        return value
    sys.exit(f"result cell is {type(value).__name__}, want a list")


def _created(order):
    if _has(order, "created"):
        return _get(order, "created")
    return _get(order, "created_dt")


def _status(order) -> str:
    status = _get(order, "status")
    if isinstance(status, bool):
        sys.exit(f"order status {status!r} is not an order status")
    if isinstance(status, int):
        name = _ORDER_STATUS_NAMES.get(status)
        if name is None:
            sys.exit(f"order status {status} is not an order status")
        return name
    enum_name = getattr(status, "name", None)
    if isinstance(enum_name, str) and enum_name:
        return enum_name
    if isinstance(status, str) and status:
        return status
    sys.exit(f"order status {status!r} is not an order status")


def _sessions() -> list:
    calendar = get_calendar("XNYS")
    index = calendar.sessions_in_range(pd.Timestamp(_SESSION_START), pd.Timestamp(_SESSION_END))
    if len(index) == 0:
        sys.exit(f"XNYS has no sessions from {_SESSION_START} to {_SESSION_END}")
    return list(index)


def _load_bundle(backtest: str):
    # Same registration as a run: the ingest is already on disk.
    bundles.register(backtest, None, calendar_name="XNYS")
    return bundles.load(backtest, os.environ, None)


def _bundle_bars(bundle, sessions: list, symbol: str) -> list[dict]:
    try:
        asset = bundle.asset_finder.lookup_symbol(symbol, as_of_date=None)
    except Exception as exc:
        sys.exit(f"bundle has no {symbol}: {_safe_error(exc)}")
    reader = bundle.equity_daily_bar_reader
    bundle_sessions = pd.DatetimeIndex(reader.sessions)
    first = max(sessions[0], bundle_sessions[0])
    last = min(sessions[-1], bundle_sessions[-1])
    by_day: dict[str, tuple] = {}
    if first <= last:
        opens, closes, volumes = reader.load_raw_arrays(["open", "close", "volume"], first, last, [asset])
        covered = bundle_sessions[(bundle_sessions >= first) & (bundle_sessions <= last)]
        if len(covered) != len(opens):
            sys.exit(f"{symbol} bar count {len(opens)} is not the {len(covered)} sessions")
        for index, stamp in enumerate(covered):
            by_day[_day(stamp)] = (
                _num(opens[index, 0]),
                _num(closes[index, 0]),
                _num(volumes[index, 0]),
            )
    rows = []
    for session in sessions:
        day = _day(session)
        open_, close, volume = by_day.get(day, (None, None, None))
        rows.append({"symbol": symbol, "session": day, "open": open_, "close": close, "volume": volume})
    return rows


def _dividends(bundle, sessions: list) -> list[dict]:
    fetched = bundle.adjustment_reader.conn.execute(
        "SELECT sid, ex_date, amount FROM dividend_payouts"
    ).fetchall()
    first = _day(sessions[0])
    last = _day(sessions[-1])
    rows = []
    for sid, ex_date, amount in fetched:
        day = _day(pd.Timestamp(int(ex_date), unit="s"))
        if day < first or day > last:
            continue
        try:
            symbol = str(bundle.asset_finder.retrieve_asset(int(sid)).symbol)
        except Exception as exc:
            sys.exit(f"dividend sid {int(sid)} has no asset: {_safe_error(exc)}")
        rows.append({"sid": int(sid), "symbol": symbol, "ex_date": day, "amount": float(amount)})
    rows.sort(key=lambda row: (row["ex_date"], row["sid"]))
    return rows


def _worker_closes() -> tuple[list[dict], str | None]:
    """The postgres close the worker is sent. A failure is reported, not hidden."""
    if not (os.environ.get("DATABASE_URL") or "").strip():
        return [], "DATABASE_URL is not set"
    try:
        database = get_engine(os.environ["DATABASE_URL"])
        with database.connect() as connection:
            fetched = connection.execute(
                text(
                    """
                    SELECT symbol, time, close::float8
                    FROM ohlc
                    WHERE provider = 'yahoo'
                      AND symbol IN ('AAPL', 'MSFT', 'SPY')
                      AND time >= CAST('2020-12-31' AS timestamp)
                      AND time < CAST('2021-04-01' AS timestamp)
                    ORDER BY symbol, time
                    """
                )
            ).fetchall()
    except Exception as exc:
        return [], _safe_error(exc)
    rows = []
    for symbol, stamp, close in fetched:
        rows.append({"symbol": str(symbol), "session": _day(stamp), "close": float(close)})
    return rows, None


def _result_frame(execution_id: str) -> pd.DataFrame:
    local = f"/tmp/foreverbull-result-{execution_id}.parquet"
    try:
        Storage.from_environment().download_object(RESULTS_BUCKET, execution_id, local)
    except Exception as exc:
        sys.exit(
            f"couldn't read results object {execution_id} through Storage.from_environment: {_safe_error(exc)}"
        )
    try:
        return frame_from_parquet(Path(local).read_bytes(), execution_id)
    except (StoredResultFormatError, ResultError) as exc:
        sys.exit(str(exc))


def _transactions(frame: pd.DataFrame) -> list[dict]:
    if "transactions" not in frame.columns:
        sys.exit(f"result has no transactions column: {list(frame.columns)}")
    rows = []
    for row_index in frame.index:
        for item in _cell_list(frame.at[row_index, "transactions"]):
            rows.append(
                {
                    "amount": int(_get(item, "amount")),
                    "dt": _day(_get(item, "dt")),
                    "price": float(_get(item, "price")),
                    "order_id": str(_get(item, "order_id")),
                    "sid": _record_sid(item),
                    "symbol": _record_symbol(item),
                }
            )
    return rows


def _orders(frame: pd.DataFrame) -> list[dict]:
    if "orders" not in frame.columns:
        sys.exit(f"result has no orders column: {list(frame.columns)}")
    first_created: dict[str, str] = {}
    latest = {}
    for row_index in frame.index:
        for item in _cell_list(frame.at[row_index, "orders"]):
            order_id = str(_get(item, "id"))
            if order_id not in first_created:
                first_created[order_id] = _day(_created(item))
            latest[order_id] = item
    rows = []
    for order_id, item in latest.items():
        rows.append(
            {
                "id": order_id,
                "created": first_created[order_id],
                "dt": _day(_get(item, "dt")),
                "amount": int(_get(item, "amount")),
                "filled": int(_get(item, "filled")),
                "commission": float(_get(item, "commission")),
                "status": _status(item),
                "sid": _record_sid(item),
                "symbol": _record_symbol(item),
            }
        )
    rows.sort(key=lambda row: (row["created"], row["id"]))
    return rows


def print_run(backtest: str, execution_id: str) -> None:
    if not execution_id.strip():
        sys.exit("execution id is empty")
    frame = _result_frame(execution_id)
    sessions = _sessions()
    bundle = _load_bundle(backtest)
    bars: list[dict] = []
    for symbol in _BAR_SYMBOLS:
        bars.extend(_bundle_bars(bundle, sessions, symbol))
    worker_closes, worker_error = _worker_closes()
    try:
        spy = bundle.asset_finder.lookup_symbol("SPY", as_of_date=None)
    except Exception as exc:
        sys.exit(f"bundle has no SPY: {_safe_error(exc)}")
    payload = {
        "results_object": "Storage.from_environment",
        "spy_start_date": _day(spy.start_date),
        "transactions": _transactions(frame),
        "orders": _orders(frame),
        "bars": bars,
        "worker_closes": worker_closes,
        "worker_closes_error": worker_error,
        "dividends": _dividends(bundle, sessions),
        "sessions": [_day(session) for session in sessions],
    }
    print(json.dumps(payload))


def main(argv: list[str]) -> None:
    if len(argv) < 3:
        sys.exit("usage: python - stale|state <backtest> | python - run <backtest> <execution>")
    action = argv[1]
    if action == "stale":
        if len(argv) != 3:
            sys.exit("usage: python - stale <backtest>")
        make_stale(argv[2])
    elif action == "state":
        if len(argv) != 3:
            sys.exit("usage: python - state <backtest>")
        print_state(argv[2])
    elif action == "run":
        if len(argv) != 4:
            sys.exit("usage: python - run <backtest> <execution>")
        print_run(argv[2], argv[3])
    else:
        sys.exit(f"unknown action {action!r}: use stale, state or run")


main(sys.argv)
