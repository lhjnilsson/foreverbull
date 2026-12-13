package securitymaster

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
)

func TestMigrateUpDownUpKeepsMembersAndAliases(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)

	require.NoError(t, execScript(ctx, pool, legacySchema))
	require.NoError(t, execScript(ctx, pool, legacyRows))

	before := dumpLegacy(t, ctx, pool)
	mapper := scriptedMapper{
		hits: map[string]ISINHit{
			"US0378331005": {ShareClassFIGI: "BBG001S5N8V8", CompositeFIGI: "BBG000B9XRY4"},
		},
		errs: map[string]error{
			"US0000000001": ErrUnmatched,
			"US0000000002": ErrUnmatched,
			"US0000000003": ErrAmbiguous,
		},
	}

	report, err := migrateAndMap(ctx, pool, mapper)
	require.NoError(t, err)
	const wantReport = "unmatched ISINs: US0000000002\n" +
		"invalid ISINs: US0000000001, US0000000003\n" +
		"period symbols with no covering alias: demo NOPE 2021-01-04/2021-06-30\n" +
		"ISINs with no alias date: US0000000001, US0000000002, US0000000003"
	require.Contains(t, report.Text(), "elapsed: ")
	require.Equal(t, wantReport, withoutElapsed(report.Text()))
	t.Logf("migration report:\n%s", report.Text())

	require.Equal(t, before, dumpLegacy(t, ctx, pool))
	require.Equal(t, "US0378331005", instrumentID(t, ctx, pool, "US0378331005"))
	require.Equal(t, "US0378331005", periodInstrument(t, ctx, pool, "AAPL"))
	require.Empty(t, periodInstrument(t, ctx, pool, "NOPE"))

	var figi int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM instrument_identifier
		 WHERE scheme IN ('figi_share_class', 'figi_composite') AND superseded_at IS NULL`).Scan(&figi))
	require.Equal(t, 2, figi)

	idents := dumpIdentifiers(t, ctx, pool)
	again, err := migrateAndMap(ctx, pool, mapper)
	require.NoError(t, err)
	require.Contains(t, again.Text(), "elapsed: ")
	require.Equal(t, wantReport, withoutElapsed(again.Text()))
	require.Equal(t, idents, dumpIdentifiers(t, ctx, pool))
	require.Equal(t, before, dumpLegacy(t, ctx, pool))

	require.NoError(t, Down(ctx, pool))
	require.Equal(t, before, dumpLegacy(t, ctx, pool))
	require.False(t, columnExists(t, ctx, pool, "asset_symbol", "instrument_id"))
	require.False(t, columnExists(t, ctx, pool, "universe_member", "instrument_id"))
	require.False(t, columnExists(t, ctx, pool, "backtest_period_asset", "instrument_id"))
	require.False(t, columnExists(t, ctx, pool, "instrument", "kind"))
	require.False(t, tableExistsTest(t, ctx, pool, "market"))
	require.False(t, tableExistsTest(t, ctx, pool, "listing"))
	require.False(t, tableExistsTest(t, ctx, pool, "instrument_identifier"))
	require.False(t, tableExistsTest(t, ctx, pool, "exch_code_mic"))

	restored, err := migrateAndMap(ctx, pool, mapper)
	require.NoError(t, err)
	require.Contains(t, restored.Text(), "elapsed: ")
	require.Equal(t, wantReport, withoutElapsed(restored.Text()))
	require.Equal(t, before, dumpLegacy(t, ctx, pool))
	require.Equal(t, "US0378331005", periodInstrument(t, ctx, pool, "AAPL"))
	require.Empty(t, periodInstrument(t, ctx, pool, "NOPE"))

	mics, err := textList(ctx, pool, `SELECT mic FROM exch_code_mic WHERE mic IS NOT NULL ORDER BY mic`)
	require.NoError(t, err)
	require.NotEmpty(t, mics)
	for _, mic := range mics {
		_, ok := ISO10383MIC()[mic]
		require.True(t, ok, mic)
	}

	require.NoError(t, execScript(ctx, pool, `
		INSERT INTO instrument (id, isin, name) VALUES
			('ins_sapde', 'DE0007164600', 'SAP'),
			('ins_sapus', 'US8030542042', 'SAP ADR');
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES
			('ins_sapde', 'ticker', 'XETR', 'SAP', '2020-01-02', 'migration', now()),
			('ins_sapus', 'ticker', 'US', 'SAP', '2020-01-02', 'migration', now());
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_sapde', 'isin', '', 'DE0007164600', '2020-01-02', 'migration', now())`))
	_, err = pool.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ('ins_sapus', 'isin', '', 'DE0007164600', '2020-06-01', 'migration', now())`)
	require.ErrorContains(t, err, "instrument_identifier_value_excl")
}

type scriptedMapper struct {
	hits map[string]ISINHit
	errs map[string]error
}

func migrateAndMap(ctx context.Context, pool *pgxpool.Pool, mapper ISINMapper) (Report, error) {
	report, err := Migrate(ctx, pool)
	if err != nil {
		return report, err
	}
	mapped, err := MapISINs(ctx, pool, mapper)
	report.UnmatchedISINs = append(report.UnmatchedISINs, mapped.UnmatchedISINs...)
	report.AmbiguousISINs = append(report.AmbiguousISINs, mapped.AmbiguousISINs...)
	report.InvalidISINs = append(report.InvalidISINs, mapped.InvalidISINs...)
	report.DuplicateFIGIs = append(report.DuplicateFIGIs, mapped.DuplicateFIGIs...)
	report.FailedISINs = append(report.FailedISINs, mapped.FailedISINs...)
	return report, err
}

func TestMapISINsRequiresAMapper(t *testing.T) {
	_, err := MapISINs(context.Background(), nil, nil)
	require.EqualError(t, err, "isin mapper is missing")
}

func TestMapISINsNamesEveryCauseAndDoesNotGuess(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	resetSecurityDB(t, ctx, pool)

	require.NoError(t, execScript(ctx, pool, `
		CREATE TABLE instrument (
			id text PRIMARY KEY,
			isin text UNIQUE,
			name text
		);
		CREATE TABLE asset_symbol (
			isin text NOT NULL REFERENCES instrument (isin),
			symbol text NOT NULL,
			from_date date NOT NULL,
			to_date date,
			PRIMARY KEY (isin, from_date)
		)`))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, execScript(ctx, pool, `
		INSERT INTO instrument (id, isin, name) VALUES
			('US0378331005', 'US0378331005', 'Unmatched'),
			('US30303M1027', 'US30303M1027', 'Ambiguous'),
			('US5949181045', 'US5949181045', 'Unreachable'),
			('US88160R1014', 'US88160R1014', 'Not asked')`))

	mapper := scriptedMapper{
		errs: map[string]error{
			"US0378331005": ErrUnmatched,
			"US30303M1027": ErrAmbiguous,
			"US5949181045": errors.New("dial tcp: connection refused"),
		},
	}
	report, err := MapISINs(ctx, pool, mapper)
	require.NoError(t, err)
	require.Equal(t, []string{"US0378331005"}, report.UnmatchedISINs)
	require.Equal(t, []string{"US30303M1027"}, report.AmbiguousISINs)
	require.Equal(t, []string{"US5949181045", "US88160R1014"}, report.FailedISINs)
	require.Contains(t, withoutElapsed(report.Text()), "US5949181045 (dial tcp: connection refused)")
	var figi int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM instrument_identifier WHERE scheme IN ('figi_share_class', 'figi_composite')`).Scan(&figi))
	require.Zero(t, figi)

	again, err := MapISINs(ctx, pool, NoFIGI{})
	require.NoError(t, err)
	require.NotEmpty(t, again.FailedISINs)
}

func (s scriptedMapper) MapISIN(_ context.Context, isin string) (ISINHit, error) {
	if err, ok := s.errs[isin]; ok {
		return ISINHit{}, err
	}
	hit, ok := s.hits[isin]
	if !ok {
		return ISINHit{}, ErrUnmatched
	}
	return hit, nil
}

func withoutElapsed(text string) string {
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		if strings.HasPrefix(line, "elapsed: ") {
			continue
		}
		kept = append(kept, line)
	}
	return strings.Join(kept, "\n")
}

func execScript(ctx context.Context, pool *pgxpool.Pool, sql string) error {
	_, err := pool.Exec(ctx, sql)
	return err
}

func dumpLegacy(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	parts := []string{
		mustText(t, ctx, pool, `SELECT id || '|' || COALESCE(isin,'') || '|' || COALESCE(name,'') FROM instrument ORDER BY isin, id`),
		mustText(t, ctx, pool, `SELECT isin || '|' || symbol || '|' || from_date::text || '|' || COALESCE(to_date::text,'') FROM asset_symbol ORDER BY isin, from_date`),
		mustText(t, ctx, pool, `SELECT backtest_name || '|' || isin || '|' || from_date::text || '|' || COALESCE(to_date::text,'') FROM universe_member ORDER BY isin, from_date`),
		mustText(t, ctx, pool, `SELECT symbol || '|' || start_date::text || '|' || end_date::text FROM backtest_period_asset ORDER BY symbol`),
	}
	out := ""
	for _, part := range parts {
		out += part + "\n"
	}
	return out
}

func dumpIdentifiers(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	return mustText(t, ctx, pool, `
		SELECT scheme || '|' || namespace || '|' || value || '|' || instrument_id || '|' || valid_from::text || '|' || COALESCE(valid_to::text,'')
		  FROM instrument_identifier
		 WHERE superseded_at IS NULL
		 ORDER BY scheme, namespace, value, instrument_id, valid_from`)
}

func mustText(t *testing.T, ctx context.Context, pool *pgxpool.Pool, query string) string {
	t.Helper()
	rows, err := textList(ctx, pool, query)
	require.NoError(t, err)
	out := ""
	for _, row := range rows {
		out += row + "\n"
	}
	return out
}

func instrumentID(t *testing.T, ctx context.Context, pool *pgxpool.Pool, isin string) string {
	t.Helper()
	var id string
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM instrument WHERE isin = $1`, isin).Scan(&id))
	return id
}

func periodInstrument(t *testing.T, ctx context.Context, pool *pgxpool.Pool, symbol string) string {
	t.Helper()
	var id *string
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT instrument_id FROM backtest_period_asset WHERE symbol = $1`, symbol).Scan(&id))
	if id == nil {
		return ""
	}
	return *id
}

func columnExists(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table, column string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.columns
			 WHERE table_schema = current_schema() AND table_name = $1 AND column_name = $2
		)`, table, column).Scan(&exists))
	return exists
}

func tableExistsTest(t *testing.T, ctx context.Context, pool *pgxpool.Pool, table string) bool {
	t.Helper()
	var exists bool
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM information_schema.tables
			 WHERE table_schema = current_schema() AND table_name = $1
		)`, table).Scan(&exists))
	return exists
}

const legacyTables = `
CREATE EXTENSION IF NOT EXISTS btree_gist;
CREATE TABLE instrument (
	id text PRIMARY KEY,
	isin text UNIQUE,
	name text
);
CREATE TABLE asset_symbol (
	isin text NOT NULL REFERENCES instrument (isin),
	symbol text NOT NULL,
	from_date date NOT NULL,
	to_date date,
	evidence text NOT NULL DEFAULT 'snapshot',
	PRIMARY KEY (isin, from_date),
	CONSTRAINT asset_symbol_no_overlap EXCLUDE USING gist (
		isin WITH =,
		daterange(from_date, to_date, '[)') WITH &&
	)
);
CREATE TABLE backtest (
	name text PRIMARY KEY,
	benchmark text NOT NULL
);
CREATE TABLE backtest_period (
	backtest_name text REFERENCES backtest (name),
	start_date date NOT NULL,
	end_date date NOT NULL,
	PRIMARY KEY (backtest_name, start_date, end_date)
);
CREATE TABLE backtest_period_asset (
	backtest_name text,
	start_date date NOT NULL,
	end_date date NOT NULL,
	symbol text NOT NULL,
	enabled boolean NOT NULL DEFAULT true,
	PRIMARY KEY (backtest_name, start_date, end_date, symbol),
	FOREIGN KEY (backtest_name, start_date, end_date)
		REFERENCES backtest_period (backtest_name, start_date, end_date)
);
CREATE TABLE universe_member (
	backtest_name text REFERENCES backtest (name),
	isin text NOT NULL REFERENCES instrument (isin),
	from_date date NOT NULL,
	to_date date,
	PRIMARY KEY (backtest_name, isin, from_date),
	CONSTRAINT universe_member_no_overlap EXCLUDE USING gist (
		backtest_name WITH =,
		isin WITH =,
		daterange(from_date, to_date, '[)') WITH &&
	)
);
`

var legacySchema = legacyTables + resolverobservation.Table + resolverobservation.Index

const legacyRows = `
INSERT INTO instrument (id, isin, name) VALUES
	('US0378331005', 'US0378331005', 'Apple'),
	('US0000000001', 'US0000000001', 'Undated'),
	('US0000000002', 'US0000000002', 'Unmatched'),
	('US0000000003', 'US0000000003', 'Ambiguous');
INSERT INTO asset_symbol (isin, symbol, from_date) VALUES
	('US0378331005', 'AAPL', '2020-01-02');
INSERT INTO backtest (name, benchmark) VALUES ('demo', 'SPY');
INSERT INTO backtest_period (backtest_name, start_date, end_date) VALUES
	('demo', '2021-01-04', '2021-06-30');
INSERT INTO backtest_period_asset (backtest_name, start_date, end_date, symbol) VALUES
	('demo', '2021-01-04', '2021-06-30', 'AAPL'),
	('demo', '2021-01-04', '2021-06-30', 'NOPE');
INSERT INTO universe_member (backtest_name, isin, from_date) VALUES
	('demo', 'US0378331005', '2020-01-02');
INSERT INTO resolver_observation (resolver, request_key, request, status, response, fetched_at) VALUES
	('openfigi:v3/mapping', 'TICKER|AAPL|US', '{"idType":"TICKER","idValue":"AAPL","exchCode":"US"}', 'ok', '{"data":[{"ticker":"AAPL"}]}', '2020-01-02 00:00:00+00'),
	('yahoo:chart', 'AAPL', '{"symbol":"AAPL"}', 'ok', '{"name":"Apple"}', '2020-06-01 00:00:00+00');
`
