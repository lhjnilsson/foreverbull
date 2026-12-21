package openfigi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/ticker"
)

const (
	defaultMappingURL = "https://api.openfigi.com/v3/mapping"
	userAgent         = "foreverbull (+https://github.com/lhjnilsson/foreverbull)"
	// bodyLimit bounds one mapping response. A keyed batch of 100 jobs
	// fits well under it.
	bodyLimit       = 4 << 20
	openFIGITimeout = 30 * time.Second
	// OpenFIGI documents POST /v3/mapping as 10 jobs and 25 requests a
	// minute without a key, and 100 jobs and 250 requests a minute with
	// one. A request over the job cap is rejected with 413.
	jobsWithoutKey      = 10
	jobsWithKey         = 100
	maxRateLimitRetries = 3
	maxRetryAfter       = 2 * time.Minute
	headerAPIKey        = "X-OPENFIGI-APIKEY"
)

// Job is one OpenFIGI mapping. ExchCode is US for this phase.
type Job struct {
	IDType          string
	IDValue         string
	ExchCode        string
	IncludeUnlisted bool
}

// Row is one OpenFIGI mapping hit.
type Row struct {
	FIGI                string `json:"figi"`
	Name                string `json:"name"`
	Ticker              string `json:"ticker"`
	ExchCode            string `json:"exchCode"`
	CompositeFIGI       string `json:"compositeFIGI"`
	ShareClassFIGI      string `json:"shareClassFIGI"`
	SecurityType        string `json:"securityType"`
	SecurityType2       string `json:"securityType2"`
	MarketSector        string `json:"marketSector"`
	SecurityDescription string `json:"securityDescription"`
}

// Result is one job's answer, in the same order as the jobs.
type Result struct {
	Data    []Row  `json:"data"`
	Warning string `json:"warning"`
	Error   string `json:"error"`
}

// Client calls OpenFIGI /v3/mapping. A key is optional. Without one the
// client sends no API-key header and batches 10 jobs. The key is never
// written into an error or a log line.
type Client struct {
	baseURL string
	key     string
	http    *http.Client
	// wait replaces the pause after a 429. Tests record the delay.
	wait func(ctx context.Context, d time.Duration) error
	// pace is the minimum gap between mapping requests. Nil does not pace.
	pace interface{ Wait(context.Context) error }
	// log is copied at construction. It never receives the API key.
	log componentLog
}

// ClientOptions configures the mapping client. BaseURL must be https,
// or http on a loopback host for a test. An empty BaseURL is the
// public mapping endpoint.
type ClientOptions struct {
	BaseURL string
	APIKey  string
	HTTP    *http.Client
	Wait    func(ctx context.Context, d time.Duration) error
	Pace    interface{ Wait(context.Context) error }
}

// NewClient builds a mapping client. A refused host is an error and no
// request is sent.
func NewClient(opt ClientOptions) (*Client, error) {
	base := opt.BaseURL
	if base == "" {
		base = defaultMappingURL
	}
	if err := allowURL(base); err != nil {
		return nil, err
	}
	httpClient := opt.HTTP
	if httpClient == nil {
		httpClient = &http.Client{Timeout: openFIGITimeout}
	}
	wait := opt.Wait
	if wait == nil {
		wait = sleep
	}
	return &Client{
		baseURL: base,
		key:     strings.TrimSpace(opt.APIKey),
		http:    httpClient,
		wait:    wait,
		pace:    opt.Pace,
		log:     processLog(),
	}, nil
}

// HasKey reports whether an API key will be sent. The key itself is not returned.
func (c *Client) HasKey() bool {
	return c != nil && c.key != ""
}

// MarketResult is one ID_ISIN lookup with no exchCode filter.
// Rows and Err are that job's answer.
type MarketResult struct {
	ISIN string
	Rows []Row
	Err  error
}

// MapISINMarkets posts one ID_ISIN lookup with no exchCode filter, so the
// answer can name a listing outside the US.
func (c *Client) MapISINMarkets(ctx context.Context, isin string) ([]Row, error) {
	results, err := c.MapISINsMarkets(ctx, []string{isin})
	if err != nil {
		return nil, err
	}
	if len(results) != 1 {
		return nil, errors.New("openfigi mapping returned no result")
	}
	return results[0].Rows, results[0].Err
}

// MapISINsMarkets posts one ID_ISIN job per ISIN, with no exchCode, so
// each answer can name a listing outside the US. Jobs go out BatchSize
// at a time, which is OpenFIGI's job cap. Results are in the same order
// as isins. A 429 is retried like Map. A failed request is that error on
// each ISIN from the failed batch onward, and earlier batches keep the
// results they already received.
func (c *Client) MapISINsMarkets(ctx context.Context, isins []string) ([]MarketResult, error) {
	if c == nil {
		return nil, errors.New("openfigi client is not configured")
	}
	if len(isins) == 0 {
		return nil, errors.New("openfigi mapping has no jobs")
	}
	size := c.BatchSize()
	out := make([]MarketResult, len(isins))
	for start := 0; start < len(isins); start += size {
		end := start + size
		if end > len(isins) {
			end = len(isins)
		}
		jobs := make([]Job, end-start)
		for i, isin := range isins[start:end] {
			jobs[i] = Job{IDType: "ID_ISIN", IDValue: isin}
		}
		results, err := c.mapBatch(ctx, jobs)
		if err != nil || len(results) != len(jobs) {
			if err == nil {
				err = fmt.Errorf("%s returned %d results for %d jobs", c.host(), len(results), len(jobs))
			}
			for i := start; i < len(isins); i++ {
				out[i] = MarketResult{ISIN: isins[i], Err: err}
			}
			return out, nil
		}
		for i := range jobs {
			rows, rowErr := marketRows(results[i])
			out[start+i] = MarketResult{ISIN: isins[start+i], Rows: rows, Err: rowErr}
		}
	}
	return out, nil
}

func marketRows(result Result) ([]Row, error) {
	if result.Error != "" {
		return nil, fmt.Errorf("api.openfigi.com: %s", clipUpstream(result.Error))
	}
	if strings.Contains(result.Warning, "No identifier found") {
		return nil, ErrNoMatch
	}
	return result.Data, nil
}

// BatchSize is 100 with a key and 10 without one.
func (c *Client) BatchSize() int {
	if c.HasKey() {
		return jobsWithKey
	}
	return jobsWithoutKey
}

// Map posts jobs in batches and returns one result per job, in order.
// A 429 waits for Retry-After and is sent again, up to maxRateLimitRetries.
func (c *Client) Map(ctx context.Context, jobs []Job) ([]Result, error) {
	if c == nil {
		return nil, errors.New("openfigi client is not configured")
	}
	if len(jobs) == 0 {
		return nil, errors.New("openfigi mapping has no jobs")
	}
	size := c.BatchSize()
	out := make([]Result, 0, len(jobs))
	for start := 0; start < len(jobs); start += size {
		end := start + size
		if end > len(jobs) {
			end = len(jobs)
		}
		part, err := c.mapBatch(ctx, jobs[start:end])
		if err != nil {
			return nil, err
		}
		out = append(out, part...)
	}
	return out, nil
}

func (c *Client) mapBatch(ctx context.Context, jobs []Job) ([]Result, error) {
	body, err := encodeJobs(jobs)
	if err != nil {
		return nil, err
	}
	var last error
	for attempt := 0; attempt <= maxRateLimitRetries; attempt++ {
		if c.pace != nil {
			if err := c.pace.Wait(ctx); err != nil {
				return nil, err
			}
		}
		results, retryAfter, err := c.post(ctx, body)
		if err == nil {
			if len(results) != len(jobs) {
				return nil, fmt.Errorf("%s returned %d results for %d jobs", c.host(), len(results), len(jobs))
			}
			return results, nil
		}
		last = err
		if retryAfter <= 0 || attempt == maxRateLimitRetries {
			break
		}
		if retryAfter > maxRetryAfter {
			return nil, fmt.Errorf("%s asked to wait longer than %s: %w", c.host(), maxRetryAfter, ErrRateLimited)
		}
		if err := c.wait(ctx, retryAfter); err != nil {
			return nil, err
		}
	}
	return nil, last
}

func (c *Client) post(ctx context.Context, body []byte) ([]Result, time.Duration, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.baseURL, bytes.NewReader(body))
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", c.host(), err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", userAgent)
	if c.key != "" {
		req.Header.Set(headerAPIKey, c.key)
	}
	resp, err := c.do(req)
	if err != nil {
		return nil, 0, fmt.Errorf("%s: %w", c.host(), ErrUnreachable)
	}
	defer resp.Body.Close()
	// Host and status only. The API key is a header and is not logged.
	c.log.info().Str("host", c.host()).Int("status", resp.StatusCode).Msg("openfigi mapping")
	payload, err := io.ReadAll(io.LimitReader(resp.Body, bodyLimit))
	if err != nil {
		return nil, 0, fmt.Errorf("%s response couldn't be read: %w", c.host(), ErrRejected)
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return nil, retryAfter(resp.Header.Get("Retry-After")), &statusError{host: c.host(), code: resp.StatusCode}
	}
	if resp.StatusCode != http.StatusOK {
		return nil, 0, &statusError{host: c.host(), code: resp.StatusCode}
	}
	var results []Result
	if err := json.Unmarshal(payload, &results); err != nil {
		return nil, 0, fmt.Errorf("%s response couldn't be read: %w", c.host(), ErrRejected)
	}
	return results, 0, nil
}

// RequestJSON is the one job as it is sent, without the surrounding array.
func RequestJSON(job Job) ([]byte, error) {
	raw, err := encodeJobs([]Job{job})
	if err != nil {
		return nil, err
	}
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil || len(list) != 1 {
		return nil, errors.New("openfigi request couldn't be encoded")
	}
	return list[0], nil
}

type statusError struct {
	host string
	code int
}

func (e *statusError) Error() string {
	if e == nil {
		return "openfigi status"
	}
	return fmt.Sprintf("%s returned %d", e.host, e.code)
}

func (e *statusError) Is(target error) bool {
	if e == nil {
		return false
	}
	switch target {
	case ErrRateLimited:
		return e.code == http.StatusTooManyRequests
	case ErrKeyRejected:
		return e.code == http.StatusUnauthorized || e.code == http.StatusForbidden
	case ErrUnreachable:
		return e.code >= 500
	case ErrRejected:
		return e.code >= 300 && e.code < 500 &&
			e.code != http.StatusTooManyRequests &&
			e.code != http.StatusUnauthorized &&
			e.code != http.StatusForbidden
	default:
		return false
	}
}

// do sends the request and does not follow a redirect. Go would keep
// X-OPENFIGI-APIKEY on a redirect to another host.
func (c *Client) do(req *http.Request) (*http.Response, error) {
	base := c.http
	if base == nil {
		base = http.DefaultClient
	}
	clone := *base
	clone.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	return clone.Do(req)
}

func encodeJobs(jobs []Job) ([]byte, error) {
	type body struct {
		IDType          string `json:"idType"`
		IDValue         string `json:"idValue"`
		ExchCode        string `json:"exchCode,omitempty"`
		IncludeUnlisted bool   `json:"includeUnlistedEquities,omitempty"`
	}
	out := make([]body, len(jobs))
	for i, job := range jobs {
		if job.ExchCode != "" && job.ExchCode != "US" {
			return nil, fmt.Errorf("openfigi exchCode %q is not US", job.ExchCode)
		}
		if job.IDType != "TICKER" && job.IDType != "ID_ISIN" {
			return nil, fmt.Errorf("openfigi idType %q is not supported", job.IDType)
		}
		if strings.TrimSpace(job.IDValue) == "" {
			return nil, errors.New("openfigi idValue is empty")
		}
		if job.IDType == "TICKER" && !acceptableTicker(job.IDValue) {
			return nil, fmt.Errorf("openfigi ticker %q is not a ticker", job.IDValue)
		}
		out[i] = body(job)
	}
	return json.Marshal(out)
}

// acceptableTicker is ticker.Valid, or the slash spelling OpenFIGI uses
// for a share class (BRK/B). The slash is not in ticker.Valid. The
// caller's spelling (BRK-B) is what ticker.Valid checks; this accepts
// the converted form that is actually sent.
func acceptableTicker(value string) bool {
	if ticker.Valid(value) {
		return true
	}
	_, _, ok := mapping.ParseShareClass(value)
	return ok
}

func (c *Client) host() string {
	u, err := url.Parse(c.baseURL)
	if err != nil || u.Hostname() == "" {
		return "api.openfigi.com"
	}
	return u.Hostname()
}

func allowURL(raw string) error {
	u, err := url.Parse(raw)
	if err != nil {
		return fmt.Errorf("openfigi url: %w", err)
	}
	host := strings.ToLower(u.Hostname())
	if host == "" {
		return errors.New("openfigi url has no host")
	}
	if refusedHost(host) {
		return fmt.Errorf("openfigi client refuses host %s", host)
	}
	if u.Scheme == "https" {
		return nil
	}
	if u.Scheme == "http" && loopback(host) {
		return nil
	}
	return fmt.Errorf("openfigi client refuses host %s", host)
}

func refusedHost(host string) bool {
	switch host {
	case "markets.businessinsider.com", "businessinsider.com", "www.businessinsider.com",
		"www.onvista.de", "onvista.de", "api.onvista.de":
		return true
	default:
		return strings.HasSuffix(host, ".onvista.de") || strings.HasSuffix(host, ".businessinsider.com")
	}
}

func loopback(host string) bool {
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func retryAfter(header string) time.Duration {
	header = strings.TrimSpace(header)
	if header == "" {
		return 0
	}
	seconds, err := strconv.ParseInt(header, 10, 64)
	if err != nil || seconds < 0 {
		return 0
	}
	// Cap before the multiply so a huge Retry-After cannot overflow.
	maxSeconds := int64(maxRetryAfter / time.Second)
	if seconds > maxSeconds {
		seconds = maxSeconds + 1
	}
	return time.Duration(seconds) * time.Second
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
