package securitymaster

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/test_helper"
)

func TestDownRefusesProtectedRowsUnlessOptedIn(t *testing.T) {
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	notices := &noticeLog{}
	cfg, err := pgxpool.ParseConfig(environment.GetPostgresURL())
	require.NoError(t, err)
	cfg.ConnConfig.OnNotice = notices.add
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	resetSecurityDB(t, ctx, pool)
	require.NoError(t, Down(ctx, pool))
	requireNoP2Archive(t, ctx, pool)

	require.NoError(t, execScript(ctx, pool, legacySchema))
	require.NoError(t, execScript(ctx, pool, `
		CREATE TABLE provider_symbol (
			instrument_id text NOT NULL REFERENCES instrument (id),
			provider text NOT NULL,
			symbol text NOT NULL,
			from_date date NOT NULL,
			to_date date,
			evidence text NOT NULL,
			PRIMARY KEY (instrument_id, provider, from_date),
			CONSTRAINT provider_symbol_provider_check CHECK (provider IN ('yahoo', 'stooq', 'alpaca')),
			CONSTRAINT provider_symbol_evidence_check CHECK (evidence IN ('download', 'snapshot', 'migration'))
		);
		CREATE TABLE backtest_execution (
			id text PRIMARY KEY,
			provider text NOT NULL,
			start_date date NOT NULL
		);
		INSERT INTO instrument (id, isin, name) VALUES ('US0378331005', 'US0378331005', 'Apple');
		INSERT INTO provider_symbol (instrument_id, provider, symbol, from_date, evidence)
		VALUES ('US0378331005', 'yahoo', 'AAPL', '2020-01-02', 'download');
		INSERT INTO backtest_execution (id, provider, start_date) VALUES
			('exec-run', 'yahoo', '2024-01-02'),
			('exec-backfill', 'yahoo', '2024-06-01');
	`))
	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, EnsureManifestSchema(ctx, pool))

	var listing int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT id FROM listing WHERE instrument_id = 'US0378331005' ORDER BY id LIMIT 1`).Scan(&listing))
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest (execution_id, recorded_at, manifest_source) VALUES
			('exec-run', '2024-01-02', 'run'),
			('exec-backfill', '2024-06-01', 'backfill')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest_sid (execution_id, sid, instrument_id, listing_id) VALUES
			('exec-run', 0, 'US0378331005', $1),
			('exec-backfill', 1, 'US0378331005', $1)`, listing)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest_window (
			execution_id, sid, kind, provider, symbol, valid_from) VALUES
			('exec-run', 0, 'ticker', '', 'AAPL', '2020-01-02'),
			('exec-run', 0, 'provider', 'yahoo', 'AAPL', '2020-01-02')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO provider_symbol (
			instrument_id, listing_id, provider, symbol, from_date, to_date, evidence) VALUES
			('US0378331005', $1, 'openfigi', 'BBG001S5N8V8', '2020-01-02', NULL, 'manual'),
			('US0378331005', $1, 'saxo', '123456', '2010-01-01', NULL, 'broker'),
			('US0378331005', $1, 'ibkr', '265598', '2010-01-01', '2024-01-01', 'broker')`, listing)
	require.NoError(t, err)

	before := dumpProtected(t, ctx, pool)
	const refused = "down refused: 2 execution manifests (manifest_source run or backfill) and 3 provider_symbol rows (evidence manual or broker) would be deleted"

	err = Down(ctx, pool)
	require.ErrorContains(t, err, refused)
	require.Equal(t, before, dumpProtected(t, ctx, pool))
	requireNoP2Archive(t, ctx, pool)

	t.Setenv(AllowP2DownEnv, "yes")
	err = Down(ctx, pool)
	require.ErrorContains(t, err, refused)
	require.Equal(t, before, dumpProtected(t, ctx, pool))
	requireNoP2Archive(t, ctx, pool)

	t.Setenv(AllowP2DownEnv, "true")
	conn, err := pool.Acquire(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Release() })
	require.NoError(t, Down(ctx, conn))
	var setting string
	require.NoError(t, conn.QueryRow(ctx, `SELECT COALESCE(current_setting('foreverbull.allow_p2_down', true), '')`).Scan(&setting))
	require.Empty(t, setting)

	require.Contains(t, notices.text(),
		"p2 down archived 2 execution manifests and 3 provider_symbol rows; removed 2 execution manifests and 3 provider_symbol rows")
	var manifestsArchived, manifestsRemoved, symbolsArchived, symbolsRemoved int
	var sidsArchived, sidsRemoved, windowsArchived, windowsRemoved int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT manifests_archived, manifests_removed,
		       provider_symbols_archived, provider_symbols_removed,
		       manifest_sids_archived, manifest_sids_removed,
		       manifest_windows_archived, manifest_windows_removed
		  FROM p2_down_audit`).Scan(
		&manifestsArchived, &manifestsRemoved, &symbolsArchived, &symbolsRemoved,
		&sidsArchived, &sidsRemoved, &windowsArchived, &windowsRemoved))
	require.Equal(t, 2, manifestsArchived)
	require.Equal(t, 2, manifestsRemoved)
	require.Equal(t, 3, symbolsArchived)
	require.Equal(t, 3, symbolsRemoved)
	require.Equal(t, 2, sidsArchived)
	require.Equal(t, 2, sidsRemoved)
	require.Equal(t, 2, windowsArchived)
	require.Equal(t, 2, windowsRemoved)
	require.Equal(t, sidsArchived, sidsRemoved)
	require.Equal(t, windowsArchived, windowsRemoved)

	id := fmt.Sprintf("%d", listing)
	require.Equal(t, "exec-backfill|backfill\nexec-run|run\n", mustText(t, ctx, pool, `
		SELECT execution_id || '|' || manifest_source
		  FROM p2_down_execution_manifest
		 ORDER BY execution_id`))
	require.Equal(t, "exec-backfill|1|US0378331005|"+id+"\nexec-run|0|US0378331005|"+id+"\n", mustText(t, ctx, pool, `
		SELECT execution_id || '|' || sid::text || '|' || instrument_id || '|' || listing_id::text
		  FROM p2_down_execution_manifest_sid
		 ORDER BY execution_id`))
	require.Equal(t, "exec-run|provider|yahoo|AAPL\nexec-run|ticker||AAPL\n", mustText(t, ctx, pool, `
		SELECT execution_id || '|' || kind || '|' || provider || '|' || symbol
		  FROM p2_down_execution_manifest_window
		 ORDER BY execution_id, kind`))
	require.Equal(t,
		"ibkr|265598|broker|US0378331005|"+id+"|2010-01-01|2024-01-01\n"+
			"openfigi|BBG001S5N8V8|manual|US0378331005|"+id+"|2020-01-02|\n"+
			"saxo|123456|broker|US0378331005|"+id+"|2010-01-01|\n",
		mustText(t, ctx, pool, `
		SELECT provider || '|' || symbol || '|' || evidence || '|' || instrument_id
		       || '|' || listing_id::text || '|' || from_date::text || '|' || COALESCE(to_date::text, '')
		  FROM p2_down_provider_symbol
		 ORDER BY provider`))
	var stamped int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM p2_down_provider_symbol WHERE archived_at IS NOT NULL`).Scan(&stamped))
	require.Equal(t, 3, stamped)
	require.Equal(t, "1\n1\n", mustText(t, ctx, pool, `
		SELECT audit_id::text FROM p2_down_execution_manifest ORDER BY execution_id`))
	require.Equal(t, "1\n1\n", mustText(t, ctx, pool, `
		SELECT audit_id::text FROM p2_down_execution_manifest_sid ORDER BY execution_id`))
	require.Equal(t, "1\n1\n", mustText(t, ctx, pool, `
		SELECT audit_id::text FROM p2_down_execution_manifest_window ORDER BY kind`))
	require.Equal(t, "1\n1\n1\n", mustText(t, ctx, pool, `
		SELECT audit_id::text FROM p2_down_provider_symbol ORDER BY provider`))
	require.Equal(t, "yahoo|AAPL|download\n", mustText(t, ctx, pool, `
		SELECT provider || '|' || symbol || '|' || evidence FROM provider_symbol ORDER BY provider`))
	require.False(t, tableExistsTest(t, ctx, pool, "execution_manifest"))
	require.False(t, tableExistsTest(t, ctx, pool, "execution_manifest_sid"))
	require.False(t, tableExistsTest(t, ctx, pool, "execution_manifest_window"))
	require.True(t, tableExistsTest(t, ctx, pool, "p2_down_execution_manifest"))
	require.True(t, tableExistsTest(t, ctx, pool, "p2_down_execution_manifest_sid"))
	require.True(t, tableExistsTest(t, ctx, pool, "p2_down_execution_manifest_window"))
	require.True(t, tableExistsTest(t, ctx, pool, "p2_down_provider_symbol"))
	require.True(t, tableExistsTest(t, ctx, pool, "p2_down_audit"))
}

func TestDownAllowsASessionSetting(t *testing.T) {
	ctx, pool := securityPool(t)
	t.Setenv(AllowP2DownEnv, "")
	listing := prepareListedApple(t, ctx, pool)
	insertProtectedBatch(t, ctx, pool, listing, protectedBatch{
		executionID: "exec-run",
		source:      "run",
		sid:         0,
		kind:        "ticker",
		provider:    "",
		symbol:      "AAPL",
		broker:      "openfigi",
		brokerSym:   "BBG-ONE",
		evidence:    "manual",
	})
	conn, err := pool.Acquire(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Release() })
	_, err = conn.Exec(ctx, `SET foreverbull.allow_p2_down = 'true'`)
	require.NoError(t, err)
	require.NoError(t, Down(ctx, conn))
	var setting string
	require.NoError(t, conn.QueryRow(ctx, `SELECT current_setting('foreverbull.allow_p2_down', true)`).Scan(&setting))
	require.Equal(t, "true", setting)
	require.Equal(t, "exec-run|run\n", mustText(t, ctx, pool, `
		SELECT execution_id || '|' || manifest_source FROM p2_down_execution_manifest`))
	require.Equal(t, "openfigi|BBG-ONE|manual\n", mustText(t, ctx, pool, `
		SELECT provider || '|' || symbol || '|' || evidence FROM p2_down_provider_symbol`))
}

func TestDownTwiceAppendsASecondArchiveBatch(t *testing.T) {
	ctx, pool := securityPool(t)
	t.Setenv(AllowP2DownEnv, "true")
	listing := prepareListedApple(t, ctx, pool)
	insertProtectedBatch(t, ctx, pool, listing, protectedBatch{
		executionID: "exec-run",
		source:      "run",
		sid:         0,
		kind:        "ticker",
		provider:    "",
		symbol:      "AAPL",
		broker:      "openfigi",
		brokerSym:   "BBG-ONE",
		evidence:    "manual",
	})
	require.NoError(t, Down(ctx, pool))

	_, err := Migrate(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, EnsureManifestSchema(ctx, pool))
	var listing2 int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT id FROM listing WHERE instrument_id = 'US0378331005' ORDER BY id LIMIT 1`).Scan(&listing2))
	insertProtectedBatch(t, ctx, pool, listing2, protectedBatch{
		executionID: "exec-backfill",
		source:      "backfill",
		sid:         4,
		kind:        "provider",
		provider:    "stooq",
		symbol:      "MSFT",
		broker:      "saxo",
		brokerSym:   "999001",
		evidence:    "broker",
	})
	require.NoError(t, Down(ctx, pool))

	require.Equal(t, "1\n2\n", mustText(t, ctx, pool, `SELECT id::text FROM p2_down_audit ORDER BY id`))
	require.Equal(t, "1|exec-run|run\n2|exec-backfill|backfill\n", mustText(t, ctx, pool, `
		SELECT audit_id::text || '|' || execution_id || '|' || manifest_source
		  FROM p2_down_execution_manifest
		 ORDER BY audit_id, execution_id`))
	require.Equal(t, "1|exec-run|0\n2|exec-backfill|4\n", mustText(t, ctx, pool, `
		SELECT audit_id::text || '|' || execution_id || '|' || sid::text
		  FROM p2_down_execution_manifest_sid
		 ORDER BY audit_id, execution_id`))
	require.Equal(t, "1|exec-run|ticker|AAPL\n2|exec-backfill|provider|MSFT\n", mustText(t, ctx, pool, `
		SELECT audit_id::text || '|' || execution_id || '|' || kind || '|' || symbol
		  FROM p2_down_execution_manifest_window
		 ORDER BY audit_id, execution_id`))
	require.Equal(t, "1|openfigi|BBG-ONE|manual\n2|saxo|999001|broker\n", mustText(t, ctx, pool, `
		SELECT audit_id::text || '|' || provider || '|' || symbol || '|' || evidence
		  FROM p2_down_provider_symbol
		 ORDER BY audit_id, provider`))
	require.Equal(t, "1|1|1|1|1|1|1|1|1\n2|1|1|1|1|1|1|1|1\n", mustText(t, ctx, pool, `
		SELECT id::text
		       || '|' || manifests_archived::text || '|' || manifests_removed::text
		       || '|' || manifest_sids_archived::text || '|' || manifest_sids_removed::text
		       || '|' || manifest_windows_archived::text || '|' || manifest_windows_removed::text
		       || '|' || provider_symbols_archived::text || '|' || provider_symbols_removed::text
		  FROM p2_down_audit
		 ORDER BY id`))
	var mixed int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM p2_down_execution_manifest_sid s
		 WHERE NOT EXISTS (
			SELECT 1 FROM p2_down_execution_manifest m
			 WHERE m.execution_id = s.execution_id AND m.audit_id = s.audit_id)`).Scan(&mixed))
	require.Zero(t, mixed)
	require.Equal(t, fmt.Sprintf("%d\n", listing), mustText(t, ctx, pool, `
		SELECT listing_id::text FROM p2_down_execution_manifest_sid WHERE audit_id = 1`))
	require.Equal(t, fmt.Sprintf("%d\n", listing2), mustText(t, ctx, pool, `
		SELECT listing_id::text FROM p2_down_execution_manifest_sid WHERE audit_id = 2`))
}

func TestP2DownArchiveRestoresWithReadmeSQL(t *testing.T) {
	ctx, pool := securityPool(t)
	t.Setenv(AllowP2DownEnv, "true")
	listing := prepareListedApple(t, ctx, pool)
	_, err := pool.Exec(ctx, `
		INSERT INTO execution_manifest (execution_id, recorded_at, manifest_source) VALUES
			('exec-run', '2024-01-02 00:00:00+00', 'run'),
			('exec-backfill', '2024-06-01 00:00:00+00', 'backfill')`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest_sid (execution_id, sid, instrument_id, listing_id) VALUES
			('exec-run', 0, 'US0378331005', $1),
			('exec-backfill', 1, 'US0378331005', $1)`, listing)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest_window (
			execution_id, sid, kind, provider, symbol, valid_from, valid_to) VALUES
			('exec-run', 0, 'ticker', '', 'AAPL', '2020-01-02', '2021-06-01'),
			('exec-run', 0, 'provider', 'yahoo', 'AAPL', '2020-01-02', NULL)`)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO provider_symbol (
			instrument_id, listing_id, provider, symbol, from_date, to_date, evidence) VALUES
			('US0378331005', $1, 'openfigi', 'BBG001S5N8V8', '2020-01-02', NULL, 'manual'),
			('US0378331005', $1, 'saxo', '123456', '2010-01-01', NULL, 'broker'),
			('US0378331005', $1, 'ibkr', '265598', '2010-01-01', '2024-01-01', 'broker')`, listing)
	require.NoError(t, err)

	beforeManifests := mustText(t, ctx, pool, `
		SELECT execution_id || '|' || manifest_source || '|' || (recorded_at AT TIME ZONE 'UTC')::text
		  FROM execution_manifest ORDER BY execution_id`)
	beforeSids := mustText(t, ctx, pool, `
		SELECT execution_id || '|' || sid::text || '|' || instrument_id
		  FROM execution_manifest_sid ORDER BY execution_id, sid`)
	beforeWindows := mustText(t, ctx, pool, `
		SELECT execution_id || '|' || kind || '|' || provider || '|' || symbol
		       || '|' || valid_from::text || '|' || COALESCE(valid_to::text, '')
		  FROM execution_manifest_window ORDER BY execution_id, kind`)
	beforeSymbols := mustText(t, ctx, pool, `
		SELECT provider || '|' || symbol || '|' || evidence || '|' || instrument_id
		       || '|' || from_date::text || '|' || COALESCE(to_date::text, '')
		  FROM provider_symbol ORDER BY provider, symbol`)

	require.NoError(t, Down(ctx, pool))
	var auditID int64
	require.NoError(t, pool.QueryRow(ctx, `SELECT id FROM p2_down_audit`).Scan(&auditID))
	require.Equal(t, int64(1), auditID)

	_, err = Migrate(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, EnsureManifestSchema(ctx, pool))
	var restoredListing int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT id FROM listing WHERE instrument_id = 'US0378331005' AND market = 'US' AND currency = 'USD'`).Scan(&restoredListing))
	require.NoError(t, execScript(ctx, pool, `
		UPDATE p2_down_execution_manifest_sid SET listing_id = -1 WHERE audit_id = 1;
		UPDATE p2_down_provider_symbol SET listing_id = -1 WHERE audit_id = 1`))

	for _, statement := range readmeRestoreSQL(t, auditID) {
		sql := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(statement), ";"))
		if strings.HasPrefix(strings.ToUpper(sql), "SELECT") {
			rows, err := pool.Query(ctx, sql)
			require.NoError(t, err)
			require.False(t, rows.Next())
			require.NoError(t, rows.Err())
			rows.Close()
			continue
		}
		require.NoError(t, execScript(ctx, pool, sql))
	}

	require.Equal(t, beforeManifests, mustText(t, ctx, pool, `
		SELECT execution_id || '|' || manifest_source || '|' || (recorded_at AT TIME ZONE 'UTC')::text
		  FROM execution_manifest ORDER BY execution_id`))
	require.Equal(t, beforeSids, mustText(t, ctx, pool, `
		SELECT execution_id || '|' || sid::text || '|' || instrument_id
		  FROM execution_manifest_sid ORDER BY execution_id, sid`))
	require.Equal(t, beforeWindows, mustText(t, ctx, pool, `
		SELECT execution_id || '|' || kind || '|' || provider || '|' || symbol
		       || '|' || valid_from::text || '|' || COALESCE(valid_to::text, '')
		  FROM execution_manifest_window ORDER BY execution_id, kind`))
	require.Equal(t, beforeSymbols, mustText(t, ctx, pool, `
		SELECT provider || '|' || symbol || '|' || evidence || '|' || instrument_id
		       || '|' || from_date::text || '|' || COALESCE(to_date::text, '')
		  FROM provider_symbol ORDER BY provider, symbol`))
	require.Equal(t, fmt.Sprintf("%d\n%d\n", restoredListing, restoredListing), mustText(t, ctx, pool, `
		SELECT listing_id::text FROM execution_manifest_sid ORDER BY execution_id`))
	require.Equal(t, fmt.Sprintf("%d\n", restoredListing), mustText(t, ctx, pool, `
		SELECT DISTINCT listing_id::text FROM provider_symbol`))
	var stale int
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM execution_manifest_sid WHERE listing_id = -1`).Scan(&stale))
	require.Zero(t, stale)
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT count(*) FROM provider_symbol WHERE listing_id = -1`).Scan(&stale))
	require.Zero(t, stale)
}

type protectedBatch struct {
	executionID string
	source      string
	sid         int
	kind        string
	provider    string
	symbol      string
	broker      string
	brokerSym   string
	evidence    string
}

func insertProtectedBatch(t *testing.T, ctx context.Context, pool *pgxpool.Pool, listing int64, batch protectedBatch) {
	t.Helper()
	_, err := pool.Exec(ctx, `
		INSERT INTO execution_manifest (execution_id, recorded_at, manifest_source)
		VALUES ($1, '2024-01-02 00:00:00+00', $2)`, batch.executionID, batch.source)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest_sid (execution_id, sid, instrument_id, listing_id)
		VALUES ($1, $2, 'US0378331005', $3)`, batch.executionID, batch.sid, listing)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO execution_manifest_window (
			execution_id, sid, kind, provider, symbol, valid_from)
		VALUES ($1, $2, $3, $4, $5, '2020-01-02')`,
		batch.executionID, batch.sid, batch.kind, batch.provider, batch.symbol)
	require.NoError(t, err)
	_, err = pool.Exec(ctx, `
		INSERT INTO provider_symbol (
			instrument_id, listing_id, provider, symbol, from_date, evidence)
		VALUES ('US0378331005', $1, $2, $3, '2010-01-01', $4)`,
		listing, batch.broker, batch.brokerSym, batch.evidence)
	require.NoError(t, err)
}

func securityPool(t *testing.T) (context.Context, *pgxpool.Pool) {
	t.Helper()
	ctx := context.Background()
	test_helper.SetupEnvironment(t, &test_helper.Containers{Postgres: true})
	pool, err := pgxpool.New(ctx, environment.GetPostgresURL())
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return ctx, pool
}

func prepareListedApple(t *testing.T, ctx context.Context, pool *pgxpool.Pool) int64 {
	t.Helper()
	resetSecurityDB(t, ctx, pool)
	require.NoError(t, execScript(ctx, pool, legacySchema))
	require.NoError(t, execScript(ctx, pool, `
		CREATE TABLE provider_symbol (
			instrument_id text NOT NULL REFERENCES instrument (id),
			provider text NOT NULL,
			symbol text NOT NULL,
			from_date date NOT NULL,
			to_date date,
			evidence text NOT NULL,
			PRIMARY KEY (instrument_id, provider, from_date),
			CONSTRAINT provider_symbol_provider_check CHECK (provider IN ('yahoo', 'stooq', 'alpaca')),
			CONSTRAINT provider_symbol_evidence_check CHECK (evidence IN ('download', 'snapshot', 'migration'))
		);
		CREATE TABLE backtest_execution (
			id text PRIMARY KEY,
			provider text NOT NULL,
			start_date date NOT NULL
		);
		INSERT INTO instrument (id, isin, name) VALUES ('US0378331005', 'US0378331005', 'Apple');
		INSERT INTO provider_symbol (instrument_id, provider, symbol, from_date, evidence)
		VALUES ('US0378331005', 'yahoo', 'AAPL', '2020-01-02', 'download');
		INSERT INTO backtest_execution (id, provider, start_date) VALUES
			('exec-run', 'yahoo', '2024-01-02'),
			('exec-backfill', 'yahoo', '2024-06-01');
	`))
	_, err := Migrate(ctx, pool)
	require.NoError(t, err)
	require.NoError(t, EnsureManifestSchema(ctx, pool))
	var listing int64
	require.NoError(t, pool.QueryRow(ctx, `
		SELECT id FROM listing WHERE instrument_id = 'US0378331005' ORDER BY id LIMIT 1`).Scan(&listing))
	return listing
}

// readmeRestoreSQL returns the SQL blocks under "To copy one batch back"
// in README.md, with <audit_id> replaced by the batch being restored.
func readmeRestoreSQL(t *testing.T, auditID int64) []string {
	t.Helper()
	dir, err := os.Getwd()
	require.NoError(t, err)
	var readme string
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			readme = filepath.Join(dir, "README.md")
			break
		}
		parent := filepath.Dir(dir)
		require.NotEqual(t, dir, parent)
		dir = parent
	}
	body, err := os.ReadFile(readme)
	require.NoError(t, err)
	text := string(body)
	marker := "To copy one batch back"
	start := strings.Index(text, marker)
	require.NotEqual(t, -1, start)
	section := text[start:]
	if end := strings.Index(section, "\n## "); end >= 0 {
		section = section[:end]
	}
	id := strconv.FormatInt(auditID, 10)
	var blocks []string
	for {
		open := strings.Index(section, "```sql\n")
		if open < 0 {
			break
		}
		section = section[open+len("```sql\n"):]
		close := strings.Index(section, "```")
		require.NotEqual(t, -1, close)
		block := strings.TrimSpace(section[:close])
		require.Contains(t, block, "<audit_id>")
		blocks = append(blocks, strings.ReplaceAll(block, "<audit_id>", id))
		section = section[close+3:]
	}
	require.Len(t, blocks, 5)
	return blocks
}

func dumpProtected(t *testing.T, ctx context.Context, pool *pgxpool.Pool) string {
	t.Helper()
	return strings.Join([]string{
		mustText(t, ctx, pool, `
			SELECT execution_id || '|' || manifest_source || '|' || (recorded_at AT TIME ZONE 'UTC')::text
			  FROM execution_manifest ORDER BY execution_id`),
		mustText(t, ctx, pool, `
			SELECT execution_id || '|' || sid::text || '|' || instrument_id || '|' || listing_id::text
			  FROM execution_manifest_sid ORDER BY execution_id, sid`),
		mustText(t, ctx, pool, `
			SELECT execution_id || '|' || kind || '|' || provider || '|' || symbol || '|' || valid_from::text
			  FROM execution_manifest_window ORDER BY execution_id, kind, provider`),
		mustText(t, ctx, pool, `
			SELECT provider || '|' || symbol || '|' || evidence || '|' || COALESCE(listing_id::text, '')
			       || '|' || from_date::text || '|' || COALESCE(to_date::text, '')
			  FROM provider_symbol ORDER BY provider, symbol`),
	}, "\n")
}

func requireNoP2Archive(t *testing.T, ctx context.Context, pool *pgxpool.Pool) {
	t.Helper()
	for _, table := range []string{
		"p2_down_execution_manifest",
		"p2_down_execution_manifest_sid",
		"p2_down_execution_manifest_window",
		"p2_down_provider_symbol",
		"p2_down_audit",
	} {
		require.False(t, tableExistsTest(t, ctx, pool, table), table)
	}
}

type noticeLog struct {
	mu    sync.Mutex
	lines []string
}

func (n *noticeLog) add(_ *pgconn.PgConn, notice *pgconn.Notice) {
	if notice == nil {
		return
	}
	n.mu.Lock()
	n.lines = append(n.lines, notice.Message)
	n.mu.Unlock()
}

func (n *noticeLog) text() string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return strings.Join(n.lines, "\n")
}
