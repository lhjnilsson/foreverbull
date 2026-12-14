package marketdata

import (
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
)

// parseShareClass reports a separated share class (BRK.B, BRK-B). A joined
// ticker is not one. An exchange suffix such as VOD.L is not one.
func parseShareClass(symbol string) bool {
	_, _, ok := mapping.ParseShareClass(symbol)
	return ok
}

// Spell is the symbol provider is asked for. A folded name in the
// evidence list is formatted. A joined name outside that list is asked
// as stored.
func Spell(provider, symbol string) (string, error) {
	return mapping.Spell(provider, symbol, "", nil)
}

// StoredSymbol is the folded form of a separated share class. BRK.B,
// BRK-B, BRK/B and BRK B all store as BRKB. A joined iShares ticker such
// as BRKB is that name already and is not split. Any other symbol,
// including an exchange suffix such as VOD.L, is returned as typed.
// A provider is asked for the spelling on the instrument's ticker or
// provider_symbol window, not this folded name.
func StoredSymbol(symbol string) string {
	return mapping.Stored(symbol)
}

// yahooSymbol is the ticker Yahoo knows a separated share class by.
// A joined ticker is not split.
func yahooSymbol(symbol string) string {
	return mapping.Yahoo(symbol)
}

// YahooSymbol is the ticker Yahoo is asked for. A joined ticker is not split.
func YahooSymbol(symbol string) string {
	return mapping.Yahoo(symbol)
}

// alpacaSymbol is the ticker Alpaca knows the symbol by.
func alpacaSymbol(symbol string) string {
	return mapping.Alpaca(symbol)
}

// stooqShareClassCode is Stooq's daily code for a separated share class.
func stooqShareClassCode(symbol, exchange string) (string, bool) {
	return mapping.StooqShareClass(symbol, exchange)
}
