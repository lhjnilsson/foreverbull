package mapping

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSpellFormatsAFoldedClassFromTheEvidenceList(t *testing.T) {
	t.Parallel()
	yahoo, err := Spell("yahoo", "BRKB", "", nil)
	require.NoError(t, err)
	require.Equal(t, "BRK-B", yahoo)
	alpaca, err := Spell("alpaca", "BRKB", "", nil)
	require.NoError(t, err)
	require.Equal(t, "BRK.B", alpaca)
	stooq, err := Spell("stooq", "BRKB", "", nil)
	require.NoError(t, err)
	require.Equal(t, "brk-b.us", stooq)
	bf, err := Spell("yahoo", "BFB", "", nil)
	require.NoError(t, err)
	require.Equal(t, "BF-B", bf)
}

func TestSpellPrefersASeparatedIdentifier(t *testing.T) {
	t.Parallel()
	got, err := Spell("yahoo", "BRKB", "", []string{"BRK.B"})
	require.NoError(t, err)
	require.Equal(t, "BRK-B", got)
}

func TestAHintForAnotherTickerIsIgnored(t *testing.T) {
	t.Parallel()
	got, err := Spell("alpaca", "AAPL", "", []string{"BRK/B"})
	require.NoError(t, err)
	require.Equal(t, "AAPL", got)
}

func TestSpellLeavesAPlainTickerAsItself(t *testing.T) {
	t.Parallel()
	got, err := Spell("yahoo", "AAPL", "", nil)
	require.NoError(t, err)
	require.Equal(t, "AAPL", got)
}

func TestSpellAppliesANonUSListingMIC(t *testing.T) {
	t.Parallel()
	got, err := Spell("yahoo", "VOD", "XLON", nil)
	require.NoError(t, err)
	require.Equal(t, "VOD.L", got)
}
