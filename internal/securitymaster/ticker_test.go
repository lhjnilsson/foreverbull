package securitymaster

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckTicker(t *testing.T) {
	require.NoError(t, checkTicker("AAPL"))
	require.NoError(t, checkTicker("BRK-B"))
	require.NoError(t, checkTicker("BRK.B"))
	require.ErrorIs(t, checkTicker(""), ErrEmptySymbol)
	require.ErrorIs(t, checkTicker("."), ErrInvalidTicker)
	require.ErrorIs(t, checkTicker(".."), ErrInvalidTicker)
	require.ErrorIs(t, checkTicker("ABCDEFGHIJKLMNOPQRSTUVWXYZ1234567"), ErrInvalidTicker)
}
