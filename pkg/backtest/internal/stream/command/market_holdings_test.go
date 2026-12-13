package command

import (
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/dependency"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/universe"
)

func TestUSUniverseAcceptsACNMDTAndLIN(t *testing.T) {
	t.Parallel()
	snaps := snapshotFromFixture(t, "../dependency/testdata/oef_acn_mdt_lin.json", "2025-11-28")
	require.Empty(t, securitymaster.OffMarket("US", "USD", []securitymaster.Held{
		{Symbol: snaps[0].Holdings[0].Symbol, MIC: snaps[0].Holdings[0].MIC, Currency: snaps[0].Holdings[0].Currency},
	}))
	for _, holding := range snaps[0].Holdings {
		require.NotEmpty(t, holding.MIC, holding.Symbol)
		require.Equal(t, "USD", holding.Currency, holding.Symbol)
	}
}

func TestEWDSnapshotAsSwedenNamesSPOT(t *testing.T) {
	t.Parallel()
	snaps := snapshotFromFixture(t, "../dependency/testdata/ewd_20251210.json", "2025-12-10")
	var rows []securitymaster.Held
	for _, holding := range snaps[0].Holdings {
		rows = append(rows, securitymaster.Held{Symbol: holding.Symbol, MIC: holding.MIC, Currency: holding.Currency})
	}
	off := securitymaster.OffMarket("SE", "SEK", rows)
	require.Equal(t, []string{"SPOT"}, off)
	place, err := securitymaster.Place("SE")
	require.NoError(t, err)
	require.Equal(t, "Couldn't create backtest 'sweden': the fund holds SPOT, which isn't listed in Sweden (SEK). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in Sweden, then run `fbull backtest create` again.",
		usercopy.OffMarketHoldings("sweden", place, "SEK", off))
}

func TestEWDIsNotAnSEBenchmark(t *testing.T) {
	t.Parallel()
	require.False(t, securitymaster.InMarket("SE", "SEK", "ARCX", "USD"))
	require.Equal(t, "Couldn't create backtest 'sweden': the benchmark EWD isn't listed in Sweden (SEK). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a benchmark listed in Sweden, then run `fbull backtest create` again.",
		usercopy.OffMarketBenchmark("sweden", "EWD", "Sweden", "SEK"))
}

func snapshotFromFixture(t *testing.T, path, asOf string) []universe.Snapshot {
	t.Helper()
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	assets, published, err := dependency.ParseRecordedProductData(body, "fixture")
	require.NoError(t, err)
	require.Equal(t, asOf, published[:4]+"-"+published[4:6]+"-"+published[6:8])
	day, err := time.Parse("2006-01-02", asOf)
	require.NoError(t, err)
	holdings := make([]universe.Holding, 0, len(assets))
	for _, asset := range assets {
		holdings = append(holdings, universe.Holding{
			ISIN: asset.ISIN, Symbol: asset.Symbol, Name: asset.Name, AssetType: asset.AssetType,
			MIC: asset.MIC, Currency: asset.Currency,
		})
	}
	return []universe.Snapshot{{AsOf: day, Holdings: holdings}}
}
