package securitymaster

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// separatedShareClass matches the finance mapping rule: BRK.B, BRK-B,
// BRK/B, and BRK B. The class letter is A or B.
var separatedShareClass = regexp.MustCompile(`^([A-Z]{1,5})[.\-/ ]([AB])$`)

func canonicalTicker(ticker string) (string, error) {
	upper := strings.ToUpper(strings.TrimSpace(ticker))
	match := separatedShareClass.FindStringSubmatch(upper)
	if match != nil {
		upper = match[1] + "-" + match[2]
	}
	if err := checkTicker(upper); err != nil {
		return "", err
	}
	return upper, nil
}

// storedTicker is the folded name a file ticker and a pin are recorded
// under, so a BRK.B file matches a legacy BRKB identifier and does not
// open a second ticker window. The pin response still shows the dash
// form from canonicalTicker.
// tickerSpellings is every form of one share class. A pin checks each
// of them for a conflict and closes the other forms on its own
// instrument. A plain ticker is only itself.
func tickerSpellings(symbol string) []string {
	upper := strings.ToUpper(strings.TrimSpace(symbol))
	match := separatedShareClass.FindStringSubmatch(upper)
	if match == nil {
		if upper == "" {
			return nil
		}
		return []string{upper}
	}
	company, class := match[1], match[2]
	return []string{
		company + "-" + class,
		company + class,
		company + "." + class,
		company + "/" + class,
		company + " " + class,
	}
}

func storedTicker(ticker string) string {
	upper := strings.ToUpper(strings.TrimSpace(ticker))
	match := separatedShareClass.FindStringSubmatch(upper)
	if match == nil {
		return upper
	}
	return match[1] + match[2]
}

// PinConflictError is a ticker and a share-class FIGI that name different
// stocks. The API maps it to the pin conflict sentence. The text is not
// matched.
type PinConflictError struct {
	Symbol string
}

func (e *PinConflictError) Error() string {
	if e == nil {
		return "pin conflict"
	}
	return "pin conflict: " + e.Symbol
}

// PinRequest is one manual identity. The ticker window is stored folded
// (BRKB). Symbol in the result is the dash form the caller typed
// (BRK-B). The share-class FIGI and the composite FIGI are both required.
type PinRequest struct {
	Symbol         string
	ShareClassFIGI string
	CompositeFIGI  string
	Name           string
}

// Pinned is the instrument the pin wrote.
type Pinned struct {
	InstrumentID   string
	Symbol         string
	ShareClassFIGI string
	CompositeFIGI  string
	Name           string
}

// PinInstrument stores a manual identity. A current row for the same ticker
// or FIGI is superseded and kept. The new rows use source manual.
func PinInstrument(ctx context.Context, conn postgres.Query, request PinRequest) (Pinned, error) {
	symbol, err := canonicalTicker(request.Symbol)
	if err != nil {
		return Pinned{}, fmt.Errorf("pin: %w", err)
	}
	share := strings.ToUpper(strings.TrimSpace(request.ShareClassFIGI))
	composite := strings.ToUpper(strings.TrimSpace(request.CompositeFIGI))
	name := strings.TrimSpace(request.Name)
	if !ValidFIGI(share) {
		return Pinned{}, fmt.Errorf("pin %s: %w", symbol, ErrShareClassFIGI)
	}
	if !ValidFIGI(composite) {
		return Pinned{}, fmt.Errorf("pin %s: %w", symbol, ErrCompositeFIGI)
	}
	if share == composite {
		return Pinned{}, fmt.Errorf("pin %s: %w", symbol, ErrSameFIGI)
	}
	begin, ok := conn.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return pin(ctx, conn, symbol, share, composite, name)
	}
	var pinned Pinned
	err = pgx.BeginFunc(ctx, begin, func(tx pgx.Tx) error {
		var err error
		pinned, err = pin(ctx, tx, symbol, share, composite, name)
		return err
	})
	return pinned, err
}

func pin(ctx context.Context, conn postgres.Query, symbol, share, composite, name string) (Pinned, error) {
	stored := storedTicker(symbol)
	spellings := tickerSpellings(symbol)
	tickerID, err := tickerOwner(ctx, conn, symbol, spellings)
	if err != nil {
		return Pinned{}, err
	}
	figiID, err := currentInstrument(ctx, conn, "figi_share_class", "", share)
	if err != nil {
		return Pinned{}, err
	}
	if tickerID != "" && figiID != "" && tickerID != figiID {
		return Pinned{}, &PinConflictError{Symbol: symbol}
	}
	instrumentID := tickerID
	if instrumentID == "" {
		instrumentID = figiID
	}
	if instrumentID == "" {
		instrumentID, err = NewID(time.Now())
		if err != nil {
			return Pinned{}, err
		}
		_, err = conn.Exec(ctx, `
			INSERT INTO instrument (id, name, kind, created_at, created_by)
			VALUES ($1, $2, 'equity', now(), 'manual')`, instrumentID, name)
		if err != nil {
			return Pinned{}, fmt.Errorf("pin %s: %w", symbol, err)
		}
	} else if name != "" {
		_, err = conn.Exec(ctx, `
			UPDATE instrument SET name = $2 WHERE id = $1 AND (name IS NULL OR name = '')`,
			instrumentID, name)
		if err != nil {
			return Pinned{}, fmt.Errorf("pin %s: %w", symbol, err)
		}
	}
	_, err = conn.Exec(ctx, `
		UPDATE instrument_identifier
		   SET superseded_at = now()
		 WHERE instrument_id = $1
		   AND superseded_at IS NULL
		   AND scheme IN ('figi_share_class', 'figi_composite')`, instrumentID)
	if err != nil {
		return Pinned{}, fmt.Errorf("pin %s: %w", symbol, err)
	}
	if err = writePinnedTicker(ctx, conn, instrumentID, stored, spellings); err != nil {
		return Pinned{}, fmt.Errorf("pin %s: %w", symbol, err)
	}
	rows := []struct{ scheme, namespace, value string }{
		{"figi_share_class", "", share},
		{"figi_composite", "", composite},
	}
	for _, row := range rows {
		_, err = conn.Exec(ctx, `
			INSERT INTO instrument_identifier (
				instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
			VALUES ($1, $2, $3, $4, CURRENT_DATE, 'manual', now())`,
			instrumentID, row.scheme, row.namespace, row.value)
		if err != nil {
			return Pinned{}, fmt.Errorf("pin %s: %w", symbol, err)
		}
	}
	var storedName string
	err = conn.QueryRow(ctx, `SELECT COALESCE(name, '') FROM instrument WHERE id = $1`, instrumentID).Scan(&storedName)
	if err != nil {
		return Pinned{}, fmt.Errorf("pin %s: %w", symbol, err)
	}
	return Pinned{
		InstrumentID: instrumentID, Symbol: symbol,
		ShareClassFIGI: share, CompositeFIGI: composite, Name: storedName,
	}, nil
}

// tickerOwner is the instrument that already has one spelling of symbol.
// Two instruments, or a spelling on a different instrument from the FIGI,
// is a conflict. Nothing is written in that case.
func tickerOwner(ctx context.Context, conn postgres.Query, display string, spellings []string) (string, error) {
	var owner string
	for _, spelling := range spellings {
		id, err := currentInstrument(ctx, conn, "ticker", "US", spelling)
		if err != nil {
			return "", err
		}
		if id == "" {
			continue
		}
		if owner == "" {
			owner = id
			continue
		}
		if owner != id {
			return "", &PinConflictError{Symbol: display}
		}
	}
	return owner, nil
}

// writePinnedTicker stores the folded ticker. A row that already has that
// value and covers today stays, so days before the pin keep that window.
// Any other spelling on this instrument is closed at today when it covers
// the past, and dropped when it starts today. Another instrument is not
// touched: that case was refused before this write.
func writePinnedTicker(ctx context.Context, conn postgres.Query, instrumentID, stored string, spellings []string) error {
	var covers bool
	err := conn.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM instrument_identifier
			 WHERE instrument_id = $1 AND scheme = 'ticker' AND namespace = 'US'
			   AND superseded_at IS NULL AND value = $2
			   AND valid_from <= CURRENT_DATE
			   AND (valid_to IS NULL OR CURRENT_DATE < valid_to)
		)`, instrumentID, stored).Scan(&covers)
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx, `
		UPDATE instrument_identifier
		   SET valid_to = CURRENT_DATE
		 WHERE instrument_id = $1 AND scheme = 'ticker' AND namespace = 'US'
		   AND superseded_at IS NULL AND value = ANY($2)
		   AND ($3::boolean = false OR value <> $4)
		   AND valid_from < CURRENT_DATE
		   AND (valid_to IS NULL OR CURRENT_DATE < valid_to)`,
		instrumentID, spellings, covers, stored)
	if err != nil {
		return err
	}
	_, err = conn.Exec(ctx, `
		UPDATE instrument_identifier
		   SET superseded_at = now()
		 WHERE instrument_id = $1 AND scheme = 'ticker' AND namespace = 'US'
		   AND superseded_at IS NULL AND value = ANY($2)
		   AND ($3::boolean = false OR value <> $4)
		   AND valid_from >= CURRENT_DATE`,
		instrumentID, spellings, covers, stored)
	if err != nil {
		return err
	}
	if covers {
		return nil
	}
	_, err = conn.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ($1, 'ticker', 'US', $2, CURRENT_DATE, 'manual', now())`,
		instrumentID, stored)
	return err
}

func currentInstrument(ctx context.Context, conn postgres.Query, scheme, namespace, value string) (string, error) {
	rows, err := conn.Query(ctx, `
		SELECT DISTINCT instrument_id
		  FROM instrument_identifier
		 WHERE scheme = $1 AND namespace = $2 AND value = $3
		   AND superseded_at IS NULL
		   AND valid_from <= CURRENT_DATE
		   AND (valid_to IS NULL OR CURRENT_DATE < valid_to)`, scheme, namespace, value)
	if err != nil {
		return "", fmt.Errorf("pin: %w", err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return "", fmt.Errorf("pin: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return "", fmt.Errorf("pin: %w", err)
	}
	if len(ids) > 1 {
		return "", fmt.Errorf("pin %s: %s is on %s", value, scheme, strings.Join(ids, ", "))
	}
	if len(ids) == 0 {
		return "", nil
	}
	return ids[0], nil
}

// ManualIdentity is the current manual pin for ticker, if there is one.
type ManualIdentity struct {
	InstrumentID   string
	Symbol         string
	ShareClassFIGI string
	CompositeFIGI  string
	Name           string
}

// LookupManual reads the current manual ticker. found is false when the
// ticker has no manual pin. A manual pin that has no current share-class
// or composite FIGI is an error.
func LookupManual(ctx context.Context, conn postgres.Query, ticker string) (ManualIdentity, bool, error) {
	symbol, err := canonicalTicker(ticker)
	if err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin: %w", err)
	}
	rows, err := conn.Query(ctx, `
		SELECT d.instrument_id, d.value, COALESCE(i.name, '')
		  FROM instrument_identifier d
		  JOIN instrument i ON i.id = d.instrument_id
		 WHERE d.scheme = 'ticker' AND d.namespace = 'US' AND d.value = ANY($1)
		   AND d.source = 'manual' AND d.superseded_at IS NULL
		   AND d.valid_from <= CURRENT_DATE
		   AND (d.valid_to IS NULL OR CURRENT_DATE < d.valid_to)`, tickerSpellings(symbol))
	if err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", symbol, err)
	}
	defer rows.Close()
	var matches []ManualIdentity
	for rows.Next() {
		var identity ManualIdentity
		if err = rows.Scan(&identity.InstrumentID, &identity.Symbol, &identity.Name); err != nil {
			return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", symbol, err)
		}
		matches = append(matches, identity)
	}
	if err = rows.Err(); err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", symbol, err)
	}
	if len(matches) == 0 {
		return ManualIdentity{}, false, nil
	}
	if len(matches) > 1 {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: more than one manual ticker", symbol)
	}
	identity := matches[0]
	// The row is the folded name. Callers show the dash form they asked for.
	identity.Symbol = symbol
	err = conn.QueryRow(ctx, `
		SELECT value FROM instrument_identifier
		 WHERE instrument_id = $1 AND scheme = 'figi_share_class' AND namespace = ''
		   AND source = 'manual' AND superseded_at IS NULL`, identity.InstrumentID).Scan(&identity.ShareClassFIGI)
	if err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: share class: %w", symbol, err)
	}
	err = conn.QueryRow(ctx, `
		SELECT value FROM instrument_identifier
		 WHERE instrument_id = $1 AND scheme = 'figi_composite' AND namespace = ''
		   AND source = 'manual' AND superseded_at IS NULL`, identity.InstrumentID).Scan(&identity.CompositeFIGI)
	if err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: composite: %w", symbol, err)
	}
	return identity, true, nil
}

// LookupManualForListing is the manual pin on the instrument that holds
// isin, when that instrument has a listing covering today. The listing is
// how a holding given by ISIN reaches the pin. found is false when the
// ISIN is not one this process stores, when it has no listing covering
// today, or when that listing's instrument has no manual pin. Two
// instruments, or two manual tickers, is an error and nothing is chosen.
func LookupManualForListing(ctx context.Context, conn postgres.Query, isin string) (ManualIdentity, bool, error) {
	normalized, err := NormalizeISIN(isin)
	if err != nil {
		return ManualIdentity{}, false, nil
	}
	rows, err := conn.Query(ctx, `
		SELECT i.id
		  FROM instrument i
		 WHERE i.isin = $1
		   AND EXISTS (
				SELECT 1 FROM listing l
				 WHERE l.instrument_id = i.id
				   AND l.valid_from <= CURRENT_DATE
				   AND (l.valid_to IS NULL OR CURRENT_DATE < l.valid_to)
		   )
		   AND EXISTS (
				SELECT 1 FROM instrument_identifier d
				 WHERE d.instrument_id = i.id
				   AND d.scheme = 'ticker' AND d.namespace = 'US'
				   AND d.source = 'manual' AND d.superseded_at IS NULL
				   AND d.valid_from <= CURRENT_DATE
				   AND (d.valid_to IS NULL OR CURRENT_DATE < d.valid_to)
		   )`, normalized)
	if err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", normalized, err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err = rows.Scan(&id); err != nil {
			return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", normalized, err)
		}
		ids = append(ids, id)
	}
	if err = rows.Err(); err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", normalized, err)
	}
	if len(ids) == 0 {
		return ManualIdentity{}, false, nil
	}
	if len(ids) > 1 {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: more than one instrument", normalized)
	}
	tickerRows, err := conn.Query(ctx, `
		SELECT value FROM instrument_identifier
		 WHERE instrument_id = $1 AND scheme = 'ticker' AND namespace = 'US'
		   AND source = 'manual' AND superseded_at IS NULL
		   AND valid_from <= CURRENT_DATE
		   AND (valid_to IS NULL OR CURRENT_DATE < valid_to)`, ids[0])
	if err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", normalized, err)
	}
	defer tickerRows.Close()
	var tickers []string
	for tickerRows.Next() {
		var value string
		if err = tickerRows.Scan(&value); err != nil {
			return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", normalized, err)
		}
		tickers = append(tickers, value)
	}
	if err = tickerRows.Err(); err != nil {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: %w", normalized, err)
	}
	if len(tickers) != 1 {
		return ManualIdentity{}, false, fmt.Errorf("pin %s: %d manual tickers", normalized, len(tickers))
	}
	return LookupManual(ctx, conn, tickers[0])
}
