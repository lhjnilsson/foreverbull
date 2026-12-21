package securitymaster

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPlaceExchCodesIsStrict(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	got, err := PlaceExchCodes(ctx, nil, []string{"SS"})
	require.NoError(t, err)
	require.Equal(t, ExchangePlace{MIC: "XSTO", Country: "SE", Currency: "SEK"}, got)

	got, err = PlaceExchCodes(ctx, nil, []string{"GY", "GY"})
	require.NoError(t, err)
	require.Equal(t, ExchangePlace{MIC: "XETR", Country: "DE", Currency: "EUR"}, got)

	_, err = PlaceExchCodes(ctx, nil, []string{"SS", "LN"})
	require.ErrorIs(t, err, ErrAmbiguous)

	_, err = PlaceExchCodes(ctx, nil, []string{"SS", "UN"})
	require.EqualError(t, err, "openfigi exchCode has no mapping: UN")

	_, err = PlaceExchCodes(ctx, nil, []string{"LN", "SS"})
	require.ErrorIs(t, err, ErrAmbiguous)

	_, err = PlaceExchCodes(ctx, nil, nil)
	require.ErrorIs(t, err, ErrNoExchange)
}
