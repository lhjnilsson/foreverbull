package marketdata

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestClosesOnUsesOneChartForEveryDate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	between := time.Date(2023, 6, 1, 0, 0, 0, 0, time.UTC)
	after := time.Date(2025, 6, 1, 0, 0, 0, 0, time.UTC)
	// A split on the early date is in the body and is not applied. The
	// split between the dates applies only to the earlier close. The split
	// after both applies to both, which is why the request cannot stop at
	// the later date.
	body := closeChartBody(t,
		[]int64{early.Unix(), late.Unix()},
		[]*float64{ptr(10), ptr(30)},
		[]map[string]any{splitOn(early, 4, 1), splitOn(between, 2, 1), splitOn(after, 3, 1)},
	)
	var calls int
	var period1, period2 string
	client := closeBatchClient(t, now, func(w http.ResponseWriter, r *http.Request) {
		calls++
		period1 = r.URL.Query().Get("period1")
		period2 = r.URL.Query().Get("period2")
		if r.URL.Query().Get("events") != "split" || r.URL.Query().Get("interval") != "1d" {
			t.Errorf("query %s", r.URL.RawQuery)
		}
		_, _ = w.Write(body)
	})
	got, err := client.ClosesOn(context.Background(), "ge", []time.Time{late, early})
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, strconv.FormatInt(early.AddDate(0, 0, -closeChartLookbackDays).Unix(), 10), period1)
	require.Equal(t, strconv.FormatInt(now.AddDate(0, 0, 1).Unix(), 10), period2)
	require.Len(t, got, 2)
	require.InDelta(t, 90.0, got[0], 1e-9)
	require.InDelta(t, 60.0, got[1], 1e-9)
}

func TestCloseOnStillAsksForThatDate(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	asOf := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	after := time.Date(2024, 4, 2, 0, 0, 0, 0, time.UTC)
	body := closeChartBody(t, []int64{asOf.Unix()}, []*float64{ptr(48.78)}, []map[string]any{splitOn(after, 2, 1)})
	var calls int
	var period1, period2 string
	client := closeBatchClient(t, now, func(w http.ResponseWriter, r *http.Request) {
		calls++
		period1 = r.URL.Query().Get("period1")
		period2 = r.URL.Query().Get("period2")
		_, _ = w.Write(body)
	})
	got, err := client.CloseOn(context.Background(), "GE", asOf)
	require.NoError(t, err)
	require.Equal(t, 1, calls)
	require.Equal(t, strconv.FormatInt(asOf.AddDate(0, 0, -closeChartLookbackDays).Unix(), 10), period1)
	require.Equal(t, strconv.FormatInt(now.AddDate(0, 0, 1).Unix(), 10), period2)
	require.InDelta(t, 97.56, got, 1e-9)
}

func TestClosesOnAsksForNothingWhenThereAreNoDates(t *testing.T) {
	t.Parallel()
	client := closeBatchClient(t, time.Now().UTC(), func(http.ResponseWriter, *http.Request) {
		t.Errorf("empty dates made a request")
	})
	got, err := client.ClosesOn(context.Background(), "GE", nil)
	require.NoError(t, err)
	require.Nil(t, got)
}

func TestClosesOnRefusesAChartPastTheReadLimit(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	asOf := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	client := closeBatchClient(t, now, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytesOf('x', chartCloseBodyLimit+1))
	})
	got, err := client.ClosesOn(context.Background(), "GE", []time.Time{asOf})
	require.Nil(t, got)
	require.ErrorContains(t, err, "yahoo chart for GE couldn't be read")

	limited := closeBatchClient(t, now, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write(bytesOf('x', chartCloseBodyLimit+1))
	})
	_, err = limited.ClosesOn(context.Background(), "GE", []time.Time{asOf})
	var status *StatusError
	require.ErrorAs(t, err, &status)
	require.Equal(t, http.StatusTooManyRequests, status.Code)
}

func TestClosesOnRefusesAMissingCloseWithoutReturningTheOthers(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	body := closeChartBody(t, []int64{late.Unix()}, []*float64{ptr(30)}, nil)
	client := closeBatchClient(t, now, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	got, err := client.ClosesOn(context.Background(), "GE", []time.Time{late, early})
	require.Nil(t, got)
	var missing *NoCloseError
	require.ErrorAs(t, err, &missing)
	require.Equal(t, "GE", missing.Symbol)
	require.Equal(t, []time.Time{early}, missing.Days)
	require.EqualError(t, err, "yahoo chart for GE has no close on or before 2022-05-31")
}

func TestClosesOnDoesNotUseACloseOutsideTheLookback(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	day := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	// Five sessions on or before the date are null. The close ten days
	// earlier is in the same chart and is not the one compared.
	stamps := []int64{
		day.AddDate(0, 0, -10).Unix(),
		day.AddDate(0, 0, -4).Unix(),
		day.AddDate(0, 0, -3).Unix(),
		day.AddDate(0, 0, -2).Unix(),
		day.AddDate(0, 0, -1).Unix(),
		day.Unix(),
	}
	closes := []*float64{ptr(1), nil, nil, nil, nil, nil}
	body := closeChartBody(t, stamps, closes, []map[string]any{splitOn(day.AddDate(0, 0, 10), 2, 1)})
	client := closeBatchClient(t, now, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	got, err := client.ClosesOn(context.Background(), "GE", []time.Time{day})
	require.Nil(t, got)
	require.ErrorContains(t, err, "has no close on or before 2022-05-31")

	closes[1] = ptr(40)
	body = closeChartBody(t, stamps, closes, []map[string]any{splitOn(day.AddDate(0, 0, 10), 2, 1)})
	client = closeBatchClient(t, now, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	got, err = client.ClosesOn(context.Background(), "GE", []time.Time{day})
	require.NoError(t, err)
	require.InDelta(t, 80.0, got[0], 1e-9)
}

func TestClosesOnRefusesASplitItCannotRead(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 13, 18, 0, 0, 0, time.UTC)
	early := time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC)
	late := time.Date(2024, 5, 15, 0, 0, 0, 0, time.UTC)
	bad := map[string]any{"date": late.AddDate(0, 0, 1).Unix(), "numerator": 0, "denominator": 0, "splitRatio": ""}
	body := closeChartBody(t, []int64{early.Unix(), late.Unix()}, []*float64{ptr(10), ptr(30)}, []map[string]any{bad})
	client := closeBatchClient(t, now, func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(body)
	})
	got, err := client.ClosesOn(context.Background(), "GE", []time.Time{early, late})
	require.Nil(t, got)
	require.ErrorContains(t, err, "yahoo chart for GE couldn't be read")
}

func closeBatchClient(t *testing.T, now time.Time, handler http.HandlerFunc) *YahooClient {
	t.Helper()
	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)
	return &YahooClient{
		chartURL: srv.URL + "/",
		now:      func() time.Time { return now },
		limiter:  newRequestLimiter(1000),
	}
}

func closeChartBody(t *testing.T, stamps []int64, closes []*float64, splits []map[string]any) []byte {
	t.Helper()
	splitMap := map[string]any{}
	for _, split := range splits {
		date, ok := split["date"].(int64)
		require.True(t, ok)
		splitMap[strconv.FormatInt(date, 10)] = split
	}
	events := map[string]any{}
	if len(splitMap) > 0 {
		events["splits"] = splitMap
	}
	body, err := json.Marshal(map[string]any{
		"chart": map[string]any{
			"result": []any{map[string]any{
				"timestamp":  stamps,
				"indicators": map[string]any{"quote": []any{map[string]any{"close": closes}}},
				"events":     events,
			}},
		},
	})
	require.NoError(t, err)
	return body
}

func splitOn(on time.Time, num, den float64) map[string]any {
	return map[string]any{
		"date": on.Unix(), "numerator": num, "denominator": den,
		"splitRatio": fmt.Sprintf("%g:%g", num, den),
	}
}

func ptr(value float64) *float64 { return &value }

func bytesOf(b byte, n int) []byte {
	out := make([]byte, n)
	for i := range out {
		out[i] = b
	}
	return out
}
