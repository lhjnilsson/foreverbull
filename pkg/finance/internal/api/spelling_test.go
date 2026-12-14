package api

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
)

func TestDownloadOfAStoredBRKBWithNoIsinAsksYahooForBRKDashB(t *testing.T) {
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(context.Background(), environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	end := time.Date(2024, 6, 28, 0, 0, 0, 0, time.UTC)
	bar := []*pb.OHLC{{
		Timestamp: timestamppb.New(time.Date(2024, 6, 3, 0, 0, 0, 0, time.UTC)),
		Open:      400, High: 405, Low: 398, Close: 402, Volume: 100,
	}}
	cases := []struct {
		provider string
		asked    string
		refresh  bool
	}{
		{provider: "yahoo", asked: "BRK-B"},
		{provider: "yahoo", asked: "BRK-B", refresh: true},
		{provider: "alpaca", asked: "BRK.B"},
		{provider: "stooq", asked: "brk-b.us"},
	}
	for _, tc := range cases {
		name := tc.provider
		if tc.refresh {
			name = "refresh " + tc.provider
		}
		t.Run(name, func(t *testing.T) {
			require.NoError(t, repository.Recreate(context.Background(), pool))
			seedLegacyBRKB(t, pool)
			if tc.refresh {
				seedLegacyBRKBBar(t, pool, start)
			}
			meta := supplier.NewMockMarketdata(t)
			meta.On("GetAsset", mock.Anything, "BRK-B").Return(&pb.Asset{
				Symbol: "BRK-B", Name: "Berkshire Hathaway",
			}, nil)
			bars := supplier.NewMockMarketdata(t)
			bars.On("GetOHLC", mock.Anything, tc.asked, mock.Anything, mock.Anything).Return(bar, nil)
			stream := &countingStream{}
			fs := NewMarketdataServer(pool, meta)
			blocked := fs.downloadSymbol(context.Background(), newDownloadSender(stream, func() {}),
				"BRKB", start, &end, tc.provider, "",
				repository.Asset{Conn: pool}, repository.OHLC{Conn: pool}, dividendFree{bars})
			require.Nil(t, blocked)
			require.Len(t, stream.sent, 1)
			require.Equal(t, servicePb.DownloadHistoricalDataResponse_STATUS_OK, stream.sent[0].GetStatus(), stream.sent[0].GetError())
			bars.AssertCalled(t, "GetOHLC", mock.Anything, tc.asked, mock.Anything, mock.Anything)
			bars.AssertNotCalled(t, "GetOHLC", mock.Anything, "BRKB", mock.Anything, mock.Anything)
			var stored string
			require.NoError(t, pool.QueryRow(context.Background(),
				`SELECT symbol FROM ohlc WHERE provider = $1 ORDER BY time DESC LIMIT 1`, tc.provider).Scan(&stored))
			require.Equal(t, "BRKB", stored)
		})
	}
}

func seedLegacyBRKB(t *testing.T, pool *pgxpool.Pool) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_brk', 'Berkshire', 'equity', now(), 'migration')`)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_brk', 'ticker', 'US', 'BRKB', '2010-01-01', 'migration', now())`)
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), `
		INSERT INTO asset (symbol, name) VALUES ('BRKB', 'Berkshire')`)
	require.NoError(t, err)
}

func seedLegacyBRKBBar(t *testing.T, pool *pgxpool.Pool, day time.Time) {
	t.Helper()
	_, err := pool.Exec(context.Background(), `
		INSERT INTO ohlc (provider, symbol, time, open, high, low, close, volume)
		VALUES ('yahoo', 'BRKB', $1, 1, 2, 0.5, 1, 10)`, day)
	require.NoError(t, err)
}
