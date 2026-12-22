package marketdata

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestBlockedErrorNamesProviderAndSuggestsTheOther(t *testing.T) {
	t.Parallel()
	require.EqualError(t, &BlockedError{Provider: "stooq", Symbol: "AAPL"},
		"Stooq blocked the download for AAPL (it returned a bot-check page instead of data). Retry with --provider yahoo.")
	require.EqualError(t, &BlockedError{Provider: "yahoo", Symbol: "MSFT"},
		"Yahoo blocked the download for MSFT (it returned a bot-check page instead of data). Retry with --provider stooq.")
	require.EqualError(t, &BlockedError{Provider: "stooq", Symbol: "AAPL", Refused: true},
		"Stooq blocked the download for AAPL (it refused the request instead of returning data). Retry with --provider yahoo.")
	require.EqualError(t, &BlockedError{Provider: "yahoo", Symbol: "MSFT", Refused: true},
		"Yahoo blocked the download for MSFT (it refused the request instead of returning data). Retry with --provider stooq.")
	require.EqualError(t, &BlockedError{Provider: "stooq", Symbol: "AAPL", APIKeyRequired: true},
		"Stooq requires an API key to download AAPL. Retry with --provider yahoo.")
}

func TestClassifyBlock(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		provider    string
		contentType string
		body        string
		want        blockKind
	}{
		{name: "html content type", contentType: "text/html; charset=utf-8", body: "anything", want: blockedByBotCheck},
		{name: "markup without content type", body: "  <html></html>", want: blockedByBotCheck},
		{name: "access denied", contentType: "text/plain", body: "Access denied", want: blockedByRefusal},
		{name: "access denied lowercase", contentType: "text/plain", body: "access denied.\n", want: blockedByRefusal},
		{name: "stooq api key line", contentType: "text/plain", body: "Get your apikey: https://stooq.com/q/d/?s=aapl.us&get_apikey", want: blockedByAPIKey},
		{name: "stooq api key line mixed case", contentType: "text/plain", body: "  GET YOUR APIKEY: https://stooq.com/q/d/?s=AAPL.US&GET_APIKEY\n", want: blockedByAPIKey},
		{name: "api key with a space", contentType: "text/plain", body: "An API key is required", want: blockedByAPIKey},
		{name: "html that mentions an api key", contentType: "text/html", body: "<html>Get your apikey: https://stooq.com/q/d/?s=aapl.us&get_apikey</html>", want: blockedByBotCheck},
		{name: "markup that mentions an api key", body: "  <html>api key required</html>", want: blockedByBotCheck},
		{name: "stooq csv", contentType: "text/csv", body: "Date,Open,High,Low,Close,Volume\n", want: notBlocked},
		{name: "stooq csv row", contentType: "text/csv", body: "Date,Open,High,Low,Close,Volume\n2021-01-04,133.52,133.61,126.76,129.41,100\n", want: notBlocked},
		{name: "stooq no data", contentType: "text/plain", body: "No data", want: notBlocked},
		{name: "stooq daily limit", contentType: "text/plain", body: "Exceeded the daily hits limit", want: notBlocked},
		{name: "yahoo json", contentType: "application/json", body: `{"chart":{}}`, want: notBlocked},
		{name: "json content type mentions an api key", contentType: "application/json", body: `{"news":[{"title":"The quote mentions an API key"}]}`, want: notBlocked},
		{name: "json content type on the api key line", contentType: "application/json", body: "Get your apikey: https://stooq.com/q/d/?s=aapl.us&get_apikey", want: notBlocked},
		{name: "json object without a content type mentions an api key", body: `  {"longname":"The quote mentions an API key"}`, want: notBlocked},
		{name: "json array without a content type mentions an api key", body: `[{"title":"API key"}]`, want: notBlocked},
		{name: "api key line at the length limit", contentType: "text/plain", body: "API key" + strings.Repeat(".", apiKeyBodyLimit-len("API key")), want: blockedByAPIKey},
		{name: "api key line past the length limit", contentType: "text/plain", body: "API key" + strings.Repeat(".", apiKeyBodyLimit-len("API key")+1), want: notBlocked},
		{name: "yahoo plain text mentions an api key", provider: "yahoo", contentType: "text/plain", body: "An API key is required", want: notBlocked},
		{name: "empty", contentType: "text/plain", body: "", want: notBlocked},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			provider := tc.provider
			if provider == "" {
				provider = "stooq"
			}
			require.Equal(t, tc.want, classifyBlock(provider, tc.contentType, []byte(tc.body)))
		})
	}
}

// Yahoo has no API key. A short plain-text reply that mentions one is not
// Stooq's refusal, so the shared helper leaves it for the Yahoo parser.
func TestYahooPlainTextMentioningAPIKeyIsNotBlocked(t *testing.T) {
	t.Parallel()
	body := []byte("An API key is required")
	require.Equal(t, notBlocked, classifyBlock("yahoo", "text/plain", body))
	require.NoError(t, blockedError("yahoo", "MSFT", "text/plain", body))
	require.Equal(t, blockedByAPIKey, classifyBlock("stooq", "text/plain", body))
	err := blockedError("stooq", "AAPL", "text/plain", body)
	require.ErrorIs(t, err, ErrProviderBlocked)
	require.EqualError(t, err, "Stooq requires an API key to download AAPL. Retry with --provider yahoo.")
}

func TestYahooGetOHLCBotCheckIsBlockedError(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!DOCTYPE html><html><body>Please verify you are human</body></html>"))
	}))
	t.Cleanup(srv.Close)

	client := &YahooClient{chartURL: srv.URL + "/"}
	start := time.Date(2021, 1, 4, 0, 0, 0, 0, time.UTC)
	end := time.Date(2021, 1, 6, 0, 0, 0, 0, time.UTC)
	bars, err := client.GetOHLC(context.Background(), "aapl", start, &end)
	require.ErrorIs(t, err, ErrProviderBlocked)
	require.EqualError(t, err,
		"Yahoo blocked the download for AAPL (it returned a bot-check page instead of data). Retry with --provider stooq.")
	require.Nil(t, bars)
}

// An API-key line is ErrProviderBlocked, so a batch stops on the first
// symbol. A bot-check page, "Access denied", the daily limit, "No data",
// and a real CSV stay on the paths they already had.
func TestStooqGetOHLCAPIKeyRefusalIsBlocked(t *testing.T) {
	t.Parallel()

	const apiKeyBody = "Get your apikey: https://stooq.com/q/d/?s=aapl.us&get_apikey"
	const apiKey = "Stooq requires an API key to download AAPL. Retry with --provider yahoo."
	const botCheck = "Stooq blocked the download for AAPL (it returned a bot-check page instead of data). Retry with --provider yahoo."
	const refused = "Stooq blocked the download for AAPL (it refused the request instead of returning data). Retry with --provider yahoo."
	const csv = "Date,Open,High,Low,Close,Volume\n2021-01-04,133.52,133.6115,126.76,129.41,143301887\n"

	cases := []struct {
		name        string
		status      int
		contentType string
		body        string
		want        string
		wantSubstr  string
		apiKey      bool
		noBars      bool
		bars        int
	}{
		{name: "api key http 200", status: http.StatusOK, contentType: "text/plain", body: apiKeyBody, want: apiKey, apiKey: true},
		{name: "api key http 401", status: http.StatusUnauthorized, contentType: "text/plain", body: apiKeyBody, want: apiKey, apiKey: true},
		{name: "api key http 403", status: http.StatusForbidden, contentType: "text/plain; charset=utf-8", body: apiKeyBody + "\n", want: apiKey, apiKey: true},
		{name: "api key sent as csv", status: http.StatusOK, contentType: "text/csv", body: apiKeyBody, want: apiKey, apiKey: true},
		{name: "api key without a content type", status: http.StatusOK, body: "An API key is required", want: apiKey, apiKey: true},
		{name: "html bot check", status: http.StatusOK, contentType: "text/html", body: "<!DOCTYPE html><html><body>Checking your browser</body></html>", want: botCheck},
		{name: "access denied", status: http.StatusOK, contentType: "text/plain", body: "Access denied", want: refused},
		{name: "daily limit", status: http.StatusOK, contentType: "text/plain", body: "Exceeded the daily hits limit", wantSubstr: "daily hits limit"},
		{name: "no data", status: http.StatusOK, contentType: "text/plain", body: "No data", wantSubstr: "missing file", noBars: true},
		{name: "csv", status: http.StatusOK, contentType: "text/csv", body: csv, bars: 1},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if tc.contentType != "" {
					w.Header().Set("Content-Type", tc.contentType)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)

			client, err := NewStooqClient(WithStooqExchange("US"), WithStooqBaseURL(srv.URL))
			require.NoError(t, err)
			start := time.Date(2021, 1, 4, 0, 0, 0, 0, time.UTC)
			end := time.Date(2021, 1, 6, 0, 0, 0, 0, time.UTC)
			bars, err := client.GetOHLC(context.Background(), "AAPL", start, &end)
			if tc.bars > 0 {
				require.NoError(t, err)
				require.Len(t, bars, tc.bars)
				return
			}
			require.Nil(t, bars)
			if tc.want == "" {
				require.NotErrorIs(t, err, ErrProviderBlocked)
				require.ErrorContains(t, err, tc.wantSubstr)
				if tc.noBars {
					require.ErrorIs(t, err, ErrNoBars)
				} else {
					require.NotErrorIs(t, err, ErrNoBars)
				}
				return
			}
			require.ErrorIs(t, err, ErrProviderBlocked)
			require.EqualError(t, err, tc.want)
			var blocked *BlockedError
			require.ErrorAs(t, err, &blocked)
			require.Equal(t, "stooq", blocked.Provider)
			require.Equal(t, "AAPL", blocked.Symbol)
			require.Equal(t, tc.apiKey, blocked.APIKeyRequired)
			if tc.want == refused {
				require.True(t, blocked.Refused)
			} else {
				require.False(t, blocked.Refused)
			}
		})
	}
}

// A Yahoo search body is JSON. A headline that says "API key" is data,
// not Stooq's plain-text refusal, so the search still returns the symbol.
func TestYahooSearchJSONMentioningAPIKeyIsNotBlocked(t *testing.T) {
	t.Parallel()
	const body = `{"quotes":[{"symbol":"AAPL","longname":"Apple quote mentions an API key"}],"news":[{"title":"What an API key is for"}]}`
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)

	client := &YahooClient{searchURL: srv.URL + "/", crumb: "test"}
	symbols, err := client.SearchSymbols(context.Background(), "AAPL")
	require.NotErrorIs(t, err, ErrProviderBlocked)
	require.NoError(t, err)
	require.Equal(t, []string{"AAPL"}, symbols)
}
