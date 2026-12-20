package api

import (
	"fmt"
	"testing"

	"buf.build/go/protovalidate"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	internal_pb "github.com/lhjnilsson/foreverbull/pkg/pb"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/stretchr/testify/require"
)

// capSymbols is n distinct tickers, S00000 upward.
func capSymbols(n int) []string {
	symbols := make([]string, n)
	for i := range symbols {
		symbols[i] = fmt.Sprintf("S%05d", i)
	}
	return symbols
}

func capRequest(symbols []string) *servicePb.DownloadHistoricalDataRequest {
	return &servicePb.DownloadHistoricalDataRequest{
		Symbols:   symbols,
		StartDate: &internal_pb.Date{Year: 2024, Month: 6, Day: 3},
		Provider:  "yahoo",
	}
}

// At-the-cap requests still pass protovalidate. The raw list may repeat a
// symbol, and three spellings of one share class are still under the raw
// max, which is twice the distinct-symbol cap. The service cap is separate.
func TestDownloadHistoricalDataRequestValidationAllowsCapWithRepeats(t *testing.T) {
	t.Parallel()
	validator, err := protovalidate.New()
	require.NoError(t, err)

	repeats := capSymbols(marketdata.MaxDownloadSymbols)
	repeats = append(repeats, repeats[0], repeats[1])
	require.Len(t, repeats, marketdata.MaxDownloadSymbols+2)
	require.NoError(t, validator.Validate(capRequest(repeats)))

	share := append(capSymbols(marketdata.MaxDownloadSymbols-1), "BRK.B", "BRK-B", "BRKB")
	require.Len(t, share, marketdata.MaxDownloadSymbols+2)
	require.NoError(t, validator.Validate(capRequest(share)))
}
