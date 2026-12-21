package command

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/universe"
)

func TestPlaceUnknownExchangesBatchesInSnapshotOrder(t *testing.T) {
	placer := &recordingBatchPlacer{place: securitymaster.ExchangePlace{MIC: "XSTO", Currency: "SEK", Country: "SE"}}
	restore := securitymaster.SetExchangePlacer(placer)
	t.Cleanup(restore)
	day := time.Date(2025, 12, 10, 0, 0, 0, 0, time.UTC)
	snaps := []universe.Snapshot{
		{AsOf: day, Holdings: []universe.Holding{
			{Symbol: "ABB", ISIN: "SE0000108656", Exchange: "Oslo Bors", NeedsPlace: true},
			{Symbol: "AAPL", ISIN: "US0378331005"},
			{Symbol: "ERIC", ISIN: "SE0000108657", Exchange: "Oslo Bors", NeedsPlace: true},
		}},
		{AsOf: day.AddDate(0, 1, 0), Holdings: []universe.Holding{
			{Symbol: "ABB", ISIN: "SE0000108656", Exchange: "Oslo Bors", NeedsPlace: true},
		}},
	}
	err := placeUnknownExchanges(context.Background(), "ewd", "iShares MSCI Sweden", snaps)
	require.NoError(t, err)
	require.Equal(t, 1, placer.many)
	require.Zero(t, placer.one)
	require.Equal(t, []string{"SE0000108656", "SE0000108657"}, placer.isins)
	require.Equal(t, "XSTO", snaps[0].Holdings[0].MIC)
	require.Equal(t, "SEK", snaps[0].Holdings[0].Currency)
	require.False(t, snaps[0].Holdings[0].NeedsPlace)
	require.Empty(t, snaps[0].Holdings[1].MIC)
	require.Equal(t, "XSTO", snaps[0].Holdings[2].MIC)
	require.Equal(t, "XSTO", snaps[1].Holdings[0].MIC)
	require.False(t, snaps[1].Holdings[0].NeedsPlace)
}

func TestPlaceUnknownExchangesNamesTheFirstFailedHolding(t *testing.T) {
	placer := &recordingBatchPlacer{
		place: securitymaster.ExchangePlace{MIC: "XSTO", Currency: "SEK", Country: "SE"},
		errAt: map[string]error{"SE0000108657": securitymaster.ErrNoExchange},
	}
	restore := securitymaster.SetExchangePlacer(placer)
	t.Cleanup(restore)
	day := time.Date(2025, 12, 10, 0, 0, 0, 0, time.UTC)
	snaps := []universe.Snapshot{{AsOf: day, Holdings: []universe.Holding{
		{Symbol: "ABB", ISIN: "SE0000108656", Exchange: "Oslo Bors", NeedsPlace: true},
		{Symbol: "ERIC", ISIN: "SE0000108657", Exchange: "Oslo Bors", NeedsPlace: true},
	}}}
	err := placeUnknownExchanges(context.Background(), "oslo", "iShares S&P 100", snaps)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2025-12-10 can't be used: row 1 (ERIC) is on an exchange foreverbull doesn't recognize (\"Oslo Bors\"). Choose dates that don't include 2025-12-10. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	require.Equal(t, "XSTO", snaps[0].Holdings[0].MIC)
	require.True(t, snaps[0].Holdings[1].NeedsPlace)
}

func TestPlaceUnknownExchangesStillAsksOneByOne(t *testing.T) {
	placer := &singlePlacer{place: securitymaster.ExchangePlace{MIC: "XSTO", Currency: "SEK", Country: "SE"}}
	restore := securitymaster.SetExchangePlacer(placer)
	t.Cleanup(restore)
	day := time.Date(2025, 12, 1, 0, 0, 0, 0, time.UTC)
	snaps := []universe.Snapshot{{AsOf: day, Holdings: []universe.Holding{
		{Symbol: "ABB", ISIN: "SE0000108656", Exchange: "Oslo Bors", NeedsPlace: true},
		{Symbol: "ERIC", ISIN: "SE0000108657", Exchange: "Oslo Bors", NeedsPlace: true},
	}}}
	err := placeUnknownExchanges(context.Background(), "oslo", "iShares S&P 100", snaps)
	require.NoError(t, err)
	require.Equal(t, 2, placer.n)
	require.Equal(t, "XSTO", snaps[0].Holdings[1].MIC)
}

func TestPlaceUnknownExchangesWithoutAPlacerNamesTheExchange(t *testing.T) {
	day := time.Date(2025, 12, 10, 0, 0, 0, 0, time.UTC)
	snaps := []universe.Snapshot{{AsOf: day, Holdings: []universe.Holding{
		{Symbol: "ABB", ISIN: "SE0000108656", Exchange: "Oslo Bors", NeedsPlace: true},
	}}}
	err := placeUnknownExchanges(context.Background(), "oslo", "iShares S&P 100", snaps)
	require.EqualError(t, err, "The iShares S&P 100 holdings list for 2025-12-10 can't be used: row 1 (ABB) is on an exchange foreverbull doesn't recognize (\"Oslo Bors\"). Choose dates that don't include 2025-12-10. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
}

// singlePlacer has no PlaceMany, so the snapshot asks once per ISIN.
type singlePlacer struct {
	n     int
	place securitymaster.ExchangePlace
}

func (p *singlePlacer) Place(context.Context, string) (securitymaster.ExchangePlace, error) {
	p.n++
	return p.place, nil
}

type recordingBatchPlacer struct {
	place securitymaster.ExchangePlace
	errAt map[string]error
	isins []string
	many  int
	one   int
}

func (p *recordingBatchPlacer) Place(context.Context, string) (securitymaster.ExchangePlace, error) {
	p.one++
	return p.place, nil
}

func (p *recordingBatchPlacer) PlaceMany(_ context.Context, isins []string) ([]securitymaster.Placed, error) {
	p.many++
	p.isins = append([]string{}, isins...)
	out := make([]securitymaster.Placed, len(isins))
	for i, isin := range isins {
		out[i].ISIN = isin
		if err, ok := p.errAt[isin]; ok {
			out[i].Err = err
			continue
		}
		out[i].Place = p.place
	}
	return out, nil
}
