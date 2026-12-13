package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"syscall"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// renamedISIN is the instrument FB was renamed from; META is its current
// ticker, found by the search.
const renamedISIN = "US30303M1027"

// ohlcAnswer is one GetOHLC result for FB.
type ohlcAnswer struct {
	bars []*pb.OHLC
	err  error
}

// errCancelDownload marks an answer that cancels the download before returning
// its error, as a client that goes away mid-request does.
var errCancelDownload = errors.New("cancel the download")

func yahooNoChart() error {
	return fmt.Errorf("fail to get OHLC data for symbol FB: No data found, symbol may be delisted: %w", marketdata.ErrNoBars)
}

func stooqNoData() error {
	return fmt.Errorf("stooq GetOHLC FB.US: %w", fmt.Errorf("missing file: no data: %w", marketdata.ErrNoBars))
}

func connectionRefused() error {
	return fmt.Errorf("fail to get OHLC data for symbol FB: error making request: %w", &url.Error{
		Op: "Get", URL: "https://query2.finance.yahoo.com/v8/finance/chart/FB",
		Err: syscall.ECONNREFUSED,
	})
}

// alpacaStatus is the Alpaca supplier's error for an HTTP error status on
// the bars request, after tries requests.
func alpacaStatus(status, tries int) error {
	return &marketdata.AlpacaBarsError{
		Symbol: "FB", HTTPCode: status, HTTPStatus: fmt.Sprintf("%d %s", status, http.StatusText(status)), Tries: tries,
	}
}

// alpacaDownloadCopy is the STATUS_ERROR for an Alpaca status on FB.
func alpacaDownloadCopy(cause, step string) string {
	return "foreverbull couldn't download prices for FB from alpaca: " + cause + ". " + step
}

// Only the provider's answer that FB has no bars (ErrNoBars or an empty
// answer, on the first ask and the one retry) looks up the later ticker
// META. Every other failure, and a missing price on either ask that the
// retry doesn't replace with bars, fails FB with its cause: SearchAsset is
// never called, and no bars, asset or alias are stored for META. A retry
// that has bars stores them under FB without a lookup.
func TestDownloadSymbolLooksUpLaterTickerOnlyOnNoBars(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	failed := downloadFailedError("FB").Error()
	missing := &marketdata.MissingPriceError{Provider: "yahoo", Symbol: "FB", Days: []time.Time{
		time.Date(2019, 6, 4, 0, 0, 0, 0, time.UTC),
	}}

	cases := []struct {
		name     string
		provider string
		// answers are FB's GetOHLC results in order; a second one is the retry.
		answers []ohlcAnswer
		// wantLookup is true when the later-ticker lookup must run.
		wantLookup bool
		// wantStatus is the one response sent for FB; STATUS_UNSPECIFIED
		// means none is.
		wantStatus servicePb.DownloadHistoricalDataResponse_Status
		wantError  string
		// wantHTTP is the provider_status code sent with STATUS_ERROR, or 0.
		wantHTTP  int
		wantBlock bool
		// wantFBBars is true when FB's own bars from the retry are stored.
		wantFBBars bool
	}{
		{name: "yahoo not found", provider: "yahoo",
			answers:    []ohlcAnswer{{err: yahooNoChart()}, {err: yahooNoChart()}},
			wantLookup: true, wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_OK},
		{name: "yahoo empty answer", provider: "yahoo",
			answers:    []ohlcAnswer{{bars: []*pb.OHLC{}}, {bars: []*pb.OHLC{}}},
			wantLookup: true, wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_OK},
		{name: "yahoo not found then empty", provider: "yahoo",
			answers:    []ohlcAnswer{{err: yahooNoChart()}, {bars: []*pb.OHLC{}}},
			wantLookup: true, wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_OK},
		{name: "yahoo 500", provider: "yahoo",
			answers:    []ohlcAnswer{{err: errors.New("fail to get OHLC data for symbol FB: HTTP 500 Internal Server Error")}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "yahoo 401", provider: "yahoo",
			answers:    []ohlcAnswer{{err: errors.New("fail to get OHLC data for symbol FB: HTTP 401 Unauthorized")}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "yahoo 429 after its retries", provider: "yahoo",
			answers:    []ohlcAnswer{{err: errors.New("fail to get OHLC data for symbol FB: HTTP 429 Too Many Requests")}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "yahoo connection refused", provider: "yahoo",
			answers:    []ohlcAnswer{{err: connectionRefused()}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "yahoo timeout", provider: "yahoo",
			answers:    []ohlcAnswer{{err: fmt.Errorf("fail to get OHLC data for symbol FB: %w", context.DeadlineExceeded)}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR,
			wantError:  (&marketdata.TimeoutError{Provider: "yahoo", Symbol: "FB"}).Error()},
		{name: "yahoo bot check", provider: "yahoo",
			answers:   []ohlcAnswer{{err: &marketdata.BlockedError{Provider: "yahoo", Symbol: "FB"}}},
			wantBlock: true},
		{name: "yahoo not found then bot check", provider: "yahoo",
			answers:   []ohlcAnswer{{err: yahooNoChart()}, {err: &marketdata.BlockedError{Provider: "yahoo", Symbol: "FB"}}},
			wantBlock: true},
		{name: "yahoo request cancelled while the download runs", provider: "yahoo",
			answers:    []ohlcAnswer{{err: fmt.Errorf("fail to get OHLC data for symbol FB: %w", context.Canceled)}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "download cancelled", provider: "yahoo",
			answers: []ohlcAnswer{{err: errCancelDownload}}},
		{name: "yahoo not found then 500", provider: "yahoo",
			answers: []ohlcAnswer{{err: yahooNoChart()},
				{err: errors.New("fail to get OHLC data for symbol FB: HTTP 500 Internal Server Error")}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "yahoo not found then timeout", provider: "yahoo",
			answers: []ohlcAnswer{{err: yahooNoChart()},
				{err: fmt.Errorf("fail to get OHLC data for symbol FB: %w", context.DeadlineExceeded)}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "yahoo missing price", provider: "yahoo",
			answers:    []ohlcAnswer{{err: missing}, {err: missing}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: "yahoo sent no price for FB on 2019-06-04"},
		{name: "yahoo missing price then not found", provider: "yahoo",
			answers:    []ohlcAnswer{{err: missing}, {err: yahooNoChart()}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: "yahoo sent no price for FB on 2019-06-04"},
		{name: "yahoo missing price then empty", provider: "yahoo",
			answers:    []ohlcAnswer{{err: missing}, {bars: []*pb.OHLC{}}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: "yahoo sent no price for FB on 2019-06-04"},
		{name: "yahoo not found then missing price", provider: "yahoo",
			answers:    []ohlcAnswer{{err: yahooNoChart()}, {err: missing}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: "yahoo sent no price for FB on 2019-06-04"},
		{name: "yahoo empty then bars", provider: "yahoo",
			answers:    []ohlcAnswer{{bars: []*pb.OHLC{}}, {bars: fbBars()}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_OK, wantFBBars: true},
		{name: "yahoo missing price then bars", provider: "yahoo",
			answers:    []ohlcAnswer{{err: missing}, {bars: fbBars()}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_OK, wantFBBars: true},
		{name: "stooq no data", provider: "stooq",
			answers:    []ohlcAnswer{{err: stooqNoData()}, {err: stooqNoData()}},
			wantLookup: true, wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_OK},
		{name: "stooq http 404", provider: "stooq",
			answers:    []ohlcAnswer{{err: errors.New("stooq GetOHLC FB.US: missing file: HTTP 404 Not Found")}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "stooq 500", provider: "stooq",
			answers:    []ohlcAnswer{{err: errors.New("stooq GetOHLC FB.US: missing file: HTTP 500 Internal Server Error")}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "stooq daily limit", provider: "stooq",
			answers:    []ohlcAnswer{{err: errors.New("stooq GetOHLC FB.US: daily hits limit exceeded")}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantError: failed},
		{name: "alpaca empty answer", provider: "alpaca",
			answers:    []ohlcAnswer{{bars: []*pb.OHLC{}}, {bars: []*pb.OHLC{}}},
			wantLookup: true, wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_OK},
		{name: "alpaca 401", provider: "alpaca",
			answers:    []ohlcAnswer{{err: alpacaStatus(http.StatusUnauthorized, 1)}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantHTTP: http.StatusUnauthorized,
			wantError: alpacaDownloadCopy("alpaca didn't accept foreverbull's API key (HTTP 401)",
				"Check your alpaca API key and secret, or try another provider, then run the download again.")},
		{name: "alpaca 422", provider: "alpaca",
			answers:    []ohlcAnswer{{err: alpacaStatus(http.StatusUnprocessableEntity, 1)}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantHTTP: http.StatusUnprocessableEntity,
			wantError: alpacaDownloadCopy("alpaca rejected the request as invalid (HTTP 422)",
				"Check the symbol and the dates, or try another provider, then run the download again. "+
					"If it keeps happening, please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")},
		{name: "alpaca 429 after its retries", provider: "alpaca",
			answers:    []ohlcAnswer{{err: alpacaStatus(http.StatusTooManyRequests, 4)}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantHTTP: http.StatusTooManyRequests,
			wantError: alpacaDownloadCopy("alpaca limited how many requests foreverbull can make",
				"Wait a few minutes, then run the download again, or try another provider.")},
		{name: "alpaca 500", provider: "alpaca",
			answers:    []ohlcAnswer{{err: alpacaStatus(http.StatusInternalServerError, 4)}},
			wantStatus: servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, wantHTTP: http.StatusInternalServerError,
			wantError: alpacaDownloadCopy("alpaca had a server error (HTTP 500)",
				"Run the download again in a few minutes, or try another provider.")},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			restore := marketdata.SetQuoteReader(func(context.Context, string, string, string) (marketdata.Quote, error) {
				return marketdata.Quote{Exchange: "NASDAQ", Currency: "USD", Reported: true}, nil
			})
			t.Cleanup(restore)
			require.NoError(t, repository.Recreate(context.Background(), pool))
			storeRenamedFB(t, pool)

			meta := supplier.NewMockMarketdata(t)
			meta.On("GetAsset", mock.Anything, "FB").Return(&pb.Asset{Symbol: "FB", Name: "Facebook"}, nil)
			// The stored current ticker is still FB, so the price request stays
			// on FB. A second search, when the bars are missing, can name META.
			meta.On("SearchAsset", mock.Anything, renamedISIN).
				Return([]*pb.Asset{{Symbol: "FB", Name: "Facebook", ISIN: renamedISIN}}, nil).Once()
			meta.On("SearchAsset", mock.Anything, renamedISIN).
				Return([]*pb.Asset{{Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN}}, nil).Maybe()
			meta.On("GetAsset", mock.Anything, "META").
				Return(&pb.Asset{Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN}, nil).Maybe()

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			bars := supplier.NewMockMarketdata(t)
			for _, answer := range tc.answers {
				call := bars.On("GetOHLC", mock.Anything, "FB", mock.Anything, mock.Anything).Once()
				if errors.Is(answer.err, errCancelDownload) {
					call.Run(func(mock.Arguments) { cancel() })
					call.Return(nil, context.Canceled)
					continue
				}
				call.Return(answer.bars, answer.err)
			}
			bars.On("GetOHLC", mock.Anything, "META", mock.Anything, mock.Anything).Return([]*pb.OHLC{
				{Timestamp: timestamppb.New(time.Date(2019, 6, 3, 0, 0, 0, 0, time.UTC)), Open: 10, High: 11, Low: 9, Close: 10.5, Volume: 1000},
			}, nil).Maybe()

			stream := &countingStream{}
			fs := NewMarketdataServer(pool, meta)
			start := time.Date(2019, 1, 1, 0, 0, 0, 0, time.UTC)
			end := time.Date(2020, 12, 31, 0, 0, 0, 0, time.UTC)
			blocked := fs.downloadSymbol(ctx, newDownloadSender(stream, func() {}), "FB", start, &end, tc.provider, "",
				repository.Asset{Conn: pool}, repository.OHLC{Conn: pool}, dividendFree{bars})

			if tc.wantBlock {
				require.Equal(t, &marketdata.BlockedError{Provider: "yahoo", Symbol: "FB"}, blocked)
				require.Equal(t, "Yahoo blocked the download for FB (it returned a bot-check page instead of data). "+
					"Retry with --provider stooq.", blocked.Error())
			} else {
				require.Nil(t, blocked)
			}
			bars.AssertNumberOfCalls(t, "GetOHLC", len(tc.answers)+lookupCalls(tc.wantLookup))
			meta.AssertNumberOfCalls(t, "SearchAsset", 1+lookupCalls(tc.wantLookup))

			if tc.wantStatus == servicePb.DownloadHistoricalDataResponse_STATUS_UNSPECIFIED {
				require.Empty(t, stream.sent, "nothing is reported for a symbol that stopped with the download")
			} else {
				require.Len(t, stream.sent, 1)
				require.Equal(t, "FB", stream.sent[0].GetSymbol())
				require.Equal(t, tc.wantStatus, stream.sent[0].GetStatus())
				require.Equal(t, tc.wantError, stream.sent[0].GetError())
				// An HTTP error status crosses the RPC typed; everything else has none.
				if tc.wantHTTP == 0 {
					require.Nil(t, stream.sent[0].GetProviderStatus())
				} else {
					require.Equal(t, tc.provider, stream.sent[0].GetProviderStatus().GetProvider())
					require.Equal(t, int32(tc.wantHTTP), stream.sent[0].GetProviderStatus().GetHttpStatus())
				}
			}

			var metaBars, metaAssets, metaAliases, mapped int
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT count(*) FROM ohlc WHERE symbol = 'META'`).Scan(&metaBars))
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT count(*) FROM asset WHERE symbol = 'META'`).Scan(&metaAssets))
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT count(*) FROM asset_symbol WHERE symbol = 'META'`).Scan(&metaAliases))
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT count(*) FROM provider_symbol WHERE symbol = 'META'`).Scan(&mapped))
			require.Zero(t, metaAliases, "the request end is not written into asset_symbol")
			if tc.wantLookup {
				require.Equal(t, 1, metaBars, "META's bars are stored")
				require.Equal(t, 1, mapped, "META is the ticker the bars are stored under")
				return
			}
			require.Zero(t, metaBars, "no later-ticker bars are stored")
			require.Zero(t, metaAssets, "no later-ticker asset is stored")
			require.Zero(t, metaAliases, "no later-ticker alias is stored")
			var fbBars int
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT count(*) FROM ohlc WHERE provider = $1 AND symbol = 'FB'`, tc.provider).Scan(&fbBars))
			if tc.wantFBBars {
				require.Equal(t, 1, fbBars, "the retry's bars are stored under FB")
				return
			}
			require.Zero(t, fbBars, "a failed symbol stores no bars")
		})
	}
}

// fbBars is one complete bar for FB, as a retry that has them returns it.
func fbBars() []*pb.OHLC {
	return []*pb.OHLC{
		{Timestamp: timestamppb.New(time.Date(2019, 6, 4, 0, 0, 0, 0, time.UTC)), Open: 20, High: 21, Low: 19, Close: 20.5, Volume: 500},
	}
}

// lookupCalls is the number of SearchAsset and later-ticker GetOHLC calls a
// case makes: one each when the lookup runs.
func lookupCalls(lookup bool) int {
	if lookup {
		return 1
	}
	return 0
}

// storeRenamedFB stores the instrument with FB as its only alias, so META
// can only come from the search.
func storeRenamedFB(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	instruments := repository.Instruments{Conn: pool}
	_, err := instruments.Store(context.Background(), renamedISIN, "Facebook Inc")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
		INSERT INTO asset_symbol (isin, symbol, from_date, to_date)
		VALUES ($1, 'FB', '2019-01-01'::date, NULL)`, renamedISIN)
	require.NoError(t, err)
}

// emptyRangeBars is a bars provider whose range is empty at this clock,
// as Alpaca's is when its 15-minute cap leaves nothing after start.
type emptyRangeBars struct {
	*supplier.MockMarketdata
	asked int
}

func (b *emptyRangeBars) NothingToFetch(context.Context, time.Time, *time.Time) bool {
	b.asked++
	return true
}

// A range with nothing to fetch asks the provider for no bars and opens no
// later-ticker lookup: the empty answer would say nothing about the ticker.
// FB is answered OK with nothing stored.
func TestDownloadSymbolWithNothingToFetchSkipsTheFetchAndTheLookup(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(context.Background(), pool))
	storeRenamedFB(t, pool)

	meta := supplier.NewMockMarketdata(t)
	meta.On("SearchAsset", mock.Anything, renamedISIN).Return([]*pb.Asset{{Symbol: "FB", Name: "Facebook", ISIN: renamedISIN}}, nil)
	meta.On("GetAsset", mock.Anything, "FB").Return(&pb.Asset{Symbol: "FB", Name: "Facebook"}, nil)
	bars := &emptyRangeBars{MockMarketdata: supplier.NewMockMarketdata(t)}

	stream := &countingStream{}
	fs := NewMarketdataServer(pool, meta)
	start := time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)
	blocked := fs.downloadSymbol(context.Background(), newDownloadSender(stream, func() {}), "FB", start, nil, "alpaca", "",
		repository.Asset{Conn: pool}, repository.OHLC{Conn: pool}, bars)

	require.Nil(t, blocked)
	require.Equal(t, 1, bars.asked)
	bars.AssertNotCalled(t, "GetOHLC", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	meta.AssertNumberOfCalls(t, "SearchAsset", 1)
	require.Len(t, stream.sent, 1)
	require.Equal(t, "FB", stream.sent[0].GetSymbol())
	require.Equal(t, servicePb.DownloadHistoricalDataResponse_STATUS_OK, stream.sent[0].GetStatus())
	var stored, aliases int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM ohlc`).Scan(&stored))
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT count(*) FROM asset_symbol WHERE symbol = 'META'`).Scan(&aliases))
	require.Zero(t, stored)
	require.Zero(t, aliases)
}

// A current ticker that is not a symbol the download can ask for is a
// failure. The file ticker is not used in its place.
func TestDownloadRejectsAnInvalidCurrentTicker(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(context.Background(), pool))
	storeRenamedFB(t, pool)

	meta := supplier.NewMockMarketdata(t)
	meta.On("SearchAsset", mock.Anything, renamedISIN).Return([]*pb.Asset{{
		Symbol: "META\nX", Name: "Berkshire", ISIN: renamedISIN,
	}}, nil)
	bars := supplier.NewMockMarketdata(t)
	stream := &countingStream{}
	fs := NewMarketdataServer(pool, meta)
	start := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	blocked := fs.downloadSymbol(context.Background(), newDownloadSender(stream, func() {}), "FB", start, &end, "yahoo", "",
		repository.Asset{Conn: pool}, repository.OHLC{Conn: pool}, bars)
	require.Nil(t, blocked)
	require.Len(t, stream.sent, 1)
	require.Equal(t, servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, stream.sent[0].GetStatus())
	require.Contains(t, stream.sent[0].GetError(), "FB")
	require.NotContains(t, stream.sent[0].GetError(), "META\nX")
	meta.AssertNotCalled(t, "GetAsset", mock.Anything, mock.Anything)
	bars.AssertNotCalled(t, "GetOHLC", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	var assets int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM asset`).Scan(&assets))
	require.Zero(t, assets)
}

// OpenFIGI's slash share class is asked for in Yahoo's dash form.
func TestDownloadUsesTheYahooShareClassSpelling(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	for _, tc := range []struct {
		open, yahoo, file, isin string
	}{
		{open: "BRK/B", yahoo: "BRK-B", file: "BRKB", isin: "US0846707026"},
		{open: "BF/B", yahoo: "BF-B", file: "BFB", isin: "US1156372096"},
		{open: "ABCDE/B", yahoo: "ABCDE-B", file: "ABCDEB", isin: "US0000000010"},
		{open: "BRK/A", yahoo: "BRK-A", file: "BRKA", isin: "US0000000036"},
	} {
		t.Run(tc.yahoo, func(t *testing.T) {
			require.NoError(t, repository.Recreate(context.Background(), pool))
			instruments := repository.Instruments{Conn: pool}
			_, err := instruments.Store(context.Background(), tc.isin, "Share Class")
			require.NoError(t, err)
			_, err = pool.Exec(context.Background(), `
				INSERT INTO asset_symbol (isin, symbol, from_date, to_date)
				VALUES ($1, $2, '2015-01-01'::date, NULL)`, tc.isin, tc.file)
			require.NoError(t, err)
			meta := supplier.NewMockMarketdata(t)
			meta.On("SearchAsset", mock.Anything, tc.isin).Return([]*pb.Asset{{
				Symbol: tc.open, Name: "Share Class", ISIN: tc.isin,
			}}, nil)
			meta.On("GetAsset", mock.Anything, tc.yahoo).Return(&pb.Asset{
				Symbol: tc.yahoo, Name: "Share Class", ISIN: tc.isin,
			}, nil)
			bars := supplier.NewMockMarketdata(t)
			bars.On("GetOHLC", mock.Anything, tc.yahoo, mock.Anything, mock.Anything).Return([]*pb.OHLC{{
				Timestamp: timestamppb.New(time.Date(2015, 6, 3, 0, 0, 0, 0, time.UTC)),
				Open:      10, High: 11, Low: 9, Close: 10.5, Volume: 1000,
			}}, nil)
			stream := &countingStream{}
			start := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)
			end := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
			blocked := NewMarketdataServer(pool, meta).downloadSymbol(context.Background(), newDownloadSender(stream, func() {}),
				tc.file, start, &end, "yahoo", "", repository.Asset{Conn: pool}, repository.OHLC{Conn: pool}, dividendFree{bars})
			require.Nil(t, blocked)
			require.Len(t, stream.sent, 1)
			require.Equal(t, servicePb.DownloadHistoricalDataResponse_STATUS_OK, stream.sent[0].GetStatus(), stream.sent[0].GetError())
			meta.AssertNotCalled(t, "GetAsset", mock.Anything, tc.open)
			var stored int
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT count(*) FROM asset WHERE symbol = $1`, tc.yahoo).Scan(&stored))
			require.Equal(t, 1, stored)
			var mapped, instrument string
			require.NoError(t, pool.QueryRow(context.Background(), `
				SELECT symbol, instrument_id FROM provider_symbol WHERE provider = 'yahoo'`).Scan(&mapped, &instrument))
			require.Equal(t, tc.yahoo, mapped)
			var storedID string
			require.NoError(t, pool.QueryRow(context.Background(), `SELECT id FROM instrument WHERE isin = $1`, tc.isin).Scan(&storedID))
			require.Equal(t, storedID, instrument)
		})
	}
}

// A slash that is not one OpenFIGI share class is not rewritten, and the
// file ticker is not asked instead.
func TestDownloadRejectsASlashThatIsNotAShareClass(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	for _, current := range []string{
		"A/B/C", "../x", "BRK/", "/B", "BRK/BBB",
		"ABCDEF/B", "BRK/C", "BRK/BB", "brk/b", "META/X", "BRK B",
	} {
		t.Run(current, func(t *testing.T) {
			require.NoError(t, repository.Recreate(context.Background(), pool))
			storeRenamedFB(t, pool)
			meta := supplier.NewMockMarketdata(t)
			meta.On("SearchAsset", mock.Anything, renamedISIN).Return([]*pb.Asset{{
				Symbol: current, Name: "Share Class", ISIN: renamedISIN,
			}}, nil)
			bars := supplier.NewMockMarketdata(t)
			stream := &countingStream{}
			start := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)
			end := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
			blocked := NewMarketdataServer(pool, meta).downloadSymbol(context.Background(), newDownloadSender(stream, func() {}),
				"FB", start, &end, "yahoo", "", repository.Asset{Conn: pool}, repository.OHLC{Conn: pool}, dividendFree{bars})
			require.Nil(t, blocked)
			require.Len(t, stream.sent, 1)
			require.Equal(t, servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, stream.sent[0].GetStatus())
			require.Contains(t, stream.sent[0].GetError(), "FB")
			require.NotContains(t, stream.sent[0].GetError(), current)
			meta.AssertNotCalled(t, "GetAsset", mock.Anything, mock.Anything)
		})
	}
}

// Metadata comes from Yahoo for every provider. Stooq asks for the current
// ticker, and no FB asset is stored.
func TestDownloadOnStooqUsesTheCurrentTicker(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(context.Background(), pool))
	storeRenamedFB(t, pool)

	meta := supplier.NewMockMarketdata(t)
	meta.On("SearchAsset", mock.Anything, renamedISIN).Return([]*pb.Asset{{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}}, nil)
	meta.On("GetAsset", mock.Anything, "META").Return(&pb.Asset{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}, nil)
	bars := supplier.NewMockMarketdata(t)
	bars.On("GetOHLC", mock.Anything, "META", mock.Anything, mock.Anything).Return([]*pb.OHLC{{
		Timestamp: timestamppb.New(time.Date(2015, 6, 3, 0, 0, 0, 0, time.UTC)),
		Open:      10, High: 11, Low: 9, Close: 10.5, Volume: 1000,
	}}, nil)
	stream := &countingStream{}
	fs := NewMarketdataServer(pool, meta)
	start := time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC)
	blocked := fs.downloadSymbol(context.Background(), newDownloadSender(stream, func() {}), "FB", start, &end, "stooq", "",
		repository.Asset{Conn: pool}, repository.OHLC{Conn: pool}, bars)
	require.Nil(t, blocked)
	require.Len(t, stream.sent, 1)
	require.Equal(t, servicePb.DownloadHistoricalDataResponse_STATUS_OK, stream.sent[0].GetStatus(), stream.sent[0].GetError())
	meta.AssertNotCalled(t, "GetAsset", mock.Anything, "FB")
	bars.AssertNotCalled(t, "GetOHLC", mock.Anything, "FB", mock.Anything, mock.Anything)
	var fbAsset, metaBars int
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM asset WHERE symbol = 'FB'`).Scan(&fbAsset))
	require.NoError(t, pool.QueryRow(context.Background(), `SELECT count(*) FROM ohlc WHERE provider = 'stooq' AND symbol = 'META'`).Scan(&metaBars))
	require.Zero(t, fbAsset)
	require.Equal(t, 1, metaBars)
}
