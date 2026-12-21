package finance

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
)

func TestSuffixMarketUsesTheNonUSRefusal(t *testing.T) {
	t.Parallel()
	cases := []struct {
		provider, ticker, mic, symbol, detail string
	}{
		{provider: "stooq", ticker: "ERIC", mic: "XSTO", symbol: "ERIC.ST", detail: "the .ST suffix isn't a US exchange"},
		{provider: "alpaca", ticker: "ERIC", mic: "XSTO", symbol: "ERIC.ST", detail: "the .ST suffix isn't a US exchange"},
		{provider: "stooq", ticker: "SAP", mic: "XETR", symbol: "SAP.DE", detail: "Xetra, EUR"},
		{provider: "alpaca", ticker: "SAP", mic: "XFRA", symbol: "SAP.F", detail: "the .F suffix isn't a US exchange"},
		{provider: "yahoo", ticker: "SAP", mic: "XETR", symbol: "SAP.DE", detail: "Xetra, EUR"},
	}
	for _, tc := range cases {
		_, err := FormatProviderSymbol(tc.provider, tc.ticker, tc.mic)
		got, ok := SuffixMarket(err)
		require.True(t, ok, "%s %s", tc.provider, tc.mic)
		require.Equal(t, tc.symbol, got.Symbol)
		sentence := usercopy.GlobalMarketsRun("pin", []usercopy.MarketSymbol{got}, nil)
		require.Contains(t, sentence, tc.symbol+" is listed outside the US ("+tc.detail+")")
		require.Contains(t, sentence, "Global markets aren't supported yet")
		require.NotContains(t, sentence, "MIC")
		require.NotContains(t, err.Error(), "has no suffix")
		require.NotContains(t, err.Error(), "has no symbol")
	}
}
