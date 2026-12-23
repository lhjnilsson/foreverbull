package repository

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/pkg/finance"
)

func executionSymbols(ctx context.Context, conn postgres.Query, info execInfo) ([]string, error) {
	hasName, err := auth.ColumnExists(ctx, conn, "backtest_period_asset", "backtest_name")
	if err != nil {
		return nil, err
	}
	query := `
		SELECT DISTINCT symbol FROM backtest_period_asset
		 WHERE backtest_id = $1 AND enabled`
	key := info.backtestID
	if hasName {
		query = `
		SELECT DISTINCT symbol FROM backtest_period_asset
		 WHERE backtest_name = $1 AND enabled`
		key = info.backtestName
	}
	rows, err := conn.Query(ctx, query, key)
	if err != nil {
		return nil, fmt.Errorf("execution symbols: %w", err)
	}
	defer rows.Close()
	symbols, err := scanStrings(rows)
	if err != nil {
		return nil, err
	}
	var benchmark string
	err = conn.QueryRow(ctx, `SELECT benchmark FROM backtest WHERE name = $1`, info.backtestName).Scan(&benchmark)
	if err != nil {
		return nil, fmt.Errorf("execution benchmark: %w", err)
	}
	benchmark = strings.TrimSpace(benchmark)
	if benchmark != "" {
		symbols = append(symbols, benchmark)
	}
	return uniqueStrings(symbols), nil
}

func insertManifest(ctx context.Context, conn postgres.Query, manifest Manifest) error {
	if err := checkManifestSize(manifest); err != nil {
		return err
	}
	_, err := conn.Exec(ctx, `
		INSERT INTO execution_manifest (execution_id, recorded_at, manifest_source)
		VALUES ($1, $2, $3)`,
		manifest.ExecutionID, manifest.RecordedAt, manifest.Source)
	if err != nil {
		return fmt.Errorf("execution manifest %s: %w", manifest.ExecutionID, err)
	}
	for _, sid := range manifest.Sids {
		if err := insertSid(ctx, conn, manifest.ExecutionID, sid); err != nil {
			return err
		}
	}
	return nil
}

func insertSid(ctx context.Context, conn postgres.Query, executionID string, sid ManifestSid) error {
	_, err := conn.Exec(ctx, `
		INSERT INTO execution_manifest_sid (execution_id, sid, instrument_id, listing_id)
		VALUES ($1, $2, $3, $4)`,
		executionID, sid.SID, sid.InstrumentID, sid.ListingID)
	if err != nil {
		return fmt.Errorf("execution manifest %s sid %d: %w", executionID, sid.SID, err)
	}
	for _, window := range sid.Windows {
		var to any
		if window.To != nil {
			to = window.To.Format("2006-01-02")
		}
		_, err := conn.Exec(ctx, `
			INSERT INTO execution_manifest_window
				(execution_id, sid, kind, provider, symbol, valid_from, valid_to)
			VALUES ($1, $2, $3, $4, $5, $6::date, $7::date)`,
			executionID, sid.SID, window.Kind, window.Provider, window.Symbol,
			window.From.Format("2006-01-02"), to)
		if err != nil {
			return fmt.Errorf("execution manifest %s sid %d %s: %w", executionID, sid.SID, window.Symbol, err)
		}
	}
	return nil
}

func copyManifest(ctx context.Context, conn postgres.Query, toID string, from Manifest, sidByInstrument map[string]int) error {
	info, err := loadExecution(ctx, conn, toID)
	if err != nil {
		return err
	}
	symbols, err := executionSymbols(ctx, conn, info)
	if err != nil {
		return err
	}
	if err := sameInstruments(from, symbols); err != nil {
		return fmt.Errorf("execution %s: %w", toID, err)
	}
	copied := Manifest{
		ExecutionID: toID,
		RecordedAt:  from.RecordedAt,
		Source:      "run",
		Sids:        make([]ManifestSid, len(from.Sids)),
	}
	for i, sid := range from.Sids {
		copied.Sids[i] = sid
		copied.Sids[i].Windows = append([]ManifestWindow(nil), sid.Windows...)
		if sidByInstrument == nil {
			continue
		}
		next, ok := sidByInstrument[sid.InstrumentID]
		if !ok {
			return fmt.Errorf("execution %s: no sid for %s", toID, sid.InstrumentID)
		}
		copied.Sids[i].SID = next
	}
	if sidByInstrument != nil {
		if err := sidsCover(from, sidByInstrument); err != nil {
			return fmt.Errorf("execution %s: %w", toID, err)
		}
	}
	sort.Slice(copied.Sids, func(i, j int) bool { return copied.Sids[i].SID < copied.Sids[j].SID })
	return insertManifest(ctx, conn, copied)
}

func sameInstruments(manifest Manifest, symbols []string) error {
	known := map[string]string{}
	for _, sid := range manifest.Sids {
		for _, window := range sid.Windows {
			if window.Kind != "ticker" {
				continue
			}
			if other, ok := known[window.Symbol]; ok && other != sid.InstrumentID {
				return fmt.Errorf("ticker %s is on %s and %s", window.Symbol, other, sid.InstrumentID)
			}
			known[window.Symbol] = sid.InstrumentID
		}
	}
	got := map[string]struct{}{}
	var causes []string
	for _, symbol := range symbols {
		instrumentID, ok := knownInstrument(known, symbol)
		if !ok {
			causes = append(causes, fmt.Sprintf("%s is not in the manifest", symbol))
			continue
		}
		got[instrumentID] = struct{}{}
	}
	for _, sid := range manifest.Sids {
		if _, ok := got[sid.InstrumentID]; !ok {
			causes = append(causes, fmt.Sprintf("%s is not in this run", sid.InstrumentID))
		}
	}
	if len(causes) > 0 {
		sort.Strings(causes)
		return fmt.Errorf("%s", joinCauses(causes))
	}
	return nil
}

func knownInstrument(known map[string]string, symbol string) (string, bool) {
	if instrumentID, ok := known[symbol]; ok {
		return instrumentID, true
	}
	canonical := finance.CanonicalTicker(symbol)
	instrumentID, ok := known[canonical]
	return instrumentID, ok
}

func sidsCover(manifest Manifest, sidByInstrument map[string]int) error {
	if len(sidByInstrument) != len(manifest.Sids) {
		return fmt.Errorf("sid map has %d instruments, manifest has %d", len(sidByInstrument), len(manifest.Sids))
	}
	seen := map[int]string{}
	for _, sid := range manifest.Sids {
		next, ok := sidByInstrument[sid.InstrumentID]
		if !ok {
			return fmt.Errorf("no sid for %s", sid.InstrumentID)
		}
		if next < 0 {
			return fmt.Errorf("sid %d is negative", next)
		}
		if other, ok := seen[next]; ok {
			return fmt.Errorf("sid %d is used by %s and %s", next, other, sid.InstrumentID)
		}
		seen[next] = sid.InstrumentID
	}
	return nil
}

func loadSids(ctx context.Context, conn postgres.Query, executionID string) ([]ManifestSid, error) {
	rows, err := conn.Query(ctx, `
		SELECT sid, instrument_id, listing_id
		  FROM execution_manifest_sid
		 WHERE execution_id = $1
		 ORDER BY sid`, executionID)
	if err != nil {
		return nil, fmt.Errorf("execution manifest %s: %w", executionID, err)
	}
	defer rows.Close()
	var sids []ManifestSid
	for rows.Next() {
		var sid ManifestSid
		if err := rows.Scan(&sid.SID, &sid.InstrumentID, &sid.ListingID); err != nil {
			return nil, fmt.Errorf("execution manifest %s: %w", executionID, err)
		}
		sids = append(sids, sid)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("execution manifest %s: %w", executionID, err)
	}
	for i := range sids {
		windows, err := loadWindows(ctx, conn, executionID, sids[i].SID)
		if err != nil {
			return nil, err
		}
		sids[i].Windows = windows
	}
	return sids, nil
}

func loadWindows(ctx context.Context, conn postgres.Query, executionID string, sid int) ([]ManifestWindow, error) {
	rows, err := conn.Query(ctx, `
		SELECT kind, provider, symbol, valid_from, valid_to
		  FROM execution_manifest_window
		 WHERE execution_id = $1 AND sid = $2
		 ORDER BY kind, provider, valid_from`, executionID, sid)
	if err != nil {
		return nil, fmt.Errorf("execution manifest %s sid %d: %w", executionID, sid, err)
	}
	defer rows.Close()
	var windows []ManifestWindow
	for rows.Next() {
		var window ManifestWindow
		if err := rows.Scan(&window.Kind, &window.Provider, &window.Symbol, &window.From, &window.To); err != nil {
			return nil, fmt.Errorf("execution manifest %s sid %d: %w", executionID, sid, err)
		}
		windows = append(windows, window)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("execution manifest %s sid %d: %w", executionID, sid, err)
	}
	return windows, nil
}

func sidByNumber(manifest Manifest, sid int) (ManifestSid, bool) {
	for _, row := range manifest.Sids {
		if row.SID == sid {
			return row, true
		}
	}
	return ManifestSid{}, false
}

func tickerOn(sid ManifestSid, day time.Time) (string, error) {
	var hits []string
	for _, window := range sid.Windows {
		if window.Kind != "ticker" || !covers(window, day) {
			continue
		}
		hits = append(hits, window.Symbol)
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	if len(hits) == 0 {
		return "", fmt.Errorf("sid %d has no ticker on %s", sid.SID, day.Format("2006-01-02"))
	}
	return "", fmt.Errorf("sid %d has more than one ticker on %s", sid.SID, day.Format("2006-01-02"))
}

func windowHasSymbol(sid ManifestSid, symbol string) bool {
	for _, window := range sid.Windows {
		if window.Kind == "ticker" && (window.Symbol == symbol || window.Symbol == strings.ToUpper(symbol)) {
			return true
		}
	}
	return false
}

func covers(window ManifestWindow, day time.Time) bool {
	day = utcDate(day)
	from := utcDate(window.From)
	if day.Before(from) {
		return false
	}
	if window.To == nil {
		return true
	}
	return day.Before(utcDate(*window.To))
}

func utcDate(value time.Time) time.Time {
	year, month, day := value.UTC().Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

func scanStrings(rows pgx.Rows) ([]string, error) {
	var out []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			return nil, err
		}
		if strings.TrimSpace(value) != "" {
			out = append(out, value)
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func uniqueStrings(values []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, value := range values {
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func joinCauses(causes []string) string {
	return strings.Join(causes, "; ")
}
