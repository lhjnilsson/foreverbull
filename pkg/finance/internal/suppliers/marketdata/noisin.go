package marketdata

import "errors"

// ErrNoIdentity matches a GetAsset error for an equity that does not resolve
// to exactly one US share class. The lookup was answered: there is no
// listing, or more than one, or the Yahoo name or type does not agree.
// Without that identity the equity can't be followed across ticker changes.
// A failed lookup (HTTP error, network, unreadable body) does not match.
var ErrNoIdentity = errors.New("provider has no identity for the equity")
