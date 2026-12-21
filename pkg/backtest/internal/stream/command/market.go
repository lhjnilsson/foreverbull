package command

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/universe"
)

// placeUnknownExchanges asks OpenFIGI where a holding is listed when the
// exchange name is not in the map. A placer that batches sends at most
// the documented job cap per request, 10 without a key and 100 with one.
// The same ISIN is asked once. The first failure, in snapshot order, is
// the error create returns.
func placeUnknownExchanges(ctx context.Context, name, etf string, snaps []universe.Snapshot) error {
	var order [][2]int
	seen := map[string]struct{}{}
	var isins []string
	for i := range snaps {
		for j := range snaps[i].Holdings {
			holding := &snaps[i].Holdings[j]
			if !holding.NeedsPlace {
				continue
			}
			if _, ok := seen[holding.ISIN]; !ok {
				seen[holding.ISIN] = struct{}{}
				isins = append(isins, holding.ISIN)
			}
			order = append(order, [2]int{i, j})
		}
	}
	if len(order) == 0 {
		return nil
	}
	placer := securitymaster.CurrentExchangePlacer()
	if placer == nil {
		holding := &snaps[order[0][0]].Holdings[order[0][1]]
		return unknownExchange(etf, snaps[order[0][0]].AsOf, holding)
	}
	placed, err := placeHoldings(ctx, placer, isins)
	if err != nil {
		return err
	}
	byISIN := make(map[string]securitymaster.Placed, len(placed))
	for _, item := range placed {
		byISIN[item.ISIN] = item
	}
	for _, idx := range order {
		holding := &snaps[idx[0]].Holdings[idx[1]]
		item, ok := byISIN[holding.ISIN]
		if !ok {
			return errors.New("openfigi mapping returned no result")
		}
		if item.Err != nil {
			return placeFailure(name, etf, snaps[idx[0]].AsOf, holding, item.Err)
		}
		holding.MIC = item.Place.MIC
		holding.Currency = item.Place.Currency
		holding.NeedsPlace = false
	}
	return nil
}

func placeHoldings(ctx context.Context, placer securitymaster.ExchangePlacer, isins []string) ([]securitymaster.Placed, error) {
	if batch, ok := placer.(securitymaster.BatchPlacer); ok {
		return batch.PlaceMany(ctx, isins)
	}
	out := make([]securitymaster.Placed, 0, len(isins))
	for _, isin := range isins {
		place, err := placer.Place(ctx, isin)
		out = append(out, securitymaster.Placed{ISIN: isin, Place: place, Err: err})
		if err != nil {
			return out, nil
		}
	}
	return out, nil
}

func placeFailure(name, etf string, asOf time.Time, holding *universe.Holding, err error) error {
	switch {
	case errors.Is(err, securitymaster.ErrUnmatched), errors.Is(err, securitymaster.ErrAmbiguous), errors.Is(err, securitymaster.ErrNoExchange):
		return unknownExchange(etf, asOf, holding)
	case errors.Is(err, securitymaster.ErrUnreachable):
		return errors.New(usercopy.IdentityUnreachable(name, holding.Symbol))
	default:
		return err
	}
}

func unknownExchange(etf string, asOf time.Time, holding *universe.Holding) error {
	return errors.New(usercopy.HoldingsListUnusable(etf, asOf, []usercopy.HoldingsFault{{
		Row: 1, Label: holding.Symbol, Kind: usercopy.HoldingsUnknownExchange, Exchange: holding.Exchange,
	}}))
}

func universeISINs(snaps []universe.Snapshot, extra string) []string {
	seen := map[string]struct{}{}
	var out []string
	add := func(isin string) {
		isin = strings.ToUpper(strings.TrimSpace(isin))
		if isin == "" {
			return
		}
		if _, ok := seen[isin]; ok {
			return
		}
		seen[isin] = struct{}{}
		out = append(out, isin)
	}
	for _, snap := range snaps {
		for _, holding := range snap.Holdings {
			add(holding.ISIN)
		}
	}
	add(extra)
	return out
}

func benchmarkISIN(ctx context.Context, conn *pgxpool.Pool, symbol string) string {
	var isin string
	err := conn.QueryRow(ctx, `
		SELECT i.isin FROM instrument i
		  JOIN instrument_identifier d ON d.instrument_id = i.id
		 WHERE d.scheme = 'ticker' AND upper(d.value) = upper($1)
		   AND d.superseded_at IS NULL
		 LIMIT 1`, strings.TrimSpace(symbol)).Scan(&isin)
	if err != nil {
		return ""
	}
	return isin
}

// refuseHoldingsMarket rejects holdings that are not listed in the one
// market this database has. A snapshot that did not carry a venue is left
// to the provider listing check. Two venues for one ISIN are an error.
func refuseHoldingsMarket(ctx context.Context, conn *pgxpool.Pool, name string, snaps []universe.Snapshot) error {
	country, currency, err := runMarket(ctx, conn, name)
	if err != nil {
		return err
	}
	rows, err := venueRows(name, snaps)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	off := securitymaster.OffMarket(country, currency, rows)
	if len(off) == 0 {
		return nil
	}
	place, err := securitymaster.Place(country)
	if err != nil {
		return err
	}
	return errors.New(usercopy.OffMarketHoldings(name, place, currency, off))
}

// refuseBenchmarkMarket applies the same market to the catalog benchmark
// when a listing for that ticker is already stored. With no listing, the
// check returns and does not guess a venue. That silent pass is fine for a
// US benchmark: the provider and identity checks still run.
func refuseBenchmarkMarket(ctx context.Context, conn *pgxpool.Pool, name, symbol string) error {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		return nil
	}
	country, currency, err := runMarket(ctx, conn, name)
	if err != nil {
		return err
	}
	var mic, listed string
	err = conn.QueryRow(ctx, `
		SELECT COALESCE(l.mic, ''), l.currency
		  FROM instrument_identifier d
		  JOIN listing l ON l.instrument_id = d.instrument_id
		 WHERE d.scheme = 'ticker' AND upper(d.value) = upper($1)
		   AND d.superseded_at IS NULL
		   AND l.valid_to IS NULL
		 ORDER BY l.id
		 LIMIT 1`, symbol).Scan(&mic, &listed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("benchmark %s: %w", symbol, err)
	}
	if securitymaster.InMarket(country, currency, mic, listed) {
		return nil
	}
	place, err := securitymaster.Place(country)
	if err != nil {
		return err
	}
	return errors.New(usercopy.OffMarketBenchmark(name, symbol, place, currency))
}

// runMarket reads this backtest's market. The row is written with the
// create, so a name that is not stored yet uses the column default, US.
// It does not count market rows: a later SE seed must not make a US
// backtest fail.
func runMarket(ctx context.Context, conn dbQuery, name string) (country, currency string, err error) {
	err = conn.QueryRow(ctx, `
		SELECT m.country, m.currency
		  FROM backtest b
		  JOIN market m ON m.code = b.market
		 WHERE b.name = $1`, name).Scan(&country, &currency)
	if err == nil {
		return country, currency, nil
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return "", "", fmt.Errorf("market: %w", err)
	}
	err = conn.QueryRow(ctx, `SELECT country, currency FROM market WHERE code = 'US'`).Scan(&country, &currency)
	if err != nil {
		return "", "", fmt.Errorf("market: %w", err)
	}
	return country, currency, nil
}

type seenVenue struct {
	held securitymaster.Held
	asOf time.Time
}

func venueRows(name string, snaps []universe.Snapshot) ([]securitymaster.Held, error) {
	seen := map[string]seenVenue{}
	var rows []securitymaster.Held
	for _, snap := range snaps {
		for _, holding := range snap.Holdings {
			if holding.AssetType != "" && holding.AssetType != "Equity" {
				continue
			}
			if holding.MIC == "" && holding.Currency == "" {
				continue
			}
			row := securitymaster.Held{Symbol: holding.Symbol, MIC: holding.MIC, Currency: holding.Currency}
			if prev, ok := seen[holding.ISIN]; ok {
				if err := venueConflict(name, prev, seenVenue{held: row, asOf: snap.AsOf}); err != nil {
					return nil, err
				}
				continue
			}
			seen[holding.ISIN] = seenVenue{held: row, asOf: snap.AsOf}
			rows = append(rows, row)
		}
	}
	return rows, nil
}

// venueConflict refuses two venues on the same as-of date, and a move whose
// market or currency differs. A MIC change inside one market and currency,
// on a later date, is the listing history.
func venueConflict(name string, prev, next seenVenue) error {
	if prev.held.Currency != next.held.Currency || !sameMarket(prev.held.MIC, next.held.MIC) {
		return errors.New(usercopy.VenueDisagreement(name, next.held.Symbol,
			prev.held.MIC+" "+prev.held.Currency, next.held.MIC+" "+next.held.Currency))
	}
	if prev.asOf.Equal(next.asOf) && prev.held.MIC != next.held.MIC {
		return errors.New(usercopy.VenueDisagreement(name, next.held.Symbol,
			prev.held.MIC+" "+prev.held.Currency, next.held.MIC+" "+next.held.Currency))
	}
	return nil
}

func sameMarket(left, right string) bool {
	if left == right {
		return true
	}
	a, aOK := securitymaster.MicCountry(left)
	b, bOK := securitymaster.MicCountry(right)
	return aOK && bOK && a == b
}

// pinUniverse writes one dated listing per snapshot as-of and pins it on
// this backtest. The shared isin identifier is not updated. A snapshot
// with no venue is not pinned. A missing or still-ambiguous listing fails
// create and names every symbol.
// dbQuery is the pool or the create transaction. Listings and pins are
// written on the create transaction, after the backtest row.
type dbQuery interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func pinUniverse(ctx context.Context, conn dbQuery, backtestID, name string, snaps []universe.Snapshot, start time.Time) error {
	holdings := datedHoldings(snaps, start)
	if len(holdings) == 0 {
		return nil
	}
	var missing, ambiguous []string
	for i, holding := range holdings {
		var until *time.Time
		if i+1 < len(holdings) && holdings[i+1].ISIN == holding.ISIN {
			next := holdings[i+1].AsOf
			until = &next
		}
		if err := ensureListing(ctx, conn, name, holding, until); err != nil {
			return err
		}
		on := holding.AsOf.UTC().Format("2006-01-02")
		choice, err := chooseListing(ctx, conn, name, holding.ISIN, on)
		if errors.Is(err, securitymaster.ErrNoListing) {
			missing = append(missing, holding.Symbol)
			continue
		}
		if errors.Is(err, securitymaster.ErrAmbiguousListing) {
			ambiguous = append(ambiguous, holding.Symbol)
			continue
		}
		if err != nil {
			return err
		}
		if err = pinListing(ctx, conn, backtestID, name, choice.InstrumentID, holding.ISIN, on, choice.ID); err != nil {
			return err
		}
	}
	if len(missing) == 0 && len(ambiguous) == 0 {
		return nil
	}
	country, currency, err := runMarket(ctx, conn, name)
	if err != nil {
		return err
	}
	place, err := securitymaster.Place(country)
	if err != nil {
		return err
	}
	return errors.New(usercopy.ListingPin(name, place, currency, missing, ambiguous))
}

type venueHolding struct {
	ISIN     string
	Symbol   string
	MIC      string
	Currency string
	AsOf     time.Time
}

func datedHoldings(snaps []universe.Snapshot, start time.Time) []venueHolding {
	seen := map[string]venueHolding{}
	for _, snap := range snaps {
		asOf := snap.AsOf
		if asOf.IsZero() {
			asOf = start
		}
		for _, holding := range snap.Holdings {
			if holding.MIC == "" || holding.ISIN == "" {
				continue
			}
			key := holding.ISIN + "|" + asOf.UTC().Format("2006-01-02")
			if _, ok := seen[key]; ok {
				continue
			}
			seen[key] = venueHolding{
				ISIN: holding.ISIN, Symbol: holding.Symbol, MIC: holding.MIC,
				Currency: holding.Currency, AsOf: asOf.UTC(),
			}
		}
	}
	out := make([]venueHolding, 0, len(seen))
	for _, holding := range seen {
		out = append(out, holding)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ISIN != out[j].ISIN {
			return out[i].ISIN < out[j].ISIN
		}
		return out[i].AsOf.Before(out[j].AsOf)
	})
	return out
}

// listingMarket is the market a MIC belongs to. An empty MIC is the US
// composite. A MIC from another country is not stored as a US listing.
//
// CreateBacktestFromETF calls refuseHoldingsMarket before pinUniverse.
// pinUniverse is the only caller of ensureListing, which is the only
// caller of listingMarket. refuseHoldingsMarket uses OffMarket, and for
// the US market that check rejects every MIC this function rejects, so
// the error below is not a sentence a create returns.
func listingMarket(mic string) (string, error) {
	country, ok := securitymaster.MicCountry(mic)
	if !ok || country != "US" {
		return "", fmt.Errorf("listing MIC %s is not in market US", mic)
	}
	return "US", nil
}

func ensureListing(ctx context.Context, conn dbQuery, name string, holding venueHolding, until *time.Time) error {
	currency := strings.TrimSpace(holding.Currency)
	if currency == "" {
		return fmt.Errorf("listing %s: currency is blank", holding.Symbol)
	}
	market, err := listingMarket(holding.MIC)
	if err != nil {
		return fmt.Errorf("listing %s: %w", holding.Symbol, err)
	}
	from := holding.AsOf.UTC().Format("2006-01-02")
	var to any
	if until != nil {
		to = until.UTC().Format("2006-01-02")
	}
	// A different MIC is closed at this as-of, which is the earliest date
	// this write has seen the new MIC. A later write of an earlier as-of
	// moves the close earlier. It is never moved later.
	if _, err = conn.Exec(ctx, `
		UPDATE listing l
		   SET valid_to = $3::date
		  FROM instrument i
		 WHERE l.instrument_id = i.id AND i.isin = $1
		   AND l.valid_from < $3::date
		   AND (l.valid_to IS NULL OR l.valid_to > $3::date)
		   AND l.mic IS DISTINCT FROM $2`,
		holding.ISIN, holding.MIC, from); err != nil {
		return fmt.Errorf("listing %s: %w", holding.Symbol, err)
	}
	rows, err := conn.Query(ctx, `
		SELECT l.id, l.valid_from, l.valid_to
		  FROM listing l
		  JOIN instrument i ON i.id = l.instrument_id
		 WHERE i.isin = $1
		   AND l.mic IS NOT DISTINCT FROM $2
		   AND ($4::date IS NULL OR l.valid_from < $4::date)
		   AND (l.valid_to IS NULL OR l.valid_to > $3::date)
		 ORDER BY l.id`, holding.ISIN, holding.MIC, from, to)
	if err != nil {
		return fmt.Errorf("listing %s: %w", holding.Symbol, err)
	}
	defer rows.Close()
	type span struct {
		id   int64
		from time.Time
		to   *time.Time
	}
	var spans []span
	for rows.Next() {
		var row span
		if err = rows.Scan(&row.id, &row.from, &row.to); err != nil {
			return fmt.Errorf("listing %s: %w", holding.Symbol, err)
		}
		spans = append(spans, row)
	}
	if err = rows.Err(); err != nil {
		return fmt.Errorf("listing %s: %w", holding.Symbol, err)
	}
	if len(spans) == 0 {
		_, err = conn.Exec(ctx, `
			INSERT INTO listing (instrument_id, market, mic, currency, valid_from, valid_to)
			SELECT i.id, $2, $3, $4, $5::date, $6::date
			  FROM instrument i
			 WHERE i.isin = $1`, holding.ISIN, market, holding.MIC, currency, from, to)
		if err != nil {
			var pg *pgconn.PgError
			if errors.As(err, &pg) && (pg.Code == "23P01" || pg.Code == "23505") {
				return errors.New(usercopy.ListingRace(name, holding.Symbol))
			}
			return fmt.Errorf("listing %s: %w", holding.Symbol, err)
		}
		return nil
	}
	mergedFrom := holding.AsOf.UTC()
	mergedTo := until
	open := until == nil
	for _, row := range spans {
		if row.from.Before(mergedFrom) {
			mergedFrom = row.from
		}
		if row.to == nil {
			open = true
			continue
		}
		if mergedTo == nil || row.to.After(*mergedTo) {
			if !open {
				end := *row.to
				mergedTo = &end
			}
		}
	}
	var mergedToValue any
	if !open && mergedTo != nil {
		mergedToValue = mergedTo.UTC().Format("2006-01-02")
	}
	keep := spans[0].id
	for _, row := range spans[1:] {
		if _, err = conn.Exec(ctx, `UPDATE backtest_pin SET listing_id = $1 WHERE listing_id = $2`, keep, row.id); err != nil {
			return fmt.Errorf("listing %s: %w", holding.Symbol, err)
		}
		if _, err = conn.Exec(ctx, `UPDATE instrument_identifier SET listing_id = $1 WHERE listing_id = $2`, keep, row.id); err != nil {
			return fmt.Errorf("listing %s: %w", holding.Symbol, err)
		}
		if _, err = conn.Exec(ctx, `DELETE FROM listing WHERE id = $1`, row.id); err != nil {
			return fmt.Errorf("listing %s: %w", holding.Symbol, err)
		}
	}
	if _, err = conn.Exec(ctx, `
		UPDATE listing
		   SET valid_from = $2::date, valid_to = $3::date, currency = $4, market = $5
		 WHERE id = $1`,
		keep, mergedFrom.UTC().Format("2006-01-02"), mergedToValue, currency, market); err != nil {
		return fmt.Errorf("listing %s: %w", holding.Symbol, err)
	}
	return nil
}

func pinListing(ctx context.Context, conn dbQuery, backtestID, name, instrumentID, isin, on string, listingID int64) error {
	_, err := conn.Exec(ctx, `
		INSERT INTO backtest_pin (backtest_id, backtest_name, instrument_id, isin, as_of, listing_id)
		VALUES ($1, $2, $3, $4, $5::date, $6)
		ON CONFLICT (backtest_id, instrument_id, as_of) DO UPDATE
		    SET listing_id = EXCLUDED.listing_id, isin = EXCLUDED.isin, backtest_name = EXCLUDED.backtest_name`,
		backtestID, name, instrumentID, isin, on, listingID)
	if err != nil {
		return fmt.Errorf("pin listing %d: %w", listingID, err)
	}
	return nil
}

func chooseListing(ctx context.Context, conn dbQuery, name, isin, on string) (securitymaster.Listing, error) {
	rows, err := conn.Query(ctx, `
		SELECT l.id, l.instrument_id, COALESCE(l.mic, '')
		  FROM listing l
		  JOIN instrument i ON i.id = l.instrument_id
		 WHERE i.isin = $1
		   AND l.market = COALESCE((SELECT market FROM backtest WHERE name = $3), 'US')
		   AND l.currency = COALESCE((
			SELECT m.currency FROM backtest b
			  JOIN market m ON m.code = b.market
			 WHERE b.name = $3), 'USD')
		   AND l.valid_from <= $2::date
		   AND (l.valid_to IS NULL OR $2::date < l.valid_to)
		 ORDER BY l.id`, isin, on, name)
	if err != nil {
		return securitymaster.Listing{}, fmt.Errorf("listing %s: %w", isin, err)
	}
	defer rows.Close()
	var listings []securitymaster.Listing
	for rows.Next() {
		var row securitymaster.Listing
		if err = rows.Scan(&row.ID, &row.InstrumentID, &row.MIC); err != nil {
			return securitymaster.Listing{}, fmt.Errorf("listing %s: %w", isin, err)
		}
		listings = append(listings, row)
	}
	if err = rows.Err(); err != nil {
		return securitymaster.Listing{}, fmt.Errorf("listing %s: %w", isin, err)
	}
	return securitymaster.Pin(securitymaster.USVenueOrder(), listings)
}
