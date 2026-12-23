package command

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/require"
)

// A stored-create failure that is already a user sentence is returned as
// written. Matching the type keeps a later copy change from wrapping it.
func TestCreateStoreErrorKeepsATypedSentence(t *testing.T) {
	sentence := plainSentence("Couldn't create backtest 'demo': the record was refused.")
	got := createStoreError(sentence)
	require.Equal(t, sentence, got)
	require.NotContains(t, got.Error(), "error creating backtest")

	wrapped := fmt.Errorf("store: %w", sentence)
	got = createStoreError(wrapped)
	require.Equal(t, wrapped, got)

	raw := errors.New("The backtest wasn't saved.")
	got = createStoreError(raw)
	require.EqualError(t, got, "error creating backtest: The backtest wasn't saved.")
}
