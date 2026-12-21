package finance

import (
	"context"
	"errors"
	"fmt"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/resolverobservation"
	"github.com/lhjnilsson/foreverbull/internal/securitymaster"
	"github.com/lhjnilsson/foreverbull/internal/startup"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/api"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/openfigi"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/stream/dependency"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/marketdata"
	"github.com/lhjnilsson/foreverbull/pkg/finance/internal/suppliers/trading"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/finance/service"
	"go.uber.org/fx"
	"golang.org/x/time/rate"
	"google.golang.org/grpc"
)

const StreamName = "finance"

type Subscriber stream.Subscriber

var Module = fx.Options( //nolint: gochecknoglobals
	fx.Provide(
		func(conn *pgxpool.Pool) (supplier.Marketdata, securitymaster.ISINMapper, error) {
			// Search, GetAsset, and GetIndex stay on Yahoo. Bar download picks the backtest provider.
			// Equities are accepted only after OpenFIGI resolves one US share class.
			marketData, err := marketdata.NewYahooClient()
			if err != nil {
				return nil, nil, fmt.Errorf("failed to create Yahoo client: %w", err)
			}
			key := environment.GetOpenFIGIAPIKey()
			// OpenFIGI allows 25 mapping requests a minute without a key
			// and 250 with one. Each batch waits for one turn. The job
			// cap is the client's batch size, 10 or 100.
			interval := time.Minute / 25
			if key != "" {
				interval = 6 * time.Second / 25
			}
			client, err := openfigi.NewClient(openfigi.ClientOptions{
				APIKey: key,
				Pace:   rate.NewLimiter(rate.Every(interval), 1),
			})
			if err != nil {
				return nil, nil, fmt.Errorf("failed to create OpenFIGI client: %w", err)
			}
			resolver := openfigi.NewResolver(client, openfigi.PG{Conn: conn})
			resolver.UseManual(manualPins{conn: conn})
			securitymaster.SetExchangePlacer(exchangePlacer{client: client, conn: conn})
			securitymaster.SetMapper(figiMapper{resolver: resolver, conn: conn, batch: client.BatchSize()})
			yahoo, ok := marketData.(*marketdata.YahooClient)
			if !ok {
				return nil, nil, fmt.Errorf("yahoo client is %T", marketData)
			}
			yahoo.UseOpenFIGI(resolver)
			SetIdentityScreen(openfigi.NewScreen(resolver, yahooQuotes{client: yahoo}))
			return marketData, figiMapper{resolver: resolver, conn: conn, batch: client.BatchSize()}, nil
		},
		func(conn *pgxpool.Pool) (supplier.Registry, error) {
			reg, err := trading.NewRegistry(
				environment.GetTradingProfilesFile(),
				environment.GetTradingEnabled(),
				trading.RegistryOptions{
					Directory:    newSymbolDirectory(conn),
					ListingsFile: environment.GetTradingListingsFile(),
				},
			)
			if err != nil {
				return nil, fmt.Errorf("failed to load trading profiles: %w", err)
			}
			return reg, nil
		},
		func(conn *pgxpool.Pool, marketData supplier.Marketdata, eventStream stream.Stream) (Subscriber, error) {
			dc := stream.NewDependencyContainer()
			dc.AddSingleton(stream.DBDep, conn)
			dc.AddSingleton(dependency.MarketDataDep, marketData)
			// No process-wide trading client. Deployments resolve a profile name.
			var tradingClient supplier.Trading
			dc.AddSingleton(dependency.TradingDep, tradingClient)
			sub, err := eventStream.NewSubscriber(StreamName, dc)
			if err != nil {
				return nil, fmt.Errorf("failed to create subscriber: %w", err)
			}
			return sub, nil
		},
	),
	fx.Invoke(
		func(s *grpc.Server, pgx *pgxpool.Pool, eventStream stream.Stream, md supplier.Marketdata) error {
			marketdataServer := api.NewMarketdataServer(pgx, md)
			servicePb.RegisterMarketdataServer(s, marketdataServer)
			tradingServer := api.NewTradingServer(pgx, eventStream, nil)
			servicePb.RegisterTradingServicerServer(s, tradingServer)
			return nil
		},
		func(lc fx.Lifecycle, conn *pgxpool.Pool, mapper securitymaster.ISINMapper, shutdown fx.Shutdowner) error {
			if mapper == nil {
				return errors.New("isin mapper is missing")
			}
			// Canceled on stop so a startup-step retry does not outlive the process.
			stepCtx, stopSteps := context.WithCancel(context.Background())
			lc.Append(fx.Hook{OnStop: func(context.Context) error {
				stopSteps()
				startup.Wait()
				return nil
			}})
			if err := repository.CreateTables(stepCtx, conn); err != nil {
				return err
			}
			// Paper trading and the strategy clock read trading_calendar_date.
			// A fresh database has no sessions until this load.
			if err := repository.LoadXNYSCalendar(stepCtx, conn); err != nil {
				return fmt.Errorf("load XNYS trading calendar: %w", err)
			}
			var cancel context.CancelFunc
			var pass sync.WaitGroup
			lc.Append(fx.Hook{
				OnStart: func(context.Context) error {
					// After gRPC is listening. The pass must not hold the
					// 120s startup probe. A bad key asks fx to stop; it does
					// not call os.Exit from this goroutine.
					exitProcess = func(int) {
						go func() { _ = shutdown.Shutdown() }()
					}
					ctx, cancelCtx := context.WithCancel(context.Background())
					cancel = cancelCtx
					pass.Add(1)
					go func() {
						defer pass.Done()
						defer func() {
							if rec := recover(); rec != nil {
								log.Printf("security master: %v", rec)
							}
						}()
						runSecurityMaster(ctx, conn, mapper)
					}()
					return nil
				},
				OnStop: func(context.Context) error {
					if cancel != nil {
						cancel()
					}
					pass.Wait()
					return nil
				},
			})
			return nil
		},
		func(lc fx.Lifecycle, sub Subscriber) error {
			lc.Append(fx.Hook{
				OnStart: func(_ context.Context) error {
					err := sub.Subscribe("marketdata", "ingest", command.Ingest)
					if err != nil {
						return fmt.Errorf("failed to subscribe to ingest command: %w", err)
					}
					err = sub.Subscribe("trading", "run", command.SessionRun)
					if err != nil {
						return fmt.Errorf("failed to subscribe to run command: %w", err)
					}
					return nil
				},
				OnStop: func(_ context.Context) error {
					return sub.Unsubscribe()
				},
			})
			return nil
		},
		// The first prune stops the broker. A later prune logs the error
		// and tries again the next hour. A read already ignores a row
		// that is 30 days old or older.
		func(lc fx.Lifecycle, conn *pgxpool.Pool, shutdowner fx.Shutdowner) {
			pruner := resolverobservation.NewPruner(conn)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			lc.Append(fx.Hook{
				OnStart: func(context.Context) error {
					go func() {
						defer close(done)
						if err := pruner.Run(ctx); err != nil {
							log.Printf("stopping the broker: resolver observations can't be pruned: %v", err)
							if err := shutdowner.Shutdown(fx.ExitCode(1)); err != nil {
								log.Printf("error stopping the broker: %v", err)
							}
						}
					}()
					return nil
				},
				OnStop: func(stopCtx context.Context) error {
					cancel()
					select {
					case <-done:
						return nil
					case <-stopCtx.Done():
						return fmt.Errorf("error stopping the resolver observation pruner: %w", stopCtx.Err())
					}
				},
			})
		},
	),
)

// passDeadline bounds one startup mapping. A later start retries what is left.
const passDeadline = 15 * time.Minute

// exitProcess stops the broker on a bad OpenFIGI key. The process start
// points it at fx.Shutdowner. Tests replace it.
var exitProcess = func(int) {}

func runSecurityMaster(ctx context.Context, conn *pgxpool.Pool, mapper securitymaster.ISINMapper) {
	ctx, cancel := context.WithTimeout(ctx, passDeadline)
	defer cancel()
	report, err := securitymaster.MapISINs(ctx, conn, mapper)
	if text := report.Text(); text != "" {
		log.Printf("security master: %s", text)
	}
	if errors.Is(err, securitymaster.ErrKeyRejected) {
		log.Printf("security master: %s", err)
		exitProcess(1)
	}
	if err != nil {
		log.Printf("security master: %s", err)
	}
}

// exchangePlacer asks OpenFIGI, with no exchCode filter, where an ISIN is listed.
type exchangePlacer struct {
	client *openfigi.Client
	conn   *pgxpool.Pool
}

func (p exchangePlacer) Place(ctx context.Context, isin string) (securitymaster.ExchangePlace, error) {
	rows, err := p.client.MapISINMarkets(ctx, isin)
	return p.placeRows(ctx, rows, err)
}

// PlaceMany posts ISINs in OpenFIGI-sized requests. A batch that cannot
// place an ISIN is not followed by another request: the caller stops at
// the first failure, in the order it asked.
func (p exchangePlacer) PlaceMany(ctx context.Context, isins []string) ([]securitymaster.Placed, error) {
	if p.client == nil {
		return nil, errors.New("openfigi client is not configured")
	}
	if len(isins) == 0 {
		return nil, errors.New("openfigi mapping has no jobs")
	}
	size := p.client.BatchSize()
	out := make([]securitymaster.Placed, 0, len(isins))
	for start := 0; start < len(isins); start += size {
		end := start + size
		if end > len(isins) {
			end = len(isins)
		}
		hits, err := p.client.MapISINsMarkets(ctx, isins[start:end])
		if err != nil {
			return nil, err
		}
		if len(hits) != end-start {
			return nil, errors.New("openfigi mapping returned no result")
		}
		failed := false
		for _, hit := range hits {
			place, placeErr := p.placeRows(ctx, hit.Rows, hit.Err)
			out = append(out, securitymaster.Placed{ISIN: hit.ISIN, Place: place, Err: placeErr})
			if placeErr != nil {
				failed = true
			}
		}
		if failed {
			return out, nil
		}
	}
	return out, nil
}

func (p exchangePlacer) placeRows(ctx context.Context, rows []openfigi.Row, err error) (securitymaster.ExchangePlace, error) {
	if errors.Is(err, openfigi.ErrNoMatch) {
		return securitymaster.ExchangePlace{}, securitymaster.ErrUnmatched
	}
	if errors.Is(err, openfigi.ErrUnreachable) || errors.Is(err, openfigi.ErrRateLimited) {
		return securitymaster.ExchangePlace{}, securitymaster.ErrUnreachable
	}
	if err != nil {
		return securitymaster.ExchangePlace{}, err
	}
	codes := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.ExchCode != "" {
			codes = append(codes, row.ExchCode)
		}
	}
	if len(codes) == 0 {
		return securitymaster.ExchangePlace{}, securitymaster.ErrNoExchange
	}
	var query postgres.Query
	if p.conn != nil {
		query = p.conn
	}
	return securitymaster.PlaceExchCodes(ctx, query, codes)
}

// figiMapper is the migration's ISIN to share-class FIGI pass.
type figiMapper struct {
	resolver *openfigi.Resolver
	conn     *pgxpool.Pool
	batch    int
}

func (m figiMapper) MapBatch(ctx context.Context, isins []string) ([]securitymaster.BatchHit, error) {
	size := m.batch
	if size < 1 {
		size = 10
	}
	var out []securitymaster.BatchHit
	for start := 0; start < len(isins); start += size {
		end := start + size
		if end > len(isins) {
			end = len(isins)
		}
		got := m.resolver.ResolveISINs(ctx, isins[start:end])
		stop := false
		for i, one := range got {
			hit, err := m.hit(ctx, isins[start+i], one.ID, one.Err)
			out = append(out, securitymaster.BatchHit{ISIN: isins[start+i], Hit: hit, Err: err})
			if err != nil && !errors.Is(err, securitymaster.ErrUnmatched) && !errors.Is(err, securitymaster.ErrAmbiguous) && !errors.Is(err, securitymaster.ErrKeyRejected) {
				stop = true
			}
			if errors.Is(err, securitymaster.ErrKeyRejected) {
				return out, err
			}
		}
		if stop {
			break
		}
	}
	return out, nil
}

func (m figiMapper) MapISIN(ctx context.Context, isin string) (securitymaster.ISINHit, error) {
	got := m.resolver.ResolveISINs(ctx, []string{isin})
	if len(got) != 1 {
		return securitymaster.ISINHit{}, errors.New("openfigi lookup returned no result")
	}
	return m.hit(ctx, isin, got[0].ID, got[0].Err)
}

func (m figiMapper) hit(ctx context.Context, isin string, id openfigi.Identity, err error) (securitymaster.ISINHit, error) {
	if errors.Is(err, openfigi.ErrNoMatch) {
		return securitymaster.ISINHit{}, securitymaster.ErrUnmatched
	}
	if errors.Is(err, openfigi.ErrAmbiguous) {
		return securitymaster.ISINHit{}, securitymaster.ErrAmbiguous
	}
	if errors.Is(err, openfigi.ErrKeyRejected) {
		return securitymaster.ISINHit{}, securitymaster.ErrKeyRejected
	}
	if err != nil {
		return securitymaster.ISINHit{}, err
	}
	key := openfigi.RequestKey(openfigi.Job{IDType: "ID_ISIN", IDValue: isin, ExchCode: "US"})
	var obsID int64
	err = m.conn.QueryRow(ctx, `
		SELECT id FROM resolver_observation
		 WHERE resolver = $1 AND request_key = $2 AND status = 'ok'
		 ORDER BY fetched_at DESC LIMIT 1`, openfigi.ResolverName, key).Scan(&obsID)
	if err != nil {
		return securitymaster.ISINHit{}, fmt.Errorf("%s: observation: %w", isin, err)
	}
	return securitymaster.ISINHit{
		ShareClassFIGI: id.ShareClassFIGI,
		CompositeFIGI:  id.CompositeFIGI,
		ObservationID:  &obsID,
	}, nil
}

// symbolDirectory reads instrument and asset_symbol. Ticker is not identity.
// Zero or several ISINs are returned to the wrapper; they are not dropped.
type symbolDirectory struct {
	conn *pgxpool.Pool
}

func newSymbolDirectory(conn *pgxpool.Pool) trading.Directory {
	return symbolDirectory{conn: conn}
}

func (d symbolDirectory) Resolve(ctx context.Context, symbol string, at time.Time) ([]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	symbol = strings.TrimSpace(symbol)
	if symbol == "" || d.conn == nil {
		return nil, nil
	}

	year, month, day := at.Date()
	at = time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	rows, err := d.conn.Query(ctx, `
		SELECT DISTINCT i.isin
		  FROM asset_symbol s
		  JOIN instrument i ON i.isin = s.isin
		 WHERE s.symbol = $1
		   AND s.from_date <= $2::date
		   AND (s.to_date IS NULL OR $2::date < s.to_date)
		 ORDER BY i.isin`,
		symbol, at.Format("2006-01-02"))
	if err != nil {
		return nil, fmt.Errorf("resolve symbol: %w", err)
	}
	defer rows.Close()

	var out []string
	seen := make(map[string]struct{})
	for rows.Next() {
		var isin string
		if err := rows.Scan(&isin); err != nil {
			return nil, fmt.Errorf("resolve symbol: %w", err)
		}
		isin = strings.ToUpper(strings.TrimSpace(isin))
		if isin == "" {
			continue
		}
		if _, ok := seen[isin]; ok {
			continue
		}
		seen[isin] = struct{}{}
		out = append(out, isin)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("resolve symbol: %w", err)
	}
	return out, nil
}
