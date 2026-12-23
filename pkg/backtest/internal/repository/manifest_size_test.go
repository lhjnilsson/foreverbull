package repository

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestManifestAtTheSizeCapIsAccepted(t *testing.T) {
	manifest := Manifest{Sids: make([]ManifestSid, maxManifestSids)}
	manifest.Sids[0].Windows = make([]ManifestWindow, maxManifestWindows)
	require.NoError(t, checkManifestSize(manifest))
}

func TestManifestOverTheSidCapIsRefused(t *testing.T) {
	err := checkManifestSize(Manifest{Sids: make([]ManifestSid, maxManifestSids+1)})
	var tooLarge *ManifestTooLargeError
	require.ErrorAs(t, err, &tooLarge)
	require.Equal(t, maxManifestSids+1, tooLarge.Sids)
	require.Equal(t, 0, tooLarge.Windows)
}

func TestManifestOverTheWindowCapIsRefused(t *testing.T) {
	manifest := Manifest{Sids: []ManifestSid{{
		Windows: make([]ManifestWindow, maxManifestWindows+1),
	}}}
	err := checkManifestSize(manifest)
	var tooLarge *ManifestTooLargeError
	require.ErrorAs(t, err, &tooLarge)
	require.Equal(t, 1, tooLarge.Sids)
	require.Equal(t, maxManifestWindows+1, tooLarge.Windows)
}
