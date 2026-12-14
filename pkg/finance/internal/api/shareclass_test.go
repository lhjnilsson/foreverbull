package api

import (
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

// The stored name is BRKB. Yahoo is asked for BRK-B and Alpaca for
// BRK.B. The folded name is not the request. BFB is the same rule.
func TestDownloadAsksYahooForBRKDashBAndAlpacaForBRKDotB(t *testing.T) {
	start := time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC)
	end := start
	bar := []*pb.OHLC{{}}
	cases := []struct {
		stored   string
		provider string
		asked    string
	}{
		{"BRKB", "yahoo", "BRK-B"},
		{"BRKB", "alpaca", "BRK.B"},
		{"BFB", "yahoo", "BF-B"},
		{"BFB", "alpaca", "BF.B"},
	}
	for _, tc := range cases {
		t.Run(tc.provider+" "+tc.stored, func(t *testing.T) {
			names, err := downloadSymbols([]string{tc.stored})
			require.NoError(t, err)
			require.Equal(t, []string{tc.stored}, names)
			require.Equal(t, tc.stored, mapping.Stored(tc.stored))
			md := supplier.NewMockMarketdata(t)
			md.On("GetOHLC", mock.Anything, tc.asked, mock.Anything, mock.Anything).Return(bar, nil).Once()
			got, err := askedTickerBars(t.Context(), md, tc.stored, tc.provider, tc.stored, start, &end)
			require.NoError(t, err)
			require.Len(t, got, 1)
		})
	}
}

// A joined iShares ticker is not split from its letters. The dash form is
// what the provider is asked for, without a search that teaches the class.
func TestJoinedTickerIsNotGuessed(t *testing.T) {
	joined, err := mapping.FormatProvider("yahoo", "BRKB", "")
	require.NoError(t, err)
	require.Equal(t, "BRKB", joined)
	dash, err := mapping.FormatProvider("yahoo", "BRK-B", "")
	require.NoError(t, err)
	require.Equal(t, "BRK-B", dash)
}
