package command_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/dependency"
	bs "github.com/lhjnilsson/foreverbull/pkg/backtest/stream"
	financepkg "github.com/lhjnilsson/foreverbull/pkg/finance"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	financeServicePB "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/stretchr/testify/mock"
	"google.golang.org/protobuf/proto"
)

// openFIGIFixture is a recorded mapping response, one job.
func openFIGIFixture(t interface{ Helper() }, name string) json.RawMessage {
	body := readFixture(name)
	var list []json.RawMessage
	if err := json.Unmarshal(body, &list); err != nil || len(list) != 1 {
		panic("fixture " + name)
	}
	return list[0]
}

func chartLookup(base string) financepkg.ChartLookup {
	return func(ctx context.Context, symbol string) (string, string, time.Time, error) {
		raw := strings.TrimRight(base, "/") + "/" + url.PathEscape(symbol) + "?interval=1d&range=5d"
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
		if err != nil {
			return "", "", time.Time{}, err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return "", "", time.Time{}, err
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return "", "", time.Time{}, err
		}
		if resp.StatusCode != http.StatusOK {
			return "", "", time.Time{}, errors.New(resp.Status)
		}
		return financepkg.ParseChartIdentity(symbol, body)
	}
}

func readFixture(name string) []byte {
	body, err := os.ReadFile(filepath.Join("../../../../finance/internal/openfigi/testdata", name))
	if err != nil {
		panic(err)
	}
	return body
}

// recordedIdentity is the real resolver and screen, with recorded transports
// and the suite's Postgres. chartFor overrides a recorded chart body.
type recordedIdentity struct {
	restore func()
	values  []string
	mu      sync.Mutex
}

func (test *BacktestCommandTest) useRecordedIdentity(charts map[string][]byte, mappings map[string]json.RawMessage) *recordedIdentity {
	test.T().Helper()
	rec := &recordedIdentity{}
	openSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read", http.StatusBadRequest)
			return
		}
		var jobs []struct {
			IDValue string `json:"idValue"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) == 0 {
			http.Error(w, "jobs", http.StatusBadRequest)
			return
		}
		rec.mu.Lock()
		for _, job := range jobs {
			rec.values = append(rec.values, job.IDValue)
		}
		rec.mu.Unlock()
		out := make([]json.RawMessage, len(jobs))
		for i, job := range jobs {
			raw, ok := mappings[job.IDValue]
			if !ok {
				raw = json.RawMessage(`{"warning":"No identifier found."}`)
			}
			out[i] = raw
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	chartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		symbol := strings.Trim(r.URL.Path, "/")
		if i := strings.LastIndex(symbol, "/"); i >= 0 {
			symbol = symbol[i+1:]
		}
		body, ok := charts[symbol]
		if !ok {
			http.Error(w, "chart", http.StatusNotFound)
			return
		}
		_, _ = w.Write(body)
	}))
	screen, err := financepkg.NewIdentityScreen(test.db, openSrv.URL, chartLookup(chartSrv.URL))
	test.Require().NoError(err)
	restore := financepkg.SetIdentityScreen(screen)
	rec.restore = func() {
		restore()
		openSrv.Close()
		chartSrv.Close()
	}
	test.T().Cleanup(rec.restore)
	return rec
}

func (rec *recordedIdentity) saw(value string) bool {
	rec.mu.Lock()
	defer rec.mu.Unlock()
	for _, got := range rec.values {
		if got == value {
			return true
		}
	}
	return false
}

func (test *BacktestCommandTest) createFileBacktest(name, benchmark, start, end string, symbols ...string) error {
	assets := make([]*backtest.Backtest_Period_Asset, len(symbols))
	for i, symbol := range symbols {
		assets[i] = &backtest.Backtest_Period_Asset{Symbol: symbol, Enabled: true}
	}
	message := new(stream.MockMessage)
	message.On("ParsePayload", &bs.CreateBacktestFromBacktestCommand{}).Return(nil).Run(func(args mock.Arguments) {
		payload := args.Get(0).(*bs.CreateBacktestFromBacktestCommand)
		startDate := test.date(start)
		endDate := test.date(end)
		item := backtest.Backtest{
			Name: name, Benchmark: benchmark, Provider: "yahoo",
			Periods: []*backtest.Backtest_Period{{
				StartDate: &pb.Date{Year: int32(startDate.Year()), Month: int32(startDate.Month()), Day: int32(startDate.Day())},
				EndDate:   &pb.Date{Year: int32(endDate.Year()), Month: int32(endDate.Month()), Day: int32(endDate.Day())},
				Assets:    assets,
			}},
		}
		raw, err := proto.Marshal(&item)
		test.Require().NoError(err)
		payload.Backtest = raw
	})
	message.On("MustGet", stream.DBDep).Return(test.db)
	allowCalendar(message)
	return command.CreateBacktestFromBacktest(context.TODO(), message)
}

func (test *BacktestCommandTest) TestCreateFromFileFailsOnAListingDateAndStoresNothing() {
	charts := map[string][]byte{
		"FB":  readFixture("yahoo/fb.json"),
		"SPY": readFixture("yahoo/spy.json"),
	}
	mappings := map[string]json.RawMessage{
		"FB":  openFIGIFixture(test.T(), "fb.json"),
		"SPY": openFIGIFixture(test.T(), "spy.json"),
	}
	test.useRecordedIdentity(charts, mappings)
	err := test.createFileBacktest("fb-2015", "SPY", "2015-01-02", "2015-12-31", "FB")
	test.Require().EqualError(err, usercopy.ListedAfterWindow("fb-2015", "FB", "2025-06-26", "2015-01-02"))
	test.Contains(err.Error(), "META")
	test.requireNothingStored("fb-2015")
}

func (test *BacktestCommandTest) TestRefusedFileCreateStoresNoInstrumentForAcceptedTickers() {
	ctx := context.Background()
	counts := func(table string) int {
		var n int
		test.Require().NoError(test.db.QueryRow(ctx, `SELECT count(*) FROM `+table).Scan(&n))
		return n
	}
	before := map[string]int{
		"instrument":            counts("instrument"),
		"instrument_identifier": counts("instrument_identifier"),
		"listing":               counts("listing"),
	}
	test.useRecordedIdentity(map[string][]byte{
		"AAPL": readFixture("yahoo/aapl.json"),
		"FB":   readFixture("yahoo/fb.json"),
	}, map[string]json.RawMessage{
		"AAPL": openFIGIFixture(test.T(), "aapl.json"),
		"FB":   openFIGIFixture(test.T(), "fb.json"),
	})
	err := test.createFileBacktest("mixed-file", "AAPL", "2015-01-02", "2015-12-31", "FB")
	test.Require().Error(err)
	for table, n := range before {
		test.Equal(n, counts(table), table)
	}
}

func (test *BacktestCommandTest) TestFileBRKDotBOnALegacyDatabaseHasOneOpenTickerWindow() {
	ctx := context.TODO()
	_, err := test.db.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_brk', 'Berkshire', 'equity', now(), 'migration')`)
	test.Require().NoError(err)
	_, err = test.db.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES
			('ins_brk', 'ticker', 'US', 'BRKB', '1980-01-01', 'migration', now()),
			('ins_brk', 'figi_share_class', '', 'BBG001S90346', '1980-01-01', 'migration', now()),
			('ins_brk', 'figi_composite', '', 'BBG000DWG505', '1980-01-01', 'migration', now())`)
	test.Require().NoError(err)
	_, err = test.db.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ('ins_brk', 'US', 'USD', '1980-01-01')`)
	test.Require().NoError(err)

	test.useRecordedIdentity(map[string][]byte{
		"BRK.B": readFixture("yahoo/brk_b_handbuilt.json"),
		"BRK-B": readFixture("yahoo/brk_b_handbuilt.json"),
		"SPY":   readFixture("yahoo/spy.json"),
	}, map[string]json.RawMessage{
		"BRK/B": openFIGIFixture(test.T(), "brk_b.json"),
		"SPY":   openFIGIFixture(test.T(), "spy.json"),
	})
	test.Require().NoError(test.createFileBacktest("legacy-brk", "SPY", "2024-01-02", "2024-03-28", "BRK.B"))

	var values []string
	rows, err := test.db.Query(ctx, `
		SELECT value FROM instrument_identifier
		 WHERE scheme = 'ticker' AND namespace = 'US' AND superseded_at IS NULL
		   AND value IN ('BRKB', 'BRK-B', 'BRK.B')
		 ORDER BY value`)
	test.Require().NoError(err)
	defer rows.Close()
	for rows.Next() {
		var value string
		test.Require().NoError(rows.Scan(&value))
		values = append(values, value)
	}
	test.Require().NoError(rows.Err())
	test.Equal([]string{"BRKB"}, values)
}

func (test *BacktestCommandTest) TestShareClassesAreScreenedAsWritten() {
	// The chart bodies are the hand-built files named in testdata/yahoo/README.md.
	charts := map[string][]byte{
		"BRK-B": readFixture("yahoo/brk_b_handbuilt.json"),
		"BF.B":  readFixture("yahoo/bf_b_handbuilt.json"),
		"SPY":   readFixture("yahoo/spy.json"),
	}
	mappings := map[string]json.RawMessage{
		"BRK/B": openFIGIFixture(test.T(), "brk_b.json"),
		"BF/B":  openFIGIFixture(test.T(), "bf_b.json"),
		"SPY":   openFIGIFixture(test.T(), "spy.json"),
	}
	rec := test.useRecordedIdentity(charts, mappings)
	test.Require().NoError(test.createFileBacktest("share-file", "SPY", "2024-01-02", "2024-03-28", "BRK-B", "BF.B"))
	test.True(rec.saw("BRK/B"))
	test.True(rec.saw("BF/B"))
	test.False(rec.saw("BRKB"))
	test.False(rec.saw("BFB"))
	backtests := repository.Backtest{Conn: test.db}
	stored, err := backtests.Get(context.TODO(), "share-file")
	test.Require().NoError(err)
	got := make([]string, 0)
	for _, period := range stored.GetPeriods() {
		for _, asset := range period.GetAssets() {
			got = append(got, asset.GetSymbol())
		}
	}
	test.ElementsMatch([]string{"BRKB", "BFB"}, got)
}

// The identity screen accepts the file tickers and stores them from their
// listing dates. Creating the execution then writes a run manifest. A
// symbol the screen never accepted still has no instrument.
func (test *BacktestCommandTest) TestAScreenedFileBacktestGetsARunManifest() {
	charts := map[string][]byte{
		"AAPL": readFixture("yahoo/aapl.json"),
		"MSFT": readFixture("yahoo/msft.json"),
		"SPY":  readFixture("yahoo/spy.json"),
	}
	mappings := map[string]json.RawMessage{
		"AAPL": openFIGIFixture(test.T(), "aapl.json"),
		"MSFT": openFIGIFixture(test.T(), "msft.json"),
		"SPY":  openFIGIFixture(test.T(), "spy.json"),
	}
	test.useRecordedIdentity(charts, mappings)
	test.Require().NoError(test.createFileBacktest("demo-run", "SPY", "2021-01-04", "2021-03-31", "AAPL", "MSFT"))

	ctx := context.Background()
	session, err := (&repository.Session{Conn: test.db}).Create(ctx, "demo-run")
	test.Require().NoError(err)
	execution, err := (&repository.Execution{Conn: test.db}).Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2021, Month: 1, Day: 4},
		EndDate:   &pb.Date{Year: 2021, Month: 3, Day: 31},
	}, nil)
	test.Require().NoError(err)
	manifest, found, err := repository.LoadManifest(ctx, test.db, execution.GetId())
	test.Require().NoError(err)
	test.True(found)
	test.Equal("run", manifest.Source)
	test.Len(manifest.Sids, 3)
}

// OpenFIGI maps the file ticker FB to META. The saved backtest still lists
// FB, so the screened identifier has to stay FB. A META window that starts
// on Yahoo's 2012-05-18 listing date would hide the 2022-06-09 rename.
func (test *BacktestCommandTest) TestCreateFromTickersRunsARenamedFileTicker() {
	fbChart := []byte(`{"chart":{"result":[{"meta":{"currency":"USD","symbol":"FB","firstTradeDate":1337347800,"instrumentType":"EQUITY","longName":"Meta Platforms, Inc."}}],"error":null}}`)
	fbMap := json.RawMessage(`{"data":[{"figi":"BBG000MM2P62","name":"META PLATFORMS INC","ticker":"META","exchCode":"US","compositeFIGI":"BBG000MM2P62","shareClassFIGI":"BBG001SQCQC5","securityType":"Common Stock","securityType2":"Common Stock","marketSector":"Equity"}]}`)
	test.useRecordedIdentity(map[string][]byte{
		"FB":  fbChart,
		"SPY": readFixture("yahoo/spy.json"),
	}, map[string]json.RawMessage{
		"FB":  fbMap,
		"SPY": openFIGIFixture(test.T(), "spy.json"),
	})
	test.Require().NoError(test.createFileBacktest("fb-rename", "SPY", "2021-01-04", "2021-03-31", "FB"))

	stored, err := (&repository.Backtest{Conn: test.db}).Get(context.TODO(), "fb-rename")
	test.Require().NoError(err)
	var listed []string
	for _, period := range stored.GetPeriods() {
		for _, asset := range period.GetAssets() {
			listed = append(listed, asset.GetSymbol())
		}
	}
	test.Equal([]string{"FB"}, listed)

	ctx := context.Background()
	session, err := (&repository.Session{Conn: test.db}).Create(ctx, "fb-rename")
	test.Require().NoError(err)
	execution, err := (&repository.Execution{Conn: test.db}).Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2021, Month: 1, Day: 4},
		EndDate:   &pb.Date{Year: 2021, Month: 3, Day: 31},
	}, nil)
	test.Require().NoError(err)
	manifest, found, err := repository.LoadManifest(ctx, test.db, execution.GetId())
	test.Require().NoError(err)
	test.True(found)

	fbInstruments := map[string]struct{}{}
	rename := test.date("2022-06-09")
	for _, sid := range manifest.Sids {
		for _, window := range sid.Windows {
			if window.Kind != "ticker" {
				continue
			}
			if window.Symbol == "FB" {
				fbInstruments[sid.InstrumentID] = struct{}{}
			}
			if window.Symbol == "META" {
				test.False(window.From.Before(rename), "META window starts %s", window.From.Format(time.DateOnly))
			}
		}
	}
	test.Len(fbInstruments, 1)

	rows, err := test.db.Query(ctx, `
		SELECT value, valid_from FROM instrument_identifier
		 WHERE scheme = 'ticker' AND namespace = 'US' AND superseded_at IS NULL
		   AND value IN ('FB', 'META')`)
	test.Require().NoError(err)
	defer rows.Close()
	var fbIDs int
	for rows.Next() {
		var value string
		var from time.Time
		test.Require().NoError(rows.Scan(&value, &from))
		if value == "FB" {
			fbIDs++
		}
		if value == "META" {
			test.False(from.Before(rename), "META identifier starts %s", from.Format(time.DateOnly))
		}
	}
	test.Require().NoError(rows.Err())
	test.Equal(1, fbIDs)
}

func (test *BacktestCommandTest) TestCreateFromETFResolvesTheRecorded2015File() {
	body, err := os.ReadFile("../dependency/testdata/oef_20151231.json")
	test.Require().NoError(err)
	assets, _, err := dependency.ParseRecordedProductData(body, "iShares S&P 100")
	test.Require().NoError(err)
	test.NotEmpty(assets)
	charts := map[string][]byte{
		"AAPL": readFixture("yahoo/aapl.json"),
		"META": readFixture("yahoo/meta.json"),
		"OEF":  readFixture("yahoo/oef.json"),
	}
	mappings := map[string]json.RawMessage{
		aaplISIN: openFIGIFixture(test.T(), "isin_aapl.json"),
		metaISIN: openFIGIFixture(test.T(), "isin_meta.json"),
		"OEF":    openFIGIFixture(test.T(), "oef.json"),
	}
	test.useRecordedIdentity(charts, mappings)
	asOf := test.date("2015-12-31")
	test.Require().NoError(test.createETFBacktest("oef-2015", "2015-12-31", "2015-12-31", map[time.Time][]dependency.Asset{
		asOf: assets,
	}))
	instruments := repository.Instrument{Conn: test.db}
	symbol, err := instruments.SymbolAt(context.TODO(), metaISIN, asOf)
	test.Require().NoError(err)
	test.Equal("FB", symbol)
}

func (test *BacktestCommandTest) TestCreateFromETFDoesNotAskYahooAboutFB() {
	body, err := os.ReadFile("../dependency/testdata/oef_20151231.json")
	test.Require().NoError(err)
	assets, _, err := dependency.ParseRecordedProductData(body, "iShares S&P 100")
	test.Require().NoError(err)
	var asked []string
	restore := financepkg.SetQuoteReader(func(_ context.Context, _, _, symbol string) (financepkg.Quote, error) {
		asked = append(asked, strings.ToUpper(symbol))
		return financepkg.Quote{}, nil
	})
	defer restore()
	charts := map[string][]byte{
		"AAPL": readFixture("yahoo/aapl.json"),
		"META": readFixture("yahoo/meta.json"),
		"OEF":  readFixture("yahoo/oef.json"),
	}
	mappings := map[string]json.RawMessage{
		aaplISIN: openFIGIFixture(test.T(), "isin_aapl.json"),
		metaISIN: openFIGIFixture(test.T(), "isin_meta.json"),
		"OEF":    openFIGIFixture(test.T(), "oef.json"),
	}
	test.useRecordedIdentity(charts, mappings)
	asOf := test.date("2015-12-31")
	test.Require().NoError(test.createETFBacktest("oef-through-reuse", "2015-12-31", "2026-06-30", map[time.Time][]dependency.Asset{
		asOf: assets,
	}))
	for _, symbol := range asked {
		test.NotEqual("FB", symbol)
	}
	test.Contains(asked, "META")

	clientStream := new(financeServicePB.MockMarketdata_DownloadHistoricalDataClient[interface{}])
	clientStream.On("Recv", mock.Anything).Return(nil, io.EOF)
	test.mdclient.On("DownloadHistoricalData", mock.Anything, mock.Anything).Return(clientStream, nil).Once()
	_ = command.DownloadFinancialData(context.Background(), test.downloadMessage("oef-through-reuse"))
	for _, symbol := range asked {
		test.NotEqual("FB", strings.ToUpper(symbol))
	}
	test.Contains(asked, "META")
}

func (test *BacktestCommandTest) TestCreateFromETFDelistedHoldingStoresNothing() {
	test.useATVI(map[string][]byte{"OEF": readFixture("yahoo/oef.json")})
	asOf := test.date("2022-06-30")
	atvi := dependency.Asset{Symbol: "ATVI", Name: "ACTIVISION BLIZZARD INC", AssetType: "Equity", ISIN: "US00507V1098"}
	err := test.createETFBacktest("atvi-2022", "2022-06-30", "2022-06-30", map[time.Time][]dependency.Asset{
		asOf: {atvi},
	})
	test.Require().EqualError(err, usercopy.NoLongerListed("atvi-2022", "ATVI", "US00507V1098", "ACTIVISION BLIZZARD INC"))
	test.requireNothingStored("atvi-2022")
}

func (test *BacktestCommandTest) useATVI(charts map[string][]byte) {
	test.T().Helper()
	listed := openFIGIFixture(test.T(), "atvi_listed.json")
	unlisted := openFIGIFixture(test.T(), "atvi_unlisted.json")
	oef := openFIGIFixture(test.T(), "oef.json")
	openSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		var jobs []struct {
			IDValue  string `json:"idValue"`
			Unlisted bool   `json:"includeUnlistedEquities"`
		}
		_ = json.Unmarshal(body, &jobs)
		out := make([]json.RawMessage, len(jobs))
		for i, job := range jobs {
			switch {
			case job.IDValue == "OEF":
				out[i] = oef
			case job.Unlisted:
				out[i] = unlisted
			default:
				out[i] = listed
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	chartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(charts["OEF"])
	}))
	screen, err := financepkg.NewIdentityScreen(test.db, openSrv.URL, chartLookup(chartSrv.URL))
	test.Require().NoError(err)
	restore := financepkg.SetIdentityScreen(screen)
	test.T().Cleanup(func() {
		restore()
		openSrv.Close()
		chartSrv.Close()
	})
}

func (test *BacktestCommandTest) TestAmbiguousAndEmptyAnswersStoreNothing() {
	two := json.RawMessage(`{"data":[
		{"figi":"BBG000000001","name":"BERKSHIRE HATHAWAY INC-CL A","ticker":"BRK/A","exchCode":"US","compositeFIGI":"BBG000000001","shareClassFIGI":"BBG0000000A1","securityType2":"Common Stock"},
		{"figi":"BBG000000002","name":"BERKSHIRE HATHAWAY INC-CL B","ticker":"BRK/B","exchCode":"US","compositeFIGI":"BBG000000002","shareClassFIGI":"BBG0000000B1","securityType2":"Common Stock"}
	]}`)
	none := json.RawMessage(`{"warning":"No identifier found."}`)
	noComposite := json.RawMessage(`{"data":[
		{"figi":"BBG000000003","name":"EXAMPLE INC","ticker":"EXMPL","exchCode":"US","compositeFIGI":"","shareClassFIGI":"BBG0000000C1","securityType2":"Common Stock"}
	]}`)
	charts := map[string][]byte{"SPY": readFixture("yahoo/spy.json")}
	for _, tc := range []struct {
		name, symbol, want string
		body               json.RawMessage
	}{
		{name: "two-classes", symbol: "BRK", body: two, want: usercopy.AmbiguousIdentity("two-classes", "BRK", usercopy.RoleFile, "", "")},
		{name: "empty", symbol: "ZZZZ", body: none, want: usercopy.NoIdentity("empty", "ZZZZ", usercopy.RoleFile, "", "")},
		{name: "no-composite", symbol: "EXMPL", body: noComposite, want: usercopy.AmbiguousIdentity("no-composite", "EXMPL", usercopy.RoleFile, "", "")},
	} {
		test.Run(tc.name, func() {
			mappings := map[string]json.RawMessage{"SPY": openFIGIFixture(test.T(), "spy.json"), tc.symbol: tc.body}
			test.useRecordedIdentity(charts, mappings)
			err := test.createFileBacktest(tc.name, "SPY", "2024-01-02", "2024-03-28", tc.symbol)
			test.Require().EqualError(err, tc.want)
			test.requireNothingStored(tc.name)
		})
	}
}

func (test *BacktestCommandTest) TestTypeAndNameMismatchStoreNothing() {
	equity := openFIGIFixture(test.T(), "aapl.json")
	spy := openFIGIFixture(test.T(), "spy.json")
	etfChart := []byte(`{"chart":{"result":[{"meta":{"currency":"USD","symbol":"AAPL","firstTradeDate":345479400,"instrumentType":"ETF","longName":"Apple Inc."}}],"error":null}}`)
	badName := []byte(`{"chart":{"result":[{"meta":{"currency":"USD","symbol":"AAPL","firstTradeDate":345479400,"instrumentType":"EQUITY","longName":"Totally Unrelated Holdings"}}],"error":null}}`)
	for _, tc := range []struct {
		name, want string
		chart      []byte
	}{
		{name: "type-mismatch", chart: etfChart, want: usercopy.TypeDisagreement("type-mismatch", "AAPL", "ETF", "Common Stock", usercopy.RoleFile, "AAPL", "AAPL")},
		{name: "name-mismatch", chart: badName, want: usercopy.NameDisagreement("name-mismatch", "AAPL", "Totally Unrelated Holdings", "APPLE INC", usercopy.RoleFile, "AAPL", "AAPL")},
	} {
		test.Run(tc.name, func() {
			_, err := test.db.Exec(context.Background(), `DELETE FROM resolver_observation WHERE resolver = 'yahoo:chart'`)
			test.Require().NoError(err)
			charts := map[string][]byte{"AAPL": tc.chart, "SPY": readFixture("yahoo/spy.json")}
			mappings := map[string]json.RawMessage{"AAPL": equity, "SPY": spy}
			test.useRecordedIdentity(charts, mappings)
			err = test.createFileBacktest(tc.name, "SPY", "2024-01-02", "2024-03-28", "AAPL")
			test.Require().EqualError(err, tc.want)
			test.requireNothingStored(tc.name)
		})
	}
}

// batchISINs are Luhn-valid stand-ins. The create gate resolves every
// holding before the identity screen, so a check-digit failure would hide
// the batch this test is about.
var batchISINs = []string{
	"USBT00000006",
	"USBT00000014",
	"USBT00000022",
	"USBT00000030",
	"USBT00000048",
	"USBT00000055",
	"USBT00000063",
	"USBT00000071",
	"USBT00000089",
	"USBT00000097",
	"USBT00000105",
}

func (test *BacktestCommandTest) TestCreateFromETFKeepsTheFirstBatchWhenTheNextFails() {
	const (
		name = "batch-11"
		late = "LATE"
	)
	assets := make([]dependency.Asset, 11)
	for i := range assets {
		symbol := fmt.Sprintf("S%02d", i)
		if i == len(assets)-1 {
			symbol = late
		}
		assets[i] = dependency.Asset{
			Symbol: symbol, Name: "Stub Company", AssetType: "Equity",
			ISIN: batchISINs[i],
		}
	}
	var requests int
	openSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		if requests > 1 {
			http.Error(w, "down", http.StatusBadGateway)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err != nil {
			http.Error(w, "read", http.StatusBadRequest)
			return
		}
		var jobs []struct {
			IDValue string `json:"idValue"`
		}
		if err := json.Unmarshal(body, &jobs); err != nil || len(jobs) == 0 {
			http.Error(w, "jobs", http.StatusBadRequest)
			return
		}
		out := make([]json.RawMessage, len(jobs))
		for i, job := range jobs {
			figi := fmt.Sprintf("BBG9%08d", i+1)
			out[i] = json.RawMessage(fmt.Sprintf(
				`{"data":[{"figi":"%s","name":"Stub Company","ticker":"STUB","exchCode":"US","compositeFIGI":"%s","shareClassFIGI":"%s","securityType":"Common Stock","securityType2":"Common Stock","securityDescription":"%s"}]}`,
				figi, figi, figi, job.IDValue))
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	chart := []byte(`{"chart":{"result":[{"meta":{"currency":"USD","symbol":"STUB","firstTradeDate":345479400,"instrumentType":"EQUITY","longName":"Stub Company"}}],"error":null}}`)
	chartSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(chart)
	}))
	screen, err := financepkg.NewIdentityScreen(test.db, openSrv.URL, chartLookup(chartSrv.URL))
	test.Require().NoError(err)
	restore := financepkg.SetIdentityScreen(screen)
	test.T().Cleanup(func() {
		restore()
		openSrv.Close()
		chartSrv.Close()
	})
	asOf := test.date("2022-06-30")
	err = test.createETFBacktest(name, "2022-06-30", "2022-06-30", map[time.Time][]dependency.Asset{asOf: assets})
	test.Require().EqualError(err, "Couldn't create backtest 'batch-11': OpenFIGI (api.openfigi.com) didn't respond when foreverbull asked it to identify LATE. The backtest wasn't saved. Wait a few minutes, then run `fbull backtest create` again.")
	test.requireNothingStored(name)
	var stored int
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT count(*) FROM resolver_observation
		 WHERE resolver = 'openfigi:v3/mapping' AND status = 'ok' AND request_key LIKE 'ID_ISIN|USBT%'`).Scan(&stored))
	test.Equal(10, stored)
	var failed int
	test.Require().NoError(test.db.QueryRow(context.Background(), `
		SELECT count(*) FROM resolver_observation
		 WHERE request_key = 'ID_ISIN|USBT00000105|US'`).Scan(&failed))
	test.Equal(0, failed)
}
