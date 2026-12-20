package calendar

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestXNYSSessions(t *testing.T) {
	t.Parallel()
	sessions, err := XNYSSessions()
	require.NoError(t, err)
	require.Len(t, sessions, 11577)

	byDate := make(map[string]Session, len(sessions))
	var prev time.Time
	for _, session := range sessions {
		key := session.Date.Format(time.DateOnly)
		_, duplicate := byDate[key]
		require.False(t, duplicate, key)
		require.True(t, session.Open.Before(session.Close), key)
		if !prev.IsZero() {
			require.True(t, session.Date.After(prev), key)
		}
		byDate[key] = session
		prev = session.Date
	}

	require.Equal(t, "1990-01-02", sessions[0].Date.Format(time.DateOnly))
	require.True(t, sessions[0].Open.Equal(time.Date(1990, time.January, 2, 14, 30, 0, 0, time.UTC)))
	require.True(t, sessions[0].Close.Equal(time.Date(1990, time.January, 2, 21, 0, 0, 0, time.UTC)))
	require.Equal(t, "2035-12-31", sessions[len(sessions)-1].Date.Format(time.DateOnly))
	require.True(t, sessions[len(sessions)-1].Close.Equal(time.Date(2035, time.December, 31, 21, 0, 0, 0, time.UTC)))

	regular := byDate["2024-03-28"]
	require.True(t, regular.Open.Equal(time.Date(2024, time.March, 28, 13, 30, 0, 0, time.UTC)))
	require.True(t, regular.Close.Equal(time.Date(2024, time.March, 28, 20, 0, 0, 0, time.UTC)))

	_, goodFriday := byDate["2024-03-29"]
	require.False(t, goodFriday)
	_, independence := byDate["2024-07-04"]
	require.False(t, independence)
	_, saturday := byDate["2024-03-30"]
	require.False(t, saturday)

	july3 := byDate["2024-07-03"]
	require.True(t, july3.Close.Equal(time.Date(2024, time.July, 3, 17, 0, 0, 0, time.UTC)))
	blackFriday := byDate["2024-11-29"]
	require.True(t, blackFriday.Close.Equal(time.Date(2024, time.November, 29, 18, 0, 0, 0, time.UTC)))
	christmasEve1990 := byDate["1990-12-24"]
	require.True(t, christmasEve1990.Close.Equal(time.Date(1990, time.December, 24, 19, 0, 0, 0, time.UTC)))
}

func TestXNYSScheduleRejectsABadLine(t *testing.T) {
	t.Parallel()
	_, err := parseHolidays("1990-02-19\n1990-02-19\n")
	require.EqualError(t, err, "XNYS holiday list line 2: 1990-02-19 is out of order")

	_, err = parseHolidays("1990-02-18\n")
	require.EqualError(t, err, "XNYS holiday list line 1: 1990-02-18 is a weekend")

	_, err = parseHolidays("not-a-date\n")
	require.EqualError(t, err, "XNYS holiday list line 1 is not a date")

	_, err = parseHolidays(" \n")
	require.EqualError(t, err, "XNYS holiday list line 1 is empty")

	_, err = parseHolidays("")
	require.EqualError(t, err, "XNYS holiday list is empty")

	_, err = parseEarly("1990-02-19 16:00\n", map[string]struct{}{})
	require.EqualError(t, err, "XNYS early close list line 1: 1990-02-19 closes at 16:00")

	_, err = parseEarly("1990-02-19 13:00\n", map[string]struct{}{"1990-02-19": {}})
	require.EqualError(t, err, "XNYS early close list line 1: 1990-02-19 is a holiday")

	_, err = parseEarly("1990-02-19\n", map[string]struct{}{})
	require.EqualError(t, err, "XNYS early close list line 1 is not a date and a time")

	tooLong := strings.Repeat("1990-02-19\n", maxHolidayLines+1)
	_, err = scanLines(tooLong, maxHolidayLines, "holiday")
	require.EqualError(t, err, "XNYS holiday list is longer than 20000 lines")
}
