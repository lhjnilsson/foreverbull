package finance

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/ticker"
	"github.com/rs/zerolog/log"
)

// IdentityScreen is the create-time FIGI check. The process sets it before
// it serves. Tests replace it and restore the previous one.
type IdentityScreen interface {
	ScreenHoldings(ctx context.Context, backtest string, lines []usercopy.HoldingLine) error
	ScreenTicker(ctx context.Context, backtest, symbol string, windowStart time.Time, role usercopy.Role) error
	ScreenTickers(ctx context.Context, backtest string, symbols []string, windowStart time.Time, role usercopy.Role) error
	CurrentTicker(ctx context.Context, isin string) (string, error)
}

var (
	screenMu      sync.RWMutex
	currentScreen IdentityScreen
)

// SetIdentityScreen replaces the create-time check and returns a restore.
func SetIdentityScreen(screen IdentityScreen) func() {
	screenMu.Lock()
	previous := currentScreen
	currentScreen = screen
	screenMu.Unlock()
	return func() {
		screenMu.Lock()
		currentScreen = previous
		screenMu.Unlock()
	}
}

// ValidTicker is the symbol shape a download will ask a provider for.
func ValidTicker(symbol string) bool {
	return ticker.Valid(symbol)
}

// ListingTicker is the current ticker create may ask Yahoo about. A lookup
// error, an empty ticker, or a ticker outside the symbol pattern is one of
// the identity sentences. The provider's text stays in the log. symbol is
// the file ticker, and the sentence clips it.
func ListingTicker(name, symbol, current string, err error) (string, error) {
	if err != nil {
		log.Error().Err(err).Str("backtest", name).Str("symbol", symbol).
			Msg("current ticker lookup failed")
		return "", errors.New(listingIdentitySentence(name, symbol, err))
	}
	// OpenFIGI writes one share class with a slash (BRK/B). Only that
	// shape becomes the dash form Yahoo is asked for (BRK-B). Any other
	// slash is not a ticker.
	yahoo, ok := mapping.YahooFromOpenFIGI(current)
	if !ok || !ticker.Valid(yahoo) {
		log.Warn().Str("backtest", name).Str("symbol", symbol).
			Str("provider_symbol", ticker.Logged(current)).
			Msg("openfigi returned a ticker outside the symbol pattern")
		return "", errors.New(usercopy.NoIdentity(name, symbol, usercopy.RoleHolding, symbol, ""))
	}
	return yahoo, nil
}

func listingIdentitySentence(name, symbol string, err error) string {
	switch {
	case errors.Is(err, openfigi.ErrRateLimited):
		return usercopy.IdentityRateLimited(name, symbol)
	case errors.Is(err, openfigi.ErrKeyRejected):
		return usercopy.IdentityKeyRejected(name, symbol)
	case errors.Is(err, openfigi.ErrRejected):
		return usercopy.IdentityRequestRejected(name, symbol)
	case errors.Is(err, openfigi.ErrUnreachable):
		return usercopy.IdentityUnreachable(name, symbol)
	case errors.Is(err, openfigi.ErrAmbiguous):
		return usercopy.AmbiguousIdentity(name, symbol, usercopy.RoleHolding, symbol, "")
	case errors.Is(err, openfigi.ErrNoMatch):
		return usercopy.NoIdentity(name, symbol, usercopy.RoleHolding, symbol, "")
	default:
		return usercopy.IdentityRequestRejected(name, symbol)
	}
}

// CurrentIdentityScreen is the check create runs. Nil means the process
// has not configured one; unit tests leave it nil.
func CurrentIdentityScreen() IdentityScreen {
	screenMu.RLock()
	defer screenMu.RUnlock()
	return currentScreen
}

// yahooQuotes is the Yahoo cross-check the screen uses. It does not resolve
// a FIGI, so a holdings file's old ticker is never requested here unless
// the screen asks for it.
type yahooQuotes struct {
	client *marketdata.YahooClient
}

func (q yahooQuotes) Chart(ctx context.Context, symbol string) (openfigi.ChartMeta, error) {
	kind, name, listed, err := q.client.ChartIdentity(ctx, symbol)
	if err != nil {
		return openfigi.ChartMeta{}, err
	}
	return openfigi.ChartMeta{QuoteType: kind, Name: name, ListedOn: listed}, nil
}

// CloseOn is Yahoo's split-adjusted close on the holding's as-of date.
func (q yahooQuotes) CloseOn(ctx context.Context, symbol string, on time.Time) (float64, error) {
	return q.client.CloseOn(ctx, symbol, on)
}

// ClosesOn is one chart for every holdings date of symbol.
func (q yahooQuotes) ClosesOn(ctx context.Context, symbol string, dates []time.Time) ([]float64, error) {
	return q.client.ClosesOn(ctx, symbol, dates)
}

// ParseChartIdentity reads the type, the long name, and the listing date
// from one Yahoo chart body, using the same parser as ChartIdentity.
func ParseChartIdentity(symbol string, body []byte) (quoteType, name string, listed time.Time, err error) {
	return marketdata.ChartIdentityFromChart(symbol, body)
}

// ChartLookup is one Yahoo chart read. Tests pass a recorded transport.
type ChartLookup func(ctx context.Context, symbol string) (quoteType, name string, listed time.Time, err error)

// NewIdentityScreen builds the create-time check against an OpenFIGI URL and
// a chart lookup. The HTTP chart client lives in the test that records it.
func NewIdentityScreen(pool *pgxpool.Pool, openFIGIURL string, lookup ChartLookup) (IdentityScreen, error) {
	client, err := openfigi.NewClient(openfigi.ClientOptions{BaseURL: openFIGIURL})
	if err != nil {
		return nil, err
	}
	resolver := openfigi.NewResolver(client, openfigi.PG{Conn: pool})
	resolver.UseManual(manualPins{conn: pool})
	return openfigi.NewScreen(resolver, chartLookup(lookup)), nil
}

type chartLookup ChartLookup

func (f chartLookup) Chart(ctx context.Context, symbol string) (openfigi.ChartMeta, error) {
	if f == nil {
		return openfigi.ChartMeta{}, errors.New("yahoo chart is not configured")
	}
	kind, name, listed, err := f(ctx, symbol)
	if err != nil {
		return openfigi.ChartMeta{}, err
	}
	return openfigi.ChartMeta{QuoteType: kind, Name: name, ListedOn: listed}, nil
}
