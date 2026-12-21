package openfigi

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
			err := screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company)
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
	require.NoError(t, screenHolding(context.Background(), screen, "oef-2022", dd.symbol, dd.isin, dd.company))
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
	require.NoError(t, screenHolding(context.Background(), screen, "oef-2022", hon.symbol, hon.isin, hon.company))
	got = storedNameLink(t, screen, hon.isin)
	require.Equal(t, "share_class", got.Reason)
	require.Equal(t, "BBG001S5X1N1", got.VenueShareClassFIGI)
	require.Equal(t, "BBG001S5X1N1", got.TickerShareClassFIGI)
}

// Recorded 2026-12-13 from api.openfigi.com. ID_ISIN US26614N1028 with
// exchCode US is "No identifier found." Without exchCode there are 19
// equity rows: 18 share BBG00BN961H3 and one has no shareClassFIGI.
// TICKER DD with exchCode US is that same class.
func TestDDLinkReplaysTheLiveOpenFIGIShape(t *testing.T) {
	t.Parallel()
	type listing struct {
		figi, ticker, share, exch string
	}
	live := []listing{
		{"BBG00HM7NY11", "DWDPEUR", "BBG00BN961H3", "EO"},
		{"BBG00HM7NY84", "DWDPEUR", "BBG00BN961H3", "XE"},
		{"BBG00HM7NY93", "DWDPEUR", "BBG00BN961H3", "XJ"},
		{"BBG00HM7NYL9", "DWDPEUR", "BBG00BN961H3", "E1"},
		{"BBG00JPY9YJ2", "DWDPGBP", "BBG00BN961H3", "X2"},
		{"BBG00JPY9YT1", "DWDPGBP", "BBG00BN961H3", "XE"},
		{"BBG00JPY9YV8", "DWDPGBP", "BBG00BN961H3", "XJ"},
		{"BBG00JPY9Z45", "DWDPGBP", "BBG00BN961H3", "E1"},
		{"BBG00Q6SF882", "DWDPGBP", "BBG00BN961H3", "X2"},
		{"BBG00Y448GB6", "DDUSD", "BBG00BN961H3", "X2"},
		{"BBG00Y448GJ8", "DDUSD", "BBG00BN961H3", "XE"},
		{"BBG00YJ73T39", "DWDPGUSD", "BBG00BN961H3", "X9"},
		{"BBG00YM26SP1", "DWDPEUR", "BBG00BN961H3", "X9"},
		{"BBG00ZWGRZ95", "DWDPRUB", "", "X2"},
		{"BBG00ZWGS2Q8", "DWDPRUB", "BBG00BN961H3", "XE"},
		{"BBG00ZWGS9G4", "DWDPRUB", "BBG00BN961H3", "E1"},
		{"BBG025PBNLM8", "DD1GBP", "BBG00BN961H3", "ER"},
		{"BBG0261FSKH6", "DD1", "BBG00BN961H3", "ER"},
		{"BBG0261FT8H2", "DD1EUR", "BBG00BN961H3", "ER"},
	}
	rows := make([]Row, len(live))
	blank := 0
	for i, row := range live {
		if row.share == "" {
			blank++
		}
		rows[i] = Row{
			FIGI: row.figi, Ticker: row.ticker, Name: "DUPONT DE NEMOURS INC",
			ExchCode: row.exch, ShareClassFIGI: row.share, CompositeFIGI: "BBG00BN961G4",
			SecurityType: "Common Stock", SecurityType2: "Common Stock", MarketSector: "Equity",
		}
	}
	require.Equal(t, 1, blank)
	tc := recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
		yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: Result{Data: rows},
		ticker: rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		unit:   67.85, close: 67.85,
	}
	screen := recordedScreen(t, tc, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	require.NoError(t, screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company))
	got := storedNameLink(t, screen, tc.isin)
	require.Equal(t, "share_class", got.Reason)
	require.Equal(t, "BBG00BN961H3", got.VenueShareClassFIGI)
	require.Equal(t, "BBG00BN961H3", got.TickerShareClassFIGI)
	require.Equal(t, []string{"BBG00ZWGRZ95"}, got.IgnoredBlankFIGIs)
}

func TestAllBlankISINShareClassesAreRefused(t *testing.T) {
	t.Parallel()
	tc := recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
		yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
		us: Result{Warning: "No identifier found."},
		venues: Result{Data: []Row{{
			FIGI: "BBG00ZWGRZ95", Ticker: "DWDPRUB", Name: "DUPONT DE NEMOURS INC",
			ExchCode: "X2", ShareClassFIGI: "", CompositeFIGI: "BBG00BN961G4",
			SecurityType: "Common Stock", SecurityType2: "Common Stock", MarketSector: "Equity",
		}}},
		ticker: rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	screen := recordedScreen(t, tc, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	require.Error(t, screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company))
	obs, ok, err := screen.resolver.store.Newest(context.Background(), nameLinkResolver, tc.isin)
	require.NoError(t, err)
	if ok {
		require.NotEqual(t, "ok", obs.Status)
	}
}

func TestSeveralTickerRowsOfDifferentClassesAreRefused(t *testing.T) {
	t.Parallel()
	screen := recordedScreen(t, recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
		yahooName: "DUPONT DE NEMOURS INC", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		ticker: Result{Data: []Row{
			tickerClassRow("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "BBG00LISTING1"),
			tickerClassRow("DD", "DUPONT DE NEMOURS INC", "BBG00OTHER01", "BBG00OTHER01", "BBG00LISTING2"),
		}},
		unit: 100, close: 100,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	require.Error(t, screenHolding(context.Background(), screen, "oef-2022", "DD", "US26614N1028", "DUPONT DE NEMOURS INC"))
	obs, ok, err := screen.resolver.store.Newest(context.Background(), nameLinkResolver, "US26614N1028")
	require.NoError(t, err)
	require.True(t, ok)
	require.NotEqual(t, "ok", obs.Status)
}

func TestSeveralTickerRowsOfOneClassAreAccepted(t *testing.T) {
	t.Parallel()
	screen := recordedScreen(t, recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
		yahooName: "DUPONT DE NEMOURS INC", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		ticker: Result{Data: []Row{
			tickerClassRow("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00COMP0001", "BBG00LISTING1"),
			tickerClassRow("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00COMP0002", "BBG00LISTING2"),
		}},
		unit: 100, close: 100,
	}, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	require.NoError(t, screenHolding(context.Background(), screen, "oef-2022", "DD", "US26614N1028", "DUPONT DE NEMOURS INC"))
	got := storedNameLink(t, screen, "US26614N1028")
	require.Equal(t, "share_class", got.Reason)
	require.Equal(t, "BBG00BN961H3", got.TickerShareClassFIGI)
}

func TestStaleTickerRowsStillLinkWhenOpenFIGIIsRateLimited(t *testing.T) {
	t.Parallel()
	limited := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if limited {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		_ = json.NewEncoder(w).Encode([]Result{openFIGIJobResult(t, body)})
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	now := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	resolver := NewResolver(client, &Memory{})
	resolver.now = func() time.Time { return now }
	var buf strings.Builder
	resolver.log = logTo(&buf)
	screen := NewScreen(resolver, &symbolCharts{
		listed: now, names: map[string]string{"DD": "DUPONT DE NEMOURS INC"},
		types: map[string]string{"DD": "EQUITY"}, close: 100, unit: 100,
	})
	require.NoError(t, screenHolding(context.Background(), screen, "oef-2022", "DD", "US26614N1028", "DUPONT DE NEMOURS INC"))
	stored, ok, err := resolver.store.Newest(context.Background(), ResolverName, "TICKER|DD|US")
	require.NoError(t, err)
	require.True(t, ok)
	now = now.Add(48 * time.Hour)
	limited = true
	require.NoError(t, screenHolding(context.Background(), screen, "oef-2022", "DD", "US26614N1028", "DUPONT DE NEMOURS INC"))
	require.Contains(t, buf.String(), "openfigi rate limited the request; using the stored ticker")
	again, ok, err := resolver.store.Newest(context.Background(), ResolverName, "TICKER|DD|US")
	require.NoError(t, err)
	require.True(t, ok)
	require.True(t, again.FetchedAt.Equal(stored.FetchedAt))
}

func TestTickerRateLimitWithNoCacheIsTheNamedRefusal(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			t.Errorf("read: %v", err)
			return
		}
		var jobs []struct {
			IDType string `json:"idType"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) != 1 {
			t.Errorf("jobs: %s", body)
			return
		}
		if jobs[0].IDType == "TICKER" {
			http.Error(w, "slow down", http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode([]Result{openFIGIJobResult(t, body)})
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, &Memory{})
	screen := NewScreen(resolver, &symbolCharts{
		listed: time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC),
		names:  map[string]string{"DD": "DUPONT DE NEMOURS INC"},
		types:  map[string]string{"DD": "EQUITY"}, close: 100, unit: 100,
	})
	err = screenHolding(context.Background(), screen, "oef-2022", "DD", "US26614N1028", "DUPONT DE NEMOURS INC")
	require.EqualError(t, err, usercopy.IdentityRateLimited("oef-2022", "DD"))
	_, ok, storeErr := resolver.store.Newest(context.Background(), ResolverName, "TICKER|DD|US")
	require.NoError(t, storeErr)
	require.False(t, ok)
}

func openFIGIJobResult(t *testing.T, body []byte) Result {
	t.Helper()
	var jobs []struct {
		IDType   string `json:"idType"`
		IDValue  string `json:"idValue"`
		ExchCode string `json:"exchCode"`
	}
	require.NoError(t, json.Unmarshal(body, &jobs))
	require.Len(t, jobs, 1)
	switch jobs[0].IDType + "|" + jobs[0].IDValue + "|" + jobs[0].ExchCode {
	case "ID_ISIN|US26614N1028|US":
		return Result{Warning: "No identifier found."}
	case "ID_ISIN|US26614N1028|":
		return rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock")
	case "TICKER|DD|US":
		return rowResult("DD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock")
	default:
		t.Fatalf("unexpected job %s", body)
		return Result{}
	}
}

func tickerClassRow(ticker, name, share, composite, figi string) Row {
	return Row{
		FIGI: figi, Name: name, Ticker: ticker, ExchCode: "US",
		CompositeFIGI: composite, ShareClassFIGI: share,
		SecurityType: "Common Stock", SecurityType2: "Common Stock", MarketSector: "Equity",
	}
}

func TestBlankTickerShareClassIsRefused(t *testing.T) {
	t.Parallel()
	tc := recordedHolding{
		symbol: "DD", isin: "US26614N1028", company: "DUPONT DE NEMOURS INC",
		yahooName: "DuPont de Nemours, Inc.", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("DDUSD", "DUPONT DE NEMOURS INC", "BBG00BN961H3", "BBG00BN961G4", "Common Stock", "Common Stock"),
		ticker: rowResult("DD", "DUPONT DE NEMOURS INC", "", "BBG00BN961G4", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	screen := recordedScreen(t, tc, time.Date(1980, 12, 12, 0, 0, 0, 0, time.UTC))
	require.Error(t, screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company))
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
	err := screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company)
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
	require.Error(t, screenHolding(context.Background(), screen, "oef-2022", miss.symbol, miss.isin, miss.company))

	named := recordedHolding{
		symbol: "XOM", isin: "US30231G1022", company: "EXXON MOBIL CORP",
		yahooName: "ExxonMobil Holdings Corporation", yahooType: "EQUITY",
		us:     Result{Warning: "No identifier found."},
		venues: rowResult("XOM", "EXXON MOBIL CORP", "BBG001S69V32", "BBG01496HVL7", "Common Stock", "Common Stock"),
		ticker: rowResult("XOM", "EXXONMOBIL HOLDINGS CORP", "BBG023CY9NL0", "BBG023CY9MM1", "Common Stock", "Common Stock"),
		unit:   100, close: 100,
	}
	screen = recordedScreen(t, named, listed)
	require.NoError(t, screenHolding(context.Background(), screen, "oef-2022", named.symbol, named.isin, named.company))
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

func TestLinkRefusesAnIrishISINThatIsNotLinde(t *testing.T) {
	t.Parallel()
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		http.Error(w, "no", http.StatusInternalServerError)
	}))
	t.Cleanup(srv.Close)
	client, err := NewClient(ClientOptions{BaseURL: srv.URL})
	require.NoError(t, err)
	resolver := NewResolver(client, nil)
	points := []linkPrice{{Unit: 100, Close: 100}}

	id, ok, err := resolver.linkFileTicker(context.Background(), "IE00B4BNMY34", "CSPX", "ISHARES CORE", "USD", points)
	require.NoError(t, err)
	require.False(t, ok)
	require.Empty(t, id.Ticker)
	require.Zero(t, calls.Load())

	_, _, err = resolver.linkFileTicker(context.Background(), lindeISIN, "LIN", "LINDE PLC", "USD", points)
	require.Error(t, err)
	require.Equal(t, int32(1), calls.Load())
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
	err := screenHolding(context.Background(), screen, "oef-2022", tc.symbol, tc.isin, tc.company)
	require.Error(t, err)
	require.NotEqual(t, usercopy.NoLongerListed("oef-2022", "XOM", tc.isin, tc.company), err.Error())
}
