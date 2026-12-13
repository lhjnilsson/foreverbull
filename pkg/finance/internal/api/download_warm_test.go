package api

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	internal_pb "github.com/lhjnilsson/foreverbull/pkg/pb"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type warmingMarketdata struct {
	*supplier.MockMarketdata
	batches [][]string
}

func (w *warmingMarketdata) WarmTickers(_ context.Context, tickers []string) error {
	w.batches = append(w.batches, append([]string(nil), tickers...))
	return nil
}

type downloadStream struct {
	ctx  context.Context
	sent []*servicePb.DownloadHistoricalDataResponse
}

func (s *downloadStream) Context() context.Context { return s.ctx }
func (s *downloadStream) Send(rsp *servicePb.DownloadHistoricalDataResponse) error {
	s.sent = append(s.sent, rsp)
	return nil
}
func (s *downloadStream) SetHeader(metadata.MD) error  { return nil }
func (s *downloadStream) SendHeader(metadata.MD) error { return nil }
func (s *downloadStream) SetTrailer(metadata.MD)       {}
func (s *downloadStream) SendMsg(any) error            { return nil }
func (s *downloadStream) RecvMsg(any) error            { return nil }

func TestDownloadHistoricalDataWarmsTheCurrentTickers(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(context.Background(), pool))
	storeRenamedFB(t, pool)
	restore := marketdata.SetQuoteReader(func(context.Context, string, string, string) (marketdata.Quote, error) {
		return marketdata.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	t.Cleanup(restore)

	meta := supplier.NewMockMarketdata(t)
	warm := &warmingMarketdata{MockMarketdata: meta}
	meta.On("SearchAsset", mock.Anything, renamedISIN).Return([]*pb.Asset{{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}}, nil)
	meta.On("GetAsset", mock.Anything, "META").Return(&pb.Asset{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}, nil)
	meta.On("GetOHLC", mock.Anything, "META", mock.Anything, mock.Anything).Return([]*pb.OHLC{{
		Timestamp: timestamppb.New(time.Date(2015, 6, 3, 0, 0, 0, 0, time.UTC)),
		Open:      10, High: 11, Low: 9, Close: 10.5, Volume: 1000,
	}}, nil)

	err = NewMarketdataServer(pool, warm).DownloadHistoricalData(&servicePb.DownloadHistoricalDataRequest{
		Symbols:   []string{"FB"},
		StartDate: &internal_pb.Date{Year: 2015, Month: 1, Day: 1},
		EndDate:   &internal_pb.Date{Year: 2026, Month: 6, Day: 30},
		Provider:  "yahoo",
	}, &downloadStream{ctx: context.Background()})
	require.NoError(t, err)
	require.Equal(t, [][]string{{"META"}}, warm.batches)
	meta.AssertNotCalled(t, "GetAsset", mock.Anything, "FB")
	meta.AssertNotCalled(t, "GetOHLC", mock.Anything, "FB", mock.Anything, mock.Anything)
}

func TestDownloadHistoricalDataListsTheCurrentTicker(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(context.Background(), pool))
	storeRenamedFB(t, pool)
	var asked []string
	restore := marketdata.SetQuoteReader(func(_ context.Context, _, _, symbol string) (marketdata.Quote, error) {
		asked = append(asked, strings.ToUpper(symbol))
		return marketdata.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	t.Cleanup(restore)

	meta := supplier.NewMockMarketdata(t)
	meta.On("SearchAsset", mock.Anything, renamedISIN).Return([]*pb.Asset{{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}}, nil)
	meta.On("GetAsset", mock.Anything, "META").Return(&pb.Asset{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}, nil)
	meta.On("GetOHLC", mock.Anything, "META", mock.Anything, mock.Anything).Return([]*pb.OHLC{{
		Timestamp: timestamppb.New(time.Date(2015, 6, 3, 0, 0, 0, 0, time.UTC)),
		Open:      10, High: 11, Low: 9, Close: 10.5, Volume: 1000,
	}}, nil)

	stream := &downloadStream{ctx: context.Background()}
	err = NewMarketdataServer(pool, dividendClient{meta}).DownloadHistoricalData(&servicePb.DownloadHistoricalDataRequest{
		Symbols:   []string{"FB"},
		StartDate: &internal_pb.Date{Year: 2015, Month: 1, Day: 1},
		EndDate:   &internal_pb.Date{Year: 2026, Month: 6, Day: 30},
		Provider:  "yahoo",
	}, stream)
	require.NoError(t, err)
	require.Contains(t, asked, "META")
	require.NotContains(t, asked, "FB")
	meta.AssertNotCalled(t, "GetAsset", mock.Anything, "FB")
}

type failingWarm struct {
	*supplier.MockMarketdata
}

func (failingWarm) WarmTickers(context.Context, []string) error {
	return errors.New("api.openfigi.com: boom upstream")
}

func (failingWarm) GetDividends(context.Context, string, time.Time, *time.Time) ([]supplier.Dividend, error) {
	return []supplier.Dividend{}, nil
}

type dividendClient struct {
	supplier.Marketdata
}

func (dividendClient) GetDividends(context.Context, string, time.Time, *time.Time) ([]supplier.Dividend, error) {
	return []supplier.Dividend{}, nil
}

func TestDownloadContinuesWhenTheTickerBatchFails(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, repository.Recreate(context.Background(), pool))
	storeRenamedFB(t, pool)
	restore := marketdata.SetQuoteReader(func(context.Context, string, string, string) (marketdata.Quote, error) {
		return marketdata.Quote{Exchange: "NMS", Currency: "USD", Reported: true}, nil
	})
	t.Cleanup(restore)

	meta := supplier.NewMockMarketdata(t)
	meta.On("SearchAsset", mock.Anything, renamedISIN).Return([]*pb.Asset{{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}}, nil)
	meta.On("GetAsset", mock.Anything, "META").Return(&pb.Asset{
		Symbol: "META", Name: "Meta Platforms, Inc.", ISIN: renamedISIN,
	}, nil)
	meta.On("GetOHLC", mock.Anything, "META", mock.Anything, mock.Anything).Return([]*pb.OHLC{{
		Timestamp: timestamppb.New(time.Date(2015, 6, 3, 0, 0, 0, 0, time.UTC)),
		Open:      10, High: 11, Low: 9, Close: 10.5, Volume: 1000,
	}}, nil)

	stream := &downloadStream{ctx: context.Background()}
	err = NewMarketdataServer(pool, failingWarm{meta}).DownloadHistoricalData(&servicePb.DownloadHistoricalDataRequest{
		Symbols:   []string{"FB"},
		StartDate: &internal_pb.Date{Year: 2015, Month: 1, Day: 1},
		EndDate:   &internal_pb.Date{Year: 2026, Month: 6, Day: 30},
		Provider:  "yahoo",
	}, stream)
	require.NoError(t, err)
	require.NotEmpty(t, stream.sent)
	require.Equal(t, servicePb.DownloadHistoricalDataResponse_STATUS_OK, stream.sent[0].GetStatus(), stream.sent[0].GetError())
	require.NotContains(t, stream.sent[0].GetError(), "boom")
	require.NotContains(t, stream.sent[0].GetError(), "api.openfigi.com")
	meta.AssertNumberOfCalls(t, "GetAsset", 1)
}
