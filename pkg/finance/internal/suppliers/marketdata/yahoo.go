package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	"github.com/rs/zerolog/log"
	"golang.org/x/sync/errgroup"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	bufferSize = 128
)

// defaultYahooChartURL is the chart endpoint; the symbol is appended to it.
const defaultYahooChartURL = "https://query2.finance.yahoo.com/v8/finance/chart/"

// defaultYahooQuoteURL is the quote summary endpoint; the symbol is appended to it.
const defaultYahooQuoteURL = "https://query2.finance.yahoo.com/v10/finance/quoteSummary/"

// defaultYahooSearchURL is the asset search endpoint; the query goes in q.
const defaultYahooSearchURL = "https://query2.finance.yahoo.com/v1/finance/search"

// yahooHTTPTimeout bounds every Yahoo request, so a provider that stops
// answering fails the symbol instead of hanging the download.
const yahooHTTPTimeout = 30 * time.Second

// quoteBodyLimit caps a quote or search body read into memory.
const quoteBodyLimit = 1 << 20

// yahooHTTPClient is shared by every YahooClient that does not set its own.
var yahooHTTPClient = &http.Client{Timeout: yahooHTTPTimeout}

type YahooClient struct {
	cookie string
	crumb  string
	// chartURL, quoteURL and searchURL replace the defaults so unit
	// tests stay off the network.
	chartURL  string
	quoteURL  string
	searchURL string
	// openfigi is the equity identity gate. Nil refuses an equity: the
	// process sets it before serving.
	openfigi OpenFIGIGate
	// httpClient replaces the shared client, so tests can use a short timeout.
	httpClient *http.Client
	// now replaces the clock, so tests can fix today's session.
	now func() time.Time
	// limiter spaces the Yahoo requests. Nil means the process-wide Yahoo
	// limiter; tests set their own.
	limiter *requestLimiter
}

// OpenFIGIGate is the equity identity check and the ISIN-to-current-ticker
// lookup. The process sets one on the Yahoo client before serving.
type OpenFIGIGate interface {
	Gate(ctx context.Context, symbol, quoteType, name string) error
	CurrentTicker(ctx context.Context, isin string) (ticker, name string, err error)
	// WarmTickers resolves every ticker in one batched lookup before a
	// download asks for each symbol.
	WarmTickers(ctx context.Context, tickers []string) error
}

// WarmTickers resolves the download's tickers in one batched lookup.
func (y *YahooClient) WarmTickers(ctx context.Context, tickers []string) error {
	if y == nil || y.openfigi == nil {
		return errors.New("openfigi is not configured")
	}
	return y.openfigi.WarmTickers(ctx, tickers)
}

// UseOpenFIGI sets the identity gate used by GetAsset and by an ISIN search.
func (y *YahooClient) UseOpenFIGI(gate OpenFIGIGate) {
	if y != nil {
		y.openfigi = gate
	}
}

// baseClient sends without the Yahoo limiter.
func (y *YahooClient) baseClient() *http.Client {
	if y.httpClient != nil {
		return y.httpClient
	}
	return yahooHTTPClient
}

// client sends through the Yahoo limiter, shared by every download and
// ingest, with the base client's timeout and transport.
func (y *YahooClient) client() *http.Client {
	base := y.baseClient()
	limiter := y.limiter
	if limiter == nil {
		limiter = limiterFor("yahoo")
	}
	return &http.Client{
		Timeout:   base.Timeout,
		Transport: newLimitedTransport("yahoo", limiter, base.Transport, rateLimitRetries),
	}
}

func (y *YahooClient) yahooTicker(symbol string) (string, error) {
	// The provider spelling comes only from the stored ticker. A class
	// taught earlier is not a second spelling.
	formatted, err := mapping.FormatProvider("yahoo", symbol, "")
	if err != nil {
		return "", err
	}
	return formatted, nil
}

// ChartClient is a Yahoo client that reads charts from raw. The identity
// screen uses the same CloseOn and ChartIdentity methods.
func ChartClient(raw string) *YahooClient {
	if raw == "" {
		raw = defaultYahooChartURL
	}
	return &YahooClient{chartURL: raw}
}

func NewYahooClient() (supplier.Marketdata, error) {
	yahoo := &YahooClient{}

	// The cookie and crumb are fetched once at startup, before any request
	// ctx exists.
	ctx := context.Background()
	rsp, err := yahoo.doRequest(ctx, "https://fc.yahoo.com")
	if err != nil {
		return nil, fmt.Errorf("error making request: %w", err)
	}

	defer rsp.Body.Close()

	yahoo.cookie = rsp.Header.Get("Set-Cookie")

	rsp, err = yahoo.doRequest(ctx, "https://query2.finance.yahoo.com/v1/test/getcrumb")
	if err != nil {
		return nil, err
	}
	defer rsp.Body.Close()

	buffer := make([]byte, bufferSize)

	length, err := rsp.Body.Read(buffer)
	if err != nil {
		return nil, fmt.Errorf("error reading response: %w", err)
	}

	yahoo.crumb = string(buffer[:length])

	return yahoo, nil
}

func (y *YahooClient) doRequest(ctx context.Context, rawURL string, params ...string) (*http.Response, error) {
	// ctx is the caller's request ctx, so a cancelled download stops this
	// request; the client timeout still bounds it.
	reqURL, err := requestURL(rawURL, y.crumb, params...)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL, nil)
	if err != nil {
		return nil, fmt.Errorf("error creating request: %w", err)
	}

	req.Header.Add("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")

	if y.cookie != "" {
		req.Header.Add("Cookie", y.cookie)
	}

	rsp, err := y.client().Do(req)
	if err != nil {
		return nil, fmt.Errorf("error making request: %w", err)
	}
	return rsp, nil
}

type AssetResponse struct {
	QuoteSummary struct {
		Result []struct {
			AssetProfile struct{} `json:"assetProfile"`
			QuoteType    struct {
				Exchange  string `json:"exchange"`
				Symbol    string `json:"symbol"`
				QuoteType string `json:"quoteType"`
				ShortName string `json:"shortName"`
				LongName  string `json:"longName"`
			} `json:"quoteType"`
		} `json:"result"`
		Error struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"quoteSummary"`
}

// GetAsset asks Yahoo for the symbol it was given. A share class is
// passed already spelled for Yahoo (BRK-B). A joined BRKB is not
// rewritten. The asset row is stored under the folded name.
func (y *YahooClient) GetAsset(ctx context.Context, symbol string) (*pb.Asset, error) {
	quoteURL := y.quoteURL
	if quoteURL == "" {
		quoteURL = defaultYahooQuoteURL
	}
	asked, err := y.yahooTicker(symbol)
	if err != nil {
		return nil, err
	}
	resp, err := y.doRequest(ctx, quoteURL+url.PathEscape(asked), "modules=quoteType")
	if err != nil {
		return nil, fmt.Errorf("error: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, quoteBodyLimit))
	if err != nil {
		return nil, fmt.Errorf("error reading response: %w", err)
	}
	// A bot-check page is a failed request, including when the status is 200
	// or the body mentions a missing quote. It is not "Yahoo doesn't know
	// this ticker".
	if err := blockedError("yahoo", symbol, resp.Header.Get("Content-Type"), body); err != nil {
		return nil, err
	}
	// Only 200 and 404 can be Yahoo's answer that the ticker is unknown.
	// Any other status is a failed request, whatever the body says.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return nil, fmt.Errorf("fail to get asset for symbol %s: HTTP %s", symbol, resp.Status)
	}

	data := AssetResponse{}
	if err := json.Unmarshal(body, &data); err != nil {
		// A 404 is Yahoo's answer that the ticker is unknown even when the
		// body is not the quote summary. Any other status that will not
		// decode is a failed request.
		if resp.StatusCode == http.StatusNotFound {
			return nil, unknownSymbol("")
		}
		return nil, fmt.Errorf("error decoding response: %w", err)
	}
	if unknown, text := unknownQuoteSummary(resp.StatusCode, data); unknown {
		return nil, unknownSymbol(text)
	}
	if data.QuoteSummary.Error.Code != "" {
		return nil, fmt.Errorf("%v", data.QuoteSummary.Error.Description)
	}
	if len(data.QuoteSummary.Result) == 0 {
		return nil, fmt.Errorf("no results found")
	}

	asset := pb.Asset{
		Symbol: data.QuoteSummary.Result[0].QuoteType.Symbol,
		Name:   data.QuoteSummary.Result[0].QuoteType.LongName,
		ISIN:   "",
	}

	// An equity is accepted only when it resolves to one US share class and
	// the Yahoo name and type agree. The FIGI is not stored on the asset.
	quoteType := data.QuoteSummary.Result[0].QuoteType.QuoteType
	if quoteType == "EQUITY" {
		if y.openfigi == nil {
			return nil, fmt.Errorf("error identifying symbol %s: openfigi is not configured", asset.Symbol)
		}
		if err := y.openfigi.Gate(ctx, asset.Symbol, quoteType, asset.Name); err != nil {
			return nil, fmt.Errorf("error identifying symbol %s: %w", asset.Symbol, err)
		}
	}
	if asked != strings.ToUpper(strings.TrimSpace(symbol)) || parseShareClass(symbol) {
		asset.Symbol = strings.ToUpper(strings.TrimSpace(symbol))
	}

	return &asset, nil
}

// canonicalISIN reports a 12-character ISIN. A ticker is not one.
func canonicalISIN(value string) (string, bool) {
	value = strings.ToUpper(strings.TrimSpace(value))
	if len(value) != 12 {
		return "", false
	}
	for _, r := range value[:11] {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return "", false
		}
	}
	if value[11] < '0' || value[11] > '9' {
		return "", false
	}
	return value, true
}

func (m *YahooClient) SearchAsset(ctx context.Context, q string) ([]*pb.Asset, error) {
	if isin, ok := canonicalISIN(q); ok && m.openfigi != nil {
		ticker, name, err := m.openfigi.CurrentTicker(ctx, isin)
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(ticker) == "" {
			return nil, fmt.Errorf("openfigi returned no ticker for %s", isin)
		}
		return []*pb.Asset{{Symbol: ticker, Name: name, ISIN: isin}}, nil
	}
	symbols, err := m.searchSymbols(ctx, q)
	if err != nil {
		return nil, err
	}

	assets := make([]*pb.Asset, 0)
	for _, symbol := range symbols {
		a, err := m.GetAsset(ctx, symbol)
		if errors.Is(err, ErrNoIdentity) {
			// An equity without an ISIN can't match the search by
			// identity, so it is a known non-match, not a failure.
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("error getting asset: %w", err)
		}
		assets = append(assets, a)
	}
	return assets, nil
}

// SearchSymbols is the search that separates "nothing listed" from a failed
// request. An empty slice is nothing listed. An error is a failed request.
func (m *YahooClient) SearchSymbols(ctx context.Context, q string) ([]string, error) {
	return m.searchSymbols(ctx, q)
}

// searchSymbols is the search that separates "nothing listed" from a failed
// request. An empty quotes array is nothing listed. A missing quotes field,
// a null, or a non-200 is a failed request: it is not "not found".
func (m *YahooClient) searchSymbols(ctx context.Context, q string) ([]string, error) {
	symbol := strings.ToUpper(strings.TrimSpace(q))
	resp, err := m.doRequest(ctx, m.searchRequestURL(q))
	if err != nil {
		return nil, lookupTransport("search", symbol, ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		log.Warn().Err(err).Str("symbol", symbol).Msg("yahoo search response couldn't be read")
		return nil, fmt.Errorf("yahoo search for %s couldn't be read", symbol)
	}
	// A bot-check page is a failed lookup, including when the status is 200.
	if err := blockedError("yahoo", symbol, resp.Header.Get("Content-Type"), body); err != nil {
		log.Warn().Str("symbol", symbol).Msg("yahoo search answered with a bot check")
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, lookupStatus("search", symbol, resp.StatusCode, resp.Status)
	}
	found, err := parseSearchSymbols(body)
	if err != nil {
		log.Warn().Err(err).Str("symbol", symbol).Msg("yahoo search response couldn't be read")
		return nil, err
	}
	return found, nil
}

// parseSearchSymbols reads the search body. quotes must be present. An empty
// array is a completed search that listed nothing.
func parseSearchSymbols(body []byte) ([]string, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, fmt.Errorf("error decoding response: %w", err)
	}
	quotes, ok := raw["quotes"]
	if !ok || string(quotes) == "null" {
		return nil, errors.New("yahoo search did not say whether any symbol is listed")
	}
	var list []struct {
		Symbol string `json:"symbol"`
	}
	if err := json.Unmarshal(quotes, &list); err != nil {
		return nil, fmt.Errorf("yahoo search did not say whether any symbol is listed: %w", err)
	}
	symbols := make([]string, 0, len(list))
	for _, quote := range list {
		symbol := strings.TrimSpace(quote.Symbol)
		if symbol == "" {
			return nil, errors.New("yahoo search did not say whether any symbol is listed")
		}
		symbols = append(symbols, symbol)
	}
	return symbols, nil
}

// FirstTradeDate is the New York calendar date of the chart's firstTradeDate.
// A chart that does not name one is an error: that is not "no listing date".
func (y *YahooClient) FirstTradeDate(ctx context.Context, symbol string) (time.Time, error) {
	chartURL := y.chartURL
	if chartURL == "" {
		chartURL = defaultYahooChartURL
	}
	now := clockNow(y.now)
	start := now.AddDate(-1, 0, 0)
	params := []string{
		fmt.Sprintf("period1=%d", start.Unix()),
		fmt.Sprintf("period2=%d", now.Unix()),
		"interval=1d",
	}
	asked := strings.ToUpper(strings.TrimSpace(symbol))
	ticker, err := y.yahooTicker(symbol)
	if err != nil {
		return time.Time{}, err
	}
	resp, err := y.doRequest(ctx, chartURL+url.PathEscape(ticker), params...)
	if err != nil {
		return time.Time{}, lookupTransport("listing date", asked, ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		log.Warn().Err(err).Str("symbol", asked).Msg("yahoo listing date response couldn't be read")
		return time.Time{}, fmt.Errorf("yahoo listing date for %s couldn't be read", asked)
	}
	if err := blockedError("yahoo", asked, resp.Header.Get("Content-Type"), body); err != nil {
		log.Warn().Str("symbol", asked).Msg("yahoo listing date answered with a bot check")
		return time.Time{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return time.Time{}, lookupStatus("listing date", asked, resp.StatusCode, resp.Status)
	}
	return firstTradeDate(asked, body)
}

// FirstTradeDateFromChart reads meta.firstTradeDate from a recorded chart body.
func FirstTradeDateFromChart(symbol string, body []byte) (time.Time, error) {
	return firstTradeDate(symbol, body)
}

// ChartIdentity reads one chart and returns the instrument type, the long
// name, and the first trade date. The chart call does not send a crumb:
// chart meta carries the same three fields quoteSummary would, and a bad
// crumb must not fail the identity check.
func (y *YahooClient) ChartIdentity(ctx context.Context, symbol string) (quoteType, longName string, listed time.Time, err error) {
	chartURL := y.chartURL
	if chartURL == "" {
		chartURL = defaultYahooChartURL
	}
	asked := strings.ToUpper(strings.TrimSpace(symbol))
	ticker, err := y.yahooTicker(symbol)
	if err != nil {
		return "", "", time.Time{}, err
	}
	raw := chartURL + url.PathEscape(ticker) + "?interval=1d&range=5d"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return "", "", time.Time{}, fmt.Errorf("yahoo chart for %s couldn't be read", asked)
	}
	req.Header.Add("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	resp, err := y.client().Do(req)
	if err != nil {
		return "", "", time.Time{}, lookupTransport("chart", asked, ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		log.Warn().Err(err).Str("symbol", asked).Msg("yahoo chart response couldn't be read")
		return "", "", time.Time{}, fmt.Errorf("yahoo chart for %s couldn't be read", asked)
	}
	if err := blockedError("yahoo", asked, resp.Header.Get("Content-Type"), body); err != nil {
		log.Warn().Str("symbol", asked).Msg("yahoo chart answered with a bot check")
		return "", "", time.Time{}, err
	}
	if resp.StatusCode != http.StatusOK {
		return "", "", time.Time{}, lookupStatus("chart", asked, resp.StatusCode, resp.Status)
	}
	return chartIdentity(asked, body)
}

// closeChartLookbackDays is how far before the earliest as-of the chart
// request starts. The close check uses the last five sessions, and fourteen
// calendar days still covers a weekend and a holiday.
const closeChartLookbackDays = 14

// chartCloseBodyLimit is the most bytes of one close chart that are parsed.
// A longer body is refused unread past this, so a cut-off chart cannot
// supply a close or a split.
const chartCloseBodyLimit = 8 << 20

// CloseOn is ClosesOn for one date.
func (y *YahooClient) CloseOn(ctx context.Context, symbol string, on time.Time) (float64, error) {
	closes, err := y.ClosesOn(ctx, symbol, []time.Time{on})
	if err != nil {
		return 0, err
	}
	if len(closes) != 1 {
		return 0, fmt.Errorf("yahoo chart for %s couldn't be read", strings.ToUpper(strings.TrimSpace(symbol)))
	}
	return closes[0], nil
}

// ClosesOn is the split-adjusted close of each date, from one chart. The
// request starts closeChartLookbackDays before the earliest date and ends
// the day after now. The end stays on today because Yahoo's close is already
// adjusted for every split through today; stopping at the last date would
// drop those splits. dates come back in the order given. An empty dates
// asks for nothing. A date that cannot be read fails the call and returns
// no closes.
func (y *YahooClient) ClosesOn(ctx context.Context, symbol string, dates []time.Time) ([]float64, error) {
	if len(dates) == 0 {
		return nil, nil
	}
	asked := strings.ToUpper(strings.TrimSpace(symbol))
	ticker, err := y.yahooTicker(symbol)
	if err != nil {
		return nil, err
	}
	earliest := closeAsOf(dates[0])
	for _, date := range dates[1:] {
		asOf := closeAsOf(date)
		if asOf.Before(earliest) {
			earliest = asOf
		}
	}
	start := earliest.AddDate(0, 0, -closeChartLookbackDays)
	body, err := y.fetchCloseChart(ctx, asked, ticker, start, y.closeChartEnd())
	if err != nil {
		return nil, err
	}
	out := make([]float64, len(dates))
	var missing []time.Time
	seen := make(map[string]struct{})
	for i, date := range dates {
		asOf := closeAsOf(date)
		got, err := ComparableClose(asked, asOf, body)
		if err != nil {
			var noClose *NoCloseError
			if !errors.As(err, &noClose) {
				return nil, err
			}
			key := asOf.Format(time.DateOnly)
			if _, ok := seen[key]; !ok {
				seen[key] = struct{}{}
				missing = append(missing, asOf)
			}
			continue
		}
		out[i] = got
	}
	if len(missing) == 0 {
		return out, nil
	}
	sort.Slice(missing, func(i, j int) bool { return missing[i].Before(missing[j]) })
	return nil, &NoCloseError{Symbol: asked, Days: missing}
}

func closeAsOf(on time.Time) time.Time {
	return time.Date(on.Year(), on.Month(), on.Day(), 0, 0, 0, 0, time.UTC)
}

func (y *YahooClient) closeChartEnd() time.Time {
	end := time.Now().UTC().AddDate(0, 0, 1)
	if y != nil && y.now != nil {
		end = y.now().UTC().AddDate(0, 0, 1)
	}
	return end
}

func (y *YahooClient) fetchCloseChart(ctx context.Context, asked, ticker string, start, end time.Time) ([]byte, error) {
	chartURL := y.chartURL
	if chartURL == "" {
		chartURL = defaultYahooChartURL
	}
	raw := fmt.Sprintf("%s%s?interval=1d&events=split&period1=%d&period2=%d",
		chartURL, url.PathEscape(ticker), start.Unix(), end.Unix())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, fmt.Errorf("yahoo chart for %s couldn't be read", asked)
	}
	req.Header.Add("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
	resp, err := y.client().Do(req)
	if err != nil {
		return nil, lookupTransport("chart", asked, ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(chartCloseBodyLimit)+1))
	if err != nil {
		return nil, fmt.Errorf("yahoo chart for %s couldn't be read", asked)
	}
	// A 429 or a 5xx is that status even when the body is past the limit.
	// The status is what a stored close is allowed to stand in for.
	if resp.StatusCode != http.StatusOK {
		return nil, lookupStatus("chart", asked, resp.StatusCode, resp.Status)
	}
	if len(body) > chartCloseBodyLimit {
		log.Warn().Str("symbol", asked).Int("limit", chartCloseBodyLimit).
			Msg("yahoo chart is larger than the read limit")
		return nil, fmt.Errorf("yahoo chart for %s couldn't be read", asked)
	}
	return body, nil
}

// NoCloseError is a chart with no usable close on or before one or more
// dates. Days are those dates, oldest first, with no duplicates.
type NoCloseError struct {
	Symbol string
	Days   []time.Time
}

func (e *NoCloseError) Error() string {
	if e == nil || len(e.Days) == 0 {
		return "yahoo chart has no close"
	}
	parts := make([]string, len(e.Days))
	for i, day := range e.Days {
		parts[i] = day.UTC().Format(time.DateOnly)
	}
	return fmt.Sprintf("yahoo chart for %s has no close on or before %s", e.Symbol, strings.Join(parts, ", "))
}

// ComparableClose is CloseOn's parser. It multiplies the session close by
// the product of split ratios (numerator/denominator) dated after asOf.
func ComparableClose(symbol string, asOf time.Time, body []byte) (float64, error) {
	var data chartSplitBody
	if err := json.Unmarshal(body, &data); err != nil || len(data.Chart.Result) == 0 {
		return 0, fmt.Errorf("yahoo chart for %s couldn't be read", symbol)
	}
	result := data.Chart.Result[0]
	if len(result.Indicators.Quote) == 0 {
		return 0, fmt.Errorf("yahoo chart for %s couldn't be read", symbol)
	}
	day := time.Date(asOf.Year(), asOf.Month(), asOf.Day(), 0, 0, 0, 0, time.UTC)
	closes := result.Indicators.Quote[0].Close
	type session struct {
		on    time.Time
		close float64
		ok    bool
	}
	var sessions []session
	for i, stamp := range result.Timestamp {
		at := time.Unix(stamp, 0).UTC()
		on := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
		if on.After(day) {
			continue
		}
		row := session{on: on}
		if i < len(closes) && closes[i] != nil && *closes[i] > 0 {
			row.close = *closes[i]
			row.ok = true
		}
		sessions = append(sessions, row)
	}
	if len(sessions) == 0 {
		return 0, &NoCloseError{Symbol: symbol, Days: []time.Time{day}}
	}
	from := 0
	if len(sessions) > 5 {
		from = len(sessions) - 5
	}
	var close float64
	var found bool
	for i := len(sessions) - 1; i >= from; i-- {
		if sessions[i].ok {
			close = sessions[i].close
			found = true
			break
		}
	}
	if !found {
		return 0, &NoCloseError{Symbol: symbol, Days: []time.Time{day}}
	}
	factor := 1.0
	for _, split := range result.Events.Splits {
		num, den, ok := splitRatio(split)
		if !ok {
			return 0, fmt.Errorf("yahoo chart for %s couldn't be read", symbol)
		}
		at := time.Unix(split.Date, 0).UTC()
		on := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
		if !on.After(day) {
			continue
		}
		factor *= num / den
	}
	return close * factor, nil
}

func splitRatio(split yahooSplit) (float64, float64, bool) {
	if split.Numerator > 0 && split.Denominator > 0 {
		return split.Numerator, split.Denominator, true
	}
	parts := strings.Split(split.SplitRatio, ":")
	if len(parts) != 2 {
		return 0, 0, false
	}
	num, numErr := parsePositive(parts[0])
	den, denErr := parsePositive(parts[1])
	if numErr != nil || denErr != nil {
		return 0, 0, false
	}
	return num, den, true
}

func parsePositive(raw string) (float64, error) {
	var value float64
	_, err := fmt.Sscanf(strings.TrimSpace(raw), "%f", &value)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("not a split ratio")
	}
	return value, nil
}

type chartSplitBody struct {
	Chart struct {
		Result []struct {
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []struct {
					Close []*float64 `json:"close"`
				} `json:"quote"`
			} `json:"indicators"`
			Events struct {
				Splits map[string]yahooSplit `json:"splits"`
			} `json:"events"`
		} `json:"result"`
	} `json:"chart"`
}

type yahooSplit struct {
	Date        int64   `json:"date"`
	Numerator   float64 `json:"numerator"`
	Denominator float64 `json:"denominator"`
	SplitRatio  string  `json:"splitRatio"`
}

// ChartIdentityFromChart reads type, name, and firstTradeDate from a chart body.
func ChartIdentityFromChart(symbol string, body []byte) (quoteType, longName string, listed time.Time, err error) {
	return chartIdentity(symbol, body)
}

func chartIdentity(symbol string, body []byte) (quoteType, longName string, listed time.Time, err error) {
	var data OHLCResponse
	if err := json.Unmarshal(body, &data); err != nil {
		return "", "", time.Time{}, fmt.Errorf("yahoo chart for %s couldn't be read", symbol)
	}
	if data.Chart.Error.Code != "" || len(data.Chart.Result) == 0 {
		return "", "", time.Time{}, fmt.Errorf("yahoo chart for %s couldn't be read", symbol)
	}
	meta := data.Chart.Result[0].Meta
	switch {
	case meta.InstrumentType == "":
		return "", "", time.Time{}, &ChartFieldError{Symbol: symbol, Field: "instrumentType"}
	case strings.TrimSpace(meta.LongName) == "":
		return "", "", time.Time{}, &ChartFieldError{Symbol: symbol, Field: "longName"}
	case meta.FirstTradeDate == nil:
		return "", "", time.Time{}, &ChartFieldError{Symbol: symbol, Field: "firstTradeDate"}
	}
	return meta.InstrumentType, meta.LongName, unixTradeDate(*meta.FirstTradeDate), nil
}

// ChartFieldError is a chart body that arrived without one identity field.
type ChartFieldError struct {
	Symbol string
	Field  string
}

func (e *ChartFieldError) Error() string {
	if e == nil {
		return "yahoo chart is missing a field"
	}
	return fmt.Sprintf("yahoo chart for %s has no %s", e.Symbol, e.Field)
}

// firstTradeDate reads meta.firstTradeDate. The field is unix seconds
// (or milliseconds, when the value is that large) of the first session.
func firstTradeDate(symbol string, body []byte) (time.Time, error) {
	var data OHLCResponse
	if err := json.Unmarshal(body, &data); err != nil {
		log.Warn().Err(err).Str("symbol", symbol).Msg("yahoo listing date response couldn't be read")
		return time.Time{}, fmt.Errorf("yahoo listing date for %s couldn't be read", symbol)
	}
	if data.Chart.Error.Code != "" {
		log.Warn().Str("symbol", symbol).Str("code", data.Chart.Error.Code).
			Str("description", data.Chart.Error.Description).
			Msg("yahoo listing date response couldn't be read")
		return time.Time{}, fmt.Errorf("yahoo listing date for %s couldn't be read", symbol)
	}
	if len(data.Chart.Result) == 0 || data.Chart.Result[0].Meta.FirstTradeDate == nil {
		return time.Time{}, fmt.Errorf("yahoo did not say when %s was listed", symbol)
	}
	return unixTradeDate(*data.Chart.Result[0].Meta.FirstTradeDate), nil
}

// unixTradeDate is the New York calendar date of a Yahoo firstTradeDate.
func unixTradeDate(unix int64) time.Time {
	if unix > 1_000_000_000_000 {
		unix /= 1000
	}
	local := time.Unix(unix, 0).In(xnysZone)
	year, month, day := local.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// requestURL adds params (already encoded "k=v" pairs) and the crumb to the
// query of rawURL, keeping any query it already has. Appending "?crumb=" to a
// URL that already had a query hid the crumb inside the previous value.
// An unparsable rawURL is an error. It names only the parse failure, never
// the URL, so no query value (or crumb) reaches an error or a log line.
func requestURL(rawURL, crumb string, params ...string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		var urlErr *url.Error
		if errors.As(err, &urlErr) {
			err = urlErr.Err
		}
		return "", fmt.Errorf("invalid request URL: %w", err)
	}
	parts := make([]string, 0, len(params)+2)
	if u.RawQuery != "" {
		parts = append(parts, u.RawQuery)
	}
	if crumb != "" {
		parts = append(parts, "crumb="+url.QueryEscape(crumb))
	}
	parts = append(parts, params...)
	u.RawQuery = strings.Join(parts, "&")
	return u.String(), nil
}

// searchRequestURL is the search URL with q escaped as one query value, so
// `&`, `?`, `#` or a space in q cannot add parameters or cut the URL short.
func (m *YahooClient) searchRequestURL(q string) string {
	base := m.searchURL
	if base == "" {
		base = defaultYahooSearchURL
	}
	params := url.Values{}
	params.Set("q", q)
	params.Set("lang", "en-US")
	params.Set("region", "US")
	params.Set("quotesCount", "6")
	params.Set("newsCount", "0")
	params.Set("listsCount", "0")
	params.Set("quotesQueryId", "tss_match_phrase_query")
	return base + "?" + params.Encode()
}

type IndexResponse struct {
	Summary struct {
		Result []struct {
			Components struct {
				Components []string `json:"components"`
			} `json:"components"`
		} `json:"result"`
	} `json:"quoteSummary"`
}

// indexLookupWorkers caps the concurrent asset lookups of one GetIndex.
const indexLookupWorkers = 4

// GetIndex returns the index's member assets followed by the index asset.
// At most indexLookupWorkers lookups run at once. The first lookup error
// cancels the rest, and GetIndex returns that error with no assets.
func (y *YahooClient) GetIndex(ctx context.Context, symbol string) ([]*pb.Asset, error) {
	quoteURL := y.quoteURL
	if quoteURL == "" {
		quoteURL = defaultYahooQuoteURL
	}
	resp, err := y.doRequest(ctx, quoteURL+url.PathEscape(strings.ToUpper(symbol)), "modules=components%2CsummaryDetail")
	if err != nil {
		return nil, fmt.Errorf("error: %w", err)
	}

	result := IndexResponse{}

	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fail to get index data for symbol %s: %s", symbol, resp.Status)
	}

	err = json.NewDecoder(resp.Body).Decode(&result)
	if err != nil {
		return nil, fmt.Errorf("error decoding response: %w", err)
	}
	if len(result.Summary.Result) == 0 {
		return nil, fmt.Errorf("fail to get index data for symbol %s: no result", symbol)
	}

	components := result.Summary.Result[0].Components.Components
	// Each lookup writes only its own slot. The group limit is the cap on
	// goroutines, and its context cancels the ones still running.
	assets := make([]*pb.Asset, len(components)+1)
	group, groupCtx := errgroup.WithContext(ctx)
	group.SetLimit(indexLookupWorkers)
	lookup := func(i int, name, kind string) error {
		asset, err := y.GetAsset(groupCtx, name)
		if err == nil && asset == nil {
			err = errors.New("no asset returned")
		}
		if err != nil {
			return fmt.Errorf("%s %s: %w", kind, name, err)
		}
		assets[i] = asset
		return nil
	}
	for i, component := range components {
		index, name := i, component
		group.Go(func() error {
			return lookup(index, name, "component")
		})
	}
	group.Go(func() error {
		return lookup(len(components), symbol, "index")
	})
	if err := group.Wait(); err != nil {
		return nil, fmt.Errorf("error getting assets: %w", err)
	}
	return assets, nil
}

// yahooQuote holds pointers because Yahoo sends null for a session it has
// no price for, and a float64 would decode that null as a 0 price.
type yahooQuote struct {
	Open   []*float64 `json:"open"`
	High   []*float64 `json:"high"`
	Low    []*float64 `json:"low"`
	Close  []*float64 `json:"close"`
	Volume []*uint64  `json:"volume"`
}

type OHLCResponse struct {
	Chart struct {
		Result []struct {
			Meta struct {
				Currency       string `json:"currency"`
				Symbol         string `json:"symbol"`
				FirstTradeDate *int64 `json:"firstTradeDate"`
				InstrumentType string `json:"instrumentType"`
				LongName       string `json:"longName"`
			} `json:"meta"`
			Timestamp  []int64 `json:"timestamp"`
			Indicators struct {
				Quote []yahooQuote `json:"quote"`
			} `json:"indicators"`
		} `json:"result"`
		Error struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		}
	}
}

// yahooChartNotFound is the chart error code for a ticker Yahoo has no
// bars for ("No data found, symbol may be delisted").
const yahooChartNotFound = "Not Found"

func (y *YahooClient) GetOHLC(ctx context.Context, symbol string, start time.Time, end *time.Time) ([]*pb.OHLC, error) {
	chartURL := y.chartURL
	if chartURL == "" {
		chartURL = defaultYahooChartURL
	}
	ticker, err := y.yahooTicker(symbol)
	if err != nil {
		return nil, err
	}
	chart := chartURL + url.PathEscape(ticker)
	params := []string{}
	params = append(params, fmt.Sprintf("period1=%d", start.Unix()))

	now := sessionNow(ctx, y.now)
	until := now
	if end != nil {
		// period2 is exclusive, so the end date's bar needs the next
		// midnight New York.
		until = inclusiveFetchEnd(*end)
	}
	// Today's unfinished session is the only one left out, by not asking
	// for it. Every bar in the answer must then have a price.
	until, ok := completedFetchEnd(start, until, now)
	if !ok {
		return []*pb.OHLC{}, nil
	}
	params = append(params, fmt.Sprintf("period2=%d", until.Unix()))

	params = append(params, "interval=1d")

	resp, err := y.doRequest(ctx, chart, params...)
	if err != nil {
		return nil, fmt.Errorf("fail to get OHLC data for symbol %s: %w", symbol, err)
	}

	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("error reading response: %w", err)
	}
	if err := blockedError("yahoo", strings.ToUpper(symbol), resp.Header.Get("Content-Type"), body); err != nil {
		return nil, err
	}
	// Yahoo answers an unknown ticker with 404 and a "Not Found" chart error.
	// Any other non-200 is a failed request, whatever the body says.
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return nil, fmt.Errorf("fail to get OHLC data for symbol %s: HTTP %s", symbol, resp.Status)
	}

	data := OHLCResponse{}
	err = json.Unmarshal(body, &data)
	if err != nil {
		return nil, fmt.Errorf("error decoding response: %w", err)
	}

	if data.Chart.Error.Code != "" {
		description := errors.New(data.Chart.Error.Description)
		if data.Chart.Error.Code == yahooChartNotFound {
			// Yahoo answered: it has no chart for this ticker.
			description = noBars(data.Chart.Error.Description)
		}
		return nil, fmt.Errorf("fail to get OHLC data for symbol %s: %w", symbol, description)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fail to get OHLC data for symbol %s: HTTP %s", symbol, resp.Status)
	}

	if len(data.Chart.Result) == 0 {
		return nil, fmt.Errorf("fail to get OHLC data for symbol %s: no result", symbol)
	}
	timestamps, quotes := yahooThrough(strings.ToUpper(symbol),
		data.Chart.Result[0].Timestamp, data.Chart.Result[0].Indicators.Quote, lastFetchedSession(end, now))
	ohlcs, err := yahooBars(timestamps, quotes)
	if err != nil {
		var missing *MissingPriceError
		if errors.As(err, &missing) {
			missing.Provider = "yahoo"
			missing.Symbol = strings.ToUpper(symbol)
			return nil, missing
		}
		return nil, fmt.Errorf("fail to get OHLC data for symbol %s: %w", symbol, err)
	}
	return ohlcs, nil
}

// yahooBars turns Yahoo's column arrays into bars. A session where any of
// open, high, low, or close is null, non-finite, or not positive is a
// missing bar, wherever it is in the answer: it fails with a
// MissingPriceError naming every such day, so no 0 price reaches storage
// and the stored bars have no gap. GetOHLC never asks for today's unfinished
// session and drops it if Yahoo sends it anyway, so it is not one. A null
// volume on a priced session is 0 shares.
// Arrays of different lengths are refused rather than read out of range.
func yahooBars(timestamps []int64, quotes []yahooQuote) ([]*pb.OHLC, error) {
	if len(timestamps) == 0 {
		return []*pb.OHLC{}, nil
	}
	if len(quotes) == 0 {
		return nil, fmt.Errorf("no quote for %d timestamps", len(timestamps))
	}
	quote := quotes[0]
	barCount := len(timestamps)
	columns := []struct {
		name  string
		count int
	}{
		{"open", len(quote.Open)}, {"high", len(quote.High)}, {"low", len(quote.Low)},
		{"close", len(quote.Close)}, {"volume", len(quote.Volume)},
	}
	for _, column := range columns {
		if column.count != barCount {
			return nil, fmt.Errorf("%s has %d values for %d timestamps", column.name, column.count, barCount)
		}
	}

	ohlcs := make([]*pb.OHLC, 0, barCount)
	var missing []time.Time
	for index, ts := range timestamps {
		day := time.Unix(ts, 0)
		open, high, low, closePx := quote.Open[index], quote.High[index], quote.Low[index], quote.Close[index]
		if !yahooPrice(open) || !yahooPrice(high) || !yahooPrice(low) || !yahooPrice(closePx) {
			missing = append(missing, day)
			continue
		}
		var volume uint64
		if quote.Volume[index] != nil {
			volume = *quote.Volume[index]
		}
		ohlcs = append(ohlcs, &pb.OHLC{
			Timestamp: timestamppb.New(day),
			Open:      *open,
			High:      *high,
			Low:       *low,
			Close:     *closePx,
			Volume:    volume,
		})
	}
	if len(missing) > 0 {
		return nil, &MissingPriceError{Days: missing}
	}
	return ohlcs, nil
}

// yahooThrough drops every session Yahoo sent after last, the end date or
// the last completed session when that is earlier (lastFetchedSession),
// before any price is checked. Yahoo's chart API
// sometimes sends today's live bar even when period2 is earlier; it is
// unfinished, so it is neither stored nor, with its null close, a missing
// price. Columns of a length other than the timestamps' are left to
// yahooBars to refuse.
func yahooThrough(symbol string, timestamps []int64, quotes []yahooQuote, last time.Time) ([]int64, []yahooQuote) {
	if len(quotes) == 0 {
		return timestamps, quotes
	}
	quote := quotes[0]
	count := len(timestamps)
	if len(quote.Open) != count || len(quote.High) != count || len(quote.Low) != count ||
		len(quote.Close) != count || len(quote.Volume) != count {
		return timestamps, quotes
	}
	kept := make([]int64, 0, count)
	trimmed := yahooQuote{
		Open:   make([]*float64, 0, count),
		High:   make([]*float64, 0, count),
		Low:    make([]*float64, 0, count),
		Close:  make([]*float64, 0, count),
		Volume: make([]*uint64, 0, count),
	}
	for index, ts := range timestamps {
		if afterLastSession("yahoo", symbol, time.Unix(ts, 0).In(xnysZone), last) {
			continue
		}
		kept = append(kept, ts)
		trimmed.Open = append(trimmed.Open, quote.Open[index])
		trimmed.High = append(trimmed.High, quote.High[index])
		trimmed.Low = append(trimmed.Low, quote.Low[index])
		trimmed.Close = append(trimmed.Close, quote.Close[index])
		trimmed.Volume = append(trimmed.Volume, quote.Volume[index])
	}
	return kept, []yahooQuote{trimmed}
}

// listingQuote is the quote summary used to read exchange and currency.
// It is not an asset lookup: no ISIN is fetched and nothing is stored.
type listingQuote struct {
	QuoteSummary struct {
		Result []struct {
			QuoteType struct {
				Exchange string `json:"exchange"`
			} `json:"quoteType"`
			Price struct {
				Currency string `json:"currency"`
				Exchange string `json:"exchange"`
			} `json:"price"`
		} `json:"result"`
		Error struct {
			Code        string `json:"code"`
			Description string `json:"description"`
		} `json:"error"`
	} `json:"quoteSummary"`
}

// Listing reads the exchange and currency Yahoo reports for symbol.
// Exchange prefers price.exchange and falls back to quoteType.exchange.
// Currency is price.currency. A missing quote is ErrUnknownSymbol.
// The call is not retried and does not look up a later ticker.
func (y *YahooClient) Listing(ctx context.Context, symbol string) (exchange, currency string, err error) {
	quoteURL := y.quoteURL
	if quoteURL == "" {
		quoteURL = defaultYahooQuoteURL
	}
	ticker, err := y.yahooTicker(symbol)
	if err != nil {
		return "", "", err
	}
	resp, err := y.doRequest(ctx, quoteURL+url.PathEscape(ticker), "modules=quoteType,price")
	if err != nil {
		return "", "", fmt.Errorf("error: %w", err)
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, quoteBodyLimit))
	if err != nil {
		return "", "", fmt.Errorf("error reading response: %w", err)
	}
	if err := blockedError("yahoo", symbol, resp.Header.Get("Content-Type"), body); err != nil {
		return "", "", err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusNotFound {
		return "", "", fmt.Errorf("fail to get asset for symbol %s: HTTP %s", symbol, resp.Status)
	}
	var data listingQuote
	if err := json.Unmarshal(body, &data); err != nil {
		if resp.StatusCode == http.StatusNotFound {
			return "", "", unknownSymbol("")
		}
		return "", "", fmt.Errorf("error decoding response: %w", err)
	}
	assetShaped := AssetResponse{}
	assetShaped.QuoteSummary.Error.Code = data.QuoteSummary.Error.Code
	assetShaped.QuoteSummary.Error.Description = data.QuoteSummary.Error.Description
	if unknown, text := unknownQuoteSummary(resp.StatusCode, assetShaped); unknown {
		return "", "", unknownSymbol(text)
	}
	if data.QuoteSummary.Error.Code != "" {
		return "", "", fmt.Errorf("%s", data.QuoteSummary.Error.Description)
	}
	if len(data.QuoteSummary.Result) == 0 {
		return "", "", fmt.Errorf("no results found")
	}
	row := data.QuoteSummary.Result[0]
	exchange = row.Price.Exchange
	if exchange == "" {
		exchange = row.QuoteType.Exchange
	}
	currency = row.Price.Currency
	// An empty listing is not a US quote. Alpaca refuses the same gap.
	if strings.TrimSpace(exchange) == "" && strings.TrimSpace(currency) == "" {
		return "", "", fmt.Errorf("yahoo listing for %s has no exchange", symbol)
	}
	return exchange, currency, nil
}

// yahooPrice is true for a real positive price.
func yahooPrice(price *float64) bool {
	if price == nil {
		return false
	}
	return *price > 0 && !math.IsNaN(*price) && !math.IsInf(*price, 0)
}
