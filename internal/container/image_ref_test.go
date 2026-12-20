package container

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	corev1 "k8s.io/api/core/v1"
)

func TestNormalizeDigestAcceptsRuntimeImageIDs(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	for _, raw := range []string{
		"docker-pullable://ghcr.io/acme/algo@" + digest,
		"ghcr.io/acme/algo@" + strings.ToUpper(digest),
	} {
		got, err := RegistryDigest(raw)
		require.NoError(t, err, raw)
		require.Equal(t, digest, got)
	}
	for _, raw := range []string{
		digest,
		"docker://sha256:" + strings.Repeat("AB", 32),
	} {
		got, err := RegistryDigest(raw)
		require.NoError(t, err, raw)
		require.Empty(t, got)
	}
	got, err := NormalizeDigest(digest)
	require.NoError(t, err)
	require.Equal(t, digest, got)
	_, err = RegistryDigest("sha256:abcd")
	require.EqualError(t, err, "image id digest is not 64 hex digits")
	_, err = RegistryDigest("not-a-digest")
	require.EqualError(t, err, "image id has no sha256 digest")
}

func TestPinnedRef(t *testing.T) {
	digest := "sha256:" + strings.Repeat("ab", 32)
	other := "sha256:" + strings.Repeat("cd", 32)

	ref, err := PinnedRef("ghcr.io/acme/algo:v1", digest)
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+digest, ref)

	ref, err = PinnedRef("algo:local", "")
	require.NoError(t, err)
	require.Equal(t, "algo:local", ref)

	ref, err = PinnedRef("ghcr.io/acme/algo@"+digest, "")
	require.NoError(t, err)
	require.Equal(t, "ghcr.io/acme/algo@"+digest, ref)

	_, err = PinnedRef("ghcr.io/acme/algo:v1", "")
	var missing *ImageDigestMissingError
	require.ErrorAs(t, err, &missing)
	require.Equal(t, "ghcr.io/acme/algo:v1", missing.Image)

	_, err = PinnedRef("ghcr.io/acme/algo@"+digest, other)
	require.Error(t, err)

	policy, err := ServicePullPolicy("ghcr.io/acme/algo:v1")
	require.NoError(t, err)
	require.Equal(t, corev1.PullAlways, policy)
	policy, err = ServicePullPolicy("ghcr.io/acme/algo@" + digest)
	require.NoError(t, err)
	require.Equal(t, corev1.PullIfNotPresent, policy)
	policy, err = ServicePullPolicy("algo:local")
	require.NoError(t, err)
	require.Equal(t, corev1.PullIfNotPresent, policy)
}
