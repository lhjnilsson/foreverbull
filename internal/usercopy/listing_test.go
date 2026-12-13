package usercopy_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
)

func TestOffMarketHoldingsNamesOneSymbol(t *testing.T) {
	t.Parallel()
	got := usercopy.OffMarketHoldings("sweden", "the United States", "USD", []string{"SPOT"})
	require.Equal(t, "Couldn't create backtest 'sweden': the fund holds SPOT, which isn't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again.", got)
}

func TestOffMarketHoldingsNamesTwoSymbols(t *testing.T) {
	t.Parallel()
	got := usercopy.OffMarketHoldings("sweden", "the United States", "USD", []string{"SPOT", "ERIC"})
	require.Equal(t, "Couldn't create backtest 'sweden': the fund holds ERIC and SPOT, which aren't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again.", got)
}

func TestOffMarketHoldingsCapsAtFive(t *testing.T) {
	t.Parallel()
	many := []string{"VOLV-B", "SPOT", "SAND", "ERIC", "ABB"}
	for i := 0; i < 212; i++ {
		many = append(many, "X")
	}
	got := usercopy.OffMarketHoldings("sweden", "the United States", "USD", many)
	require.Contains(t, got, "the fund holds ABB, ERIC, SAND, SPOT, VOLV-B and 212 more stocks, which aren't listed in the United States (USD).")

	six := []string{"F", "E", "D", "C", "B", "A"}
	got = usercopy.OffMarketHoldings("sweden", "the United States", "USD", six)
	require.Contains(t, got, "the fund holds A, B, C, D, E and 1 more stock, which aren't listed in the United States (USD).")
}

func TestOffMarketBenchmarkNamesTheSymbol(t *testing.T) {
	t.Parallel()
	got := usercopy.OffMarketBenchmark("sweden", "EWD", "the United States", "USD")
	require.Equal(t, "Couldn't create backtest 'sweden': the benchmark EWD isn't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a benchmark listed in the United States, then run `fbull backtest create` again.", got)
}

func TestListingPinMissingOnlyMatchesHoldings(t *testing.T) {
	t.Parallel()
	got := usercopy.ListingPin("us-names", "the United States", "USD", []string{"AAPL"}, nil)
	require.Equal(t, "Couldn't create backtest 'us-names': the fund holds AAPL, which isn't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again.", got)
}

func TestListingPinAmbiguousOnly(t *testing.T) {
	t.Parallel()
	got := usercopy.ListingPin("us-names", "the United States", "USD", nil, []string{"SAP"})
	require.Equal(t, "Couldn't create backtest 'us-names': the fund holds SAP, which has more than one listing in the United States (USD), so foreverbull can't tell which one to use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)

	plural := usercopy.ListingPin("us-names", "the United States", "USD", nil, []string{"SHEL", "SAP"})
	require.Contains(t, plural, "the fund holds SAP and SHEL, which have more than one listing in the United States (USD), so foreverbull can't tell which one to use.")
}

func TestListingPinCombined(t *testing.T) {
	t.Parallel()
	got := usercopy.ListingPin("us-names", "the United States", "USD", []string{"AAPL"}, []string{"SAP"})
	require.Equal(t, "Couldn't create backtest 'us-names': the fund holds AAPL, which isn't listed in the United States (USD), and SAP, which has more than one listing there. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)

	plural := usercopy.ListingPin("us-names", "the United States", "USD", []string{"MSFT", "AAPL"}, []string{"SHEL", "SAP"})
	require.Contains(t, plural, "the fund holds AAPL and MSFT, which aren't listed in the United States (USD), and SAP and SHEL, which have more than one listing there.")
}

func TestMappingUnusableNamesTheISIN(t *testing.T) {
	t.Parallel()
	got := usercopy.MappingUnusable("one-bad", []string{"US0378331005"})
	require.Equal(t, "Couldn't create backtest 'one-bad': the fund holds US0378331005, an ISIN foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)

	got = usercopy.MappingUnusable("two-bad", []string{"US5949181045", "US0378331005"})
	require.Equal(t, "Couldn't create backtest 'two-bad': the fund holds US0378331005 and US5949181045, ISINs foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)

	many := []string{"US88160R1014", "US5949181045", "US30303M1027", "US0231351067", "US0378331005", "IE00B4BNMY34"}
	got = usercopy.MappingUnusable("many-bad", many)
	require.Equal(t, "Couldn't create backtest 'many-bad': the fund holds IE00B4BNMY34, US0231351067, US0378331005, US30303M1027, US5949181045 and 1 more ISIN, which foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)

	extra := append(append([]string{}, many...), "US0000000010")
	got = usercopy.MappingUnusable("cap-bad", extra)
	require.Contains(t, got, "and 2 more ISINs, which foreverbull can't use")

	got = usercopy.MappingUnusable("none-bad", nil)
	require.Equal(t, "Couldn't create backtest 'none-bad': the fund holds an ISIN foreverbull can't use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)
}

func TestListingRaceNamesTheSymbol(t *testing.T) {
	t.Parallel()
	got := usercopy.ListingRace("demo", "SAP")
	require.Equal(t, "Couldn't create backtest 'demo': another backtest that was being created at the same time also saved a listing for SAP. The backtest wasn't saved. Wait for the other `fbull backtest create` to finish, then run `fbull backtest create` again.", got)
}

func TestInstrumentNotStoredNamesTheISIN(t *testing.T) {
	t.Parallel()
	got := usercopy.InstrumentNotStored("amd-later", "US0079031078")
	require.Equal(t, "Couldn't create backtest 'amd-later': foreverbull couldn't find its own record for US0079031078 while checking the fund's stocks. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", got)
	require.NotContains(t, got, "no rows")
}

func TestMappingUncheckedAsksToWait(t *testing.T) {
	t.Parallel()
	got := usercopy.MappingUnchecked("one-wait", []string{"US0378331005"})
	require.Equal(t, "Couldn't create backtest 'one-wait': foreverbull hasn't finished looking up US0378331005 yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.", got)
	got = usercopy.MappingUnchecked("two-wait", []string{"US5949181045", "US0378331005"})
	require.Equal(t, "Couldn't create backtest 'two-wait': foreverbull hasn't finished looking up US0378331005 and US5949181045 yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.", got)
	many := []string{"US88160R1014", "US5949181045", "US30303M1027", "US0231351067", "US0378331005", "IE00B4BNMY34"}
	got = usercopy.MappingUnchecked("many-wait", many)
	require.Equal(t, "Couldn't create backtest 'many-wait': foreverbull hasn't finished looking up IE00B4BNMY34, US0231351067, US0378331005, US30303M1027, US5949181045 and 1 more ISIN yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.", got)
	extra := append(append([]string{}, many...), "US0000000010")
	got = usercopy.MappingUnchecked("cap-wait", extra)
	require.Contains(t, got, "and 2 more ISINs yet")
	got = usercopy.MappingUnchecked("none-wait", nil)
	require.Equal(t, "Couldn't create backtest 'none-wait': foreverbull hasn't finished looking up the fund's stocks yet. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.", got)
}

func TestListingPinFallbacks(t *testing.T) {
	t.Parallel()
	missing := usercopy.OffMarketHoldings("us-names", "the United States", "USD", nil)
	require.Equal(t, "Couldn't create backtest 'us-names': the fund holds a stock that isn't listed in the United States (USD). foreverbull runs each backtest in one market. The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again.", missing)

	ambiguous := usercopy.ListingPin("us-names", "the United States", "USD", nil, []string{})
	require.Equal(t, "Couldn't create backtest 'us-names': the fund holds a stock that has more than one listing in the United States (USD), so foreverbull can't tell which one to use. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", ambiguous)

	none := usercopy.ListingPin("us-names", "the United States", "USD", nil, nil)
	require.Equal(t, "Couldn't create backtest 'us-names': the fund holds a stock that has no single listing in the United States (USD). The backtest wasn't saved. Choose a fund that holds only stocks listed in the United States, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.", none)
}
