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

// SaveEquity inserts an instrument with a new opaque id, or keeps the id of
// the ISIN that is already stored. The ISIN is also an identifier. id is not
// the ISIN on a new row.
func SaveEquity(ctx context.Context, conn postgres.Query, isin, name, source string) (string, error) {
	var err error
	isin, err = NormalizeISIN(isin)
	if err != nil {
		return "", err
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return "", errors.New("instrument source is missing")
	}
	id, err := NewID(time.Now())
	if err != nil {
		return "", err
	}
	begin, ok := conn.(txBeginner)
	if !ok {
		return "", errors.New("instrument store: connection cannot begin a transaction")
	}
	tx, err := begin.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("instrument store: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit

	var stored string
	err = tx.QueryRow(ctx, `
		INSERT INTO instrument (id, isin, name, kind, created_at, created_by)
		VALUES ($1, $2, $3, 'equity', now(), $4)
		ON CONFLICT (isin) DO UPDATE
		SET name = COALESCE(NULLIF(EXCLUDED.name, ''), instrument.name)
		RETURNING id`,
		id, isin, name, source).Scan(&stored)
	if err != nil {
		return "", fmt.Errorf("instrument store: %w", err)
	}
	if err = ensureISIN(ctx, tx, stored, isin, source); err != nil {
		return "", err
	}
	if err = tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("instrument store: %w", err)
	}
	return stored, nil
}

func ensureISIN(ctx context.Context, tx pgx.Tx, id, isin, source string) error {
	var n int
	err := tx.QueryRow(ctx, `
		SELECT count(*) FROM instrument_identifier
		 WHERE instrument_id = $1 AND scheme = 'isin' AND namespace = ''
		   AND superseded_at IS NULL`, id).Scan(&n)
	if err != nil {
		return fmt.Errorf("instrument identifier: %w", err)
	}
	if n > 0 {
		return nil
	}
	_, err = tx.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, recorded_at)
		VALUES ($1, 'isin', '', $2, CURRENT_DATE, $3, now())`,
		id, isin, source)
	if err != nil {
		return fmt.Errorf("instrument identifier: %w", err)
	}
	return nil
}

// ByISIN reads the instrument whose current isin identifier is isin.
func ByISIN(ctx context.Context, conn postgres.Query, isin string) (id, name string, err error) {
	isin = strings.TrimSpace(isin)
	if isin == "" {
		return "", "", errors.New("missing ISIN")
	}
	rows, err := conn.Query(ctx, `
		SELECT i.id, i.name
		  FROM instrument_identifier d
		  JOIN instrument i ON i.id = d.instrument_id
		 WHERE d.scheme = 'isin' AND d.namespace = '' AND d.value = $1
		   AND d.superseded_at IS NULL
		   AND d.valid_from <= CURRENT_DATE
		   AND (d.valid_to IS NULL OR CURRENT_DATE < d.valid_to)`, isin)
	if err != nil {
		return "", "", fmt.Errorf("instrument: %w", err)
	}
	defer rows.Close()
	var foundID, foundName string
	count := 0
	for rows.Next() {
		var name *string
		if err = rows.Scan(&foundID, &name); err != nil {
			return "", "", fmt.Errorf("instrument: %w", err)
		}
		if name != nil {
			foundName = *name
		}
		count++
	}
	if err = rows.Err(); err != nil {
		return "", "", fmt.Errorf("instrument: %w", err)
	}
	if count == 0 {
		return "", "", pgx.ErrNoRows
	}
	if count > 1 {
		return "", "", fmt.Errorf("instrument %s has more than one current isin identifier", isin)
	}
	return foundID, foundName, nil
}

// SyncUSTickers makes the open US ticker identifiers match asset_symbol for
// one instrument. Rows already superseded stay. A manual identifier is not
// changed.
func SyncUSTickers(ctx context.Context, conn postgres.Query, instrumentID, source string) error {
	instrumentID = strings.TrimSpace(instrumentID)
	if instrumentID == "" {
		return errors.New("ticker sync: instrument id is missing")
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return errors.New("ticker sync: source is missing")
	}
	_, err := conn.Exec(ctx, `
		UPDATE instrument_identifier
		   SET superseded_at = now()
		 WHERE instrument_id = $1 AND scheme = 'ticker' AND namespace = 'US'
		   AND superseded_at IS NULL
		   AND source IN ('migration', 'ishares', 'broker')`, instrumentID)
	if err != nil {
		return fmt.Errorf("ticker sync: %w", err)
	}
	// A ticker already claimed in namespace US on overlapping dates stays on
	// the other instrument. asset_symbol still holds this row, so a later read
	// can name the clash. The identifier table does not store both.
	_, err = conn.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, valid_to, source, recorded_at)
		SELECT s.instrument_id, 'ticker', 'US', s.symbol, s.from_date, s.to_date, $2, now()
		  FROM asset_symbol s
		 WHERE s.instrument_id = $1
		   AND NOT EXISTS (
			SELECT 1 FROM instrument_identifier d
			 WHERE d.scheme = 'ticker' AND d.namespace = 'US' AND d.value = s.symbol
			   AND d.superseded_at IS NULL
			   AND daterange(d.valid_from, d.valid_to, '[)') && daterange(s.from_date, s.to_date, '[)')
		   )`, instrumentID, source)
	if err != nil {
		return fmt.Errorf("ticker sync: %w", err)
	}
	_, err = conn.Exec(ctx, `
		UPDATE instrument_identifier d
		   SET valid_from = s.min_from
		  FROM (
			SELECT instrument_id, min(from_date) AS min_from
			  FROM asset_symbol
			 WHERE instrument_id = $1
			 GROUP BY instrument_id
		  ) s
		 WHERE d.instrument_id = s.instrument_id
		   AND d.scheme = 'isin' AND d.namespace = '' AND d.superseded_at IS NULL
		   AND s.min_from < d.valid_from`, instrumentID)
	if err != nil {
		return fmt.Errorf("ticker sync: %w", err)
	}
	return nil
}

// InstrumentIDByISIN is the stored id, whether it is still the legacy ISIN
// or a newer opaque id.
func InstrumentIDByISIN(ctx context.Context, conn postgres.Query, isin string) (string, error) {
	var id string
	err := conn.QueryRow(ctx, `SELECT id FROM instrument WHERE isin = $1`, strings.TrimSpace(isin)).Scan(&id)
	if err != nil {
		return "", err
	}
	return id, nil
}
