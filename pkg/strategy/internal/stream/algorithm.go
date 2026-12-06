package stream

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	servicepb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
	"github.com/rs/zerolog/log"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// InterviewedAlgorithm is the algorithm stored on the service the version
// runs, the same column the HTTP execution start reads. image is that
// service's image. versionID selects the service by id while authentication
// is on, because an image is then not unique. strategy names the command
// when the service has no algorithm. A service with no algorithm, or one
// with no functions, is refused: the run would stop on the first bar.
func InterviewedAlgorithm(ctx context.Context, db postgres.Query, image, versionID, strategy string) (*servicepb.Algorithm, error) {
	if db == nil {
		return nil, status.Error(codes.Internal, "strategy storage is not configured")
	}
	raw, err := readAlgorithm(ctx, db, image, versionID)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, status.Error(codes.FailedPrecondition, usercopy.ExperimentAlgorithmMissing(image, strategy))
	}
	var algorithm servicepb.Algorithm
	if err := json.Unmarshal(raw, &algorithm); err != nil {
		log.Error().Err(err).Str("image", image).Msg("error decoding the service algorithm")
		return nil, status.Error(codes.Internal, "could not read the service")
	}
	if !interviewed(&algorithm) {
		return nil, status.Error(codes.FailedPrecondition, usercopy.ExperimentAlgorithmMissing(image, strategy))
	}
	return &algorithm, nil
}

func readAlgorithm(ctx context.Context, db postgres.Query, image, versionID string) ([]byte, error) {
	var raw []byte
	var err error
	if environment.GetAuthEnabled() {
		if versionID == "" {
			return nil, status.Error(codes.Internal, "could not read the service")
		}
		err = db.QueryRow(ctx, `
			SELECT service.algorithm
			FROM strategy_version
			JOIN service ON service.id = strategy_version.service_id
			WHERE strategy_version.id = $1`, versionID).Scan(&raw)
	} else {
		err = db.QueryRow(ctx, `SELECT algorithm FROM service WHERE image=$1`, image).Scan(&raw)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, status.Errorf(codes.FailedPrecondition, "service image %q not found", image)
	}
	if err != nil {
		log.Error().Err(err).Str("image", image).Msg("error reading the service algorithm")
		return nil, status.Error(codes.Internal, "could not read the service")
	}
	return raw, nil
}

func interviewed(algorithm *servicepb.Algorithm) bool {
	return algorithm != nil && len(algorithm.GetFunctions()) > 0
}
