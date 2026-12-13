package securitymaster

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

// usVenueOrder is the preference among US venues. NYSE, then the Nasdaq
// operating MIC iShares reports, then the Nasdaq segments OpenFIGI reports,
// then NYSE Arca. The US composite listing has no MIC and is not in this list.
var usVenueOrder = []string{"XNYS", "XNAS", "XNGS", "XNMS", "XNCM", "ARCX"}

// USVenueOrder returns a copy of the US venue preference.
func USVenueOrder() []string {
	return append([]string(nil), usVenueOrder...)
}

// iso10383MIC is the MIC set checked against ISO 10383 for the venues this
// process names. A code that is not in the list is not stored.
var iso10383MIC = map[string]string{
	"XNYS": "NEW YORK STOCK EXCHANGE, INC.",
	"XNAS": "NASDAQ - ALL MARKETS",
	"XNGS": "NASDAQ/NGS (GLOBAL SELECT MARKET)",
	"XNMS": "NASDAQ/NMS (GLOBAL MARKET)",
	"XNCM": "NASDAQ CAPITAL MARKET",
	"XASE": "NYSE AMERICAN LLC",
	"ARCX": "NYSE ARCA",
	"XSTO": "NASDAQ STOCKHOLM AB",
	"XETR": "XETRA",
	"XFRA": "DEUTSCHE BOERSE AG",
	"XBER": "BOERSE BERLIN",
	"XLON": "LONDON STOCK EXCHANGE",
}

// ISO10383MIC returns a copy of the MIC names this process accepts.
func ISO10383MIC() map[string]string {
	out := make(map[string]string, len(iso10383MIC))
	for code, name := range iso10383MIC {
		out[code] = name
	}
	return out
}

// ErrUnknownExchange is an iShares exchange name that is not in the map.
var ErrUnknownExchange = errors.New("unknown exchange")

// ErrNoListing is a pin with no listing in the market and currency.
var ErrNoListing = errors.New("no listing")

// ErrAmbiguousListing is a pin that still has more than one listing.
var ErrAmbiguousListing = errors.New("ambiguous listing")

// ExchangeError names the holding whose exchange name is not in the map.
type ExchangeError struct {
	Symbol   string
	Exchange string
}

func (e *ExchangeError) Error() string {
	if e == nil {
		return "unknown exchange"
	}
	return fmt.Sprintf("%s is on an unknown exchange %q", e.Symbol, e.Exchange)
}

func (e *ExchangeError) Unwrap() error { return ErrUnknownExchange }

// CurrencyError names a holding whose trading currency cannot be read.
type CurrencyError struct {
	Symbol   string
	Exchange string
	Detail   string
}

func (e *CurrencyError) Error() string {
	if e == nil {
		return "trading currency is missing"
	}
	return fmt.Sprintf("%s on %q %s", e.Symbol, e.Exchange, e.Detail)
}

// MIC maps an iShares exchange name and the holding's trading currency to a
// MIC. "Nasdaq Omx Nordic" is XSTO only for a SEK row. Anything else is
// unknown: the name is not guessed.
func MIC(exchange, currency string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(exchange)) {
	case "nyse":
		return "XNYS", true
	case "nasdaq":
		return "XNAS", true
	case "nasdaq omx nordic":
		if strings.EqualFold(strings.TrimSpace(currency), "SEK") {
			return "XSTO", true
		}
		return "", false
	case "xetra", "deutsche boerse xetra":
		return "XETR", true
	case "boerse berlin":
		return "XBER", true
	default:
		return "", false
	}
}

// VenueFromIShares reads one holdings row.
// A US fund passes localFx and an empty marketCurrency: localFx 1 means the
// fund currency USD, and currencyCode is not the trading currency.
// An EU fund passes marketCurrency and a nil localFx.
func VenueFromIShares(isin, exchange string, localFx *float64, marketCurrency string) (mic, currency string, err error) {
	exchange = strings.TrimSpace(exchange)
	if exchange == "" {
		return "", "", &ExchangeError{Exchange: exchange}
	}
	currency, err = tradingCurrency(isin, exchange, localFx, marketCurrency)
	if err != nil {
		return "", "", err
	}
	got, ok := MIC(exchange, currency)
	if !ok {
		return "", "", &ExchangeError{Exchange: exchange}
	}
	if _, known := iso10383MIC[got]; !known {
		return "", "", fmt.Errorf("MIC %s is not in the ISO 10383 set", got)
	}
	return got, currency, nil
}

func tradingCurrency(isin, exchange string, localFx *float64, marketCurrency string) (string, error) {
	marketCurrency = strings.ToUpper(strings.TrimSpace(marketCurrency))
	if localFx == nil {
		if marketCurrency == "" {
			return "", &CurrencyError{Exchange: exchange, Detail: "has no trading currency"}
		}
		return marketCurrency, nil
	}
	if math.IsNaN(*localFx) || math.IsInf(*localFx, 0) {
		return "", &CurrencyError{Exchange: exchange, Detail: "has a localFxRate that isn't a number"}
	}
	// A US fund's localFxRate of 1 means the share trades in the fund currency.
	if math.Abs(*localFx-1) < 1e-9 {
		return "USD", nil
	}
	// Nasdaq Omx Nordic is also the label for DKK and EUR names. An explicit
	// currency is kept. SEK is the default only when the file does not name one
	// and the ISIN is Swedish. An SE ISIN with EUR is not rewritten to SEK.
	if strings.EqualFold(strings.TrimSpace(exchange), "Nasdaq Omx Nordic") {
		if marketCurrency != "" && marketCurrency != "SEK" {
			return marketCurrency, nil
		}
		if marketCurrency == "SEK" || CountryPrefix(isin) == "SE" {
			return "SEK", nil
		}
		return "", &ExchangeError{Exchange: exchange}
	}
	return "", &CurrencyError{
		Exchange: exchange,
		Detail:   fmt.Sprintf("has localFxRate %v and no trading currency", *localFx),
	}
}

// MicCountry is the country of a listing MIC. An empty MIC is the US composite.
func MicCountry(mic string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(mic)) {
	case "", "XNYS", "XNAS", "XNGS", "XNMS", "XNCM", "ARCX", "XASE":
		return "US", true
	case "XSTO":
		return "SE", true
	case "XETR", "XFRA", "XBER":
		return "DE", true
	case "XLON":
		return "GB", true
	default:
		return "", false
	}
}

// Held is one holdings row the market check looks at.
type Held struct {
	Symbol   string
	MIC      string
	Currency string
}

// OffMarket returns the symbols that are not listed in the market.
func OffMarket(country, currency string, rows []Held) []string {
	var off []string
	for _, row := range rows {
		if !InMarket(country, currency, row.MIC, row.Currency) {
			off = append(off, row.Symbol)
		}
	}
	sort.Strings(off)
	return off
}

// InMarket reports whether one listing is priced in the backtest's market.
func InMarket(country, currency, mic, listingCurrency string) bool {
	got, ok := MicCountry(mic)
	if !ok {
		return false
	}
	return got == country && strings.EqualFold(listingCurrency, currency)
}

// Listing is one candidate the pin chooses from. An empty MIC is the composite.
type Listing struct {
	ID           int64
	InstrumentID string
	MIC          string
}

// Pin picks the listing whose MIC is the earliest in venueOrder.
// Two listings on that MIC, or none, is an error. A single composite listing
// is the US listing when no venue MIC is present.
func Pin(venueOrder []string, listings []Listing) (Listing, error) {
	if len(listings) == 0 {
		return Listing{}, ErrNoListing
	}
	for _, mic := range venueOrder {
		hits := listingsOn(listings, mic)
		if len(hits) == 1 {
			return hits[0], nil
		}
		if len(hits) > 1 {
			return Listing{}, fmt.Errorf("%s: %w", mic, ErrAmbiguousListing)
		}
	}
	if len(listings) == 1 && strings.TrimSpace(listings[0].MIC) == "" {
		return listings[0], nil
	}
	if len(listings) > 1 {
		return Listing{}, ErrAmbiguousListing
	}
	return Listing{}, ErrNoListing
}

func listingsOn(listings []Listing, mic string) []Listing {
	out := make([]Listing, 0, 1)
	for _, row := range listings {
		if strings.EqualFold(row.MIC, mic) {
			out = append(out, row)
		}
	}
	return out
}

// Place is the country phrase a sentence uses.
func Place(code string) (string, error) {
	switch strings.ToUpper(strings.TrimSpace(code)) {
	case "US":
		return "the United States", nil
	case "SE":
		return "Sweden", nil
	case "DE":
		return "Germany", nil
	case "UK", "GB":
		return "the United Kingdom", nil
	default:
		return "", fmt.Errorf("market %s has no name", code)
	}
}
