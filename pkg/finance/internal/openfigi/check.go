package openfigi

import (
	"fmt"
	"time"
)

// TypesMatch is the Yahoo quoteType and OpenFIGI type pair that may be the
// same instrument. EQUITY matches securityType2 Common Stock. ETF matches
// securityType ETP. Any other pair does not match.
func TypesMatch(quoteType, securityType, securityType2 string) (bool, error) {
	switch quoteType {
	case "EQUITY":
		return securityType2 == "Common Stock", nil
	case "ETF":
		return securityType == "ETP", nil
	default:
		return false, fmt.Errorf("quote type %q has no OpenFIGI pair", quoteType)
	}
}

// ListedOnOrBefore reports whether the listing date is on or before the
// window start. Both values are calendar dates. A later listing is a
// different company using the ticker.
func ListedOnOrBefore(listedOn, windowStart time.Time) bool {
	return !dateOnly(listedOn).After(dateOnly(windowStart))
}

func dateOnly(t time.Time) time.Time {
	year, month, day := t.UTC().Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}
