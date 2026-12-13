package finance

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
	"github.com/stretchr/testify/require"
)

func TestListingTickerAcceptsASymbolTheDownloadCanAskFor(t *testing.T) {
	t.Parallel()
	got, err := ListingTicker("demo", "FB", "META", nil)
	require.NoError(t, err)
	require.Equal(t, "META", got)
}

func TestListingTickerUsesTheYahooShareClass(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ open, yahoo string }{
		{"BRK/B", "BRK-B"},
		{"BF/B", "BF-B"},
		{"ABCDE/B", "ABCDE-B"},
		{"BRK/A", "BRK-A"},
	} {
		got, err := ListingTicker("demo", "HOLD", tc.open, nil)
		require.NoError(t, err)
		require.Equal(t, tc.yahoo, got)
	}
	want := usercopy.NoIdentity("demo", "HOLD", usercopy.RoleHolding, "HOLD", "")
	for _, current := range []string{
		"A/B/C", "../x", "BRK/", "/B", "BRK/BBB",
		"ABCDEF/B", "BRK/C", "BRK/BB", "brk/b", "META/X", "BRK B",
	} {
		_, err := ListingTicker("demo", "HOLD", current, nil)
		require.EqualError(t, err, want)
		require.NotContains(t, err.Error(), current)
	}
}

func TestListingTickerRejectsAnUnusableTicker(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("A", 90)
	want := usercopy.NoIdentity("demo", long, usercopy.RoleHolding, long, "")
	for _, current := range []string{"", "META\nX", "NOT A TICKER"} {
		_, err := ListingTicker("demo", long, current, nil)
		require.EqualError(t, err, want)
		require.NotContains(t, err.Error(), "openfigi returned")
		if current != "" {
			require.NotContains(t, err.Error(), current)
		}
		require.NotContains(t, err.Error(), long)
		require.Contains(t, err.Error(), strings.Repeat("A", 77)+"...")
	}
}

func TestListingTickerHidesUpstreamText(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name string
		err  error
		want string
	}{
		{
			name: "no ticker",
			err:  errors.New("openfigi returned no ticker for US30303M1027"),
			want: usercopy.IdentityRequestRejected("demo", "FB"),
		},
		{
			name: "warning",
			err:  errors.New("api.openfigi.com: something went wrong upstream"),
			want: usercopy.IdentityRequestRejected("demo", "FB"),
		},
		{
			name: "unreachable",
			err:  fmt.Errorf("api.openfigi.com: %w", openfigi.ErrUnreachable),
			want: usercopy.IdentityUnreachable("demo", "FB"),
		},
		{
			name: "rate limit",
			err:  openfigi.ErrRateLimited,
			want: usercopy.IdentityRateLimited("demo", "FB"),
		},
		{
			name: "key",
			err:  openfigi.ErrKeyRejected,
			want: usercopy.IdentityKeyRejected("demo", "FB"),
		},
		{
			name: "rejected",
			err:  openfigi.ErrRejected,
			want: usercopy.IdentityRequestRejected("demo", "FB"),
		},
		{
			name: "ambiguous",
			err:  openfigi.ErrAmbiguous,
			want: usercopy.AmbiguousIdentity("demo", "FB", usercopy.RoleHolding, "FB", ""),
		},
		{
			name: "no match",
			err:  openfigi.ErrNoMatch,
			want: usercopy.NoIdentity("demo", "FB", usercopy.RoleHolding, "FB", ""),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			_, err := ListingTicker("demo", "FB", "", tc.err)
			require.EqualError(t, err, tc.want)
			require.NotContains(t, err.Error(), "US30303M1027")
			require.NotContains(t, err.Error(), "something went wrong")
		})
	}
}
