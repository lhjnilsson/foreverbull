package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/numfmt"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/storage"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/engine"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/dependency"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/universe"
	ss "github.com/lhjnilsson/foreverbull/pkg/backtest/stream"
	"github.com/lhjnilsson/foreverbull/pkg/finance"
	financeapi "github.com/lhjnilsson/foreverbull/pkg/finance/api"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	"github.com/lhjnilsson/foreverbull/pkg/pb"
	"github.com/lhjnilsson/foreverbull/pkg/pb/backtest"
	financeServicePB "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func CreateBacktestFromBacktest(ctx context.Context, msg stream.Message) error {
	command := ss.CreateBacktestFromBacktestCommand{}
	err := msg.ParsePayload(&command)
	if err != nil {
		return fmt.Errorf("error unmarshalling CreateBacktest payload: %w", err)
	}

	b := backtest.Backtest{}
	err = proto.Unmarshal(command.Backtest, &b)
	if err != nil {
		return fmt.Errorf("error unmarshalling backtest: %w", err)
	}
	if err := missingProvider(b.GetProvider()); err != nil {
		return err
	}

	// Over the download cap: refuse before anything is stored.
	if err := tooManySymbols(b.GetName(), fileBacktestSymbols(&b)); err != nil {
		return err
	}
	// Before the row, the price download, and ingest. A start before the
	// calendar's first session never becomes a stored backtest.
	// Keep the file spellings for the identity screen. storeShareClassesOnce
	// then stores BRK-B as BRKB, which OpenFIGI does not know.
	originalMembers, originalBenchmark := backtestMembers(&b)
	// A later period's start does not stand in for a missing one. The
	// download uses the same rule.
	if !periodsAllHaveStart(b.GetPeriods()) {
		return plainSentence(usercopy.NoStartDate(b.GetName()))
	}
	start, ok := earliestPeriodStart(b.GetPeriods())
	if !ok {
		return plainSentence(usercopy.NoStartDate(b.GetName()))
	}
	if err := refuseStartBeforeFirstSession(ctx, msg, b.GetName(), start); err != nil {
		return err
	}
	screenStart := start

	// A universe file may spell a share class BRK.B, BRK-B or BRKB; all are
	// stored as BRKB. ETF holdings keep their own names (aliases).
	if err = storeShareClassesOnce(&b); err != nil {
		return fmt.Errorf("error creating backtest: %w", err)
	}

	db := msg.MustGet(stream.DBDep).(*pgxpool.Pool)
	if err := refuseSameCompany(ctx, db, &b); err != nil {
		return err
	}
	// Before the row. A non-US listing or a non-USD price is not saved,
	// and the lookup is not retried and does not follow a later ticker.
	// The market sentence wins over the identity screen: VOD.L is refused
	// here, and the screen is not asked about it.
	members, benchmark := backtestMembers(&b)
	if err := refuseCreateMarkets(ctx, b.GetName(), b.GetProvider(), b.GetProfile(), benchmark, members, true, false); err != nil {
		return err
	}
	ctx = securitymaster.WithAccepted(ctx)
	if err := screenTickers(ctx, b.GetName(), originalMembers, screenStart, usercopy.RoleFile); err != nil {
		return err
	}
	if originalBenchmark != "" {
		if err := screenTickers(ctx, b.GetName(), []string{originalBenchmark}, screenStart, usercopy.RoleBenchmark); err != nil {
			return err
		}
	}
	accepted := securitymaster.TakeAccepted(ctx)
	createCtx := repository.WithCreateMessage(ctx, command.CreateMessageID)
	createCtx = repository.WithAfterCreate(createCtx, func(ctx context.Context, tx pgx.Tx, id string) error {
		if err := securitymaster.RecordScreenedTickers(ctx, tx, accepted); err != nil {
			log.Error().Err(err).Str("backtest", b.GetName()).Msg("accepted file tickers were not stored")
			var conflict *securitymaster.ConflictError
			if errors.As(err, &conflict) {
				return plainSentence(usercopy.ScreenedConflict(b.GetName(), conflict.Symbol))
			}
			symbols := make([]string, 0, len(accepted))
			for _, item := range accepted {
				symbols = append(symbols, item.Symbol)
			}
			return plainSentence(usercopy.ScreenedStore(b.GetName(), symbols))
		}
		return nil
	})
	backtests := repository.Backtest{Conn: db}
	if err = createStoredBacktest(createCtx, backtests, command.OwnerID, &b); err != nil {
		return createStoreError(err)
	}
	return nil
}

// createStoreError returns a create failure the user can read. A typed
// sentence stays unwrapped. Any other error is wrapped.
func createStoreError(err error) error {
	if errors.Is(err, repository.ErrProviderMissing) {
		return err
	}
	if errors.Is(err, repository.ErrCloseOnUniverseDropFixed) {
		return plainSentence(err.Error())
	}
	if errors.Is(err, repository.ErrBacktestNameTaken) {
		return err
	}
	var sentence sentenceError
	if errors.As(err, &sentence) {
		return err
	}
	return fmt.Errorf("error creating backtest: %w", err)
}

// missingProvider refuses a create that names no price source.
// The sentinel's text is the sentence the user sees. Yahoo is not substituted.
func missingProvider(provider string) error {
	if strings.TrimSpace(provider) == "" {
		return repository.ErrProviderMissing
	}
	return nil
}

func CreateBacktestFromETF(ctx context.Context, msg stream.Message) error {
	command := ss.CreateBacktestFromETFCommand{}

	err := msg.ParsePayload(&command)
	if err != nil {
		return fmt.Errorf("error unmarshalling CreateBacktest payload: %w", err)
	}
	command.BacktestName = strings.TrimSpace(command.BacktestName)
	command.ETFName = strings.TrimSpace(command.ETFName)
	command.StartDate = strings.TrimSpace(command.StartDate)
	command.EndDate = strings.TrimSpace(command.EndDate)

	// Same sentences as the create prompt. Fail before any holdings download.
	start, end, err := validateETFCreateInput(command.BacktestName, command.ETFName, command.StartDate, command.EndDate, time.Now())
	if err != nil {
		return err
	}
	if err := missingProvider(command.Provider); err != nil {
		return err
	}
	// Before the holdings download and the row. A start before the
	// calendar's first session never becomes a stored backtest.
	if err := refuseStartBeforeFirstSession(ctx, msg, command.BacktestName, start); err != nil {
		return err
	}

	etfscraper, isETFScraper := msg.MustGet(dependency.GetETFScraper).(dependency.ETFScraper)
	if !isETFScraper {
		return errors.New("error casting ETFScraper")
	}

	snapshots, err := loadETFSnapshots(etfscraper, command.ETFName, start, end)
	if err != nil {
		return err
	}
	benchmark, err := etfscraper.GetBenchmark(command.ETFName)
	if err != nil {
		return fmt.Errorf("error getting benchmark: %w", err)
	}
	db := msg.MustGet(stream.DBDep).(*pgxpool.Pool)
	// Known exchange names are checked before any provider call. OpenFIGI
	// is asked only for a row whose exchange name is not in the map.
	if err := placeUnknownExchanges(ctx, command.BacktestName, command.ETFName, snapshots); err != nil {
		return err
	}
	if err := refuseHoldingsMarket(ctx, db, command.BacktestName, snapshots); err != nil {
		return err
	}
	if err := refuseBenchmarkMarket(ctx, db, command.BacktestName, benchmark); err != nil {
		return err
	}
	result := universe.Diff(snapshots)
	// The cap is a local limit. It runs before OpenFIGI is asked, so a list
	// that is already too big is refused without a mapping call.
	symbols := uniqueAliasSymbols(result.Aliases)
	if err := tooManySymbols(command.BacktestName, append([]string{benchmark}, symbols...)); err != nil {
		return err
	}

	marketdataClient, isMarketdataClient := msg.MustGet(dependency.GetMarketdataClient).(financeServicePB.MarketdataClient)
	if !isMarketdataClient {
		return errors.New("error casting marketdata client")
	}

	// OpenFIGI and the map status run before any instrument insert, so a
	// refusal keeps that status and does not leave a new instrument row.
	// The insert and the FIGI rows then share one transaction. Aliases
	// stay until the ticker lookup succeeds.
	isins := universeISINs(snapshots, benchmarkISIN(ctx, db, benchmark))
	mapper := securitymaster.CurrentMapper()
	if mapper == nil {
		return errors.New("isin mapper is missing")
	}
	if err := storeInstrumentsAndResolve(ctx, db, snapshots, result, command.BacktestName, isins, mapper); err != nil {
		return err
	}
	if err := securitymaster.RefuseUnusable(ctx, db, command.BacktestName, isins); err != nil {
		return err
	}
	if err := screenSnapshot(ctx, command.BacktestName, snapshots); err != nil {
		return err
	}
	if screen := finance.CurrentIdentityScreen(); screen != nil {
		// The ETF benchmark comes from the fund catalog, not the backtest file.
		if err := screen.ScreenTicker(ctx, command.BacktestName, benchmark, start, usercopy.RoleFundBenchmark); err != nil {
			return err
		}
	}

	// Before the asset lookup, the instrument rows, and the backtest row.
	// The ETF path picks the benchmark, so a refused benchmark is reported
	// rather than handed back as a file the user can edit.
	marketSymbols, err := tickersForMarkets(ctx, command.BacktestName, symbols, memberISINBySymbol(result.Aliases))
	if err != nil {
		return err
	}
	if err := refuseCreateMarkets(ctx, command.BacktestName, command.Provider, command.Profile, benchmark, marketSymbols, true, true); err != nil {
		return err
	}
	// Every member must resolve before anything is stored. A member that
	// is left out instead changes the universe without a word. A ticker
	// asset_symbol already ties to one ISIN on these dates is not unknown:
	// the download looks up its later ticker.
	failures, err := lookupMemberAssets(ctx, db, marketdataClient, symbols, memberISINBySymbol(result.Aliases), start, end)
	if err != nil {
		return err
	}
	if len(failures) > 0 {
		return memberLookupError(command.BacktestName, failures, start, end)
	}

	b := backtest.Backtest{
		Name:                    command.BacktestName,
		Benchmark:               benchmark,
		Provider:                command.Provider,
		Profile:                 command.Profile,
		AutoCloseOnUniverseDrop: command.AutoCloseOnUniverseDrop,
		Periods:                 calendarYearPeriods(start, end),
	}
	fillPeriodAssets(b.Periods, result.Aliases)

	if err := requireStoredOwner(command.OwnerID, ""); err != nil {
		return err
	}
	// Aliases are shared by every ETF backtest. They are written after the
	// ticker lookup and stay if the backtest transaction rolls back. The
	// backtest, its periods, its assets, and its members commit together,
	// so a failed member write does not leave the name taken.
	if err := persistInstruments(ctx, db, snapshots, result); err != nil {
		return err
	}
	backtests := repository.Backtest{Conn: db}
	createCtx := repository.WithCreateMessage(ctx, command.CreateMessageID)
	createCtx = repository.WithAfterCreate(createCtx, func(ctx context.Context, tx pgx.Tx, id string) error {
		return pinUniverse(ctx, tx, id, command.BacktestName, snapshots, start)
	})
	if err = createStoredBacktestWithMembers(createCtx, backtests, command.OwnerID, &b, memberIntervals(result)); err != nil {
		if errors.Is(err, repository.ErrProviderMissing) {
			return err
		}
		if errors.Is(err, repository.ErrCloseOnUniverseDropFixed) {
			return plainSentence(err.Error())
		}
		if errors.Is(err, repository.ErrBacktestNameTaken) {
			return err
		}
		return fmt.Errorf("error creating backtest: %w", err)
	}
	return nil
}

var isoDatePattern = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

func validateETFCreateInput(name, etf, startRaw, endRaw string, now time.Time) (time.Time, time.Time, error) {
	name = strings.TrimSpace(name)
	etf = strings.TrimSpace(etf)
	startRaw = strings.TrimSpace(startRaw)
	endRaw = strings.TrimSpace(endRaw)
	if name == "" {
		return time.Time{}, time.Time{}, plainSentence("Enter a name for the backtest.")
	}
	product, ok := etfByName(etf)
	if !ok {
		return time.Time{}, time.Time{}, plainSentence("Unknown ETF " + pythonRepr(etf) + ". Known funds: " + knownETFNames() + ".")
	}
	start, ok := parseISODate(startRaw)
	if !ok {
		return time.Time{}, time.Time{}, plainSentence(pythonRepr(startRaw) + " is not a date. Use YYYY-MM-DD, for example 2024-01-31.")
	}
	if start.Before(product.Inception) {
		return time.Time{}, time.Time{}, plainSentence(etf + " started on " + product.Inception.Format("2006-01-02") + ". Choose a start date on or after that day.")
	}
	today := dateOnly(now)
	if start.After(today) {
		return time.Time{}, time.Time{}, plainSentence(start.Format("2006-01-02") + " is after today (" + today.Format("2006-01-02") + ").")
	}
	end, ok := parseISODate(endRaw)
	if !ok {
		return time.Time{}, time.Time{}, plainSentence(pythonRepr(endRaw) + " is not a date. Use YYYY-MM-DD, for example 2024-01-31.")
	}
	if end.Before(start) {
		return time.Time{}, time.Time{}, plainSentence("End date " + end.Format("2006-01-02") + " is before start date " + start.Format("2006-01-02") + ".")
	}
	if end.After(today) {
		return time.Time{}, time.Time{}, plainSentence("End date " + end.Format("2006-01-02") + " is after today (" + today.Format("2006-01-02") + ").")
	}
	return start, end, nil
}

// sentenceError is a create or run sentence a person reads. Classification
// uses this type, so a copy change cannot hide the sentence behind a wrap.
type sentenceError struct{ text string }

func (e sentenceError) Error() string { return e.text }

// plainSentence is the prompt text. It is not wrapped, so callers see that sentence only.
func plainSentence(text string) error {
	return sentenceError{text: text}
}

func etfByName(name string) (dependency.ETFProduct, bool) {
	for _, product := range dependency.ETFCatalog() {
		if product.Name == name {
			return product, true
		}
	}
	return dependency.ETFProduct{}, false
}

func knownETFNames() string {
	products := dependency.ETFCatalog()
	names := make([]string, len(products))
	for i, product := range products {
		names[i] = product.Name
	}
	return strings.Join(names, ", ")
}

func parseISODate(raw string) (time.Time, bool) {
	if !isoDatePattern.MatchString(raw) {
		return time.Time{}, false
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, false
	}
	parsed = dateOnly(parsed)
	if parsed.Format("2006-01-02") != raw {
		return time.Time{}, false
	}
	return parsed, true
}

// pythonRepr matches Python str repr so the server sentence is the prompt sentence.
func pythonRepr(s string) string {
	quote := "'"
	if strings.Contains(s, "'") && !strings.Contains(s, `"`) {
		quote = `"`
	}
	var b strings.Builder
	b.WriteString(quote)
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '\'':
			if quote == "'" {
				b.WriteString(`\'`)
			} else {
				b.WriteRune(r)
			}
		case '"':
			if quote == `"` {
				b.WriteString(`\"`)
			} else {
				b.WriteRune(r)
			}
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteString(quote)
	return b.String()
}

func loadETFSnapshots(scraper dependency.ETFScraper, etf string, start, end time.Time) ([]universe.Snapshot, error) {
	listings, err := dependency.LoadSnapshotWindow(scraper, etf, start, end)
	var cacheErr *dependency.SnapshotCacheError
	if errors.As(err, &cacheErr) {
		// The user's sentence names the folder and a plain cause; the
		// whole chain goes to the log.
		log.Error().Err(err).Str("etf", etf).Msg("error using the ETF snapshot cache")
		return nil, cacheErr
	}
	if err != nil {
		return nil, err
	}
	listings, err = seedBacktestStart(etf, listings, start, end)
	if err != nil {
		return nil, err
	}

	snaps := make([]universe.Snapshot, 0, len(listings))
	missing := make([]time.Time, 0)
	for _, listing := range listings {
		holdings := holdingsFromAssets(listing.Assets)
		if len(holdings) == 0 {
			missing = append(missing, dateOnly(listing.AsOf))
			continue
		}
		snaps = append(snaps, universe.Snapshot{
			AsOf: listing.AsOf, PricedOn: pricedOn(listing), Holdings: holdings,
		})
	}
	if len(missing) > 0 {
		return nil, errors.New(usercopy.ETFHoldingsGap(etf, missing))
	}
	if len(snaps) == 0 {
		return nil, errors.New(usercopy.ETFNoHoldingsInWindow(etf, start, end))
	}
	return snaps, nil
}

// seedBacktestStart opens membership on the backtest start from the last list
// published on or before it. Diff opens every interval at the first as-of, so
// that list is moved to the start and held until the next as-of. Listings
// before the start are dropped; the backtest does not read them.
//
// A list published after the start is not used. RejectUnpublishedListings
// already failed that create; the check here is the same refusal before any
// copy onto the start.
func seedBacktestStart(etf string, listings []dependency.Listing, start, end time.Time) ([]dependency.Listing, error) {
	if err := dependency.RejectUnpublishedListings(etf, start, end, listings); err != nil {
		return nil, err
	}
	start = dateOnly(start)
	src := -1
	for i := range listings {
		if len(listings[i].Assets) == 0 {
			continue
		}
		if !dateOnly(listings[i].AsOf).After(start) {
			src = i
		}
	}
	if src < 0 {
		panic("seedBacktestStart: no holdings list on or before the start")
	}
	seeded := make([]dependency.Listing, 0, len(listings)+1)
	// Membership opens on the start. The unit price belongs to the
	// file's own as-of, which the seed copy keeps. Splits are dated
	// after that same day. The download date and the start are not it.
	seeded = append(seeded, dependency.Listing{
		AsOf:     start,
		PricedOn: pricedOn(listings[src]),
		Assets:   slices.Clone(listings[src].Assets),
	})
	for _, listing := range listings {
		if dateOnly(listing.AsOf).After(start) {
			seeded = append(seeded, listing)
		}
	}
	return seeded, nil
}

func holdingsFromAssets(assets []dependency.Asset) []universe.Holding {
	holdings := make([]universe.Holding, 0, len(assets))
	for _, asset := range assets {
		holdings = append(holdings, universe.Holding{
			ISIN:       asset.ISIN,
			Symbol:     asset.Symbol,
			Name:       asset.Name,
			AssetType:  asset.AssetType,
			MIC:        asset.MIC,
			Currency:   asset.Currency,
			Exchange:   asset.Exchange,
			NeedsPlace: asset.NeedsPlace,
			UnitPrice:  asset.UnitPrice,
		})
	}
	return holdings
}

func calendarYearPeriods(start, end time.Time) []*backtest.Backtest_Period {
	periods := make([]*backtest.Backtest_Period, 0, end.Year()-start.Year()+1)
	for year := start.Year(); year <= end.Year(); year++ {
		periods = append(periods, &backtest.Backtest_Period{
			StartDate: &pb.Date{Year: int32(year), Month: 1, Day: 1},
			EndDate:   &pb.Date{Year: int32(year), Month: 12, Day: 31},
		})
	}
	return periods
}

// isinByStoredSymbol is the ISIN asset_symbol gives each symbol on the
// download window. A symbol with no row is left out. More than one
// instrument is an error: the download does not pick one.
func isinByStoredSymbol(ctx context.Context, db *pgxpool.Pool, symbols []string, start time.Time, end *time.Time) (map[string]string, error) {
	out := make(map[string]string)
	for _, symbol := range symbols {
		isin, err := finance.SymbolHasInstrument(ctx, db, symbol, start, end)
		if err != nil {
			return nil, err
		}
		if isin != "" {
			out[symbol] = isin
		}
	}
	return out, nil
}

// memberISINBySymbol is the snapshot ISIN of a ticker that belongs to one
// company in the ETF result. A ticker used by two companies is left out:
// there is no single member ISIN to match.
func memberISINBySymbol(aliases []universe.Alias) map[string]string {
	seen := make(map[string]map[string]struct{})
	for _, alias := range aliases {
		if alias.Symbol == "" || alias.ISIN == "" {
			continue
		}
		if seen[alias.Symbol] == nil {
			seen[alias.Symbol] = make(map[string]struct{})
		}
		seen[alias.Symbol][alias.ISIN] = struct{}{}
	}
	out := make(map[string]string, len(seen))
	for symbol, isins := range seen {
		if len(isins) != 1 {
			continue
		}
		for isin := range isins {
			out[symbol] = isin
		}
	}
	return out
}

func uniqueAliasSymbols(aliases []universe.Alias) []string {
	seen := make(map[string]struct{}, len(aliases))
	symbols := make([]string, 0, len(aliases))
	for _, alias := range aliases {
		if alias.Symbol == "" {
			continue
		}
		if _, ok := seen[alias.Symbol]; ok {
			continue
		}
		seen[alias.Symbol] = struct{}{}
		symbols = append(symbols, alias.Symbol)
	}
	sort.Strings(symbols)
	return symbols
}

// memberLookupProvider is the provider every member lookup goes through.
// GetAsset is Yahoo for every backtest provider, so the copy names it. A
// download's asset and ISIN lookup is Yahoo too, whatever --provider
// supplies the bars, so its no-ISIN sentence names it and another
// --provider can't help.
const memberLookupProvider = "yahoo"

// memberLookupFailure is a member symbol whose GetAsset failed. noISIN is
// set only when the provider answered that the equity has no ISIN.
// unknown is set only when Yahoo answered that it has no quote for the
// ticker and asset_symbol does not give that ticker to the member's ISIN.
// ambiguous is set when asset_symbol gives the ticker to more than one
// company on the backtest dates. unread is a failed read of asset_symbol.
// Any other error is a failed lookup.
type memberLookupFailure struct {
	symbol    string
	noISIN    bool
	unknown   bool
	ambiguous bool
	unread    bool
}

// lookupMemberAssets asks the finance service for every member symbol and
// returns each one that failed, in the order of symbols. The loop is
// bounded by symbols. A canceled context returns ctx.Err(). The cause is
// logged with any URL query removed; it never reaches the user.
//
// Yahoo answering that it does not know a ticker is not a failure when
// asset_symbol gives that ticker to the member's own ISIN on [start, end].
// The download then looks up the later ticker. A different ISIN is not that
// case. More than one company is collected with the other failures. A
// failed read is collected too: the database error is logged, and the user
// is asked to report it.
func lookupMemberAssets(ctx context.Context, db *pgxpool.Pool, client financeServicePB.MarketdataClient, symbols []string, memberISIN map[string]string, start, end time.Time) ([]memberLookupFailure, error) {
	failures := make([]memberLookupFailure, 0)
	var conn postgres.Query
	if db != nil {
		conn = db
	}
	for _, symbol := range symbols {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		// A holding with an ISIN was already resolved from that ISIN. Asking
		// Yahoo for the file's ticker would name today's listing instead.
		if finance.CurrentIdentityScreen() != nil && strings.TrimSpace(memberISIN[symbol]) != "" {
			continue
		}
		_, err := client.GetAsset(ctx, &financeServicePB.GetAssetRequest{
			Identifier: &financeServicePB.GetAssetRequest_Symbol{Symbol: symbol},
		})
		if err == nil {
			continue
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		if isUnknownSymbolLookupError(err) {
			isin, knownErr := finance.SymbolHasInstrument(ctx, conn, symbol, start, &end)
			if errors.Is(knownErr, finance.ErrAmbiguousSymbol) {
				log.Error().Err(knownErr).Str("symbol", symbol).
					Msg("member ticker belongs to more than one company on the backtest dates")
				failures = append(failures, memberLookupFailure{symbol: symbol, ambiguous: true})
				continue
			}
			if knownErr != nil {
				log.Error().Err(knownErr).Str("symbol", symbol).
					Msg("couldn't read ticker history")
				failures = append(failures, memberLookupFailure{symbol: symbol, unread: true})
				continue
			}
			if isin != "" && isin == memberISIN[symbol] {
				log.Info().Str("symbol", symbol).Str("isin", isin).
					Msg("yahoo doesn't know the ticker; asset_symbol has its instrument, so the later-ticker download will run")
				continue
			}
		}
		log.Error().Str("symbol", symbol).Str("code", status.Code(err).String()).
			Str("error", redactURLQuery(rpcErrorText(err))).Msg("member asset lookup failed")
		failures = append(failures, memberLookupFailure{
			symbol: symbol, noISIN: isNoIdentityLookupError(err), unknown: isUnknownSymbolLookupError(err),
		})
	}
	return failures, nil
}

// isNoIdentityLookupError reports whether a GetAsset error is the provider's
// answer that the equity has no US share class: a NotFound status whose
// message is the finance service's no-identity text. Without that identity
// the member can't be followed across ticker changes. Anything else is a
// failed lookup.
func isNoIdentityLookupError(err error) bool {
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	return st.Code() == codes.NotFound && financeapi.IsNoIdentity(st.Message())
}

// isUnknownSymbolLookupError reports whether a GetAsset error is Yahoo's
// answer that it has no quote for the ticker: a NotFound status whose
// message is the finance service's unknown-symbol text
// (financeapi.IsUnknownSymbol). Anything else, including Yahoo's own
// wording on another code, is a failed lookup.
func isUnknownSymbolLookupError(err error) bool {
	st, ok := status.FromError(err)
	if !ok {
		return false
	}
	return st.Code() == codes.NotFound && financeapi.IsUnknownSymbol(st.Message())
}

// rpcErrorText is the gRPC status message, or the error text when err
// carries no status.
func rpcErrorText(err error) string {
	if st, ok := status.FromError(err); ok {
		return st.Message()
	}
	return err.Error()
}

// urlQuery matches the query and fragment of a URL in error text. Yahoo
// requests carry the session crumb as ?crumb=.
var urlQuery = regexp.MustCompile(`(https?://[^\s?#"']+)[?#][^\s"']*`)

// redactURLQuery keeps scheme, host and path of every URL in text.
func redactURLQuery(text string) string {
	return urlQuery.ReplaceAllString(text, "$1")
}

// memberLookupError is the create error for members whose asset lookup
// failed. One symbol gets one sentence. Several get a header, one line per
// cause with its symbols A-Z, and the next step, so every symbol is named.
// Nothing was stored yet, so the backtest wasn't saved. The lookup is
// always Yahoo, so another --provider is not offered.
func memberLookupError(name string, failures []memberLookupFailure, start, end time.Time) error {
	from := dateOnly(start).Format("2006-01-02")
	to := dateOnly(end).Format("2006-01-02")
	if len(failures) == 1 {
		symbol := failures[0].symbol
		switch {
		case failures[0].noISIN:
			return plainSentence(fmt.Sprintf("Couldn't load data for backtest '%s': %s %s %s",
				name, noISINLead(symbol), notSavedSentence, fmt.Sprintf(noISINNextStep, symbol)))
		case failures[0].unknown:
			return plainSentence(fmt.Sprintf("Couldn't load data for backtest '%s': %s %s %s",
				name, unknownSymbolLead(symbol), notSavedSentence, fmt.Sprintf(noISINNextStep, symbol)))
		case failures[0].ambiguous:
			return plainSentence(ambiguousMemberSentence(name, symbol, from, to))
		case failures[0].unread:
			return plainSentence(tickerHistorySentence(name, symbol))
		}
		return plainSentence(fmt.Sprintf(
			"Couldn't load data for backtest '%s': %s didn't respond when looking up %s. The backtest wasn't saved. "+
				"Wait a few minutes, then run `fbull backtest create` again.",
			name, memberLookupProvider, symbol))
	}
	failed := make([]string, 0, len(failures))
	noISIN := make([]string, 0, len(failures))
	unknown := make([]string, 0, len(failures))
	ambiguous := make([]string, 0, len(failures))
	unread := make([]string, 0, len(failures))
	for _, failure := range failures {
		switch {
		case failure.noISIN:
			noISIN = append(noISIN, failure.symbol)
		case failure.unknown:
			unknown = append(unknown, failure.symbol)
		case failure.ambiguous:
			ambiguous = append(ambiguous, failure.symbol)
		case failure.unread:
			unread = append(unread, failure.symbol)
		default:
			failed = append(failed, failure.symbol)
		}
	}
	sort.Strings(failed)
	sort.Strings(noISIN)
	sort.Strings(unknown)
	sort.Strings(ambiguous)
	sort.Strings(unread)
	var b strings.Builder
	fmt.Fprintf(&b, "Couldn't load data for backtest '%s': %d symbols couldn't be used. The backtest wasn't saved.\n",
		name, len(failures))
	if len(failed) == 1 {
		fmt.Fprintf(&b, "  %s: %s didn't respond when looking it up. Wait a few minutes.\n",
			failed[0], memberLookupProvider)
	} else if len(failed) > 1 {
		fmt.Fprintf(&b, "  %s: %s didn't respond when looking them up. Wait a few minutes.\n",
			strings.Join(failed, ", "), memberLookupProvider)
	}
	if len(noISIN) == 1 {
		fmt.Fprintf(&b, "  %s: %s doesn't identify it well enough to follow ticker changes. Remove it.\n",
			noISIN[0], memberLookupProvider)
	} else if len(noISIN) > 1 {
		fmt.Fprintf(&b, "  %s: %s doesn't identify them well enough to follow ticker changes. Remove them.\n",
			strings.Join(noISIN, ", "), memberLookupProvider)
	}
	if len(unknown) == 1 {
		fmt.Fprintf(&b, "  %s: %s doesn't know this symbol. Remove it.\n", unknown[0], memberLookupProvider)
	} else if len(unknown) > 1 {
		fmt.Fprintf(&b, "  %s: %s doesn't know these symbols. Remove them.\n",
			strings.Join(unknown, ", "), memberLookupProvider)
	}
	if len(ambiguous) == 1 {
		fmt.Fprintf(&b, "  %s: yahoo doesn't know this symbol, and more than one company used it between %s and %s. Remove it.\n",
			ambiguous[0], from, to)
	} else if len(ambiguous) > 1 {
		fmt.Fprintf(&b, "  %s: yahoo doesn't know these symbols, and more than one company used each of them between %s and %s. Remove them.\n",
			strings.Join(ambiguous, ", "), from, to)
	}
	if len(unread) == 1 {
		fmt.Fprintf(&b, "  %s: foreverbull couldn't read its ticker history. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.\n",
			unread[0])
	} else if len(unread) > 1 {
		fmt.Fprintf(&b, "  %s: foreverbull couldn't read their ticker history. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.\n",
			strings.Join(unread, ", "))
	}
	// A message that is only ticker-history lines ends on the report-it
	// line. Any line that asks the user to do something keeps the footer.
	if len(failed)+len(noISIN)+len(unknown)+len(ambiguous) > 0 {
		b.WriteString("Then run `fbull backtest create` again.")
	}
	return plainSentence(b.String())
}

// ambiguousMemberSentence is the create error when Yahoo has no quote and
// asset_symbol gives the ticker to more than one company on the backtest
// dates. from and to are YYYY-MM-DD.
func ambiguousMemberSentence(name, symbol, from, to string) string {
	return fmt.Sprintf("Couldn't load data for backtest '%s': yahoo doesn't know the symbol %s, "+
		"and more than one company used %s between %s and %s, so foreverbull can't tell which one to read. "+
		"The backtest wasn't saved. Remove %s, then run `fbull backtest create` again.",
		name, symbol, symbol, from, to, symbol)
}

// tickerHistorySentence is the create error when asset_symbol could not be
// read. The database error stays in the log.
func tickerHistorySentence(name, symbol string) string {
	return fmt.Sprintf("Couldn't load data for backtest '%s': foreverbull couldn't read its ticker history for %s. "+
		"The backtest wasn't saved. Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message.",
		name, symbol)
}

// fillPeriodAssets lists each member symbol in the periods it overlaps. Every
// symbol already resolved (lookupMemberAssets), so each one is enabled.
func fillPeriodAssets(periods []*backtest.Backtest_Period, aliases []universe.Alias) {
	for _, period := range periods {
		start := pb.DateToTime(period.StartDate)
		end := pb.DateToTime(period.EndDate)
		seen := make(map[string]struct{})
		assets := make([]*backtest.Backtest_Period_Asset, 0)
		for _, alias := range aliases {
			if alias.Symbol == "" || !intervalOverlapsPeriod(alias.FromDate, alias.ToDate, start, end) {
				continue
			}
			if _, ok := seen[alias.Symbol]; ok {
				continue
			}
			seen[alias.Symbol] = struct{}{}
			assets = append(assets, &backtest.Backtest_Period_Asset{
				Symbol:  alias.Symbol,
				Enabled: true,
			})
		}
		sort.Slice(assets, func(i, j int) bool { return assets[i].Symbol < assets[j].Symbol })
		period.Assets = assets
	}
}

func intervalOverlapsPeriod(from time.Time, to *time.Time, start, end time.Time) bool {
	from = dateOnly(from)
	start = dateOnly(start)
	end = dateOnly(end)
	if from.After(end) {
		return false
	}
	if to == nil {
		return true
	}
	return dateOnly(*to).After(start)
}

func persistInstrumentRows(ctx context.Context, conn postgres.Query, snaps []universe.Snapshot, result universe.Result) error {
	names := instrumentNames(snaps)
	instruments := repository.Instrument{Conn: conn}
	for _, member := range result.Members {
		if err := instruments.Upsert(ctx, member.ISIN, names[member.ISIN]); err != nil {
			return fmt.Errorf("error storing instrument %s: %w", member.ISIN, err)
		}
	}
	return nil
}

// storeInstrumentsAndResolve records the mapper result before it inserts
// instruments. OpenFIGI is not called inside the instrument transaction.
// A refusal rolls that transaction back and leaves the map status in place.
func storeInstrumentsAndResolve(ctx context.Context, db *pgxpool.Pool, snaps []universe.Snapshot, result universe.Result, name string, isins []string, mapper securitymaster.ISINMapper) error {
	hits, err := securitymaster.PrepareCreate(ctx, db, mapper, name, isins)
	if err != nil {
		return err
	}
	tx, err := db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("instrument store: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after Commit
	if err = persistInstrumentRows(ctx, tx, snaps, result); err != nil {
		return err
	}
	conflicts, err := securitymaster.WriteCreateFIGIs(ctx, tx, name, hits)
	if err != nil {
		return err
	}
	if len(conflicts) > 0 {
		if err = tx.Rollback(ctx); err != nil {
			return fmt.Errorf("instrument store: %w", err)
		}
		return securitymaster.NoteCreateDuplicates(ctx, db, name, isins, conflicts)
	}
	if err = securitymaster.RefuseUnusable(ctx, tx, name, isins); err != nil {
		return err
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("instrument store: %w", err)
	}
	return nil
}

func persistInstruments(ctx context.Context, db *pgxpool.Pool, snaps []universe.Snapshot, result universe.Result) error {
	if err := persistInstrumentRows(ctx, db, snaps, result); err != nil {
		return err
	}
	instruments := repository.Instrument{Conn: db}
	for _, alias := range result.Aliases {
		if err := instruments.StoreAlias(ctx, repository.AliasInterval{
			ISIN:     alias.ISIN,
			Symbol:   alias.Symbol,
			FromDate: alias.FromDate,
			ToDate:   alias.ToDate,
		}); err != nil {
			return fmt.Errorf("error recording symbol %s for %s: %w", alias.Symbol, alias.ISIN, err)
		}
	}
	return nil
}

func memberIntervals(result universe.Result) []repository.MemberInterval {
	intervals := make([]repository.MemberInterval, 0, len(result.Members))
	for _, member := range result.Members {
		intervals = append(intervals, repository.MemberInterval{
			ISIN:     member.ISIN,
			FromDate: member.FromDate,
			ToDate:   member.ToDate,
		})
	}
	return intervals
}

func instrumentNames(snaps []universe.Snapshot) map[string]string {
	names := make(map[string]string)
	for _, snap := range snaps {
		for _, holding := range snap.Holdings {
			if holding.ISIN == "" {
				continue
			}
			names[holding.ISIN] = holding.Name
		}
	}
	return names
}

// tickersForMarkets replaces an ISIN-backed file ticker with the current
// listing before Yahoo is asked. The file ticker is not a Yahoo request.
func tickersForMarkets(ctx context.Context, name string, symbols []string, isinBySymbol map[string]string) ([]string, error) {
	screen := finance.CurrentIdentityScreen()
	if screen == nil {
		return symbols, nil
	}
	out := make([]string, 0, len(symbols))
	seen := make(map[string]struct{}, len(symbols))
	for _, symbol := range symbols {
		ask := symbol
		if isin := strings.TrimSpace(isinBySymbol[symbol]); isin != "" {
			current, err := screen.CurrentTicker(ctx, isin)
			ask, err = finance.ListingTicker(name, symbol, current, err)
			if err != nil {
				return nil, err
			}
		}
		key := strings.ToUpper(strings.TrimSpace(ask))
		if key == "" {
			continue
		}
		if _, ok := seen[key]; ok {
			continue
		}
		seen[key] = struct{}{}
		out = append(out, ask)
	}
	return out, nil
}

// screenTickers runs the FIGI gate for an explicit ticker list. A nil
// screen is the unit-test path; the process sets one before it serves.
func screenTickers(ctx context.Context, name string, symbols []string, start time.Time, role usercopy.Role) error {
	screen := finance.CurrentIdentityScreen()
	if screen == nil {
		return nil
	}
	return screen.ScreenTickers(ctx, name, symbols, start, role)
}

// screenSnapshot resolves each ISIN in the window once. The file ticker is
// not sent to Yahoo. Rows already checked are not checked again.
func screenSnapshot(ctx context.Context, name string, snaps []universe.Snapshot) error {
	screen := finance.CurrentIdentityScreen()
	if screen == nil {
		return nil
	}
	for _, snap := range snaps {
		if priceDate(snap).IsZero() {
			return errors.New(usercopy.BacktestHoldingsAsOfMissing(name))
		}
	}
	type holding struct {
		symbol, isin, company, currency string
		prices                          []usercopy.PriceOn
	}
	order := make([]string, 0)
	rows := make(map[string]holding)
	for _, snap := range snaps {
		for _, row := range snap.Holdings {
			isin := strings.ToUpper(strings.TrimSpace(row.ISIN))
			if isin == "" || isin == "-" {
				continue
			}
			point := usercopy.PriceOn{AsOf: priceDate(snap), Unit: row.UnitPrice, Currency: row.Currency}
			got, ok := rows[isin]
			if !ok {
				rows[isin] = holding{
					symbol: row.Symbol, isin: isin, company: row.Name, currency: row.Currency,
					prices: []usercopy.PriceOn{point},
				}
				order = append(order, isin)
				continue
			}
			got.prices = append(got.prices, point)
			rows[isin] = got
		}
	}
	lines := make([]usercopy.HoldingLine, 0, len(order))
	for _, isin := range order {
		row := rows[isin]
		line := usercopy.HoldingLine{
			FileSymbol: row.symbol, ISIN: row.isin, Company: row.company, Currency: row.currency,
			Prices: row.prices,
		}
		if len(row.prices) > 0 {
			line.UnitPrice = row.prices[0].Unit
			line.AsOf = row.prices[0].AsOf
		}
		lines = append(lines, line)
	}
	var sentences []string
	if err := ctx.Err(); err != nil {
		return err
	}
	// One batched ISIN lookup. Yahoo's chart endpoint is still one symbol
	// per request; it has no batch meta call.
	if err := screen.ScreenHoldings(ctx, name, lines); err != nil {
		sentences = append(sentences, err.Error())
	}
	if len(sentences) == 0 {
		return nil
	}
	return plainSentence(strings.Join(sentences, "\n"))
}

func dateOnly(t time.Time) time.Time {
	year, month, day := t.Date()
	return time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
}

// pricedOn is the holdings file's own as-of. Zero means the file did
// not say, and the download date is not filled in.
func pricedOn(listing dependency.Listing) time.Time {
	if listing.PricedOn.IsZero() {
		return time.Time{}
	}
	return dateOnly(listing.PricedOn)
}

// priceDate is the as-of the price check compares. Zero means the file
// did not name one. Membership stays on snap.AsOf.
func priceDate(snap universe.Snapshot) time.Time {
	return pricedOn(dependency.Listing{PricedOn: snap.PricedOn})
}

func ingestSymbols(ctx context.Context, db *pgxpool.Pool, b *backtest.Backtest, backtestID string) ([]string, error) {
	symbols := []string{b.Benchmark}
	column := "m.backtest_name"
	key := b.Name
	if environment.GetAuthEnabled() {
		if backtestID == "" {
			return nil, errors.New("backtest id is empty")
		}
		column = "m.backtest_id"
		key = backtestID
	}

	rows, err := db.Query(ctx, `
		SELECT DISTINCT s.symbol
		  FROM universe_member m
		  JOIN asset_symbol s ON s.isin = m.isin
		 WHERE `+column+` = $1
		 ORDER BY s.symbol`, key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	aliases := make([]string, 0)
	for rows.Next() {
		var symbol string
		if err := rows.Scan(&symbol); err != nil {
			return nil, err
		}
		aliases = append(aliases, symbol)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(aliases) > 0 {
		for _, symbol := range aliases {
			if slices.Contains(symbols, symbol) {
				continue
			}
			symbols = append(symbols, symbol)
		}
		return symbols, nil
	}

	for _, period := range b.Periods {
		for _, asset := range period.Assets {
			if slices.Contains(symbols, asset.Symbol) {
				continue
			}
			symbols = append(symbols, asset.Symbol)
		}
	}
	return symbols, nil
}

// periodsAllHaveStart reports whether every period has a start date.
// One period without one is enough to refuse the download.
func periodsAllHaveStart(periods []*backtest.Backtest_Period) bool {
	if len(periods) == 0 {
		return false
	}
	for _, period := range periods {
		if period.GetStartDate() == nil {
			return false
		}
	}
	return true
}

func DownloadFinancialData(ctx context.Context, msg stream.Message) error {
	command := ss.DownloadFinancialDataCommand{}

	err := msg.ParsePayload(&command)
	if err != nil {
		return fmt.Errorf("error unmarshalling DownloadFinancialDataCommand payload: %w", err)
	}

	financeClient, isMarketdataClient := msg.MustGet(dependency.GetMarketdataClient).(financeServicePB.MarketdataClient)
	if !isMarketdataClient {
		return errors.New("error casting marketdata client")
	}
	db := msg.MustGet(stream.DBDep).(*pgxpool.Pool)
	backtests := repository.Backtest{Conn: db}
	b, backtestID, err := loadStoredBacktest(ctx, db, command.BacktestName, command.OwnerID, command.BacktestID)
	if err != nil {
		return fmt.Errorf("error getting backtest: %w", err)
	}
	if !periodsAllHaveStart(b.GetPeriods()) {
		return plainSentence(usercopy.NoStartDate(command.BacktestName))
	}

	symbols, err := ingestSymbols(ctx, db, b, backtestID)
	if err != nil {
		return fmt.Errorf("error listing ingest symbols: %w", err)
	}
	startDate := b.Periods[0].StartDate
	endDate := b.Periods[len(b.Periods)-1].EndDate
	windowStart := pb.DateToTime(startDate)
	windowEnd := pb.DateToTime(endDate)
	if count := finance.DownloadSymbolCount(symbols); count > finance.MaxDownloadSymbols {
		return discardOversizedBacktest(ctx, backtests, command.BacktestName, backtestID, count)
	}

	provider := strings.TrimSpace(b.GetProvider())
	if provider == "" {
		provider = supplier.DefaultProvider
	}
	if err := finance.ValidatePriceSource(provider, b.GetProfile()); err != nil {
		return fmt.Errorf("price source: %w", err)
	}
	// Before the cutoff notice, the price download, and any bar. The current
	// ticker is asked, so a retired file ticker is not. A refused symbol is
	// not retried and its later ticker is not looked up.
	members := memberSymbols(symbols, b.GetBenchmark())
	isins, err := isinByStoredSymbol(ctx, db, members, windowStart, &windowEnd)
	if err != nil {
		return err
	}
	marketMembers, err := tickersForMarkets(ctx, command.BacktestName, members, isins)
	if err != nil {
		return err
	}
	if err := discardRefusedMarkets(ctx, backtests, command.BacktestName, backtestID, provider, b.GetProfile(), b.GetBenchmark(), marketMembers); err != nil {
		return err
	}
	period, err := readClosedPeriod(ctx, msg, backtests, command.BacktestName, backtestID,
		pb.DateToTime(startDate), pb.DateToTime(endDate))
	if err != nil {
		return err
	}
	if err := recordSessionCutoff(ctx, backtests, command.BacktestName, backtestID, period.end); err != nil {
		return err
	}
	progress := newDownloadProgress(ctx, finance.DownloadSymbolCount(symbols))
	progress.start()
	rsp, err := financeClient.DownloadHistoricalData(ctx, &financeServicePB.DownloadHistoricalDataRequest{
		Symbols:       symbols,
		StartDate:     startDate,
		EndDate:       pb.GoTimeToDate(period.end),
		SessionCutoff: pb.GoTimeToDate(period.cutoff),
		Provider:      provider,
		Profile:       b.GetProfile(),
	})
	if err != nil {
		if position, ok := invalidTickerPosition(err, len(symbols)); ok {
			return discardInvalidTickerBacktest(ctx, backtests, command.BacktestName, backtestID, position, len(symbols))
		}
		if overCapRefusal(err) {
			return discardOversizedBacktest(ctx, backtests, command.BacktestName, backtestID, finance.DownloadSymbolCount(symbols))
		}
		return discardFailedBacktest(ctx, backtests, command.BacktestName, backtestID, err)
	}
	// Days the provider sent no price for, anywhere in the range, per
	// request symbol. They join the stored-bar check, so create fails once.
	reported := make(map[string][]time.Time)
	var overlaps []string
	// Symbols the provider answered with an HTTP error status. Every one is
	// collected, then create fails once and names each cause.
	var downloads []downloadMiss
	// Symbols whose bars came from a later ticker of the same ISIN. They are
	// stored on the backtest once the check passes, so create and the run
	// summary can name them.
	resolutions := make([]repository.TickerResolution, 0)
	for {
		msg, err := rsp.Recv()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			if blocked := blockedDownload(err); blocked != nil {
				return discardBlockedBacktest(ctx, backtests, command.BacktestName, backtestID, blocked)
			}
			if limit, ok := downloadTimeLimit(err); ok {
				return discardTimeLimitBacktest(ctx, backtests, command.BacktestName, backtestID,
					limit, progress.done, progress.total)
			}
			if position, ok := invalidTickerPosition(err, len(symbols)); ok {
				return discardInvalidTickerBacktest(ctx, backtests, command.BacktestName, backtestID, position, len(symbols))
			}
			if overCapRefusal(err) {
				return discardOversizedBacktest(ctx, backtests, command.BacktestName, backtestID, finance.DownloadSymbolCount(symbols))
			}
			return discardFailedBacktest(ctx, backtests, command.BacktestName, backtestID, err)
		}
		providerName, waitSeconds, isPause, err := rateLimitPause(msg)
		if err != nil {
			return discardFailedBacktest(ctx, backtests, command.BacktestName, backtestID, err)
		}
		if isPause {
			if err := progress.noteRateLimit(providerName, waitSeconds); err != nil {
				return discardFailedBacktest(ctx, backtests, command.BacktestName, backtestID, err)
			}
			continue
		}
		if msg.GetStatus() == financeServicePB.DownloadHistoricalDataResponse_STATUS_ERROR {
			var dividendFetch *financeapi.DividendFetchError
			if errors.As(financeapi.DividendFailure(msg), &dividendFetch) {
				downloads = append(downloads, downloadMiss{symbol: msg.GetSymbol(), cause: dividendFetch, dividends: true})
				progress.symbolDone()
				continue
			}
			var barsStatus *financeapi.BarsStatusError
			if errors.As(financeapi.DownloadFailure(msg), &barsStatus) {
				downloads = append(downloads, downloadMiss{symbol: msg.GetSymbol(), cause: barsStatus})
				progress.symbolDone()
				continue
			}
			if days, ok := providerMissingDays(msg.GetError()); ok {
				reported[msg.Symbol] = append(reported[msg.Symbol], days...)
				progress.symbolDone()
				continue
			}
			if isPriceOverlap(msg.GetError()) {
				overlaps = append(overlaps, msg.GetError())
				progress.symbolDone()
				continue
			}
			// Any per-symbol download failure must fail create. Disabling the
			// member and exiting 0 left an incomplete universe with no warning.
			return discardSymbolDownloadError(ctx, backtests, command.BacktestName, backtestID,
				provider, msg.Symbol, startDate, endDate, msg.GetError())
		}
		resolution, resolved, err := laterTickerResolution(msg)
		if err != nil {
			return discardUnrecordedResolutions(ctx, backtests, command.BacktestName, backtestID, err)
		}
		if resolved {
			resolutions = append(resolutions, resolution)
		}
		progress.symbolDone()
	}

	if len(overlaps) > 0 {
		return discardPriceOverlaps(ctx, backtests, command.BacktestName, backtestID, overlaps)
	}
	err = checkMissingSessions(ctx, msg, db, backtests, command.BacktestName, backtestID,
		strings.ToLower(provider), b.GetProfile(), symbols, reported, period, downloads)
	if err != nil {
		return err
	}
	if len(resolutions) > 0 {
		err := saveTickerResolutions(ctx, backtests, command.BacktestName, backtestID, resolutions)
		if err != nil {
			return discardUnrecordedResolutions(ctx, backtests, command.BacktestName, backtestID, err)
		}
	}
	if len(period.notices) > 0 {
		// The backtest is kept. The notice rides on the completed
		// DOWNLOADING step, so the CLI prints it.
		return &stream.Notice{Lines: period.notices}
	}
	return nil
}

// isNoPriceDataError reports the finance service's no-bars STATUS_ERROR.
func isNoPriceDataError(text string) bool {
	return strings.HasPrefix(text, "no price data for ")
}

// refusedPriceError and refusedVolumeError match the finance service's
// sentences for a bar its storage refused. Only these exact shapes are shown;
// other raw text is not.
var (
	refusedPriceError  = regexp.MustCompile(`^(yahoo|stooq|alpaca) sent an invalid price for [A-Za-z0-9.^=_-]{1,32} on \d{4}-\d{2}-\d{2} \(0, negative or not a number\)$`)
	refusedVolumeError = regexp.MustCompile(`^(yahoo|stooq|alpaca) sent an invalid volume for [A-Za-z0-9.^=_-]{1,32} on \d{4}-\d{2}-\d{2} \(out of range\)$`)
)

// ambiguousSymbolError matches the finance service's STATUS_ERROR for a ticker
// that maps to more than one instrument. Only this exact shape is shown.
var ambiguousSymbolError = regexp.MustCompile(`^(yahoo|stooq|alpaca) has more than one instrument for ([A-Za-z0-9.^=_-]{1,32})$`)

// companiesUsedError matches the finance service's STATUS_ERROR when Yahoo
// has no quote and asset_symbol gives the ticker to more than one company.
var companiesUsedError = regexp.MustCompile(`^more than one company used ([A-Za-z0-9.^=_-]{1,32})$`)

// tickerHistoryError matches the finance service's STATUS_ERROR when
// asset_symbol could not be read. The database error is not in it.
var tickerHistoryError = regexp.MustCompile(`^couldn't read ticker history for ([A-Za-z0-9.^=_-]{1,32})$`)

// companiesUsedSymbol returns the ticker in text when it is the
// more-than-one-company sentence for symbol.
func companiesUsedSymbol(text, symbol string) bool {
	match := companiesUsedError.FindStringSubmatch(text)
	return match != nil && match[1] == symbol
}

// tickerHistorySymbol returns whether text is the unread ticker-history
// sentence for symbol.
func tickerHistorySymbol(text, symbol string) bool {
	match := tickerHistoryError.FindStringSubmatch(text)
	return match != nil && match[1] == symbol
}

// ambiguousSymbolProvider returns the provider named in text when it is the
// ambiguous-ticker sentence for symbol, the ticker this response is about.
func ambiguousSymbolProvider(text, symbol string) (string, bool) {
	match := ambiguousSymbolError.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	if match[2] == symbol {
		return match[1], true
	}
	return "", false
}

// providerTimeoutError matches the finance service's STATUS_ERROR for a
// provider that didn't answer for a symbol in time. Only this exact shape is
// shown.
var providerTimeoutError = regexp.MustCompile(`^(yahoo|stooq|alpaca) took too long to respond for ([A-Za-z0-9.^=_-]{1,32})$`)

// providerTimeoutProvider returns the provider named in text when it is the
// timeout sentence for symbol, the ticker this response is about.
func providerTimeoutProvider(text, symbol string) (string, bool) {
	match := providerTimeoutError.FindStringSubmatch(text)
	if match == nil {
		return "", false
	}
	if match[2] == symbol {
		return match[1], true
	}
	return "", false
}

// timeLimitError matches the finance service's DeadlineExceeded text when the
// download stopped at its own time limit (FINANCE_TASK_TIME_LIMIT), not at a
// slow provider. The limit is in Go's duration form.
var timeLimitError = regexp.MustCompile(`^the download hit its time limit of ([0-9][0-9hms.]{0,24}) at [A-Za-z0-9.^=_-]{1,32}$`)

// downloadTimeLimit returns the limit when err is the finance service stopping
// the download at its time limit: DeadlineExceeded with that exact text and a
// positive limit. The client's own deadline carries other text and keeps the
// generic sentence.
func downloadTimeLimit(err error) (time.Duration, bool) {
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.DeadlineExceeded {
		return 0, false
	}
	match := timeLimitError.FindStringSubmatch(st.Message())
	if match == nil {
		return 0, false
	}
	limit, err := time.ParseDuration(match[1])
	if err != nil || limit <= 0 {
		return 0, false
	}
	return limit, true
}

// discardTimeLimitBacktest deletes the backtest after the download hit the
// finance service's time limit. done and total are the counts the progress
// line shows.
func discardTimeLimitBacktest(ctx context.Context, backtests repository.Backtest, name, id string,
	limit time.Duration, done, total int,
) error {
	err := deleteStoredBacktest(ctx, backtests, name, id)
	removed := err == nil || errors.Is(err, pgx.ErrNoRows)
	if !removed {
		log.Warn().Err(err).Str("backtest", name).Msg("error deleting backtest after the download time limit")
	}
	return plainSentence(timeLimitMessage(name, limit, done, total, removed))
}

// timeLimitLead names the limit, such as "the 2-hour limit", and how far
// the download got, with the progress line's count and thousands formatting.
func timeLimitLead(limit time.Duration, done, total int) string {
	return fmt.Sprintf("the download hit the %s limit after %s of %s symbols.",
		numfmt.LimitSpan(limit), numfmt.Thousands(done), numfmt.Thousands(total))
}

// timeLimitMessage is the create sentence for the time limit. "wasn't
// saved" only when the delete worked; otherwise it was partly saved and the
// step says to delete it first.
func timeLimitMessage(name string, limit time.Duration, done, total int, removed bool) string {
	saved, next := savedAndNext(name,
		"Split the symbols across several backtests, then run `fbull backtest create` again.", removed)
	return fmt.Sprintf("Couldn't load data for backtest '%s': %s %s %s", name, timeLimitLead(limit, done, total), saved, next)
}

// isRefusedBarError reports the finance service's refused-bar sentence.
func isRefusedBarError(text string) bool {
	return refusedPriceError.MatchString(text) || refusedVolumeError.MatchString(text)
}

// providerFaultNextStep ends a sentence about bad provider data. A bad bar
// normally fails create as a missing session (universe.md §7.5), so reaching
// this means an adapter missed one; a plain retry won't help.
const providerFaultNextStep = "Try another provider with --provider, " +
	"or report it at https://github.com/lhjnilsson/foreverbull/issues."

// noPriceDataNextStep ends the sentence when a provider returned no bars. The
// finance service already retried an empty download once, so a wrong symbol
// or wrong dates come first, then another provider.
const noPriceDataNextStep = "Check the symbol and dates, or try another provider " +
	"with --provider, then run `fbull backtest create` again."

// transientDownloadNextStep is the step when a price download failed or the
// provider took too long, and the cause isn't one of the named refusals.
// The next create is the retry. "Try again" doesn't name it.
const transientDownloadNextStep = "Wait a few minutes, or use another provider with --provider, " +
	"then run `fbull backtest create` again."

// noISINLead says that the asset lookup can't identify symbol, an asked
// equity it has no ISIN for. A member lookup and a download share it.
func noISINLead(symbol string) string {
	return fmt.Sprintf("%s doesn't identify %s well enough to follow ticker changes, so it can't be used.",
		memberLookupProvider, symbol)
}

// noISINNextStep ends the sentence when the asset lookup can't identify an
// asked equity. A retry or another price provider can't help; only leaving
// it out can.
const noISINNextStep = "Remove %s, then run `fbull backtest create` again."

// unknownSymbolLead says Yahoo has no quote for symbol. The asset lookup is
// Yahoo for every price provider, so the lead does not use --provider.
func unknownSymbolLead(symbol string) string {
	return fmt.Sprintf("yahoo doesn't know the symbol %s.", symbol)
}

// unknownSymbolNextStep ends the sentence when Yahoo answered that it has
// no quote for the ticker. Another price provider is not offered: the
// lookup is Yahoo either way.
const unknownSymbolNextStep = "Check the symbol, or use the company's current ticker if it has changed, " +
	"then run `fbull backtest create` again."

// discardSymbolDownloadError deletes the backtest when a symbol's download
// returns STATUS_ERROR. The create must not keep a universe that silently
// omits a member.
func discardSymbolDownloadError(ctx context.Context, backtests repository.Backtest, name, id, provider, symbol string, start, end *pb.Date, errText string) error {
	err := deleteStoredBacktest(ctx, backtests, name, id)
	removed := err == nil || errors.Is(err, pgx.ErrNoRows)
	if !removed {
		log.Warn().Err(err).Str("backtest", name).Msg("error deleting backtest after download error")
	}
	return plainSentence(symbolDownloadMessage(name, provider, symbol, start, end, errText, removed))
}

// symbolDownloadMessage is the message for a symbol's STATUS_ERROR. The lead
// names the symbol; raw finance/gRPC text stays out of the user sentence.
// "wasn't saved" only when the delete worked; otherwise it was partly saved
// and the step says to delete it first.
func symbolDownloadMessage(name, provider, symbol string, start, end *pb.Date, errText string, removed bool) string {
	var lead, next string
	exchangeLead, exchangeOK := finance.StooqExchangeLead(symbol)
	switch {
	case isNoPriceDataError(errText):
		lead = fmt.Sprintf("%s has no prices for %s between %s and %s.", strings.ToLower(provider), symbol,
			pb.DateToDateString(start), pb.DateToDateString(end))
		next = noPriceDataNextStep
	case financeapi.IsNoIdentity(errText):
		lead = noISINLead(symbol)
		next = fmt.Sprintf(noISINNextStep, symbol)
	case financeapi.IsUnknownSymbol(errText):
		// The asset lookup is Yahoo for every --provider, so the lead names
		// yahoo and the next step does not offer another provider.
		lead = unknownSymbolLead(symbol)
		next = unknownSymbolNextStep
	case companiesUsedSymbol(errText, symbol):
		lead = fmt.Sprintf("yahoo doesn't know the symbol %s, and more than one company used %s between %s and %s, so foreverbull can't tell which one to read.",
			symbol, symbol, pb.DateToDateString(start), pb.DateToDateString(end))
		next = fmt.Sprintf("Remove %s, then run `fbull backtest create` again.", symbol)
	case tickerHistorySymbol(errText, symbol):
		lead = fmt.Sprintf("foreverbull couldn't read its ticker history for %s.", symbol)
		next = "Please report it at https://github.com/lhjnilsson/foreverbull/issues with this message."
	case strings.Contains(errText, "Global markets aren't supported yet."):
		// A later ticker, or a suffix, already wrote the sentence. Create
		// shows it. The raw text is not left behind --verbose.
		lead = strings.TrimSpace(errText)
		next = fmt.Sprintf("Remove %s, then run `fbull backtest create` again.", symbol)
	case isRefusedBarError(errText):
		lead = errText + "."
		next = providerFaultNextStep
	case exchangeOK && finance.IsStooqExchangeRefusal(errText, symbol):
		lead = exchangeLead
		next = fmt.Sprintf("Remove %s or try another provider with --provider, then run `fbull backtest create` again.", symbol)
	default:
		if timedOut, ok := providerTimeoutProvider(errText, symbol); ok {
			lead = fmt.Sprintf("%s took too long to respond for %s.", timedOut, symbol)
			next = transientDownloadNextStep
		} else if ambiguous, ok := ambiguousSymbolProvider(errText, symbol); ok {
			lead = fmt.Sprintf("%s has more than one instrument for %s.", ambiguous, symbol)
			next = "Use the exact ticker with its exchange suffix (for example VOD.L), " +
				"or use another provider with --provider."
		} else {
			lead = fmt.Sprintf("the price download failed for %s.", symbol)
			next = transientDownloadNextStep
		}
	}
	saved, next := savedAndNext(name, next, removed)
	return fmt.Sprintf("Couldn't load data for backtest '%s': %s %s %s", name, lead, saved, next)
}

// invalidTickerError matches the finance service's InvalidArgument refusal
// of a request symbol outside the ticker pattern. Only the position and the
// count are taken from it; the symbol is never in it.
var invalidTickerError = regexp.MustCompile(`^symbol ([1-9][0-9]{0,5}) of ([1-9][0-9]{0,5}) isn't a valid ticker \(use 1 to 32 letters, digits, or \. \^ = _ -\)$`)

// invalidTickerPosition returns the 1-based position of the first invalid
// symbol when err is that refusal for this request: InvalidArgument, the
// exact sentence, a position within the count, and the count this create
// sent. Anything else is not shown this way.
func invalidTickerPosition(err error, sent int) (int, bool) {
	st, ok := status.FromError(err)
	if !ok || st.Code() != codes.InvalidArgument {
		return 0, false
	}
	match := invalidTickerError.FindStringSubmatch(st.Message())
	if match == nil {
		return 0, false
	}
	position, err := strconv.Atoi(match[1])
	if err != nil {
		return 0, false
	}
	total, err := strconv.Atoi(match[2])
	if err != nil {
		return 0, false
	}
	if total != sent {
		return 0, false
	}
	if position <= total {
		return position, true
	}
	return 0, false
}

// discardInvalidTickerBacktest deletes the backtest after the finance service
// refused a request symbol. The sentence names the symbol's position and the
// count, not the symbol, which failed the ticker check.
func discardInvalidTickerBacktest(ctx context.Context, backtests repository.Backtest, name, id string, position, total int) error {
	err := deleteStoredBacktest(ctx, backtests, name, id)
	removed := err == nil || errors.Is(err, pgx.ErrNoRows)
	if !removed {
		log.Warn().Err(err).Str("backtest", name).Msg("error deleting backtest after an invalid ticker")
	}
	return plainSentence(invalidTickerMessage(name, position, total, removed))
}

// invalidTickerMessage is the message for a refused request symbol.
func invalidTickerMessage(name string, position, total int, removed bool) string {
	lead := fmt.Sprintf("symbol %d of %d isn't a valid ticker. Use 1 to 32 letters, digits, or . ^ = _ -.", position, total)
	saved, next := savedAndNext(name, "Fix that symbol and run `fbull backtest create` again.", removed)
	return fmt.Sprintf("Couldn't load data for backtest '%s': %s %s %s", name, lead, saved, next)
}

// blockedDownload returns the finance service's sentence when the price
// provider blocked the download, or nil. The service uses FailedPrecondition
// only for that, and the sentence is the whole error, not wrapped in gRPC
// detail.
func blockedDownload(err error) error {
	if st, ok := status.FromError(err); ok && st.Code() == codes.FailedPrecondition {
		return errors.New(st.Message())
	}
	return nil
}

// discardBlockedBacktest deletes the backtest that the CREATING step stored,
// so retrying the same create with the other provider is not refused as a
// duplicate name. A block leaves nothing that belongs to the backtest: bars
// are stored per provider and symbol, not per backtest. Per-symbol
// STATUS_ERROR also removes the backtest (see discardSymbolDownloadError).
// When the delete works, blocked is the whole message, the finance service's
// sentence. When it does not, the name is still taken, so that sentence
// follows the step that deletes the backtest first.
func discardBlockedBacktest(ctx context.Context, backtests repository.Backtest, name, id string, blocked error) error {
	err := deleteStoredBacktest(ctx, backtests, name, id)
	removed := err == nil || errors.Is(err, pgx.ErrNoRows)
	if !removed {
		log.Warn().Err(err).Str("backtest", name).Msg("error deleting blocked backtest")
	}
	return plainSentence(blockedBacktestMessage(name, blocked, removed))
}

// blockedBacktestMessage is the finance service's sentence when the backtest
// was removed. Otherwise that sentence is the step, behind the partly-saved
// sentence that deletes the backtest first.
func blockedBacktestMessage(name string, blocked error, removed bool) string {
	if removed {
		return blocked.Error()
	}
	saved, next := savedAndNext(name, blocked.Error(), removed)
	return fmt.Sprintf("%s %s", saved, next)
}

// discardFailedBacktest deletes the backtest after a stream or connection
// error from the finance service. We can't tell which bars were stored, so
// the backtest record, its periods and its assets are removed, and a retry
// under the same name works. Bars are stored per provider and symbol, not per
// backtest, so they are kept. The returned error is the step's whole message.
func discardFailedBacktest(ctx context.Context, backtests repository.Backtest, name, id string, cause error) error {
	reason := cause.Error()
	if st, ok := status.FromError(cause); ok && st.Message() != "" {
		reason = st.Message()
	}
	reason = strings.TrimRight(strings.TrimSpace(reason), ".")
	if err := deleteStoredBacktest(ctx, backtests, name, id); err != nil && !errors.Is(err, pgx.ErrNoRows) {
		log.Warn().Err(err).Str("backtest", name).Msg("error deleting backtest after failed download")
		return plainSentence(fmt.Sprintf("Downloading prices failed: %s. The backtest %s could not be removed; "+
			"delete it with `fbull backtest delete %s` before you retry.", reason, name, name))
	}
	if reason != "" {
		runes := []rune(reason)
		runes[0] = unicode.ToLower(runes[0])
		reason = string(runes)
	}
	return plainSentence(fmt.Sprintf("Downloading prices failed: %s. Nothing was changed. Run the same create again.", reason))
}

func Ingest(ctx context.Context, msg stream.Message) error {
	command := ss.IngestCommand{}
	err := msg.ParsePayload(&command)
	if err != nil {
		return fmt.Errorf("error unmarshalling Ingest payload: %w", err)
	}

	db := msg.MustGet(stream.DBDep).(*pgxpool.Pool)
	backtests := repository.Backtest{Conn: db}
	b, backtestID, err := loadStoredBacktest(ctx, db, command.BacktestName, command.OwnerID, command.BacktestID)
	if err != nil {
		return fmt.Errorf("error getting backtest: %w", err)
	}
	ingestList, err := ingestSymbols(ctx, db, b, backtestID)
	if err != nil {
		return fmt.Errorf("error listing ingest symbols: %w", err)
	}
	// Before the engine and the bundle. The same symbols the download checked.
	if err := discardRefusedMarkets(ctx, backtests, command.BacktestName, backtestID, b.GetProvider(), b.GetProfile(), b.GetBenchmark(), memberSymbols(ingestList, b.GetBenchmark())); err != nil {
		return err
	}

	store, isStorage := msg.MustGet(stream.StorageDep).(storage.Storage)
	if !isStorage {
		return errors.New("error casting storage")
	}

	// Zipline's upload creates the object (fput_object). The session downloads
	// that object after the upload, so ingest does not write an empty one
	// first. The key is the backtest id.
	objectKey, err := ingestionKey(backtestID)
	if err != nil {
		return err
	}
	object := &storage.Object{Bucket: storage.IngestionsBucket, Name: objectKey}
	return ingestStored(ctx, msg, db, store, backtests, b, backtestID, object)
}

func ingestStored(ctx context.Context, msg stream.Message, db *pgxpool.Pool, store storage.Storage, backtests repository.Backtest, b *backtest.Backtest, backtestID string, object *storage.Object) error {
	// Opening the engine is wrapped with %v, not %w, so only the data
	// service's own gRPC status can select the broken-install copy.
	ze, err := msg.Call(ctx, dependency.GetEngineKey)
	if err != nil {
		return finishFailedIngest(ctx, store, object.Name, backtests, b.Name, backtestID, fmt.Errorf("error getting zipline engine: %v", err))
	}

	engine, isEngine := ze.(engine.Engine)
	if !isEngine {
		return finishFailedIngest(ctx, store, object.Name, backtests, b.Name, backtestID, errors.New("error casting zipline engine"))
	}

	closed, err := loadSessionCutoff(ctx, store, object.Name, backtests, b.Name, backtestID)
	if err != nil {
		return err
	}
	capped, err := backtestThroughCutoff(b, closed)
	if err != nil {
		return discardUnusableCutoff(ctx, store, object.Name, backtests, b.Name, backtestID, err)
	}

	notices, err := engine.Ingest(ctx, capped, object)
	if err != nil {
		if refused := ingestMissingSessions(ctx, engine, db, store, object.Name, backtests, b, backtestID, err); refused != nil {
			return refused
		}
		return finishFailedIngest(ctx, store, object.Name, backtests, b.Name, backtestID, err)
	}
	if len(notices) > 0 {
		// The backtest is kept. The notice rides on the completed INGESTING
		// step, so the CLI prints it.
		return &stream.Notice{Lines: notices}
	}
	return nil
}
