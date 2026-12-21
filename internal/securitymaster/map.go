package securitymaster

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// ErrUnmatched is an ISIN OpenFIGI did not resolve for exchCode US.
var ErrUnmatched = errors.New("unmatched ISIN")

// ErrInstrumentNotStored is a share class for an ISIN that has no instrument row.
// The database's no-rows text is not the error a caller shows.
var ErrInstrumentNotStored = errors.New("instrument is not stored")

// errDuplicateFIGI is a share class or composite another instrument already
// holds. insertFIGI returns it without leaving the transaction aborted.
var errDuplicateFIGI = errors.New("duplicate figi")

// ErrAmbiguous is an ISIN OpenFIGI resolved to more than one US share class.
var ErrAmbiguous = errors.New("ambiguous ISIN")

// ErrKeyRejected is a 401 or 403 from OpenFIGI. Startup stops: the key is wrong.
var ErrKeyRejected = errors.New("openfigi rejected the api key")

// ISINHit is one accepted ISIN to share-class FIGI mapping. ObservationID
// is the resolver_observation row the mapping was read from, when there is one.
type ISINHit struct {
	ShareClassFIGI string
	CompositeFIGI  string
	ObservationID  *int64
}

// ISINMapper resolves one stored ISIN. Nil is not a mapper: MapISINs
// returns an error instead of leaving those ISINs unmapped.
type ISINMapper interface {
	MapISIN(ctx context.Context, isin string) (ISINHit, error)
}

// BatchHit is one ISIN from a batched mapping.
type BatchHit struct {
	ISIN string
	Hit  ISINHit
	Err  error
}

// BatchMapper resolves many ISINs in OpenFIGI-sized requests.
// MapISINs uses it when the mapper implements it.
type BatchMapper interface {
	MapBatch(ctx context.Context, isins []string) ([]BatchHit, error)
}

// NoFIGI is the mapper a caller passes when it is not resolving ISINs.
// It fails and names the ISIN, so the pass is not skipped.
type NoFIGI struct{}

func (NoFIGI) MapISIN(_ context.Context, isin string) (ISINHit, error) {
	isin = strings.TrimSpace(isin)
	if isin == "" {
		return ISINHit{}, errors.New("isin mapper is not resolving")
	}
	return ISINHit{}, fmt.Errorf("%s: isin mapper is not resolving", isin)
}

// MapISINs asks mapper about every stored ISIN that does not already have a
// share-class FIGI. Unmatched and ambiguous ISINs are listed and not stored.
// A nil mapper is an error. Any other mapper error is collected, then one
// error names every ISIN and its cause.
func MapISINs(ctx context.Context, conn postgres.Query, mapper ISINMapper) (Report, error) {
	var report Report
	if mapper == nil {
		return report, errors.New("isin mapper is missing")
	}
	isins, err := textList(ctx, conn, `
		SELECT isin FROM instrument
		 WHERE isin IS NOT NULL AND isin <> ''
		   AND NOT EXISTS (
			SELECT 1 FROM instrument_identifier d
			 WHERE d.instrument_id = instrument.id
			   AND d.scheme = 'figi_share_class'
			   AND d.superseded_at IS NULL)
		 ORDER BY isin`)
	if err != nil {
		return report, fmt.Errorf("list ISINs: %w", err)
	}
	var preset map[string]BatchHit
	if batch, ok := mapper.(BatchMapper); ok {
		asked := make([]string, 0, len(isins))
		for _, isin := range isins {
			if ValidISIN(isin) {
				asked = append(asked, isin)
			}
		}
		hits, batchErr := batch.MapBatch(ctx, asked)
		if batchErr != nil && !errors.Is(batchErr, ErrKeyRejected) {
			return report, batchErr
		}
		preset = make(map[string]BatchHit, len(hits))
		for _, hit := range hits {
			preset[hit.ISIN] = hit
		}
		if errors.Is(batchErr, ErrKeyRejected) {
			return report, batchErr
		}
	}
	for i, isin := range isins {
		if err = ctx.Err(); err != nil {
			return report, err
		}
		if !ValidISIN(isin) {
			report.InvalidISINs = append(report.InvalidISINs, isin)
			if err = recordStatus(ctx, conn, isin, "invalid", ""); err != nil {
				return report, err
			}
			continue
		}
		var hit ISINHit
		var mapErr error
		if preset != nil {
			item, ok := preset[isin]
			if !ok {
				report.FailedISINs = append(report.FailedISINs, isin)
				if err = recordStatus(ctx, conn, isin, "failed", "not asked"); err != nil {
					return report, err
				}
				continue
			}
			hit, mapErr = item.Hit, item.Err
		} else {
			hit, mapErr = mapper.MapISIN(ctx, isin)
		}
		switch {
		case mapErr == nil:
			store, storeErr := compositeAllowed(ctx, conn, isin)
			if storeErr != nil {
				return report, storeErr
			}
			if err = writeFIGI(ctx, conn, isin, hit, store); err != nil {
				if isDuplicateFIGI(err) {
					report.DuplicateFIGIs = append(report.DuplicateFIGIs, isin)
					if err = recordStatus(ctx, conn, isin, "duplicate_figi", err.Error()); err != nil {
						return report, err
					}
					continue
				}
				return report, err
			}
			if !store {
				report.CompositeOmitted = append(report.CompositeOmitted, isin)
			}
			if err = recordStatus(ctx, conn, isin, "ok", ""); err != nil {
				return report, err
			}
		case errors.Is(mapErr, ErrUnmatched):
			report.UnmatchedISINs = append(report.UnmatchedISINs, isin)
			if err = recordStatus(ctx, conn, isin, "no_match", ""); err != nil {
				return report, err
			}
		case errors.Is(mapErr, ErrAmbiguous):
			report.AmbiguousISINs = append(report.AmbiguousISINs, isin)
			if err = recordStatus(ctx, conn, isin, "ambiguous", ""); err != nil {
				return report, err
			}
		case errors.Is(mapErr, ErrKeyRejected):
			return report, mapErr
		default:
			report.FailedISINs = append(report.FailedISINs, isin)
			report.failed = append(report.failed, isinFailure{isin: isin, err: mapErr})
			if err = recordStatus(ctx, conn, isin, "failed", mapErr.Error()); err != nil {
				return report, err
			}
			for _, rest := range isins[i+1:] {
				if ValidISIN(rest) {
					report.FailedISINs = append(report.FailedISINs, rest)
					if err = recordStatus(ctx, conn, rest, "failed", "not asked"); err != nil {
						return report, err
					}
				} else {
					report.InvalidISINs = append(report.InvalidISINs, rest)
					if err = recordStatus(ctx, conn, rest, "invalid", ""); err != nil {
						return report, err
					}
				}
			}
			return report, nil
		}
	}
	return report, nil
}

func isDuplicateFIGI(err error) bool {
	if errors.Is(err, errDuplicateFIGI) {
		return true
	}
	var pg *pgconn.PgError
	if !errors.As(err, &pg) {
		return false
	}
	if pg.Code != "23505" && pg.Code != "23P01" {
		return false
	}
	return pg.ConstraintName == "instrument_identifier_value_excl" || pg.ConstraintName == "instrument_identifier_self_excl"
}

type isinFailure struct {
	isin string
	err  error
}

func writeFIGI(ctx context.Context, conn postgres.Query, isin string, hit ISINHit, storeComposite bool) error {
	if hit.ShareClassFIGI == "" {
		return fmt.Errorf("%s: share-class FIGI is empty", isin)
	}
	var id string
	var from string
	err := conn.QueryRow(ctx, `
		SELECT i.id, COALESCE(d.valid_from, CURRENT_DATE)::text
		  FROM instrument i
		  LEFT JOIN instrument_identifier d
		    ON d.instrument_id = i.id AND d.scheme = 'isin' AND d.namespace = ''
		   AND d.superseded_at IS NULL
		 WHERE i.isin = $1`, isin).Scan(&id, &from)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return fmt.Errorf("%s: %w", isin, ErrInstrumentNotStored)
		}
		return fmt.Errorf("%s: %w", isin, err)
	}
	if err = insertFIGI(ctx, conn, id, "figi_share_class", hit.ShareClassFIGI, from, hit.ObservationID); err != nil {
		return err
	}
	if hit.CompositeFIGI == "" || !storeComposite {
		return nil
	}
	return insertFIGI(ctx, conn, id, "figi_composite", hit.CompositeFIGI, from, hit.ObservationID)
}

func insertFIGI(ctx context.Context, conn postgres.Query, id, scheme, value, from string, observation *int64) error {
	// ON CONFLICT DO NOTHING covers the exclusion constraint. Raising that
	// error aborts the surrounding transaction, and the owner lookup would
	// then fail with "current transaction is aborted".
	tag, err := conn.Exec(ctx, `
		INSERT INTO instrument_identifier (
			instrument_id, scheme, namespace, value, valid_from, source, observation_id, recorded_at)
		SELECT $1, $2, '', $3, $4::date, 'openfigi', $5, now()
		 WHERE NOT EXISTS (
			SELECT 1 FROM instrument_identifier d
			 WHERE d.instrument_id = $1 AND d.scheme = $2 AND d.namespace = ''
			   AND d.value = $3 AND d.superseded_at IS NULL)
		ON CONFLICT DO NOTHING`,
		id, scheme, value, from, observation)
	if err != nil {
		return fmt.Errorf("figi %s: %w", value, err)
	}
	if tag.RowsAffected() > 0 {
		return nil
	}
	var owner string
	err = conn.QueryRow(ctx, `
		SELECT instrument_id FROM instrument_identifier
		 WHERE scheme = $1 AND namespace = '' AND value = $2 AND superseded_at IS NULL`,
		scheme, value).Scan(&owner)
	if errors.Is(err, pgx.ErrNoRows) {
		// Self-exclusion swallowed a different FIGI of this same scheme.
		// The new value has no owner. The instrument's current row is the
		// conflict, and the refusal is duplicate_figi, not a missing row.
		var held string
		heldErr := conn.QueryRow(ctx, `
			SELECT value FROM instrument_identifier
			 WHERE instrument_id = $1 AND scheme = $2 AND namespace = ''
			   AND superseded_at IS NULL
			 LIMIT 1`, id, scheme).Scan(&held)
		if heldErr != nil {
			return fmt.Errorf("figi %s: %w", value, err)
		}
		if held != value {
			return fmt.Errorf("figi %s: %w", value, errDuplicateFIGI)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("figi %s: %w", value, err)
	}
	if owner == id {
		return nil
	}
	return fmt.Errorf("figi %s: %w", value, errDuplicateFIGI)
}
