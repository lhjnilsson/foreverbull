package usercopy_test

import (
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func day(t *testing.T, raw string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.DateOnly, raw)
	require.NoError(t, err)
	return parsed
}

func TestETFNoHoldingsInWindow(t *testing.T) {
	got := usercopy.ETFNoHoldingsInWindow("iShares S&P 100", day(t, "2020-01-01"), day(t, "2020-02-29"))
	require.Equal(t, "iShares S&P 100 has no holdings list between 2020-01-01 and 2020-02-29. "+
		"Choose dates that include a published list.", got)
}

func TestETFNoHoldingsAtStart(t *testing.T) {
	got := usercopy.ETFNoHoldingsAtStart("iShares S&P 100", day(t, "2020-01-15"), day(t, "2020-01-31"))
	require.Equal(t, "iShares S&P 100 has no holdings list on or before 2020-01-15. "+
		"The first list was published on 2020-01-31. Choose a start on or after 2020-01-31.", got)
}

func TestHoldingsListUnusable(t *testing.T) {
	day := day(t, "2022-12-31")
	mixed := []usercopy.HoldingsFault{
		{Row: 2, Label: "ABC", Kind: usercopy.HoldingsNoISIN},
		{Row: 4, Label: "Broken Row", Kind: usercopy.HoldingsUnread},
		{Column: "sectorName", Kind: usercopy.HoldingsUnread},
	}
	require.Equal(t, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 2 (ABC) has no ISIN; row 4 (Broken Row) couldn't be read; the sectorName column couldn't be read. "+
		"Choose dates that don't include 2022-12-31. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsListUnusable("iShares S&P 100", day, mixed))

	noISIN := []usercopy.HoldingsFault{{Row: 1, Label: "ABC", Kind: usercopy.HoldingsNoISIN}}
	require.Equal(t, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 1 (ABC) has no ISIN. Choose dates that don't include 2022-12-31.",
		usercopy.HoldingsListUnusable("iShares S&P 100", day, noISIN))

	column := []usercopy.HoldingsFault{{Column: "ticker", Kind: usercopy.HoldingsUnread}}
	require.Equal(t, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"the ticker column couldn't be read. Choose dates that don't include 2022-12-31. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsListUnusable("iShares S&P 100", day, column))

	require.Equal(t, "The iShares S&P 100 holdings list can't be used: "+
		"the ticker column couldn't be read. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsListUnusable("iShares S&P 100", time.Time{}, column))

	require.Equal(t, "The iShares holdings list for 2022-12-31 can't be used: "+
		"row 1 (ABC) has no ISIN. Choose dates that don't include 2022-12-31.",
		usercopy.HoldingsListUnusable("", day, noISIN))
	require.Equal(t, "The iShares holdings list can't be used: row 1 (ABC) has no ISIN. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsListUnusable("  ", time.Time{}, noISIN))
	require.Equal(t, "The iShares S&P 100 holdings list can't be used: row 1 (ABC) has no ISIN. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsListUnusable("iShares S&P 100", time.Time{}, noISIN))
}

func TestETFHoldingsGapOneMonth(t *testing.T) {
	got := usercopy.ETFHoldingsGap("iShares S&P 100", []time.Time{day(t, "2020-01-31")})
	require.Equal(t, "iShares S&P 100 has no holdings list for 2020-01-31. "+
		"Choose dates that don't include 2020-01-31.", got)
}

func TestETFHoldingsGapSeveralMonths(t *testing.T) {
	got := usercopy.ETFHoldingsGap("iShares S&P 100", []time.Time{
		day(t, "2020-01-31"), day(t, "2020-02-29"), day(t, "2020-03-31"),
	})
	require.Equal(t, "iShares S&P 100 has no holdings list for 2020-01-31 to 2020-03-31. "+
		"Choose dates that don't include 2020-01-31 to 2020-03-31.", got)
}

func TestETFHoldingsGapSeparateMonths(t *testing.T) {
	got := usercopy.ETFHoldingsGap("iShares S&P 100", []time.Time{
		day(t, "2020-03-31"), day(t, "2020-01-31"),
	})
	require.Equal(t, "iShares S&P 100 has no holdings list for 2020-01-31 and 2020-03-31. "+
		"Choose dates that don't include 2020-01-31 or 2020-03-31.", got)
}

func TestETFHoldingsGapThreeSeparateMonths(t *testing.T) {
	got := usercopy.ETFHoldingsGap("iShares S&P 100", []time.Time{
		day(t, "2020-05-31"), day(t, "2020-01-31"), day(t, "2020-03-31"),
	})
	require.Equal(t, "iShares S&P 100 has no holdings list for 2020-01-31, 2020-03-31 and 2020-05-31. "+
		"Choose dates that don't include 2020-01-31, 2020-03-31 or 2020-05-31.", got)
}

func TestHoldingsListUnusableCapsAfterFive(t *testing.T) {
	day := day(t, "2022-12-31")
	faults := make([]usercopy.HoldingsFault, 7)
	for i := range faults {
		faults[i] = usercopy.HoldingsFault{Row: i + 1, Label: "R", Kind: usercopy.HoldingsUnread}
	}
	got := usercopy.HoldingsListUnusable("iShares S&P 100", day, faults)
	require.Contains(t, got, "and 2 more")
	require.NotContains(t, got, "row 6")
}

func TestHoldingsAsOfSentences(t *testing.T) {
	t.Parallel()
	dated := day(t, "2025-12-10")
	require.Equal(t,
		"Couldn't create backtest 'demo': a holdings list has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.BacktestHoldingsAsOfMissing("demo"))
	require.Equal(t,
		"The IVV holdings list has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsAsOfMissing("IVV", time.Time{}))
	require.Equal(t,
		"The IVV holdings list downloaded for 2025-12-10 has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsAsOfMissing("IVV", dated))
	require.Equal(t,
		"The iShares holdings list has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsAsOfMissing("", time.Time{}))
	require.Equal(t,
		"The iShares holdings list downloaded for 2025-12-10 has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		usercopy.HoldingsAsOfMissing("", dated))
}

func TestETFHoldingsGapRangeAndMonth(t *testing.T) {
	got := usercopy.ETFHoldingsGap("iShares S&P 100", []time.Time{
		day(t, "2020-04-30"), day(t, "2020-01-31"), day(t, "2020-02-29"),
	})
	require.Equal(t, "iShares S&P 100 has no holdings list for 2020-01-31 to 2020-02-29 and 2020-04-30. "+
		"Choose dates that don't include 2020-01-31 to 2020-02-29 or 2020-04-30.", got)
}
