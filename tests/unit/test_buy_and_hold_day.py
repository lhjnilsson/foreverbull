"""The hold algorithm reads the bar time, not the frame index."""

from datetime import UTC
from datetime import datetime

from pandas import DataFrame

from e2e.algorithms.buy_and_hold import _session_day


class _Asset:
    symbol = "AAPL"

    def __init__(self, frame: DataFrame):
        self.stock_data = frame


class _Assets:
    def __init__(self, frame: DataFrame):
        self._asset = _Asset(frame)

    def __iter__(self):
        yield self._asset


def test_session_day_reads_the_time_column():
    """Assets iteration leaves an int index. The clock is the time column."""
    frame = DataFrame(
        {
            "time": [datetime(2021, 1, 4, 14, 30, tzinfo=UTC)],
            "close": [130.0],
        }
    )
    assert isinstance(frame.index[-1], int)
    assert _session_day(_Assets(frame)) == "2021-01-04"
