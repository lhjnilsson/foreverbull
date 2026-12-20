package startup

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestFinishedStepMatchesServerAddressPortNameAndOid(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	first := databaseID{host: "10.0.0.8", port: 5432, name: "foreverbull", oid: 16384}
	require.True(t, first.complete())
	require.True(t, begin(StepPointProviderSymbols, first))
	require.True(t, finish(StepPointProviderSymbols, first, time.Now(), true))
	require.False(t, begin(StepPointProviderSymbols, first))

	others := []databaseID{
		{host: "10.0.0.9", port: 5432, name: "foreverbull", oid: 16384},
		{host: "10.0.0.8", port: 5433, name: "foreverbull", oid: 16384},
		{host: "10.0.0.8", port: 5432, name: "other", oid: 16384},
		{host: "10.0.0.8", port: 5432, name: "foreverbull", oid: 16385},
		{},
		{name: "foreverbull"},
	}
	for _, other := range others {
		require.False(t, sameDatabase(first, other), "%+v", other)
		require.True(t, finish(StepPointProviderSymbols, first, time.Now(), true), "%+v", other)
		require.True(t, begin(StepPointProviderSymbols, other), "%+v", other)
	}
}

func TestAFailureDoesNotUndoALaterSuccessOnTheSameDatabase(t *testing.T) {
	Reset()
	t.Cleanup(Reset)
	id := databaseID{host: "10.0.0.1", port: 5432, name: "foreverbull", oid: 10}
	started := time.Now()
	require.True(t, begin(StepPointProviderSymbols, id))
	time.Sleep(time.Millisecond)
	require.True(t, finish(StepPointProviderSymbols, id, started, true))
	require.False(t, finish(StepPointProviderSymbols, id, started, false))
	require.False(t, Unfinished(StepPointProviderSymbols))
}
