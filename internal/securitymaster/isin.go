package securitymaster

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// isinPattern is the ISO 6166 shape: two letters, nine alphanumerics, one check digit.
var isinPattern = regexp.MustCompile(`^[A-Z]{2}[A-Z0-9]{9}[0-9]$`)

// NormalizeISIN trims and uppercases an ISIN. It returns an error when the
// value is not a 12-character ISIN whose check digit passes the Luhn test.
func NormalizeISIN(isin string) (string, error) {
	isin = strings.ToUpper(strings.TrimSpace(isin))
	if !ValidISIN(isin) {
		return "", fmt.Errorf("invalid ISIN %q", isin)
	}
	return isin, nil
}

// ValidISIN reports whether isin is already normalized and well formed.
func ValidISIN(isin string) bool {
	if !isinPattern.MatchString(isin) {
		return false
	}
	return isinLuhn(isin)
}

func isinLuhn(isin string) bool {
	var digits []int
	for _, r := range isin {
		switch {
		case r >= '0' && r <= '9':
			digits = append(digits, int(r-'0'))
		case r >= 'A' && r <= 'Z':
			n := int(r-'A') + 10
			digits = append(digits, n/10, n%10)
		default:
			return false
		}
	}
	sum := 0
	double := false
	for i := len(digits) - 1; i >= 0; i-- {
		n := digits[i]
		if double {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		double = !double
	}
	return sum%10 == 0
}

// CountryPrefix is the two-letter prefix of a normalized ISIN, or empty.
func CountryPrefix(isin string) string {
	isin = strings.ToUpper(strings.TrimSpace(isin))
	if len(isin) < 2 {
		return ""
	}
	for _, r := range isin[:2] {
		if !unicode.IsLetter(r) {
			return ""
		}
	}
	return isin[:2]
}
