"""The bundle's sid order matches the shared manifest fixture."""

import json

from pathlib import Path

import pandas as pd

from foreverbull_zipline.data_bundles.foreverbull import group_symbols_by_instrument
from foreverbull_zipline.data_bundles.foreverbull import ingest_symbols

from foreverbull.pb.foreverbull.backtest.v1.backtest_pb import Backtest


_FIXTURE = Path(__file__).resolve().parents[3] / "tests" / "fixtures" / "manifest_sids.json"


def test_bundle_sids_match_manifest_fixture() -> None:
    raw = json.loads(_FIXTURE.read_text())
    assets = list(raw["assets"])
    benchmark = str(raw["benchmark"])
    assert benchmark not in assets
    assert len(assets) + 1 >= 4
    backtest = Backtest(
        benchmark=benchmark,
        periods=[
            Backtest.Period(
                assets=[Backtest.Period.Asset(symbol=symbol, enabled=True) for symbol in assets],
            )
        ],
    )
    aliases = pd.DataFrame(
        {
            "symbol": list(raw["instruments"]),
            "instrument_id": list(raw["instruments"].values()),
            "from_date": ["2010-01-04"] * len(raw["instruments"]),
            "to_date": [None] * len(raw["instruments"]),
        }
    )
    groups = group_symbols_by_instrument(ingest_symbols(backtest), aliases)
    got = {str(index): group.instrument_id for index, group in enumerate(groups)}
    assert got == raw["sids"]
