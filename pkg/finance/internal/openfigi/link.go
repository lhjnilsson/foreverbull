package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
)

// nameLinkResolver is the observation of one accepted or refused link.
// A later create reads it instead of asking again inside the TTL.
const nameLinkResolver = "name_link"

// lindeISIN is the one Irish-domiciled ISIN that lists in the United
// States. Any other IE ISIN is not that exception.
const lindeISIN = "IE00BZ12WP82"

// linkFileTicker is the US listing for fileTicker when ID_ISIN with
// exchCode US returned no identifier. The ISIN prefix is US, or
// lindeISIN, the holding currency is USD, and every as-of price is
// within 2% of the split-adjusted close. It then links when the
// unfiltered ISIN answer and the US ticker are the same non-empty
// share class, or, when those FIGIs differ, when the names are the
// same word set.
// linkPrice is one as-of date's unit price and the split-adjusted close.
type linkPrice struct {
	Unit  float64
	Close float64
}

func (r *Resolver) linkFileTicker(ctx context.Context, isin, fileTicker, company, currency string, points []linkPrice) (Identity, bool, error) {
	if r == nil || r.client == nil {
		return Identity{}, false, nil
	}
	isin = normalizeISIN(isin)
	fileTicker = strings.ToUpper(strings.TrimSpace(fileTicker))
	if isin == "" || fileTicker == "" {
		return Identity{}, false, nil
	}
	// A US listing's ISIN is US. Linde plc (lindeISIN) is the exception:
	// it is Irish-domiciled and listed in the United States. Another IE
	// ISIN is not. The holding's currency has to be the ticker's
	// currency, USD.
	// A price, currency, or prefix miss is this as-of only. Recording it
	// as no_match would hide an earlier ok link, and a later window whose
	// price does agree would then refuse without looking.
	if !usOrLinde(isin) || !strings.EqualFold(strings.TrimSpace(currency), "USD") || !pricesAgreeAll(points) {
		return Identity{}, false, nil
	}
	if cached, decided, err := r.cachedLink(ctx, isin); err != nil || decided {
		return cached, cached.Ticker != "", err
	}
	rows, err := r.isinVenueRows(ctx, isin)
	if err != nil {
		if linkFailure(err) {
			return Identity{}, false, err
		}
		return Identity{}, false, nil
	}
	// ResolveTicker keeps one identity. Several TICKER+US rows have to
	// reach the share-class rule, which accepts exactly one non-empty
	// class and refuses any other count.
	tickerRows, err := r.tickerRows(ctx, fileTicker)
	if err != nil {
		if linkFailure(err) {
			return Identity{}, false, err
		}
		return Identity{}, false, nil
	}
	id, classOK := oneTickerClass(tickerRows)
	if !classOK {
		if err = r.recordLink(ctx, isin, fileTicker, Identity{}, "", "", nil, false); err != nil {
			return Identity{}, false, err
		}
		return Identity{}, false, nil
	}
	ok, reason, venueClass, blanks := linkRows(rows, id, company)
	if !ok {
		if err = r.recordLink(ctx, isin, fileTicker, Identity{}, "", "", nil, false); err != nil {
			return Identity{}, false, err
		}
		return Identity{}, false, nil
	}
	if err = r.recordLink(ctx, isin, id.Ticker, id, venueClass, reason, blanks, true); err != nil {
		return Identity{}, false, err
	}
	ev := r.log.info().Str("isin", isin).Str("ticker", id.Ticker).Str("reason", reason).
		Str("venueShareClass", venueClass).Str("tickerShareClass", id.ShareClassFIGI)
	if reason == "share_class" {
		ev = ev.Int("ignored_blanks", len(blanks)).Strs("ignored_blank_figis", blanks)
	}
	ev.Msg("name link")
	return id, true, nil
}

// sameShareClass is true only when both FIGIs are present and equal.
// An empty FIGI is not a share class, so two empty strings do not match.
func sameShareClass(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	return left != "" && left == right
}

func linkRows(rows []Row, id Identity, company string) (bool, string, string, []string) {
	if len(rows) == 0 || id.Ticker == "" || !linkEquity(id.SecurityType2) || strings.TrimSpace(id.ShareClassFIGI) == "" {
		return false, "", "", nil
	}
	classes := map[string]struct{}{}
	var matched bool
	var blanks []string
	for _, row := range rows {
		if row.MarketSector != "Equity" || !linkEquity(row.SecurityType2) {
			return false, "", "", nil
		}
		// Only this ISIN answer may ignore a row with no share class.
		// The ticker answer is checked above and must already have one.
		if strings.TrimSpace(row.ShareClassFIGI) == "" {
			blanks = append(blanks, row.FIGI)
			continue
		}
		classes[row.ShareClassFIGI] = struct{}{}
		if NamesLink(row.Name, id.Name) {
			matched = true
		}
	}
	// Every remaining row is one class. No remaining row is no match.
	if len(classes) != 1 {
		return false, "", "", nil
	}
	var venueClass string
	for value := range classes {
		venueClass = value
	}
	if sameShareClass(venueClass, id.ShareClassFIGI) {
		return true, "share_class", venueClass, blanks
	}
	if !matched {
		return false, "", "", nil
	}
	if strings.TrimSpace(company) != "" && !NamesLink(company, id.Name) {
		return false, "", "", nil
	}
	return true, "name", venueClass, nil
}

func usOrLinde(isin string) bool {
	if securitymaster.CountryPrefix(isin) == "US" {
		return true
	}
	return isin == lindeISIN
}

func pricesAgreeAll(points []linkPrice) bool {
	if len(points) == 0 {
		return false
	}
	for _, point := range points {
		if !pricesAgree(point.Unit, point.Close) {
			return false
		}
	}
	return true
}

func linkEquity(securityType2 string) bool {
	return securityType2 == "Common Stock" || securityType2 == "REIT"
}

func pricesAgree(unitPrice, close float64) bool {
	if unitPrice <= 0 || close <= 0 {
		return false
	}
	return math.Abs(unitPrice-close)/close <= 0.02
}

type storedLink struct {
	Ticker               string   `json:"ticker"`
	Name                 string   `json:"name"`
	ShareClassFIGI       string   `json:"shareClass"`
	CompositeFIGI        string   `json:"composite"`
	SecurityType         string   `json:"securityType"`
	SecurityType2        string   `json:"securityType2"`
	Reason               string   `json:"reason,omitempty"`
	VenueShareClassFIGI  string   `json:"venueShareClass,omitempty"`
	TickerShareClassFIGI string   `json:"tickerShareClass,omitempty"`
	IgnoredBlankFIGIs    []string `json:"ignored_blank_figis,omitempty"`
	Refused              bool     `json:"refused"`
}

func (r *Resolver) cachedLink(ctx context.Context, isin string) (Identity, bool, error) {
	if r.store == nil {
		return Identity{}, false, nil
	}
	obs, ok, err := r.store.Newest(ctx, nameLinkResolver, isin)
	if err != nil || !ok || !r.fresh(obs.FetchedAt) {
		return Identity{}, false, err
	}
	var row storedLink
	if err = json.Unmarshal(obs.Response, &row); err != nil {
		return Identity{}, false, err
	}
	if row.Refused || obs.Status != "ok" {
		return Identity{}, true, nil
	}
	return Identity{
		Ticker: row.Ticker, Name: row.Name, ShareClassFIGI: row.ShareClassFIGI,
		CompositeFIGI: row.CompositeFIGI, SecurityType: row.SecurityType, SecurityType2: row.SecurityType2,
	}, true, nil
}

func (r *Resolver) recordLink(ctx context.Context, isin, ticker string, id Identity, venueClass, reason string, blanks []string, linked bool) error {
	if r.store == nil {
		return nil
	}
	row := storedLink{
		Ticker: ticker, Name: id.Name, ShareClassFIGI: id.ShareClassFIGI,
		CompositeFIGI: id.CompositeFIGI, SecurityType: id.SecurityType,
		SecurityType2: id.SecurityType2, Reason: reason,
		VenueShareClassFIGI: venueClass, TickerShareClassFIGI: id.ShareClassFIGI,
		IgnoredBlankFIGIs: blanks, Refused: !linked,
	}
	body, err := json.Marshal(row)
	if err != nil {
		return err
	}
	status := "ok"
	if !linked {
		// resolver_observation only allows ok, no_match, ambiguous, and
		// error. A link that was not made is no_match. The body still
		// says it was refused.
		status = "no_match"
	}
	return r.store.Insert(ctx, nameLinkResolver, Observation{
		RequestKey: isin,
		Request:    body,
		Status:     status,
		Response:   body,
		FetchedAt:  r.clock().UTC(),
	})
}

// LinkedTicker is the current ticker recorded by a name link.
func (r *Resolver) LinkedTicker(ctx context.Context, isin string) (string, bool, error) {
	id, decided, err := r.cachedLink(ctx, normalizeISIN(isin))
	if err != nil || !decided || id.Ticker == "" {
		return "", false, err
	}
	return id.Ticker, true, nil
}

// tickerRows is every row of the TICKER+US answer. The lookup is the
// same store path as resolveMany: 24 hours, then a refresh, and on a
// 429 or an outage a stored body inside ObservationRetention. A 429 with
// no stored body is returned and nothing is written.
func (r *Resolver) tickerRows(ctx context.Context, ticker string) ([]Row, error) {
	ticker = figiTicker(ticker)
	if ticker == "" {
		return nil, errors.New("openfigi ticker is empty")
	}
	if r == nil || r.client == nil {
		return nil, errors.New("openfigi client is not configured")
	}
	got := r.resolveJobs(ctx, []Job{{IDType: "TICKER", IDValue: ticker, ExchCode: "US"}}, true)
	if len(got) != 1 {
		return nil, errors.New("openfigi ticker lookup returned no result")
	}
	return linkRowsFrom(got[0], false)
}

// oneTickerClass accepts the rows when they name exactly one non-empty
// share class. A blank class is not a class. Two classes are a refusal.
func oneTickerClass(rows []Row) (Identity, bool) {
	var class string
	var chosen Row
	var have bool
	for _, row := range rows {
		share := strings.TrimSpace(row.ShareClassFIGI)
		if share == "" {
			continue
		}
		if class == "" {
			class = share
		} else if share != class {
			return Identity{}, false
		}
		if !have || (chosen.Ticker == "" && row.Ticker != "") {
			chosen = row
			have = true
		}
	}
	if !have || chosen.Ticker == "" || chosen.Name == "" {
		return Identity{}, false
	}
	return Identity{
		ShareClassFIGI: class,
		CompositeFIGI:  chosen.CompositeFIGI,
		Ticker:         chosen.Ticker,
		Name:           chosen.Name,
		SecurityType:   chosen.SecurityType,
		SecurityType2:  chosen.SecurityType2,
	}, true
}

func (r *Resolver) isinVenueRows(ctx context.Context, isin string) ([]Row, error) {
	isin = normalizeISIN(isin)
	if isin == "" {
		return nil, errors.New("openfigi isin is empty")
	}
	if r == nil || r.client == nil {
		return nil, errors.New("openfigi client is not configured")
	}
	got := r.resolveJobs(ctx, []Job{{IDType: "ID_ISIN", IDValue: isin}}, true)
	if len(got) != 1 {
		return nil, errors.New("openfigi lookup returned no result")
	}
	return linkRowsFrom(got[0], true)
}

// linkFailure is an outage, a rate limit, or a request OpenFIGI did not
// accept. Those stop the link. "No identifier found" does not: the
// unlisted check still decides that holding.
func linkFailure(err error) bool {
	return networkFailure(err) || errors.Is(err, ErrRejected)
}

// linkRowsFrom returns every stored or fetched row. A 429 or an outage
// with no stored body is the error, and nothing was written. A per-job
// {"error"} on the venue lookup and on the ticker lookup is a rejected
// request, not a missing listing. Venue warnings that are not "no
// identifier" stay a rejected request too.
func linkRowsFrom(one resolved, venue bool) ([]Row, error) {
	if networkFailure(one.Err) {
		return nil, one.Err
	}
	if one.Result.Error != "" {
		return nil, fmt.Errorf("api.openfigi.com: %s: %w", clipUpstream(one.Result.Error), ErrRejected)
	}
	if len(one.Result.Data) > 0 && (one.Err == nil || errors.Is(one.Err, ErrAmbiguous)) {
		return one.Result.Data, nil
	}
	if one.Err != nil {
		return nil, one.Err
	}
	if strings.Contains(one.Result.Warning, "No identifier found") || len(one.Result.Data) == 0 {
		return nil, ErrNoMatch
	}
	if one.Result.Warning != "" {
		if venue {
			return nil, ErrRejected
		}
		return nil, fmt.Errorf("api.openfigi.com: %s", clipUpstream(one.Result.Warning))
	}
	return one.Result.Data, nil
}
