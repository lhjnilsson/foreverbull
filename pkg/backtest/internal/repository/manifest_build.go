package repository

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/startup"
	"github.com/lhjnilsson/foreverbull/pkg/finance"
)

type builtSid struct {
	symbol       string
	instrumentID string
	listingID    int64
	mic          string
	windows      []ManifestWindow
}

func buildManifest(ctx context.Context, conn postgres.Query, executionID, source string, recordedAt time.Time) error {
	manifest, err := planManifest(ctx, conn, executionID, source, recordedAt)
	if err != nil {
		return err
	}
	return insertManifest(ctx, conn, manifest)
}

func planManifest(ctx context.Context, conn postgres.Query, executionID, source string, recordedAt time.Time) (Manifest, error) {
	info, err := loadExecution(ctx, conn, executionID)
	if err != nil {
		return Manifest{}, err
	}
	symbols, err := executionSymbols(ctx, conn, info)
	if err != nil {
		return Manifest{}, err
	}
	if len(symbols) > maxManifestSids {
		return Manifest{}, &ManifestTooLargeError{Sids: len(symbols)}
	}
	sort.Strings(symbols)
	var missing []string
	var causes []string
	byInstrument := map[string]*builtSid{}
	symbolOf := map[string]string{}
	for _, symbol := range symbols {
		built, err := resolveSymbol(ctx, conn, info, symbol, recordedAt)
		if err != nil {
			var notReady *NotReadyError
			if errors.As(err, &notReady) {
				return Manifest{}, err
			}
			if errors.Is(err, errNoInstrument) {
				missing = append(missing, symbol)
				continue
			}
			causes = append(causes, fmt.Sprintf("%s: %s", symbol, err.Error()))
			continue
		}
		if _, seen := byInstrument[built.instrumentID]; seen {
			continue
		}
		byInstrument[built.instrumentID] = built
		symbolOf[built.instrumentID] = symbol
	}
	if len(missing) > 0 || len(causes) > 0 {
		sort.Strings(missing)
		sort.Strings(causes)
		return Manifest{}, &NoRecordError{
			Backtest: info.backtestName,
			Symbols:  missing,
			Detail:   joinCauses(append(append([]string{}, causes...), missing...)),
		}
	}
	order := assignManifestSids(symbols, instrumentIDsBySymbol(byInstrument, symbolOf))
	manifest := Manifest{ExecutionID: executionID, RecordedAt: recordedAt, Source: source}
	for sid, instrumentID := range order {
		built := byInstrument[instrumentID]
		windows, err := providerWindows(built, info.provider)
		if err != nil {
			return Manifest{}, fmt.Errorf("execution %s: %s: %w", executionID, built.symbol, err)
		}
		manifest.Sids = append(manifest.Sids, ManifestSid{
			SID:          sid,
			InstrumentID: instrumentID,
			ListingID:    built.listingID,
			Windows:      windows,
		})
	}
	if err := checkManifestSize(manifest); err != nil {
		return Manifest{}, err
	}
	return manifest, nil
}

func providerWindows(built *builtSid, provider string) ([]ManifestWindow, error) {
	windows := append([]ManifestWindow(nil), built.windows...)
	provider = strings.ToLower(strings.TrimSpace(provider))
	if provider == "" {
		return nil, errors.New("price provider is missing")
	}
	hasTicker := false
	for _, window := range built.windows {
		if window.Kind == "ticker" {
			hasTicker = true
			break
		}
	}
	if !hasTicker {
		return windows, nil
	}
	var tickers []ManifestWindow
	hints := make([]string, 0, len(built.windows))
	kept := make([]ManifestWindow, 0, len(windows))
	for _, window := range built.windows {
		switch window.Kind {
		case "ticker":
			tickers = append(tickers, window)
			hints = append(hints, window.Symbol)
			kept = append(kept, window)
		case "provider":
			if strings.EqualFold(window.Provider, provider) {
				// A stored provider row is a hint. A folded name is not
				// kept: the spelling below replaces it.
				hints = append(hints, window.Symbol)
				continue
			}
			kept = append(kept, window)
		default:
			kept = append(kept, window)
		}
	}
	for _, ticker := range tickers {
		symbol, err := finance.ProviderSpelling(provider, ticker.Symbol, built.mic, hints)
		if err != nil {
			return nil, err
		}
		kept = append(kept, ManifestWindow{
			Kind: "provider", Provider: provider, Symbol: symbol,
			From: ticker.From, To: ticker.To,
		})
	}
	return kept, nil
}

func resolveSymbol(ctx context.Context, conn postgres.Query, info execInfo, symbol string, cutoff time.Time) (*builtSid, error) {
	on := utcDate(info.start)
	instrumentID, err := instrumentForSymbol(ctx, conn, symbol, on, cutoff)
	if err != nil {
		return nil, err
	}
	listingID, mic, err := listingFor(ctx, conn, info, instrumentID, on)
	if err != nil {
		return nil, err
	}
	windows, err := tickerWindows(ctx, conn, instrumentID, cutoff)
	if err != nil {
		return nil, err
	}
	stored, err := storedProviderWindows(ctx, conn, instrumentID, listingID)
	if err != nil {
		return nil, err
	}
	return &builtSid{
		symbol: symbol, instrumentID: instrumentID, listingID: listingID, mic: mic,
		windows: append(windows, stored...),
	}, nil
}

func instrumentForSymbol(ctx context.Context, conn postgres.Query, symbol string, on, cutoff time.Time) (string, error) {
	wanted := []string{symbol}
	for _, extra := range []string{finance.CanonicalTicker(symbol), finance.StoredSymbol(symbol)} {
		if extra != "" && extra != symbol {
			wanted = append(wanted, extra)
		}
	}
	var found []string
	for _, value := range wanted {
		ids, err := identifierInstruments(ctx, conn, value, on, cutoff)
		if err != nil {
			return "", err
		}
		found = append(found, ids...)
	}
	found = uniqueStrings(found)
	if len(found) == 1 {
		return found[0], nil
	}
	if len(found) > 1 {
		return "", fmt.Errorf("more than one instrument (%s)", joinCauses(found))
	}
	ids, err := aliasInstruments(ctx, conn, symbol, on)
	if err != nil {
		return "", err
	}
	if len(ids) == 1 {
		return ids[0], nil
	}
	if len(ids) > 1 {
		return "", fmt.Errorf("more than one instrument (%s)", joinCauses(ids))
	}
	return "", errNoInstrument
}

func identifierInstruments(ctx context.Context, conn postgres.Query, symbol string, on, cutoff time.Time) ([]string, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT instrument_id
		  FROM instrument_identifier
		 WHERE scheme = 'ticker' AND namespace = 'US' AND value = $1
		   AND superseded_at IS NULL
		   AND recorded_at <= $2
		   AND valid_from <= $3::date
		   AND (valid_to IS NULL OR $3::date < valid_to)`,
		symbol, cutoff, on.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("identifier: %w", err)
	}
	defer rows.Close()
	return scanStrings(rows)
}

func aliasInstruments(ctx context.Context, conn postgres.Query, symbol string, on time.Time) ([]string, error) {
	hasID, err := auth.ColumnExists(ctx, conn, "asset_symbol", "instrument_id")
	if err != nil {
		return nil, err
	}
	query := `
		SELECT DISTINCT i.id
		  FROM asset_symbol s
		  JOIN instrument i ON i.isin = s.isin
		 WHERE s.symbol = $1
		   AND s.from_date <= $2::date
		   AND (s.to_date IS NULL OR $2::date < s.to_date)`
	if hasID {
		query = `
		SELECT DISTINCT s.instrument_id
		  FROM asset_symbol s
		 WHERE s.symbol = $1
		   AND s.instrument_id IS NOT NULL
		   AND s.from_date <= $2::date
		   AND (s.to_date IS NULL OR $2::date < s.to_date)`
	}
	rows, err := conn.Query(ctx, query, symbol, on.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("asset_symbol: %w", err)
	}
	defer rows.Close()
	return scanStrings(rows)
}

func listingFor(ctx context.Context, conn postgres.Query, info execInfo, instrumentID string, on time.Time) (int64, string, error) {
	var listingID int64
	err := conn.QueryRow(ctx, `
		SELECT listing_id FROM backtest_pin
		 WHERE instrument_id = $1
		   AND (backtest_name = $2 OR backtest_id = $3)
		   AND as_of <= $4::date
		 ORDER BY as_of DESC
		 LIMIT 1`, instrumentID, info.backtestName, info.backtestID, on.Format("2006-01-02")).Scan(&listingID)
	if err != nil && err != pgx.ErrNoRows {
		return 0, "", fmt.Errorf("pin: %w", err)
	}
	if err == nil {
		mic, micErr := listingMIC(ctx, conn, listingID)
		return listingID, mic, micErr
	}
	rows, err := conn.Query(ctx, `
		SELECT id, COALESCE(mic, '')
		  FROM listing
		 WHERE instrument_id = $1 AND market = 'US' AND currency = 'USD'
		   AND valid_from <= $2::date
		   AND (valid_to IS NULL OR $2::date < valid_to)
		 ORDER BY id`, instrumentID, on.Format("2006-01-02"))
	if err != nil {
		return 0, "", fmt.Errorf("listing: %w", err)
	}
	defer rows.Close()
	var listings []securitymaster.Listing
	for rows.Next() {
		var row securitymaster.Listing
		if err := rows.Scan(&row.ID, &row.MIC); err != nil {
			return 0, "", fmt.Errorf("listing: %w", err)
		}
		row.InstrumentID = instrumentID
		listings = append(listings, row)
	}
	if err := rows.Err(); err != nil {
		return 0, "", fmt.Errorf("listing: %w", err)
	}
	picked, err := securitymaster.Pin(securitymaster.USVenueOrder(), listings)
	if err != nil {
		return 0, "", err
	}
	return picked.ID, picked.MIC, nil
}

func listingMIC(ctx context.Context, conn postgres.Query, listingID int64) (string, error) {
	var mic string
	err := conn.QueryRow(ctx, `SELECT COALESCE(mic, '') FROM listing WHERE id = $1`, listingID).Scan(&mic)
	if err != nil {
		return "", fmt.Errorf("listing %d: %w", listingID, err)
	}
	return mic, nil
}

func tickerWindows(ctx context.Context, conn postgres.Query, instrumentID string, cutoff time.Time) ([]ManifestWindow, error) {
	rows, err := conn.Query(ctx, `
		SELECT value, valid_from, valid_to
		  FROM instrument_identifier
		 WHERE instrument_id = $1 AND scheme = 'ticker' AND namespace = 'US'
		   AND superseded_at IS NULL AND recorded_at <= $2
		 ORDER BY valid_from, value`, instrumentID, cutoff)
	if err != nil {
		return nil, fmt.Errorf("ticker: %w", err)
	}
	defer rows.Close()
	var windows []ManifestWindow
	for rows.Next() {
		var window ManifestWindow
		if err := rows.Scan(&window.Symbol, &window.From, &window.To); err != nil {
			return nil, fmt.Errorf("ticker: %w", err)
		}
		window.Kind = "ticker"
		windows = append(windows, window)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ticker: %w", err)
	}
	if len(windows) > 0 {
		return windows, nil
	}
	aliases, err := aliasWindows(ctx, conn, instrumentID)
	if err != nil {
		return nil, err
	}
	if len(aliases) == 0 {
		return nil, fmt.Errorf("no ticker")
	}
	return aliases, nil
}

func aliasWindows(ctx context.Context, conn postgres.Query, instrumentID string) ([]ManifestWindow, error) {
	hasID, err := auth.ColumnExists(ctx, conn, "asset_symbol", "instrument_id")
	if err != nil {
		return nil, err
	}
	query := `
		SELECT s.symbol, s.from_date, s.to_date
		  FROM asset_symbol s
		  JOIN instrument i ON i.isin = s.isin
		 WHERE i.id = $1
		 ORDER BY s.from_date, s.symbol`
	if hasID {
		query = `
		SELECT symbol, from_date, to_date
		  FROM asset_symbol
		 WHERE instrument_id = $1
		 ORDER BY from_date, symbol`
	}
	rows, err := conn.Query(ctx, query, instrumentID)
	if err != nil {
		return nil, fmt.Errorf("ticker: %w", err)
	}
	defer rows.Close()
	var windows []ManifestWindow
	for rows.Next() {
		var window ManifestWindow
		if err := rows.Scan(&window.Symbol, &window.From, &window.To); err != nil {
			return nil, fmt.Errorf("ticker: %w", err)
		}
		window.Kind = "ticker"
		windows = append(windows, window)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("ticker: %w", err)
	}
	return windows, nil
}

func storedProviderWindows(ctx context.Context, conn postgres.Query, instrumentID string, listingID int64) ([]ManifestWindow, error) {
	pointed, err := securitymaster.ProviderSymbolsPointed(ctx, conn)
	if err != nil {
		return nil, err
	}
	if !pointed {
		return nil, &NotReadyError{Step: startup.StepPointProviderSymbols}
	}
	rows, err := conn.Query(ctx, `
		SELECT provider, symbol, from_date, to_date
		  FROM provider_symbol
		 WHERE instrument_id = $1
		   AND listing_id = $2
		 ORDER BY provider, from_date`, instrumentID, listingID)
	if err != nil {
		return nil, fmt.Errorf("provider symbol: %w", err)
	}
	defer rows.Close()
	var windows []ManifestWindow
	for rows.Next() {
		var window ManifestWindow
		if err := rows.Scan(&window.Provider, &window.Symbol, &window.From, &window.To); err != nil {
			return nil, fmt.Errorf("provider symbol: %w", err)
		}
		window.Kind = "provider"
		windows = append(windows, window)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("provider symbol: %w", err)
	}
	return windows, nil
}

// errNoInstrument is a symbol the security master does not name on the
// execution's start date. The user sentence is built from NoRecordError.
var errNoInstrument = errors.New("no instrument")

// NoRecordError is a manifest that could not be built. Symbols are the
// tickers with no security-master row. Detail is the raw cause for the log
// and is not shown to the user.
type NoRecordError struct {
	Backtest string
	Symbols  []string
	Detail   string
}

func (e *NoRecordError) Error() string {
	if e == nil {
		return ""
	}
	if e.Detail != "" {
		return e.Detail
	}
	return strings.Join(e.Symbols, ", ")
}

// assignManifestSids gives each instrument the sid of its first symbol in
// sorted order. A later ticker of the same instrument does not get a sid.
// The bundle uses this same order.
func assignManifestSids(symbols []string, instrumentBySymbol map[string]string) []string {
	sorted := append([]string(nil), symbols...)
	sort.Strings(sorted)
	var order []string
	seen := map[string]struct{}{}
	for _, symbol := range sorted {
		id := instrumentBySymbol[symbol]
		if id == "" {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		order = append(order, id)
	}
	return order
}

func instrumentIDsBySymbol(byInstrument map[string]*builtSid, symbolOf map[string]string) map[string]string {
	out := make(map[string]string, len(symbolOf))
	for id, symbol := range symbolOf {
		if byInstrument[id] == nil {
			continue
		}
		out[symbol] = id
	}
	return out
}
