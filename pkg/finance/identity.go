package finance

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
)

// IdentityScreen is the create-time FIGI check. The process sets it before
// it serves. Tests replace it and restore the previous one.
type IdentityScreen interface {
	ScreenHolding(ctx context.Context, backtest, symbol, isin, company string) error
	ScreenHoldings(ctx context.Context, backtest string, lines []usercopy.HoldingLine) error
	ScreenTicker(ctx context.Context, backtest, symbol string, windowStart time.Time, role usercopy.Role) error
	ScreenTickers(ctx context.Context, backtest string, symbols []string, windowStart time.Time, role usercopy.Role) error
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
	return openfigi.NewScreen(openfigi.NewResolver(client, openfigi.PG{Conn: pool}), chartLookup(lookup)), nil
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
