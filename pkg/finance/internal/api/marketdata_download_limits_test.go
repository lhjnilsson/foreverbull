package api_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"buf.build/go/protovalidate"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/api"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	internal_pb "github.com/lhjnilsson/foreverbull/pkg/pb"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/mock"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// A symbol repeated in one request is fetched, stored and reported once.
func (suite *MarketdataTest) TestDownloadHistoricalDataSkipsRepeatedSymbols() {
	suite.marketdata.On("GetAsset", mock.Anything, "AAPL").
		Return(&pb.Asset{Symbol: "AAPL", Name: "Apple Inc."}, nil).Once()
	suite.marketdata.On("GetOHLC", mock.Anything, "AAPL", mock.Anything, mock.Anything).Return([]*pb.OHLC{{
		Timestamp: timestamppb.New(time.Date(2024, 6, 3, 0, 0, 0, 0, time.UTC)),
		Open:      1, High: 2, Low: 0.5, Close: 1.5, Volume: 100,
	}}, nil).Once()

	rsp, err := suite.client.DownloadHistoricalData(context.Background(), &servicePb.DownloadHistoricalDataRequest{
		Symbols:   []string{"AAPL", "AAPL", "AAPL"},
		StartDate: &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		EndDate:   &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		Provider:  "yahoo",
	})
	suite.Require().NoError(err)
	msgs := suite.recvAll(rsp)
	suite.Require().Len(msgs, 1)
	suite.Equal("AAPL", msgs[0].GetSymbol())
	suite.Equal(servicePb.DownloadHistoricalDataResponse_STATUS_OK, msgs[0].GetStatus(), msgs[0].GetError())
}

// BRK.B and BRK-B are one share class. Bars are stored as BRKB.
// Yahoo is asked for BRK-B. BRKB alone is not a second request when
// a separated spelling is in the same request.
func (suite *MarketdataTest) TestDownloadHistoricalDataFetchesShareClassSpellingsOnce() {
	suite.marketdata.On("GetAsset", mock.Anything, "BRK-B").
		Return(&pb.Asset{Symbol: "BRK-B", Name: "Berkshire Hathaway Inc."}, nil).Once()
	suite.marketdata.On("GetOHLC", mock.Anything, "BRK-B", mock.Anything, mock.Anything).Return([]*pb.OHLC{{
		Timestamp: timestamppb.New(time.Date(2024, 6, 3, 0, 0, 0, 0, time.UTC)),
		Open:      400, High: 405, Low: 398, Close: 402, Volume: 100,
	}}, nil).Once()

	rsp, err := suite.client.DownloadHistoricalData(context.Background(), &servicePb.DownloadHistoricalDataRequest{
		Symbols:   []string{"BRK.B", "BRK-B"},
		StartDate: &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		EndDate:   &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		Provider:  "yahoo",
	})
	suite.Require().NoError(err)
	msgs := suite.recvAll(rsp)
	suite.Require().Len(msgs, 1)
	suite.Equal("BRK.B", msgs[0].GetSymbol())
	var stored string
	suite.Require().NoError(suite.pgx.QueryRow(context.Background(), `SELECT symbol FROM ohlc LIMIT 1`).Scan(&stored))
	suite.Equal("BRKB", stored)
	suite.Equal(servicePb.DownloadHistoricalDataResponse_STATUS_OK, msgs[0].GetStatus(), msgs[0].GetError())
	suite.marketdata.AssertNumberOfCalls(suite.T(), "GetAsset", 1)
	suite.marketdata.AssertNumberOfCalls(suite.T(), "GetOHLC", 1)
}

// distinctSymbols is n distinct symbols.
func distinctSymbols(n int) []string {
	symbols := make([]string, 0, n)
	for i := range n {
		symbols = append(symbols, fmt.Sprintf("S%05d", i))
	}
	return symbols
}

// download starts a download that fails within a few seconds instead of at
// the test binary's timeout when the server never ends the stream.
func (suite *MarketdataTest) download(symbols []string) servicePb.Marketdata_DownloadHistoricalDataClient {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	suite.T().Cleanup(cancel)
	rsp, err := suite.client.DownloadHistoricalData(ctx, &servicePb.DownloadHistoricalDataRequest{
		Symbols:   symbols,
		StartDate: &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		Provider:  "yahoo",
	})
	suite.Require().NoError(err)
	return rsp
}

// requireRefused checks that the download ended with InvalidArgument and
// message, before any provider call and with nothing stored.
func (suite *MarketdataTest) requireRefused(rsp servicePb.Marketdata_DownloadHistoricalDataClient, message string) {
	_, err := rsp.Recv()
	suite.Require().Error(err)
	st, ok := status.FromError(err)
	suite.Require().True(ok)
	suite.Equal(codes.InvalidArgument, st.Code())
	suite.Equal(message, st.Message())
	suite.marketdata.AssertNotCalled(suite.T(), "GetAsset", mock.Anything, mock.Anything)
	suite.marketdata.AssertNotCalled(suite.T(), "GetOHLC", mock.Anything, mock.Anything, mock.Anything, mock.Anything)
	var assets, bars int
	suite.Require().NoError(suite.pgx.QueryRow(context.Background(),
		`SELECT (SELECT count(*) FROM asset), (SELECT count(*) FROM ohlc)`).Scan(&assets, &bars))
	suite.Zero(assets, "nothing may be stored for a refused download")
	suite.Zero(bars, "nothing may be stored for a refused download")
}

func (suite *MarketdataTest) TestDownloadSymbolCapIsTenThousand() {
	suite.Equal(10_000, marketdata.MaxDownloadSymbols)
}

const overCapMessage = "one download can carry at most 10,000 distinct symbols, and this one has more. " +
	"Split it into smaller downloads."

// One distinct symbol over the cap is refused before any provider call.
func (suite *MarketdataTest) TestDownloadHistoricalDataRefusesOneOverTheCap() {
	rsp := suite.download(distinctSymbols(marketdata.MaxDownloadSymbols + 1))
	suite.requireRefused(rsp, overCapMessage)
}

// Exactly the cap is allowed, and repeats on top don't count.
func (suite *MarketdataTest) TestDownloadHistoricalDataAllowsExactlyTheCap() {
	symbols := distinctSymbols(marketdata.MaxDownloadSymbols)
	suite.requireCapDownload(append(symbols, symbols[0], symbols[1]), symbols)
}

// The cap counts folded names: 9,999 symbols plus BRKB (from BRK.B,
// BRK-B and BRKB) is exactly the cap, so it is allowed.
func (suite *MarketdataTest) TestDownloadHistoricalDataCountsShareClassSpellingsOnceAgainstTheCap() {
	plain := distinctSymbols(marketdata.MaxDownloadSymbols - 1)
	suite.requireCapDownload(append(plain, "BRK.B", "BRK-B", "BRKB"), append(plain, "BRK.B"))
}

// errCapNotFound is the asset lookup answer for a cap download. Every symbol
// fails before a bar is stored, so the stream length is the cap check.
var errCapNotFound = errors.New("not found")

// capNotFound answers every lookup with errCapNotFound and nothing else.
type capNotFound struct{}

func (capNotFound) GetAsset(context.Context, string) (*pb.Asset, error) {
	return nil, errCapNotFound
}

func (capNotFound) SearchAsset(context.Context, string) ([]*pb.Asset, error) {
	return nil, errCapNotFound
}

func (capNotFound) GetIndex(context.Context, string) ([]*pb.Asset, error) {
	return nil, errCapNotFound
}

func (capNotFound) GetOHLC(context.Context, string, time.Time, *time.Time) ([]*pb.OHLC, error) {
	return nil, errCapNotFound
}

// capStream records each result in this process. The suite client writes
// through a 1MB bufconn, and Send blocks while that window is full. With
// 10,000 results that wait meets the 10s deadline and the RPC ends
// DeadlineExceeded.
type capStream struct {
	grpc.ServerStream

	ctx  context.Context
	sent []*servicePb.DownloadHistoricalDataResponse
}

func (s *capStream) Context() context.Context { return s.ctx }

func (s *capStream) Send(rsp *servicePb.DownloadHistoricalDataResponse) error {
	s.sent = append(s.sent, rsp)
	return nil
}

// capNotFoundSentence is the STATUS_ERROR text for a symbol whose asset
// lookup failed. The provider's own "not found" stays in the log.
func capNotFoundSentence(symbol string) string {
	return fmt.Sprintf("couldn't download prices for %s. Try again in a few minutes, "+
		"or use another provider with --provider.", symbol)
}

// requireCapDownload runs symbols, which are exactly the cap, to completion.
// The handler call skips the gRPC interceptor, so protovalidate runs on the
// request here. The 10s deadline is the same bound as download. It fires
// only when the workers do not finish. Result lines are not written to
// stderr: 10,000 error logs fill the pipe and block the workers on the write.
// expected is each distinct symbol, reported once, in the spelling the
// download keeps (BRK.B, not also BRK-B and BRKB).
func (suite *MarketdataTest) requireCapDownload(symbols, expected []string) {
	// MarketdataTest stays sequential. No parallel subtest or suite may run
	// while this swaps the process-wide logger.
	prev := log.Logger
	log.Logger = zerolog.New(io.Discard).Level(zerolog.Disabled)
	defer func() { log.Logger = prev }()

	req := &servicePb.DownloadHistoricalDataRequest{
		Symbols:   symbols,
		StartDate: &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		Provider:  "yahoo",
	}
	validator, err := protovalidate.New()
	suite.Require().NoError(err)
	suite.Require().NoError(validator.Validate(req))

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	suite.T().Cleanup(cancel)
	stream := &capStream{ctx: ctx}
	err = api.NewMarketdataServer(suite.pgx, dividendFree{capNotFound{}}).DownloadHistoricalData(req, stream)
	suite.Require().NoError(err)

	got := make(map[string]string, len(stream.sent))
	for _, msg := range stream.sent {
		_, seen := got[msg.GetSymbol()]
		suite.False(seen, "symbol reported twice: %s", msg.GetSymbol())
		suite.Equal(servicePb.DownloadHistoricalDataResponse_STATUS_ERROR, msg.GetStatus(), msg.GetSymbol())
		got[msg.GetSymbol()] = msg.GetError()
	}
	suite.Len(got, len(expected))
	for _, symbol := range expected {
		errText, ok := got[symbol]
		suite.True(ok, "missing symbol %s", symbol)
		suite.Equal(capNotFoundSentence(symbol), errText)
	}
}

// More than 20,000 raw symbols is refused by the request's validation rule
// before the service reads the list, even when they are all repeats.
func (suite *MarketdataTest) TestDownloadHistoricalDataRefusesTooLongARawList() {
	symbols := make([]string, 20_001)
	for i := range symbols {
		symbols[i] = "AAPL"
	}
	_, err := suite.download(symbols).Recv()
	suite.Require().Error(err)
	suite.Equal(codes.InvalidArgument, status.Code(err))
	suite.marketdata.AssertNotCalled(suite.T(), "GetAsset", mock.Anything, mock.Anything)
}

// A blank symbol is refused by its position with the invalid-ticker
// sentence, not sent to the provider as a per-symbol STATUS_ERROR.
func (suite *MarketdataTest) TestDownloadHistoricalDataRefusesABlankSymbol() {
	for _, blank := range []string{"", "   "} {
		rsp := suite.download([]string{"AAPL", "MSFT", blank, "AAPL"})
		suite.requireRefused(rsp,
			"symbol 3 of 4 isn't a valid ticker (use 1 to 32 letters, digits, or . ^ = _ -)")
	}
}

// The provider fetch gets the request ctx: when the client cancels the
// download, the fetch in flight sees its ctx end and stops.
func (suite *MarketdataTest) TestDownloadHistoricalDataCancelStopsTheFetch() {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	entered := make(chan struct{})
	stopped := make(chan error, 1)
	suite.marketdata.On("GetAsset", mock.Anything, "AAPL").Return(&pb.Asset{Symbol: "AAPL", Name: "Apple Inc."}, nil)
	suite.marketdata.On("GetOHLC", mock.Anything, "AAPL", mock.Anything, mock.Anything).
		Return(func(fetchCtx context.Context, _ string, _ time.Time, _ *time.Time) ([]*pb.OHLC, error) {
			close(entered)
			select {
			case <-fetchCtx.Done():
				stopped <- fetchCtx.Err()
			case <-time.After(10 * time.Second):
				stopped <- errors.New("the fetch ctx never ended")
			}
			return nil, fetchCtx.Err()
		}).Once()

	rsp, err := suite.client.DownloadHistoricalData(ctx, &servicePb.DownloadHistoricalDataRequest{
		Symbols:   []string{"AAPL"},
		StartDate: &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		Provider:  "yahoo",
	})
	suite.Require().NoError(err)
	select {
	case <-entered:
	case <-time.After(10 * time.Second):
		suite.FailNow("the fetch never started")
	}
	cancel()
	suite.Require().ErrorIs(<-stopped, context.Canceled)
	// The stream ends with the client's cancel, not with a result.
	for {
		if _, err := rsp.Recv(); err != nil {
			suite.Require().NotErrorIs(err, io.EOF, "a cancelled download must not end cleanly")
			break
		}
	}
}
