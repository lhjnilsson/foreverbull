package command

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	financeServicePB "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

const (
	missingDriverCopy = "Couldn't load data for backtest 'demo': the data service is missing its database driver " +
		"(psycopg). This is a bug in the Foreverbull install, not in your strategy or settings. Nothing was saved, " +
		"so run `fbull backtest create` again once it's fixed."
	missingDriverNoNameCopy = "Couldn't load data for backtest 'demo': the data service is missing its database " +
		"driver. This is a bug in the Foreverbull install, not in your strategy or settings. Nothing was saved, " +
		"so run `fbull backtest create` again once it's fixed."
	unreachableCopy = "Couldn't load data for backtest 'demo': Foreverbull's data service isn't reachable. Run " +
		"`fbenv status` to check it's running. Nothing was saved, so run `fbull backtest create` again after that."
	otherFailureCopy = "Couldn't load data for backtest 'demo': the data service failed while ingesting prices. " +
		"Nothing was saved, so run `fbull backtest create` again once it's fixed."
	secretPassword = "s3cr3t-Pa55"
)

func TestIngestFailureMessage(t *testing.T) {
	missingDriver := status.Error(codes.FailedPrecondition,
		"the data service is missing its database driver (psycopg)\nDetails: ModuleNotFoundError: No module named 'psycopg'")
	connection := status.Error(codes.Unavailable,
		"the data service could not connect to database at postgresql://foreverbull:***@db.internal:5432/foreverbull"+
			"\nDetails: OperationalError: connection refused")

	tests := []struct {
		name     string
		cause    error
		removed  bool
		expected string
	}{
		{
			name:     "missing driver, backtest removed: UX copy and the cause after the details marker",
			cause:    fmt.Errorf("error ingesting: %w", missingDriver),
			removed:  true,
			expected: missingDriverCopy + "\nDetails: ModuleNotFoundError: No module named 'psycopg'",
		},
		{
			name:    "missing driver, delete failed: tells the user to delete first, not that nothing was saved",
			cause:   fmt.Errorf("error ingesting: %w", missingDriver),
			removed: false,
			expected: "Couldn't load data for backtest 'demo': the data service is missing its database driver " +
				"(psycopg). This is a bug in the Foreverbull install, not in your strategy or settings. The backtest " +
				"was partly saved and couldn't be removed. Run `fbull backtest delete demo` first. Run " +
				"`fbull backtest create` again once it's fixed." +
				"\nDetails: ModuleNotFoundError: No module named 'psycopg'",
		},
		{
			name:     "missing driver with an unexpected reason: the reason text is not echoed",
			cause:    status.Error(codes.FailedPrecondition, "Traceback: boom\nDetails: ImportError: boom"),
			removed:  true,
			expected: missingDriverNoNameCopy + "\nDetails: ImportError: boom",
		},
		{
			name:    "database unreachable: fixed UX copy, the Zipline reason is not echoed",
			cause:   fmt.Errorf("error ingesting: %w", connection),
			removed: true,
			expected: unreachableCopy + "\nDetails: the Zipline pod couldn't reach Postgres: the data service could not connect to database at " +
				"postgresql://foreverbull:***@db.internal:5432/foreverbull: OperationalError: connection refused",
		},
		{
			name:    "database unreachable, delete failed",
			cause:   fmt.Errorf("error ingesting: %w", connection),
			removed: false,
			expected: "Couldn't load data for backtest 'demo': Foreverbull's data service isn't reachable. Run " +
				"`fbenv status` to check it's running. The backtest was partly saved and couldn't be " +
				"removed. Run `fbull backtest delete demo` first. Run `fbull backtest create` again after that." +
				"\nDetails: the Zipline pod couldn't reach Postgres: the data service could not connect to database at " +
				"postgresql://foreverbull:***@db.internal:5432/foreverbull: OperationalError: connection refused",
		},
		{
			name: "broker can't reach the Zipline pod: same line, details name that hop",
			cause: fmt.Errorf("error ingesting: %w", status.Error(codes.Unavailable,
				"connection error: desc = \"transport: Error while dialing: dial tcp 10.96.0.12:50055: connect: connection refused\"")),
			removed: true,
			expected: unreachableCopy + "\nDetails: the broker couldn't reach the Zipline pod: connection error: desc = " +
				"\"transport: Error while dialing: dial tcp 10.96.0.12:50055: connect: connection refused\"",
		},
		{
			name:     "other data service failure: fixed reason, the exception only in details",
			cause:    status.Error(codes.Internal, "the data service failed\nDetails: KeyError: 'AAPL'"),
			removed:  true,
			expected: otherFailureCopy + "\nDetails: KeyError: 'AAPL'",
		},
		{
			name:     "plain error without a gRPC status: its whole text goes to details",
			cause:    errors.New("error getting zipline engine: pod not ready"),
			removed:  true,
			expected: otherFailureCopy + "\nDetails: error getting zipline engine: pod not ready",
		},
		{
			name:     "older data service: raw exception text is never the reason",
			cause:    status.Error(codes.Unknown, "Exception calling application: KeyError: 'AAPL'"),
			removed:  true,
			expected: otherFailureCopy + "\nDetails: Exception calling application: KeyError: 'AAPL'",
		},
		{
			name:     "empty status message: no details line",
			cause:    status.Error(codes.Internal, ""),
			removed:  true,
			expected: otherFailureCopy,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			message := ingestFailureMessage("demo", readIngestFailure(tc.cause), tc.removed)
			require.Equal(t, tc.expected, message)
			// The CLI shows only the part before the details marker by default.
			shown, _, _ := strings.Cut(message, ingestDetailsMarker)
			require.NotContains(t, shown, "Error")
			require.NotContains(t, shown, "Exception")
		})
	}
}

// An older data service image sends the whole URL. The broker must not copy
// the password into its log or the CLI message.
func TestIngestFailureMessageRedactsPasswords(t *testing.T) {
	cause := status.Error(codes.Unknown, "Exception calling application: Could not connect to database at "+
		"postgresql://foreverbull:"+secretPassword+"@postgres:5432/foreverbull (OperationalError: "+
		"postgres://admin:"+secretPassword+"@10.0.0.1/x refused)")

	message := ingestFailureMessage("demo", readIngestFailure(fmt.Errorf("error ingesting: %w", cause)), true)

	require.NotContains(t, message, secretPassword)
	require.Contains(t, message, "postgresql://foreverbull:***@postgres:5432/foreverbull")
	require.Contains(t, message, "postgres://admin:***@10.0.0.1/x")
}

func TestRedactURLPasswords(t *testing.T) {
	tests := []struct {
		text     string
		expected string
	}{
		{"postgresql://u:p@h:5432/db", "postgresql://u:***@h:5432/db"},
		{"at postgresql+psycopg://u:p%40ss@h/db.", "at postgresql+psycopg://u:***@h/db."},
		{"no password postgresql://u@h/db", "no password postgresql://u@h/db"},
		{"no url here: a:b@c", "no url here: a:b@c"},
	}
	for _, tc := range tests {
		require.Equal(t, tc.expected, redactURLPasswords(tc.text))
	}
}

// missingSessionsMessage with every day inside the spans, removed and not.
func TestMissingSessionsMessageRemovedOrNot(t *testing.T) {
	t.Parallel()
	days := []time.Time{time.Date(2024, 2, 14, 0, 0, 0, 0, time.UTC)}
	gaps := []symbolGaps{{symbol: "XYZ", sessions: []int{0}}}
	require.Equal(t, "Couldn't load data for backtest 'oef-2024q1': yahoo is missing prices for XYZ on 2024-02-14, "+
		"a trading day. The backtest wasn't saved. Try another provider with --provider, or change the backtest "+
		"dates, then run `fbull backtest create` again.",
		missingSessionsMessage("oef-2024q1", "yahoo", days, gaps, true))
	require.Equal(t, "Couldn't load data for backtest 'oef-2024q1': yahoo is missing prices for XYZ on 2024-02-14, "+
		"a trading day. The backtest was partly saved and couldn't be removed. Run `fbull backtest delete oef-2024q1` "+
		"first. Try another provider with --provider, or change the backtest dates, then run "+
		"`fbull backtest create` again.",
		missingSessionsMessage("oef-2024q1", "yahoo", days, gaps, false))
}

// Both download-step messages in backtest.go, removed and not.
func TestSymbolDownloadMessage(t *testing.T) {
	t.Parallel()
	start := &pb.Date{Year: 2024, Month: 1, Day: 1}
	end := &pb.Date{Year: 2024, Month: 3, Day: 31}
	for _, tc := range []struct {
		errText, removed, kept string
	}{
		{
			errText: "no price data for XYZ",
			removed: "Couldn't load data for backtest 'oef-2024q1': yahoo has no prices for XYZ between 2024-01-01 and " +
				"2024-03-31. The backtest wasn't saved. Check the symbol and dates, or try another provider with " +
				"--provider, then run `fbull backtest create` again.",
			kept: "Couldn't load data for backtest 'oef-2024q1': yahoo has no prices for XYZ between 2024-01-01 and " +
				"2024-03-31. The backtest was partly saved and couldn't be removed. Run `fbull backtest delete " +
				"oef-2024q1` first. Check the symbol and dates, or try another provider with --provider, then " +
				"run `fbull backtest create` again.",
		},
		{
			errText: "no identity for XYZ",
			removed: "Couldn't load data for backtest 'oef-2024q1': yahoo doesn't identify XYZ well enough to follow " +
				"ticker changes, so it can't be used. The backtest wasn't saved. Remove XYZ, then run " +
				"`fbull backtest create` again.",
			kept: "Couldn't load data for backtest 'oef-2024q1': yahoo doesn't identify XYZ well enough to follow " +
				"ticker changes, so it can't be used. The backtest was partly saved and couldn't be removed. Run " +
				"`fbull backtest delete oef-2024q1` first. Remove XYZ, then run `fbull backtest create` again.",
		},
		{
			errText: "yahoo sent an invalid price for XYZ on 2024-02-14 (0, negative or not a number)",
			removed: "Couldn't load data for backtest 'oef-2024q1': yahoo sent an invalid price for XYZ on 2024-02-14 " +
				"(0, negative or not a number). The backtest wasn't saved. Try another provider with --provider, " +
				"or report it at https://github.com/lhjnilsson/foreverbull/issues.",
			kept: "Couldn't load data for backtest 'oef-2024q1': yahoo sent an invalid price for XYZ on 2024-02-14 " +
				"(0, negative or not a number). The backtest was partly saved and couldn't be removed. Run " +
				"`fbull backtest delete oef-2024q1` first. Try another provider with --provider, or report it " +
				"at https://github.com/lhjnilsson/foreverbull/issues.",
		},
		{
			errText: "yahoo has more than one instrument for XYZ",
			removed: "Couldn't load data for backtest 'oef-2024q1': yahoo has more than one instrument for XYZ. The " +
				"backtest wasn't saved. Use the exact ticker with its exchange suffix (for example VOD.L), or use " +
				"another provider with --provider.",
			kept: "Couldn't load data for backtest 'oef-2024q1': yahoo has more than one instrument for XYZ. The " +
				"backtest was partly saved and couldn't be removed. Run `fbull backtest delete oef-2024q1` first. " +
				"Use the exact ticker with its exchange suffix (for example VOD.L), or use another provider " +
				"with --provider.",
		},
		{
			errText: "connection reset by peer",
			removed: "Couldn't load data for backtest 'oef-2024q1': the price download failed for XYZ. The backtest " +
				"wasn't saved. Wait a few minutes, or use another provider with --provider, then run `fbull backtest create` again.",
			kept: "Couldn't load data for backtest 'oef-2024q1': the price download failed for XYZ. The backtest was " +
				"partly saved and couldn't be removed. Run `fbull backtest delete oef-2024q1` first. Wait a few " +
				"minutes, or use another provider with --provider, then run `fbull backtest create` again.",
		},
	} {
		require.Equal(t, tc.removed, symbolDownloadMessage("oef-2024q1", "yahoo", "XYZ", start, end, tc.errText, true))
		require.Equal(t, tc.kept, symbolDownloadMessage("oef-2024q1", "yahoo", "XYZ", start, end, tc.errText, false))
	}

	// Yahoo doesn't know the ticker. The lead names yahoo even when --provider
	// is something else, and the next step does not offer another provider.
	startFB := &pb.Date{Year: 2019, Month: 1, Day: 2}
	endFB := &pb.Date{Year: 2019, Month: 12, Day: 31}
	require.EqualError(t, errors.New(symbolDownloadMessage("fb-2019", "alpaca", "FB", startFB, endFB, "unknown symbol FB", true)),
		"Couldn't load data for backtest 'fb-2019': yahoo doesn't know the symbol FB. The backtest wasn't saved. "+
			"Check the symbol, or use the company's current ticker if it has changed, then run `fbull backtest create` again.")
	require.EqualError(t, errors.New(symbolDownloadMessage("fb-2019", "alpaca", "FB", startFB, endFB, "unknown symbol FB", false)),
		"Couldn't load data for backtest 'fb-2019': yahoo doesn't know the symbol FB. The backtest was partly saved and "+
			"couldn't be removed. Run `fbull backtest delete fb-2019` first. Check the symbol, or use the company's "+
			"current ticker if it has changed, then run `fbull backtest create` again.")
	require.EqualError(t, errors.New(symbolDownloadMessage("fb-2019", "yahoo", "FB", startFB, endFB,
		`Get "https://query2.finance.yahoo.com/v10/finance/quoteSummary/FB": connection reset`, true)),
		"Couldn't load data for backtest 'fb-2019': the price download failed for FB. The backtest "+
			"wasn't saved. Wait a few minutes, or use another provider with --provider, then run `fbull backtest create` again.")
	require.EqualError(t, errors.New(symbolDownloadMessage("fb-2019", "yahoo", "FB", startFB, endFB,
		"fail to get asset for symbol FB: HTTP 500 Internal Server Error", true)),
		"Couldn't load data for backtest 'fb-2019': the price download failed for FB. The backtest "+
			"wasn't saved. Wait a few minutes, or use another provider with --provider, then run `fbull backtest create` again.")
	// A 200 with no error code and an empty result is this text, not
	// "unknown symbol". It stays the failed-download sentence.
	require.EqualError(t, errors.New(symbolDownloadMessage("fb-2019", "yahoo", "FB", startFB, endFB,
		"no results found", true)),
		"Couldn't load data for backtest 'fb-2019': the price download failed for FB. The backtest "+
			"wasn't saved. Wait a few minutes, or use another provider with --provider, then run `fbull backtest create` again.")
	require.EqualError(t, errors.New(symbolDownloadMessage("oef-2024q1", "yahoo", "XYZ", start, end,
		"more than one company used XYZ", true)),
		"Couldn't load data for backtest 'oef-2024q1': yahoo doesn't know the symbol XYZ, and more than one company "+
			"used XYZ between 2024-01-01 and 2024-03-31, so foreverbull can't tell which one to read. The backtest "+
			"wasn't saved. Remove XYZ, then run `fbull backtest create` again.")
	require.EqualError(t, errors.New(symbolDownloadMessage("fb-window", "yahoo", "XYZ", startFB, endFB,
		"couldn't read ticker history for XYZ", true)),
		"Couldn't load data for backtest 'fb-window': foreverbull couldn't read its ticker history for XYZ. "+
			"The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	require.EqualError(t, errors.New(symbolDownloadMessage("fb-2019", "yahoo", "FB", startFB, endFB,
		"yahoo took too long to respond for FB", true)),
		"Couldn't load data for backtest 'fb-2019': yahoo took too long to respond for FB. The backtest "+
			"wasn't saved. Wait a few minutes, or use another provider with --provider, then run `fbull backtest create` again.")

	require.Equal(t, "Couldn't load data for backtest 'oef-2024q1': symbol 2 of 3 isn't a valid ticker. Use 1 to 32 "+
		"letters, digits, or . ^ = _ -. The backtest wasn't saved. Fix that symbol and run `fbull backtest create` again.",
		invalidTickerMessage("oef-2024q1", 2, 3, true))
	require.Equal(t, "Couldn't load data for backtest 'oef-2024q1': symbol 2 of 3 isn't a valid ticker. Use 1 to 32 "+
		"letters, digits, or . ^ = _ -. The backtest was partly saved and couldn't be removed. Run `fbull backtest "+
		"delete oef-2024q1` first. Fix that symbol and run `fbull backtest create` again.",
		invalidTickerMessage("oef-2024q1", 2, 3, false))
}

const (
	noPricesCopy = "Couldn't load data for backtest 'oef-2024q1': there are no stored prices for META (earlier FB) " +
		"between 2024-01-02 and 2024-03-28. The backtest wasn't saved. " +
		"Try another provider with --provider, then run `fbull backtest create` again."
	noPricesBlockCopy = "Couldn't load data for backtest 'oef-2024q1': 2 symbols have no stored prices. " +
		"The backtest wasn't saved.\n" +
		"  META (earlier FB): no prices between 2024-01-02 and 2024-03-28.\n" +
		"  OEF: no prices between 2024-01-02 and 2024-03-28.\n" +
		"Try another provider with --provider, then run `fbull backtest create` again."
	noPricesAndGapsCopy = "Couldn't load data for backtest 'oef-2024q1': 2 symbols are missing prices. " +
		"The backtest wasn't saved.\n" +
		"  META (earlier FB): no prices between 2024-01-02 and 2024-03-28.\n" +
		"  OEF: no prices on 2024-02-14, 2024-02-20.\n" +
		"Try another provider with --provider, or change the backtest dates, then run `fbull backtest create` again."
	tickerHistoryCopy = "Couldn't load data for backtest 'oef-2024q1': foreverbull couldn't read its record of " +
		"ticker changes, so renamed symbols can't be followed. The backtest wasn't saved. " +
		"Run `fbenv status` to check that the environment is running, then run `fbull backtest create` again."
)

// The data service refuses an ingest with ABORTED and the user's sentence,
// with no details marker. That sentence is the step's whole message.
func TestIngestFailureMessageShowsARefusalAsWritten(t *testing.T) {
	tests := []struct {
		name     string
		sentence string
		removed  bool
		expected string
	}{
		{name: "no prices for one symbol", sentence: noPricesCopy, removed: true, expected: noPricesCopy},
		{name: "no prices for several symbols", sentence: noPricesBlockCopy, removed: true, expected: noPricesBlockCopy},
		{name: "ticker history unreadable", sentence: tickerHistoryCopy, removed: true, expected: tickerHistoryCopy},
		{name: "no prices and missing sessions", sentence: noPricesAndGapsCopy, removed: true, expected: noPricesAndGapsCopy},
		{
			name:     "no prices for one symbol, delete failed: partly saved, delete first",
			sentence: noPricesCopy,
			removed:  false,
			expected: "Couldn't load data for backtest 'oef-2024q1': there are no stored prices for META (earlier FB) " +
				"between 2024-01-02 and 2024-03-28. The backtest was partly saved and couldn't be removed. " +
				"Run `fbull backtest delete oef-2024q1` first. Try another provider with --provider, " +
				"then run `fbull backtest create` again.",
		},
		{
			name:     "no prices for several symbols, delete failed: partly saved, delete first",
			sentence: noPricesBlockCopy,
			removed:  false,
			expected: "Couldn't load data for backtest 'oef-2024q1': 2 symbols have no stored prices. " +
				"The backtest was partly saved and couldn't be removed.\n" +
				"  META (earlier FB): no prices between 2024-01-02 and 2024-03-28.\n" +
				"  OEF: no prices between 2024-01-02 and 2024-03-28.\n" +
				"Run `fbull backtest delete oef-2024q1` first. Try another provider with --provider, " +
				"then run `fbull backtest create` again.",
		},
		{
			name:     "no prices and missing sessions, delete failed: partly saved, delete first",
			sentence: noPricesAndGapsCopy,
			removed:  false,
			expected: "Couldn't load data for backtest 'oef-2024q1': 2 symbols are missing prices. " +
				"The backtest was partly saved and couldn't be removed.\n" +
				"  META (earlier FB): no prices between 2024-01-02 and 2024-03-28.\n" +
				"  OEF: no prices on 2024-02-14, 2024-02-20.\n" +
				"Run `fbull backtest delete oef-2024q1` first. Try another provider with --provider, " +
				"or change the backtest dates, then run `fbull backtest create` again.",
		},
		{
			name:     "ticker history unreadable, delete failed: partly saved, delete first",
			sentence: tickerHistoryCopy,
			removed:  false,
			expected: "Couldn't load data for backtest 'oef-2024q1': foreverbull couldn't read its record of " +
				"ticker changes, so renamed symbols can't be followed. " +
				"The backtest was partly saved and couldn't be removed. " +
				"Run `fbull backtest delete oef-2024q1` first. Run `fbenv status` to check that the " +
				"environment is running, then run `fbull backtest create` again.",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			cause := fmt.Errorf("error ingesting: %w", status.Error(codes.Aborted, tc.sentence))
			message := ingestFailureMessage("oef-2024q1", readIngestFailure(cause), tc.removed)
			require.Equal(t, tc.expected, message)
			require.NotContains(t, message, ingestDetailsMarker)
		})
	}
}

// A refusal that names another backtest, or one that carries details, is not
// shown as the reason: the fixed lead is, with the text behind --verbose.
func TestIngestFailureMessageKeepsTheLeadForAnUnexpectedRefusal(t *testing.T) {
	other := status.Error(codes.Aborted, "Couldn't load data for backtest 'other': boom")
	require.Equal(t, otherFailureCopy+"\nDetails: Couldn't load data for backtest 'other': boom",
		ingestFailureMessage("demo", readIngestFailure(other), true))

	detailed := status.Error(codes.Aborted, "Couldn't load data for backtest 'demo': boom\nDetails: KeyError: 'AAPL'")
	require.Equal(t, otherFailureCopy+"\nDetails: KeyError: 'AAPL'",
		ingestFailureMessage("demo", readIngestFailure(detailed), true))
}

// Each saved claim becomes BacktestPricesLeft and keeps a single run step.
// A message with none of those claims only gains that sentence.
func TestWithoutSavedClaim(t *testing.T) {
	leftover := usercopy.BacktestPricesLeft()
	once := leftover + " Run `fbull backtest create` again once it's fixed."
	after := leftover + " Run `fbull backtest create` again after that."
	driver := ingestFailureMessage("test-backtest", readIngestFailure(fmt.Errorf("error ingesting: %w",
		status.Error(codes.FailedPrecondition, "the data service is missing its database driver (psycopg)"+
			"\nDetails: ModuleNotFoundError: No module named 'psycopg' (postgresql://foreverbull:s3cr3t@postgres/x)"))), true)
	unreachable := ingestFailureMessage("demo", readIngestFailure(status.Error(codes.Unavailable, "connection refused")), true)
	generic := ingestFailureMessage("demo", readIngestFailure(status.Error(codes.Internal, "the data service failed\nDetails: KeyError: 'AAPL'")), true)
	days := []time.Time{time.Date(2024, 2, 14, 0, 0, 0, 0, time.UTC)}
	notSaved := missingSessionsMessage("oef-2024q1", "yahoo", days, []symbolGaps{{symbol: "XYZ", sessions: []int{0}}}, true)
	tests := []struct {
		name       string
		in, want   string
		runSteps   int
		hideSecret bool
	}{
		{
			name: "psycopg missing driver",
			in:   driver,
			want: "Couldn't load data for backtest 'test-backtest': the data service is missing its database driver " +
				"(psycopg). This is a bug in the Foreverbull install, not in your strategy or settings. " + once +
				"\nDetails: ModuleNotFoundError: No module named 'psycopg' (postgresql://foreverbull:***@postgres/x)",
			runSteps:   1,
			hideSecret: true,
		},
		{
			name: "fbenv status",
			in:   unreachable,
			want: "Couldn't load data for backtest 'demo': Foreverbull's data service isn't reachable. " +
				"Run `fbenv status` to check it's running. " + after +
				"\nDetails: the broker couldn't reach the Zipline pod: connection refused",
			runSteps: 1,
		},
		{
			name: "generic ingest failure",
			in:   generic,
			want: "Couldn't load data for backtest 'demo': the data service failed while ingesting prices. " + once +
				"\nDetails: KeyError: 'AAPL'",
			runSteps: 1,
		},
		{
			name: "backtest wasn't saved",
			in:   notSaved,
			want: "Couldn't load data for backtest 'oef-2024q1': yahoo is missing prices for XYZ on 2024-02-14, " +
				"a trading day. " + leftover + " Try another provider with --provider, or change the backtest " +
				"dates, then run `fbull backtest create` again.",
			runSteps: 1,
		},
		{
			name: "append fallback",
			in:   "context canceled",
			want: "context canceled " + leftover,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := withoutSavedClaim(tc.in, leftover)
			require.Equal(t, tc.want, got)
			require.Equal(t, 1, strings.Count(got, leftover))
			require.Equal(t, tc.runSteps, strings.Count(got, "fbull backtest create"))
			if tc.hideSecret {
				require.NotContains(t, got, "s3cr3t")
			}
		})
	}

	// The row stayed, so the prices join the not-removed clause, before the
	// delete-first step. The cause stays behind the details marker.
	kept := markKept(false, plainSentence(ingestFailureMessage("test-backtest", readIngestFailure(errors.New("boom")), false)))
	keptText, err := pricesLeftMessage("test-backtest", kept)
	require.NoError(t, err)
	require.Equal(t, "Couldn't load data for backtest 'test-backtest': the data service failed while ingesting prices. "+
		"The backtest was partly saved and couldn't be removed, and some of its stored prices couldn't be removed either. "+
		"Run `fbull backtest delete test-backtest` first. "+
		"Run `fbull backtest create` again once it's fixed."+
		"\nDetails: boom", keptText)

	timedOut, err := pricesLeftMessage("test-backtest", context.DeadlineExceeded)
	require.NoError(t, err)
	require.Equal(t, "Couldn't load data for backtest 'test-backtest': the create timed out. "+
		"The backtest wasn't saved, but some of its prices couldn't be removed. They don't stop a new create. "+
		"Run `fbull backtest create` again.", timedOut)

	canceled, err := pricesLeftMessage("test-backtest", context.Canceled)
	require.NoError(t, err)
	require.Equal(t, "Couldn't load data for backtest 'test-backtest': the create was canceled. "+
		"The backtest wasn't saved, but some of its prices couldn't be removed. They don't stop a new create. "+
		"Run `fbull backtest create` again.", canceled)

	none, err := pricesLeftMessage("test-backtest", nil)
	require.NoError(t, err)
	require.Equal(t, "The backtest wasn't saved, but some of its prices couldn't be removed. They don't stop a new create. "+
		"Run `fbull backtest create` again once it's fixed.", none)
}

// A refusal for this backtest without "The backtest wasn't saved." can't be
// rewritten for a backtest that wasn't removed, so the fixed lead is used.
func TestIngestFailureMessageKeepsTheLeadWhenARefusalCantSayDeleteFirst(t *testing.T) {
	refusal := status.Error(codes.Aborted, "Couldn't load data for backtest 'demo': boom.")
	require.Equal(t, "Couldn't load data for backtest 'demo': the data service failed while ingesting prices. "+
		"The backtest was partly saved and couldn't be removed. Run `fbull backtest delete demo` first. "+
		"Run `fbull backtest create` again once it's fixed."+
		"\nDetails: Couldn't load data for backtest 'demo': boom.",
		ingestFailureMessage("demo", readIngestFailure(refusal), false))
}

// A row-kept message without the not-removed sentence used to panic.
// withPricesKept returns the sentinel. The user-facing error is tested
// on the cleanup path.
func TestMemberLookupErrorKeepsTheFooterUnlessEveryLineIsUnread(t *testing.T) {
	t.Parallel()
	start := time.Date(2021, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2021, 9, 30, 0, 0, 0, 0, time.UTC)
	const header = "Couldn't load data for backtest 'fb-window': 2 symbols couldn't be used. The backtest wasn't saved.\n"
	const footer = "Then run `fbull backtest create` again."
	const oneUnread = "  XYZ: foreverbull couldn't read its ticker history. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.\n"
	const twoUnread = "  QQQ, XYZ: foreverbull couldn't read their ticker history. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.\n"

	require.EqualError(t, memberLookupError("fb-window", []memberLookupFailure{
		{symbol: "AAA"},
		{symbol: "XYZ", unread: true},
	}, start, end), header+
		"  AAA: yahoo didn't respond when looking it up. Wait a few minutes.\n"+
		oneUnread+footer)

	require.EqualError(t, memberLookupError("fb-window", []memberLookupFailure{
		{symbol: "XYZ", unread: true},
		{symbol: "QQQ", unread: true},
	}, start, end), header+twoUnread)

	require.EqualError(t, memberLookupError("fb-window", []memberLookupFailure{
		{symbol: "AAA", unknown: true},
		{symbol: "XYZ", unread: true},
	}, start, end), header+
		"  AAA: yahoo doesn't know this symbol. Remove it.\n"+
		oneUnread+footer)
}

func TestNilDatabaseReachesTheTickerHistorySentence(t *testing.T) {
	client := new(financeServicePB.MockMarketdataClient)
	client.On("GetAsset", mock.Anything, &financeServicePB.GetAssetRequest{
		Identifier: &financeServicePB.GetAssetRequest_Symbol{Symbol: "XYZ"},
	}).Return(nil, status.Error(codes.NotFound, "unknown symbol XYZ"))
	var buf bytes.Buffer
	previous := log.Logger
	log.Logger = zerolog.New(&buf)
	t.Cleanup(func() { log.Logger = previous })

	start := time.Date(2021, 7, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2021, 9, 30, 0, 0, 0, 0, time.UTC)
	failures, err := lookupMemberAssets(context.Background(), nil, client, []string{"XYZ"}, nil, start, end)
	require.NoError(t, err)
	require.Len(t, failures, 1)
	require.True(t, failures[0].unread)
	got := memberLookupError("fb-window", failures, start, end)
	require.EqualError(t, got, "Couldn't load data for backtest 'fb-window': foreverbull couldn't read its ticker history for XYZ. "+
		"The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.")
	require.NotContains(t, got.Error(), "unknown symbol")
	require.NotContains(t, got.Error(), "Remove")
	require.Contains(t, buf.String(), "no database to read ticker aliases")
}

func TestWithPricesKeptDoesNotPanicWithoutTheNotRemovedSentence(t *testing.T) {
	t.Parallel()
	text, err := withPricesKept("context canceled")
	require.Empty(t, text)
	require.ErrorIs(t, err, errRowKeptShape)
}
