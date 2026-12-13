package securitymaster

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMICMap(t *testing.T) {
	t.Parallel()
	cases := []struct {
		exchange string
		currency string
		mic      string
		ok       bool
	}{
		{exchange: "NYSE", currency: "USD", mic: "XNYS", ok: true},
		{exchange: "NASDAQ", currency: "USD", mic: "XNAS", ok: true},
		{exchange: "Nasdaq Omx Nordic", currency: "SEK", mic: "XSTO", ok: true},
		{exchange: "Nasdaq Omx Nordic", currency: "USD", ok: false},
		{exchange: "Xetra", currency: "EUR", mic: "XETR", ok: true},
		{exchange: "Deutsche Boerse Xetra", currency: "EUR", mic: "XETR", ok: true},
		{exchange: "Boerse Berlin", currency: "EUR", mic: "XBER", ok: true},
		{exchange: "Oslo Bors", currency: "NOK", ok: false},
	}
	for _, tc := range cases {
		got, ok := MIC(tc.exchange, tc.currency)
		require.Equal(t, tc.ok, ok, tc.exchange)
		require.Equal(t, tc.mic, got, tc.exchange)
		if ok {
			_, known := ISO10383MIC()[got]
			require.True(t, known, got)
		}
	}
}

func TestVenueFromUSFundUsesLocalFxNotTheFundCurrencyColumn(t *testing.T) {
	t.Parallel()
	one := 1.0
	fx := 9.31555
	mic, currency, err := VenueFromIShares("IE00B4BNMY34", "NYSE", &one, "")
	require.NoError(t, err)
	require.Equal(t, "XNYS", mic)
	require.Equal(t, "USD", currency)

	mic, currency, err = VenueFromIShares("SE0000108656", "Nasdaq Omx Nordic", &fx, "")
	require.NoError(t, err)
	require.Equal(t, "XSTO", mic)
	require.Equal(t, "SEK", currency)

	_, _, err = VenueFromIShares("SE0000108656", "Nasdaq Omx Nordic", &fx, "EUR")
	require.Error(t, err)

	_, _, err = VenueFromIShares("DK0060534915", "Nasdaq Omx Nordic", &fx, "USD")
	var nordic *ExchangeError
	require.ErrorAs(t, err, &nordic)
	require.Equal(t, "Nasdaq Omx Nordic", nordic.Exchange)

	_, _, err = VenueFromIShares("", "Oslo Bors", &one, "")
	var unknown *ExchangeError
	require.ErrorAs(t, err, &unknown)
	require.Equal(t, "Oslo Bors", unknown.Exchange)
}

func TestVenueFromEUFundUsesMarketCurrency(t *testing.T) {
	t.Parallel()
	mic, currency, err := VenueFromIShares("", "Xetra", nil, "EUR")
	require.NoError(t, err)
	require.Equal(t, "XETR", mic)
	require.Equal(t, "EUR", currency)
}

func TestIrishISINsOnUSVenuesAreInTheUSMarket(t *testing.T) {
	t.Parallel()
	rows := []Held{
		{Symbol: "ACN", MIC: "XNYS", Currency: "USD"},
		{Symbol: "MDT", MIC: "XNYS", Currency: "USD"},
		{Symbol: "LIN", MIC: "XNAS", Currency: "USD"},
	}
	require.Empty(t, OffMarket("US", "USD", rows))
}

func TestEWDHoldingsAreOffMarketForSwedenExceptTheNordicNames(t *testing.T) {
	t.Parallel()
	rows := []Held{
		{Symbol: "SPOT", MIC: "XNYS", Currency: "USD"},
		{Symbol: "INVE B", MIC: "XSTO", Currency: "SEK"},
		{Symbol: "ERIC B", MIC: "XSTO", Currency: "SEK"},
	}
	require.Equal(t, []string{"SPOT"}, OffMarket("SE", "SEK", rows))
	require.False(t, InMarket("SE", "SEK", "ARCX", "USD"))
}

func TestPinPicksTheFirstVenueAndRefusesATie(t *testing.T) {
	t.Parallel()
	got, err := Pin(USVenueOrder(), []Listing{{ID: 2, MIC: "XNAS"}, {ID: 1, MIC: "XNYS"}})
	require.NoError(t, err)
	require.Equal(t, int64(1), got.ID)

	_, err = Pin(USVenueOrder(), nil)
	require.ErrorIs(t, err, ErrNoListing)

	_, err = Pin(USVenueOrder(), []Listing{{ID: 1, MIC: "XNYS"}, {ID: 2, MIC: "XNYS"}})
	require.ErrorIs(t, err, ErrAmbiguousListing)

	got, err = Pin(USVenueOrder(), []Listing{{ID: 9, MIC: ""}})
	require.NoError(t, err)
	require.Equal(t, int64(9), got.ID)

	_, err = Pin(USVenueOrder(), []Listing{{ID: 3, MIC: "XBER"}})
	require.ErrorIs(t, err, ErrNoListing)
	require.NotErrorIs(t, err, ErrAmbiguousListing)
}
