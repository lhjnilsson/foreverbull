package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/numfmt"
	"github.com/lhjnilsson/foreverbull/internal/redact"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	financeapi "github.com/lhjnilsson/foreverbull/pkg/finance/api"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/mapping"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/ticker"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	internal_pb "github.com/lhjnilsson/foreverbull/pkg/pb"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/finance"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type MarketdataServer struct {
	servicePb.UnimplementedMarketdataServer

	pgx        *pgxpool.Pool
	marketdata supplier.Marketdata
}

const pinNameLimit = 200

func requirePinAdmin(ctx context.Context) error {
	if !environment.GetAuthEnabled() {
		return nil
	}
	account, ok := auth.FromContext(ctx)
	if !ok || account.ID == "" {
		return auth.GRPCStatus(auth.ErrUnauthorized)
	}
	if account.Scope == auth.ScopeRead {
		return status.Error(codes.PermissionDenied, usercopy.PinForbidden())
	}
	if account.Role != auth.RoleAdmin {
		return status.Error(codes.PermissionDenied, usercopy.PinForbidden())
	}
	return nil
}

func (fs *MarketdataServer) PinInstrument(ctx context.Context, req *servicePb.PinInstrumentRequest) (*servicePb.PinInstrumentResponse, error) {
	if err := requirePinAdmin(ctx); err != nil {
		return nil, err
	}
	symbol := strings.TrimSpace(req.GetSymbol())
	if !ticker.Valid(symbol) {
		return nil, status.Error(codes.InvalidArgument, usercopy.PinSymbol())
	}
	if utf8.RuneCountInString(strings.TrimSpace(req.GetName())) > pinNameLimit {
		return nil, status.Error(codes.InvalidArgument, usercopy.PinName(symbol))
	}
	if sentence := pinInput(symbol, req.GetShareClassFigi(), req.GetCompositeFigi()); sentence != "" {
		return nil, status.Error(codes.InvalidArgument, sentence)
	}
	if fs == nil || fs.pgx == nil {
		log.Error().Msg("pin store is not configured")
		return nil, status.Error(codes.Internal, usercopy.PinStore())
	}
	pinned, err := securitymaster.PinInstrument(ctx, fs.pgx, securitymaster.PinRequest{
		Symbol:         symbol,
		ShareClassFIGI: req.GetShareClassFigi(),
		CompositeFIGI:  req.GetCompositeFigi(),
		Name:           req.GetName(),
	})
	if err != nil {
		log.Error().Err(err).Str("symbol", ticker.Logged(symbol)).Msg("pin was not stored")
		sentence, input := pinSentence(symbol, err)
		code := codes.Internal
		if input {
			code = codes.InvalidArgument
		}
		return nil, status.Error(code, sentence)
	}
	return &servicePb.PinInstrumentResponse{
		InstrumentId:   pinned.InstrumentID,
		Symbol:         pinned.Symbol,
		ShareClassFigi: pinned.ShareClassFIGI,
		CompositeFigi:  pinned.CompositeFIGI,
		Name:           pinned.Name,
	}, nil
}

func pinInput(symbol, share, composite string) string {
	share = strings.ToUpper(strings.TrimSpace(share))
	composite = strings.ToUpper(strings.TrimSpace(composite))
	if !securitymaster.ValidFIGI(share) {
		return usercopy.PinShareClassFIGI(symbol)
	}
	if !securitymaster.ValidFIGI(composite) {
		return usercopy.PinCompositeFIGI(symbol)
	}
	if share == composite {
		return usercopy.PinFIGISame(symbol)
	}
	return ""
}

func pinSentence(symbol string, err error) (string, bool) {
	var conflict *securitymaster.PinConflictError
	if errors.As(err, &conflict) {
		return usercopy.PinConflict(symbol), true
	}
	switch {
	case errors.Is(err, securitymaster.ErrSameFIGI):
		return usercopy.PinFIGISame(symbol), true
	case errors.Is(err, securitymaster.ErrShareClassFIGI):
		return usercopy.PinShareClassFIGI(symbol), true
	case errors.Is(err, securitymaster.ErrCompositeFIGI):
		return usercopy.PinCompositeFIGI(symbol), true
	case errors.Is(err, securitymaster.ErrInvalidTicker), errors.Is(err, securitymaster.ErrEmptySymbol):
		return usercopy.PinSymbol(), true
	default:
		return usercopy.PinStore(), false
	}
}

func NewMarketdataServer(pgx *pgxpool.Pool, md supplier.Marketdata) *MarketdataServer {
	return &MarketdataServer{
		pgx:        pgx,
		marketdata: md,
	}
}

func (fs *MarketdataServer) GetAsset(ctx context.Context, req *servicePb.GetAssetRequest) (*servicePb.GetAssetResponse, error) {
	identifier := req.GetIdentifier()
	if identifier == nil {
		return nil, fmt.Errorf("identifier is nil")
	}
	var asset *pb.Asset
	var err error
	switch identifier := identifier.(type) {
	case *servicePb.GetAssetRequest_Symbol:
		asset, err = fs.marketdata.GetAsset(ctx, identifier.Symbol)
		if err != nil {
			if errors.Is(err, marketdata.ErrNoIdentity) {
				// The provider served the lookup and the equity does not
				// resolve to one US share class, so it can't be followed
				// across ticker changes. Callers branch on NotFound plus
				// the shared prefix; the message names only the requested
				// symbol and the cause stays in the log.
				log.Error().Err(redact.URLError(err)).Str("symbol", identifier.Symbol).
					Msg("getting asset failed: no identity")
				return nil, status.Error(codes.NotFound, financeapi.NoIdentityMessage(identifier.Symbol))
			}
			if errors.Is(err, marketdata.ErrUnknownSymbol) {
				// Yahoo answered that it has no quote for the ticker. Callers
				// branch on NotFound plus the shared prefix. Yahoo's own text
				// stays in the log.
				log.Error().Err(redact.URLError(err)).Str("symbol", identifier.Symbol).
					Msg("getting asset failed: yahoo doesn't know the symbol")
				return nil, status.Error(codes.NotFound, financeapi.UnknownSymbolMessage(identifier.Symbol))
			}
			return nil, fmt.Errorf("error getting asset: %w", redact.URLError(err))
		}
	case *servicePb.GetAssetRequest_Isin:
		assets, err := fs.marketdata.SearchAsset(ctx, identifier.Isin)
		if err != nil {
			return nil, fmt.Errorf("error getting asset: %w", redact.URLError(err))
		}
		if len(assets) == 0 {
			return nil, fmt.Errorf("asset not found by isin: %s", identifier.Isin)
		}
		for _, a := range assets {
			if a.ISIN == identifier.Isin {
				asset = a
				break
			}
		}
	default:
		return nil, fmt.Errorf("unknown identifier type: %T", identifier)
	}
	if asset == nil {
		return nil, fmt.Errorf("asset not found: %s", req.GetSymbol())
	}

	return &servicePb.GetAssetResponse{
		Asset: asset,
	}, nil
}

// GetIndex looks up every member of the index at the provider, so it is
// limited to an editor or an admin like DownloadHistoricalData.
func (fs *MarketdataServer) GetIndex(ctx context.Context, req *servicePb.GetIndexRequest) (*servicePb.GetIndexResponse, error) {
	if err := requireTradingEditor(ctx); err != nil {
		return nil, err
	}
	assets, err := fs.marketdata.GetIndex(ctx, req.GetSymbol())
	if err != nil {
		// The cause, which names each member that failed, is logged
		// redacted; the client-facing interceptor keeps it off the status.
		redacted := redact.URLError(err)
		log.Error().Err(redacted).Str("symbol", req.GetSymbol()).Msg("getting index failed")
		return nil, fmt.Errorf("error getting index: %w", redacted)
	}

	return &servicePb.GetIndexResponse{
		Assets: assets,
	}, nil
}

const downloadWorkers = 10

// One DownloadHistoricalData stops after FINANCE_TASK_TIME_LIMIT (2h by
// default). At the shared provider rates a 10,000-symbol download takes
// about an hour on Yahoo or Alpaca and about 85 minutes on Stooq, so 2h
// leaves room for 429 backoffs while a hung provider still can't hold the
// request and its workers forever. Symbols stored before the limit stay
// stored.

// errDownloadTimeLimit is the ctx cause when downloadTimeLimit ends a
// download, so it is told apart from the client's own deadline or cancel.
var errDownloadTimeLimit = errors.New("download time limit reached")

// metadataProvider is the provider GetAsset asks, whatever the request's
// price provider: asset metadata stays on Yahoo.
const metadataProvider = "yahoo"

// downloadSymbols returns one spelling per folded stored name, in request
// order. A separated share class (BRK.B, BRK-B, BRK/B) is kept so the
// provider is asked for that spelling; a joined BRKB stays BRKB. Repeats
// of the same stored name are left out. Bars are stored under the folded
// name.
//
// More than marketdata.MaxDownloadSymbols distinct symbols is
// InvalidArgument; counting stops at the first symbol over the cap. Nothing
// is fetched or stored then. The caller has already refused a symbol outside
// the ticker pattern (blank included) by its position.
func downloadSymbols(symbols []string) ([]string, error) {
	// Distinct stored names, the count marketdata.DownloadSymbolCount gives
	// backtest create.
	seen := make(map[string]int, min(len(symbols), marketdata.MaxDownloadSymbols+1))
	out := make([]string, 0, min(len(symbols), marketdata.MaxDownloadSymbols))
	for _, symbol := range symbols {
		name := marketdata.StoredSymbol(symbol)
		if idx, ok := seen[name]; ok {
			// A separated spelling can be formatted for the provider.
			// A joined name that arrived first cannot.
			if _, _, share := mapping.ParseShareClass(symbol); share {
				if _, _, already := mapping.ParseShareClass(out[idx]); !already {
					out[idx] = strings.ToUpper(strings.TrimSpace(symbol))
				}
			}
			continue
		}
		if len(out) == marketdata.MaxDownloadSymbols {
			return nil, status.Error(codes.InvalidArgument, tooManySymbolsMessage)
		}
		seen[name] = len(out)
		spell := name
		if _, _, share := mapping.ParseShareClass(symbol); share {
			spell = strings.ToUpper(strings.TrimSpace(symbol))
		}
		out = append(out, spell)
	}
	return out, nil
}

// tooManySymbolsMessage refuses a request over the per-request cap. Backtest
// create counts the same way before it stores a backtest and shows its own
// sentence with the count; this one is for other callers of the RPC.
var tooManySymbolsMessage = fmt.Sprintf(
	"one download can carry at most %s distinct symbols, and this one has more. Split it into smaller downloads.",
	numfmt.Thousands(marketdata.MaxDownloadSymbols))

// downloadSender serialises Send on the download stream. gRPC doesn't allow
// concurrent SendMsg on one stream, and every download worker reports here.
// The first failed Send calls stop: the client can't get any later result,
// so the workers must not keep fetching and storing for it.
type downloadSender struct {
	mu     sync.Mutex
	stream servicePb.Marketdata_DownloadHistoricalDataServer
	stop   context.CancelFunc
	err    error
	// reported holds every symbol sent, at most MaxDownloadSymbols, so a
	// download stopped by its time limit can name one that didn't finish.
	reported map[string]struct{}
}

// newDownloadSender wires stop, which cancels the download's workers.
func newDownloadSender(stream servicePb.Marketdata_DownloadHistoricalDataServer, stop context.CancelFunc) *downloadSender {
	return &downloadSender{stream: stream, stop: stop}
}

func (s *downloadSender) send(rsp *servicePb.DownloadHistoricalDataResponse) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.err != nil {
		return
	}
	if err := s.stream.Send(rsp); err == nil {
		// A rate-limit frame is not a symbol result. Counting it would hide
		// a symbol the time limit still has to name.
		if rsp.GetRateLimit() != nil {
			return
		}
		if s.reported == nil {
			s.reported = make(map[string]struct{})
		}
		s.reported[rsp.GetSymbol()] = struct{}{}
	} else {
		log.Err(err).Msg("error sending response, stopping the download")
		s.err = err
		// A sender built without newDownloadSender has no stop; it still
		// records the failure and sends nothing more instead of panicking.
		if s.stop != nil {
			s.stop()
		}
	}
}

// firstUnreported is the first of symbols, in request order, that no
// response was sent for, or "" when every one was.
func (s *downloadSender) firstUnreported(symbols []string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, symbol := range symbols {
		if _, ok := s.reported[symbol]; !ok {
			return symbol
		}
	}
	return ""
}

// sendErr is the first failed Send, or nil.
func (s *downloadSender) sendErr() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.err
}

// downloadFailedError is the generic STATUS_ERROR text for a failure whose
// details (DB, driver or provider text) must stay in the log. The RPC is
// reachable by editors, so raw internal errors don't go out.
func downloadFailedError(symbol string) error {
	return fmt.Errorf("couldn't download prices for %s. Try again in a few minutes, "+ //nolint:staticcheck // ST1005: agreed user-facing copy ends with a period
		"or use another provider with --provider.", symbol)
}

// internalDownloadError logs err with context and returns the generic text.
func internalDownloadError(symbol, step string, err error) error {
	log.Error().Err(redact.URLError(err)).Str("symbol", symbol).Str("step", step).Msg("historical data download failed")
	return downloadFailedError(symbol)
}

// noPriceDataError is the STATUS_ERROR text when the provider answered for
// every ticker of the instrument and none has bars. DownloadFinancialData
// uses this prefix for the no-bars sentence; any STATUS_ERROR fails create.
// Only a successful empty answer may produce it. A failed request, search
// or store is reported with downloadFailedError instead.
func noPriceDataError(symbol string) error {
	return fmt.Errorf("%w for %s", errNoPriceData, symbol)
}

// sameTicker reports whether a and b name one ticker: the same folded
// stored name (BRK.B, BRK-B and BRKB are BRKB), in any case.
func sameTicker(a, b string) bool {
	return strings.EqualFold(marketdata.StoredSymbol(a), marketdata.StoredSymbol(b))
}

// noBarsAnswer reports whether a GetOHLC error is the provider saying it has
// no bars for the ticker, as opposed to a failed request.
func noBarsAnswer(err error) bool {
	return errors.Is(err, marketdata.ErrNoBars)
}

var errNoPriceData = errors.New("no price data")

// ambiguousSymbolError is the STATUS_ERROR text when the asked ticker maps to
// more than one instrument. provider is the normalised provider and symbol
// passed the ticker check; the backtest service matches this exact shape.
func ambiguousSymbolError(provider, symbol string) error {
	return fmt.Errorf("%s has more than one instrument for %s", provider, symbol)
}

// companiesUsedError is the STATUS_ERROR when Yahoo has no quote for symbol
// and asset_symbol gives it to more than one company on the backtest dates.
// The backtest command writes the user's sentence from this exact text.
func companiesUsedError(symbol string) error {
	return fmt.Errorf("more than one company used %s", symbol)
}

// tickerHistoryError is the STATUS_ERROR when asset_symbol could not be
// read. The database error stays in the log. The backtest command writes
// the user's sentence from this exact text.
func tickerHistoryError(symbol string) error {
	return fmt.Errorf("couldn't read ticker history for %s", symbol)
}

// noIdentityError is the STATUS_ERROR text when the equity does not resolve
// to one US share class, so it can't be followed across ticker changes.
// DownloadFinancialData matches financeapi.NoIdentityPrefix for its own
// sentence; a retry can't fix it. symbol is the requested symbol, never
// provider text.
func noIdentityError(symbol string) error {
	return errors.New(financeapi.NoIdentityMessage(symbol))
}

// unknownSymbolError is the STATUS_ERROR text when Yahoo answered that it
// has no quote for the asked ticker. DownloadFinancialData matches
// financeapi.UnknownSymbolPrefix. The lookup is Yahoo for every price
// provider, so the text does not name --provider. symbol is the requested
// symbol, never Yahoo's own text.
func unknownSymbolError(symbol string) error {
	return errors.New(financeapi.UnknownSymbolMessage(symbol))
}

// providerTimedOut reports a provider call that ran out of time while the
// download itself still had time. A database error is never one, even when
// its driver says timeout: that stays the store failure it is.
//
// A provider wait refused because its slot comes after the download's own
// time limit is the limit, not the provider: this waits for the limit to
// end ctx and reports false, so the symbol isn't failed and the download
// ends with the time-limit text naming it.
func providerTimedOut(ctx context.Context, err error) bool {
	if ctx.Err() == nil && marketdata.AtTaskLimit(ctx, err, errDownloadTimeLimit) {
		<-ctx.Done()
	}
	if ctx.Err() != nil {
		return false
	}
	var stored *repository.StoreError
	if errors.As(err, &stored) {
		return false
	}
	return marketdata.IsProviderTimeout(err)
}

func failDownload(rsp *servicePb.DownloadHistoricalDataResponse, err error) {
	rsp.Status = servicePb.DownloadHistoricalDataResponse_STATUS_ERROR
	// Backtest create reads this text. A Yahoo *url.Error carries the
	// session crumb as ?crumb=, so scrub that before the status leaves.
	// Typed causes stay on err: the scrub drops the chain.
	rsp.Error = redact.URLError(err).Error()
	var barsStatus *financeapi.BarsStatusError
	if errors.As(err, &barsStatus) {
		rsp.ProviderStatus = barsStatus.ProviderStatus()
	}
	var dividendFetch *financeapi.DividendFetchError
	if errors.As(err, &dividendFetch) {
		rsp.DividendFailure = dividendFetch.DividendFailureProto()
	}
	var dividend *repository.DividendError
	if errors.As(err, &dividend) {
		invalid := &financeapi.DividendFetchError{Provider: dividend.Provider, Symbol: dividend.Symbol, Kind: financeapi.DividendInvalid}
		rsp.DividendFailure = invalid.DividendFailureProto()
	}
}

// barsStatusError is the named STATUS_ERROR when the provider answered a
// bars request for symbol with an HTTP error status after its bounded
// retries, or nil. The status and the number of tries are logged; the
// provider's own text never is, because it can carry the response body.
func barsStatusError(symbol, provider, step string, err error) error {
	var status *marketdata.AlpacaBarsError
	if !errors.As(err, &status) {
		return nil
	}
	log.Error().Str("symbol", symbol).Str("provider", provider).Str("step", step).
		Int("status", status.HTTPCode).Int("tries", status.Tries).
		Msg("historical data download failed: the provider answered with an error status")
	return &financeapi.BarsStatusError{Provider: provider, Symbol: symbol, Status: status.HTTPCode}
}

// failSymbol reports a symbol as STATUS_ERROR. Create fails on that status.
// After a block cancels the download, an in-flight symbol fails only because
// of that cancel, so it is not reported and stays enabled for the retry.
func failSymbol(ctx context.Context, sender *downloadSender,
	rsp *servicePb.DownloadHistoricalDataResponse, err error,
) {
	if ctx.Err() != nil {
		return
	}
	failDownload(rsp, err)
	sender.send(rsp)
}

type listingMemoKey struct{}

type listingHit struct {
	yahoo   string
	ownerID string
	err     error
}

type listingMemo struct {
	mu  sync.Mutex
	got map[string]listingHit
}

func withListingMemo(ctx context.Context) context.Context {
	return context.WithValue(ctx, listingMemoKey{}, &listingMemo{got: map[string]listingHit{}})
}

// currentListing is the Yahoo ticker and the instrument an ISIN-backed
// holding is fetched under. The file ticker is not a Yahoo request when
// the current ticker differs. A search that fails is an error. An empty
// search keeps the file ticker.
func (fs *MarketdataServer) currentListing(ctx context.Context, symbol string, start time.Time, end *time.Time) (string, string, error) {
	if memo, ok := ctx.Value(listingMemoKey{}).(*listingMemo); ok {
		memo.mu.Lock()
		hit, seen := memo.got[symbol]
		memo.mu.Unlock()
		if seen {
			return hit.yahoo, hit.ownerID, hit.err
		}
	}
	yahoo, owner, err := fs.lookupCurrentListing(ctx, symbol, start, end)
	if memo, ok := ctx.Value(listingMemoKey{}).(*listingMemo); ok {
		memo.mu.Lock()
		if _, seen := memo.got[symbol]; !seen {
			memo.got[symbol] = listingHit{yahoo: yahoo, ownerID: owner, err: err}
		}
		memo.mu.Unlock()
	}
	return yahoo, owner, err
}

func (fs *MarketdataServer) lookupCurrentListing(ctx context.Context, symbol string, start time.Time, end *time.Time) (string, string, error) {
	if fs.pgx == nil {
		return symbol, "", nil
	}
	inst, knownErr := (&repository.Instruments{Conn: fs.pgx}).Overlapping(ctx, symbol, start, end)
	if knownErr != nil && !errors.Is(knownErr, pgx.ErrNoRows) && !errors.Is(knownErr, repository.ErrAmbiguousSymbol) {
		log.Error().Err(knownErr).Str("symbol", symbol).Str("step", "read ticker alias").
			Msg("historical data download failed: couldn't read ticker history")
		return "", "", tickerHistoryError(symbol)
	}
	if inst == nil || strings.TrimSpace(inst.ISIN) == "" {
		return symbol, "", nil
	}
	// A manual pin on this holding's listing wins over OpenFIGI. The file
	// ticker is not a Yahoo request, and neither is a later OpenFIGI ticker.
	pinned, pinnedOK, pinErr := securitymaster.LookupManualForListing(ctx, fs.pgx, inst.ISIN)
	if pinErr != nil {
		log.Error().Err(pinErr).Str("symbol", symbol).Str("isin", inst.ISIN).
			Msg("historical data download failed: the manual pin could not be read")
		return "", "", internalDownloadError(symbol, "manual pin", pinErr)
	}
	if pinnedOK {
		yahoo, spellErr := mapping.Spell("yahoo", pinned.Symbol, "", nil)
		if spellErr != nil || !ticker.Valid(yahoo) {
			log.Warn().Str("symbol", symbol).Str("provider_symbol", ticker.Logged(pinned.Symbol)).
				Msg("manual pin returned a ticker outside the symbol pattern")
			return "", "", downloadFailedError(symbol)
		}
		return yahoo, inst.ID, nil
	}
	found, searchErr := fs.marketdata.SearchAsset(ctx, inst.ISIN)
	if searchErr != nil {
		log.Error().Err(searchErr).Str("symbol", symbol).Str("isin", inst.ISIN).
			Msg("historical data download failed: the current ticker could not be resolved")
		return "", "", internalDownloadError(symbol, "current ticker", searchErr)
	}
	// A hit for another instrument, or one with no ISIN, is not this holding.
	// A hit for this holding whose ticker is not a symbol we can ask for
	// is a failure: falling back to the file ticker would ask Yahoo about
	// a retired name such as FB.
	if len(found) > 0 && found[0] != nil &&
		strings.EqualFold(strings.TrimSpace(found[0].GetISIN()), inst.ISIN) {
		// OpenFIGI writes one share class with a slash (BRK/B). Only
		// that shape becomes the dash form Yahoo is asked for (BRK-B).
		yahoo, ok := mapping.YahooFromOpenFIGI(found[0].GetSymbol())
		if !ok || !ticker.Valid(yahoo) {
			log.Warn().Str("symbol", symbol).Str("provider_symbol", ticker.Logged(found[0].GetSymbol())).
				Msg("openfigi returned a ticker outside the symbol pattern")
			return "", "", downloadFailedError(symbol)
		}
		return yahoo, inst.ID, nil
	}
	return symbol, "", nil
}

func (fs *MarketdataServer) downloadSymbol(
	ctx context.Context,
	sender *downloadSender,
	symbol string,
	start time.Time,
	end *time.Time,
	provider, profile string,
	assetRepo repository.Asset,
	ohlcRepo repository.OHLC,
	bars supplier.Marketdata,
) *marketdata.BlockedError {
	rsp := &servicePb.DownloadHistoricalDataResponse{
		Symbol: symbol,
		Status: servicePb.DownloadHistoricalDataResponse_STATUS_OK,
	}

	// A non-US suffix refuses before the asset lookup, the price retry, and
	// the later-ticker search. The quote, when the download checked it, has
	// already stopped the request; this is the suffix on its own.
	if refusal, refused, _ := marketdata.Classify(provider, symbol, marketdata.Quote{}, nil); refused {
		failSymbol(ctx, sender, rsp, errors.New(usercopy.GlobalMarketsSuffix(refusal)))
		return nil
	}

	// An ISIN-backed holding is fetched under the current ticker on every
	// provider. Metadata comes from Yahoo, so the file ticker is not sent
	// there: FB would be answered as the ProShares ETF.
	yahooSymbol, ownerID, resolveErr := fs.currentListing(ctx, symbol, start, end)
	if resolveErr != nil {
		failSymbol(ctx, sender, rsp, resolveErr)
		return nil
	}
	// A folded share class with no later listing is asked under Yahoo's
	// spelling (BRKB is BRK-B). An ISIN holding already replaced the file
	// ticker above. A joined name outside the evidence list is asked as
	// stored.
	if yahooSymbol == symbol {
		spelled, serr := mapping.Spell(metadataProvider, symbol, "", nil)
		if serr != nil {
			failSymbol(ctx, sender, rsp, serr)
			return nil
		}
		yahooSymbol = spelled
	}

	asset, err := fs.marketdata.GetAsset(ctx, yahooSymbol)
	if err != nil {
		if errors.Is(err, marketdata.ErrNoIdentity) {
			// A retry can't help: the provider can't identify the
			// symbol. The cause stays in the log.
			log.Error().Err(redact.URLError(err)).Str("symbol", symbol).Str("step", "get asset").
				Msg("historical data download failed: no identity")
			failSymbol(ctx, sender, rsp, noIdentityError(symbol))
			return nil
		}
		if errors.Is(err, marketdata.ErrUnknownSymbol) {
			// Yahoo answered that it has no quote. When asset_symbol already
			// gives this ticker to one instrument on the backtest dates, that
			// is a rename: continue to the later-ticker lookup. Anything else
			// is the unknown-symbol sentence. More than one instrument is not
			// a choice.
			inst, knownErr := (&repository.Instruments{Conn: fs.pgx}).Overlapping(ctx, symbol, start, end)
			if knownErr != nil && !errors.Is(knownErr, pgx.ErrNoRows) {
				if errors.Is(knownErr, repository.ErrAmbiguousSymbol) {
					// The clash is asset_symbol, not an exchange suffix.
					// Yahoo's not-found answer stays in the log.
					log.Error().Err(knownErr).Str("symbol", symbol).Str("step", "read ticker alias").
						Msg("historical data download failed: more than one company used the ticker")
					failSymbol(ctx, sender, rsp, companiesUsedError(symbol))
					return nil
				}
				log.Error().Err(knownErr).Str("symbol", symbol).Str("step", "read ticker alias").
					Msg("historical data download failed: couldn't read ticker history")
				failSymbol(ctx, sender, rsp, tickerHistoryError(symbol))
				return nil
			}
			if inst == nil {
				log.Error().Err(redact.URLError(err)).Str("symbol", symbol).Str("step", "get asset").
					Msg("historical data download failed: yahoo doesn't know the symbol")
				failSymbol(ctx, sender, rsp, unknownSymbolError(symbol))
				return nil
			}
			log.Info().Str("symbol", symbol).Str("isin", inst.ISIN).
				Msg("yahoo doesn't know the ticker; looking up the later ticker of its instrument")
			return fs.finishLaterTicker(ctx, sender, rsp, symbol, start, end, provider, profile, assetRepo, ohlcRepo, bars, inst)
		}
		if providerTimedOut(ctx, err) {
			failSymbol(ctx, sender, rsp, &marketdata.TimeoutError{Provider: metadataProvider, Symbol: symbol})
			return nil
		}
		failSymbol(ctx, sender, rsp, internalDownloadError(symbol, "get asset", err))
		return nil
	}
	// The provider's ticker becomes the stored asset, the bars' key, and the
	// symbol in a refused-bar sentence, so it is checked like a request one.
	if !ticker.Valid(asset.GetSymbol()) {
		log.Warn().Str("symbol", symbol).Str("provider_symbol", ticker.Logged(asset.GetSymbol())).
			Msg("provider returned a ticker outside the symbol pattern")
		failSymbol(ctx, sender, rsp, downloadFailedError(symbol))
		return nil
	}

	// Bars and the asset row use the folded name. The provider is asked
	// for the spelling it returned, which for a share class is BRK-B
	// even when the row is stored as BRKB.
	providerTicker := asset.Symbol
	storeSymbol := marketdata.StoredSymbol(providerTicker)
	if err := assetRepo.Store(ctx, storeSymbol, asset.Name); err != nil {
		failSymbol(ctx, sender, rsp, internalDownloadError(symbol, "store asset", err))
		return nil
	}
	// The provider may answer for another ticker than the one asked, such as
	// a renamed company's current one (FB answered as META), and the bars are
	// then fetched and stored under that ticker. It is named as a later
	// ticker, so the bars are never read without a word. Another spelling of
	// the asked ticker (aapl as AAPL; BRK-B and BRKB are one stored name)
	// is the asked ticker.
	answeredAs := ""
	if !sameTicker(providerTicker, symbol) {
		answeredAs = providerTicker
	}
	// A provider that knows it would ask for nothing (Alpaca, when no
	// completed session is in the range or its 15-minute cap on recent data
	// empties it) answers with no bars that say nothing about the ticker.
	// The symbol has nothing to store yet, so it is neither fetched nor
	// looked up under a later ticker.
	if nothingToFetch(ctx, bars, start, end) {
		log.Info().Str("symbol", symbol).Str("provider", provider).
			Msg("historical data download skipped: nothing completed to fetch in the range yet")
		sender.send(rsp)
		return nil
	}
	ohlcs, err := askedTickerBars(ctx, bars, symbol, provider, providerTicker, start, end)
	if err != nil {
		var blocked *marketdata.BlockedError
		if errors.As(err, &blocked) {
			return blocked
		}
		failSymbol(ctx, sender, rsp, err)
		return nil
	}
	if len(ohlcs) > 0 && answeredAs != "" {
		rsp.LaterTicker = &servicePb.DownloadHistoricalDataResponse_LaterTicker{Symbol: answeredAs}
	}
	if len(ohlcs) == 0 {
		// A download that already ended looks up no later ticker. Like the
		// lookup's own ctx check below, the symbol is not reported; the
		// download returns ctx.Err().
		if ctx.Err() != nil {
			return nil
		}
		// The provider named another ticker for the symbol and has no bars
		// under it. Another later ticker would contradict the one it named,
		// and a response names one, so the symbol fails instead of guessing.
		if answeredAs != "" {
			log.Warn().Str("symbol", symbol).Str("provider_symbol", answeredAs).
				Msg("provider answered for another ticker that has no bars")
			failSymbol(ctx, sender, rsp, noPriceDataError(symbol))
			return nil
		}
		fetched, blocked := fs.takeLaterTicker(ctx, sender, rsp, symbol, start, end, provider, profile, assetRepo, bars, nil)
		if blocked != nil || fetched == nil {
			return blocked
		}
		storeSymbol = fetched.symbol
		ohlcs = fetched.bars
		ownerID = fetched.instrumentID
	}

	return fs.storeFetchedBars(ctx, sender, rsp, symbol, provider, storeSymbol, providerTicker, ownerID, start, end, ohlcs, ohlcRepo, bars)
}

// storeFetchedBars writes the bars already fetched and reports a store
// failure on rsp. The mapping is in the sync transaction, after the bars.
// A refused sync commits neither.
func (fs *MarketdataServer) storeFetchedBars(
	ctx context.Context,
	sender *downloadSender,
	rsp *servicePb.DownloadHistoricalDataResponse,
	symbol, provider, storeSymbol, askSymbol, ownerID string,
	start time.Time,
	end *time.Time,
	ohlcs []*pb.OHLC,
	ohlcRepo repository.OHLC,
	bars supplier.Marketdata,
) *marketdata.BlockedError {
	if askSymbol == "" {
		askSymbol = storeSymbol
	}
	fetch := prefetchedBars(ctx, bars, askSymbol, start, end, ohlcs)
	if err := ohlcRepo.SyncSourceThen(ctx, provider, storeSymbol, start, end, fetch, bars,
		func(ctx context.Context, tx pgx.Tx) error {
			id := ownerID
			if id == "" && !sameTicker(symbol, storeSymbol) {
				instruments := repository.Instruments{Conn: tx}
				inst, err := instruments.Resolve(ctx, symbol, start)
				if err != nil && !errors.Is(err, pgx.ErrNoRows) {
					return err
				}
				if err == nil {
					id = inst.ID
				}
			}
			return fs.mapDownloadedBars(ctx, tx, id, symbol, provider, storeSymbol, ohlcs)
		}); err != nil {
		var blocked *marketdata.BlockedError
		if errors.As(err, &blocked) {
			return blocked
		}
		var invalid *repository.InvalidPriceError
		var duplicate *repository.DuplicateDayError
		var overlap *repository.ProviderOverlapError
		var uncovered *repository.UncoveredBarsError
		var overlapped *repository.MappingOverlapError
		var held *repository.HeldByError
		var stored *repository.StoreError
		var status *marketdata.AlpacaBarsError
		var dividendFetch *financeapi.DividendFetchError
		var dividend *repository.DividendError
		switch {
		case errors.As(err, &dividendFetch), errors.As(err, &dividend):
			// Both are whole sentences naming the provider, the symbol and
			// the cause, and nothing of the symbol was stored. failDownload
			// sends the cause as dividend_failure too.
		case providerTimedOut(ctx, err):
			// A refetch under the symbol lock ran out of time. It ends before
			// the transaction's idle timeout, so it is told as the provider's
			// delay, not as a failure to store.
			err = &marketdata.TimeoutError{Provider: provider, Symbol: symbol}
		case errors.Is(err, repository.ErrAmbiguousSymbol):
			err = ambiguousSymbolError(provider, symbol)
		case errors.As(err, &invalid), errors.As(err, &duplicate), errors.As(err, &overlap), errors.As(err, &uncovered), errors.As(err, &overlapped), errors.As(err, &held):
		case errors.Is(err, marketdata.ErrStooqExchange):
			// The client's sentence, for an unsupported suffix or for
			// errStooqInvalidTicker. Leave it.
		case errors.Is(err, repository.ErrNoBars):
			err = noPriceDataError(symbol)
		case errors.As(err, &stored):
			err = internalDownloadError(symbol, "store bars", stored.Err)
		case errors.As(err, &status):
			err = barsStatusError(symbol, provider, "refetch bars", err)
		default:
			err = internalDownloadError(symbol, "refetch bars", err)
		}
		failSymbol(ctx, sender, rsp, err)
		return nil
	}
	sender.send(rsp)
	return nil
}

// missingPriceDownloadError is the STATUS_ERROR when the provider sent a
// bar with no price anywhere in the range, even after the retry. The
// bars are not stored and no later ticker is tried: the ticker has bars,
// with a gap. The sentence names the asked symbol, not the provider's, and
// DownloadFinancialData reads its days for the create's missing-session
// error (pkg/backtest/universe.md §7.5). Nil when err is something else.
func missingPriceDownloadError(symbol, provider string, err error) error {
	var missing *marketdata.MissingPriceError
	if !errors.As(err, &missing) {
		return nil
	}
	return &marketdata.MissingPriceError{Provider: provider, Symbol: symbol, Days: missing.Days}
}

// emptyRangeSupplier is a provider that can tell, before a request, that a
// fetch from start to end would ask it for nothing.
type emptyRangeSupplier interface {
	NothingToFetch(ctx context.Context, start time.Time, end *time.Time) bool
}

var _ emptyRangeSupplier = (*marketdata.AlpacaBars)(nil)

// nothingToFetch reports that bars would ask its provider for nothing from
// start to end, so an empty answer is not the provider's "no bars".
func nothingToFetch(ctx context.Context, bars supplier.Marketdata, start time.Time, end *time.Time) bool {
	ranged, ok := bars.(emptyRangeSupplier)
	return ok && ranged.NothingToFetch(ctx, start, end)
}

// providerAsk is the symbol the provider is asked for. A separated
// spelling is formatted. A folded name in the evidence list is too
// (BRKB is BRK-B on Yahoo). A joined name outside that list is asked
// as stored.
func providerAsk(provider, request, stored string) (string, error) {
	hints := make([]string, 0, 2)
	if strings.TrimSpace(request) != "" {
		hints = append(hints, request)
	}
	if strings.TrimSpace(stored) != "" {
		hints = append(hints, stored)
	}
	base := stored
	if strings.TrimSpace(base) == "" {
		base = request
	}
	return mapping.Spell(provider, base, "", hints)
}

// askedTickerBars fetches the bars of the asked ticker. Empty bars with a
// nil error are the provider's answer that it has none (an empty answer,
// or ErrNoBars such as Yahoo's Not Found or Stooq's No data). That is the
// only result that opens the later-ticker lookup: a rename shows up as no
// bars, and nothing else does. Every other failure is returned for the
// symbol to fail with; a *marketdata.BlockedError is returned as is.
// ErrStooqExchange is returned as the client wrote it, before the retry.
func askedTickerBars(ctx context.Context, bars supplier.Marketdata, symbol, provider, storeSymbol string,
	start time.Time, end *time.Time,
) ([]*pb.OHLC, error) {
	asked, err := providerAsk(provider, symbol, storeSymbol)
	if err != nil {
		return nil, err
	}
	ohlcs, err := bars.GetOHLC(ctx, asked, start, end)
	if err == nil && len(ohlcs) > 0 {
		return ohlcs, nil
	}
	// ErrStooqExchange is not a missing price. It is an unsupported
	// exchange suffix, or a suffixed ticker outside the bound
	// (errStooqInvalidTicker). A retry and a later ticker are refused the
	// same way, so the symbol stops on the sentence GetOHLC returned.
	if errors.Is(err, marketdata.ErrStooqExchange) {
		return nil, err
	}
	// A failed request (HTTP 401, a 429 after the provider's own retries,
	// 5xx, a refused connection, a timeout or a cancelled download) says
	// nothing about whether the ticker has prices. It fails the symbol at
	// once: no retry and no later ticker.
	firstMissing := missingPriceDownloadError(symbol, provider, err)
	if err != nil && !noBarsAnswer(err) && firstMissing == nil {
		return nil, askedTickerFailure(ctx, symbol, provider, err)
	}
	// Yahoo sometimes answers a listed symbol (BK) with no data, and a bar
	// with no price gets one more ask too (universe.md §7.5). Ask once more
	// before treating the ticker as renamed or missing.
	ohlcs, err = retryOHLC(ctx, bars, asked, start, end)
	if err == nil && len(ohlcs) > 0 {
		return ohlcs, nil
	}
	// A second ask that returns ErrStooqExchange is the same refusal,
	// including errStooqInvalidTicker. It is not "no prices", and a later
	// ticker is not asked.
	if errors.Is(err, marketdata.ErrStooqExchange) {
		return nil, err
	}
	// The first ask had bars with a gap and the retry has none. The two
	// answers disagree, so this is not a rename: the symbol fails with the
	// first ask's missing days and no later ticker is looked up.
	if firstMissing != nil && (err == nil || noBarsAnswer(err)) {
		return nil, firstMissing
	}
	if err == nil {
		return nil, nil
	}
	var blocked *marketdata.BlockedError
	if errors.As(err, &blocked) {
		return nil, blocked
	}
	// A session with no price fails the symbol after the one retry; a
	// later ticker can't fill it.
	if refused := missingPriceDownloadError(symbol, provider, err); refused != nil {
		return nil, refused
	}
	if noBarsAnswer(err) {
		return nil, nil
	}
	// The retry failed; we don't know whether the symbol has prices, so
	// report the failure, not "no price data".
	if named := barsStatusError(symbol, provider, "get ohlc", err); named != nil {
		return nil, named
	}
	return nil, internalDownloadError(symbol, "get ohlc", err)
}

// askedTickerFailure is the error a failed first ask for the asked ticker
// fails the symbol with: the provider's block, its timeout, its HTTP error
// status, or the generic download failure with the cause in the log.
func askedTickerFailure(ctx context.Context, symbol, provider string, err error) error {
	var blocked *marketdata.BlockedError
	if errors.As(err, &blocked) {
		return blocked
	}
	if providerTimedOut(ctx, err) {
		return &marketdata.TimeoutError{Provider: provider, Symbol: symbol}
	}
	if named := barsStatusError(symbol, provider, "get ohlc", err); named != nil {
		return named
	}
	return internalDownloadError(symbol, "get ohlc", err)
}

// ohlcRetryDelay is the pause before asking a provider again after it
// returned no bars or a bar with no price.
const ohlcRetryDelay = 250 * time.Millisecond

// retryOHLC asks for the bars a second time after a short pause.
func retryOHLC(ctx context.Context, bars supplier.Marketdata, symbol string,
	start time.Time, end *time.Time,
) ([]*pb.OHLC, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(ohlcRetryDelay):
	}
	return bars.GetOHLC(ctx, symbol, start, end)
}

// prefetchedBars is the fetch Sync uses for one download. The bars already
// fetched for start through end serve any request inside that span (Sync
// asks from the last stored day for an incremental fetch); anything else,
// such as a refetch from an earlier stored day, goes to the provider.
func prefetchedBars(ctx context.Context, bars supplier.Marketdata, symbol string, start time.Time, end *time.Time,
	fetched []*pb.OHLC,
) repository.FetchBars {
	return func(from time.Time, to *time.Time) ([]*pb.OHLC, error) {
		if !withinSpan(start, end, from, to) {
			return bars.GetOHLC(ctx, symbol, from, to)
		}
		out := make([]*pb.OHLC, 0, len(fetched))
		for _, b := range fetched {
			day := b.GetTimestamp().AsTime().UTC().Format(time.DateOnly)
			if day < from.UTC().Format(time.DateOnly) {
				continue
			}
			if to != nil && day > to.UTC().Format(time.DateOnly) {
				continue
			}
			out = append(out, b)
		}
		return out, nil
	}
}

// withinSpan reports whether the trading days from through to lie inside
// start through end. A nil end is open (through today).
func withinSpan(start time.Time, end *time.Time, from time.Time, to *time.Time) bool {
	day := func(t time.Time) string { return t.UTC().Format(time.DateOnly) }
	if day(from) < day(start) {
		return false
	}
	if end == nil {
		return true
	}
	return to != nil && day(*to) <= day(*end)
}

// mapDownloadedBars writes one provider_symbol row per company and window
// for the ticker the bars are stored under. The request start does not
// choose the company: each bar's day does. A bar no window covers fails
// the symbol, and the sync transaction stores nothing.
func (fs *MarketdataServer) mapDownloadedBars(ctx context.Context, tx pgx.Tx, instrumentID, asked, provider, storeSymbol string, bars []*pb.OHLC) error {
	if len(bars) == 0 {
		return nil
	}
	return repository.MapDownloadedBars(ctx, tx, instrumentID, asked, provider, storeSymbol, bars)
}

type fetchedBars struct {
	symbol       string
	instrumentID string
	bars         []*pb.OHLC
}

// finishLaterTicker runs the later-ticker lookup for an instrument asset_symbol
// already gave the asked ticker, then stores what it found. inst is that
// instrument. A failed lookup is its own error, not the unknown-symbol sentence.
func (fs *MarketdataServer) finishLaterTicker(
	ctx context.Context,
	sender *downloadSender,
	rsp *servicePb.DownloadHistoricalDataResponse,
	symbol string,
	start time.Time,
	end *time.Time,
	provider, profile string,
	assetRepo repository.Asset,
	ohlcRepo repository.OHLC,
	bars supplier.Marketdata,
	inst *repository.Instrument,
) *marketdata.BlockedError {
	fetched, blocked := fs.takeLaterTicker(ctx, sender, rsp, symbol, start, end, provider, profile, assetRepo, bars, inst)
	if blocked != nil || fetched == nil {
		return blocked
	}
	return fs.storeFetchedBars(ctx, sender, rsp, symbol, provider, marketdata.StoredSymbol(fetched.symbol), fetched.symbol, fetched.instrumentID,
		start, end, fetched.bars, ohlcRepo, bars)
}

// takeLaterTicker fetches bars under a later ticker and reports a failure on
// rsp. A nil fetched with a nil block means the symbol was already failed.
// inst set skips Resolve: the caller already chose the instrument.
func (fs *MarketdataServer) takeLaterTicker(
	ctx context.Context,
	sender *downloadSender,
	rsp *servicePb.DownloadHistoricalDataResponse,
	symbol string,
	start time.Time,
	end *time.Time,
	provider, profile string,
	assetRepo repository.Asset,
	bars supplier.Marketdata,
	inst *repository.Instrument,
) (*fetchedBars, *marketdata.BlockedError) {
	var (
		fetched  *fetchedBars
		fetchErr error
	)
	if inst != nil {
		fetched, fetchErr = fs.fetchBarsOf(ctx, inst, symbol, start, end, provider, profile, bars, assetRepo)
	} else {
		fetched, fetchErr = fs.fetchBarsViaLaterTicker(ctx, symbol, start, end, provider, profile, bars, assetRepo)
	}
	if fetchErr != nil {
		var blocked *marketdata.BlockedError
		if errors.As(fetchErr, &blocked) {
			return nil, blocked
		}
		// Only the no-bars sentinel selects the "no price data for …
		// between …" sentence. A failed lookup, search, GetOHLC or store
		// under another ticker, or a DB error in Resolve or ListAliases,
		// says nothing about the prices, so it is logged and the user gets
		// the generic download failure.
		if errors.Is(fetchErr, errNoPriceData) {
			failSymbol(ctx, sender, rsp, noPriceDataError(symbol))
			return nil, nil
		}
		if errors.Is(fetchErr, repository.ErrAmbiguousSymbol) {
			failSymbol(ctx, sender, rsp, ambiguousSymbolError(provider, symbol))
			return nil, nil
		}
		// ErrStooqExchange is an unsupported suffix or a suffixed ticker
		// outside the bound (errStooqInvalidTicker). The sentence names
		// this later ticker, not the one that was asked, so create shows
		// the generic download message.
		if errors.Is(fetchErr, marketdata.ErrStooqExchange) {
			failSymbol(ctx, sender, rsp, fetchErr)
			return nil, nil
		}
		if ctx.Err() != nil {
			return nil, nil
		}
		if errors.Is(fetchErr, errRefusedCandidate) {
			failSymbol(ctx, sender, rsp, fetchErr)
			return nil, nil
		}
		if named := barsStatusError(symbol, provider, "find later ticker", fetchErr); named != nil {
			failSymbol(ctx, sender, rsp, named)
			return nil, nil
		}
		failSymbol(ctx, sender, rsp, internalDownloadError(symbol, "find later ticker", fetchErr))
		return nil, nil
	}
	// The client records this on the backtest and shows it, so the
	// later ticker is never used without a word. No day is sent: the
	// provider doesn't say when the ticker changed.
	rsp.LaterTicker = &servicePb.DownloadHistoricalDataResponse_LaterTicker{Symbol: fetched.symbol}
	return fetched, nil
}

// fetchBarsViaLaterTicker loads bars under another ticker of the same instrument
// when the asked ticker has none. Yahoo keeps a renamed company's history only
// under the current ticker. Candidates come from asset_symbol, then from a
// search by the instrument's identity. Bars are stored under the ticker that
// returned them. provider_symbol records that ticker. This download does not
// write asset_symbol.
//
// Only a no-bars answer (ErrNoBars or an empty slice) moves on to the next
// candidate. A failed search, GetOHLC, GetAsset, or asset store returns its
// error and no bars, so the symbol fails instead of being reported as having
// no prices.
func (fs *MarketdataServer) fetchBarsViaLaterTicker(
	ctx context.Context,
	symbol string,
	start time.Time,
	end *time.Time,
	provider, profile string,
	bars supplier.Marketdata,
	assetRepo repository.Asset,
) (*fetchedBars, error) {
	instruments := repository.Instruments{Conn: fs.pgx}
	inst, err := instruments.Resolve(ctx, symbol, start)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, noPriceDataError(symbol)
		}
		return nil, err
	}
	return fs.fetchBarsOf(ctx, inst, symbol, start, end, provider, profile, bars, assetRepo)
}

// fetchBarsOf is the later-ticker fetch once the instrument is known.
func (fs *MarketdataServer) fetchBarsOf(
	ctx context.Context,
	inst *repository.Instrument,
	symbol string,
	start time.Time,
	end *time.Time,
	provider, profile string,
	bars supplier.Marketdata,
	assetRepo repository.Asset,
) (*fetchedBars, error) {
	instruments := repository.Instruments{Conn: fs.pgx}
	candidates, searchErr, err := laterTickerCandidates(ctx, instruments, fs.marketdata, inst.ISIN, symbol)
	if err != nil {
		return nil, err
	}
	// A failed search may have missed the current ticker, so we don't know
	// which ticker holds the prices. Fail rather than go on with the aliases.
	if searchErr != nil {
		return nil, fmt.Errorf("search for the current ticker of %s (%s) failed: %w", symbol, inst.ISIN, searchErr)
	}
	if len(candidates) == 0 {
		return nil, noPriceDataError(symbol)
	}

	for _, candidate := range candidates {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// A later ticker is checked the same way as the symbol that was
		// asked, suffix and quote, before any price is fetched or stored.
		listed, _, lookErr := marketdata.RefuseListed(ctx, provider, profile, []string{candidate}, "")
		if lookErr != nil {
			return nil, lookErr
		}
		if len(listed) > 0 {
			return nil, &refusedCandidateError{sentence: usercopy.LaterTickerPrices(symbol, listed[0])}
		}
		ohlcs, err := bars.GetOHLC(ctx, candidate, start, end)
		// A cancelled download is not "no price data", whatever GetOHLC said.
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if err != nil {
			var blocked *marketdata.BlockedError
			if errors.As(err, &blocked) {
				return nil, blocked
			}
			if !noBarsAnswer(err) {
				return nil, err
			}
			continue
		}
		if len(ohlcs) == 0 {
			continue
		}

		// GetAsset has no typed "no such asset" error, so any error fails
		// the symbol, as it does for the asked ticker in downloadSymbol.
		a, err := fs.marketdata.GetAsset(ctx, candidate)
		if err != nil {
			return nil, fmt.Errorf("get asset for later ticker %s: %w", candidate, err)
		}
		if err := assetRepo.Store(ctx, a.Symbol, a.Name); err != nil {
			return nil, fmt.Errorf("store asset for later ticker %s: %w", candidate, err)
		}
		// Bars are stored under the ticker that answered. provider_symbol
		// records that from the dates of the bars. asset_symbol is the
		// market name and is not written from the request end.
		return &fetchedBars{symbol: candidate, instrumentID: inst.ID, bars: ohlcs}, nil
	}
	return nil, noPriceDataError(symbol)
}

// laterTickerCandidates lists the instrument's other tickers through the
// mapping layer: asset_symbol aliases, then the provider's search by ISIN.
// searchErr is the search failure and err is a failed alias read; the
// caller fails on either. A failed search is not given to the layer, so a
// partial hit list cannot choose the ticker.
func laterTickerCandidates(
	ctx context.Context,
	instruments repository.Instruments,
	md supplier.Marketdata,
	isin, asked string,
) (candidates []string, searchErr, err error) {
	aliases, err := instruments.ListAliases(ctx, isin)
	if err != nil {
		return nil, nil, err
	}
	symbols := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		symbols = append(symbols, alias.Symbol)
	}

	found, searchErr := md.SearchAsset(ctx, isin)
	if searchErr != nil {
		log.Info().Err(redact.URLError(searchErr)).Str("isin", isin).Msg("search for current ticker failed")
	}
	var hits []mapping.SearchHit
	if searchErr == nil {
		hits = make([]mapping.SearchHit, 0, len(found))
		for _, a := range found {
			hits = append(hits, mapping.SearchHit{Symbol: a.Symbol, ISIN: a.ISIN})
		}
	}
	return mapping.LaterCandidates(isin, asked, symbols, hits), searchErr, nil
}

// errRefusedCandidate is a later ticker listed outside the US or priced in
// a currency other than USD. Nothing for it is fetched or stored.
// The error text names the asked symbol and that later ticker, and includes
// the global-markets sentence.
var errRefusedCandidate = errors.New("later ticker is listed outside the US")

type refusedCandidateError struct {
	sentence string
}

func (e *refusedCandidateError) Error() string {
	if e == nil || e.sentence == "" {
		return errRefusedCandidate.Error()
	}
	return e.sentence
}

func (e *refusedCandidateError) Unwrap() error { return errRefusedCandidate }

func downloadMarketSentence(listed []usercopy.MarketSymbol, err error) (string, bool) {
	var many *marketdata.QuoteFailures
	if errors.As(err, &many) && many != nil && len(many.Items) > 0 {
		return many.Error(), true
	}
	if len(listed) > 0 {
		return usercopy.GlobalMarketsLead(listed, nil), true
	}
	return "", false
}

// sessionCutoffAsOf is the broker's cutoff as the instant providers clamp
// with. A date that is not a calendar day is refused: the fetch must not
// guess one.
func sessionCutoffAsOf(day *internal_pb.Date) (time.Time, error) {
	if day == nil || day.GetYear() < 1 || day.GetMonth() < 1 || day.GetMonth() > 12 || day.GetDay() < 1 || day.GetDay() > 31 {
		return time.Time{}, errors.New("session_cutoff is not a date")
	}
	parsed := time.Date(int(day.GetYear()), time.Month(day.GetMonth()), int(day.GetDay()), 0, 0, 0, 0, time.UTC)
	if parsed.Year() != int(day.GetYear()) || int(parsed.Month()) != int(day.GetMonth()) || parsed.Day() != int(day.GetDay()) {
		return time.Time{}, errors.New("session_cutoff is not a date")
	}
	return marketdata.SessionAsOf(parsed), nil
}

func (fs *MarketdataServer) DownloadHistoricalData(req *servicePb.DownloadHistoricalDataRequest, serverStream servicePb.Marketdata_DownloadHistoricalDataServer) error {
	ctx := serverStream.Context()
	if err := requireTradingEditor(ctx); err != nil {
		return err
	}
	// Every symbol is echoed in a response, so all are checked before any
	// download starts. The first invalid one is named by position only.
	symbols := req.GetSymbols()
	for index, symbol := range symbols {
		if !ticker.Valid(symbol) {
			return status.Error(codes.InvalidArgument, ticker.InvalidMessage(index+1, len(symbols)))
		}
	}

	symbols, err := downloadSymbols(symbols)
	if err != nil {
		return err
	}

	provider, err := marketdata.NormalizeProvider(req.GetProvider())
	if err != nil {
		return err
	}
	profilesFile := environment.GetTradingProfilesFile()
	if err := marketdata.ValidatePriceSource(provider, req.GetProfile(), profilesFile); err != nil {
		return err
	}
	bars, err := marketdata.OHLCClient(provider, req.GetProfile(), profilesFile, fs.marketdata)
	if err != nil {
		return err
	}
	start := internal_pb.DateToTime(req.GetStartDate())
	var end *time.Time
	if req.GetEndDate() != nil {
		e := internal_pb.DateToTime(req.GetEndDate())
		end = &e
	}
	ctx = withListingMemo(ctx)
	var aliased map[string]struct{}
	var aliasErr error
	if fs.pgx != nil {
		aliased, aliasErr = (&repository.Instruments{Conn: fs.pgx}).AliasedSymbols(ctx, symbols)
		if aliasErr != nil {
			// The batch read is the ticker history. A failure is that
			// sentence for every symbol. The per-symbol lookup is not a
			// fallback, and the database text stays in the log.
			log.Error().Err(aliasErr).Msg("historical data download failed: couldn't read ticker history")
		}
	}
	ask := make([]string, 0, len(symbols))
	for _, symbol := range symbols {
		if aliased != nil {
			if _, ok := aliased[strings.ToUpper(strings.TrimSpace(symbol))]; !ok {
				// No stored alias. The file ticker is the Yahoo ticker, and the
				// per-symbol lookup would only learn that again.
				if memo, ok := ctx.Value(listingMemoKey{}).(*listingMemo); ok {
					memo.mu.Lock()
					if _, seen := memo.got[symbol]; !seen {
						memo.got[symbol] = listingHit{yahoo: symbol}
					}
					memo.mu.Unlock()
				}
				ask = append(ask, symbol)
				continue
			}
		}
		yahoo, _, resolveErr := fs.currentListing(ctx, symbol, start, end)
		if resolveErr != nil {
			continue
		}
		ask = append(ask, yahoo)
	}
	if warm, ok := fs.marketdata.(interface {
		WarmTickers(context.Context, []string) error
	}); ok {
		if err := warm.WarmTickers(ctx, ask); err != nil {
			// The batch is a head start. A failed batch is logged and each
			// symbol's own lookup still runs, so the user hears that
			// symbol's sentence rather than this error.
			log.Error().Err(err).Msg("openfigi ticker batch failed; each symbol is checked on its own")
		}
	}
	// Before any asset or bar is stored, and before a later ticker is asked.
	// The current ticker is asked, so a retired file ticker is not. A suffix
	// refuses even when the quote lookup fails.
	listed, _, err := marketdata.RefuseListed(ctx, provider, req.GetProfile(), ask, "")
	if sentence, ok := downloadMarketSentence(listed, err); ok {
		return status.Error(codes.FailedPrecondition, sentence)
	}
	if err != nil {
		return status.Error(codes.FailedPrecondition, err.Error())
	}

	if req.GetSessionCutoff() != nil {
		asOf, err := sessionCutoffAsOf(req.GetSessionCutoff())
		if err != nil {
			return status.Error(codes.InvalidArgument, err.Error())
		}
		ctx = marketdata.WithSessionAsOf(ctx, asOf)
	}

	assetRepo := repository.Asset{Conn: fs.pgx}
	ohlcRepo := repository.OHLC{Conn: fs.pgx}

	// The time limit ends the whole download. A symbol stored before it stays
	// stored; one still in flight rolls back and is named in the timeout.
	limit, err := environment.GetFinanceTaskTimeLimit()
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	ctx, stopAtLimit := marketdata.WithTaskLimit(ctx, limit, errDownloadTimeLimit)
	defer stopAtLimit()
	// The first blocked symbol or failed Send cancels the rest. Workers that
	// already started finish their symbol, so the error is still returned once.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var blockedOnce sync.Once
	var blocked *marketdata.BlockedError

	sender := newDownloadSender(serverStream, cancel)
	if aliasErr != nil {
		for _, symbol := range symbols {
			failSymbol(ctx, sender, &servicePb.DownloadHistoricalDataResponse{Symbol: symbol}, tickerHistoryError(symbol))
		}
		return sender.sendErr()
	}
	ctx = marketdata.WithRateLimitReport(ctx, func(provider string, waitSeconds int32) {
		sender.send(&servicePb.DownloadHistoricalDataResponse{
			RateLimit: &servicePb.DownloadHistoricalDataResponse_RateLimit{
				Provider:    provider,
				WaitSeconds: waitSeconds,
			},
		})
	})
	var wg sync.WaitGroup
	assetCh := make(chan string, downloadWorkers)
	for range downloadWorkers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for symbol := range assetCh {
				if ctx.Err() != nil {
					continue
				}
				if err := fs.downloadSymbol(ctx, sender, symbol, start, end, provider, req.GetProfile(), assetRepo, ohlcRepo, bars); err != nil {
					blockedOnce.Do(func() {
						blocked = err
						cancel()
					})
				}
			}
		}()
	}

feed:
	for _, symbol := range symbols {
		select {
		case assetCh <- symbol:
		case <-ctx.Done():
			break feed
		}
	}
	close(assetCh)
	wg.Wait()

	if blocked != nil {
		return status.Error(codes.FailedPrecondition, blocked.Error())
	}
	if err := sender.sendErr(); err != nil {
		return err
	}
	if errors.Is(context.Cause(ctx), errDownloadTimeLimit) {
		if symbol := sender.firstUnreported(symbols); symbol != "" {
			log.Warn().Str("provider", provider).Str("symbol", symbol).Dur("limit", limit).
				Msg("download stopped at its time limit")
			return status.Error(codes.DeadlineExceeded, (&marketdata.TimeLimitError{Symbol: symbol, Limit: limit}).Error())
		}
		return nil
	}
	return ctx.Err()
}

func (fs *MarketdataServer) GetOHLC(ctx context.Context, req *servicePb.GetOHLCRequest) (*servicePb.GetOHLCResponse, error) {
	symbols := req.GetSymbols()
	if len(symbols) == 0 {
		return nil, status.Error(codes.InvalidArgument, "symbols is required")
	}
	if req.GetAsOf() == nil {
		return nil, status.Error(codes.InvalidArgument, "as_of is required")
	}
	provider, err := marketdata.NormalizeProvider(req.GetProvider())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	limit := int(req.GetLimit())
	ohlcRepo := repository.OHLC{Conn: fs.pgx}
	bars, err := ohlcRepo.List(ctx, provider, symbols, req.GetAsOf().AsTime(), limit)
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "symbols:") || strings.Contains(msg, "limit:") {
			return nil, status.Error(codes.InvalidArgument, msg)
		}
		return nil, fmt.Errorf("list ohlc: %w", err)
	}
	return &servicePb.GetOHLCResponse{Bars: bars}, nil
}
