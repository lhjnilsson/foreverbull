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

// CreateHit is an ISIN the mapper accepted. The FIGI is stored after the
// instrument row exists.
type CreateHit struct {
	ISIN string
	Hit  ISINHit
}

// FIGIConflict is an ISIN whose share class or composite belongs to
// another instrument.
type FIGIConflict struct {
	ISIN string
	Err  error
}

// PrepareCreate asks the mapper and records every status that does not
// need a FIGI row. It does not insert instruments and does not hold a
// transaction across the mapper call. A refusal is the create error.
// hits are stored once the instrument rows exist.
func PrepareCreate(ctx context.Context, conn postgres.Query, mapper ISINMapper, name string, isins []string) ([]CreateHit, error) {
	hits, err := prepareCreate(ctx, conn, mapper, isins)
	if err != nil {
		return nil, err
	}
	// A hit is about to be stored, so a previous pending or failed row
	// for that ISIN is not a refusal. Every other ISIN is checked now,
	// before an instrument row is inserted.
	if err = refuseIfUnresolved(ctx, conn, name, isins, hits); err != nil {
		return nil, err
	}
	return hits, nil
}

func refuseIfUnresolved(ctx context.Context, conn postgres.Query, name string, isins []string, hits []CreateHit) error {
	skip := make(map[string]struct{}, len(hits))
	for _, hit := range hits {
		skip[hit.ISIN] = struct{}{}
	}
	var check []string
	for _, isin := range isins {
		isin = strings.ToUpper(strings.TrimSpace(isin))
		if _, ok := skip[isin]; ok {
			continue
		}
		check = append(check, isin)
	}
	return RefuseUnusable(ctx, conn, name, check)
}

// WriteCreateFIGIs stores hits. A duplicate FIGI is listed and leaves the
// transaction usable. When nothing conflicts, the ok status is recorded
// on conn. name is the backtest in the missing-instrument sentence.
func WriteCreateFIGIs(ctx context.Context, conn postgres.Query, name string, hits []CreateHit) ([]FIGIConflict, error) {
	var conflicts []FIGIConflict
	for _, hit := range hits {
		store, storeErr := compositeAllowed(ctx, conn, hit.ISIN)
		if storeErr != nil {
			return nil, storeErr
		}
		werr := writeFIGI(ctx, conn, hit.ISIN, hit.Hit, store)
		if isDuplicateFIGI(werr) {
			conflicts = append(conflicts, FIGIConflict{ISIN: hit.ISIN, Err: werr})
			continue
		}
		if errors.Is(werr, ErrInstrumentNotStored) {
			return nil, errors.New(usercopy.InstrumentNotStored(name, hit.ISIN))
		}
		if werr != nil {
			return nil, werr
		}
	}
	if len(conflicts) > 0 {
		return conflicts, nil
	}
	for _, hit := range hits {
		if err := recordStatus(ctx, conn, hit.ISIN, "ok", ""); err != nil {
			return nil, err
		}
	}
	return nil, nil
}

// NoteCreateDuplicates records duplicate FIGI statuses on conn and
// returns the create refusal. conn is outside the instrument transaction,
// so the status stays when that transaction rolls back.
func NoteCreateDuplicates(ctx context.Context, conn postgres.Query, name string, isins []string, conflicts []FIGIConflict) error {
	for _, conflict := range conflicts {
		detail := ""
		if conflict.Err != nil {
			detail = conflict.Err.Error()
		}
		if err := recordStatus(ctx, conn, conflict.ISIN, "duplicate_figi", detail); err != nil {
			return err
		}
	}
	return RefuseUnusable(ctx, conn, name, isins)
}

func prepareCreate(ctx context.Context, conn postgres.Query, mapper ISINMapper, isins []string) ([]CreateHit, error) {
	if mapper == nil {
		return nil, errors.New("isin mapper is missing")
	}
	if len(isins) == 0 {
		return nil, nil
	}
	var hits []CreateHit
	for _, isin := range isins {
		isin = strings.ToUpper(strings.TrimSpace(isin))
		if isin == "" {
			continue
		}
		var status string
		err := conn.QueryRow(ctx, `SELECT status FROM isin_map_status WHERE isin = $1`, isin).Scan(&status)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return nil, err
		}
		if err == nil && (status == "invalid" || status == "duplicate_figi") {
			continue
		}
		if !ValidISIN(isin) {
			if err = recordStatus(ctx, conn, isin, "invalid", "isin"); err != nil {
				return nil, err
			}
			continue
		}
		hit, err := mapper.MapISIN(ctx, isin)
		switch {
		case err == nil:
			hits = append(hits, CreateHit{ISIN: isin, Hit: hit})
		case errors.Is(err, ErrUnmatched):
			if err = recordStatus(ctx, conn, isin, "no_match", ""); err != nil {
				return nil, err
			}
		case errors.Is(err, ErrAmbiguous):
			if err = recordStatus(ctx, conn, isin, "ambiguous", ""); err != nil {
				return nil, err
			}
		case errors.Is(err, ErrKeyRejected):
			return nil, err
		default:
			if err = recordStatus(ctx, conn, isin, "failed", err.Error()); err != nil {
				return nil, err
			}
		}
	}
	return hits, nil
}

// ResolveForCreate writes FIGI rows for isins that create just resolved.
// It records each status. A failed or unusable ISIN is returned as the
// create refusal. The instrument row has to exist already.
func ResolveForCreate(ctx context.Context, conn postgres.Query, mapper ISINMapper, name string, isins []string) error {
	hits, err := PrepareCreate(ctx, conn, mapper, name, isins)
	if err != nil {
		return err
	}
	conflicts, err := WriteCreateFIGIs(ctx, conn, name, hits)
	if err != nil {
		return err
	}
	if len(conflicts) == 0 {
		return nil
	}
	return NoteCreateDuplicates(ctx, conn, name, isins, conflicts)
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
