package backtest

import (
	"context"
	"fmt"
	"net/http"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/startup"
	"github.com/lhjnilsson/foreverbull/internal/storage"
	"github.com/lhjnilsson/foreverbull/internal/stream"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/engine"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/api"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/backtest"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/command"
	"github.com/lhjnilsson/foreverbull/pkg/backtest/internal/stream/dependency"
	financeapi "github.com/lhjnilsson/foreverbull/pkg/finance/api"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/backtest/service"
	"go.uber.org/fx"
	"google.golang.org/grpc"
)

const StreamName = "backtest"

type (
	Subscriber          stream.Subscriber
	DependencyContainer stream.DependencyContainer
)

var Module = fx.Options( //nolint: gochecknoglobals
	fx.Provide(
		func(conn *pgxpool.Pool, st storage.Storage, ce container.Engine, eventStream stream.Stream) (Subscriber, DependencyContainer, error) {
			dc := stream.NewDependencyContainer()
			dc.AddSingleton(stream.DBDep, conn)
			dc.AddSingleton(stream.StorageDep, st)
			dc.AddSingleton(stream.ContainerEngineDep, ce)

			sub, err := eventStream.NewSubscriber(StreamName, dc)
			if err != nil {
				return nil, nil, fmt.Errorf("failed to create subscriber: %w", err)
			}
			return sub, dc, nil
		},
		func(ce container.Engine, conn *pgxpool.Pool) engine.Engine {
			return backtest.NewLazyEngine(ce, conn)
		},
		func(pgx *pgxpool.Pool, eventStream stream.Stream, st storage.Storage) *api.BacktestServer {
			var results api.ResultReader
			if reader, ok := st.(api.ResultReader); ok {
				results = reader
			}
			return api.NewBacktestServer(pgx, eventStream, results)
		},
	),
	fx.Invoke(
		func(g *grpc.Server, backtestServer *api.BacktestServer) error {
			servicePb.RegisterBacktestServicerServer(g, backtestServer)
			return nil
		},
		registerBacktestHTTP,
		func(lc fx.Lifecycle, conn *pgxpool.Pool) error {
			// Canceled on stop so a startup-step retry does not outlive the process.
			ctx, cancel := context.WithCancel(context.Background())
			lc.Append(fx.Hook{OnStop: func(context.Context) error {
				cancel()
				startup.Wait()
				return nil
			}})
			if err := repository.CreateTables(ctx, conn); err != nil {
				return err
			}
			sweepCtx, cancelSweep := context.WithTimeout(context.Background(), repository.ExecutionSweepTimeout)
			defer cancelSweep()
			return repository.RecoverInterruptedExecutions(sweepCtx, conn)
		},
		func(lc fx.Lifecycle, sub Subscriber, backtestEngine engine.Engine, dependencies DependencyContainer) error {
			lc.Append(fx.Hook{
				OnStart: func(_ context.Context) error {
					returnEngine := func(ctx context.Context, msg stream.Message) (interface{}, error) {
						if lazy, ok := backtestEngine.(*backtest.LazyEngine); ok {
							if err := lazy.Init(ctx); err != nil {
								return nil, fmt.Errorf("failed to initialize zipline engine: %w", err)
							}
						}
						return backtestEngine, nil
					}
					mdclient, err := financeapi.NewMarketdataClient()
					if err != nil {
						return fmt.Errorf("error creating marketdata client: %w", err)
					}
					dependencies.AddMethod(dependency.GetEngineKey, returnEngine)
					dependencies.AddSingleton(dependency.GetETFScraper, dependency.NewETFScaper())
					dependencies.AddSingleton(dependency.GetMarketdataClient, mdclient)

					err = sub.Subscribe("ingest", "ingest", command.Ingest)
					if err != nil {
						return fmt.Errorf("error subscribing to backtest.ingest: %w", err)
					}
					err = sub.Subscribe("session", "run", command.SessionRun)
					if err != nil {
						return fmt.Errorf("error subscribing to backtest.session.run: %w", err)
					}
					err = sub.Subscribe("create", "from_etf", command.CreateBacktestFromETF)
					if err != nil {
						return fmt.Errorf("error subscribing to backtest.create.from_etf: %w", err)
					}
					err = sub.Subscribe("create", "from_backtest", command.CreateBacktestFromBacktest)
					if err != nil {
						return fmt.Errorf("error subscribing to backtest.create.from_backtest: %w", err)
					}
					err = sub.Subscribe("download", "download", command.DownloadFinancialData)
					if err != nil {
						return fmt.Errorf("error subscribing to backtest.download: %w", err)
					}
					return nil
				},
				OnStop: func(_ context.Context) error {
					return sub.Unsubscribe()
				},
			})
			return nil
		},
	),
)

type backtestHTTPParams struct {
	fx.In

	Mux    *http.ServeMux `optional:"true"`
	Server *api.BacktestServer
}

// registerBacktestHTTP mounts routes when the HTTP mux is in the process.
// Module tests that do not provide the mux keep gRPC and do not listen on HTTP_PORT.
func registerBacktestHTTP(p backtestHTTPParams) {
	if p.Mux == nil || p.Server == nil {
		return
	}
	api.RegisterHTTP(p.Mux, p.Server)
}
