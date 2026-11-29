package service

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestImageUserinfoIsAnAtSignBeforeTheFirstSlash(t *testing.T) {
	require.True(t, imageHasUserinfo("user@name:tag"))
	require.True(t, imageHasUserinfo("user:pass@name:tag"))
	require.True(t, imageHasUserinfo("user:s3cret@ghcr.io/acme/algo:local"))
	require.True(t, imageHasUserinfo("https://user:pass@host/name:tag"))
	require.True(t, imageHasUserinfo("http://user:pass@host/img:tag"))
	require.True(t, imageHasUserinfo("docker://user:pass@host/img:tag"))
	require.True(t, imageHasUserinfo("user@host/img:tag"))
	require.False(t, imageHasUserinfo("ghcr.io/lhjnilsson/zipline@"+sha256()))
	require.False(t, imageHasUserinfo("zipline@"+sha256()))
	require.False(t, imageHasUserinfo("name@"+sha256()))
	require.False(t, imageHasUserinfo("host:5000/img@"+sha256()))
	require.False(t, imageHasUserinfo("ghcr.io/lhjnilsson/zipline:local"))
}

func TestValidImageReferenceAcceptsATagAndADigest(t *testing.T) {
	require.True(t, validImageReference("ghcr.io/lhjnilsson/zipline:local"))
	require.True(t, validImageReference("bdd/not-an-image:missing"))
	require.True(t, validImageReference("ghcr.io/lhjnilsson/zipline@"+sha256()))
	require.True(t, validImageReference("zipline@"+sha256()))
	require.True(t, validImageReference("name@"+sha256()))
	require.True(t, validImageReference("host:5000/img@"+sha256()))
	require.False(t, validImageReference("not an image"))
	require.False(t, validImageReference(":::"))
	require.False(t, validImageReference("ghcr.io/lhjnilsson/zipline"))
}

func sha256() string {
	return "sha256:" + strings.Repeat("ab", 32)
}
