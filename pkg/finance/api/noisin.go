package api

import "strings"

// NoIdentityPrefix starts the finance service's text for an asked equity
// that does not resolve to one US share class. The rest is the requested
// symbol, never provider text. A retry can't fix it.
const NoIdentityPrefix = "no identity for "

// NoIdentityMessage is the finance service's no-identity text for symbol.
func NoIdentityMessage(symbol string) string {
	return NoIdentityPrefix + symbol
}

// IsNoIdentity reports whether text is the finance service's no-identity text.
func IsNoIdentity(text string) bool {
	return strings.HasPrefix(text, NoIdentityPrefix)
}
