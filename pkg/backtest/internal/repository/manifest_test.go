package repository

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
)

func TestBackfillManifestMapsStoredPositions(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	aapl := seedListed(t, ctx, pool, "US0378331005", "AAPL", "Apple")
	msft := seedListed(t, ctx, pool, "US5949181045", "MSFT", "Microsoft")

	backtests := Backtest{Conn: pool}
	_, _, err = backtests.Create(ctx, &backtest.Backtest{
		Name: "book", Benchmark: "AAPL", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			Assets: []*backtest.Backtest_Period_Asset{
				{Symbol: "AAPL", Enabled: true},
				{Symbol: "MSFT", Enabled: true},
			},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, "book")
	require.NoError(t, err)

	var executionID string
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO backtest_execution (session, start_date, end_date, provider, status)
		VALUES ($1, '2024-01-02', '2024-06-28', 'yahoo', 'running')
		RETURNING id`, session.GetId()).Scan(&executionID))

	require.NoError(t, BackfillManifests(ctx, pool))
	manifest, found, err := LoadManifest(ctx, pool, executionID)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "backfill", manifest.Source)
	require.Equal(t, []string{aapl.instrument, msft.instrument}, instrumentOrder(manifest))
	require.Equal(t, aapl.listing, listingOf(manifest, aapl.instrument))
	require.Equal(t, msft.listing, listingOf(manifest, msft.instrument))
	require.Equal(t, "AAPL", providerSymbol(t, manifest, aapl.instrument, "yahoo"))
	require.Empty(t, providerSymbolOrEmpty(manifest, aapl.instrument, "stooq"))
	require.Empty(t, providerSymbolOrEmpty(manifest, msft.instrument, "alpaca"))

	day := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	mapped, err := ApplyManifest(manifest, day, []PositionRef{
		{SID: 0, Symbol: "AAPL"},
		{SID: 1, Symbol: "MSFT"},
	})
	require.NoError(t, err)
	require.Equal(t, "AAPL", mapped[0].Symbol)
	require.Equal(t, aapl.instrument, mapped[0].InstrumentID)
	require.Equal(t, aapl.listing, mapped[0].ListingID)
	require.Equal(t, "AAPL", mapped[0].SymbolOnDay)
	require.Equal(t, msft.instrument, mapped[1].InstrumentID)
	require.Equal(t, "MSFT", mapped[1].SymbolOnDay)

	// A later ticker correction is not what this execution resolved.
	_, err = pool.Exec(ctx, `
		UPDATE instrument_identifier
		   SET superseded_at = now()
		 WHERE instrument_id = $1 AND scheme = 'ticker' AND superseded_at IS NULL`, aapl.instrument)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ($1, 'ticker', 'US', 'AAPL2', '2010-01-01', 'migration', now())`, aapl.instrument)
	require.NoError(t, err)

	second, err := (&Execution{Conn: pool}).Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
	}, nil)
	require.NoError(t, err)
	rerun, found, err := LoadManifest(ctx, pool, second.GetId())
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, "run", rerun.Source)
	require.True(t, manifest.RecordedAt.Equal(rerun.RecordedAt))
	require.Equal(t, "AAPL", providerSymbol(t, rerun, aapl.instrument, "yahoo"))

	var third string
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO backtest_execution (session, start_date, end_date, provider, status)
		VALUES ($1, '2024-01-02', '2024-06-28', 'yahoo', 'running')
		RETURNING id`, session.GetId()).Scan(&third))
	swapped := map[string]int{aapl.instrument: 1, msft.instrument: 0}
	require.NoError(t, CopyManifest(ctx, pool, third, manifest, swapped))
	rebuilt, found, err := LoadManifest(ctx, pool, third)
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, listingOf(manifest, aapl.instrument), listingOf(rebuilt, aapl.instrument))
	require.Equal(t, listingOf(manifest, msft.instrument), listingOf(rebuilt, msft.instrument))
	require.NotEqual(t, sidOf(manifest, aapl.instrument), sidOf(rebuilt, aapl.instrument))

	again, err := ApplyManifest(rebuilt, day, []PositionRef{
		{SID: sidOf(rebuilt, aapl.instrument), Symbol: "AAPL"},
		{SID: sidOf(rebuilt, msft.instrument), Symbol: "MSFT"},
	})
	require.NoError(t, err)
	require.Equal(t, aapl.instrument, again[0].InstrumentID)
	require.Equal(t, aapl.listing, again[0].ListingID)
	require.Equal(t, msft.instrument, again[1].InstrumentID)
	require.Equal(t, msft.listing, again[1].ListingID)
}

type listed struct {
	instrument string
	listing    int64
}

func seedListed(t *testing.T, ctx context.Context, pool *pgxpool.Pool, isin, symbol, name string) listed {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO instrument (id, isin, name) VALUES ($1, $1, $2)`, isin, name)
	require.NoError(t, err)
	var listingID int64
	require.NoError(t, pool.QueryRow(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ($1, 'US', 'USD', '2010-01-01')
		RETURNING id`, isin).Scan(&listingID))
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ($1, 'ticker', 'US', $2, '2010-01-01', 'migration', '2010-01-02T00:00:00Z')`,
		isin, symbol)
	require.NoError(t, err)
	return listed{instrument: isin, listing: listingID}
}

func instrumentOrder(manifest Manifest) []string {
	out := make([]string, len(manifest.Sids))
	for i, sid := range manifest.Sids {
		out[i] = sid.InstrumentID
	}
	return out
}

func listingOf(manifest Manifest, instrumentID string) int64 {
	for _, sid := range manifest.Sids {
		if sid.InstrumentID == instrumentID {
			return sid.ListingID
		}
	}
	return 0
}

func sidOf(manifest Manifest, instrumentID string) int {
	for _, sid := range manifest.Sids {
		if sid.InstrumentID == instrumentID {
			return sid.SID
		}
	}
	return -1
}

func TestCreateRefusesASymbolWithNoInstrument(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	_, _, err = (&Backtest{Conn: pool}).Create(ctx, &backtest.Backtest{
		Name: "bare", Benchmark: "SPY", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "AAPL", Enabled: true}},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, "bare")
	require.NoError(t, err)

	_, err = (&Execution{Conn: pool}).Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
	}, nil)
	var missing *NoRecordError
	require.ErrorAs(t, err, &missing)
	require.Equal(t, []string{"AAPL", "SPY"}, missing.Symbols)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM backtest_execution`).Scan(&n))
	require.Equal(t, 0, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM execution_manifest`).Scan(&n))
	require.Equal(t, 0, n)
}

func TestBackfillSkipsAndListsAnUnresolvableExecution(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))
	seedListed(t, ctx, pool, "US0378331005", "AAPL", "Apple")

	ids := map[string]string{}
	for _, name := range []string{"known", "unknown"} {
		symbol := "AAPL"
		if name == "unknown" {
			symbol = "GONE"
		}
		_, _, err = (&Backtest{Conn: pool}).Create(ctx, &backtest.Backtest{
			Name: name, Benchmark: symbol, Provider: "yahoo",
			Periods: []*backtest.Backtest_Period{{
				StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
				EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			}},
		})
		require.NoError(t, err)
		session, err := (&Session{Conn: pool}).Create(ctx, name)
		require.NoError(t, err)
		var id string
		require.NoError(t, pool.QueryRow(ctx, `
			INSERT INTO backtest_execution (session, start_date, end_date, provider, status)
			VALUES ($1, '2024-01-02', '2024-06-28', 'yahoo', 'running')
			RETURNING id`, session.GetId()).Scan(&id))
		ids[name] = id
	}
	logs := captureManifestLog(t)
	err = BackfillManifests(ctx, pool)
	require.NoError(t, err)
	var n int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM execution_manifest WHERE execution_id = $1`, ids["known"]).Scan(&n))
	require.Equal(t, 1, n)
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM execution_manifest WHERE execution_id = $1`, ids["unknown"]).Scan(&n))
	require.Equal(t, 0, n)
	require.Contains(t, logs.String(), ids["unknown"])
	require.Contains(t, logs.String(), "GONE")
}

func TestCreateKeepsAYahooRunWhenStooqCannotSpell(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	_, err = pool.Exec(ctx, `INSERT INTO instrument (id, isin, name) VALUES ('GB00BH4HKS39', 'GB00BH4HKS39', 'Vodafone')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ('GB00BH4HKS39', 'US', 'USD', '2010-01-01')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('GB00BH4HKS39', 'ticker', 'US', 'VOD.L', '2010-01-01', 'migration', '2010-01-02')`)
	require.NoError(t, err)
	_, _, err = (&Backtest{Conn: pool}).Create(ctx, &backtest.Backtest{
		Name: "london", Benchmark: "VOD.L", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, "london")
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
	require.Equal(t, "VOD.L", providerSymbol(t, manifest, "GB00BH4HKS39", "yahoo"))
	require.Empty(t, providerSymbolOrEmpty(manifest, "GB00BH4HKS39", "stooq"))
}

func providerSymbolOrEmpty(manifest Manifest, instrumentID, provider string) string {
	for _, sid := range manifest.Sids {
		if sid.InstrumentID != instrumentID {
			continue
		}
		for _, window := range sid.Windows {
			if window.Kind == "provider" && window.Provider == provider {
				return window.Symbol
			}
		}
	}
	return ""
}

func TestManifestSidsFollowSortedSymbolOrder(t *testing.T) {
	body, err := os.ReadFile("../../../../tests/fixtures/manifest_sids.json")
	require.NoError(t, err)
	var fixture struct {
		Assets      []string          `json:"assets"`
		Benchmark   string            `json:"benchmark"`
		Instruments map[string]string `json:"instruments"`
		Sids        map[string]string `json:"sids"`
	}
	require.NoError(t, json.Unmarshal(body, &fixture))
	symbols := append(append([]string{}, fixture.Assets...), fixture.Benchmark)
	require.GreaterOrEqual(t, len(symbols), 4)
	require.NotContains(t, fixture.Assets, fixture.Benchmark)
	order := assignManifestSids(symbols, fixture.Instruments)
	require.Len(t, order, len(fixture.Sids))
	for i, id := range order {
		require.Equal(t, fixture.Sids[strconv.Itoa(i)], id)
	}
}

func TestManifestWindowsAndRerunStampAgreeOnTheStoredName(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	brk := seedListed(t, ctx, pool, "US0846707026", "BRKB", "Berkshire")
	backtests := Backtest{Conn: pool}
	_, _, err = backtests.Create(ctx, &backtest.Backtest{
		Name: "share", Benchmark: "BRKB", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "BRKB", Enabled: true}},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, "share")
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
	day := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	mapped, err := ApplyManifest(manifest, day, []PositionRef{{SID: 0, Symbol: "BRKB"}})
	require.NoError(t, err)
	require.Equal(t, "BRKB", mapped[0].SymbolOnDay)
	require.Equal(t, brk.instrument, mapped[0].InstrumentID)
	require.Equal(t, "BRK-B", providerSymbol(t, manifest, brk.instrument, "yahoo"))

	second, err := (&Execution{Conn: pool}).Create(ctx, &backtest.Execution{
		Session:   session.GetId(),
		StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
		EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
	}, nil)
	require.NoError(t, err)
	rerun, found, err := LoadManifest(ctx, pool, second.GetId())
	require.NoError(t, err)
	require.True(t, found)
	again, err := ApplyManifest(rerun, day, []PositionRef{{SID: 0, Symbol: "BRKB"}})
	require.NoError(t, err)
	require.Equal(t, mapped[0].SymbolOnDay, again[0].SymbolOnDay)
	require.Equal(t, "BRK-B", providerSymbol(t, rerun, brk.instrument, "yahoo"))
}

func TestManifestProviderWindowForAFoldedBRKBIsTheDashForm(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	require.NoError(t, Recreate(ctx, pool))

	brk := seedListed(t, ctx, pool, "US0846707026", "BRKB", "Berkshire")
	backtests := Backtest{Conn: pool}
	_, _, err = backtests.Create(ctx, &backtest.Backtest{
		Name: "folded", Benchmark: "BRKB", Provider: "yahoo",
		Periods: []*backtest.Backtest_Period{{
			StartDate: &pb.Date{Year: 2024, Month: 1, Day: 2},
			EndDate:   &pb.Date{Year: 2024, Month: 6, Day: 28},
			Assets:    []*backtest.Backtest_Period_Asset{{Symbol: "BRKB", Enabled: true}},
		}},
	})
	require.NoError(t, err)
	session, err := (&Session{Conn: pool}).Create(ctx, "folded")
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
	require.Equal(t, "BRK-B", providerSymbol(t, manifest, brk.instrument, "yahoo"))
}

func TestProviderWindowForAFoldedBRKBIsTheDashFormOnYahoo(t *testing.T) {
	from := time.Date(2010, 1, 4, 0, 0, 0, 0, time.UTC)
	windows, err := providerWindows(&builtSid{
		symbol: "BRKB",
		windows: []ManifestWindow{{
			Kind: "ticker", Symbol: "BRKB", From: from,
		}},
	}, "yahoo")
	require.NoError(t, err)
	require.Equal(t, []string{"yahoo:BRK-B"}, providerLabels(windows))

	windows, err = providerWindows(&builtSid{
		symbol: "BFB",
		windows: []ManifestWindow{{
			Kind: "ticker", Symbol: "BFB", From: from,
		}},
	}, "alpaca")
	require.NoError(t, err)
	require.Equal(t, []string{"alpaca:BF.B"}, providerLabels(windows))
}

func TestProviderWindowForAPinnedXLONListingKeepsTheLondonSuffix(t *testing.T) {
	from := time.Date(2010, 1, 4, 0, 0, 0, 0, time.UTC)
	windows, err := providerWindows(&builtSid{
		symbol: "VOD",
		mic:    "XLON",
		windows: []ManifestWindow{{
			Kind: "ticker", Symbol: "VOD", From: from,
		}},
	}, "yahoo")
	require.NoError(t, err)
	require.Equal(t, []string{"yahoo:VOD.L"}, providerLabels(windows))
}

func providerLabels(windows []ManifestWindow) []string {
	var out []string
	for _, window := range windows {
		if window.Kind != "provider" {
			continue
		}
		out = append(out, window.Provider+":"+window.Symbol)
	}
	return out
}

func captureManifestLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = previous })
	return &buf
}

func providerSymbol(t *testing.T, manifest Manifest, instrumentID, provider string) string {
	t.Helper()
	for _, sid := range manifest.Sids {
		if sid.InstrumentID != instrumentID {
			continue
		}
		for _, window := range sid.Windows {
			if window.Kind == "provider" && window.Provider == provider {
				return window.Symbol
			}
		}
	}
	t.Fatalf("no %s window for %s", provider, instrumentID)
	return ""
}
