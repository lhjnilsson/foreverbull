package trading

import (
	"testing"

	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	"github.com/stretchr/testify/require"
)

func TestRequireOrderListingEmptyCurrency(t *testing.T) {
	err := requireOrderListing(Listing{ISIN: "GB0000000099", Symbol: "VOD", Currency: "  "}, "VOD")
	require.EqualError(t, err, "GB0000000099 has no listing currency, so foreverbull can't confirm it trades in USD. No order was sent. Check the listing's currency, or use a USD-listed symbol.")
	require.ErrorIs(t, err, supplier.ErrNotTradable)
}

func TestRequireOrderListingEmptyListedSymbol(t *testing.T) {
	err := requireOrderListing(Listing{ISIN: "GB0000000099", Currency: "USD", Symbol: "  "}, "   ")
	require.EqualError(t, err, "The order for GB0000000099 has no symbol, so it can't be checked against the listing. No order was sent. Set a symbol on the order.")
	require.ErrorIs(t, err, supplier.ErrRejected)
}
