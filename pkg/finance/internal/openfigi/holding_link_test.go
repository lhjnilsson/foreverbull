package openfigi

import (
	"context"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

// Recorded 2026-12-13 from api.openfigi.com and Yahoo's chart meta.
// Each case is one holding from the 2022-06-30 iShares S&P 100 list, except WBA.
func TestScreenHoldingAcceptsTheRecordedSP100Rows(t *testing.T) {
	t.Parallel()
	listed := time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)
	cases := []recordedHolding{
		{
			symbol: "IBM", isin: "US4592001014", company: "INTERNATIONAL BUSINESS MACHINES CO",
			yahooName: "International Business Machines Corporation", yahooType: "EQUITY",
			us: rowResult("IBM", "INTL BUSINESS MACHINES CORP", "BBG001S5S399", "BBG000BLNNH6", "Common Stock", "Common Stock"),
		},
		{
			symbol: "LOW", isin: "US5486611073", company: "LOWES COMPANIES INC",
			yahooName: "Lowe's Companies, Inc.", yahooType: "EQUITY",
			us: rowResult("LOW", "LOWE'S COS INC", "BBG001S5SVL3", "BBG000BNDN65", "Common Stock", "Common Stock"),
		},
		{
			symbol: "AMT", isin: "US03027X1000", company: "AMERICAN TOWER REIT CORP",
			yahooName: "American Tower Corporation", yahooType: "EQUITY",
			us: rowResult("AMT", "AMERICAN TOWER CORP", "BBG001S5NPQ6", "BBG000B9XYV2", "REIT", "REIT"),
		},
		{
			symbol: "SPG", isin: "US8288061091", company: "SIMON PROPERTY GROUP REIT INC",
			yahooName: "Simon Property Group, Inc.", yahooType: "EQUITY",
			us: rowResult("SPG", "SIMON PROPERTY GROUP INC", "BBG001S77WM9", "BBG000BJ2D31", "REIT", "REIT"),
		},
		{
			symbol: "XOM", isin: "US30231G1022", company: "EXXON MOBIL CORP",
			yahooName: "ExxonMobil Holdings Corporation", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("XOM", "EXXON MOBIL CORP", "BBG001S69V32", "BBG01496HVL7", "Common Stock", "Common Stock"),
			ticker: rowResult("XOM", "EXXONMOBIL HOLDINGS CORP", "BBG023CY9NL0", "BBG023CY9MM1", "Common Stock", "Common Stock"),
		},
		{
			symbol: "LIN", isin: "IE00BZ12WP82", company: "LINDE PLC",
			yahooName: "Linde plc", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("99952EUR", "LINDE PLC/OLD", "BBG00GVR8YR8", "BBG025PBLKY9", "Common Stock", "Common Stock"),
			ticker: rowResult("LIN", "LINDE PLC", "BBG01FND0CH6", "BBG01FND0CC1", "Common Stock", "Common Stock"),
		},
		{
			symbol: "BLK", isin: "US09247X1019", company: "BLACKROCK INC",
			yahooName: "BlackRock, Inc.", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("BLKUSD", "BLACKROCK INC", "BBG001SDBP55", "BBG001SDBP55", "Common Stock", "Common Stock"),
			ticker: rowResult("BLK", "BLACKROCK INC", "BBG01PSW2WR0", "BBG01PSW2WN4", "Common Stock", "Common Stock"),
		},
		{
			symbol: "HON", isin: "US4385161066", company: "HONEYWELL INTERNATIONAL INC",
			yahooName: "Honeywell International Inc.", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("HON1", "HONEYWELL INTERNATIONAL INC", "BBG001S5X1N1", "BBG000H556T9", "Common Stock", "Common Stock"),
			ticker: rowResult("HON", "HONEYWELL INTERNATIONAL INC", "BBG001S5X1N1", "BBG000H556T9", "Common Stock", "Common Stock"),
		},
		{
			symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
			yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("DDUSD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
			ticker: rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.symbol, func(t *testing.T) {
			t.Parallel()
			tc.unit, tc.close = 100, 100
			screen := recordedScreen(t, tc, listed)
			err := screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company)
			require.NoError(t, err)
		})
	}
}

// WBA is the eleventh name the 2022-05-02..2022-07-29 create hid behind
// "1 more". OpenFIGI's US ticker lookup is "No identifier found." and the
// unlisted US line is still ticker WBA. Yahoo's chart for WBA is 404.
// That refusal stays.
func TestScreenHoldingWalgreensStaysDelisted(t *testing.T) {
	t.Parallel()
	tc := recordedHolding{
		symbol: "WBA", isin: "US9314271084", company: "WALGREEN BOOTS ALLIANCE INC",
		yahooName: "Walgreens Boots Alliance", yahooType: "EQUITY",
		us:       Result{Warning: "No identifier found."},
		venues:   rowResult("0LSZ", "WALGREENS BOOTS ALLIANCE INC", "BBG001S5XBY7", "BBG001S5XBY7", "Common Stock", "Common Stock"),
		ticker:   Result{Warning: "No identifier found."},
		unlisted: rowResult("WBA", "WALGREENS BOOTS ALLIANCE INC", "BBG001S5XBY7", "BBG000BCPH44", "Common Stock", "Common Stock"),
	}
	screen := recordedScreen(t, tc, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	err := screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company)
	require.EqualError(t, err, usercopy.NoLongerListed("oef-2022", "WBA", tc.isin, tc.company))
}

func TestScreenHoldingRejectsADifferentCompanyAndAFund(t *testing.T) {
	t.Parallel()
	listed := time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)
	different := recordedHolding{
		symbol: "ZZ", isin: "US0000000001", company: "ORANGE INC",
		yahooName: "Orange Inc.", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("ZZ", "ORANGE INC", "BBG0000000AA", "BBG0000000AA", "Common Stock", "Common Stock"),
		ticker: rowResult("ZZ", "APPLE INC", "BBG0000000BB", "BBG0000000BB", "Common Stock", "Common Stock"),
	}
	screen := recordedScreen(t, different, listed)
	err := screenHolding(context.Background(), screen, "oef-2022", different.symbol, different.isin, different.company)
	require.EqualError(t, err, usercopy.NoIdentity("oef-2022", "ZZ", usercopy.RoleHolding, "ZZ", ""))

	fund := recordedHolding{
		symbol: "CASH", isin: "US0669224778", company: "BLK CSH FND TREASURY SL AGENCY",
		yahooName: "BlackRock Cash Treasury", yahooType: "EQUITY",
		us: rowResult("XTSLA", "BLCKRCK CASH-TRSRY-SL AGNCY", "BBG000CASH01", "BBG000CASH01", "Open-End Fund", "Mutual Fund"),
	}
	screen = recordedScreen(t, fund, listed)
	err = screenHolding(context.Background(), screen, "oef-2022", fund.symbol, fund.isin, fund.company)
	require.EqualError(t, err, usercopy.TypeDisagreement("oef-2022", "XTSLA", "EQUITY", "Mutual Fund", usercopy.RoleHolding, "CASH", "XTSLA"))
}
