package api

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestNoIdentityMessage(t *testing.T) {
	t.Parallel()

	require.Equal(t, "no identity for XYZ", NoIdentityMessage("XYZ"))
	require.True(t, IsNoIdentity(NoIdentityMessage("XYZ")))
	require.False(t, IsNoIdentity("no price data for XYZ"))
	require.False(t, IsNoIdentity("Something went wrong. no identity for XYZ"))
}
