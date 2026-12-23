package repository

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
)

func TestPinOnALegacyBRKBInstrumentKeepsOneOpenTickerWindow(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_brk', 'Berkshire', 'equity', now(), 'migration')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES
			('ins_brk', 'ticker', 'US', 'BRKB', '2010-01-01', 'migration', now()),
			('ins_brk', 'figi_share_class', '', 'BBG001S90346', '2010-01-01', 'migration', now()),
			('ins_brk', 'figi_composite', '', 'BBG000DWG505', '2010-01-01', 'migration', now())`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ('ins_brk', 'US', 'USD', '2010-01-01')`)
	require.NoError(t, err)

	pinned, err := securitymaster.PinInstrument(ctx, pool, securitymaster.PinRequest{
		Symbol: "BRK.B", ShareClassFIGI: "BBG001S90346", CompositeFIGI: "BBG000DWG505", Name: "Berkshire",
	})
	require.NoError(t, err)
	require.Equal(t, "ins_brk", pinned.InstrumentID)
	require.Equal(t, "BRK-B", pinned.Symbol)

	var open []string
	rows, err := pool.Query(ctx, `
		SELECT value FROM instrument_identifier
		 WHERE instrument_id = 'ins_brk' AND scheme = 'ticker' AND namespace = 'US'
		   AND superseded_at IS NULL
		 ORDER BY value`)
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var value string
		require.NoError(t, rows.Scan(&value))
		open = append(open, value)
	}
	require.NoError(t, rows.Err())
	require.Equal(t, []string{"BRKB"}, open)

	day := time.Now().UTC().Add(48 * time.Hour)
	day = time.Date(day.Year(), day.Month(), day.Day(), 0, 0, 0, 0, time.UTC)
	backtests := Backtest{Conn: pool}
	_, _, err = backtests.Create(ctx, &backtest.Backtest{
		Name: "pinned", Benchmark: "BRK-B", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: int32(day.Year()), Month: int32(day.Month()), Day: int32(day.Day())},
			EndDate:   &pb.Date{Year: int32(day.Year()), Month: int32(day.Month()), Day: int32(day.Day())},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "BRK-B", Enabled: true}},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, "pinned")
	require.NoError(t, err)
	created, err := (&Execution{Conn: pool}).Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: int32(day.Year()), Month: int32(day.Month()), Day: int32(day.Day())},
		EndDate:   &pb.Date{Year: int32(day.Year()), Month: int32(day.Month()), Day: int32(day.Day())},
	}, nil)
	require.NoError(t, err)
	manifest, found, err := LoadManifest(ctx, pool, created.GetId())
	require.NoError(t, err)
	require.True(t, found)
	mapped, err := ApplyManifest(manifest, day, []PositionRef{{SID: 0, Symbol: "BRKB"}})
	require.NoError(t, err)
	require.Equal(t, "BRKB", mapped[0].SymbolOnDay)
	require.Equal(t, "BRK-B", providerSymbol(t, manifest, "ins_brk", "yahoo"))
}

func TestStampAfterAPinOnALegacyBRKBInstrumentAcceptsTheStoredName(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_brk', 'Berkshire', 'equity', now(), 'migration')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES
			('ins_brk', 'ticker', 'US', 'BRKB', '2010-01-01', 'migration', now()),
			('ins_brk', 'figi_share_class', '', 'BBG001S90346', '2010-01-01', 'migration', now()),
			('ins_brk', 'figi_composite', '', 'BBG000DWG505', '2010-01-01', 'migration', now())`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ('ins_brk', 'US', 'USD', '2010-01-01')`)
	require.NoError(t, err)
	_, err = securitymaster.PinInstrument(ctx, pool, securitymaster.PinRequest{
		Symbol: "BRK.B", ShareClassFIGI: "BBG001S90346", CompositeFIGI: "BBG000DWG505", Name: "Berkshire",
	})
	require.NoError(t, err)

	backtests := Backtest{Conn: pool}
	_, _, err = backtests.Create(ctx, &backtest.Backtest{
		Name: "stamped", Benchmark: "BRKB", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "BRKB", Enabled: true}},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, "stamped")
	require.NoError(t, err)
	created, err := (&Execution{Conn: pool}).Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
	}, nil)
	require.NoError(t, err)
	manifest, found, err := LoadManifest(ctx, pool, created.GetId())
	require.NoError(t, err)
	require.True(t, found)

	today := time.Now().UTC()
	today = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC)
	for _, day := range []time.Time{today.AddDate(0, 0, -1), today.AddDate(0, 0, 1)} {
		require.Equal(t, 1, coveringTickers(manifest, day), day.Format("2006-01-02"))
		mapped, err := ApplyManifest(manifest, day, []PositionRef{{SID: 0, Symbol: "BRKB"}})
		require.NoError(t, err)
		require.Equal(t, "BRKB", mapped[0].SymbolOnDay)
	}
}

// A pin of a new instrument starts on the day it is made. There is no
// window before that day: the pin attests the ticker from then on, and a
// backtest that starts earlier still has no record of it. An instrument
// that already had the ticker keeps the earlier window.
func TestNewInstrumentPinHasNoWindowBeforeThePinDate(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	pinned, err := securitymaster.PinInstrument(ctx, pool, securitymaster.PinRequest{
		Symbol: "ZZZP", ShareClassFIGI: "BBG00PN00016", CompositeFIGI: "BBG00PN00025", Name: "Pinned",
	})
	require.NoError(t, err)

	var onPinDay int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM instrument_identifier
		 WHERE instrument_id = $1 AND superseded_at IS NULL
		   AND valid_from = CURRENT_DATE`, pinned.InstrumentID).Scan(&onPinDay))
	require.Equal(t, 3, onPinDay)

	var before int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM instrument_identifier
		 WHERE instrument_id = $1 AND valid_from < CURRENT_DATE`, pinned.InstrumentID).Scan(&before))
	require.Zero(t, before)

	past := time.Date(2000, 1, 3, 0, 0, 0, 0, time.UTC)
	_, err = instrumentForSymbol(ctx, pool, "ZZZP", past, time.Now().UTC().Add(time.Minute))
	require.ErrorIs(t, err, errNoInstrument)

	var today time.Time
	require.NoError(t, pool.QueryRow(ctx, `SELECT CURRENT_DATE`).Scan(&today))
	id, err := instrumentForSymbol(ctx, pool, "ZZZP", today, time.Now().UTC().Add(time.Minute))
	require.NoError(t, err)
	require.Equal(t, pinned.InstrumentID, id)
}

func coveringTickers(manifest Manifest, day time.Time) int {
	n := 0
	for _, sid := range manifest.Sids {
		for _, window := range sid.Windows {
			if window.Kind == "ticker" && covers(window, day) {
				n++
			}
		}
	}
	return n
}
