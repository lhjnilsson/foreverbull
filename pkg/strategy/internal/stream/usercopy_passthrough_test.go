package stream

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	fbgrpc "github.com/lhjnilsson/foreverbull/internal/grpc"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// usercopyConstructors is every exported usercopy function that returns a
// sentence. TestUsercopyConstructorsPassThrough runs each one through the
// launcher. A new exported function has to be added here, or to
// notASentence when it does not return a sentence.
var usercopyConstructors = []any{
	usercopy.BacktestDeleteFirst,
	usercopy.BacktestSavedAndNext,
	usercopy.BacktestDeleteThenCreate,
	usercopy.BacktestCleanupInternal,
	usercopy.BacktestStartsBeforeCalendar,
	usercopy.RetryStep,
	usercopy.ExecutionReadFailed,
	usercopy.ExecutionIDInvalid,
	usercopy.ExecutionResultMissing,
	usercopy.ExecutionResultTooLarge,
	usercopy.ExecutionClientLost,
	usercopy.ExecutionInterrupted,
	usercopy.ExecutionStatusBackfill,
	usercopy.ExecutionNoticesNotSaved,
	usercopy.ExecutionCreateFailed,
	usercopy.ExecutionWorkersNotStarted,
	usercopy.ExecutionResultNotStored,
	usercopy.ResultUnreadable,
	usercopy.ExecutionAlreadyFinished,
	usercopy.ListedAfterWindow,
	usercopy.NoLongerListed,
	usercopy.IdentityUnreachable,
	usercopy.MoreCauses,
	usercopy.IdentityRateLimited,
	usercopy.IdentityKeyRejected,
	usercopy.IdentityRequestRejected,
	usercopy.TypeDisagreement,
	usercopy.NameDisagreement,
	usercopy.AmbiguousIdentity,
	usercopy.NoIdentity,
	usercopy.ChartAnswerMissing,
	usercopy.NoStartDate,
	usercopy.CloseNotReturned,
	usercopy.CloseOutsideLookback,
	usercopy.QuoteUnavailable,
	usercopy.OffMarketHoldings,
	usercopy.MappingUnusable,
	usercopy.InstrumentNotStored,
	usercopy.ListingRace,
	usercopy.MappingUnchecked,
	usercopy.VenueDisagreement,
	usercopy.OffMarketBenchmark,
	usercopy.ListingPin,
	usercopy.GlobalMarketsCreate,
	usercopy.GlobalMarketsRun,
	usercopy.GlobalMarketsTrading,
	usercopy.GlobalMarketsDeploy,
	usercopy.ListingLookup,
	usercopy.LookupCreate,
	usercopy.LookupRun,
	usercopy.LookupTrading,
	usercopy.LookupDeploy,
	usercopy.GlobalMarketsCreateMixed,
	usercopy.GlobalMarketsRunMixed,
	usercopy.GlobalMarketsTradingMixed,
	usercopy.GlobalMarketsDeployMixed,
	usercopy.GlobalMarketsLead,
	usercopy.GlobalMarketsSuffix,
	usercopy.LaterTickerPrices,
	usercopy.GlobalMarketsOutside,
	usercopy.DeploymentSymbolsUnknown,
	usercopy.DeploymentProfileUnchecked,
	usercopy.DeploymentListingUnexpected,
	usercopy.PinForbidden,
	usercopy.PinShareClassFIGI,
	usercopy.PinCompositeFIGI,
	usercopy.PinFIGISame,
	usercopy.PinConflict,
	usercopy.PinStore,
	usercopy.PinSymbol,
	usercopy.PinName,
	usercopy.NoSecurityRecord,
	usercopy.SymbolsNotPointed,
	usercopy.ManifestNotStored,
	usercopy.RunManifestFailed,
	usercopy.ScreenedConflict,
	usercopy.ScreenedStore,
	usercopy.RunAlgorithmFault,
	usercopy.RunAlgorithmTypeUnread,
	usercopy.RunWorkerLost,
	usercopy.RunEngineLost,
	usercopy.RunEngineCrashed,
	usercopy.RunCanceled,
	usercopy.RunFailureUnclassified,
	usercopy.ServiceImagePull,
	usercopy.ServiceDidNotRun,
	usercopy.ServiceStoppedBeforeRunning,
	usercopy.ServiceStartInternal,
	usercopy.ServiceStartDisabled,
	usercopy.ServiceStartDisabledAfterRegister,
	usercopy.ServiceImageInvalid,
	usercopy.ServiceImageHasCredentials,
	usercopy.ServiceStartNotQueued,
	usercopy.ServiceStartNotRemoved,
	usercopy.ServiceStartNotWired,
	usercopy.InterviewInstanceMissing,
	usercopy.InterviewNoDigest,
	usercopy.InterviewDigestUnreadable,
	usercopy.InterviewDigestMismatch,
	usercopy.InterviewNoInfo,
	usercopy.InterviewUnreachable,
	usercopy.InterviewNoFunctions,
	usercopy.InterviewNotStored,
	usercopy.InterviewTimedOut,
	usercopy.InterviewInstanceDown,
	usercopy.InterviewNotStopped,
	usercopy.InterviewInterrupted,
	usercopy.InterviewInterruptedNotStopped,
	usercopy.InstanceLeftByRestart,
	usercopy.InterviewNotReady,
	usercopy.AlgorithmTooLarge,
	usercopy.AlgorithmTooManyFunctions,
	usercopy.AlgorithmTooManyParameters,
	usercopy.AlgorithmFunctionNameTooLong,
	usercopy.AlgorithmParameterKeyTooLong,
	usercopy.AlgorithmParameterTypeTooLong,
	usercopy.AlgorithmDefaultTooLong,
	usercopy.AlgorithmTooManyNamespaces,
	usercopy.AlgorithmNamespaceTooLong,
	usercopy.AlgorithmFilePathTooLong,
	usercopy.ServiceAlreadyReady,
	usercopy.ServiceRefreshBusy,
	usercopy.ServiceRefreshInError,
	usercopy.ServiceRefreshImageInvalid,
	usercopy.ServiceRefreshImageHasCredentials,
	usercopy.ServiceRefreshNotReady,
	usercopy.ServiceRefreshLost,
	usercopy.ServiceRefreshDisabled,
	usercopy.ServiceRefreshNotQueued,
	usercopy.ServiceRefreshNotRestored,
	usercopy.ServiceRefreshNotWired,
	usercopy.ServiceBeingChecked,
	usercopy.ServiceStopImageInvalid,
	usercopy.ServiceStopImageHasCredentials,
	usercopy.ServiceNotRunning,
	usercopy.ServiceStopUnlisted,
	usercopy.ServiceStopTooMany,
	usercopy.ServiceStopNotQueued,
	usercopy.ServiceStopNotWired,
	usercopy.ServicePodsAtCap,
	usercopy.ServicePodsUncounted,
	usercopy.ServicePodCapInvalid,
	usercopy.SnapshotCacheReadFailed,
	usercopy.SnapshotCacheWriteFailed,
	usercopy.ETFNoHoldingsAtStart,
	usercopy.ETFNoHoldingsInWindow,
	usercopy.HoldingsListUnusable,
	usercopy.BacktestHoldingsAsOfMissing,
	usercopy.HoldingsAsOfMissing,
	usercopy.ETFHoldingsGap,
	usercopy.BacktestStopFailed,
	usercopy.TradingSessionStopFailed,
	usercopy.ExperimentDigestMissing,
	usercopy.BacktestDigestMissing,
	usercopy.ExperimentPreDigest,
	usercopy.BacktestPreDigest,
	usercopy.ExperimentAlgorithmMissing,
	usercopy.ExperimentCommand,
	usercopy.ExperimentServiceNotStarted,
	usercopy.BacktestServiceNotStarted,
	usercopy.ExperimentInterrupted,
	usercopy.ExperimentInterruptedNotStopped,
	usercopy.ExperimentRunFailed,
	usercopy.ExperimentSessionDialFailed,
	usercopy.ExperimentExecutionRunFailed,
	usercopy.ExperimentExecutionReported,
	usercopy.ExperimentExecutionNotCreated,
	usercopy.ExperimentSessionNotRead,
	usercopy.ExperimentSessionNotCreated,
	usercopy.ExperimentSessionNotStarted,
	usercopy.ExperimentSessionDidNotStart,
	usercopy.ExperimentBacktestMissing,
	usercopy.ExperimentExecutionResultNotStored,
	usercopy.DeploymentListingNotStored,
	usercopy.DeploymentStartFailed,
	usercopy.DryRunRecorded,
	usercopy.DryRunPortfolioUnreadable,
	usercopy.UnknownTradingProfile,
	usercopy.NoTradingProfiles,
	usercopy.DeployNeedsName,
	usercopy.DeployNeedsRevision,
	usercopy.ExperimentNeedsName,
	usercopy.ExperimentNeedsRevision,
	usercopy.MissedSessionClose,
	usercopy.DeploymentStopFailed,
	usercopy.StrategyCreateNeedsName,
	usercopy.StrategyNameHasControl,
	usercopy.StrategyNameTooLong,
	usercopy.StrategyAlreadyExists,
	usercopy.StrategyCreateForbidden,
	usercopy.VersionChangeForbidden,
	usercopy.VersionNeedsStrategyName,
	usercopy.VersionStrategyNameHasControl,
	usercopy.VersionStrategyNameTooLong,
	usercopy.VersionNeedsImage,
	usercopy.VersionImageHasControl,
	usercopy.VersionImageTooLong,
	usercopy.VersionStrategyMissing,
	usercopy.VersionImageMissing,
	usercopy.VersionStrategyForbidden,
	usercopy.VersionImageForbidden,
	usercopy.VersionRevConflict,
	usercopy.VersionStrategyAmbiguous,
	usercopy.VersionImageAmbiguous,
	usercopy.ExecutionBacktestCheckFailed,
	usercopy.BacktestCreateQueueFull,
	usercopy.BacktestIngestionMissing,
	usercopy.BacktestPricesLeft,
	usercopy.BacktestSessionQueueFull,
	usercopy.ExperimentQueueFull,
	usercopy.TradingProviderMissing,
	usercopy.TradingProviderUnknown,
	usercopy.StooqExchangeUnsupported,
	usercopy.XNYSCalendarNotStored,
	usercopy.ScheduleCalendarNotStored,
	usercopy.CalendarNotStored,
	usercopy.CalendarOutside,
	usercopy.BacktestRunUnreachable,
	usercopy.TradingSessionUnreachable,
}

// notASentence is an exported usercopy function that does not build a sentence.
var notASentence = map[string]struct{}{
	"IsBacktestStartsBeforeCalendar": {},
}

func TestUsercopyConstructorsPassThrough(t *testing.T) {
	t.Parallel()

	exported := exportedUsercopyFuncs(t)
	seen := map[string]any{}
	for _, fn := range usercopyConstructors {
		name := constructorName(t, fn)
		if _, dup := seen[name]; dup {
			t.Fatalf("usercopy.%s is listed twice", name)
		}
		seen[name] = fn
	}
	for name := range exported {
		_, listed := seen[name]
		_, skipped := notASentence[name]
		switch {
		case listed && skipped:
			t.Errorf("usercopy.%s is both a sentence and not a sentence", name)
		case !listed && !skipped:
			t.Errorf("usercopy.%s is a new constructor and is not run through the launcher", name)
		}
	}
	for name := range seen {
		if _, ok := exported[name]; !ok {
			t.Errorf("usercopy.%s is not an exported function", name)
		}
	}
	for name := range notASentence {
		if _, ok := exported[name]; !ok {
			t.Errorf("usercopy.%s is not an exported function", name)
		}
	}
	if t.Failed() {
		return
	}

	raw := status.Error(codes.FailedPrecondition, "markets.go:45: open /etc/foreverbull/profiles.yaml: permission denied")
	for _, pass := range passThroughs() {
		got := pass.fn("mean-rev", "spy", raw)
		require.NotContains(t, got.Error(), "markets.go")
		require.NotContains(t, got.Error(), "profiles.yaml")
		require.NotContains(t, got.Error(), "permission denied")
	}

	for name, fn := range seen {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			sentences := callConstructor(t, fn)
			require.NotEmpty(t, sentences)
			for _, sentence := range sentences {
				require.NotEmpty(t, strings.TrimSpace(sentence))
				want := usercopy.ExperimentExecutionReported("mean-rev", sentence)
				for _, code := range []codes.Code{
					codes.FailedPrecondition,
					codes.InvalidArgument,
					codes.Internal,
					codes.Canceled,
					codes.Unavailable,
					codes.DeadlineExceeded,
				} {
					tagged := fbgrpc.UserSentence(code, sentence)
					for _, pass := range passThroughs() {
						require.Equal(t, want, pass.fn("mean-rev", "spy", tagged).Error(), "%s %s", pass.name, code)
					}
				}
				plain := status.Error(codes.FailedPrecondition, sentence)
				hidden := runExecutionError("mean-rev", "spy", plain)
				require.NotEqual(t, want, hidden.Error())
				require.Equal(t, usercopy.ExperimentExecutionRunFailed("mean-rev", "spy"), hidden.Error())
			}
		})
	}
}

type passThrough struct {
	name string
	fn   func(string, string, error) error
}

func passThroughs() []passThrough {
	return []passThrough{
		{"run", runExecutionError},
		{"store", storeResultError},
		{"create", executionCreateError},
	}
}

func constructorName(t *testing.T, fn any) string {
	t.Helper()
	value := reflect.ValueOf(fn)
	require.Equal(t, reflect.Func, value.Kind())
	full := runtime.FuncForPC(value.Pointer()).Name()
	name := full[strings.LastIndex(full, ".")+1:]
	require.NotEmpty(t, name)
	return name
}

func callConstructor(t *testing.T, fn any) []string {
	t.Helper()
	value := reflect.ValueOf(fn)
	typ := value.Type()
	args := make([]reflect.Value, typ.NumIn())
	for i := range typ.NumIn() {
		args[i] = sampleArg(t, typ.In(i))
	}
	var outs []reflect.Value
	func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				t.Fatalf("panic: %v", recovered)
			}
		}()
		outs = value.Call(args)
	}()
	var sentences []string
	errorType := reflect.TypeOf((*error)(nil)).Elem()
	for _, out := range outs {
		if out.Kind() == reflect.String {
			text := out.String()
			require.NotEmpty(t, strings.TrimSpace(text))
			sentences = append(sentences, text)
			continue
		}
		if out.Type().Implements(errorType) {
			require.True(t, out.IsNil(), out.Interface())
		}
	}
	return sentences
}

func sampleArg(t *testing.T, typ reflect.Type) reflect.Value {
	t.Helper()
	switch typ {
	case reflect.TypeOf(""):
		return reflect.ValueOf("Failed")
	case reflect.TypeOf(0):
		return reflect.ValueOf(2)
	case reflect.TypeOf(true):
		return reflect.ValueOf(true)
	case reflect.TypeOf(time.Duration(0)):
		return reflect.ValueOf(2 * time.Second)
	case reflect.TypeOf(time.Time{}):
		return reflect.ValueOf(time.Date(2024, 3, 14, 0, 0, 0, 0, time.UTC))
	case reflect.TypeOf(usercopy.Role(0)):
		return reflect.ValueOf(usercopy.RoleFile)
	case reflect.TypeOf(usercopy.MarketSymbol{}):
		return reflect.ValueOf(usercopy.MarketSymbol{
			Symbol: "VOD.L", Place: "London", Currency: "GBP", Suffix: "L", Provider: "yahoo",
		})
	case reflect.TypeOf(usercopy.HoldingsFault{}):
		return reflect.ValueOf(usercopy.HoldingsFault{Row: 2, Label: "AAPL", Kind: usercopy.HoldingsNoISIN})
	}
	if typ.Kind() == reflect.Slice {
		element := sampleArg(t, typ.Elem())
		slice := reflect.MakeSlice(typ, 1, 1)
		slice.Index(0).Set(element)
		return slice
	}
	if typ.Kind() == reflect.Pointer {
		target := reflect.New(typ.Elem())
		target.Elem().Set(sampleArg(t, typ.Elem()))
		return target
	}
	t.Fatalf("no sample for %s", typ)
	return reflect.Value{}
}

func exportedUsercopyFuncs(t *testing.T) map[string]struct{} {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	require.True(t, ok)
	dir := filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "internal", "usercopy")
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	found := map[string]struct{}{}
	set := token.NewFileSet()
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		parsed, err := parser.ParseFile(set, filepath.Join(dir, name), nil, 0)
		require.NoError(t, err)
		for _, decl := range parsed.Decls {
			fn, isFunc := decl.(*ast.FuncDecl)
			if !isFunc || fn.Recv != nil || !fn.Name.IsExported() {
				continue
			}
			found[fn.Name.Name] = struct{}{}
		}
	}
	require.NotEmpty(t, found)
	return found
}
