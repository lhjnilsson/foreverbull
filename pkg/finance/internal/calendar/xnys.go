package calendar

import (
	"bufio"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "embed"
	// The broker image may have no zoneinfo. The embedded database is what
	// makes America/New_York load.
	_ "time/tzdata"
)

const (
	// XNYS is the only calendar the broker loads. Paper trading and the
	// strategy clock both read it from trading_calendar_date.
	XNYS = "XNYS"

	// The schedule is exchange-calendars 4.11, the version Zipline uses,
	// from its first session through 2035-12-31. Every open is 09:30
	// America/New_York. A close is 16:00, or the time in xnys_early.txt.
	// A holiday or an early close that the files do not name is not filled
	// in. The counts are the lock: a short file fails the load.
	xnysSessionCount = 11577
	xnysHolidayCount = 423
	xnysEarlyCount   = 98

	maxHolidayLines = 20000
	maxEarlyLines   = 1000
	xnysDayCap      = 20000
)

// Session is one XNYS trading day. Date is midnight UTC on the session
// date. Open and Close are absolute instants.
type Session struct {
	Date  time.Time
	Open  time.Time
	Close time.Time
}

//go:embed xnys_holidays.txt
var xnysHolidaysTxt string

//go:embed xnys_early.txt
var xnysEarlyTxt string

type clock struct {
	hour int
	min  int
}

// XNYSSessions is every XNYS session in the embedded schedule, in date
// order. A holiday, a weekend, or a day past the last session is absent.
// A bad line, a short file, or a session whose close is not after its open
// fails the whole schedule. Nothing is skipped.
func XNYSSessions() ([]Session, error) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		return nil, fmt.Errorf("XNYS time zone: %w", err)
	}
	holidays, err := parseHolidays(xnysHolidaysTxt)
	if err != nil {
		return nil, err
	}
	early, err := parseEarly(xnysEarlyTxt, holidays)
	if err != nil {
		return nil, err
	}
	return buildSessions(holidays, early, ny)
}

func xnysFirstDay() time.Time {
	return time.Date(1990, time.January, 2, 0, 0, 0, 0, time.UTC)
}

func xnysLastDay() time.Time {
	return time.Date(2035, time.December, 31, 0, 0, 0, 0, time.UTC)
}

func parseHolidays(text string) (map[string]struct{}, error) {
	lines, err := scanLines(text, maxHolidayLines, "holiday")
	if err != nil {
		return nil, err
	}
	holidays := make(map[string]struct{}, len(lines))
	var prev time.Time
	first, last := xnysFirstDay(), xnysLastDay()
	for i, line := range lines {
		day, err := parseCivil(line)
		if err != nil {
			return nil, fmt.Errorf("XNYS holiday list line %d is not a date", i+1)
		}
		if !prev.IsZero() && !day.After(prev) {
			return nil, fmt.Errorf("XNYS holiday list line %d: %s is out of order", i+1, line)
		}
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			return nil, fmt.Errorf("XNYS holiday list line %d: %s is a weekend", i+1, line)
		}
		if day.Before(first) || day.After(last) {
			return nil, fmt.Errorf("XNYS holiday list line %d: %s is outside %s through %s",
				i+1, line, first.Format(time.DateOnly), last.Format(time.DateOnly))
		}
		holidays[line] = struct{}{}
		prev = day
	}
	if len(holidays) != xnysHolidayCount {
		return nil, fmt.Errorf("XNYS holiday list has %d dates, expected %d", len(holidays), xnysHolidayCount)
	}
	return holidays, nil
}

func parseEarly(text string, holidays map[string]struct{}) (map[string]clock, error) {
	lines, err := scanLines(text, maxEarlyLines, "early close")
	if err != nil {
		return nil, err
	}
	early := make(map[string]clock, len(lines))
	var prev time.Time
	first, last := xnysFirstDay(), xnysLastDay()
	for i, line := range lines {
		day, at, err := parseEarlyLine(line)
		if err != nil {
			return nil, fmt.Errorf("XNYS early close list line %d is not a date and a time", i+1)
		}
		if !prev.IsZero() && !day.After(prev) {
			return nil, fmt.Errorf("XNYS early close list line %d: %s is out of order", i+1, day.Format(time.DateOnly))
		}
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			return nil, fmt.Errorf("XNYS early close list line %d: %s is a weekend", i+1, day.Format(time.DateOnly))
		}
		if day.Before(first) || day.After(last) {
			return nil, fmt.Errorf("XNYS early close list line %d: %s is outside %s through %s",
				i+1, day.Format(time.DateOnly), first.Format(time.DateOnly), last.Format(time.DateOnly))
		}
		key := day.Format(time.DateOnly)
		if _, closed := holidays[key]; closed {
			return nil, fmt.Errorf("XNYS early close list line %d: %s is a holiday", i+1, key)
		}
		if !at.afterOpen() {
			return nil, fmt.Errorf("XNYS early close list line %d: %s closes at %02d:%02d", i+1, key, at.hour, at.min)
		}
		early[key] = at
		prev = day
	}
	if len(early) != xnysEarlyCount {
		return nil, fmt.Errorf("XNYS early close list has %d dates, expected %d", len(early), xnysEarlyCount)
	}
	return early, nil
}

func parseEarlyLine(line string) (time.Time, clock, error) {
	datePart, timePart, ok := strings.Cut(line, " ")
	if !ok || strings.Contains(timePart, " ") {
		return time.Time{}, clock{}, errors.New("not a date and a time")
	}
	day, err := parseCivil(datePart)
	if err != nil {
		return time.Time{}, clock{}, err
	}
	parsed, err := time.Parse("15:04", timePart)
	if err != nil || parsed.Format("15:04") != timePart {
		return time.Time{}, clock{}, errors.New("not a time")
	}
	return day, clock{hour: parsed.Hour(), min: parsed.Minute()}, nil
}

// afterOpen is a close after the 09:30 open and before the 16:00 regular
// close. 16:00 is not an early close, and it is not stored as one.
func (c clock) afterOpen() bool {
	minutes := c.hour*60 + c.min
	return minutes > 9*60+30 && minutes < 16*60
}

func buildSessions(holidays map[string]struct{}, early map[string]clock, ny *time.Location) ([]Session, error) {
	first, last := xnysFirstDay(), xnysLastDay()
	sessions := make([]Session, 0, xnysSessionCount)
	used := make(map[string]struct{}, len(early))
	days := 0
	for day := first; !day.After(last); day = day.AddDate(0, 0, 1) {
		days++
		if days > xnysDayCap {
			return nil, fmt.Errorf("XNYS calendar is longer than %d days", xnysDayCap)
		}
		if day.Weekday() == time.Saturday || day.Weekday() == time.Sunday {
			continue
		}
		key := day.Format(time.DateOnly)
		if _, closed := holidays[key]; closed {
			continue
		}
		session, err := sessionAt(day, early, ny)
		if err != nil {
			return nil, err
		}
		if _, ok := early[key]; ok {
			used[key] = struct{}{}
		}
		sessions = append(sessions, session)
	}
	for key := range early {
		if _, ok := used[key]; !ok {
			return nil, fmt.Errorf("XNYS early close %s is not a session", key)
		}
	}
	if len(sessions) != xnysSessionCount {
		return nil, fmt.Errorf("XNYS calendar has %d sessions, expected %d", len(sessions), xnysSessionCount)
	}
	if !sessions[0].Date.Equal(first) || !sessions[len(sessions)-1].Date.Equal(last) {
		return nil, fmt.Errorf("XNYS calendar runs from %s to %s, expected %s to %s",
			sessions[0].Date.Format(time.DateOnly), sessions[len(sessions)-1].Date.Format(time.DateOnly),
			first.Format(time.DateOnly), last.Format(time.DateOnly))
	}
	return sessions, nil
}

func sessionAt(day time.Time, early map[string]clock, ny *time.Location) (Session, error) {
	key := day.Format(time.DateOnly)
	hour, min := 16, 0
	if at, ok := early[key]; ok {
		hour, min = at.hour, at.min
	}
	open := time.Date(day.Year(), day.Month(), day.Day(), 9, 30, 0, 0, ny)
	closeAt := time.Date(day.Year(), day.Month(), day.Day(), hour, min, 0, 0, ny)
	if !open.Before(closeAt) {
		return Session{}, fmt.Errorf("XNYS %s close is not after the open", key)
	}
	if !sameCivil(open, day, ny) || !sameCivil(closeAt, day, ny) {
		return Session{}, fmt.Errorf("XNYS %s open or close is not on that session date", key)
	}
	return Session{Date: day, Open: open.UTC(), Close: closeAt.UTC()}, nil
}

func sameCivil(instant, day time.Time, ny *time.Location) bool {
	year, month, date := instant.In(ny).Date()
	return year == day.Year() && month == day.Month() && date == day.Day()
}

func scanLines(text string, max int, what string) ([]string, error) {
	scanner := bufio.NewScanner(strings.NewReader(text))
	lines := make([]string, 0, 512)
	for scanner.Scan() {
		if len(lines) == max {
			return nil, fmt.Errorf("XNYS %s list is longer than %d lines", what, max)
		}
		line := scanner.Text()
		if line == "" || line != strings.TrimSpace(line) {
			return nil, fmt.Errorf("XNYS %s list line %d is empty", what, len(lines)+1)
		}
		lines = append(lines, line)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("XNYS %s list: %w", what, err)
	}
	if len(lines) == 0 {
		return nil, fmt.Errorf("XNYS %s list is empty", what)
	}
	return lines, nil
}

func parseCivil(raw string) (time.Time, error) {
	parsed, err := time.Parse(time.DateOnly, raw)
	if err != nil || parsed.Format(time.DateOnly) != raw {
		return time.Time{}, errors.New("not a date")
	}
	return parsed, nil
}
