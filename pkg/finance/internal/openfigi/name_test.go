package openfigi

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestNamesMatch(t *testing.T) {
	t.Parallel()
	cases := []struct {
		a, b  string
		match bool
		ratio float64
	}{
		{"The Coca-Cola Company", "COCA-COLA CO/THE", true, 1},
		{"Telefonaktiebolaget LM Ericsson (publ)", "ERICSSON LM-B SHS", true, 1},
		{"State Street SPDR S&P 500 ETF Trust", "SS SPDR S&P 500 ETF TRUST-US", true, 0.8},
		{"Siemens Aktiengesellschaft", "SIEMENS AG-REG", true, 1},
		{"Accenture plc", "ACCENTURE PLC-CL A", true, 1},
		{"Apple Inc.", "APPLIED MATERIALS INC", false, 0},
		{"General Motors Company", "GENERAL ELECTRIC CO", false, 0.5},
		// Yahoo's chart name for the ETF that now uses FB. OpenFIGI names that
		// fund "PROSHARES S&P DYNAMIC BUFFER". Meta overlaps neither.
		{"Meta Platforms, Inc.", "ProShares S&P 500 Dynamic Daily Buffer ETF", false, 0},
		{"SentinelOne, Inc.", "SPRINT CORP", false, 0},
		// Recorded 2026-12-13. Yahoo's chart name and OpenFIGI's US row.
		{"International Business Machines Corporation", "INTL BUSINESS MACHINES CORP", true, 1},
		{"Lowe's Companies, Inc.", "LOWE'S COS INC", true, 1},
		// A rename is not an abbreviation. GE stays a name miss.
		{"GE Aerospace", "GENERAL ELECTRIC", false, 0},
		// Recorded holding-company and replaced-line names.
		{"EXXON MOBIL CORP", "EXXONMOBIL HOLDINGS CORP", true, 1},
		{"LINDE PLC/OLD", "LINDE PLC", true, 1},
		{"BLACKROCK INC", "BLACKROCK INC", true, 1},
		{"ORANGE INC", "APPLE INC", false, 0},
	}
	for _, tc := range cases {
		t.Run(tc.a, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.match, NamesMatch(tc.a, tc.b))
			require.InDelta(t, tc.ratio, NameOverlap(tc.a, tc.b), 1e-9)
		})
	}
}

func TestTypesMatch(t *testing.T) {
	t.Parallel()
	ok, err := TypesMatch("EQUITY", "Common Stock", "Common Stock")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = TypesMatch("ETF", "ETP", "Mutual Fund")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = TypesMatch("EQUITY", "ETP", "Mutual Fund")
	require.NoError(t, err)
	require.False(t, ok)
	ok, err = TypesMatch("EQUITY", "REIT", "REIT")
	require.NoError(t, err)
	require.True(t, ok)
	ok, err = TypesMatch("EQUITY", "Open-End Fund", "Mutual Fund")
	require.NoError(t, err)
	require.False(t, ok)
	_, err = TypesMatch("INDEX", "Index", "Index")
	require.Error(t, err)
}

func TestListedOnOrBefore(t *testing.T) {
	t.Parallel()
	fb := time.Date(2025, 6, 26, 0, 0, 0, 0, time.UTC)
	require.False(t, ListedOnOrBefore(fb, time.Date(2015, 1, 1, 0, 0, 0, 0, time.UTC)))
	require.True(t, ListedOnOrBefore(fb, fb))
	require.True(t, ListedOnOrBefore(fb, time.Date(2025, 6, 27, 0, 0, 0, 0, time.UTC)))
}
