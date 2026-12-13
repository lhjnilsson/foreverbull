package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
)

// ChartMeta is the type, name, and listing date from one Yahoo chart read.
type ChartMeta struct {
	QuoteType string    `json:"quoteType"`
	Name      string    `json:"name"`
	ListedOn  time.Time `json:"listedOn"`
	Close     float64   `json:"close"`
	ISIN      string    `json:"isin"`
}

// chartResolver is the resolver_observation name for one Yahoo chart read.
const chartResolver = "yahoo:chart"

// Charts is one Yahoo chart read per ticker. The chart endpoint names the
// type, the long name, and the first trade date, and it does not take a
// crumb. It is one symbol per request: there is no batch meta call.
type Charts interface {
	Chart(ctx context.Context, symbol string) (ChartMeta, error)
}

// Screen is the create-time check. A disagreement is the sentence the
// user sees. Nothing else is stored by the screen; the observation is.
type Screen struct {
	resolver *Resolver
	charts   Charts
	log      componentLog
}

// NewScreen checks identities with resolver and charts.
func NewScreen(resolver *Resolver, charts Charts) *Screen {
	return &Screen{resolver: resolver, charts: charts, log: processLog()}
}

// ScreenTicker runs the type, name, and listing-date checks on the ticker
// as written. windowStart is the backtest's first day. role chooses the
// sentence's last line.
func (s *Screen) ScreenTicker(ctx context.Context, backtest, symbol string, windowStart time.Time, role usercopy.Role) error {
	return s.ScreenTickers(ctx, backtest, []string{symbol}, windowStart, role)
}

// ScreenTickers runs the type, name, and listing-date checks. Ticker
// lookups that are not already fresh go out 10 per request without a key
// and 100 with one. Yahoo's chart is still one symbol per request.
func (s *Screen) ScreenTickers(ctx context.Context, backtest string, symbols []string, windowStart time.Time, role usercopy.Role) error {
	if len(symbols) == 0 {
		return nil
	}
	if s == nil || s.resolver == nil || s.charts == nil {
		return errors.New(usercopy.IdentityUnreachable(backtest, symbols[0]))
	}
	asked := make([]string, 0, len(symbols))
	seen := make(map[string]struct{}, len(symbols))
	for _, symbol := range symbols {
		symbol = strings.TrimSpace(symbol)
		if symbol == "" {
			continue
		}
		key := strings.ToUpper(symbol)
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		asked = append(asked, symbol)
	}
	if len(asked) == 0 {
		return nil
	}
	found := s.resolver.ResolveTickers(ctx, asked)
	if len(found) != len(asked) {
		return errors.New(usercopy.IdentityUnreachable(backtest, asked[0]))
	}
	var sentences []string
	for i, symbol := range asked {
		if err := found[i].Err; err != nil {
			sentences = append(sentences, s.lookupSentence(backtest, symbol, role, symbol, symbol, err).Error())
			continue
		}
		if err := s.agree(ctx, backtest, symbol, symbol, found[i].ID, &windowStart, role, false); err != nil {
			sentences = append(sentences, err.Error())
		}
	}
	return joinScreenErrors(sentences)
}

// CurrentTicker is the ISIN's current ticker. A stored answer younger than
// a day is used as it is.
func (s *Screen) CurrentTicker(ctx context.Context, isin string) (string, error) {
	if s == nil || s.resolver == nil {
		return "", errors.New("openfigi is not configured")
	}
	ticker, _, err := s.resolver.CurrentTicker(ctx, isin)
	return ticker, err
}

// ScreenHolding resolves one ISIN. A fund's holdings go through ScreenHoldings,
// which sends them in one batched lookup.
func (s *Screen) ScreenHolding(ctx context.Context, backtest, symbol, isin, company string) error {
	return s.ScreenHoldings(ctx, backtest, []usercopy.HoldingLine{{
		FileSymbol: symbol,
		ISIN:       isin,
		Company:    company,
	}})
}

// ScreenHoldings resolves every ISIN in one batched lookup, then reads one
// Yahoo chart per current ticker. The file ticker is not sent to Yahoo.
// The listing date is not checked: the dated ISIN is the evidence.
func (s *Screen) ScreenHoldings(ctx context.Context, backtest string, lines []usercopy.HoldingLine) error {
	if len(lines) == 0 {
		return nil
	}
	if s == nil || s.resolver == nil || s.charts == nil {
		return errors.New(usercopy.IdentityUnreachable(backtest, lines[0].FileSymbol))
	}
	isins := make([]string, len(lines))
	for i, line := range lines {
		isins[i] = line.ISIN
	}
	listed := s.resolver.ResolveISINs(ctx, isins)
	unlistedAt := make([]int, 0)
	sentences := make([]string, 0)
	for i, line := range lines {
		err := listed[i].Err
		if err == nil {
			if sentence := s.agree(ctx, backtest, listed[i].ID.Ticker, line.FileSymbol, listed[i].ID, nil, usercopy.RoleHolding, true); sentence != nil {
				sentences = append(sentences, sentence.Error())
			}
			continue
		}
		// A timeout, a 5xx, or a 429 is not a new answer. Reuse a stored
		// listed no_match, then the stored unlisted ok, which is the
		// same delisted result as the online run. With neither, the
		// caller hears that OpenFIGI could not be repeated.
		if errors.Is(err, ErrUnreachable) || errors.Is(err, ErrRateLimited) {
			reused, readErr := s.resolver.hasNoMatch(ctx, line.ISIN)
			if readErr != nil {
				return readErr
			}
			if !reused {
				sentences = append(sentences, s.lookupSentence(backtest, line.FileSymbol, usercopy.RoleHolding, line.FileSymbol, "", err).Error())
				continue
			}
			unlistedAt = append(unlistedAt, i)
			continue
		}
		if errors.Is(err, ErrNoMatch) {
			unlistedAt = append(unlistedAt, i)
			continue
		}
		sentences = append(sentences, s.lookupSentence(backtest, line.FileSymbol, usercopy.RoleHolding, line.FileSymbol, "", err).Error())
	}
	if len(unlistedAt) > 0 {
		ask := make([]string, len(unlistedAt))
		for n, i := range unlistedAt {
			ask[n] = lines[i].ISIN
		}
		found := s.resolver.ResolveUnlistedMany(ctx, ask)
		for n, i := range unlistedAt {
			line := lines[i]
			if found[n].Err == nil {
				sentences = append(sentences, usercopy.NoLongerListed(backtest, line.FileSymbol, line.ISIN, line.Company))
				continue
			}
			sentences = append(sentences, s.lookupSentence(backtest, line.FileSymbol, usercopy.RoleHolding, line.FileSymbol, "", found[n].Err).Error())
		}
	}
	return joinScreenErrors(sentences)
}

// joinScreenErrors shows the first 10 causes, then how to see the rest.
func joinScreenErrors(sentences []string) error {
	if len(sentences) == 0 {
		return nil
	}
	const maxCauses = 10
	if len(sentences) <= maxCauses {
		return errors.New(strings.Join(sentences, "\n"))
	}
	shown := append([]string{}, sentences[:maxCauses]...)
	shown = append(shown, usercopy.MoreCauses(len(sentences)-maxCauses))
	return errors.New(strings.Join(shown, "\n"))
}

func (s *Screen) agree(ctx context.Context, backtest, yahooSymbol, fileSymbol string, id Identity, window *time.Time, role usercopy.Role, allowRename bool) error {
	// One chart read covers the type, the name, and the listing date.
	chart, err := s.readChart(ctx, yahooSymbol)
	if err != nil {
		var missing *marketdata.ChartFieldError
		if errors.As(err, &missing) {
			return errors.New(usercopy.ChartAnswerMissing(backtest, yahooSymbol, missing.Field))
		}
		return errors.New(usercopy.QuoteUnavailable(backtest, yahooSymbol))
	}
	match, typeErr := TypesMatch(chart.QuoteType, id.SecurityType, id.SecurityType2)
	if typeErr != nil || !match {
		openType := id.SecurityType2
		if chart.QuoteType == "ETF" {
			openType = id.SecurityType
		}
		return errors.New(usercopy.TypeDisagreement(backtest, yahooSymbol, chart.QuoteType, openType, role, fileSymbol, id.Ticker))
	}
	if !NamesMatch(chart.Name, id.Name) {
		// A rename keeps the share class. The name check stays. The
		// ticker lookup has to return this identity's share class.
		if allowRename && s.sameShareClass(ctx, yahooSymbol, id) {
			return nil
		}
		return errors.New(usercopy.NameDisagreement(backtest, yahooSymbol, chart.Name, id.Name, role, fileSymbol, id.Ticker))
	}
	if window == nil {
		return nil
	}
	if !ListedOnOrBefore(chart.ListedOn, *window) {
		return errors.New(usercopy.ListedAfterWindow(backtest, yahooSymbol, dateOnly(chart.ListedOn).Format(time.DateOnly), dateOnly(*window).Format(time.DateOnly)))
	}
	return nil
}

// sameShareClass is true when OpenFIGI's ticker row carries this
// identity's share-class FIGI. That is the rename: the name moved,
// the share class did not.
func (s *Screen) sameShareClass(ctx context.Context, symbol string, id Identity) bool {
	if s == nil || s.resolver == nil || id.ShareClassFIGI == "" {
		return false
	}
	got, err := s.resolver.ResolveTicker(ctx, symbol)
	if err != nil {
		return false
	}
	return got.ShareClassFIGI == id.ShareClassFIGI
}

func (s *Screen) readChart(ctx context.Context, symbol string) (ChartMeta, error) {
	key := strings.ToUpper(strings.TrimSpace(symbol))
	var stale ChartMeta
	var haveStale bool
	if s.resolver != nil && s.resolver.store != nil {
		obs, ok, err := s.resolver.store.NewestOK(ctx, chartResolver, key)
		if err != nil {
			return ChartMeta{}, err
		}
		if ok {
			var meta ChartMeta
			if err := json.Unmarshal(obs.Response, &meta); err == nil && meta.QuoteType != "" && meta.Name != "" && !meta.ListedOn.IsZero() {
				if s.resolver.fresh(obs.FetchedAt) {
					return meta, nil
				}
				stale, haveStale = meta, true
			}
		}
	}
	meta, err := s.charts.Chart(ctx, symbol)
	if err != nil {
		if haveStale && chartStaleOK(err) {
			s.logChartStored(key, err)
			return stale, nil
		}
		return ChartMeta{}, err
	}
	if s.resolver != nil && s.resolver.store != nil {
		raw, err := json.Marshal(meta)
		if err != nil {
			return ChartMeta{}, err
		}
		request, err := json.Marshal(map[string]string{"symbol": key})
		if err != nil {
			return ChartMeta{}, err
		}
		now := time.Now
		if s.resolver.now != nil {
			now = s.resolver.now
		}
		if err := s.resolver.store.Insert(ctx, chartResolver, Observation{
			RequestKey: key,
			Request:    request,
			Status:     "ok",
			Response:   raw,
			FetchedAt:  now().UTC(),
		}); err != nil {
			return ChartMeta{}, err
		}
	}
	return meta, nil
}

func chartStaleOK(err error) bool {
	var missing *marketdata.ChartFieldError
	if errors.As(err, &missing) {
		return false
	}
	var status *marketdata.StatusError
	if errors.As(err, &status) {
		return status.Code == http.StatusTooManyRequests || status.Code >= 500
	}
	return true
}

func (s *Screen) logChartStored(symbol string, cause error) {
	msg := "yahoo chart is unreachable; using the stored chart"
	var status *marketdata.StatusError
	if errors.As(cause, &status) && status.Code == http.StatusTooManyRequests {
		msg = "yahoo chart rate limited the request; using the stored chart"
	}
	s.log.info().Str("symbol", symbol).Msg(msg)
}

func (s *Screen) lookupSentence(backtest, symbol string, role usercopy.Role, fileSymbol, ticker string, err error) error {
	switch {
	case errors.Is(err, ErrRateLimited):
		return errors.New(usercopy.IdentityRateLimited(backtest, symbol))
	case errors.Is(err, ErrKeyRejected):
		return errors.New(usercopy.IdentityKeyRejected(backtest, symbol))
	case errors.Is(err, ErrRejected):
		return errors.New(usercopy.IdentityRequestRejected(backtest, symbol))
	case errors.Is(err, ErrUnreachable):
		return errors.New(usercopy.IdentityUnreachable(backtest, symbol))
	case errors.Is(err, ErrAmbiguous):
		return errors.New(usercopy.AmbiguousIdentity(backtest, symbol, role, fileSymbol, ticker))
	case errors.Is(err, ErrNoMatch):
		return errors.New(usercopy.NoIdentity(backtest, symbol, role, fileSymbol, ticker))
	default:
		s.log.error().Err(err).Str("symbol", symbol).Msg("identity lookup failed")
		return errors.New(usercopy.IdentityRequestRejected(backtest, symbol))
	}
}
