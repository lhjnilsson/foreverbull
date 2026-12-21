package dependency

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func testDate(t *testing.T, s string) time.Time {
	t.Helper()
	d, err := time.Parse("2006-01-02", s)
	require.NoError(t, err)
	return d
}

func holdingsJSON(t *testing.T, rows [][]interface{}) []byte {
	t.Helper()
	body, err := json.Marshal(Response{Data: rows})
	require.NoError(t, err)
	return body
}

func TestListSnapshotDatesUnknownETF(t *testing.T) {
	t.Parallel()

	_, err := NewETFScaper().ListSnapshotDates("unknown", testDate(t, "2022-01-01"), testDate(t, "2022-12-31"))
	require.ErrorContains(t, err, "ETF not found")
}

func TestListSnapshotDatesMonthEndsAndCached(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		calls.Add(1)
	}))
	t.Cleanup(srv.Close)

	cacheDir := t.TempDir()
	cache := &fsSnapshotCache{dir: cacheDir}
	require.NoError(t, cache.store("iShares S&P 100", testDate(t, "2022-06-15"), []byte(`{"aaData":[]}`)))

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    cache,
		client:   srv.Client(),
	}

	dates, err := scraper.ListSnapshotDates("iShares S&P 100", testDate(t, "2022-01-01"), testDate(t, "2022-12-31"))
	require.NoError(t, err)
	require.Equal(t, int32(0), calls.Load())
	require.Len(t, dates, 13)
	require.Equal(t, "20220131", dates[0].Format("20060102"))
	require.Equal(t, "20220615", dates[5].Format("20060102"))
	require.Equal(t, "20220630", dates[6].Format("20060102"))
	require.Equal(t, "20221231", dates[12].Format("20060102"))
}

func TestListSnapshotDatesPartialYear(t *testing.T) {
	t.Parallel()

	scraper := &ISharesETFLoopup{
		products: defaultETFProducts(),
	}
	dates, err := scraper.ListSnapshotDates("iShares S&P 100", testDate(t, "2022-01-15"), testDate(t, "2022-03-15"))
	require.NoError(t, err)
	require.Equal(t, []string{"20220131", "20220228"}, []string{
		dates[0].Format("20060102"),
		dates[1].Format("20060102"),
	})
	require.Len(t, dates, 2)
}

func TestGetSnapshotUnknownETF(t *testing.T) {
	t.Parallel()

	_, err := NewETFScaper().GetSnapshot("unknown", testDate(t, "2022-12-31"))
	require.ErrorContains(t, err, "ETF not found")
}

func TestGetSnapshotEquityOnlyAndCache(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", "US0378331005"},
		{"CASH_USD", "USD Cash", "-", "Cash", "", "", "", "", ""},
		{"BOND", "Some Bond", "Fixed Income", "Fixed Income", "", "", "", "", "US0000000001"},
	})

	var calls atomic.Int32
	var lastAsOf atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		lastAsOf.Store(r.URL.Query().Get("asOfDate"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}

	asOf := testDate(t, "2022-12-31")
	assets, err := scraper.GetSnapshot("iShares S&P 100", asOf)
	require.NoError(t, err)
	require.Equal(t, "20221231", lastAsOf.Load())
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, []Asset{{
		Symbol:    "AAPL",
		Name:      "Apple Inc.",
		Sector:    "Technology",
		AssetType: "Equity",
		ISIN:      "US0378331005",
	}}, assets)

	assets, err = scraper.GetSnapshot("iShares S&P 100", asOf)
	require.NoError(t, err)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, "AAPL", assets[0].Symbol)
	require.Equal(t, "US0378331005", assets[0].ISIN)
}

func TestGetSnapshotTestdataCacheDoesNotHTTP(t *testing.T) {
	t.Parallel()

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": "http://127.0.0.1:1"},
		cache:    &fsSnapshotCache{dir: filepath.Join("testdata", "etf_snapshots")},
		client:   &http.Client{Timeout: time.Nanosecond},
	}

	dec, err := scraper.GetSnapshot("iShares S&P 100", testDate(t, "2022-12-31"))
	require.NoError(t, err)
	require.Equal(t, []Asset{
		{
			Symbol:    "AAPL",
			Name:      "Apple Inc.",
			Sector:    "Technology",
			AssetType: "Equity",
			ISIN:      "US0378331005",
		},
		{
			Symbol:    "FB",
			Name:      "Meta Platforms Inc.",
			Sector:    "Communication",
			AssetType: "Equity",
			ISIN:      "US30303M1027",
		},
	}, dec)

	jan, err := scraper.GetSnapshot("iShares S&P 100", testDate(t, "2023-01-31"))
	require.NoError(t, err)
	require.Equal(t, []Asset{
		{
			Symbol:    "AAPL",
			Name:      "Apple Inc.",
			Sector:    "Technology",
			AssetType: "Equity",
			ISIN:      "US0378331005",
		},
		{
			Symbol:    "META",
			Name:      "Meta Platforms Inc.",
			Sector:    "Communication",
			AssetType: "Equity",
			ISIN:      "US30303M1027",
		},
		{
			Symbol:    "MSFT",
			Name:      "Microsoft Corp.",
			Sector:    "Technology",
			AssetType: "Equity",
			ISIN:      "US5949181045",
		},
	}, jan)
}

func TestGetSnapshotLookbackAndUnpublished(t *testing.T) {
	t.Parallel()

	published := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", "US0378331005"},
	})
	empty := holdingsJSON(t, nil)

	var calls atomic.Int32
	var mu sync.Mutex
	asOfs := make([]string, 0, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		asOf := r.URL.Query().Get("asOfDate")
		mu.Lock()
		asOfs = append(asOfs, asOf)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if asOf == "20221230" {
			_, _ = w.Write(published)
			return
		}
		_, _ = w.Write(empty)
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}

	assets, err := scraper.GetSnapshot("iShares S&P 100", testDate(t, "2022-12-31"))
	require.NoError(t, err)
	mu.Lock()
	require.Equal(t, []string{"20221231", "20221230"}, asOfs)
	mu.Unlock()
	require.Equal(t, int32(2), calls.Load())
	require.Equal(t, "AAPL", assets[0].Symbol)

	assets, err = scraper.GetSnapshot("iShares S&P 100", testDate(t, "2022-12-31"))
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
	require.Equal(t, "US0378331005", assets[0].ISIN)

	emptyScraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	calls.Store(0)
	assets, err = emptyScraper.GetSnapshot("iShares S&P 100", testDate(t, "2021-06-30"))
	require.NoError(t, err)
	require.Empty(t, assets)
	require.Equal(t, int32(snapshotLookbackDays+1), calls.Load())
	require.Less(t, int(calls.Load()), 100)
}

func TestYearOfSnapshotsIsNotDailyScan(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", "US0378331005"},
	})

	var calls atomic.Int32
	var mu sync.Mutex
	asOfs := make([]string, 0, 12)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		mu.Lock()
		asOfs = append(asOfs, r.URL.Query().Get("asOfDate"))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}

	start := testDate(t, "2022-01-01")
	end := testDate(t, "2022-12-31")
	dates, err := scraper.ListSnapshotDates("iShares S&P 100", start, end)
	require.NoError(t, err)
	require.Len(t, dates, 12)

	for _, asOf := range dates {
		assets, err := scraper.GetSnapshot("iShares S&P 100", asOf)
		require.NoError(t, err)
		require.Equal(t, "US0378331005", assets[0].ISIN)
	}

	require.Equal(t, 12, int(calls.Load()))
	require.Less(t, int(calls.Load()), 100)
	mu.Lock()
	require.Equal(t, []string{
		"20220131", "20220228", "20220331", "20220430", "20220531", "20220630",
		"20220731", "20220831", "20220930", "20221031", "20221130", "20221231",
	}, asOfs)
	mu.Unlock()
}

func TestEtfCacheSlug(t *testing.T) {
	t.Parallel()
	require.Equal(t, "iShares_S_P_100", etfCacheSlug("iShares S&P 100"))
}

func TestGetSnapshotHTMLIsAGap(t *testing.T) {
	t.Parallel()

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!DOCTYPE html><html></html>"))
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL + "/ishares-sp-100-etf/1467271812596.ajax"},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}

	assets, err := scraper.GetSnapshot("iShares S&P 100", testDate(t, "2020-01-31"))
	require.NoError(t, err)
	require.Empty(t, assets)
	require.Equal(t, int32(1), calls.Load())
}

func TestLoadSnapshotWindowRejectsLeadingHTMLFromLaterListing(t *testing.T) {
	t.Parallel()

	const isin = "US0378331005"
	body := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", isin},
		{"CASH_USD", "USD Cash", "-", "Cash", "", "", "", "", ""},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("asOfDate") == "20200229" {
			_, _ = w.Write(body)
			return
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!DOCTYPE html><html></html>"))
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	listings, err := LoadSnapshotWindow(scraper, "iShares S&P 100", testDate(t, "2020-01-01"), testDate(t, "2020-02-29"))
	require.Nil(t, listings)
	require.EqualError(t, err, "iShares S&P 100 has no holdings list on or before 2020-01-01. "+
		"The first list was published on 2020-02-29. Choose a start on or after 2020-02-29.")
}

// iShares serves a holdings file for any past as-of, so the last month-end
// before the start is requested with the same asOfDate query as the window.
// The walk stops at the first published file. A month in the window keeps
// its own list.
func TestLoadSnapshotWindowReadsLastListingBeforeStart(t *testing.T) {
	t.Parallel()

	const aaplISIN = "US0378331005"
	const msftISIN = "US5949181045"
	dec := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", aaplISIN},
	})
	feb := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", aaplISIN},
		{"MSFT", "Microsoft Corp.", "Technology", "Equity", "", "", "", "", msftISIN},
	})
	var mu sync.Mutex
	asOfs := make([]string, 0, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asOf := r.URL.Query().Get("asOfDate")
		mu.Lock()
		asOfs = append(asOfs, asOf)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch asOf {
		case "20191231":
			_, _ = w.Write(dec)
		case "20200131", "20200229":
			_, _ = w.Write(feb)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<!DOCTYPE html><html></html>"))
		}
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	listings, err := LoadSnapshotWindow(scraper, "iShares S&P 100", testDate(t, "2020-01-01"), testDate(t, "2020-02-29"))
	require.NoError(t, err)

	mu.Lock()
	require.Equal(t, []string{"20191231", "20200131", "20200229"}, asOfs)
	mu.Unlock()
	require.Len(t, listings, 3)
	require.Equal(t, testDate(t, "2019-12-31"), listings[0].AsOf)
	require.Len(t, listings[0].Assets, 1)
	require.Equal(t, testDate(t, "2020-01-31"), listings[1].AsOf)
	require.Len(t, listings[1].Assets, 2)
	require.Len(t, listings[2].Assets, 2)
}

func TestLoadSnapshotWindowRejectsGapFromEarlierListing(t *testing.T) {
	t.Parallel()

	const aaplISIN = "US0378331005"
	dec := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", aaplISIN},
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("asOfDate") {
		case "20191231", "20200229":
			_, _ = w.Write(dec)
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte("<!DOCTYPE html><html></html>"))
		}
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	listings, err := LoadSnapshotWindow(scraper, "iShares S&P 100", testDate(t, "2020-01-01"), testDate(t, "2020-02-29"))
	require.Nil(t, listings)
	require.EqualError(t, err, "iShares S&P 100 has no holdings list for 2020-01-31. "+
		"Choose dates that don't include 2020-01-31.")
}

func TestLoadSnapshotWindowNoHoldingsNamesWindow(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<html></html>"))
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	_, err := LoadSnapshotWindow(scraper, "iShares S&P 100", testDate(t, "2020-01-01"), testDate(t, "2020-03-31"))
	require.EqualError(t, err, "iShares S&P 100 has no holdings list between 2020-01-01 and 2020-03-31. "+
		"Choose dates that include a published list.")
	require.NotContains(t, err.Error(), "invalid character")
}

func TestRejectUnpublishedListingsDoesNotCopyTheGap(t *testing.T) {
	t.Parallel()

	const metaISIN = "US30303M1027"
	fb := []Asset{{Symbol: "FB", Name: "Meta Platforms Inc.", Sector: "Communication", AssetType: "Equity", ISIN: metaISIN}}
	meta := []Asset{{Symbol: "META", Name: "Meta Platforms Inc.", Sector: "Communication", AssetType: "Equity", ISIN: metaISIN}}
	listings := []Listing{
		{AsOf: testDate(t, "2019-12-31"), Assets: fb},
		{AsOf: testDate(t, "2020-01-31"), Assets: fb},
		{AsOf: testDate(t, "2020-02-29")},
		{AsOf: testDate(t, "2020-03-31"), Assets: meta},
	}
	err := RejectUnpublishedListings("iShares S&P 100", testDate(t, "2020-01-01"), testDate(t, "2020-03-31"), listings)
	require.EqualError(t, err, "iShares S&P 100 has no holdings list for 2020-02-29. "+
		"Choose dates that don't include 2020-02-29.")
	require.Empty(t, listings[2].Assets)
	require.Equal(t, "FB", listings[0].Assets[0].Symbol)
	require.Equal(t, "FB", listings[1].Assets[0].Symbol)
	require.Equal(t, "META", listings[3].Assets[0].Symbol)
	require.Equal(t, "FB", fb[0].Symbol)
}

func TestProductDataHoldingsRequest(t *testing.T) {
	t.Parallel()

	got, ok, err := productDataHoldingsRequest(
		"https://www.ishares.com/us/products/239723/ishares-sp-100-etf/1467271812596.ajax",
		testDate(t, "2025-12-31"),
	)
	require.NoError(t, err)
	require.True(t, ok)
	u, err := url.Parse(got)
	require.NoError(t, err)
	require.Equal(t, "239723", u.Query().Get("portfolioId"))
	require.Equal(t, "holdings.all", u.Query().Get("component"))
	require.Equal(t, "20251231", u.Query().Get("asOfDate"))
	require.Equal(t, "en_US", u.Query().Get("locale"))
	require.Equal(t, "us-ishares", u.Query().Get("targetSite"))
	require.Contains(t, u.Path, "/get-product-data")

	uk, ok, err := productDataHoldingsRequest(
		"https://www.ishares.com/uk/products/251882/ishares-core-dax-ucits-etf-de/1467271812596.ajax",
		testDate(t, "2025-12-31"),
	)
	require.NoError(t, err)
	require.True(t, ok)
	ukURL, err := url.Parse(uk)
	require.NoError(t, err)
	require.Equal(t, "en_GB", ukURL.Query().Get("locale"))
	require.Equal(t, "uk-ishares", ukURL.Query().Get("targetSite"))

	_, ok, err = productDataHoldingsRequest("http://127.0.0.1:9/holdings", testDate(t, "2025-12-31"))
	require.NoError(t, err)
	require.False(t, ok)
}

func TestParseProductDataHoldings(t *testing.T) {
	t.Parallel()

	body := []byte(`{
		"componentsByNameMap": {
			"holdings": {
				"containersByNameMap": {
					"all": {
						"dataPointsByNameMap": {
							"asOfDate": {"value": 20251231},
							"ticker": {"value": ["AAPL", "CASH", "FUT"]},
							"issueName": {"value": ["APPLE INC", "USD Cash", "Future"]},
							"sectorName": {"value": ["Information Technology", "Cash", "Cash"]},
							"assetClass": {"value": ["Equity", "Cash", "Futures"]},
							"isin": {"value": ["US0378331005", null, null]}
						}
					}
				}
			}
		}
	}`)
	assets, asOf, err := parseProductDataHoldings(body, "iShares S&P 100", testDate(t, "2025-12-31"), false)
	require.NoError(t, err)
	require.Equal(t, "20251231", asOf)
	require.Equal(t, []Asset{{
		Symbol:       "AAPL",
		Name:         "APPLE INC",
		Sector:       "Information Technology",
		AssetType:    "Equity",
		ISIN:         "US0378331005",
		HoldingsAsOf: testDate(t, "2025-12-31"),
	}}, assets)
}

func TestParseProductDataUsesTheFileAsOfWhenTheDownloadDateDiffers(t *testing.T) {
	t.Parallel()
	body := []byte(`{
		"componentsByNameMap": {"holdings": {"containersByNameMap": {"all": {"dataPointsByNameMap": {
			"asOfDate": {"value": 20221129},
			"ticker": {"value": ["GE"]},
			"issueName": {"value": ["GENERAL ELECTRIC"]},
			"sectorName": {"value": ["Industrials"]},
			"assetClass": {"value": ["Equity"]},
			"isin": {"value": ["US3696043013"]}
		}}}}}
	}`)
	downloaded := testDate(t, "2022-11-30")
	assets, _, err := parseProductDataHoldings(body, "iShares S&P 100", downloaded, false)
	require.NoError(t, err)
	require.Equal(t, testDate(t, "2022-11-29"), assets[0].HoldingsAsOf)
	require.False(t, assets[0].HoldingsAsOf.Equal(downloaded))
}

func TestParseProductDataMissingAsOfIsRefused(t *testing.T) {
	t.Parallel()
	body := []byte(`{
		"componentsByNameMap": {"holdings": {"containersByNameMap": {"all": {"dataPointsByNameMap": {
			"ticker": {"value": ["GE"]},
			"issueName": {"value": ["GENERAL ELECTRIC"]},
			"sectorName": {"value": ["Industrials"]},
			"assetClass": {"value": ["Equity"]},
			"isin": {"value": ["US3696043013"]}
		}}}}}
	}`)
	downloaded := testDate(t, "2022-11-30")
	_, _, err := parseProductDataHoldings(body, "iShares S&P 100", downloaded, false)
	require.EqualError(t, err, "The iShares S&P 100 holdings list downloaded for 2022-11-30 has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	require.NotContains(t, err.Error(), "holdings as-of is missing")

	bad := []byte(`{
		"componentsByNameMap": {"holdings": {"containersByNameMap": {"all": {"dataPointsByNameMap": {
			"asOfDate": {"value": "not-a-date"},
			"ticker": {"value": ["GE"]},
			"issueName": {"value": ["GENERAL ELECTRIC"]},
			"sectorName": {"value": ["Industrials"]},
			"assetClass": {"value": ["Equity"]},
			"isin": {"value": ["US3696043013"]}
		}}}}}
	}`)
	_, _, err = parseProductDataHoldings(bad, "iShares S&P 100", downloaded, false)
	require.EqualError(t, err, "The iShares S&P 100 holdings list downloaded for 2022-11-30 has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	require.NotContains(t, err.Error(), "parsing time")
}

// GetSnapshot is the error CreateBacktestFromETF returns to the CLI.
// parseHoldingsAsOf's raw text is replaced before that return.
func TestGetSnapshotMissingAsOfReachesTheCLIAsTheUserSentence(t *testing.T) {
	t.Parallel()
	body := []byte(`{
		"componentsByNameMap": {"holdings": {"containersByNameMap": {"all": {"dataPointsByNameMap": {
			"ticker": {"value": ["GE"]},
			"issueName": {"value": ["GENERAL ELECTRIC"]},
			"sectorName": {"value": ["Industrials"]},
			"assetClass": {"value": ["Equity"]},
			"isin": {"value": ["US3696043013"]}
		}}}}}
	}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	downloaded := testDate(t, "2022-11-30")
	_, err := scraper.GetSnapshot("iShares S&P 100", downloaded)
	require.EqualError(t, err, "The iShares S&P 100 holdings list downloaded for 2022-11-30 has no as-of date, so foreverbull can't check the unit prices. The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	require.NotContains(t, err.Error(), "holdings as-of is missing")
}

func TestGetSnapshotRejectsMismatchedProductDataAsOf(t *testing.T) {
	t.Parallel()

	body := []byte(`{
		"componentsByNameMap": {
			"holdings": {
				"containersByNameMap": {
					"all": {
						"dataPointsByNameMap": {
							"asOfDate": {"value": 20260924},
							"ticker": {"value": []},
							"issueName": {"value": []},
							"sectorName": {"value": []},
							"assetClass": {"value": []},
							"isin": {"value": []}
						}
					}
				}
			}
		}
	}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	assets, err := scraper.GetSnapshot("iShares S&P 100", testDate(t, "2025-11-30"))
	require.NoError(t, err)
	require.Empty(t, assets)
}

func TestParseHoldingsRejectsRowThatDoesNotParse(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", "US0378331005"},
		{1, "USD Cash", "-", "Cash", "", "", "", "", ""},
		{"ABC", "Short Co", "Technology", "Equity"},
	})
	assets, published, err := parseHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"))
	require.Nil(t, assets)
	require.False(t, published)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 3 (ABC) couldn't be read. Choose dates that don't include 2022-12-31. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

func TestParseHoldingsRejectsEquityWithoutISIN(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"ABC", "No ISIN Co", "Technology", "Equity", "", "", "", "", ""},
		{"CASH_USD", "USD Cash", "-", "Cash", "", "", "", "", ""},
		{"DASH", "Dash Co", "Technology", "Equity", "", "", "", "", "-"},
	})
	assets, _, err := parseHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"))
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 1 (ABC) has no ISIN; row 3 (DASH) has no ISIN. Choose dates that don't include 2022-12-31.")
}

func TestParseProductDataHoldingsRejectsUndecodableColumn(t *testing.T) {
	t.Parallel()

	body := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20221231},
		"ticker": {"value": "AAPL"},
		"issueName": {"value": ["APPLE INC"]},
		"sectorName": {"value": ["Information Technology"]},
		"assetClass": {"value": ["Equity"]},
		"isin": {"value": ["US0378331005"]}
	}`)
	assets, _, err := parseProductDataHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"), false)
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"the ticker column couldn't be read. Choose dates that don't include 2022-12-31. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

func TestParseProductDataHoldingsNamesEveryProblem(t *testing.T) {
	t.Parallel()

	body := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20221231},
		"ticker": {"value": ["AAPL", "ABC", "CASH", {"bad": true}]},
		"issueName": {"value": ["APPLE INC", "No ISIN Co", "USD Cash", "Broken Row"]},
		"sectorName": {"value": "not-an-array"},
		"assetClass": {"value": ["Equity", "Equity", "Cash", "Equity"]},
		"isin": {"value": ["US0378331005", "", null, "US9999999999"]}
	}`)
	assets, _, err := parseProductDataHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"), false)
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 2 (ABC) has no ISIN; row 4 (Broken Row) couldn't be read; the sectorName column couldn't be read. "+
		"Choose dates that don't include 2022-12-31. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

func TestGetSnapshotFailsOnUnusableRows(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"ABC", "No ISIN Co", "Technology", "Equity", "", "", "", "", ""},
		{"CASH_USD", "USD Cash", "-", "Cash", "", "", "", "", ""},
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", "US0378331005"},
	})
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	cacheDir := t.TempDir()
	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: cacheDir},
		client:   srv.Client(),
	}
	assets, err := scraper.GetSnapshot("iShares S&P 100", testDate(t, "2022-12-31"))
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 1 (ABC) has no ISIN. Choose dates that don't include 2022-12-31.")
	require.Equal(t, int32(1), calls.Load())
	entries, readErr := os.ReadDir(cacheDir)
	require.NoError(t, readErr)
	require.Empty(t, entries)
}

func TestLoadSnapshotWindowFailsOnUnusableRows(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"ABC", "No ISIN Co", "Technology", "Equity", "", "", "", "", ""},
		{"AAPL", "Apple Inc.", "Technology", "Equity", "", "", "", "", "US0378331005"},
	})
	var calls atomic.Int32
	var gotAsOf atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		gotAsOf.Store(r.URL.Query().Get("asOfDate"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	listings, err := LoadSnapshotWindow(scraper, "iShares S&P 100", testDate(t, "2020-01-15"), testDate(t, "2020-02-29"))
	require.Nil(t, listings)
	require.Equal(t, int32(1), calls.Load())
	raw, ok := gotAsOf.Load().(string)
	require.True(t, ok)
	day, parseErr := time.Parse("20060102", raw)
	require.NoError(t, parseErr)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for "+day.Format(time.DateOnly)+
		" can't be used: row 1 (ABC) has no ISIN. Choose dates that don't include "+day.Format(time.DateOnly)+".")
}

func TestParseHoldingsDoesNotInventAnAsOf(t *testing.T) {
	t.Parallel()

	downloaded := testDate(t, "2022-12-31")
	body, err := os.ReadFile("testdata/etf_snapshots/iShares_S_P_100/20221231.json")
	require.NoError(t, err)
	assets, published, err := parseHoldings(body, "iShares S&P 100", downloaded)
	require.NoError(t, err)
	require.True(t, published)
	require.NotEmpty(t, assets)
	for _, asset := range assets {
		require.True(t, asset.HoldingsAsOf.IsZero(), asset.Symbol)
	}
	require.True(t, filePriceDate(assets).IsZero())
}

func TestParseHoldingsAllowsNullSector(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"AAPL", "Apple Inc.", nil, "Equity", "", "", "", "", "US0378331005"},
		{"CASH_USD", "USD Cash", nil, "Cash", "", "", "", "", ""},
	})
	assets, published, err := parseHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"))
	require.NoError(t, err)
	require.True(t, published)
	require.Equal(t, []Asset{{
		Symbol:    "AAPL",
		Name:      "Apple Inc.",
		Sector:    "",
		AssetType: "Equity",
		ISIN:      "US0378331005",
	}}, assets)
}

func TestRecordedOEF2015HoldingsContainFB(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("testdata/oef_20151231.json")
	require.NoError(t, err)
	asOf := testDate(t, "2015-12-31")
	assets, published, err := parseProductDataHoldings(body, "iShares S&P 100", asOf, true)
	require.NoError(t, err)
	require.Equal(t, "20151231", published)
	var fb Asset
	for _, asset := range assets {
		if asset.Symbol == "FB" {
			fb = asset
		}
	}
	require.Equal(t, Asset{
		Symbol: "FB", Name: "FACEBOOK CLASS A  INC", Sector: "Information Technology",
		AssetType: "Equity", ISIN: "US30303M1027", HoldingsAsOf: asOf,
	}, fb)
}

func TestRecordedIVV2022HoldingsContainATVI(t *testing.T) {
	t.Parallel()
	body, err := os.ReadFile("testdata/ivv_20220630_atvi.json")
	require.NoError(t, err)
	asOf := testDate(t, "2022-06-30")
	assets, published, err := parseProductDataHoldings(body, "iShares Core S&P 500", asOf, true)
	require.NoError(t, err)
	require.Equal(t, "20220630", published)
	require.Equal(t, []Asset{{
		Symbol: "ATVI", Name: "ACTIVISION BLIZZARD INC", Sector: "Communication",
		AssetType: "Equity", ISIN: "US00507V1098", HoldingsAsOf: asOf,
	}}, assets)
}

func TestParseHoldingsNoDateNoISINReportsIt(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"ABC", "No ISIN Co", "Technology", "Equity", "", "", "", "", ""},
	})
	assets, _, err := parseHoldings(body, "", time.Time{})
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares holdings list can't be used: row 1 (ABC) has no ISIN. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")

	assets, _, err = parseHoldings(body, "iShares S&P 100", time.Time{})
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list can't be used: row 1 (ABC) has no ISIN. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

func TestParseHoldingsNoDateOmitsTheDatesSentence(t *testing.T) {
	t.Parallel()

	body := holdingsJSON(t, [][]interface{}{
		{"ABC", "Short Co", "Technology", "Equity"},
	})
	assets, _, err := parseHoldings(body, "iShares S&P 100", time.Time{})
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list can't be used: "+
		"row 1 (ABC) couldn't be read. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

func TestParseProductDataHoldingsRejectsBlankTickerAndNullClass(t *testing.T) {
	t.Parallel()

	body := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20221231},
		"ticker": {"value": ["", null, "OK", "CASH"]},
		"issueName": {"value": ["Blank", "Missing", "Null Class", "USD"]},
		"sectorName": {"value": [null, null, null, "Cash"]},
		"assetClass": {"value": ["Equity", "Equity", null, "Cash"]},
		"isin": {"value": ["US1111111111", "US2222222222", "US3333333333", null]}
	}`)
	assets, _, err := parseProductDataHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"), false)
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 1 (Blank) couldn't be read; row 2 (Missing) couldn't be read; row 3 (OK) couldn't be read. "+
		"Choose dates that don't include 2022-12-31. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

func TestParseProductDataHoldingsUsesEveryColumnLength(t *testing.T) {
	t.Parallel()

	body := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20221231},
		"ticker": {"value": ["AAPL", "MSFT"]},
		"issueName": {"value": ["Apple", "Microsoft", "Extra"]},
		"sectorName": {"value": ["Tech", "Tech", "Tech"]},
		"assetClass": {"value": ["Equity", "Equity", "Equity"]},
		"isin": {"value": ["US0378331005", "US5949181045", "US0000000001"]}
	}`)
	assets, _, err := parseProductDataHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"), false)
	require.Nil(t, assets)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2022-12-31 can't be used: "+
		"row 3 (Extra) couldn't be read. Choose dates that don't include 2022-12-31. "+
		"Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

func TestParseProductDataMismatchedAsOfSkipsColumns(t *testing.T) {
	t.Parallel()

	body := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20220729},
		"ticker": {"value": "not-an-array"},
		"issueName": {"value": null},
		"sectorName": {"value": null},
		"assetClass": {"value": null},
		"isin": {"value": null}
	}`)
	assets, gotAsOf, err := parseProductDataHoldings(body, "iShares S&P 100", testDate(t, "2022-07-31"), true)
	require.NoError(t, err)
	require.Nil(t, assets)
	require.Equal(t, "20220729", gotAsOf)
}

func TestParseProductDataAllNullIsUnpublished(t *testing.T) {
	t.Parallel()

	body := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20221231},
		"ticker": {"value": null},
		"issueName": {"value": null},
		"sectorName": {"value": null},
		"assetClass": {"value": null},
		"isin": {"value": null}
	}`)
	assets, gotAsOf, err := parseProductDataHoldings(body, "iShares S&P 100", testDate(t, "2022-12-31"), true)
	require.NoError(t, err)
	require.Nil(t, assets)
	require.Equal(t, "20221231", gotAsOf)
}

func TestGetSnapshotWalksBackNullProductData(t *testing.T) {
	t.Parallel()

	unpublished := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20261120},
		"dateList": {"value": [20220729, 20261120]},
		"ticker": {"value": null},
		"issueName": {"value": null},
		"sectorName": {"value": null},
		"assetClass": {"value": null},
		"isin": {"value": null}
	}`)
	friday := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20220729},
		"ticker": {"value": ["AAPL"]},
		"issueName": {"value": ["APPLE INC"]},
		"sectorName": {"value": [null]},
		"assetClass": {"value": ["Equity"]},
		"isin": {"value": ["US0378331005"]}
	}`)
	var calls atomic.Int32
	var mu sync.Mutex
	asOfs := make([]string, 0, 4)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		asOf := r.URL.Query().Get("asOfDate")
		mu.Lock()
		asOfs = append(asOfs, asOf)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if asOf == "20220729" {
			_, _ = w.Write(friday)
			return
		}
		_, _ = w.Write(unpublished)
	}))
	t.Cleanup(srv.Close)

	scraper := &ISharesETFLoopup{
		products: map[string]string{"iShares S&P 100": srv.URL},
		cache:    &fsSnapshotCache{dir: t.TempDir()},
		client:   srv.Client(),
	}
	assets, err := scraper.GetSnapshot("iShares S&P 100", testDate(t, "2022-07-31"))
	require.NoError(t, err)
	require.Equal(t, []Asset{{
		Symbol:       "AAPL",
		Name:         "APPLE INC",
		Sector:       "",
		AssetType:    "Equity",
		ISIN:         "US0378331005",
		HoldingsAsOf: testDate(t, "2022-07-29"),
	}}, assets)
	mu.Lock()
	require.Equal(t, []string{"20220731", "20220730", "20220729"}, asOfs)
	mu.Unlock()
	require.Equal(t, int32(3), calls.Load())

	assets, err = scraper.GetSnapshot("iShares S&P 100", testDate(t, "2022-07-31"))
	require.NoError(t, err)
	require.Equal(t, "AAPL", assets[0].Symbol)
	require.Equal(t, int32(3), calls.Load())
}

func TestUnknownExchangeNamesTheRow(t *testing.T) {
	t.Parallel()
	body := productHoldingsJSON(t, `{
		"asOfDate": {"value": 20251210},
		"ticker": {"value": ["ABB", "SPOT"]},
		"issueName": {"value": ["ABB LTD", "SPOTIFY"]},
		"sectorName": {"value": ["Industrials", "Communication"]},
		"assetClass": {"value": ["Equity", "Equity"]},
		"isin": {"value": ["CH0012221716", "LU1778762911"]},
		"exchange": {"value": ["Oslo Bors", "NYSE"]},
		"localFxRate": {"value": [1.0, 1.0]}
	}`)
	assets, _, err := parseProductDataHoldings(body, "iShares MSCI Sweden", testDate(t, "2025-12-10"), false)
	require.NoError(t, err)
	require.True(t, assets[0].NeedsPlace, "Oslo Bors is not in the exchange map")
	require.Empty(t, assets[0].MIC)
	require.False(t, assets[1].NeedsPlace)
}

func productHoldingsJSON(t *testing.T, points string) []byte {
	t.Helper()
	body := []byte(`{
		"componentsByNameMap": {
			"holdings": {
				"containersByNameMap": {
					"all": {
						"dataPointsByNameMap": ` + points + `
					}
				}
			}
		}
	}`)
	require.True(t, json.Valid(body), string(body))
	return body
}
