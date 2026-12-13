package openfigi

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestNamesLinkIsTheEqualSetNotNamesMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		left, right string
		match, link bool
	}{
		{"EXXON MOBIL CORP", "EXXONMOBIL HOLDINGS CORP", true, true},
		{"EXXON MOBIL CORPORATION", "EXXON MOBIL CORP", true, true},
		{"LINDE PLC/OLD", "LINDE PLC", true, true},
		{"BLACKROCK INC", "BLACKROCK INC", true, true},
		{"APPLE INC", "APPLE HOSPITALITY REIT INC", true, false},
		{"SHELL PLC", "SHELL MIDSTREAM PARTNERS LP", true, false},
		{"FORD MOTOR CO", "FORD MOTOR CREDIT CO LLC", true, false},
		{"GM CORP", "GM CO", true, false},
		{"AT&T CORP", "AT&T INC", true, false},
		{"EIDP", "DUPONT", false, false},
		{"DOW CHEMICAL", "DOW INC", true, false},
		{"US BANCORP", "BANCORP INC/THE", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.left, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.match, NamesMatch(tc.left, tc.right), "NamesMatch")
			require.Equal(t, tc.link, NamesLink(tc.left, tc.right), "NamesLink")
		})
	}
}

func TestLinkRefusesTheRecordedCollisions(t *testing.T) {
	t.Parallel()
	listed := time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)
	cases := []recordedHolding{
		{
			symbol: "TCPC", isin: "US09247X1019", company: "BLACKROCK INC",
			yahooName: "BlackRock TCP Capital Corp.", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("BLK", "BLACKROCK INC", "BBG001SDBP55", "BBG001SDBP55", "Common Stock", "Common Stock"),
			ticker: rowResult("TCPC", "BLACKROCK TCP CAPITAL CORP", "BBG000TCPC01", "BBG000TCPC01", "Common Stock", "Common Stock"),
			unit:   100, close: 100,
		},
		{
			symbol: "BLK", isin: "US09247X1019", company: "BLACKROCK INC",
			yahooName: "BlackRock Income Trust", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("BLK", "BLACKROCK INC", "BBG001SDBP55", "BBG001SDBP55", "Common Stock", "Common Stock"),
			ticker: trustRow("BLK", "BLACKROCK INCOME TRUST"),
			unit:   100, close: 100,
		},
		{
			symbol: "LIN", isin: "DE0006483001", company: "LINDE AG",
			yahooName: "Linde plc", yahooType: "EQUITY",
			us:     Result{Warning: "No identifier found."},
			venues: rowResult("LIN", "LINDE MATERIAL", "BBG00LINDE01", "BBG00LINDE01", "Common Stock", "Common Stock"),
			ticker: rowResult("LIN", "LINDE PLC", "BBG01FND0CH6", "BBG01FND0CC1", "Common Stock", "Common Stock"),
			unit:   100, close: 100,
		},
		pair("GM", "US37045V1008", "GM CORP", "GM CO"),
		pair("T", "US00206R1023", "AT&T CORP", "AT&T INC"),
		pair("DD", "US26614N1028", "EIDP", "DUPONT"),
		pair("DOW", "US2605571031", "DOW CHEMICAL", "DOW INC"),
		pair("USB", "US9029733048", "US BANCORP", "BANCORP INC/THE"),
		pair("AAPL", "US0378331005", "APPLE INC", "APPLE HOSPITALITY REIT INC"),
		pair("SHEL", "US8226351006", "SHELL PLC", "SHELL MIDSTREAM PARTNERS LP"),
		pair("F", "US3453708600", "FORD MOTOR CO", "FORD MOTOR CREDIT CO LLC"),
	}
	for _, tc := range cases {
		t.Run(tc.symbol+" "+tc.company, func(t *testing.T) {
			t.Parallel()
			screen := recordedScreen(t, tc, listed)
			err := screen.ScreenHolding(context.Background(), "oef-2022", tc.symbol, tc.isin, tc.company)
			require.Error(t, err)
			require.NotContains(t, err.Error(), "name link")
		})
	}
}

func pair(symbol, isin, venueName, tickerName string) recordedHolding {
	return recordedHolding{
		symbol: symbol, isin: isin, company: venueName,
		yahooName: tickerName, yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult(symbol, venueName, "BBG00VENUE01", "BBG00VENUE01", "Common Stock", "Common Stock"),
		ticker: rowResult(symbol, tickerName, "BBG00TICK01", "BBG00TICK01", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
}

func trustRow(ticker, name string) Result {
	return Result{Data: []Row{{
		FIGI: "BBG000TRUST1", Name: name, Ticker: ticker, ExchCode: "US",
		CompositeFIGI: "BBG000TRUST1", ShareClassFIGI: "BBG000TRUST1",
		SecurityType: "Closed-End Fund", SecurityType2: "Closed-End Fund", MarketSector: "Equity",
	}}}
}

func TestEmptyShareClassFIGIsDoNotMatch(t *testing.T) {
	t.Parallel()
	require.False(t, sameShareClass("", ""))
	require.False(t, sameShareClass("  ", ""))
	require.False(t, sameShareClass("BBG00BN961H3", ""))
	require.True(t, sameShareClass("BBG00BN961H3", "BBG00BN961H3"))
	require.False(t, sameShareClass("BBG00BN961H3", "BBG001S5X1N1"))
}

func TestShareClassLinksDDAndHONWhenTheNamesDiffer(t *testing.T) {
	t.Parallel()
	listed := time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)
	require.False(t, NamesLink("DOWDUPONT INC", "DUPONT DE NEMOURS INC"))
	dd := recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DOWDUPONT INC",
		yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("DDUSD", "DOWDUPONT INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		ticker: rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	screen := recordedScreen(t, dd, listed)
	require.NoError(t, screen.ScreenHolding(context.Background(), "oef-2022", dd.symbol, dd.isin, dd.company))
	got := storedNameLink(t, screen, dd.isin)
	require.Equal(t, "share_class", got.Reason)
	require.Equal(t, "BBG00BN961H3", got.VenueShareClassFIGI)
	require.Equal(t, "BBG00BN961H3", got.TickerShareClassFIGI)

	require.False(t, NamesLink("HONEYWELL INTL", "HONEYWELL INTERNATIONAL INC"))
	hon := recordedHolding{
		symbol: "HON", isin: "US4385161066", company: "HONEYWELL INTL",
		yahooName: "Honeywell International Inc.", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("HON1", "HONEYWELL INTL", "BBG001S5X1N1", "BBG000H556T9", "Common Stock", "Common Stock"),
		ticker: rowResult("HON", "HONEYWELL INTERNATIONAL INC", "BBG001S5X1N1", "BBG000H556T9", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	screen = recordedScreen(t, hon, listed)
	require.NoError(t, screen.ScreenHolding(context.Background(), "oef-2022", hon.symbol, hon.isin, hon.company))
	got = storedNameLink(t, screen, hon.isin)
	require.Equal(t, "share_class", got.Reason)
	require.Equal(t, "BBG001S5X1N1", got.VenueShareClassFIGI)
	require.Equal(t, "BBG001S5X1N1", got.TickerShareClassFIGI)
}

func TestEmptyFIGIsAreRefusedEvenWhenTheNamesAndPriceAgree(t *testing.T) {
	t.Parallel()
	tc := recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
		yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("DDUSD", "DUPONT DE NEMOURS INC", "", "BBG00BN961G4", "Common Stock", "Common Stock"),
		ticker: rowResult("DD", "DUPONT DE NEMOURS INC", "", "BBG00BN961G4", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	screen := recordedScreen(t, tc, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	err := screen.ScreenHolding(context.Background(), "oef-2022", tc.symbol, tc.isin, tc.company)
	require.Error(t, err)
}

func TestDifferentFIGIsStillNeedNamesAndPrice(t *testing.T) {
	t.Parallel()
	listed := time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC)
	miss := recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DOWDUPONT INC",
		yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("DDUSD", "DOWDUPONT INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		ticker: rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00OTHER01", "BBG00OTHER01", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	require.False(t, NamesLink(miss.venues.Data[0].Name, miss.ticker.Data[0].Name))
	screen := recordedScreen(t, miss, listed)
	require.Error(t, screen.ScreenHolding(context.Background(), "oef-2022", miss.symbol, miss.isin, miss.company))

	named := recordedHolding{
		symbol: "XOM", isin: "US30231G1022", company: "EXXON MOBIL CORP",
		yahooName: "ExxonMobil Holdings Corporation", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("XOM", "EXXON MOBIL CORP", "BBG001S69V32", "BBG01496HVL7", "Common Stock", "Common Stock"),
		ticker: rowResult("XOM", "EXXONMOBIL HOLDINGS CORP", "BBG023CY9NL0", "BBG023CY9MM1", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	screen = recordedScreen(t, named, listed)
	require.NoError(t, screen.ScreenHolding(context.Background(), "oef-2022", named.symbol, named.isin, named.company))
	got := storedNameLink(t, screen, named.isin)
	require.Equal(t, "name", got.Reason)
	require.Equal(t, "BBG001S69V32", got.VenueShareClassFIGI)
	require.Equal(t, "BBG023CY9NL0", got.TickerShareClassFIGI)
}

func storedNameLink(t *testing.T, screen *Screen, isin string) storedLink {
	t.Helper()
	obs, ok, err := screen.resolver.store.Newest(context.Background(), nameLinkResolver, isin)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "ok", obs.Status)
	var row storedLink
	require.NoError(t, json.Unmarshal(obs.Response, &row))
	return row
}

func TestGermanISINDoesNotLinkToLindeWhenThePriceAgrees(t *testing.T) {
	t.Parallel()
	const isin = "DE0006483001"
	screen := recordedScreen(t, recordedHolding{
		symbol: "LIN", isin: isin, company: "LINDE PLC",
		yahooName: "Linde plc", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("LIN", "LINDE PLC/OLD", "BBG00GVR8YR8", "BBG025PBLKY9", "Common Stock", "Common Stock"),
		ticker: rowResult("LIN", "LINDE PLC", "BBG01FND0CH6", "BBG01FND0CC1", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	asOf := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	err := screen.ScreenHoldings(context.Background(), "oef-2022", []usercopy.HoldingLine{{
		FileSymbol: "LIN", ISIN: isin, Company: "LINDE PLC", Currency: "EUR",
		UnitPrice: 100, AsOf: asOf,
		Prices: []usercopy.PriceOn{{AsOf: asOf, Unit: 100, Currency: "EUR"}},
	}})
	require.Error(t, err)
	require.NotEqual(t, usercopy.NoLongerListed("oef-2022", "LIN", isin, "LINDE PLC"), err.Error())
}

func TestLinkRefusesAPriceOutsideTwoPercent(t *testing.T) {
	t.Parallel()
	tc := recordedHolding{
		symbol: "XOM", isin: "US30231G1022", company: "EXXON MOBIL CORP",
		yahooName: "ExxonMobil Holdings Corporation", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("XOM", "EXXON MOBIL CORP", "BBG001S69V32", "BBG01496HVL7", "Common Stock", "Common Stock"),
		ticker: rowResult("XOM", "EXXONMOBIL HOLDINGS CORP", "BBG023CY9NL0", "BBG023CY9MM1", "Common Stock", "Common Stock"),
		unit:   100, close: 80,
	}
	screen := recordedScreen(t, tc, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	err := screen.ScreenHolding(context.Background(), "oef-2022", tc.symbol, tc.isin, tc.company)
	require.Error(t, err)
	require.NotEqual(t, usercopy.NoLongerListed("oef-2022", "XOM", tc.isin, tc.company), err.Error())
}
