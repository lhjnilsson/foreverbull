package openfigi

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
)

// ManualLookup is a manual pin for a ticker. found is false when there
// is no current pin. The resolver does not call OpenFIGI for that ticker.
type ManualLookup interface {
	ManualIdentity(ctx context.Context, ticker string) (Identity, bool, error)
}

// ListingPin is a manual pin reached from an ISIN holding's listing.
// A lookup that does not implement it leaves ISIN resolution unchanged.
type ListingPin interface {
	ManualForListing(ctx context.Context, isin string) (Identity, bool, error)
}

// Resolver maps tickers and ISINs through OpenFIGI and stores every call.
type Resolver struct {
	client *Client
	store  Store
	manual ManualLookup
	now    func() time.Time
	log    componentLog
}

// UseManual makes a manual pin win over OpenFIGI. A nil lookup leaves
// resolution unchanged.
func (r *Resolver) UseManual(lookup ManualLookup) {
	if r == nil {
		return
	}
	r.manual = lookup
}

// NewResolver stores every mapping call in store. store may be nil only
// in a test that does not read observations back.
func NewResolver(client *Client, store Store) *Resolver {
	return &Resolver{client: client, store: store, now: time.Now, log: processLog()}
}

// identityTTL is how long a stored ticker, name, or Yahoo chart meta is
// reused without asking again. The FIGI on an ISIN row is not a name: a
// stale row is still the same instrument, and its ticker and name are
// refreshed when the source can be reached.
const identityTTL = 24 * time.Hour

// ResolveTicker is an identity lookup. A stored answer younger than
// identityTTL is used as it is. An older one inside ObservationRetention
// is refreshed, and that row is used when OpenFIGI cannot be reached.
// A row past the window is not an answer.
func (r *Resolver) ResolveTicker(ctx context.Context, ticker string) (Identity, error) {
	ticker = figiTicker(ticker)
	if ticker == "" {
		return Identity{}, errors.New("openfigi ticker is empty")
	}
	got := r.ResolveTickers(ctx, []string{ticker})
	if len(got) != 1 {
		return Identity{}, errors.New("openfigi ticker lookup returned no result")
	}
	return got[0].ID, got[0].Err
}

// ResolveTickers looks up many tickers. Misses go out in one Map, which
// posts 10 jobs per request without a key and 100 with one, the same as
// an ISIN lookup.
func (r *Resolver) ResolveTickers(ctx context.Context, tickers []string) []resolved {
	jobs := make([]Job, len(tickers))
	for i, ticker := range tickers {
		jobs[i] = Job{IDType: "TICKER", IDValue: figiTicker(ticker), ExchCode: "US"}
	}
	return r.resolveMany(ctx, jobs)
}

// ResolveISIN is an identity lookup for a current US listing.
func (r *Resolver) ResolveISIN(ctx context.Context, isin string) (Identity, error) {
	isin = normalizeISIN(isin)
	if isin == "" {
		return Identity{}, errors.New("openfigi isin is empty")
	}
	return r.resolveCached(ctx, Job{IDType: "ID_ISIN", IDValue: isin, ExchCode: "US"})
}

// ResolveUnlisted repeats an ISIN lookup with unlisted equities included.
func (r *Resolver) ResolveUnlisted(ctx context.Context, isin string) (Identity, error) {
	isin = normalizeISIN(isin)
	if isin == "" {
		return Identity{}, errors.New("openfigi isin is empty")
	}
	return r.resolveCached(ctx, Job{IDType: "ID_ISIN", IDValue: isin, ExchCode: "US", IncludeUnlisted: true})
}

// CurrentTicker is the later-ticker lookup. A stored ticker and name
// younger than identityTTL are used without a request. An older answer
// inside ObservationRetention is refreshed. When OpenFIGI cannot be
// reached, that row is used and the fallback is logged. A row past the
// window is not a ticker. The FIGI is kept. Only the ticker and the name
// are refreshed after identityTTL.
func (r *Resolver) CurrentTicker(ctx context.Context, isin string) (string, string, error) {
	isin = normalizeISIN(isin)
	if isin == "" {
		return "", "", errors.New("openfigi isin is empty")
	}
	id, err := r.resolveCached(ctx, Job{IDType: "ID_ISIN", IDValue: isin, ExchCode: "US"})
	if err != nil {
		return "", "", err
	}
	return id.Ticker, id.Name, nil
}

// Gate accepts an equity whose ticker resolves to one US share class and
// whose Yahoo type and name agree with that answer.
func (r *Resolver) Gate(ctx context.Context, symbol, quoteType, name string) error {
	got := r.ResolveTickers(ctx, []string{figiTicker(symbol)})
	if len(got) != 1 {
		return fmt.Errorf("%s: %w", symbol, marketdata.ErrNoIdentity)
	}
	id := got[0].ID
	err := got[0].Err
	if err != nil {
		if networkFailure(err) {
			return fmt.Errorf("%s: %w", symbol, err)
		}
		return fmt.Errorf("%s: %w", symbol, marketdata.ErrNoIdentity)
	}
	ok, typeErr := TypesMatch(quoteType, id.SecurityType, id.SecurityType2)
	if typeErr != nil || !ok {
		return fmt.Errorf("%s type: %w", symbol, marketdata.ErrNoIdentity)
	}
	if !NamesMatch(name, id.Name) {
		// A stale stored name is not a disagreement with Yahoo's fresh
		// name. The source was down, so the caller hears that.
		if networkFailure(got[0].Cause) {
			return fmt.Errorf("%s: %w", symbol, got[0].Cause)
		}
		return fmt.Errorf("%s name: %w", symbol, marketdata.ErrNoIdentity)
	}
	return nil
}

// WarmTickers resolves every ticker in one batched lookup, so a later Gate
// reads the stored row instead of posting one job per symbol.
func (r *Resolver) WarmTickers(ctx context.Context, tickers []string) error {
	if len(tickers) == 0 {
		return nil
	}
	got := r.ResolveTickers(ctx, tickers)
	for _, one := range got {
		if one.Err == nil || one.Cause != nil || networkFailure(one.Err) || errors.Is(one.Err, ErrNoMatch) || errors.Is(one.Err, ErrAmbiguous) {
			continue
		}
		return one.Err
	}
	return nil
}

func (r *Resolver) clock() time.Time {
	if r != nil && r.now != nil {
		return r.now()
	}
	return time.Now()
}

// fresh reports whether a stored ticker, name, or chart meta is still
// inside identityTTL. A timestamp exactly one TTL old is refreshed.
func (r *Resolver) fresh(at time.Time) bool {
	if at.IsZero() {
		return false
	}
	return r.clock().Before(at.Add(identityTTL))
}

func (r *Resolver) resolveCached(ctx context.Context, job Job) (Identity, error) {
	got := r.resolveMany(ctx, []Job{job})
	if len(got) != 1 {
		return Identity{}, errors.New("openfigi lookup returned no result")
	}
	return got[0].ID, got[0].Err
}

// hasNoMatch reports a stored listed no_match that is still inside
// ObservationRetention. A network failure is not stored, so the row stays
// readable on the next run. A no_match past the window is not a miss: a
// holding that was relisted is not kept "no longer listed" when OpenFIGI
// cannot be asked again.
func (r *Resolver) hasNoMatch(ctx context.Context, isin string) (bool, error) {
	if r == nil || r.store == nil {
		return false, nil
	}
	job := Job{IDType: "ID_ISIN", IDValue: normalizeISIN(isin), ExchCode: "US"}
	_, ok, err := r.withinWindow(r.store.NewestStatus(ctx, ResolverName, RequestKey(job), "no_match"))
	return ok, err
}

// retained reports whether fetchedAt is still inside ObservationRetention.
// A timestamp exactly one window old is expired, the same rule as identityTTL.
func (r *Resolver) retained(at time.Time) bool {
	if at.IsZero() {
		return false
	}
	return r.clock().Before(at.Add(resolverobservation.ObservationRetention))
}

// withinWindow drops a row that can no longer decide a lookup. The newest
// row of a key is the youngest, so an expired newest means every older row
// of that read is expired too.
func (r *Resolver) withinWindow(obs Observation, ok bool, err error) (Observation, bool, error) {
	if err != nil || !ok {
		return obs, ok, err
	}
	if !r.retained(obs.FetchedAt) {
		return Observation{}, false, nil
	}
	return obs, true, nil
}

func networkFailure(err error) bool {
	return errors.Is(err, ErrUnreachable) || errors.Is(err, ErrRateLimited)
}

func (r *Resolver) newestOK(ctx context.Context, key string) (Observation, bool, error) {
	if r.store == nil {
		return Observation{}, false, nil
	}
	return r.withinWindow(r.store.NewestOK(ctx, ResolverName, key))
}

func (r *Resolver) newestAny(ctx context.Context, key string) (Observation, bool, error) {
	if r.store == nil {
		return Observation{}, false, nil
	}
	return r.withinWindow(r.store.Newest(ctx, ResolverName, key))
}

// resolved is one job's identity or the error that names why it failed.
// Cause is the network error a stored row replaced. It is nil when the
// identity came from the network or from a fresh row. Result is the
// stored or fetched body, including every row, so a link can apply its
// own rule instead of uniqueUS.
type resolved struct {
	ID     Identity
	Err    error
	Cause  error
	Result Result
}

// ResolveISINs is a cache-first lookup of many ISINs. Misses go out in
// one Map, which posts 10 jobs per request without a key and 100 with one.
func (r *Resolver) ResolveISINs(ctx context.Context, isins []string) []resolved {
	return r.resolveMany(ctx, isinJobs(isins, false))
}

// ResolveUnlistedMany is ResolveISINs with unlisted equities included.
func (r *Resolver) ResolveUnlistedMany(ctx context.Context, isins []string) []resolved {
	return r.resolveMany(ctx, isinJobs(isins, true))
}

func isinJobs(isins []string, unlisted bool) []Job {
	jobs := make([]Job, len(isins))
	for i, isin := range isins {
		jobs[i] = Job{
			IDType:          "ID_ISIN",
			IDValue:         normalizeISIN(isin),
			ExchCode:        "US",
			IncludeUnlisted: unlisted,
		}
	}
	return jobs
}

func (r *Resolver) resolveMany(ctx context.Context, jobs []Job) []resolved {
	return r.resolveJobs(ctx, jobs, false)
}

// resolveJobs is the store path for one OpenFIGI batch. keepRows is the
// link's TICKER and unfiltered ISIN lookups: a stored body with rows is
// used when the source answers 429 or cannot be reached, if that body is
// still inside ObservationRetention. The identity lookup does not do that
// for an ambiguous body. A row past the window is not a body.
func (r *Resolver) resolveJobs(ctx context.Context, jobs []Job, keepRows bool) []resolved {
	out := make([]resolved, len(jobs))
	missAt := make([]int, 0, len(jobs))
	missJobs := make([]Job, 0, len(jobs))
	stale := make([]Observation, len(jobs))
	haveStale := make([]bool, len(jobs))
	for i, job := range jobs {
		if job.IDValue == "" {
			out[i].Err = errors.New("openfigi isin is empty")
			continue
		}
		if job.IDType == "ID_ISIN" && r.manual != nil {
			pins, ok := r.manual.(ListingPin)
			if ok {
				id, found, pinErr := pins.ManualForListing(ctx, job.IDValue)
				if pinErr != nil {
					out[i].Err = pinErr
					continue
				}
				if found {
					out[i] = resolved{ID: id}
					continue
				}
			}
		}
		if job.IDType == "TICKER" && r.manual != nil {
			id, ok, err := r.manual.ManualIdentity(ctx, job.IDValue)
			if err != nil {
				out[i].Err = err
				continue
			}
			if ok {
				out[i] = resolved{ID: id}
				continue
			}
		}
		key := RequestKey(job)
		newest, hasNewest, err := r.newestAny(ctx, key)
		if err != nil {
			out[i].Err = err
			continue
		}
		obs, ok, err := r.newestOK(ctx, key)
		if err != nil {
			out[i].Err = err
			continue
		}
		// A newer no_match is not hidden by an older ok, even inside the TTL.
		if hasNewest && r.fresh(newest.FetchedAt) && (newest.Status == "no_match" || newest.Status == "ambiguous") {
			result, resErr := resultFromObservation(newest)
			if resErr != nil {
				out[i].Err = resErr
				continue
			}
			if newest.Status == "no_match" {
				out[i] = resolved{Result: result, Err: ErrNoMatch}
			} else {
				out[i] = resolved{Result: result, Err: ErrAmbiguous}
			}
			continue
		}
		freshOK := ok && r.fresh(obs.FetchedAt) && (!hasNewest || !newest.FetchedAt.After(obs.FetchedAt))
		if freshOK {
			id, idErr := identityFromObservation(obs)
			result, resErr := resultFromObservation(obs)
			if resErr != nil {
				out[i].Err = resErr
				continue
			}
			out[i] = resolved{ID: id, Result: result, Err: idErr}
			continue
		}
		// Skip error rows. The newest other row is the stale answer, so a
		// no_match from yesterday is not hidden by an ok row from last quarter.
		switch {
		case hasNewest && newest.Status != "error" && newest.Status != "ok":
			stale[i] = newest
			haveStale[i] = true
		case ok:
			stale[i] = obs
			haveStale[i] = true
		case hasNewest && newest.Status == "ok":
			stale[i] = newest
			haveStale[i] = true
		}
		missAt = append(missAt, i)
		missJobs = append(missJobs, job)
	}
	if len(missJobs) == 0 {
		return out
	}
	// One Map call per OpenFIGI batch. A later batch can fail without
	// throwing away the observations the earlier batches already stored.
	size := 10
	if r.client != nil {
		size = r.client.BatchSize()
		if size < 1 {
			size = 10
		}
	}
	for start := 0; start < len(missJobs); start += size {
		end := start + size
		if end > len(missJobs) {
			end = len(missJobs)
		}
		r.finishBatch(ctx, missJobs[start:end], missAt[start:end], out)
		for _, i := range missAt[start:end] {
			if !haveStale[i] || !networkFailure(out[i].Err) {
				continue
			}
			cause := out[i].Err
			row := stale[i]
			if row.Status == "no_match" {
				// A delisted holding stays delisted while the source is down.
				result, resErr := resultFromObservation(row)
				if resErr != nil {
					out[i].Err = resErr
					continue
				}
				out[i] = resolved{Result: result, Err: ErrNoMatch, Cause: cause}
				continue
			}
			if row.Status != "ok" {
				// An ambiguous body still has the rows a link needs.
				// The identity lookup keeps the network error.
				if !keepRows {
					continue
				}
				result, resErr := resultFromObservation(row)
				if resErr != nil || len(result.Data) == 0 {
					continue
				}
				r.logStored(jobs[i], cause)
				out[i] = resolved{Result: result, Cause: cause}
				continue
			}
			id, idErr := identityFromObservation(row)
			if idErr != nil {
				out[i].Err = idErr
				continue
			}
			result, resErr := resultFromObservation(row)
			if resErr != nil {
				out[i].Err = resErr
				continue
			}
			r.logStored(jobs[i], cause)
			out[i] = resolved{ID: id, Result: result, Cause: cause}
		}
	}
	return out
}

func (r *Resolver) logStored(job Job, cause error) {
	msg := "openfigi is unreachable; using the stored ticker"
	if errors.Is(cause, ErrRateLimited) {
		msg = "openfigi rate limited the request; using the stored ticker"
	}
	ev := r.log.info().Str("host", "api.openfigi.com")
	if job.IDType == "ID_ISIN" {
		ev = ev.Str("isin", job.IDValue)
	} else {
		ev = ev.Str("ticker", job.IDValue)
	}
	ev.Msg(msg)
}

func (r *Resolver) finishBatch(ctx context.Context, jobs []Job, at []int, out []resolved) {
	results, err := r.client.Map(ctx, jobs)
	if err != nil {
		for n, i := range at {
			// A timeout, a 5xx, or a 429 is not an answer. The stored
			// no_match, if there is one, stays the newest row.
			if !networkFailure(err) {
				if writeErr := r.insert(ctx, jobs[n], "error", nil); writeErr != nil {
					out[i].Err = writeErr
					continue
				}
			}
			out[i].Err = err
		}
		return
	}
	for n, i := range at {
		status, id, idErr := classify(results[n])
		raw, marshalErr := json.Marshal(results[n])
		if marshalErr != nil {
			out[i].Err = marshalErr
			continue
		}
		if writeErr := r.insert(ctx, jobs[n], status, raw); writeErr != nil {
			out[i].Err = writeErr
			continue
		}
		out[i] = resolved{ID: id, Result: results[n], Err: idErr}
	}
}

func resultFromObservation(obs Observation) (Result, error) {
	if len(obs.Response) == 0 {
		return Result{}, nil
	}
	var result Result
	if err := json.Unmarshal(obs.Response, &result); err != nil {
		return Result{}, fmt.Errorf("stored observation for %s couldn't be read", obs.RequestKey)
	}
	return result, nil
}

func (r *Resolver) insert(ctx context.Context, job Job, status string, response json.RawMessage) error {
	if r.store == nil {
		return nil
	}
	request, err := RequestJSON(job)
	if err != nil {
		return err
	}
	now := time.Now
	if r.now != nil {
		now = r.now
	}
	return r.store.Insert(ctx, ResolverName, Observation{
		RequestKey: RequestKey(job),
		Request:    request,
		Status:     status,
		Response:   response,
		FetchedAt:  now().UTC(),
	})
}

func identityFromObservation(obs Observation) (Identity, error) {
	if obs.Status != "ok" {
		return Identity{}, fmt.Errorf("stored observation for %s is %s", obs.RequestKey, obs.Status)
	}
	var result Result
	if err := json.Unmarshal(obs.Response, &result); err != nil {
		return Identity{}, fmt.Errorf("stored observation for %s couldn't be read", obs.RequestKey)
	}
	_, id, err := classify(result)
	if err != nil {
		return Identity{}, fmt.Errorf("stored observation for %s: %w", obs.RequestKey, err)
	}
	return id, nil
}

func normalizeISIN(isin string) string {
	isin = strings.ToUpper(strings.TrimSpace(isin))
	if len(isin) != 12 {
		return ""
	}
	for _, r := range isin[:11] {
		if (r < 'A' || r > 'Z') && (r < '0' || r > '9') {
			return ""
		}
	}
	if isin[11] < '0' || isin[11] > '9' {
		return ""
	}
	return isin
}
