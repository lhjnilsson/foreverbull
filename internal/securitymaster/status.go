package securitymaster

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
)

func recordStatus(ctx context.Context, conn postgres.Query, isin, status, detail string) error {
	_, err := conn.Exec(ctx, `
		INSERT INTO isin_map_status (isin, status, detail, recorded_at)
		VALUES ($1, $2, $3, now())
		ON CONFLICT (isin) DO UPDATE
		   SET status = EXCLUDED.status, detail = EXCLUDED.detail, recorded_at = now()`,
		isin, status, detail)
	return err
}

// RefuseUnusable refuses create when an ISIN in this universe, or its
// benchmark, has no usable mapping. ISINs that are not listed are ignored.
// A missing status row is not a refusal: create may resolve it itself.
func RefuseUnusable(ctx context.Context, conn postgres.Query, name string, isins []string) error {
	if len(isins) == 0 || conn == nil {
		return nil
	}
	var bad, waiting []string
	for _, isin := range isins {
		isin = strings.ToUpper(strings.TrimSpace(isin))
		if isin == "" {
			continue
		}
		var status string
		err := conn.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin = $1`, isin).Scan(&status)
		if errors.Is(err, pgx.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		switch status {
		case "invalid", "duplicate_figi":
			bad = append(bad, isin)
		case "pending", "failed":
			waiting = append(waiting, isin)
		}
	}
	if len(bad) > 0 {
		return errors.New(usercopy.MappingUnusable(name, bad))
	}
	if len(waiting) > 0 {
		return errors.New(usercopy.MappingUnchecked(name, waiting))
	}
	return nil
}

// ResolveForCreate writes FIGI rows for isins that create just resolved.
// It records each status. A failed or unusable ISIN is returned as the
// create refusal.
func ResolveForCreate(ctx context.Context, conn postgres.Query, mapper ISINMapper, name string, isins []string) error {
	if mapper == nil {
		return errors.New("isin mapper is missing")
	}
	if len(isins) == 0 {
		return nil
	}
	for _, isin := range isins {
		isin = strings.ToUpper(strings.TrimSpace(isin))
		if isin == "" {
			continue
		}
		var status string
		err := conn.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin = $1`, isin).Scan(&status)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if err == nil && (status == "invalid" || status == "duplicate_figi") {
			continue
		}
		if !ValidISIN(isin) {
			if err = recordStatus(ctx, conn, isin, "invalid", "isin"); err != nil {
				return err
			}
			continue
		}
		hit, err := mapper.MapISIN(ctx, isin)
		switch {
		case err == nil:
			store, storeErr := compositeAllowed(ctx, conn, isin)
			if storeErr != nil {
				return storeErr
			}
			if werr := writeFIGI(ctx, conn, isin, hit, store); werr != nil {
				if isDuplicateFIGI(werr) {
					if err = recordStatus(ctx, conn, isin, "duplicate_figi", werr.Error()); err != nil {
						return err
					}
					continue
				}
				if errors.Is(werr, ErrInstrumentNotStored) {
					return errors.New(usercopy.InstrumentNotStored(name, isin))
				}
				return werr
			}
			if err = recordStatus(ctx, conn, isin, "ok", ""); err != nil {
				return err
			}
		case errors.Is(err, ErrUnmatched):
			if err = recordStatus(ctx, conn, isin, "no_match", ""); err != nil {
				return err
			}
		case errors.Is(err, ErrAmbiguous):
			if err = recordStatus(ctx, conn, isin, "ambiguous", ""); err != nil {
				return err
			}
		case errors.Is(err, ErrKeyRejected):
			return err
		default:
			if err = recordStatus(ctx, conn, isin, "failed", err.Error()); err != nil {
				return err
			}
		}
	}
	return RefuseUnusable(ctx, conn, name, isins)
}

func compositeAllowed(ctx context.Context, conn postgres.Query, isin string) (bool, error) {
	rows, err := conn.Query(ctx, `
		SELECT COALESCE(l.mic, '')
		  FROM listing l
		  JOIN instrument i ON i.id = l.instrument_id
		 WHERE i.isin = $1 AND l.valid_to IS NULL`, isin)
	if err != nil {
		return false, err
	}
	defer rows.Close()
	var saw bool
	for rows.Next() {
		var mic string
		if err = rows.Scan(&mic); err != nil {
			return false, err
		}
		saw = true
		country, ok := MicCountry(mic)
		if ok && country != "US" {
			return false, nil
		}
	}
	if err = rows.Err(); err != nil {
		return false, err
	}
	if !saw {
		return true, nil
	}
	return true, nil
}
