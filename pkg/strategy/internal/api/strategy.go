package api

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/finance/supplier"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy/service"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/stream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// DeploymentRunner starts and stops in-process schedule loops.
type DeploymentRunner interface {
	Add(ctx context.Context, d *pb.Deployment) error
	Remove(ctx context.Context, deploymentID string) error
}

// StrategyServer implements lifecycle RPCs.
type StrategyServer struct {
	servicePb.UnimplementedStrategyServicerServer

	pgx      *pgxpool.Pool
	launcher stream.ExperimentLauncher
	runner   DeploymentRunner
	profiles supplier.Registry
}

func NewStrategyServer(pgx *pgxpool.Pool, launcher stream.ExperimentLauncher, runner DeploymentRunner) *StrategyServer {
	return &StrategyServer{
		pgx:      pgx,
		launcher: launcher,
		runner:   runner,
	}
}

// WithProfiles resolves Deployment.backend to a trading client.
// Paper PlaceOrder still requires TRADING_ENABLED and a known profile name.
func (s *StrategyServer) WithProfiles(profiles supplier.Registry) *StrategyServer {
	s.profiles = profiles
	return s
}

func (s *StrategyServer) ListStrategies(ctx context.Context, _ *servicePb.ListStrategiesRequest) (*servicePb.ListStrategiesResponse, error) {
	if s.pgx == nil {
		return nil, status.Error(codes.Internal, "strategy storage is not configured")
	}
	if environment.GetAuthEnabled() {
		return s.listStrategiesAuthed(ctx)
	}

	strategies := repository.Strategy{Conn: s.pgx}
	list, err := strategies.List(ctx)
	if err != nil {
		return nil, status.Errorf(codes.Internal, "list strategies: %v", err)
	}

	return &servicePb.ListStrategiesResponse{Strategies: list}, nil
}

func (s *StrategyServer) GetStrategy(ctx context.Context, req *servicePb.GetStrategyRequest) (*servicePb.GetStrategyResponse, error) {
	if s.pgx == nil {
		return nil, status.Error(codes.Internal, "strategy storage is not configured")
	}
	if environment.GetAuthEnabled() {
		return s.getStrategyAuthed(ctx, req)
	}

	strategies := repository.Strategy{Conn: s.pgx}
	found, err := strategies.Get(ctx, req.GetName())
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Errorf(codes.NotFound, "strategy %q not found", req.GetName())
		}
		return nil, status.Errorf(codes.Internal, "get strategy: %v", err)
	}

	return &servicePb.GetStrategyResponse{Strategy: found}, nil
}

func (s *StrategyServer) DeleteStrategy(ctx context.Context, req *servicePb.DeleteStrategyRequest) (*servicePb.DeleteStrategyResponse, error) {
	if !environment.GetAuthEnabled() {
		return s.UnimplementedStrategyServicerServer.DeleteStrategy(ctx, req)
	}
	return s.deleteStrategyAuthed(ctx, req)
}

func (s *StrategyServer) CreateStrategy(ctx context.Context, req *servicePb.CreateStrategyRequest) (*servicePb.CreateStrategyResponse, error) {
	if s.pgx == nil {
		return nil, status.Error(codes.Internal, "strategy storage is not configured")
	}
	name, sentence := strategyCreateText(req.GetName())
	if sentence != "" {
		return nil, status.Error(codes.InvalidArgument, sentence)
	}
	description := optionalDescription(req.Description)
	if environment.GetAuthEnabled() {
		return s.createStrategyAuthed(ctx, name, description)
	}

	strategies := repository.Strategy{Conn: s.pgx}
	item, err := strategies.Create(ctx, name, description)
	if err != nil {
		return nil, mapStrategyCreate(name, err)
	}
	if item == nil {
		return nil, status.Error(codes.Internal, "create strategy returned nothing")
	}
	return &servicePb.CreateStrategyResponse{Strategy: item}, nil
}

func mapStrategyCreate(name string, err error) error {
	if isUniqueViolation(err) {
		return status.Error(codes.AlreadyExists, usercopy.StrategyAlreadyExists(name))
	}
	return status.Errorf(codes.Internal, "create strategy: %v", err)
}

func (s *StrategyServer) CreateVersion(ctx context.Context, req *servicePb.CreateVersionRequest) (*servicePb.CreateVersionResponse, error) {
	if s.pgx == nil {
		return nil, status.Error(codes.Internal, "strategy storage is not configured")
	}
	name, sentence := versionStrategyText(req.GetStrategyName())
	if sentence != "" {
		return nil, status.Error(codes.InvalidArgument, sentence)
	}
	image, sentence := versionImageText(name, req.GetServiceImage())
	if sentence != "" {
		return nil, status.Error(codes.InvalidArgument, sentence)
	}
	if environment.GetAuthEnabled() {
		return s.createVersionAuthed(ctx, req, name, image)
	}

	strategies := repository.Strategy{Conn: s.pgx}
	if _, err := strategies.Get(ctx, name); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, status.Error(codes.NotFound, usercopy.VersionStrategyMissing(name))
		}
		return nil, status.Errorf(codes.Internal, "get strategy: %v", err)
	}
	if err := s.requireServiceImage(ctx, name, image); err != nil {
		return nil, err
	}

	versions := repository.Version{Conn: s.pgx}
	version, err := versions.Create(ctx, name, image, req.GetParameters())
	if err != nil {
		return nil, mapVersionCreate(name, image, err)
	}
	if version == nil {
		return nil, status.Error(codes.Internal, "create version returned nothing")
	}
	return &servicePb.CreateVersionResponse{Version: version}, nil
}

func (s *StrategyServer) requireServiceImage(ctx context.Context, name, image string) error {
	var found string
	err := s.pgx.QueryRow(ctx, `SELECT image FROM service WHERE image=$1`, image).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return status.Error(codes.FailedPrecondition, usercopy.VersionImageMissing(name, image))
	}
	if err != nil {
		return status.Errorf(codes.Internal, "get service: %v", err)
	}
	return nil
}

const (
	// Names Postgres assigns on strategy_version. A foreign-key failure is
	// one of these, so a deleted strategy is not reported as a missing image.
	versionStrategyIDFK        = "strategy_version_strategy_id_fkey"
	versionStrategyIDNotNull   = "strategy_version_strategy_id_not_null"
	versionServiceImageFK      = "strategy_version_service_image_fkey"
	versionServiceIDFK         = "strategy_version_service_id_fkey"
	versionServiceImageNotNull = "strategy_version_service_image_not_null"
	versionServiceIDNotNull    = "strategy_version_service_id_not_null"
	versionStrategyRevKey      = "strategy_version_strategy_id_rev_key"
)

func mapVersionCreate(name, image string, err error) error {
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) {
		return status.Errorf(codes.Internal, "create version: %v", err)
	}
	switch pgErr.ConstraintName {
	case versionStrategyIDFK, versionStrategyIDNotNull:
		return status.Error(codes.NotFound, usercopy.VersionStrategyMissing(name))
	case versionServiceImageFK, versionServiceIDFK, versionServiceImageNotNull, versionServiceIDNotNull:
		return status.Error(codes.FailedPrecondition, usercopy.VersionImageMissing(name, image))
	case versionStrategyRevKey:
		return status.Error(codes.AlreadyExists, usercopy.VersionRevConflict(name, image))
	}
	// A NOT NULL failure names the column and leaves ConstraintName empty,
	// including on Postgres 19. The name lookup inserts a null strategy id
	// when the strategy is deleted before the insert.
	if pgErr.Code == "23502" {
		switch pgErr.ColumnName {
		case "strategy_id":
			return status.Error(codes.NotFound, usercopy.VersionStrategyMissing(name))
		case "service_image", "service_id":
			return status.Error(codes.FailedPrecondition, usercopy.VersionImageMissing(name, image))
		}
	}
	return status.Errorf(codes.Internal, "create version: %v", err)
}
