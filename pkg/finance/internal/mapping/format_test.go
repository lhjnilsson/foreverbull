package mapping

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFormatProviderFromOneStoredTicker(t *testing.T) {
	t.Parallel()
	// One stored dash-form ticker. The MIC is the US composite when empty
	// and a US venue otherwise; both spell the same provider symbols.
	cases := []struct {
		provider, mic, want string
	}{
		{provider: "yahoo", want: "BRK-B"},
		{provider: "yahoo", mic: "XNYS", want: "BRK-B"},
		{provider: "stooq", want: "brk-b.us"},
		{provider: "stooq", mic: "XNAS", want: "brk-b.us"},
		{provider: "alpaca", want: "BRK.B"},
		{provider: "alpaca", mic: "ARCX", want: "BRK.B"},
		{provider: "openfigi", want: "BRK/B"},
		{provider: "openfigi", mic: "US", want: "BRK/B"},
	}
	for _, tc := range cases {
		got, err := FormatProvider(tc.provider, "BRK-B", tc.mic)
		require.NoError(t, err)
		require.Equal(t, tc.want, got, "%s %s", tc.provider, tc.mic)
	}

	// The other separated spellings are the same stored ticker.
	for _, stored := range []string{"BRK.B", "BRK/B", "BRK B", "brk-b"} {
		require.Equal(t, "BRK-B", CanonicalTicker(stored))
		yahoo, err := FormatProvider("yahoo", stored, "")
		require.NoError(t, err)
		require.Equal(t, "BRK-B", yahoo, stored)
		stooq, err := FormatProvider("stooq", stored, "")
		require.NoError(t, err)
		require.Equal(t, "brk-b.us", stooq, stored)
		alpaca, err := FormatProvider("alpaca", stored, "")
		require.NoError(t, err)
		require.Equal(t, "BRK.B", alpaca, stored)
		figi, err := FormatProvider("openfigi", stored, "")
		require.NoError(t, err)
		require.Equal(t, "BRK/B", figi, stored)
	}
}

func TestFormatProviderPlainTickerAndRefusals(t *testing.T) {
	t.Parallel()
	yahoo, err := FormatProvider("yahoo", "aapl", "")
	require.NoError(t, err)
	require.Equal(t, "AAPL", yahoo)
	stooq, err := FormatProvider("stooq", "AAPL", "XNYS")
	require.NoError(t, err)
	require.Equal(t, "aapl.us", stooq)
	alpaca, err := FormatProvider("alpaca", "AAPL", "")
	require.NoError(t, err)
	require.Equal(t, "AAPL", alpaca)
	figi, err := FormatProvider("openfigi", "AAPL", "")
	require.NoError(t, err)
	require.Equal(t, "AAPL", figi)

	// A joined iShares ticker is not guessed from the letters.
	joined, err := FormatProvider("yahoo", "BRKB", "")
	require.NoError(t, err)
	require.Equal(t, "BRKB", joined)
	require.Equal(t, "BRKB", CanonicalTicker("BRKB"))

	london, err := FormatProvider("yahoo", "VOD", "XLON")
	require.NoError(t, err)
	require.Equal(t, "VOD.L", london)

	_, err = FormatProvider("yahoo", " ", "")
	require.EqualError(t, err, "provider symbol: ticker is empty")
	_, err = FormatProvider("stooq", "BRK-B", "XLON")
	var londonStooq *NonUSSuffixError
	require.ErrorAs(t, err, &londonStooq)
	require.Equal(t, "BRK-B.L", londonStooq.Symbol)
	require.Equal(t, "L", londonStooq.Suffix)
	_, err = FormatProvider("yahoo", "SAP", "XETR")
	var xetra *NonUSSuffixError
	require.ErrorAs(t, err, &xetra)
	require.Equal(t, "SAP.DE", xetra.Symbol)
	_, err = FormatProvider("binance", "AAPL", "")
	require.ErrorContains(t, err, "unknown provider")
}

func TestFormatProviderRecognisesNonUSSuffixes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		provider, ticker, mic, symbol, suffix string
	}{
		{provider: "stooq", ticker: "ERIC", mic: "XSTO", symbol: "ERIC.ST", suffix: "ST"},
		{provider: "alpaca", ticker: "ERIC", mic: "XSTO", symbol: "ERIC.ST", suffix: "ST"},
		{provider: "stooq", ticker: "SAP", mic: "XETR", symbol: "SAP.DE", suffix: "DE"},
		{provider: "alpaca", ticker: "SAP", mic: "XETR", symbol: "SAP.DE", suffix: "DE"},
		{provider: "stooq", ticker: "SAP", mic: "XFRA", symbol: "SAP.F", suffix: "F"},
		{provider: "alpaca", ticker: "SAP", mic: "XFRA", symbol: "SAP.F", suffix: "F"},
		{provider: "yahoo", ticker: "SAP", mic: "XFRA", symbol: "SAP.F", suffix: "F"},
		{provider: "yahoo", ticker: "ERIC", mic: "XSTO", symbol: "ERIC.ST", suffix: "ST"},
	}
	for _, tc := range cases {
		_, err := FormatProvider(tc.provider, tc.ticker, tc.mic)
		var got *NonUSSuffixError
		require.ErrorAs(t, err, &got, "%s %s %s", tc.provider, tc.ticker, tc.mic)
		require.Equal(t, tc.symbol, got.Symbol)
		require.Equal(t, tc.suffix, got.Suffix)
		require.NotContains(t, err.Error(), "MIC")
	}
	_, err := FormatProvider("stooq", "ERIC", "XBER")
	require.ErrorContains(t, err, "MIC XBER")
}
