package securitymaster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// ScreenedTicker is a file ticker the identity screen has accepted.
// ListedOn is the first trade date, and it is the start of the ticker
// identifier and the US listing. A later run of a backtest that starts
// on or after that date can name the instrument.
type ScreenedTicker struct {
	Symbol         string
	Name           string
	ShareClassFIGI string
	CompositeFIGI  string
	ListedOn       time.Time
}

// RecordScreenedTicker stores the accepted ticker, its FIGIs, and a US
// listing. A symbol that was not accepted is not stored. A ticker or FIGI
// that already belongs to another instrument is an error and nothing from
// this call is written.
// ConflictError is a ticker and a share-class FIGI that name different stocks.
type ConflictError struct {
	Symbol string
}

func (e *ConflictError) Error() string {
	if e == nil {
		return "screened ticker conflict"
	}
	return "screened ticker " + e.Symbol + " is already recorded as a different stock"
}

// RecordScreenedTickers writes every accepted ticker on conn. conn may be
// the create transaction. One failure rolls that transaction back when the
// caller does.
func RecordScreenedTickers(ctx context.Context, conn postgres.Query, items []ScreenedTicker) error {
	for _, item := range items {
		if err := recordScreenedTicker(ctx, conn, item); err != nil {
			return err
		}
	}
	return nil
}

func RecordScreenedTicker(ctx context.Context, conn postgres.Query, in ScreenedTicker) error {
	begin, ok := conn.(interface {
		Begin(context.Context) (pgx.Tx, error)
	})
	if !ok {
		return recordScreenedTicker(ctx, conn, in)
	}
	return pgx.BeginFunc(ctx, begin, func(tx pgx.Tx) error {
		return recordScreenedTicker(ctx, tx, in)
	})
}

func recordScreenedTicker(ctx context.Context, conn postgres.Query, in ScreenedTicker) error {
	symbol := storedTicker(in.Symbol)
	share := strings.ToUpper(strings.TrimSpace(in.ShareClassFIGI))
	composite := strings.ToUpper(strings.TrimSpace(in.CompositeFIGI))
	name := strings.TrimSpace(in.Name)
	if symbol == "" {
		return errors.New("screened ticker: symbol is empty")
	}
	if !figiShape.MatchString(share) {
		return fmt.Errorf("screened ticker %s: share class FIGI is not 12 letters or digits", symbol)
	}
	if !figiShape.MatchString(composite) {
		return fmt.Errorf("screened ticker %s: composite FIGI is not 12 letters or digits", symbol)
	}
	if share == composite {
		return fmt.Errorf("screened ticker %s: share class and composite FIGI are the same", symbol)
	}
	if in.ListedOn.IsZero() {
		return fmt.Errorf("screened ticker %s: listing date is missing", symbol)
	}
	listed := time.Date(in.ListedOn.UTC().Year(), in.ListedOn.UTC().Month(), in.ListedOn.UTC().Day(), 0, 0, 0, 0, time.UTC)

	tickerID, err := currentInstrument(ctx, conn, "ticker", "US", symbol)
	if err != nil {
		return err
	}
	figiID, err := currentInstrument(ctx, conn, "figi_share_class", "", share)
	if err != nil {
		return err
	}
	if tickerID != "" && figiID != "" && tickerID != figiID {
		return &ConflictError{Symbol: symbol}
	}
	instrumentID := tickerID
	if instrumentID == "" {
		instrumentID = figiID
	}
	if instrumentID == "" {
		instrumentID, err = NewID(time.Now())
		if err != nil {
			return err
		}
		if _, err = conn.Exec(ctx, `
			INSERT INTO instrument (id, name, kind, created_at, created_by)
			VALUES ($1, $2, 'equity', now(), 'openfigi')`, instrumentID, name); err != nil {
			return fmt.Errorf("screened ticker %s: %w", symbol, err)
		}
	}
	if err = ensureOpenIdentifier(ctx, conn, instrumentID, "ticker", "US", symbol, listed); err != nil {
		return err
	}
	if err = ensureOpenIdentifier(ctx, conn, instrumentID, "figi_share_class", "", share, listed); err != nil {
		return err
	}
	if err = ensureOpenIdentifier(ctx, conn, instrumentID, "figi_composite", "", composite, listed); err != nil {
		return err
	}
	return ensureUSListing(ctx, conn, instrumentID, symbol, listed)
}

func ensureOpenIdentifier(ctx context.Context, conn postgres.Query, instrumentID, scheme, namespace, value string, listed time.Time) error {
	var owner string
	var from time.Time
	err := conn.QueryRow(ctx, `
		SELECT instrument_id, valid_from
		  FROM instrument_identifier
		 WHERE scheme = $1 AND namespace = $2 AND value = $3
		   AND superseded_at IS NULL
		   AND (valid_to IS NULL OR $4::date < valid_to)
		 ORDER BY valid_from
		 LIMIT 1`, scheme, namespace, value, listed.Format("2006-01-02")).Scan(&owner, &from)
	if errors.Is(err, pgx.ErrNoRows) {
		_, err = conn.Exec(ctx, `
			INSERT INTO instrument_identifier (
				instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
			VALUES ($1, $2, $3, $4, $5::date, 'openfigi', now())`,
			instrumentID, scheme, namespace, value, listed.Format("2006-01-02"))
		if err != nil {
			return fmt.Errorf("screened ticker %s: %w", value, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("screened ticker %s: %w", value, err)
	}
	if owner != instrumentID {
		return fmt.Errorf("screened ticker %s: %s is already on %s", value, scheme, owner)
	}
	if from.After(listed) {
		_, err = conn.Exec(ctx, `
			UPDATE instrument_identifier
			   SET valid_from = $4::date
			 WHERE instrument_id = $1 AND scheme = $2 AND namespace = $3 AND value = $5
			   AND superseded_at IS NULL AND valid_from = $6`,
			instrumentID, scheme, namespace, listed.Format("2006-01-02"), value, from)
		if err != nil {
			return fmt.Errorf("screened ticker %s: %w", value, err)
		}
	}
	return nil
}

func ensureUSListing(ctx context.Context, conn postgres.Query, instrumentID, symbol string, listed time.Time) error {
	var n int
	err := conn.QueryRow(ctx, `
		SELECT count(*) FROM listing
		 WHERE instrument_id = $1 AND market = 'US' AND currency = 'USD'
		   AND valid_from <= $2::date
		   AND (valid_to IS NULL OR $2::date < valid_to)`,
		instrumentID, listed.Format("2006-01-02")).Scan(&n)
	if err != nil {
		return fmt.Errorf("screened ticker %s: %w", symbol, err)
	}
	if n > 0 {
		return nil
	}
	tag, err := conn.Exec(ctx, `
		UPDATE listing
		   SET valid_from = $2::date
		 WHERE instrument_id = $1 AND market = 'US' AND currency = 'USD'
		   AND valid_to IS NULL AND valid_from > $2::date`,
		instrumentID, listed.Format("2006-01-02"))
	if err != nil {
		return fmt.Errorf("screened ticker %s: %w", symbol, err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	_, err = conn.Exec(ctx, `
		INSERT INTO listing (instrument_id, market, currency, valid_from)
		VALUES ($1, 'US', 'USD', $2::date)`,
		instrumentID, listed.Format("2006-01-02"))
	if err != nil {
		return fmt.Errorf("screened ticker %s: %w", symbol, err)
	}
	return nil
}
