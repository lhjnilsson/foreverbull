package marketdata

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Yahoo's close is already split-adjusted. GEHC 1281:1000 on 2023-01-04 and
// GEV 1253:1000 on 2024-04-02 turn a 2022-05-31 close of 48.78 into about
// 78.3. The reverse split on 2021-08-02 is 1:8. adjclose is not read.
func TestComparableCloseRestoresTheTradedPrice(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	with := geChart(t, asOf, 48.78, true)
	got, err := ComparableClose("GE", asOf, with)
	require.NoError(t, err)
	require.InDelta(t, 48.78*(1281.0/1000.0)*(1253.0/1000.0), got, 0.0001)
	require.InDelta(t, 78.3, got, 78.3*0.02)

	without := geChart(t, asOf, 48.78, false)
	plain, err := ComparableClose("GE", asOf, without)
	require.NoError(t, err)
	require.InDelta(t, 48.78, plain, 0.0001)
	require.Greater(t, abs(plain-78.3)/78.3, 0.02)
}

func TestComparableCloseBeforeTheReverseSplitAndAfterTheSpinOffs(t *testing.T) {
	t.Parallel()
	early := time.Date(2021, 7, 30, 0, 0, 0, 0, time.UTC)
	// The adjusted close is the traded price divided by every later ratio.
	factor := (1.0 / 8.0) * (1281.0 / 1000.0) * (1253.0 / 1000.0)
	traded := 104.0
	adjusted := traded / factor
	got, err := ComparableClose("GE", early, geChart(t, early, adjusted, true))
	require.NoError(t, err)
	require.InDelta(t, traded, got, 0.001)
	plain, err := ComparableClose("GE", early, geChart(t, early, adjusted, false))
	require.NoError(t, err)
	require.Greater(t, abs(plain-traded)/traded, 0.02)

	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	got, err = ComparableClose("GE", late, geChart(t, late, 170.5, true))
	require.NoError(t, err)
	require.InDelta(t, 170.5, got, 0.001)
}

// 2022-12-30 is the last XNYS session of the year. Yahoo stamps it at
// 09:30 America/New_York, which is 14:30 UTC that same day. The session
// is the one compared. A later session and a split on the as-of are not.
func TestComparableCloseMatchesTheLastSessionOfTheYear(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2022, 12, 30, 0, 0, 0, 0, time.UTC)
	dec29 := time.Date(2022, 12, 29, 9, 30, 0, 0, xnysZone).Unix()
	dec30 := time.Date(2022, 12, 30, 9, 30, 0, 0, xnysZone).Unix()
	jan3 := time.Date(2023, 1, 3, 9, 30, 0, 0, xnysZone).Unix()
	spin1 := time.Date(2023, 1, 4, 0, 0, 0, 0, time.UTC).Unix()
	spin2 := time.Date(2024, 4, 2, 0, 0, 0, 0, time.UTC).Unix()
	onDay := time.Date(2022, 12, 30, 0, 0, 0, 0, time.UTC).Unix()
	const raw = 52.20258331298828
	body := fmt.Sprintf(`{"chart":{"result":[{
		"timestamp":[%d,%d,%d],
		"indicators":{"quote":[{"close":[50,%g,99]}],"adjclose":[{"adjclose":[1,1,1]}]},
		"events":{"splits":{
			"%d":{"date":%d,"numerator":1,"denominator":8,"splitRatio":"1:8"},
			"%d":{"date":%d,"numerator":1281,"denominator":1000,"splitRatio":"1281:1000"},
			"%d":{"date":%d,"numerator":1253,"denominator":1000,"splitRatio":"1253:1000"}
		}}
	}]}}`, dec29, dec30, jan3, raw, onDay, onDay, spin1, spin1, spin2, spin2)
	got, err := ComparableClose("GE", asOf, []byte(body))
	require.NoError(t, err)
	require.InDelta(t, raw*(1281.0/1000.0)*(1253.0/1000.0), got, 1e-6)
}

func TestComparableCloseIgnoresAdjcloseAndRefusesAMissingClose(t *testing.T) {
	t.Parallel()
	asOf := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	body := geChart(t, asOf, 48.78, true)
	got, err := ComparableClose("GE", asOf, body)
	require.NoError(t, err)
	require.Greater(t, got, 70.0)

	_, err = ComparableClose("GE", asOf, []byte(`{"chart":{"result":[{"timestamp":[],"indicators":{"quote":[{"close":[]}]}}]}}`))
	require.ErrorContains(t, err, "has no close on or before 2022-05-31")
}

func abs(value float64) float64 {
	if value < 0 {
		return -value
	}
	return value
}

func geChart(t *testing.T, asOf time.Time, close float64, splits bool) []byte {
	t.Helper()
	stamp := asOf.Unix()
	events := ""
	if splits {
		events = `,"events":{"splits":{
			"1627862400":{"date":1627862400,"numerator":1,"denominator":8,"splitRatio":"1:8"},
			"1672790400":{"date":1672790400,"numerator":1281,"denominator":1000,"splitRatio":"1281:1000"},
			"1712016000":{"date":1712016000,"numerator":1253,"denominator":1000,"splitRatio":"1253:1000"}
		}}`
	}
	return []byte(fmt.Sprintf(`{"chart":{"result":[{
		"meta":{"currency":"USD","symbol":"GE","instrumentType":"EQUITY","longName":"GE Aerospace","firstTradeDate":315532800},
		"timestamp":[%d],
		"indicators":{"quote":[{"close":[%g]}],"adjclose":[{"adjclose":[1.0]}]}
		%s
	}]}}`, stamp, close, events))
}
