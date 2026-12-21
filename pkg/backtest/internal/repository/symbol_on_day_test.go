package repository

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// Facebook class A became META on 2022-06-09. One instrument and one sid
// cover both names. The day of the rename is META; the day before is FB.
func TestSymbolOnDayFollowsTheRename(t *testing.T) {
	rename := time.Date(2022, 6, 9, 0, 0, 0, 0, time.UTC)
	manifest := Manifest{
		ExecutionID: "exec-meta",
		Sids: []ManifestSid{{
			SID:          1,
			InstrumentID: "ins_meta",
			ListingID:    1,
			Windows: []ManifestWindow{
				{Kind: "ticker", Symbol: "FB", From: time.Date(2012, 5, 18, 0, 0, 0, 0, time.UTC), To: &rename},
				{Kind: "ticker", Symbol: "META", From: rename},
			},
		}},
	}
	fill := []PositionRef{{SID: 1, Symbol: "META", InstrumentID: "ins_meta"}}

	before, err := ApplyManifest(manifest, time.Date(2022, 6, 8, 0, 0, 0, 0, time.UTC), fill)
	require.NoError(t, err)
	require.Equal(t, "ins_meta", before[0].InstrumentID)
	require.Equal(t, "FB", before[0].SymbolOnDay)
	require.Equal(t, "META", before[0].Symbol)

	on, err := ApplyManifest(manifest, rename, fill)
	require.NoError(t, err)
	require.Equal(t, "ins_meta", on[0].InstrumentID)
	require.Equal(t, "META", on[0].SymbolOnDay)
	require.Equal(t, int64(1), on[0].ListingID)
}
