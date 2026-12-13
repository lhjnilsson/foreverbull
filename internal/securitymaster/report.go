package securitymaster

// Report is what a migration pass found and did not guess.
// The schema pass has nothing to list. Later passes fill it.
type Report struct {
	UnmatchedISINs    []string
	AmbiguousISINs    []string
	NullPeriodSymbols []PeriodSymbol
	UndatedISINs      []string
}

// PeriodSymbol is a backtest_period_asset row whose ticker had no single
// covering asset_symbol window, so instrument_id was left NULL.
type PeriodSymbol struct {
	Backtest string
	Symbol   string
	Start    string
	End      string
}
