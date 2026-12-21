package securitymaster

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// ErrNoExchange is an OpenFIGI exchCode that is not in the map.
var ErrNoExchange = errors.New("openfigi exchCode has no mapping")

// ErrUnreachable is a timeout, a 5xx, or a 429 from OpenFIGI.
var ErrUnreachable = errors.New("openfigi is unreachable")

// ExchangePlace is where one ISIN's listing was placed.
type ExchangePlace struct {
	MIC      string
	Currency string
	Country  string
}

// ExchangePlacer asks OpenFIGI where an ISIN is listed. Tests set a fake.
type ExchangePlacer interface {
	Place(ctx context.Context, isin string) (ExchangePlace, error)
}

// Placed is one ISIN from a batched placement.
type Placed struct {
	ISIN  string
	Place ExchangePlace
	Err   error
}

// BatchPlacer places many ISINs in OpenFIGI-sized requests.
// placeUnknownExchanges uses it when the placer implements it.
type BatchPlacer interface {
	PlaceMany(ctx context.Context, isins []string) ([]Placed, error)
}

var (
	placeMu       sync.RWMutex
	currentPlacer ExchangePlacer
	currentMapper ISINMapper
)

// SetExchangePlacer replaces the ISIN placement lookup.
func SetExchangePlacer(p ExchangePlacer) func() {
	placeMu.Lock()
	previous := currentPlacer
	currentPlacer = p
	placeMu.Unlock()
	return func() {
		placeMu.Lock()
		currentPlacer = previous
		placeMu.Unlock()
	}
}

// CurrentExchangePlacer is nil when placement is not configured.
func CurrentExchangePlacer() ExchangePlacer {
	placeMu.RLock()
	defer placeMu.RUnlock()
	return currentPlacer
}

// SetMapper is the mapper create uses when it resolves an instrument itself.
func SetMapper(m ISINMapper) func() {
	placeMu.Lock()
	previous := currentMapper
	currentMapper = m
	placeMu.Unlock()
	return func() {
		placeMu.Lock()
		currentMapper = previous
		placeMu.Unlock()
	}
}

// CurrentMapper is nil in tests that do not resolve ISINs at create.
func CurrentMapper() ISINMapper {
	placeMu.RLock()
	defer placeMu.RUnlock()
	return currentMapper
}

// nonUSExchMIC is the OpenFIGI exchCode list for venues this process already
// names. Source: https://www.openfigi.com/about/exchange-codes (recorded
// 2026-12-13). US codes stay in exch_code_mic.
var nonUSExchMIC = map[string]string{
	"SS": "XSTO",
	"GY": "XETR",
	"LN": "XLON",
}

// PlaceExchCodes maps OpenFIGI exchCodes to one listing.
// An exchCode with no mapping fails the whole set, including when
// another code maps. No mapped code is ErrNoExchange. More than one
// country is ErrAmbiguous. The first MIC for that country is kept.
func PlaceExchCodes(ctx context.Context, conn postgres.Query, codes []string) (ExchangePlace, error) {
	seen := map[string]ExchangePlace{}
	var order []string
	var unmapped []string
	for _, code := range codes {
		mic, ok, err := micForExchCode(ctx, conn, code)
		if err != nil {
			return ExchangePlace{}, err
		}
		if !ok {
			unmapped = append(unmapped, code)
			continue
		}
		country, ok := MicCountry(mic)
		if !ok {
			unmapped = append(unmapped, code)
			continue
		}
		if _, dup := seen[country]; dup {
			continue
		}
		seen[country] = ExchangePlace{MIC: mic, Country: country, Currency: currencyFor(country)}
		order = append(order, country)
	}
	if len(unmapped) > 0 {
		return ExchangePlace{}, fmt.Errorf("openfigi exchCode has no mapping: %s", strings.Join(unmapped, ", "))
	}
	if len(order) == 0 {
		return ExchangePlace{}, ErrNoExchange
	}
	if len(order) > 1 {
		return ExchangePlace{}, ErrAmbiguous
	}
	return seen[order[0]], nil
}

func currencyFor(country string) string {
	switch country {
	case "US":
		return "USD"
	case "SE":
		return "SEK"
	case "DE":
		return "EUR"
	case "GB":
		return "GBP"
	default:
		return ""
	}
}

func micForExchCode(ctx context.Context, conn postgres.Query, code string) (string, bool, error) {
	if conn != nil {
		var mic *string
		err := conn.QueryRow(ctx, `SELECT mic FROM exch_code_mic WHERE exch_code = $1`, code).Scan(&mic)
		if err == nil {
			if mic == nil {
				return "", true, nil
			}
			return *mic, true, nil
		}
	}
	mic, ok := nonUSExchMIC[code]
	return mic, ok, nil
}
