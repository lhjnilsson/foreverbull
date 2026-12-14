package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/rs/zerolog/log"
)

// ChartMeta is the type, name, and listing date from one Yahoo chart read.
type ChartMeta struct {
	QuoteType string    `json:"quoteType"`
	Name      string    `json:"name"`
	ListedOn  time.Time `json:"listedOn"`
	// Close is not the rename check. CloseOn reads the session close and
	// the split ratios. ISIN is set only when a test chart carries one.
	Close float64 `json:"close"`
	ISIN  string  `json:"isin"`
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
// user sees. An accepted file ticker is stored, with its listing date,
// so a later run can name the instrument. The observation is stored too.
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
		if err := s.agree(ctx, backtest, symbol, symbol, "", found[i].ID, &windowStart, role, false, nil); err != nil {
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
	if linked, ok, err := s.resolver.LinkedTicker(ctx, isin); err != nil || ok {
		return linked, err
	}
	ticker, _, err := s.resolver.CurrentTicker(ctx, isin)
	return ticker, err
}

// ScreenHolding resolves one ISIN. A fund's holdings go through ScreenHoldings,
// which sends them in one batched lookup.
func (s *Screen) ScreenHolding(ctx context.Context, backtest, symbol, isin, company string) error {
	line := usercopy.HoldingLine{
		FileSymbol: symbol,
		ISIN:       isin,
		Company:    company,
		Currency:   "USD",
		AsOf:       time.Date(2022, 5, 31, 0, 0, 0, 0, time.UTC),
	}
	if priced, ok := s.charts.(interface{ HoldingPrice(string) float64 }); ok {
		line.UnitPrice = priced.HoldingPrice(isin)
	}
	if line.UnitPrice > 0 {
		line.Prices = []usercopy.PriceOn{{AsOf: line.AsOf, Unit: line.UnitPrice, Currency: "USD"}}
	}
	return s.ScreenHoldings(ctx, backtest, []usercopy.HoldingLine{line})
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
			if sentence := s.agree(ctx, backtest, listed[i].ID.Ticker, line.FileSymbol, line.ISIN, listed[i].ID, nil, usercopy.RoleHolding, true, datedPrices(line)); sentence != nil {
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
			// The US exchCode filter missed. A share-class or legal-name
			// link to the file ticker is a current US listing. Anything
			// else still goes to the unlisted check. A price check that
			// cannot run is its own sentence: it is not a delisting, and
			// it stores nothing.
			// A zero unit is not a Yahoo answer. The unlisted check still
			// decides a holding that published no price. A positive unit
			// whose chart cannot be read is its own sentence.
			var points []linkPrice
			if asked := positivePrices(datedPrices(line)); len(asked) > 0 {
				adjusted, priceErr := s.splitAdjusted(ctx, line.FileSymbol, asked)
				if priceErr != nil {
					sentences = append(sentences, priceRefusal(backtest, line.FileSymbol, priceErr))
					continue
				}
				points = adjusted
			}
			linked, ok, linkErr := s.resolver.linkFileTicker(ctx, line.ISIN, line.FileSymbol, line.Company, lineCurrency(line), points)
			if linkErr != nil {
				sentences = append(sentences, s.lookupSentence(backtest, line.FileSymbol, usercopy.RoleHolding, line.FileSymbol, "", linkErr).Error())
				continue
			}
			if linkErr == nil && ok {
				if sentence := s.agree(ctx, backtest, linked.Ticker, line.FileSymbol, line.ISIN, linked, nil, usercopy.RoleHolding, false, nil); sentence != nil {
					sentences = append(sentences, sentence.Error())
				}
				continue
			}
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

func positivePrices(points []usercopy.PriceOn) []usercopy.PriceOn {
	out := make([]usercopy.PriceOn, 0, len(points))
	for _, point := range points {
		if point.Unit > 0 {
			out = append(out, point)
		}
	}
	return out
}

func datedPrices(line usercopy.HoldingLine) []usercopy.PriceOn {
	if len(line.Prices) > 0 {
		return line.Prices
	}
	if !line.AsOf.IsZero() && line.UnitPrice > 0 {
		return []usercopy.PriceOn{{AsOf: line.AsOf, Unit: line.UnitPrice, Currency: line.Currency}}
	}
	return nil
}

func lineCurrency(line usercopy.HoldingLine) string {
	if strings.TrimSpace(line.Currency) != "" {
		return line.Currency
	}
	for _, point := range line.Prices {
		if strings.TrimSpace(point.Currency) != "" {
			return point.Currency
		}
	}
	return ""
}

func (s *Screen) splitAdjusted(ctx context.Context, symbol string, points []usercopy.PriceOn) ([]linkPrice, error) {
	if len(points) == 0 {
		return nil, nil
	}
	out := make([]linkPrice, 0, len(points))
	for _, point := range points {
		close, err := s.closeOn(ctx, symbol, point.AsOf)
		if err != nil {
			return nil, closeMiss{asOf: point.AsOf, err: err}
		}
		out = append(out, linkPrice{Unit: point.Unit, Close: close})
	}
	return out, nil
}

// closeMiss is a CloseOn failure for one holdings as-of.
type closeMiss struct {
	asOf time.Time
	err  error
}

func (e closeMiss) Error() string { return e.err.Error() }

func (e closeMiss) Unwrap() error { return e.err }

// priceRefusal is the user sentence when no cached close was stored.
// A chart with no close in the five-session lookback names the as-of.
// Any other failure, including 429, asks the user to wait.
func priceRefusal(name, symbol string, err error) string {
	var missed closeMiss
	if errors.As(err, &missed) && strings.Contains(missed.Error(), "has no close") {
		return usercopy.CloseOutsideLookback(name, symbol, missed.asOf)
	}
	return usercopy.CloseNotReturned(name, symbol)
}

// storedClose is one split-adjusted close for a symbol on a holdings as-of.
// The row is yahoo:chart, keyed by symbol and date. A row younger than
// identityTTL is used as it is. On a 429 or when Yahoo is unreachable, a
// stale row of any age is used and the staleness is logged.
type storedClose struct {
	Close float64 `json:"close"`
	AsOf  string  `json:"as_of"`
}

func closeKey(symbol string, on time.Time) string {
	return strings.ToUpper(strings.TrimSpace(symbol)) + "|" + on.UTC().Format(time.DateOnly)
}

func (s *Screen) closeOn(ctx context.Context, symbol string, on time.Time) (float64, error) {
	key := closeKey(symbol, on)
	var stale float64
	var staleAt time.Time
	var haveStale bool
	if s.resolver != nil && s.resolver.store != nil {
		obs, ok, err := s.resolver.store.NewestOK(ctx, chartResolver, key)
		if err != nil {
			return 0, err
		}
		if ok {
			var row storedClose
			if err := json.Unmarshal(obs.Response, &row); err == nil && row.Close > 0 && row.AsOf == on.UTC().Format(time.DateOnly) {
				if s.resolver.fresh(obs.FetchedAt) {
					return row.Close, nil
				}
				stale, staleAt, haveStale = row.Close, obs.FetchedAt, true
			}
		}
	}
	dated, ok := s.charts.(interface {
		CloseOn(context.Context, string, time.Time) (float64, error)
	})
	if !ok {
		err := fmt.Errorf("yahoo chart for %s couldn't be read", symbol)
		if haveStale && closeStaleOK(err) {
			s.logStaleClose(symbol, on, staleAt, err)
			return stale, nil
		}
		return 0, err
	}
	got, err := dated.CloseOn(ctx, symbol, on)
	if err != nil {
		if haveStale && closeStaleOK(err) {
			s.logStaleClose(symbol, on, staleAt, err)
			return stale, nil
		}
		return 0, err
	}
	if s.resolver != nil && s.resolver.store != nil {
		body, err := json.Marshal(storedClose{Close: got, AsOf: on.UTC().Format(time.DateOnly)})
		if err != nil {
			return 0, err
		}
		request, err := json.Marshal(map[string]string{"symbol": strings.ToUpper(strings.TrimSpace(symbol)), "as_of": on.UTC().Format(time.DateOnly)})
		if err != nil {
			return 0, err
		}
		if err := s.resolver.store.Insert(ctx, chartResolver, Observation{
			RequestKey: key,
			Request:    request,
			Status:     "ok",
			Response:   body,
			FetchedAt:  s.resolver.clock().UTC(),
		}); err != nil {
			return 0, err
		}
	}
	return got, nil
}

// closeStaleOK is a 429 or Yahoo being unreachable. A chart that has no
// close, or a 404, is an answer, so a stored close is not used.
func closeStaleOK(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var status *marketdata.StatusError
	if errors.As(err, &status) {
		return status.Code == http.StatusTooManyRequests || status.Code >= 500
	}
	msg := err.Error()
	if strings.Contains(msg, "has no close") || strings.Contains(msg, "couldn't be read") {
		return false
	}
	return strings.Contains(msg, "chart for ")
}

func (s *Screen) logStaleClose(symbol string, on, fetched time.Time, cause error) {
	msg := "yahoo chart is unreachable; using the stale stored close"
	var status *marketdata.StatusError
	if errors.As(cause, &status) && status.Code == http.StatusTooManyRequests {
		msg = "yahoo chart rate limited the request; using the stale stored close"
	}
	s.log.info().Str("symbol", strings.ToUpper(strings.TrimSpace(symbol))).
		Str("as_of", on.UTC().Format(time.DateOnly)).
		Time("fetched_at", fetched.UTC()).
		Dur("age", s.resolver.clock().Sub(fetched)).
		Msg(msg)
}

func (s *Screen) acceptRename(ctx context.Context, backtest, yahooSymbol, fileSymbol, isin, yahooName string, id Identity, points []usercopy.PriceOn) error {
	miss := errors.New(usercopy.NameDisagreement(backtest, yahooSymbol, yahooName, id.Name, usercopy.RoleHolding, fileSymbol, id.Ticker))
	asked := positivePrices(points)
	if len(asked) == 0 {
		return miss
	}
	adjusted, err := s.splitAdjusted(ctx, yahooSymbol, asked)
	if err != nil {
		// A 429 or a missing session did not compare a price. It is
		// not a name mismatch. A stored close was already used when
		// one existed.
		return errors.New(priceRefusal(backtest, yahooSymbol, err))
	}
	if !pricesAgreeAll(adjusted) {
		return miss
	}
	evidence := make([]string, len(points))
	for i, point := range points {
		evidence[i] = fmt.Sprintf("%s unit %.4f close %.4f", point.AsOf.Format(time.DateOnly), point.Unit, adjusted[i].Close)
	}
	text := strings.Join(evidence, "; ")
	log.Info().Str("backtest", backtest).Str("symbol", yahooSymbol).Str("isin", isin).Str("evidence", text).
		Msg("accepted a rename because the unit price matches the split-adjusted close")
	if err = s.recordRename(ctx, isin, text, id); err != nil {
		return err
	}
	return nil
}

const renameResolver = "rename"

func (s *Screen) recordRename(ctx context.Context, isin, evidence string, id Identity) error {
	if s.resolver == nil || s.resolver.store == nil {
		return nil
	}
	body, err := json.Marshal(map[string]string{
		"ticker": id.Ticker, "name": id.Name, "evidence": evidence,
	})
	if err != nil {
		return err
	}
	return s.resolver.store.Insert(ctx, renameResolver, Observation{
		RequestKey: normalizeISIN(isin),
		Request:    body,
		Status:     "ok",
		Response:   body,
		FetchedAt:  time.Now(),
	})
}

func (s *Screen) agree(ctx context.Context, backtest, yahooSymbol, fileSymbol, isin string, id Identity, window *time.Time, role usercopy.Role, allowRename bool, points []usercopy.PriceOn) error {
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
		// The share-class FIGI is OpenFIGI's own ticker, so it is not
		// evidence of a rename. Every as-of date has to be within 2% of
		// CloseOn for that date. One date outside 2% refuses the rename.
		if allowRename {
			return s.acceptRename(ctx, backtest, yahooSymbol, fileSymbol, isin, chart.Name, id, points)
		}
		return errors.New(usercopy.NameDisagreement(backtest, yahooSymbol, chart.Name, id.Name, role, fileSymbol, id.Ticker))
	}
	if window != nil && !ListedOnOrBefore(chart.ListedOn, *window) {
		return errors.New(usercopy.ListedAfterWindow(backtest, yahooSymbol, dateOnly(chart.ListedOn).Format(time.DateOnly), dateOnly(*window).Format(time.DateOnly)))
	}
	s.noteFileTicker(ctx, fileSymbol, isin, id, chart.ListedOn)
	return nil
}

// noteFileTicker remembers a file ticker the screen accepted. Holdings
// already have an instrument from their ISIN. The create transaction
// writes the remembered tickers only after every symbol is accepted.
func (s *Screen) noteFileTicker(ctx context.Context, fileSymbol, isin string, id Identity, listed time.Time) {
	if strings.TrimSpace(isin) != "" || s == nil {
		return
	}
	securitymaster.NoteAccepted(ctx, securitymaster.ScreenedTicker{
		Symbol:         fileSymbol,
		Name:           id.Name,
		ShareClassFIGI: id.ShareClassFIGI,
		CompositeFIGI:  id.CompositeFIGI,
		ListedOn:       listed,
	})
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
