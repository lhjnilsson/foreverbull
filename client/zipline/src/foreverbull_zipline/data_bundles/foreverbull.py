import logging
import os

from collections.abc import Iterable
from collections.abc import Iterator
from dataclasses import dataclass
from datetime import date
from datetime import timedelta
from math import isnan
from typing import Any
from typing import cast

import numpy as np
import pandas as pd

from pandas import read_sql_query
from sqlalchemy import bindparam
from sqlalchemy import text
from sqlalchemy.exc import SQLAlchemyError
from zipline.utils.calendar_utils import get_calendar
from zipline.utils.cli import maybe_show_progress

from foreverbull.broker.utils import describe_exception
from foreverbull.models.finance import ohlc_provider
from foreverbull.pb import pb_utils
from foreverbull.pb.foreverbull.backtest.v1 import backtest_pb
from foreverbull_zipline.data_bundles.dividends import CORPORATE_ACTION_COLUMNS
from foreverbull_zipline.data_bundles.dividends import DIVIDEND_COLUMNS
from foreverbull_zipline.data_bundles.dividends import BundleDividends
from foreverbull_zipline.data_bundles.dividends import DividendProblem
from foreverbull_zipline.data_bundles.dividends import SidBars
from foreverbull_zipline.data_bundles.dividends import books_cash_dividends
from foreverbull_zipline.data_bundles.dividends import build_bundle_dividends
from foreverbull_zipline.data_bundles.dividends import corporate_action_problems
from foreverbull_zipline.data_bundles.dividends import dividend_problems_line
from foreverbull_zipline.data_bundles.dividends import empty_dividends
from foreverbull_zipline.data_bundles.dividends import no_corporate_actions
from foreverbull_zipline.data_bundles.dividends import stooq_cash_dividends_line
from foreverbull_zipline.data_bundles.dividends import write_foreign_dividends
from foreverbull_zipline.database import get_engine
from foreverbull_zipline.errors import PlainSentence
from foreverbull_zipline.warning_filters import install_warning_filters


# Installed again here so a direct import of this module, after the package
# init, still has the narrow filter and not a process-wide ignore.
install_warning_filters()

_logger = logging.getLogger(__name__)


@dataclass(frozen=True)
class AliasSpec:
    symbol: str
    from_date: date | None = None
    to_date: date | None = None
    exchange: str | None = None


# The exchange written before a listing recorded a venue. It is used only
# when the listing stores none.
_LISTING_EXCHANGE_FALLBACK = "NASDAQ"


def listing_exchange(stored: str | None) -> str:
    """The venue written on a Zipline equity.

    A stored listing exchange is used as it is. When none is stored, the
    equity keeps the exchange the bundle used before venues were recorded.
    """
    if stored is None:
        return _LISTING_EXCHANGE_FALLBACK
    text = stored.strip()
    if not text:
        return _LISTING_EXCHANGE_FALLBACK
    return text


def _table_exists(engine, name: str) -> bool:
    """True when name is a table in the current schema."""
    query = text(
        """SELECT 1
             FROM information_schema.tables
            WHERE table_schema = current_schema()
              AND table_name = :name"""
    )
    with engine.connect() as conn:
        return conn.execute(query, {"name": name}).first() is not None


def _venues_on(rows, isin: str, on: date | None) -> list[str]:
    """Venues of isin that cover on. The caller refuses more than one."""
    matches: list[str] = []
    for row in rows:
        if str(row.isin) != isin:
            continue
        mic = "" if _missing_date(getattr(row, "mic", None)) else str(row.mic).strip()
        if not mic:
            continue
        start = _as_date(getattr(row, "valid_from", None))
        end = _as_date(getattr(row, "valid_to", None))
        if on is not None and start is not None and on < start:
            continue
        if on is not None and end is not None and on >= end:
            continue
        if mic not in matches:
            matches.append(mic)
    return matches


def _exchange_on(rows, isin: str, on: date | None) -> str | None:
    """The venue of isin on on, when exactly one venue is stored."""
    matches = _venues_on(rows, isin, on)
    if len(matches) == 1:
        return matches[0]
    return None


@dataclass(frozen=True)
class InstrumentGroup:
    """One Zipline sid. FB then META is one group; the final drop sets member_to.

    instrument_id is empty for a ticker with no ISIN, which keeps its own series.
    """

    aliases: tuple[AliasSpec, ...]
    member_to: date | None = None
    instrument_id: str = ""


def group_label(group: InstrumentGroup) -> str:
    """The group's latest ticker, with its earlier ones: "META (earlier FB)"."""
    ordered = sorted(group.aliases, key=lambda alias: alias.from_date or date.min)
    latest = ordered[-1].symbol
    earlier = [symbol for symbol in dict.fromkeys(alias.symbol for alias in reversed(ordered)) if symbol != latest]
    return f"{latest} (earlier {', '.join(earlier)})" if earlier else latest


def no_stored_prices_line(
    backtest: str,
    groups: list[InstrumentGroup],
    first,
    last,
    gaps: dict[str, list[pd.Timestamp]] | None = None,
) -> str:
    """Ingest's failure when one or more sids have no stored bars at all.

    One group fits one sentence; two or more get a line each under the
    lead, in ingest order. Tickers with missing sessions found in the same
    read get a line each after them, so one error names every cause.
    """
    gaps = gaps or {}
    span = f"between {first:%Y-%m-%d} and {last:%Y-%m-%d}"
    saved = "The backtest wasn't saved."
    if gaps:
        lines = [
            f"Couldn't load data for backtest '{backtest}': {len(groups) + len(gaps)} symbols are missing prices. {saved}"
        ]
        lines.extend(f"  {group_label(group)}: no prices {span}." for group in groups)
        lines.extend(
            f"  {symbol}: no prices on {', '.join(f'{day:%Y-%m-%d}' for day in days)}." for symbol, days in gaps.items()
        )
        lines.append(
            "Try another provider with --provider, or change the backtest dates, then run `fbull backtest create` again."
        )
        return "\n".join(lines)
    next_step = "Try another provider with --provider, then run `fbull backtest create` again."
    if len(groups) == 1:
        return (
            f"Couldn't load data for backtest '{backtest}': there are no stored prices for "
            f"{group_label(groups[0])} {span}. {saved} {next_step}"
        )
    lines = [f"Couldn't load data for backtest '{backtest}': {len(groups)} symbols have no stored prices. {saved}"]
    lines.extend(f"  {group_label(group)}: no prices {span}." for group in groups)
    lines.append(next_step)
    return "\n".join(lines)


def symbol_event_where(use_id: bool, backtest_id: str, name: str) -> tuple[str, dict[str, str]]:
    """The predicate that selects one backtest's symbol events.

    use_id is true when the table is keyed by backtest id. The name is not
    a substitute then: two owners can share it. A missing id fails the read.
    """
    if use_id:
        key = backtest_id.strip()
        if not key:
            raise PlainSentence(listings_unread_line(name))
        return "backtest_id = :key", {"key": key}
    return "backtest_name = :key", {"key": name}


def _symbol_events_use_id(engine) -> bool:
    """True when backtest_symbol_event is keyed by backtest id."""
    query = text(
        """SELECT 1
             FROM information_schema.columns
            WHERE table_schema = current_schema()
              AND table_name = 'backtest_symbol_event'
              AND column_name = 'backtest_id'"""
    )
    with engine.connect() as conn:
        return conn.execute(query).first() is not None


def several_exchanges_line(backtest: str, clashes: list[tuple[str, str, date | None]]) -> str:
    """Ingest's failure when one ISIN is listed on more than one exchange.

    clashes are (symbol, isin, day). A missing day omits " on <date>".
    One clash is one sentence. Two or more are a line each, sorted by symbol.
    """
    ordered = sorted(clashes, key=lambda item: item[0])
    saved = "The backtest wasn't saved."
    report = "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
    if len(ordered) == 1:
        symbol, isin, on = ordered[0]
        where = "" if on is None else f" on {on.isoformat()}"
        return (
            f"Couldn't load data for backtest '{backtest}': foreverbull lists {symbol} ({isin}) "
            f"on more than one exchange{where}, so it can't tell which one to use. {saved} {report}"
        )
    lead = (
        f"Couldn't load data for backtest '{backtest}': foreverbull lists {len(ordered)} symbols "
        f"on more than one exchange, so it can't tell which one to use. {saved}"
    )
    lines = [lead]
    for symbol, isin, on in ordered:
        name = f"{symbol} ({isin})"
        if on is not None:
            name = f"{name} on {on.isoformat()}"
        lines.append(f"  {name}")
    lines.append(report)
    return "\n".join(lines)


def listings_unread_line(backtest: str) -> str:
    """Ingest's failure when listing and delisting evidence can't be read."""
    return (
        f"Couldn't load data for backtest '{backtest}': foreverbull couldn't read "
        "which symbols were listed or delisted. The backtest wasn't saved. "
        "Run `fbenv status` to check that the environment is running, then run `fbull backtest create` again."
    )


def ticker_history_line(backtest: str) -> str:
    """Ingest's failure when the record of ticker changes can't be read."""
    return (
        f"Couldn't load data for backtest '{backtest}': foreverbull couldn't read its record of ticker changes, "
        "so renamed symbols can't be followed. The backtest wasn't saved. "
        "Run `fbenv status` to check that the environment is running, then run `fbull backtest create` again."
    )


def membership_auto_close_date(
    end_date,
    *,
    newest_member_end,
    bundle_end,
    delisted: bool = False,
):
    """When Zipline closes a held position in this sid at its last close.

    A confirmed delisting whose last bar is before the newest bar of any
    member auto-closes the day after that bar. A membership drop is not an
    auto_close_date: foreverbull closes those positions itself when
    auto_close_on_universe_drop is on. Without a delisting the sid closes
    the day after the bundle ends, so a provider gap does not sell it.
    A rename does not auto-close the sid.
    """
    last_bar = cast(pd.Timestamp, pd.Timestamp(end_date))
    if delisted and last_bar < cast(pd.Timestamp, pd.Timestamp(newest_member_end)):
        return last_bar + pd.Timedelta(days=1)
    return pd.Timestamp(bundle_end) + pd.Timedelta(days=1)


def bundle_provider(backtest: backtest_pb.Backtest) -> str:
    """Bar provider for a bundle. The backtest field wins. Otherwise OHLC_PROVIDER, else DEFAULT_PROVIDER (yahoo)."""
    named = (getattr(backtest, "provider", "") or "").strip().lower()
    if named:
        return named
    return ohlc_provider()


def ingest_symbols(backtest: backtest_pb.Backtest) -> list[str]:
    symbols = {asset.symbol for period in backtest.periods for asset in period.assets if asset.enabled and asset.symbol}
    if backtest.benchmark:
        symbols.add(backtest.benchmark)
    return sorted(symbols)


def group_symbols_by_instrument(
    symbols: Iterable[str],
    aliases: pd.DataFrame | None,
) -> list[InstrumentGroup]:
    """Collapse ticker aliases of one instrument_id into one sid.

    Unknown symbols stay solo. A frame of aliases without instrument_id
    is refused: membership is not grouped by ISIN.
    """
    wanted = list(dict.fromkeys(symbol for symbol in symbols if symbol))
    if aliases is None or aliases.empty:
        return [InstrumentGroup(aliases=(AliasSpec(symbol=symbol),)) for symbol in wanted]

    by_key: dict[str, list[AliasSpec]] = {}
    drops: dict[str, list[date | None]] = {}
    symbol_key: dict[str, str] = {}
    # itertuples is typed as a plain tuple; the names are the query columns.
    # A row is one ticker of an instrument in one membership interval, so a
    # member that was dropped and re-added lists each ticker once per interval.
    if "instrument_id" not in aliases.columns:
        raise ValueError("alias rows have no instrument_id")
    for row in cast(Iterable[Any], aliases.itertuples(index=False)):
        key = _group_key(row)
        symbol = str(row.symbol)
        from_date = _as_date(getattr(row, "from_date", None))
        to_date = _as_date(getattr(row, "to_date", None))
        alias = AliasSpec(symbol=symbol, from_date=from_date, to_date=to_date, exchange=_row_text(row, "exchange"))
        if alias not in by_key.setdefault(key, []):
            by_key[key].append(alias)
        drops.setdefault(key, []).append(_as_date(getattr(row, "member_to", None)))
        # A ticker can move from one instrument to another. The last row
        # selects which group a bare symbol joins. Both groups keep the alias.
        symbol_key[symbol] = key

    groups: list[InstrumentGroup] = []
    seen: set[str] = set()
    for symbol in wanted:
        key = symbol_key.get(symbol)
        if key is None:
            groups.append(InstrumentGroup(aliases=(AliasSpec(symbol=symbol),)))
            continue
        if key in seen:
            continue
        seen.add(key)
        groups.append(
            InstrumentGroup(
                aliases=tuple(by_key[key]),
                member_to=final_drop(drops[key]),
                instrument_id=key,
            )
        )
    return groups


def _group_key(row) -> str:
    """The instrument a membership row belongs to."""
    raw = getattr(row, "instrument_id", None)
    if _missing_date(raw):
        raise ValueError(f"{row.symbol} has no instrument_id")
    text = str(raw).strip()
    if text == "" or text == "None":
        raise ValueError(f"{row.symbol} has no instrument_id")
    return text


def final_drop(drops: list[date | None]) -> date | None:
    """The end of a member's final membership interval, None while still a member.

    Intervals of one ISIN do not overlap, so the final one is the open one,
    else the one that ends last. This is not an auto-close date. A drop
    closes the position only when foreverbull does, on that session.
    """
    if any(dropped is None for dropped in drops):
        return None
    return max(cast(list[date], drops))


def _row_text(row, name: str) -> str | None:
    """A text column, or None when the column or the value is missing."""
    if not hasattr(row, name):
        return None
    raw = getattr(row, name)
    if _missing_date(raw):
        return None
    text = str(raw).strip()
    if not text:
        return None
    return text


def _missing_date(value) -> bool:
    """True for SQL NULL and NaT. A bad string is not missing."""
    if value is None or value is pd.NaT:
        return True
    if isinstance(value, str):
        return False
    if isinstance(value, float) and isnan(value):
        return True
    try:
        missing = pd.isna(value)
    except (TypeError, ValueError):
        return False
    return isinstance(missing, (bool, np.bool_)) and bool(missing)


def _as_date(value) -> date | None:
    """A date, or None for SQL NULL and NaT.

    None is an open alias or a member that has not been dropped. An
    unparseable value is not that: it raises and names the value, so a bad
    drop date cannot keep the name in the universe.
    """
    if _missing_date(value):
        return None
    if type(value) is date:
        return value
    try:
        parsed = pd.to_datetime(value, errors="coerce")
    except (ValueError, OverflowError) as exc:
        raise ValueError(f"unparseable date {value!r}") from exc
    if not isinstance(parsed, pd.Timestamp) or pd.isna(parsed):
        raise ValueError(f"unparseable date {value!r}")
    return date(int(parsed.year), int(parsed.month), int(parsed.day))


def alias_windows(aliases: tuple[AliasSpec, ...], from_date: date, to_date: date) -> list[tuple[AliasSpec, date, date]]:
    """Each alias's dates inside the backtest, from asset_symbol.

    asset_symbol.to_date is exclusive. The first alias reaches back to the
    backtest start and the last one forward to its end, so an ISIN keeps
    the bars it had before its ticker history was known.
    """
    ordered = sorted(aliases, key=lambda alias: alias.from_date or date.min)
    windows: list[tuple[AliasSpec, date, date]] = []
    for position, alias in enumerate(ordered):
        start = from_date if position == 0 or alias.from_date is None else max(alias.from_date, from_date)
        end = to_date
        if position < len(ordered) - 1 and alias.to_date is not None:
            end = min(alias.to_date - timedelta(days=1), to_date)
        if start <= end:
            windows.append((alias, start, end))
    return windows


class DuplicateDay(PlainSentence):
    """A provider sent two prices for one ticker on one day."""


def repeated_price_day(frame: pd.DataFrame, symbol: str) -> None:
    """Fail when one ticker has two rows on one day. Neither row is kept."""
    if frame.empty or not frame.index.has_duplicates:
        return
    duplicated = frame.index[frame.index.duplicated()].to_numpy()
    day = cast(date, pd.Timestamp(str(duplicated[0])).date())
    raise DuplicateDay(f"{symbol} has two prices on {day.isoformat()}")


# A sid that owns an old ticker after its window. It has no bars, so a
# lookup of that ticker after the window does not return the continuing sid.
# Zipline extends the last owner of a symbol to the end of time.
_EXPIRED_SID = 2**31 - 1


def _stamp(value: object) -> pd.Timestamp:
    return cast(pd.Timestamp, pd.Timestamp(str(value)))


def _ranges_touch(start: pd.Timestamp, end: pd.Timestamp, other_start: pd.Timestamp, other_end: pd.Timestamp) -> bool:
    """Zipline treats two symbol rows as overlapping when each end reaches the other's start."""
    return bool(end >= other_start and other_end >= start)


def close_expired_tickers(metadata: pd.DataFrame) -> pd.DataFrame:
    """Give each old ticker a later owner so lookup after its window misses the sid.

    A real owner that already holds the ticker that day is the later owner.
    The placeholder is not written over that owner. A placeholder that would
    still touch a real owner fails the ingest.
    """
    if metadata.empty or "sid" not in metadata.columns:
        return metadata
    extra: list[dict[str, object]] = []
    for sid, group in metadata.groupby("sid"):
        if int(str(sid)) == _EXPIRED_SID:
            continue
        ordered = group.sort_values("end_date")
        last_end = _stamp(ordered.iloc[-1]["end_date"])
        for _, row in ordered.iterrows():
            end = _stamp(row["end_date"])
            if end >= last_end:
                continue
            symbol = str(row["symbol"])
            start = _stamp(end + pd.Timedelta(days=1))
            owners = metadata.loc[(metadata["symbol"] == symbol) & (metadata["sid"] != sid)]
            covered = False
            next_start: pd.Timestamp | None = None
            for _, owner in owners.iterrows():
                owner_start = _stamp(owner["start_date"])
                owner_end = _stamp(owner["end_date"])
                if owner_start <= start <= owner_end:
                    covered = True
                    break
                if owner_start > start and (next_start is None or owner_start < next_start):
                    next_start = owner_start
            if covered:
                continue
            placeholder_end = start
            if next_start is not None:
                placeholder_end = _stamp(pd.Timestamp(int(next_start.value) - 1))
            for _, owner in owners.iterrows():
                if _ranges_touch(start, placeholder_end, _stamp(owner["start_date"]), _stamp(owner["end_date"])):
                    raise PlainSentence(
                        f"{symbol} after {end.date().isoformat()} belongs to another company "
                        "and also to the expired-ticker placeholder. The bundle wasn't written."
                    )
            extra.append(
                {
                    "sid": _EXPIRED_SID,
                    "start_date": start,
                    "end_date": placeholder_end,
                    "auto_close_date": placeholder_end,
                    "symbol": symbol,
                    "exchange": row["exchange"],
                }
            )
    if not extra:
        return metadata
    return pd.concat([metadata, pd.DataFrame(extra)], ignore_index=True)


def _in_window(frame: pd.DataFrame, start: date, end: date) -> pd.DataFrame:
    days = frame.index.date  # type: ignore[attr-defined]
    return cast(pd.DataFrame, frame[(days >= start) & (days <= end)])


def bars_outside_windows(frame: pd.DataFrame, windows: list[tuple[AliasSpec, date, date]]) -> list[date]:
    """Dates in frame that fall in none of windows. windows are inclusive."""
    if frame.empty:
        return []
    outside: list[date] = []
    seen: set[date] = set()
    for raw in frame.index:
        day = cast(date, pd.Timestamp(str(raw)).date())
        if day in seen:
            continue
        seen.add(day)
        if any(start <= day <= end for _, start, end in windows):
            continue
        outside.append(day)
    outside.sort()
    return outside


def resolve_group_bars(
    group: InstrumentGroup,
    frames: dict[str, pd.DataFrame],
    from_date: date,
    to_date: date,
) -> tuple[pd.DataFrame | None, list[tuple[str, pd.Timestamp, pd.Timestamp]]]:
    """Bars and symbol mappings of one sid, alias by alias.

    One instrument is one series. A session another ticker also stored is
    not filled in. Each ticker's written mapping is the bars inside its
    asset_symbol dates. A lookup after that written end does not return
    this sid: the next day is owned by a sid that has no bars.
    """
    mapping_rows: list[tuple[str, pd.Timestamp, pd.Timestamp]] = []
    instrument = frames.get("__instrument__")
    if instrument is not None:
        combined = cast(pd.DataFrame, instrument.sort_index())
        repeated_price_day(combined, group.aliases[-1].symbol)
        for alias, start, end in alias_windows(group.aliases, from_date, to_date):
            bars = _in_window(combined, start, end)
            if len(bars) == 0:
                continue
            mapping_rows.append((alias.symbol, _index_timestamp(bars.index, 0), _index_timestamp(bars.index, -1)))
        if len(combined) == 0:
            return None, mapping_rows
        # The series is the mapped bars. A bar in none of the alias windows,
        # including the first alias's reach back to the backtest start, is
        # not a price of this company. Name every such day and write nothing.
        windows = alias_windows(group.aliases, from_date, to_date)
        outside = bars_outside_windows(combined, windows)
        if outside:
            latest = max(group.aliases, key=lambda alias: alias.from_date or date.min).symbol
            days = ", ".join(day.isoformat() for day in outside)
            noun = "a price" if len(outside) == 1 else "prices"
            raise PlainSentence(f"{latest} has {noun} on {days} outside its ticker windows")
        return combined, mapping_rows
    pieces: list[pd.DataFrame] = []
    for alias, start, end in alias_windows(group.aliases, from_date, to_date):
        bars = _in_window(frames[alias.symbol], start, end)
        if len(bars) == 0:
            continue
        bars = cast(pd.DataFrame, bars.sort_index())
        repeated_price_day(bars, alias.symbol)
        pieces.append(bars)
        mapping_rows.append((alias.symbol, _index_timestamp(bars.index, 0), _index_timestamp(bars.index, -1)))
    if not pieces:
        return None, mapping_rows
    combined = pd.concat(pieces).sort_index()
    repeated_price_day(combined, group.aliases[-1].symbol)
    if not isinstance(combined, pd.DataFrame):
        combined = pd.DataFrame(combined)
    return combined, mapping_rows


_PRICE_COLUMNS = ["open", "high", "low", "close"]


def unpriced_dates(bars: pd.DataFrame) -> pd.Index:
    """Rows whose open, high, low, or close is missing or not positive.

    Such a row is not a price: the broker stored Yahoo's null as 0 before
    it refused non-positive prices, and Zipline would read a 0 close as a
    -100% day. A frame with none of the price columns is left alone.
    """
    columns = [column for column in _PRICE_COLUMNS if column in bars.columns]
    if bars.empty or not columns:
        return bars.index[:0]
    priced = bars[columns].gt(0).all(axis=1)
    return bars.index[~priced]


def without_unpriced(bars: pd.DataFrame) -> pd.DataFrame:
    """The rows that are a price. The caller still fails on the ones left out."""
    bad = unpriced_dates(bars)
    if len(bad) == 0:
        return bars
    keep = ~bars.index.isin(list(bad))
    return cast(pd.DataFrame, bars.loc[keep])


def sessions_missing_a_price(
    stored: list[pd.DataFrame],
    priced: pd.DataFrame | None,
    sessions: pd.DatetimeIndex,
) -> list[pd.Timestamp]:
    """Sessions from the first stored row to the last with no positive price.

    An unpriced row is not a price, and it still bounds the span, so a bad
    first or last row is named instead of shortening the sid. A session
    another ticker of the same ISIN prices is not missing. A row that is
    not a session is still named.
    """
    have = pd.DatetimeIndex([]) if priced is None or len(priced) == 0 else pd.DatetimeIndex(priced.index)
    bad: list[pd.Timestamp] = []
    for frame in stored:
        for label in unpriced_dates(frame):
            stamp = pd.Timestamp(label)
            if stamp is pd.NaT:
                continue
            bad.append(cast(pd.Timestamp, stamp))
    bounds: list[pd.DatetimeIndex] = []
    if len(have):
        bounds.append(have)
    if bad:
        bounds.append(pd.DatetimeIndex(bad))
    if not bounds:
        return []
    first = min(cast(pd.Timestamp, bound.min()) for bound in bounds)
    last = max(cast(pd.Timestamp, bound.max()) for bound in bounds)
    in_range = sessions[(sessions >= first) & (sessions <= last)]
    missing = list(in_range.difference(have))
    seen = set(missing)
    extra: list[pd.Timestamp] = []
    for day in bad:
        if day in have or day in seen:
            continue
        seen.add(day)
        extra.append(day)
    if not extra:
        return missing
    return sorted(missing + extra)


def missing_sessions(bars: pd.DataFrame, sessions: pd.DatetimeIndex) -> list[pd.Timestamp]:
    """Sessions between a sid's first and last bar that have no bar.

    The broker fails ``fbull backtest create`` on these before the ingest
    (universe.md section 7.5), so a backtest never runs on a price nobody
    sent. Days before the first bar or after the last are not missing.
    """
    if bars.empty:
        return []
    first, last = bars.index[0], bars.index[-1]
    in_range = sessions[(sessions >= first) & (sessions <= last)]
    return list(in_range.difference(bars.index))


# The broker's user sentence and this reason share one cap: 20 symbols,
# 10 date ranges each. A run is ``YYYY-MM-DD..YYYY-MM-DD``, not every day
# inside it, so a long outage does not grow the status text. The gRPC
# status is the reason plus _STATUS_TRAILER (the type name only; the
# reason is not repeated). That whole text is at most _REASON_BYTE_BOUND
# bytes. If the capped list would pass it, whole trailing symbol entries
# are folded into the symbol count until it fits. A symbol entry is never
# cut in the middle. full_text is the log and still lists every day.
_MAX_GAP_SYMBOLS = 20
_MAX_GAP_RANGES = 10
_REASON_BYTE_BOUND = 8192
_REASON_LEAD = "missing prices on trading days: "
_STATUS_TRAILER = "\nDetails: MissingSessionsError"


def _format_span(group: list[pd.Timestamp]) -> str:
    """One day, or the first and last of a run, joined by ``..``."""
    first = _as_timestamp(group[0]).date().isoformat()
    if len(group) == 1:
        return first
    last = _as_timestamp(group[-1]).date().isoformat()
    return f"{first}..{last}"


def _more(count: int, one: str, many: str) -> str:
    noun = one if count == 1 else many
    return f"and {count} more {noun}"


def _ordered_gap_symbols(symbols: list[str], benchmark: str) -> list[str]:
    """Benchmark first, then A to Z, the order the broker's sentence uses."""
    rest = sorted(symbol for symbol in symbols if symbol != benchmark)
    if benchmark and benchmark in symbols:
        return [benchmark, *rest]
    return sorted(symbols)


def _as_timestamp(day: pd.Timestamp) -> pd.Timestamp:
    """A real timestamp. NaT is not a session this list is built from."""
    return cast(pd.Timestamp, pd.Timestamp(day))


def _session_ranges(days: list[pd.Timestamp], sessions: pd.DatetimeIndex | None) -> list[list[pd.Timestamp]]:
    """Runs of missing sessions with no kept session between them.

    Without the calendar each day is its own range, which only the cap
    uses. The listed days themselves stay in order either way.
    """
    if not days:
        return []
    if sessions is None:
        return [[day] for day in days]
    position = {_as_timestamp(cast(pd.Timestamp, session)).normalize(): index for index, session in enumerate(sessions)}
    groups: list[list[pd.Timestamp]] = [[days[0]]]
    for day in days[1:]:
        previous = position.get(_as_timestamp(groups[-1][-1]).normalize())
        current = position.get(_as_timestamp(day).normalize())
        if previous is not None and current is not None and current == previous + 1:
            groups[-1].append(day)
        else:
            groups.append([day])
    return groups


def _gap_reason(
    gaps: dict[str, list[pd.Timestamp]],
    *,
    sessions: pd.DatetimeIndex | None,
    benchmark: str,
    cap: bool,
) -> str:
    symbols = _ordered_gap_symbols(list(gaps), benchmark)
    extra_symbols = 0
    if cap and len(symbols) > _MAX_GAP_SYMBOLS:
        extra_symbols = len(symbols) - _MAX_GAP_SYMBOLS
        symbols = symbols[:_MAX_GAP_SYMBOLS]
    parts: list[str] = []
    for symbol in symbols:
        # The uncapped text lists every day, in the order the gaps were stored.
        # The cap counts ranges on the calendar, then keeps those days.
        listed = list(gaps[symbol])
        extra_ranges = 0
        if cap:
            groups = _session_ranges(listed, sessions)
            if len(groups) > _MAX_GAP_RANGES:
                extra_ranges = len(groups) - _MAX_GAP_RANGES
                groups = groups[:_MAX_GAP_RANGES]
            text = f"{symbol} {','.join(_format_span(group) for group in groups)}"
        else:
            text = f"{symbol} {','.join(_as_timestamp(day).date().isoformat() for day in listed)}"
        if extra_ranges:
            text = f"{text} {_more(extra_ranges, 'range', 'ranges')}"
        parts.append(text)
    if cap:
        return _fit_reason(parts, extra_symbols)
    return _assemble_reason(parts, extra_symbols)


def _assemble_reason(parts: list[str], extra_symbols: int) -> str:
    body = "; ".join(parts)
    if extra_symbols:
        body = f"{body}; {_more(extra_symbols, 'symbol', 'symbols')}"
    return f"{_REASON_LEAD}{body}"


def missing_sessions_status(reason: str) -> str:
    """The DATA_LOSS status text: the capped reason, then the type name only."""
    return f"{reason}{_STATUS_TRAILER}"


def _fit_reason(parts: list[str], extra_symbols: int, bound: int = _REASON_BYTE_BOUND) -> str:
    """Drop whole trailing symbol entries until the status text fits ``bound``.

    Each dropped entry adds one to the ``and N more symbols`` count. The
    count stays exact. An entry is never split to make the bytes fit.
    """
    shown = list(parts)
    hidden = extra_symbols
    while shown and len(missing_sessions_status(_assemble_reason(shown, hidden)).encode()) > bound:
        shown.pop()
        hidden += 1
    return _assemble_reason(shown, hidden)


class MissingSessionsError(ValueError):
    """Sids with no bar on sessions inside their span; nothing is filled.

    gaps maps each ticker to its missing sessions, oldest first. The text is
    the reason the broker reads to name them in the create's missing-session
    sentence (pkg/backtest/universe.md section 7.5), so keep its shape:
    ``missing prices on trading days: AAA 2024-02-14; BBB 2024-02-20..2024-02-21``.
    At most 20 symbols and 10 ranges each are in that text, then
    ``and N more``. If that text plus ``Details: MissingSessionsError``
    would pass 8 KiB, whole trailing symbol entries fold into the symbol
    count until it fits. ``full_text`` still names every day, for the log.
    ``sessions`` is the calendar the ranges are counted on. ``benchmark``
    stays first; the other symbols go A to Z.
    """

    def __init__(
        self,
        gaps: dict[str, list[pd.Timestamp]],
        *,
        sessions: pd.DatetimeIndex | None = None,
        benchmark: str = "",
    ):
        self.gaps = gaps
        self.full_text = _gap_reason(gaps, sessions=sessions, benchmark=benchmark, cap=False)
        super().__init__(_gap_reason(gaps, sessions=sessions, benchmark=benchmark, cap=True))


def dividends_unread_line(backtest: str) -> str:
    """Ingest's failure when the stored dividends can't be read."""
    return (
        f"Couldn't load data for backtest '{backtest}': foreverbull couldn't read its stored dividends. "
        "The backtest wasn't saved. "
        "Run `fbenv status` to check that the environment is running, then run `fbull backtest create` again."
    )


def fetched_span_problems(
    provider: str,
    spans: dict[str, tuple[date, date]],
    bar_spans: dict[str, tuple[date, date]],
) -> list[DividendProblem]:
    """Tickers whose stored bars have no dividend fetch covering them.

    The broker records the span of bars whose dividends it fetched in the
    same transaction as the bars, so a ticker outside it was stored before
    dividends were fetched, and its dividends are unknown, not none.
    """
    problems: list[DividendProblem] = []
    for symbol, (first, last) in bar_spans.items():
        span = spans.get(symbol)
        if span is None:
            problems.append(DividendProblem(provider, symbol, None, "its dividends were never loaded", reload=True))
            continue
        if span[0] > first or span[1] < last:
            problems.append(
                DividendProblem(
                    provider,
                    symbol,
                    None,
                    f"its dividends were loaded for {span[0]:%Y-%m-%d} to {span[1]:%Y-%m-%d}, "
                    f"not for its prices from {first:%Y-%m-%d} to {last:%Y-%m-%d}",
                    reload=True,
                )
            )
    return problems


def overlapping_holders(aliases: pd.DataFrame | None, start: date, end: date) -> str | None:
    """A ticker two instruments both hold on a day of the backtest."""
    if aliases is None or aliases.empty:
        return None
    rows = list(cast(Iterable[Any], aliases.itertuples(index=False)))
    for index, row in enumerate(rows):
        for other in rows[index + 1 :]:
            if str(row.symbol) != str(other.symbol) or str(row.isin) == str(other.isin):
                continue
            if _ranges_overlap(row, other, start, end):
                return str(row.symbol)
    return None


def _ranges_overlap(row, other, start: date, end: date) -> bool:
    def window(item) -> tuple[date, date]:
        opened = _as_date(getattr(item, "from_date", None)) or start
        closed = _as_date(getattr(item, "to_date", None))
        last = end if closed is None else closed - timedelta(days=1)
        return max(opened, start), min(last, end)

    left_start, left_end = window(row)
    right_start, right_end = window(other)
    return left_start <= right_end and right_start <= left_end


def conflicting_symbol(
    groups: list[InstrumentGroup], group: InstrumentGroup, from_date: date, to_date: date
) -> str | None:
    """A ticker of group that another instrument also holds inside the window."""
    if not group.instrument_id:
        return None
    for alias, start, end in alias_windows(group.aliases, from_date, to_date):
        for other in groups:
            if not other.instrument_id or other.instrument_id == group.instrument_id:
                continue
            for other_alias, other_start, other_end in alias_windows(other.aliases, from_date, to_date):
                if other_alias.symbol != alias.symbol:
                    continue
                if start <= other_end and other_start <= end:
                    return alias.symbol
    return None


def symbol_held_line(backtest: str, symbol: str) -> str:
    return (
        f"Couldn't load data for backtest '{backtest}': {symbol} belongs to another company "
        "in this window. The backtest wasn't saved. "
        "Remove one of the companies, then run `fbull backtest create` again."
    )


def ticker_on_day(group: InstrumentGroup, from_date: date, to_date: date, day: pd.Timestamp) -> str:
    """The ticker of the group whose dates hold day, else the last one."""
    windows = alias_windows(group.aliases, from_date, to_date)
    for alias, start, end in windows:
        if pd.Timestamp(start) <= day <= pd.Timestamp(end):
            return alias.symbol
    return group.aliases[-1].symbol


def session_labels(times) -> pd.DatetimeIndex:
    """Zipline session labels for stored daily bars.

    A provider stamps a daily bar inside its session, not on the session
    label: Yahoo stamps the 09:30 ET open (14:30 UTC), while a date-only
    source stamps midnight. Zipline keys daily bars, the asset start and
    end dates, and its benchmark series on the calendar session label
    (midnight of the trading day), so a 14:30 first bar reads as an asset
    that starts after the first session. Keep the UTC calendar date of
    the stored bar and drop the time of day.
    """
    parsed = pd.Series(pd.to_datetime(times))
    if parsed.dt.tz is not None:
        parsed = parsed.dt.tz_convert("UTC").dt.tz_localize(None)
    return pd.DatetimeIndex(parsed.dt.normalize())


def _index_timestamp(index: pd.Index, position: int) -> pd.Timestamp:
    values = index.to_numpy()
    return cast(pd.Timestamp, pd.Timestamp(str(values[position])))


class DatabaseEngine:
    def __init__(self, database_url: str | None = None, *, connection=None):
        # The Zipline process reads DATABASE_URL. A caller that has the engine
        # or URL passes it in. An empty URL is not replaced with the environment.
        if connection is not None and database_url is not None:
            raise ValueError("DatabaseEngine takes a database URL or a connection, not both")
        if connection is not None:
            self._engine = connection
        else:
            if database_url is None:
                database_url = os.environ.get("DATABASE_URL")
            if not database_url:
                raise KeyError("DATABASE_URL environment variable not set")
            self._engine = get_engine(database_url)
        self.provider = ohlc_provider()

    def get_instrument_bars(self, instrument_id: str, from_date, to_date) -> pd.DataFrame:
        """Mapped bars of one instrument, both dates included."""
        query = text(
            """SELECT open, high, low, close, volume, time FROM instrument_ohlc
            WHERE instrument_id = :instrument_id AND provider = :provider
              AND time >= :from_date AND time < :after_to_date
            ORDER BY time asc"""
        )
        return read_sql_query(
            query,
            self._engine,
            params={
                "instrument_id": instrument_id,
                "provider": self.provider,
                "from_date": _as_date(from_date),
                "after_to_date": cast(date, _as_date(to_date)) + timedelta(days=1),
            },
        )

    def symbol_holder(self, symbol: str, start: date, end: date, instrument_id: str) -> str | None:
        """Another instrument that holds symbol on a day of [start, end]."""
        query = text(
            """SELECT i.id
                 FROM asset_symbol s
                 JOIN instrument i ON i.isin = s.isin
                WHERE s.symbol = :symbol
                  AND i.id <> :instrument_id
                  AND daterange(s.from_date, s.to_date, '[)')
                      && daterange(:start, :stop, '[)')
                LIMIT 1"""
        )
        frame = read_sql_query(
            query,
            self._engine,
            params={
                "symbol": symbol,
                "instrument_id": instrument_id,
                "start": start,
                "stop": end + timedelta(days=1),
            },
        )
        if frame.empty:
            return None
        return str(frame.iloc[0, 0])

    def get_data(self, symbol, from_date, to_date):
        """Bars stored on any UTC day from from_date to to_date, both included.

        A provider stamps a daily bar inside its session (Yahoo at the
        14:30 UTC open), so the end is the start of the day after to_date:
        BETWEEN with a date stops at midnight and drops the last day's bar.
        """
        query = text(
            """SELECT open, high, low, close, volume, time FROM ohlc
            WHERE symbol = :symbol AND provider = :provider
              AND time >= :from_date AND time < :after_to_date
            ORDER BY time asc"""
        )
        return read_sql_query(
            query,
            self._engine,
            params={
                "symbol": symbol,
                "provider": self.provider,
                "from_date": _as_date(from_date),
                "after_to_date": cast(date, _as_date(to_date)) + timedelta(days=1),
            },
        )

    def get_dividends(self, symbols: list[str], from_date, to_date) -> pd.DataFrame:
        """Stored dividends of the symbols with an ex-date from from_date to to_date."""
        query = text(
            """SELECT symbol, ex_date, pay_date, record_date, declared_date,
                      amount::float8 AS amount, currency, is_foreign
                 FROM dividend
                WHERE provider = :provider AND symbol IN :symbols
                  AND ex_date >= :from_date AND ex_date <= :to_date
                ORDER BY symbol, ex_date"""
        ).bindparams(bindparam("symbols", expanding=True))
        return read_sql_query(
            query,
            self._engine,
            params={
                "provider": self.provider,
                "symbols": symbols,
                "from_date": _as_date(from_date),
                "to_date": _as_date(to_date),
            },
        )

    def get_corporate_actions(self, symbols: list[str], from_date, to_date) -> pd.DataFrame:
        """Stored actions a backtest can't book, with an ex-date from from_date to to_date."""
        query = text(
            """SELECT symbol, kind, ex_date
                 FROM corporate_action
                WHERE provider = :provider AND symbol IN :symbols
                  AND ex_date >= :from_date AND ex_date <= :to_date
                ORDER BY ex_date, symbol, kind"""
        ).bindparams(bindparam("symbols", expanding=True))
        return read_sql_query(
            query,
            self._engine,
            params={
                "provider": self.provider,
                "symbols": symbols,
                "from_date": _as_date(from_date),
                "to_date": _as_date(to_date),
            },
        )

    def get_dividend_fetches(self, symbols: list[str]) -> dict[str, tuple[date, date]]:
        """The span of stored bars whose dividends were fetched, per symbol."""
        query = text(
            """SELECT symbol, first_date, last_date FROM dividend_fetch
                WHERE provider = :provider AND symbol IN :symbols"""
        ).bindparams(bindparam("symbols", expanding=True))
        frame = read_sql_query(query, self._engine, params={"provider": self.provider, "symbols": symbols})
        return {
            str(row.symbol): (cast(date, _as_date(row.first_date)), cast(date, _as_date(row.last_date)))
            for row in cast(Iterable[Any], frame.itertuples(index=False))
        }


class SQLIngester:
    engine: DatabaseEngine
    symbols: list[str]
    from_date: date
    to_date: date

    def __init__(
        self,
        backtest: backtest_pb.Backtest,
        engine=None,
        aliases: pd.DataFrame | None = None,
        events: pd.DataFrame | None = None,
        dividends: pd.DataFrame | None = None,
        corporate_actions: pd.DataFrame | None = None,
        database_url: str | None = None,
        connection=None,
        backtest_id: str | None = None,
    ):
        if engine is not None and (database_url is not None or connection is not None):
            raise ValueError("SQLIngester takes an engine or a database URL, not both")
        if database_url is not None and connection is not None:
            raise ValueError("SQLIngester takes a database URL or a connection, not both")
        self.backtest = backtest
        if engine is None:
            if connection is not None:
                engine = DatabaseEngine(connection=connection)
            elif database_url is not None:
                engine = DatabaseEngine(database_url)
            else:
                engine = DatabaseEngine()
        self.engine = engine
        if hasattr(self.engine, "provider"):
            self.engine.provider = bundle_provider(backtest)
        self._aliases = aliases
        # None loads backtest_symbol_event. A frame, including an empty one,
        # is the caller's list and is not read from the database.
        self._events = events
        # Set when the broker keys the rows by backtest id (AUTH_ENABLED).
        # Empty while the table is still keyed by name.
        self._backtest_id = (backtest_id or "").strip()
        # The same for dividends (DIVIDEND_COLUMNS). A caller's frame is the
        # complete list; only a database read checks the fetched spans.
        self._dividends = dividends
        # And for corporate actions (CORPORATE_ACTION_COLUMNS). None with a
        # caller's dividends is none.
        self._corporate_actions = corporate_actions
        self._bundle_dividends: BundleDividends = empty_dividends()

    def create_metadata(self) -> pd.DataFrame:
        return pd.DataFrame(
            np.empty(
                0,
                dtype=[
                    ("sid", "int64"),
                    ("start_date", "datetime64[ns]"),
                    ("end_date", "datetime64[ns]"),
                    ("auto_close_date", "datetime64[ns]"),
                    ("symbol", "object"),
                    ("exchange", "object"),
                ],
            )
        )

    def get_stock_data(self, symbol: str, from_date: date, to_date: date) -> pd.DataFrame:
        data = self.engine.get_data(symbol, from_date, to_date)
        data["time"] = session_labels(data["time"])
        data.rename(columns={"time": "Date"}, inplace=True, copy=False)
        data.set_index("Date", inplace=True)
        return data

    def load_aliases(self) -> pd.DataFrame | None:
        if self._aliases is not None:
            return self._aliases
        try:
            query = f"""SELECT i.id AS instrument_id, s.isin, s.symbol, s.from_date, s.to_date,
                   m.to_date AS member_to
            FROM universe_member m
            JOIN instrument i ON i.isin = m.isin
            JOIN asset_symbol s ON s.isin = m.isin
            WHERE m.backtest_name = '{self.backtest.name}'
            ORDER BY s.isin, s.from_date"""
            frame = read_sql_query(query, self.engine._engine)
            if frame is not None and not frame.empty:
                return self._with_listing_exchanges(frame)
            return self._with_listing_exchanges(self._symbol_list_aliases())
        except SQLAlchemyError as exc:
            # The cause can quote the database URL, so it is logged redacted
            # and kept out of the message and the exception chain.
            _logger.error(
                "Couldn't read the ticker history of backtest %r from the database: %s",
                self.backtest.name,
                describe_exception(exc),
            )
            raise PlainSentence(ticker_history_line(self.backtest.name)) from None

    def _symbol_list_aliases(self) -> pd.DataFrame:
        """asset_symbol of a symbol-list backtest, which has no members."""
        symbols = ingest_symbols(self.backtest)
        if not symbols:
            return pd.DataFrame()
        query = text(
            """SELECT i.id AS instrument_id, s.isin, s.symbol, s.from_date, s.to_date,
                      NULL::date AS member_to
                 FROM asset_symbol s
                 JOIN instrument i ON i.isin = s.isin
                WHERE s.isin IN (SELECT isin FROM asset_symbol WHERE symbol IN :symbols)
                ORDER BY s.isin, s.from_date"""
        ).bindparams(bindparam("symbols", expanding=True))
        return read_sql_query(query, self.engine._engine, params={"symbols": symbols})

    def _with_listing_exchanges(self, frame: pd.DataFrame) -> pd.DataFrame:
        """Attach each alias's venue from instrument_identity.

        A missing table means no venue was stored. Two venues for one ISIN
        on the alias's day fail the read: the bundle cannot pick one.
        """
        if frame is None or frame.empty or "isin" not in frame.columns:
            return frame
        engine = getattr(self.engine, "_engine", None)
        if engine is None or not _table_exists(engine, "instrument_identity"):
            return frame
        isins = sorted({str(value).strip() for value in frame["isin"].tolist() if str(value).strip()})
        if not isins:
            return frame
        query = text(
            """SELECT isin, mic, valid_from, valid_to
                 FROM instrument_identity
                WHERE isin IN :isins"""
        ).bindparams(bindparam("isins", expanding=True))
        found = read_sql_query(query, engine, params={"isins": isins})
        # itertuples is typed as a plain tuple; the names are the query columns.
        identities = [] if found is None or found.empty else list(cast(Iterable[Any], found.itertuples(index=False)))
        exchanges: list[str | None] = []
        clashes: dict[str, tuple[str, date | None]] = {}
        for row in cast(Iterable[Any], frame.itertuples(index=False)):
            isin = str(row.isin).strip()
            on = _as_date(getattr(row, "from_date", None))
            venues = _venues_on(identities, isin, on)
            if len(venues) > 1:
                symbol = _row_text(row, "symbol") or isin
                clashes.setdefault(isin, (symbol, on))
                exchanges.append(None)
                continue
            exchanges.append(venues[0] if venues else None)
        if clashes:
            named = [(symbol, isin, on) for isin, (symbol, on) in clashes.items()]
            raise PlainSentence(several_exchanges_line(self.backtest.name, named))
        out = frame.copy()
        out["exchange"] = exchanges
        return out

    def _group_frames(self, group: InstrumentGroup, from_date: date, to_date: date) -> dict[str, pd.DataFrame]:
        if group.instrument_id and hasattr(self.engine, "get_instrument_bars"):
            data = self.engine.get_instrument_bars(group.instrument_id, from_date, to_date)
            data["time"] = session_labels(data["time"])
            data.rename(columns={"time": "Date"}, inplace=True, copy=False)
            data.set_index("Date", inplace=True)
            return {"__instrument__": data}
        return {
            symbol: self._bars(symbol, from_date, to_date)
            for symbol in dict.fromkeys(alias.symbol for alias in group.aliases)
        }

    def _stored_conflict(self, group: InstrumentGroup, from_date: date, to_date: date) -> str | None:
        for alias, start, end in alias_windows(group.aliases, from_date, to_date):
            if self.engine.symbol_holder(alias.symbol, start, end, group.instrument_id):
                return alias.symbol
        return None

    def load_events(self) -> pd.DataFrame:
        """Confirmed listings and delistings create stored for this backtest.

        A missing engine, or a frame with no kind column, is a failed read.
        An empty frame that has the kind column is no events.
        """
        frame = self._events
        if frame is None:
            engine = getattr(self.engine, "_engine", None)
            if engine is None:
                raise PlainSentence(listings_unread_line(self.backtest.name))
            use_id = _symbol_events_use_id(engine)
            _, params = symbol_event_where(use_id, self._backtest_id, self.backtest.name)
            if use_id:
                query = text(
                    """SELECT symbol, kind, on_date, evidence
                         FROM backtest_symbol_event
                        WHERE backtest_id = :key
                        ORDER BY on_date, symbol"""
                )
            else:
                query = text(
                    """SELECT symbol, kind, on_date, evidence
                         FROM backtest_symbol_event
                        WHERE backtest_name = :key
                        ORDER BY on_date, symbol"""
                )
            try:
                frame = read_sql_query(query, engine, params=params)
            except SQLAlchemyError as exc:
                _logger.error(
                    "Couldn't read listing and delisting evidence of backtest %r: %s",
                    self.backtest.name,
                    describe_exception(exc),
                )
                raise PlainSentence(listings_unread_line(self.backtest.name)) from None
        if frame is None or "kind" not in frame.columns:
            raise PlainSentence(listings_unread_line(self.backtest.name))
        return frame

    def _delisted_symbols(self) -> set[str]:
        frame = self.load_events()
        if frame.empty:
            return set()
        kind = frame["kind"].astype(str)
        return set(frame.loc[kind == "delisted", "symbol"].astype(str))

    def ingest_groups(self) -> list[InstrumentGroup]:
        return group_symbols_by_instrument(ingest_symbols(self.backtest), self.load_aliases())

    def writer(self, show_progress: bool, calendar=None) -> Iterator[tuple[int, pd.DataFrame]]:
        from_date = pb_utils.from_proto_date_to_pydate(self.backtest.periods[0].start_date)
        to_date = pb_utils.from_proto_date_to_pydate(self.backtest.periods[-1].end_date)
        groups = self.ingest_groups()
        alias_rows = self._aliases if self._aliases is not None else self.load_aliases()
        held = overlapping_holders(alias_rows, from_date, to_date)
        if held is not None:
            raise PlainSentence(symbol_held_line(self.backtest.name, held))
        calendar = calendar if calendar is not None else get_calendar("XNYS")
        sessions = calendar.sessions_in_range(from_date, to_date)

        # The auto-close of a sid depends on the newest bar of every member,
        # so the rows are written once every sid's bars are read.
        ends: list[
            tuple[int, pd.Timestamp, date | None, bool, list[tuple[str, pd.Timestamp, pd.Timestamp]], InstrumentGroup]
        ] = []
        gaps: dict[str, list[pd.Timestamp]] = {}
        # Every group is read before any is written, so one error names every
        # group without bars and every gap, and nothing is ingested.
        resolved: list[tuple[InstrumentGroup, pd.DataFrame, list[tuple[str, pd.Timestamp, pd.Timestamp]]]] = []
        empty: list[InstrumentGroup] = []
        with maybe_show_progress(groups, show_progress, label="Ingesting from SQL"):
            for group in groups:
                clash = conflicting_symbol(groups, group, from_date, to_date)
                if clash is None and hasattr(self.engine, "symbol_holder") and group.instrument_id:
                    clash = self._stored_conflict(group, from_date, to_date)
                if clash is not None:
                    raise PlainSentence(symbol_held_line(self.backtest.name, clash))
                frames = self._group_frames(group, from_date, to_date)
                # Unpriced rows are taken out of what can be written, but the
                # stored frames still bound the span, so a bad first or last
                # row is named. The written series is not filled from another
                # ticker.
                priced = {symbol: without_unpriced(frame) for symbol, frame in frames.items()}
                combined, mapping_rows = resolve_group_bars(group, priced, from_date, to_date)
                missing = sessions_missing_a_price(list(frames.values()), combined, sessions)
                if combined is None:
                    empty.append(group)
                if missing:
                    # The broker checks this before the ingest. If a bar went
                    # missing in between, fail rather than write a bundle
                    # Zipline would refuse or a price nobody sent.
                    for day in missing:
                        gaps.setdefault(ticker_on_day(group, from_date, to_date, day), []).append(day)
                if combined is None or missing:
                    continue
                resolved.append((group, combined, mapping_rows))
        if empty:
            first, last = (sessions[0], sessions[-1]) if len(sessions) else (from_date, to_date)
            raise PlainSentence(no_stored_prices_line(self.backtest.name, empty, first, last, gaps))
        if gaps:
            raise MissingSessionsError(gaps, sessions=sessions, benchmark=self.backtest.benchmark or "")
        # Dividends are checked before any bar is yielded, so a refused one
        # writes nothing.
        self._bundle_dividends = self.bundle_dividends(resolved, from_date, to_date, calendar, sessions)
        for index, (group, combined, mapping_rows) in enumerate(resolved):
            is_benchmark = all(alias.symbol == self.backtest.benchmark for alias in group.aliases)
            ends.append(
                (index, _index_timestamp(combined.index, -1), group.member_to, is_benchmark, mapping_rows, group)
            )
            yield index, combined
        member_ends = [last for _, last, _, is_benchmark, _, _ in ends if not is_benchmark] or [
            last for _, last, _, _, _, _ in ends
        ]
        newest_member_end = max(member_ends)
        delisted = self._delisted_symbols()
        for index, last, _member_to, _, mapping_rows, group in ends:
            confirmed = any(symbol in delisted for symbol, _, _ in mapping_rows)
            auto_close = membership_auto_close_date(
                last,
                newest_member_end=newest_member_end,
                bundle_end=to_date,
                delisted=confirmed,
            )
            exchanges: dict[str, str | None] = {}
            for alias in group.aliases:
                exchanges.setdefault(alias.symbol, alias.exchange)
            for symbol, start_date, end_date in mapping_rows:
                asset_row = pd.DataFrame(
                    {
                        "sid": [index],
                        "start_date": [start_date],
                        "end_date": [end_date],
                        "auto_close_date": [auto_close],
                        "symbol": [symbol],
                        "exchange": [listing_exchange(exchanges.get(symbol))],
                    }
                )
                self._df_metadata = pd.concat([self._df_metadata, asset_row], ignore_index=True)
        self._df_metadata = close_expired_tickers(self._df_metadata)

    def bundle_dividends(
        self,
        resolved: list[tuple[InstrumentGroup, pd.DataFrame, list[tuple[str, pd.Timestamp, pd.Timestamp]]]],
        from_date: date,
        to_date: date,
        calendar,
        sessions: pd.DatetimeIndex,
    ) -> BundleDividends:
        """Every sid's cash dividends, checked, or the error naming each refused one."""
        provider = bundle_provider(self.backtest)
        if not books_cash_dividends(provider):
            # A stooq run books none: its bars already hold them. A caller
            # that hands it dividends anyway is refused, not ignored.
            for given in (self._dividends, self._corporate_actions):
                if given is not None and not given.empty:
                    raise PlainSentence(stooq_cash_dividends_line(self.backtest.name))
            return empty_dividends()
        if len(sessions) == 0:
            return empty_dividends()
        sids = [
            SidBars(
                sid=index,
                symbols=tuple(dict.fromkeys(alias.symbol for alias in group.aliases)),
                closes=cast(pd.Series, combined["close"]),
            )
            for index, (group, combined, _) in enumerate(resolved)
        ]
        bar_spans = {
            symbol: (_index_timestamp(combined.index, 0).date(), _index_timestamp(combined.index, -1).date())
            for _, combined, mapping_rows in resolved
            for symbol, _, _ in mapping_rows
        }
        symbols = sorted({s for sid in sids for s in sid.symbols})
        frame, problems = self.load_dividends(provider, symbols, bar_spans)
        dividends, refused = build_bundle_dividends(provider, sids, frame, calendar)
        problems.extend(refused)
        actions = self.load_corporate_actions(symbols, from_date, to_date)
        problems.extend(corporate_action_problems(provider, symbols, actions, from_date, to_date))
        if problems:
            raise PlainSentence(dividend_problems_line(self.backtest.name, problems))
        return dividends

    def load_dividends(
        self,
        provider: str,
        symbols: list[str],
        bar_spans: dict[str, tuple[date, date]],
    ) -> tuple[pd.DataFrame, list[DividendProblem]]:
        """The dividends of the symbols, and every ticker whose dividends weren't fetched.

        A caller's frame is used as it is. Otherwise the broker's tables are
        read; an engine that can't read them fails the ingest.
        """
        if not books_cash_dividends(provider):
            raise PlainSentence(stooq_cash_dividends_line(self.backtest.name))
        if self._dividends is not None:
            return self._dividends, []
        reader = self.engine
        if not hasattr(reader, "get_dividends") or not hasattr(reader, "get_dividend_fetches"):
            raise PlainSentence(dividends_unread_line(self.backtest.name))
        first = min(span[0] for span in bar_spans.values())
        last = max(span[1] for span in bar_spans.values())
        try:
            spans = reader.get_dividend_fetches(symbols)
            frame = reader.get_dividends(symbols, first, last)
        except SQLAlchemyError as exc:
            _logger.error("Couldn't read the dividends of backtest %r: %s", self.backtest.name, describe_exception(exc))
            raise PlainSentence(dividends_unread_line(self.backtest.name)) from None
        if frame is None or any(column not in frame.columns for column in DIVIDEND_COLUMNS):
            raise PlainSentence(dividends_unread_line(self.backtest.name))
        return frame, fetched_span_problems(provider, spans, bar_spans)

    def load_corporate_actions(self, symbols: list[str], from_date: date, to_date: date) -> pd.DataFrame:
        """The stored actions a backtest can't book, in the window.

        A caller's frame, or none when the caller gave its dividends, is used
        as it is. Otherwise the broker's table is read; an engine that can't
        read it fails the ingest.
        """
        if self._corporate_actions is not None:
            return self._corporate_actions
        if self._dividends is not None:
            return no_corporate_actions()
        reader = self.engine
        if not hasattr(reader, "get_corporate_actions"):
            raise PlainSentence(dividends_unread_line(self.backtest.name))
        try:
            frame = reader.get_corporate_actions(symbols, from_date, to_date)
        except SQLAlchemyError as exc:
            _logger.error(
                "Couldn't read the corporate actions of backtest %r: %s", self.backtest.name, describe_exception(exc)
            )
            raise PlainSentence(dividends_unread_line(self.backtest.name)) from None
        if frame is None or any(column not in frame.columns for column in CORPORATE_ACTION_COLUMNS):
            raise PlainSentence(dividends_unread_line(self.backtest.name))
        return frame

    def _bars(self, symbol: str, from_date: date, to_date: date) -> pd.DataFrame:
        """Stored bars, including a row whose price is missing or not positive.

        That row is not dropped here. Dropping a first or last one would
        move the sid's start or end, and the day would not be named.
        """
        return self.get_stock_data(symbol, from_date, to_date)

    def __call__(
        self,
        environ,
        asset_db_writer,
        minute_bar_writer,
        daily_bar_writer,
        adjustment_writer,
        calendar,
        start_session,
        end_session,
        cache,
        show_progress,
        output_dir,
    ):
        self._df_metadata = self.create_metadata()
        daily_bar_writer.write(self.writer(show_progress, calendar), show_progress=show_progress)
        asset_db_writer.write(equities=self._df_metadata)
        adjustment_writer.write(dividends=self._bundle_dividends.frame)
        write_foreign_dividends(adjustment_writer.conn, self._bundle_dividends.foreign)
