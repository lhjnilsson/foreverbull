package usercopy

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestIdentitySentences(t *testing.T) {
	t.Parallel()
	require.Equal(t,
		"Couldn't create backtest 'demo': S was first listed on 2021-06-30, after this backtest starts on 2015-01-02, so foreverbull can't use it for this window. The backtest wasn't saved. Start the backtest on 2021-06-30 or later, or, if you meant an earlier company that traded as S, use that company's current ticker. Then run `fbull backtest create` again.",
		ListedAfterWindow("demo", "S", "2021-06-30", "2015-01-02"))
	require.Equal(t,
		"Couldn't create backtest 'fb-2015': FB was first listed on 2025-06-26, after this backtest starts on 2015-01-02, so foreverbull can't use it for this window. The backtest wasn't saved. Meta Platforms, which traded as FB, now trades as META. Use META, or start the backtest on 2025-06-26 or later, then run `fbull backtest create` again.",
		ListedAfterWindow("fb-2015", "FB", "2025-06-26", "2015-01-02"))
	require.Equal(t,
		"Couldn't create backtest 'x': the fund held ATVI (US00507V1098, ACTIVISION BLIZZARD INC) in this window, but it's no longer listed and foreverbull has no price history for it. The backtest wasn't saved. Start the backtest after the fund stopped holding ATVI, then run `fbull backtest create` again.",
		NoLongerListed("x", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC"))
	longName := strings.Repeat("A", 90)
	require.Equal(t,
		"Couldn't create backtest 'x': the fund held ATVI (US00507V1098, "+strings.Repeat("A", 77)+"...) in this window, but it's no longer listed and foreverbull has no price history for it. The backtest wasn't saved. Start the backtest after the fund stopped holding ATVI, then run `fbull backtest create` again.",
		NoLongerListed("x", "ATVI", "US00507V1098", longName))
	longSymbol := strings.Repeat("B", 90)
	clippedSymbol := strings.Repeat("B", 77) + "..."
	require.Equal(t,
		"Couldn't create backtest 'x': the fund held "+clippedSymbol+" ("+clippedSymbol+", CO) in this window, but it's no longer listed and foreverbull has no price history for it. The backtest wasn't saved. Start the backtest after the fund stopped holding "+clippedSymbol+", then run `fbull backtest create` again.",
		NoLongerListed("x", longSymbol, longSymbol, "CO"))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo lists "+clippedSymbol+" as EQUITY but OpenFIGI lists it as ETP, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. Remove "+clippedSymbol+" from the backtest file's assets, then run `fbull backtest create` again.",
		TypeDisagreement("demo", longSymbol, "EQUITY", "ETP", RoleFile, "", ""))

	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI (api.openfigi.com) didn't respond when foreverbull asked it to identify ZZZZ. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		IdentityUnreachable("demo", "ZZZZ"))
	require.Equal(t,
		"There's 1 more symbol with a problem like the ones above. Fix those, then run `fbull backtest create` again to see it.",
		MoreCauses(1))
	require.Equal(t,
		"There are 2 more symbols with problems like the ones above. Fix those, then run `fbull backtest create` again to see the rest.",
		MoreCauses(2))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI (api.openfigi.com) refused foreverbull's requests because it sent too many, so ZZZZ couldn't be identified. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again. An OpenFIGI API key raises the limit: put it in `.foreverbull/openfigi-api-key`, then run `fbenv create` or `fbenv update` again with the same options.",
		IdentityRateLimited("demo", "ZZZZ"))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI (api.openfigi.com) refused foreverbull's API key, so ZZZZ couldn't be identified. The backtest wasn't saved. Check the key in `.foreverbull/openfigi-api-key`, or delete that file to use OpenFIGI without a key. Then run `fbenv create` or `fbenv update` again with the same options, and run `fbull backtest create` again.",
		IdentityKeyRejected("demo", "ZZZZ"))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI (api.openfigi.com) didn't accept foreverbull's request to identify ZZZZ. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		IdentityRequestRejected("demo", "ZZZZ"))

	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo lists AAPL as EQUITY but OpenFIGI lists it as ETP, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. Remove AAPL from the backtest file's assets, then run `fbull backtest create` again.",
		TypeDisagreement("demo", "AAPL", "EQUITY", "ETP", RoleFile, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo lists SPY as EQUITY but OpenFIGI lists it as ETP, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. Set `benchmark` in the backtest file to another US-listed symbol, such as IVV, then run `fbull backtest create` again.",
		TypeDisagreement("demo", "SPY", "EQUITY", "ETP", RoleBenchmark, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo lists QQQ as EQUITY but OpenFIGI lists it as ETP, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. Set `benchmark` in the backtest file to another US-listed symbol, such as SPY, then run `fbull backtest create` again.",
		TypeDisagreement("demo", "QQQ", "EQUITY", "ETP", RoleBenchmark, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo lists META as EQUITY but OpenFIGI lists it as ETP, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. The fund held FB (now META) in this window, so it can't be left out. Start the backtest on a different date, or use a different fund, then run `fbull backtest create` again.",
		TypeDisagreement("demo", "META", "EQUITY", "ETP", RoleHolding, "FB", "META"))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo lists AAPL as EQUITY but OpenFIGI lists it as ETP, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. The fund held AAPL in this window, so it can't be left out. Start the backtest on a different date, or use a different fund, then run `fbull backtest create` again.",
		TypeDisagreement("demo", "AAPL", "EQUITY", "ETP", RoleHolding, "AAPL", "AAPL"))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo lists OEF as EQUITY but OpenFIGI lists it as ETP, so foreverbull can't be sure they're the same instrument. The backtest wasn't saved. The fund's benchmark is OEF, so it can't be left out. Use a different fund, then run `fbull backtest create` again.",
		TypeDisagreement("demo", "OEF", "EQUITY", "ETP", RoleFundBenchmark, "", ""))

	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo names AAPL 'Apple Inc.' but OpenFIGI names it 'ORANGE INC', so foreverbull can't be sure they're the same company. The backtest wasn't saved. Remove AAPL from the backtest file's assets, then run `fbull backtest create` again.",
		NameDisagreement("demo", "AAPL", "Apple Inc.", "ORANGE INC", RoleFile, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo names SPY 'Apple Inc.' but OpenFIGI names it 'ORANGE INC', so foreverbull can't be sure they're the same company. The backtest wasn't saved. Set `benchmark` in the backtest file to another US-listed symbol, such as IVV, then run `fbull backtest create` again.",
		NameDisagreement("demo", "SPY", "Apple Inc.", "ORANGE INC", RoleBenchmark, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo names META 'Apple Inc.' but OpenFIGI names it 'ORANGE INC', so foreverbull can't be sure they're the same company. The backtest wasn't saved. The fund held FB (now META) in this window, so it can't be left out. Start the backtest on a different date, or use a different fund, then run `fbull backtest create` again.",
		NameDisagreement("demo", "META", "Apple Inc.", "ORANGE INC", RoleHolding, "FB", "META"))
	clipped := strings.Repeat("B", 77) + "..."
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo names AAPL '"+clipped+"' but OpenFIGI names it '"+clipped+"', so foreverbull can't be sure they're the same company. The backtest wasn't saved. Remove AAPL from the backtest file's assets, then run `fbull backtest create` again.",
		NameDisagreement("demo", "AAPL", strings.Repeat("B", 90), strings.Repeat("B", 90), RoleFile, "", ""))

	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI finds more than one US share class for BRK, so foreverbull won't pick one. The backtest wasn't saved. Use the ticker of the share class you want, such as BRK-B rather than BRK, then run `fbull backtest create` again.",
		AmbiguousIdentity("demo", "BRK", RoleFile, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI finds more than one US share class for SPY, so foreverbull won't pick one. The backtest wasn't saved. Set `benchmark` in the backtest file to another US-listed symbol, such as IVV, then run `fbull backtest create` again.",
		AmbiguousIdentity("demo", "SPY", RoleBenchmark, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI finds more than one US share class for META, so foreverbull won't pick one. The backtest wasn't saved. The fund held FB (now META) in this window, so it can't be left out. Start the backtest on a different date, or use a different fund, then run `fbull backtest create` again.",
		AmbiguousIdentity("demo", "META", RoleHolding, "FB", "META"))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI finds more than one US share class for OEF, so foreverbull won't pick one. The backtest wasn't saved. The fund's benchmark is OEF, so it can't be left out. Use a different fund, then run `fbull backtest create` again.",
		AmbiguousIdentity("demo", "OEF", RoleFundBenchmark, "", ""))

	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI has no US listing for ZZZZ, so foreverbull can't follow it across ticker changes. The backtest wasn't saved. Check the spelling of ZZZZ. If it's right, remove ZZZZ from the backtest file's assets, then run `fbull backtest create` again.",
		NoIdentity("demo", "ZZZZ", RoleFile, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI has no US listing for SPY, so foreverbull can't follow it across ticker changes. The backtest wasn't saved. Check the spelling of SPY. If it's right, set `benchmark` in the backtest file to another US-listed symbol, such as IVV, then run `fbull backtest create` again.",
		NoIdentity("demo", "SPY", RoleBenchmark, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI has no US listing for QQQ, so foreverbull can't follow it across ticker changes. The backtest wasn't saved. Check the spelling of QQQ. If it's right, set `benchmark` in the backtest file to another US-listed symbol, such as SPY, then run `fbull backtest create` again.",
		NoIdentity("demo", "QQQ", RoleBenchmark, "", ""))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI has no US listing for FB, so foreverbull can't follow it across ticker changes. The backtest wasn't saved. The fund held FB (now META) in this window, so it can't be left out. Start the backtest on a different date, or use a different fund, then run `fbull backtest create` again.",
		NoIdentity("demo", "FB", RoleHolding, "FB", "META"))
	require.Equal(t,
		"Couldn't create backtest 'demo': OpenFIGI has no US listing for OEF, so foreverbull can't follow it across ticker changes. The backtest wasn't saved. The fund's benchmark is OEF, so it can't be left out. Use a different fund, then run `fbull backtest create` again.",
		NoIdentity("demo", "OEF", RoleFundBenchmark, "", ""))

	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo didn't return a closing price for GE, so foreverbull can't confirm it's the same stock the fund holds. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		CloseNotReturned("demo", "GE"))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo has no closing price for GE within five trading days of 2022-12-30, so foreverbull can't confirm it's the same stock the fund holds. The backtest wasn't saved. Choose another fund, then run `fbull backtest create` again. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		CloseOutsideLookback("demo", "GE", time.Date(2022, 12, 30, 0, 0, 0, 0, time.UTC)))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo didn't respond when foreverbull checked AAPL. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.",
		QuoteUnavailable("demo", "AAPL"))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo's answer for AAPL has no longName, so foreverbull can't check it. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		ChartAnswerMissing("demo", "AAPL", "longName"))
	require.Equal(t,
		"Couldn't create backtest 'demo': yahoo's answer for AAPL has no firstTradeDate, so foreverbull can't check it. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		ChartAnswerMissing("demo", "AAPL", "firstTradeDate"))
	require.Equal(t,
		"Couldn't create backtest 'demo': it has no start date, so foreverbull can't check the symbols. The backtest wasn't saved. Check that the backtest file has at least one period and that each period has a `start_date`, then run `fbull backtest create` again.",
		NoStartDate("demo"))
}
