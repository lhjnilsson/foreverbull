package repository

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/calendar"
)

// LoadXNYSCalendar replaces the XNYS rows in trading_calendar_date with the
// embedded schedule. The broker calls it at startup. A fresh database then
// has a session for every XNYS trading day the schedule names, with that
// day's open and close. Another calendar code is left as it is. A schedule
// that fails validation is not written, and the rows already stored stay.
func LoadXNYSCalendar(ctx context.Context, pool *pgxpool.Pool) error {
	sessions, err := calendar.XNYSSessions()
	if err != nil {
		return err
	}
	return (&Calendar{Conn: pool}).ReplaceCalendar(ctx, calendar.XNYS, sessions)
}

// ReplaceCalendar stores sessions as the whole set for code. The delete and
// the insert are one transaction, so a failed insert leaves the previous
// rows in place. An empty or invalid set is refused before that transaction.
func (db *Calendar) ReplaceCalendar(ctx context.Context, code string, sessions []calendar.Session) error {
	if err := validateSessions(code, sessions); err != nil {
		return err
	}
	conn, ok := db.Conn.(txBeginner)
	if !ok {
		return ErrNoTransaction
	}
	return pgx.BeginFunc(ctx, conn, func(tx pgx.Tx) error {
		// Two brokers starting together both replace this code. The lock
		// is held until the transaction ends, so the second replace waits
		// its turn on the primary key. hashtext can collide, which only
		// makes two codes wait for each other.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtext('trading_calendar_date:' || $1))`, code); err != nil {
			return fmt.Errorf("lock %s calendar: %w", code, err)
		}
		if _, err := tx.Exec(ctx, `SELECT set_config('TimeZone', 'UTC', true)`); err != nil {
			return fmt.Errorf("set timezone: %w", err)
		}
		if _, err := tx.Exec(ctx, `DELETE FROM trading_calendar_date WHERE code = $1`, code); err != nil {
			return fmt.Errorf("delete %s calendar: %w", code, err)
		}
		stored, err := tx.CopyFrom(ctx,
			pgx.Identifier{"trading_calendar_date"},
			[]string{"code", "date", "open", "close"},
			pgx.CopyFromSlice(len(sessions), func(i int) ([]any, error) {
				session := sessions[i]
				return []any{code, session.Date, session.Open.UTC(), session.Close.UTC()}, nil
			}),
		)
		if err != nil {
			return fmt.Errorf("store %s calendar: %w", code, err)
		}
		if stored != int64(len(sessions)) {
			return fmt.Errorf("stored %d %s sessions, expected %d", stored, code, len(sessions))
		}
		return nil
	})
}

func validateSessions(code string, sessions []calendar.Session) error {
	if !validCalendarCode(code) {
		return errors.New("calendar code cannot be stored")
	}
	if len(sessions) == 0 {
		return fmt.Errorf("calendar %s has no sessions", code)
	}
	var prev time.Time
	for _, session := range sessions {
		day := civilUTC(session.Date)
		if !session.Date.Equal(day) {
			return fmt.Errorf("calendar %s session %s is not a UTC date", code, day.Format(time.DateOnly))
		}
		if !session.Open.Before(session.Close) {
			return fmt.Errorf("calendar %s session %s close is not after the open", code, day.Format(time.DateOnly))
		}
		if !prev.IsZero() && !day.After(prev) {
			return fmt.Errorf("calendar %s sessions are not in date order at %s", code, day.Format(time.DateOnly))
		}
		prev = day
	}
	return nil
}

func validCalendarCode(code string) bool {
	if code == "" || len(code) > 8 {
		return false
	}
	for _, r := range code {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return false
		}
	}
	return true
}

func civilUTC(t time.Time) time.Time {
	year, month, day := t.UTC().Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
