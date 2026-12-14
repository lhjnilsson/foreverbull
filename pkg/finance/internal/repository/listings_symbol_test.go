package repository

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/trading"
)

func TestListingsFileBecomesProviderSymbols(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	_, err = pool.Exec(ctx, `INSERT INTO instrument (id, isin, name) VALUES ('US0378331005', 'US0378331005', 'Apple')`)
	require.NoError(t, err)
	var listingID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ('US0378331005', 'US', 'USD', '2010-01-01') RETURNING id`).Scan(&listingID))

	dir := t.TempDir()
	path := filepath.Join(dir, "listings.json")
	require.NoError(t, os.WriteFile(path, []byte(`[
		{"isin":"US0378331005","symbol":"AAPL","currency":"USD","alpaca_symbol":"AAPL",
		 "saxo_uic":211,"saxo_asset_type":"Stock","ibkr_conid":265598,
		 "ig_epic":"UA.D.AAPL.DAILY.IP","ig_share_size":1}
	]`), 0o644))
	book, err := trading.Load(path)
	require.NoError(t, err)
	require.NoError(t, book.Store(ctx, pool))

	rows := map[string]string{}
	scanned, err := pool.Query(ctx, `
		SELECT provider, symbol, listing_id, evidence
		  FROM provider_symbol WHERE instrument_id = 'US0378331005' ORDER BY provider`)
	require.NoError(t, err)
	defer scanned.Close()
	for scanned.Next() {
		var provider, symbol, evidence string
		var gotListing int64
		require.NoError(t, scanned.Scan(&provider, &symbol, &gotListing, &evidence))
		require.Equal(t, listingID, gotListing)
		require.Equal(t, "broker", evidence)
		rows[provider] = symbol
	}
	require.NoError(t, scanned.Err())
	require.Equal(t, map[string]string{
		"alpaca": "AAPL",
		"ibkr":   "265598",
		"ig":     "UA.D.AAPL.DAILY.IP",
		"saxo":   "211",
	}, rows)
}
