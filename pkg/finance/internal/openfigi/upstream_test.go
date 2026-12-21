package openfigi

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestClipUpstreamDropsControlsAndCutsLength(t *testing.T) {
	t.Parallel()
	raw := "job failed\r\nline two\t\x00tail " + strings.Repeat("é", upstreamLimit)
	got := clipUpstream(raw)
	require.NotContains(t, got, "\n")
	require.NotContains(t, got, "\r")
	require.NotContains(t, got, "\x00")
	require.True(t, strings.HasPrefix(got, "job failed line two tail "))
	require.LessOrEqual(t, utf8.RuneCountInString(got), upstreamLimit+len("..."))
	require.True(t, strings.HasSuffix(got, "..."))

	require.Equal(t, "unreadable", clipUpstream(" \n\t\x00 "))
	require.Equal(t, "no such id", clipUpstream("  no   such\tid "))
}

func TestLinkRowsFromClipsUpstreamText(t *testing.T) {
	t.Parallel()
	raw := strings.Repeat("E", 400) + "\nsecret\x00tail"
	_, err := linkRowsFrom(resolved{Result: Result{Error: raw}}, true)
	require.ErrorIs(t, err, ErrRejected)
	require.NotContains(t, err.Error(), "\n")
	require.NotContains(t, err.Error(), "\x00")
	require.NotContains(t, err.Error(), "secret")
	require.Contains(t, err.Error(), "api.openfigi.com: ")
	require.LessOrEqual(t, utf8.RuneCountInString(err.Error()), len("api.openfigi.com: ")+upstreamLimit+len("...")+len(": "+ErrRejected.Error()))

	_, err = linkRowsFrom(resolved{Result: Result{Error: "\n\x00"}}, true)
	require.ErrorIs(t, err, ErrRejected)
	require.EqualError(t, err, "api.openfigi.com: unreadable: "+ErrRejected.Error())
}

func TestClassifyClipsUpstreamText(t *testing.T) {
	t.Parallel()
	raw := "bad\nrequest " + strings.Repeat("Z", upstreamLimit)
	_, _, err := classify(Result{Error: raw})
	require.EqualError(t, err, "api.openfigi.com: "+clipUpstream(raw))
	require.NotContains(t, err.Error(), "\n")

	_, _, err = classify(Result{Warning: "\x00"})
	require.EqualError(t, err, "api.openfigi.com: unreadable")
}
