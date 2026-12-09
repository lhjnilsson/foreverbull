package marketdata

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// defaultOnvistaSearchURL is the ISIN search. The ticker is the
// searchValue query. The lookup is not on Yahoo's request budget.
const defaultOnvistaSearchURL = "https://api.onvista.de/api/v1/instruments/query"

// onvistaHost is named in every lookup error. redact.URLError drops the
// request URL's query, and the returned error does not carry that URL,
// so the host has to be in the text.
const onvistaHost = "api.onvista.de"

// onvistaStockType is entityType and underlyingEntity.type for a stock.
const onvistaStockType = "STOCK"

// onvistaUserAgent names this client. There is no version constant in
// this package to append.
const onvistaUserAgent = "foreverbull (+https://github.com/lhjnilsson/foreverbull)"

// isinPattern is the 12-character ISIN shape. The last character is the
// check digit. Lower case does not match.
var isinPattern = regexp.MustCompile(`^[A-Z]{2}[A-Z0-9]{9}[0-9]$`)

// ISINLookup resolves one stock ticker to its ISIN. YahooClient uses it
// for equities, and another site can replace onvistaLookup.
type ISINLookup interface {
	Lookup(ctx context.Context, symbol string) (string, error)
}

// onvistaLookup is the default ISINLookup. endpoint replaces the search
// URL in tests. A nil client uses the shared Yahoo client, so the ISIN
// request keeps yahooHTTPTimeout. allowHTTP is only for an httptest
// server; the real endpoint is https. Redirects are never followed.
type onvistaLookup struct {
	endpoint  string
	client    *http.Client
	allowHTTP bool
}

type onvistaHit struct {
	EntityType  string             `json:"entityType"`
	EntityValue string             `json:"entityValue"`
	ISIN        string             `json:"isin"`
	HomeSymbol  string             `json:"homeSymbol"`
	Underlying  *onvistaUnderlying `json:"underlyingEntity"`
}

type onvistaUnderlying struct {
	Type  string `json:"type"`
	Value string `json:"value"`
}

func (o *onvistaLookup) Lookup(ctx context.Context, symbol string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", isinFail(symbol, err)
	}
	endpoint, err := o.requestURL(onvistaSearchValue(symbol))
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", isinFail(symbol, err)
	}
	req.Header.Set("User-Agent", onvistaUserAgent)
	resp, err := o.httpClient().Do(req)
	if err != nil {
		return "", isinFail(symbol, isinCause(ctx, err))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("isin lookup on %s for %s: HTTP %s", onvistaHost, symbol, resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, isinBodyLimit))
	if err != nil {
		return "", isinFail(symbol, err)
	}
	return onvistaISIN(symbol, body)
}

// onvistaSearchValue is the one searchValue. A hyphen is sent as a dot
// (BRK-B as BRK.B). onvista lists that class under the dotted homeSymbol
// for a hyphenated search and for a dotted one, so the dotted value is
// the only request.
func onvistaSearchValue(symbol string) string {
	symbol = strings.TrimSpace(symbol)
	if strings.Contains(symbol, "-") {
		return strings.ReplaceAll(symbol, "-", ".")
	}
	return symbol
}

// onvistaHomeSymbols are the homeSymbol values that name the asked
// ticker. A hyphenated ticker matches itself and the dotted form.
func onvistaHomeSymbols(symbol string) []string {
	symbol = strings.TrimSpace(symbol)
	if symbol == "" {
		return nil
	}
	dotted := strings.ReplaceAll(symbol, "-", ".")
	if dotted == symbol {
		return []string{symbol}
	}
	return []string{symbol, dotted}
}

// requestURL puts the ticker in searchValue. The query is not part of
// any error this lookup returns.
func (o *onvistaLookup) requestURL(symbol string) (string, error) {
	endpoint := o.endpoint
	if endpoint == "" {
		endpoint = defaultOnvistaSearchURL
	}
	parsed, err := url.Parse(endpoint)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "https" && parsed.Scheme != "http") {
		return "", fmt.Errorf("isin lookup on %s: invalid URL", onvistaHost)
	}
	if parsed.Scheme != "https" && !o.allowHTTP {
		return "", fmt.Errorf("isin lookup on %s: URL scheme must be https", onvistaHost)
	}
	query := parsed.Query()
	query.Set("searchValue", symbol)
	parsed.RawQuery = query.Encode()
	return parsed.String(), nil
}

// isinCause is the transport failure without the request URL. A cancelled
// call uses ctx's error. A client timeout stays a net.Error on url.Error's
// inner error, so the URL and its query are not in the text.
func isinCause(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	var urlErr *url.Error
	if errors.As(err, &urlErr) && urlErr.Err != nil {
		return urlErr.Err
	}
	return err
}

func isinFail(symbol string, err error) error {
	return fmt.Errorf("isin lookup on %s for %s: %w", onvistaHost, symbol, err)
}

// httpClient is a shallow copy that does not follow redirects. The shared
// Yahoo client is left as it is, so Yahoo requests still follow theirs.
// A 3xx comes back as that status and fails the lookup.
func (o *onvistaLookup) httpClient() *http.Client {
	base := o.client
	if base == nil {
		base = yahooHTTPClient
	}
	clone := *base
	clone.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return &clone
}

// validISIN is the shape plus the ISO 6166 check digit. Letters expand
// to numbers (A=10 .. Z=35) and the digit string must pass Luhn.
func validISIN(isin string) bool {
	if !isinPattern.MatchString(isin) {
		return false
	}
	digits := make([]int, 0, len(isin)*2)
	for _, r := range isin {
		if r >= '0' && r <= '9' {
			digits = append(digits, int(r-'0'))
			continue
		}
		n := int(r-'A') + 10
		digits = append(digits, n/10, n%10)
	}
	sum := 0
	for i := len(digits) - 1; i >= 0; i-- {
		digit := digits[i]
		if (len(digits)-1-i)%2 == 1 {
			digit *= 2
			if digit > 9 {
				digit -= 9
			}
		}
		sum += digit
	}
	return sum%10 == 0
}

// onvistaISIN reads a search body. list must be present. An empty list is
// a completed search that listed nothing.
func onvistaISIN(symbol string, body []byte) (string, error) {
	var envelope struct {
		List json.RawMessage `json:"list"`
	}
	if err := json.Unmarshal(body, &envelope); err != nil {
		return "", fmt.Errorf("isin lookup on %s for %s: response couldn't be read: %w", onvistaHost, symbol, err)
	}
	if len(envelope.List) == 0 || string(envelope.List) == "null" {
		return "", fmt.Errorf("isin lookup on %s for %s: response has no list", onvistaHost, symbol)
	}
	var hits []onvistaHit
	if err := json.Unmarshal(envelope.List, &hits); err != nil {
		return "", fmt.Errorf("isin lookup on %s for %s: response couldn't be read: %w", onvistaHost, symbol, err)
	}
	return chooseOnvistaISIN(symbol, hits)
}

// chooseOnvistaISIN returns the one ISIN whose homeSymbol equals the
// ticker, or its dotted form when the ticker has a hyphen, ignoring
// case, and that is the stock itself. A depositary receipt uses the
// same homeSymbol and entityType STOCK, and its underlyingEntity is
// empty, so it is not a match. An index can name the stock as its
// underlying and is a different entityType. No such stock, or more than
// one distinct valid ISIN across those spellings, is an error. The
// same ISIN repeated is one match. An empty ISIN is not a check-digit
// failure: only empty matches is no ISIN, and an empty ISIN beside a
// valid one is an error. Any other value that fails the check is a
// failed lookup, and that value is not counted or returned.
func chooseOnvistaISIN(symbol string, hits []onvistaHit) (string, error) {
	asked := onvistaHomeSymbols(symbol)
	seen := make(map[string]struct{})
	isins := make([]string, 0, 1)
	empty := false
	invalid := false
	for _, hit := range hits {
		if !onvistaStock(hit, asked) {
			continue
		}
		isin := strings.TrimSpace(hit.ISIN)
		if isin == "" {
			empty = true
			continue
		}
		if !validISIN(isin) {
			invalid = true
			continue
		}
		if _, ok := seen[isin]; ok {
			continue
		}
		seen[isin] = struct{}{}
		isins = append(isins, isin)
	}
	if invalid {
		return "", fmt.Errorf("isin lookup on %s for %s: the ISIN was invalid", onvistaHost, symbol)
	}
	if empty {
		if len(isins) > 0 {
			return "", fmt.Errorf("isin lookup on %s for %s: a stock matched with an empty ISIN", onvistaHost, symbol)
		}
		return "", noISIN(fmt.Sprintf("isin lookup on %s for %s: empty ISIN", onvistaHost, symbol))
	}
	switch len(isins) {
	case 0:
		return "", noISIN(fmt.Sprintf("isin lookup on %s for %s: no stock with that ticker", onvistaHost, symbol))
	case 1:
		return isins[0], nil
	default:
		sort.Strings(isins)
		return "", fmt.Errorf("isin lookup on %s for %s: %d ISINs matched (%s)",
			onvistaHost, symbol, len(isins), strings.Join(isins, ", "))
	}
}

// onvistaStock is a hit whose homeSymbol is one of the asked spellings
// and whose underlyingEntity is that same stock. entityValue and the
// underlying value are onvista's ids for the instrument, not the ISIN.
func onvistaStock(hit onvistaHit, asked []string) bool {
	if !onvistaHome(hit.HomeSymbol, asked) {
		return false
	}
	if hit.EntityType != onvistaStockType {
		return false
	}
	if hit.Underlying == nil || hit.Underlying.Type != onvistaStockType {
		return false
	}
	return hit.Underlying.Value != "" && hit.Underlying.Value == hit.EntityValue
}

func onvistaHome(home string, asked []string) bool {
	home = strings.TrimSpace(home)
	if home == "" {
		return false
	}
	for _, name := range asked {
		if strings.EqualFold(home, name) {
			return true
		}
	}
	return false
}
