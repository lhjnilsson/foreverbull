package runner

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	commonpb "github.com/lhjnilsson/foreverbull/pkg/pb"
)

// ErrNoSession is returned when the calendar has sessions, and none of
// them is after the cursor. An empty calendar is ErrCalendarNotStored.
var ErrNoSession = errors.New("no calendar session")

// ErrCalendarNotStored is a calendar code with no rows in
// trading_calendar_date. The clock does not wait for a session that was
// never stored.
var ErrCalendarNotStored = errors.New("calendar not stored")

type calendarNotStoredError struct {
	code string
}

func (e *calendarNotStoredError) Error() string {
	if e == nil {
		return ErrCalendarNotStored.Error()
	}
	return usercopy.ScheduleCalendarNotStored(e.code)
}

func (e *calendarNotStoredError) Unwrap() error { return ErrCalendarNotStored }

// SessionClose is one trading day's close on a calendar.
type SessionClose struct {
	Date  *commonpb.Date
	Close time.Time
}

// Clock drives deployment schedules. Tests inject a fake; production uses
// CalendarClock (trading_calendar_date + wall clock).
type Clock interface {
	Now() time.Time
	NextClose(ctx context.Context, calendarCode string, after *commonpb.Date) (*SessionClose, error)
	WaitUntil(ctx context.Context, t time.Time) error
}

// CalendarClock reads session closes from trading_calendar_date and waits
// with time.Now.
type CalendarClock struct {
	conn postgres.Query
	now  func() time.Time
}

func NewCalendarClock(conn postgres.Query) *CalendarClock {
	return &CalendarClock{conn: conn, now: time.Now}
}

var _ Clock = (*CalendarClock)(nil)

func (c *CalendarClock) Now() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *CalendarClock) NextClose(ctx context.Context, calendarCode string, after *commonpb.Date) (*SessionClose, error) {
	var last any
	if after != nil {
		last = commonpb.DateToDateString(after)
	}

	var date time.Time
	var closeTime time.Time
	err := c.conn.QueryRow(ctx, `
		SELECT date, close FROM trading_calendar_date
		WHERE code = $1
		AND CASE
			WHEN $2::date IS NULL THEN close >= $3
			ELSE date > $2::date
		END
		ORDER BY date ASC
		LIMIT 1`,
		calendarCode, last, c.Now(),
	).Scan(&date, &closeTime)
	if errors.Is(err, pgx.ErrNoRows) {
		var stored int
		countErr := c.conn.QueryRow(ctx,
			`SELECT count(*) FROM trading_calendar_date WHERE code = $1`, calendarCode,
		).Scan(&stored)
		if countErr != nil {
			return nil, countErr
		}
		if stored == 0 {
			return nil, &calendarNotStoredError{code: calendarCode}
		}
		return nil, ErrNoSession
	}
	if err != nil {
		return nil, err
	}

	return &SessionClose{
		Date:  commonpb.GoTimeToDate(date),
		Close: closeTime,
	}, nil
}

func (c *CalendarClock) WaitUntil(ctx context.Context, t time.Time) error {
	d := t.Sub(c.Now())
	if d <= 0 {
		return nil
	}

	timer := time.NewTimer(d)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func dateEqual(a, b *commonpb.Date) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Year == b.Year && a.Month == b.Month && a.Day == b.Day
}

func dateAfter(a, b *commonpb.Date) bool {
	if a == nil || b == nil {
		return a != nil
	}
	if a.Year != b.Year {
		return a.Year > b.Year
	}
	if a.Month != b.Month {
		return a.Month > b.Month
	}
	return a.Day > b.Day
}
