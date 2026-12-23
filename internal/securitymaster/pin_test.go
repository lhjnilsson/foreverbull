package securitymaster

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
)

func TestPinIsManualAndKeepsHistory(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	first, err := PinInstrument(ctx, pool, PinRequest{
		Symbol: "BRK.B", ShareClassFIGI: "BBG001S90346", CompositeFIGI: "BBG000B9XRY4", Name: "Berkshire",
	})
	require.NoError(t, err)
	require.Equal(t, "BRK-B", first.Symbol)
	require.Equal(t, "manual", pinSource(t, ctx, pool, first.InstrumentID, "figi_share_class", "BBG001S90346"))

	got, ok, err := LookupManual(ctx, pool, "BRK/B")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "BBG001S90346", got.ShareClassFIGI)
	require.Equal(t, first.InstrumentID, got.InstrumentID)

	second, err := PinInstrument(ctx, pool, PinRequest{
		Symbol: "BRK-B", ShareClassFIGI: "BBG00PN00016", CompositeFIGI: "BBG00PN00025",
	})
	require.NoError(t, err)
	require.Equal(t, first.InstrumentID, second.InstrumentID)

	var kept int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM instrument_identifier
		 WHERE instrument_id = $1 AND scheme = 'figi_share_class' AND value = 'BBG001S90346'
		   AND superseded_at IS NOT NULL AND source = 'manual'`, first.InstrumentID).Scan(&kept))
	require.Equal(t, 1, kept)
	current, ok, err := LookupManual(ctx, pool, "BRK-B")
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, "BBG00PN00016", current.ShareClassFIGI)
	require.Equal(t, "BBG00PN00025", current.CompositeFIGI)
}

func TestPinInstrumentReportsATickerAndFigiConflict(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_tick', 'Tick', 'equity', now(), 'test'),
		       ('ins_figi', 'Figi', 'equity', now(), 'test')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_tick', 'ticker', 'US', 'BRK-B', '2010-01-01', 'migration', now()),
		       ('ins_figi', 'figi_share_class', '', 'BBG001S90346', '2010-01-01', 'migration', now())`)
	require.NoError(t, err)

	_, err = PinInstrument(ctx, pool, PinRequest{
		Symbol: "BRK.B", ShareClassFIGI: "BBG001S90346", CompositeFIGI: "BBG000B9XRY4",
	})
	var conflict *PinConflictError
	require.ErrorAs(t, err, &conflict)
	require.Equal(t, "BRK-B", conflict.Symbol)
}

func TestPinRefusesWhenAnotherInstrumentHoldsTheFoldedTicker(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_figi', 'Pinned', 'equity', now(), 'test'),
		       ('ins_other', 'Other', 'equity', now(), 'test')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_figi', 'figi_share_class', '', 'BBG001S90346', '2010-01-01', 'migration', now()),
		       ('ins_figi', 'figi_composite', '', 'BBG000DWG505', '2010-01-01', 'migration', now()),
		       ('ins_other', 'ticker', 'US', 'BRKB', '2010-01-01', 'migration', now())`)
	require.NoError(t, err)

	_, err = PinInstrument(ctx, pool, PinRequest{
		Symbol: "BRK.B", ShareClassFIGI: "BBG001S90346", CompositeFIGI: "BBG000DWG505",
	})
	var conflict *PinConflictError
	require.ErrorAs(t, err, &conflict)
	require.Equal(t, "BRK-B", conflict.Symbol)

	var open int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM instrument_identifier
		 WHERE instrument_id = 'ins_other' AND scheme = 'ticker' AND namespace = 'US'
		   AND value = 'BRKB' AND superseded_at IS NULL`).Scan(&open))
	require.Equal(t, 1, open)
	var added int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM instrument_identifier
		 WHERE instrument_id = 'ins_figi' AND scheme = 'ticker' AND superseded_at IS NULL`).Scan(&added))
	require.Zero(t, added)
}

func TestManualPinAppliesToAnISINHoldingThroughItsListing(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	const isin = "US0378331005"
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, isin, name, kind, created_at, created_by)
		VALUES ('ins_aapl', $1, 'Apple', 'equity', now(), 'test')`, isin)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_aapl', 'figi_share_class', '', 'BBG001S5N8V8', '2010-01-01', 'migration', now())`)
	require.NoError(t, err)

	_, ok, err := LookupManualForListing(ctx, pool, isin)
	require.NoError(t, err)
	require.False(t, ok, "a share class with no listing is not the holding's pin")

	_, err = pool.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ('ins_aapl', 'US', 'USD', '2010-01-01')`)
	require.NoError(t, err)
	_, ok, err = LookupManualForListing(ctx, pool, isin)
	require.NoError(t, err)
	require.False(t, ok, "a listing with no manual pin is not a pin")

	pinned, err := PinInstrument(ctx, pool, PinRequest{
		Symbol: "AAPL", ShareClassFIGI: "BBG001S5N8V8", CompositeFIGI: "BBG000B9XRY4", Name: "Apple",
	})
	require.NoError(t, err)
	require.Equal(t, "ins_aapl", pinned.InstrumentID)

	got, ok, err := LookupManualForListing(ctx, pool, isin)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, pinned.InstrumentID, got.InstrumentID)
	require.Equal(t, "BBG001S5N8V8", got.ShareClassFIGI)
	require.Equal(t, "AAPL", got.Symbol)

	_, err = pool.Exec(ctx, `DELETE FROM listing WHERE instrument_id = 'ins_aapl'`)
	require.NoError(t, err)
	_, ok, err = LookupManualForListing(ctx, pool, isin)
	require.NoError(t, err)
	require.False(t, ok, "without the holding's listing the pin does not apply")
}

func TestPinIgnoresAnExpiredTickerRow(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_old', 'Old', 'equity', now(), 'test')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, valid_to, source, recorded_at)
		VALUES ('ins_old', 'ticker', 'US', 'ZZZX', '2010-01-01', CURRENT_DATE, 'migration', now())`)
	require.NoError(t, err)

	pinned, err := PinInstrument(ctx, pool, PinRequest{
		Symbol: "ZZZX", ShareClassFIGI: "BBG00PN00016", CompositeFIGI: "BBG00PN00025", Name: "New",
	})
	require.NoError(t, err)
	require.NotEqual(t, "ins_old", pinned.InstrumentID)
}

func TestLookupManualRefusesTwoCurrentSpellings(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)

	_, err = pool.Exec(ctx, `
		INSERT INTO instrument (id, name, kind, created_at, created_by)
		VALUES ('ins_dash', 'Dash', 'equity', now(), 'test'),
		       ('ins_fold', 'Fold', 'equity', now(), 'test')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES
			('ins_dash', 'ticker', 'US', 'BRK-B', CURRENT_DATE, 'manual', now()),
			('ins_dash', 'figi_share_class', '', 'BBG001S90346', CURRENT_DATE, 'manual', now()),
			('ins_dash', 'figi_composite', '', 'BBG000DWG505', CURRENT_DATE, 'manual', now()),
			('ins_fold', 'ticker', 'US', 'BRKB', CURRENT_DATE, 'manual', now()),
			('ins_fold', 'figi_share_class', '', 'BBG00PN00016', CURRENT_DATE, 'manual', now()),
			('ins_fold', 'figi_composite', '', 'BBG00PN00025', CURRENT_DATE, 'manual', now())`)
	require.NoError(t, err)

	_, _, err = LookupManual(ctx, pool, "BRK-B")
	require.EqualError(t, err, "pin BRK-B: more than one manual ticker")
}

func TestPinInstrumentRefusesABadTickerAndFIGI(t *testing.T) {
	ctx := context.Background()
	_, err := PinInstrument(ctx, nil, PinRequest{
		Symbol: ".", ShareClassFIGI: "BBG001S5N8V8", CompositeFIGI: "BBG000B9XRY4",
	})
	require.ErrorIs(t, err, ErrInvalidTicker)

	_, err = PinInstrument(ctx, nil, PinRequest{
		Symbol: "AAPL", ShareClassFIGI: "BBG00PIN0001", CompositeFIGI: "BBG000B9XRY4",
	})
	require.ErrorIs(t, err, ErrShareClassFIGI)
}

func pinSource(t *testing.T, ctx context.Context, pool *pgxpool.Pool, instrumentID, scheme, value string) string {
	t.Helper()
	var source string
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT source FROM instrument_identifier
		 WHERE instrument_id = $1 AND scheme = $2 AND value = $3 AND superseded_at IS NULL`,
		instrumentID, scheme, value).Scan(&source))
	return source
}
