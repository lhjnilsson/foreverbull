package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
	internal_pb "github.com/lhjnilsson/foreverbull/pkg/pb"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy"
	"google.golang.org/protobuf/types/known/structpb"
)

// MigrateVersionAlgorithm adds strategy_version.algorithm.
// A null value means the version still reads the service's current algorithm.
// A check that replaces that algorithm copies it here first. Calling this twice is safe.
func MigrateVersionAlgorithm(ctx context.Context, conn postgres.Query) error {
	_, err := conn.Exec(ctx, `ALTER TABLE strategy_version ADD COLUMN IF NOT EXISTS algorithm jsonb`)
	if err != nil {
		return fmt.Errorf("strategy_version: algorithm: %w", err)
	}
	return nil
}

// MigrateVersionImageDigest adds strategy_version.image_digest and, when
// the service table is already there, service.image_digest. Null means the
// row still uses the service's current digest, or the tag when that is
// also null. Calling this twice is safe. A broker that creates strategy
// tables before service tables skips the service column; the service
// migration adds it.
func MigrateVersionImageDigest(ctx context.Context, conn postgres.Query) error {
	_, err := conn.Exec(ctx, `ALTER TABLE strategy_version ADD COLUMN IF NOT EXISTS image_digest text`)
	if err != nil {
		return fmt.Errorf("strategy_version: image_digest: %w", err)
	}
	var serviceExists bool
	err = conn.QueryRow(ctx, `SELECT to_regclass('service') IS NOT NULL`).Scan(&serviceExists)
	if err != nil {
		return fmt.Errorf("service: image_digest: %w", err)
	}
	if !serviceExists {
		return nil
	}
	_, err = conn.Exec(ctx, `ALTER TABLE service ADD COLUMN IF NOT EXISTS image_digest text`)
	if err != nil {
		return fmt.Errorf("service: image_digest: %w", err)
	}
	return nil
}

const VersionTable = `
CREATE TABLE IF NOT EXISTS strategy_version (
	id text PRIMARY KEY DEFAULT uuid_generate_v4(),
	strategy_id text NOT NULL REFERENCES strategy(id) ON DELETE CASCADE,
	rev int NOT NULL,
	service_image text NOT NULL REFERENCES service(image),
	parameters jsonb,
	algorithm jsonb,
	image_digest text,
	created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
	UNIQUE (strategy_id, rev)
);
`

type Version struct {
	Conn postgres.Query
}

func (db *Version) Create(ctx context.Context, strategyName, serviceImage string, parameters *structpb.Struct) (*pb.Version, error) {
	if environment.GetAuthEnabled() {
		return nil, fmt.Errorf("create version by name is refused while AUTH_ENABLED=true")
	}
	params, err := parametersToJSON(parameters)
	if err != nil {
		return nil, err
	}

	var id string
	err = db.Conn.QueryRow(ctx,
		`INSERT INTO strategy_version (strategy_id, rev, service_image, parameters)
		VALUES (
			(SELECT id FROM strategy WHERE name=$1),
			(SELECT COALESCE(MAX(rev), 0) + 1 FROM strategy_version v
				JOIN strategy s ON v.strategy_id = s.id WHERE s.name=$1),
			$2, $3
		) RETURNING id`,
		strategyName, serviceImage, params,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("failed to create strategy version: %w", err)
	}

	return db.Get(ctx, id)
}

// CreateForIDs inserts the next revision of one strategy against one service.
// Auth-on calls this: strategy names are not unique, and strategy_version.service_id
// is required. The name-based Create is refused in that mode.
func (db *Version) CreateForIDs(ctx context.Context, strategyID, serviceID, serviceImage string, parameters *structpb.Struct) (*pb.Version, error) {
	if !environment.GetAuthEnabled() {
		return nil, fmt.Errorf("create version by id is refused while AUTH_ENABLED=false")
	}
	if strategyID == "" {
		return nil, errors.New("strategy id is empty")
	}
	if serviceID == "" {
		return nil, errors.New("service id is empty")
	}
	image := strings.TrimSpace(serviceImage)
	if image == "" {
		return nil, errors.New("service image is empty")
	}
	params, err := parametersToJSON(parameters)
	if err != nil {
		return nil, err
	}

	var id string
	err = db.Conn.QueryRow(ctx, `
		INSERT INTO strategy_version (strategy_id, rev, service_image, service_id, parameters)
		VALUES (
			$1,
			(SELECT COALESCE(MAX(rev), 0) + 1 FROM strategy_version WHERE strategy_id = $1),
			$2, $3, $4
		) RETURNING id`,
		strategyID, image, serviceID, params,
	).Scan(&id)
	if err != nil {
		return nil, fmt.Errorf("failed to create strategy version: %w", err)
	}

	return db.Get(ctx, id)
}

func (db *Version) Get(ctx context.Context, id string) (*pb.Version, error) {
	v, err := db.scanOne(ctx, versionSelect+` WHERE v.id=$1`, id)
	if err != nil {
		return nil, fmt.Errorf("failed to get strategy version: %w", err)
	}

	return v, nil
}

func (db *Version) GetByStrategyIDAndRev(ctx context.Context, strategyID string, rev int32) (*pb.Version, error) {
	v, err := db.scanOne(ctx, versionSelect+` WHERE v.strategy_id=$1 AND v.rev=$2`, strategyID, rev)
	if err != nil {
		return nil, fmt.Errorf("failed to get strategy version: %w", err)
	}
	return v, nil
}

func (db *Version) GetByStrategyAndRev(ctx context.Context, strategyName string, rev int32) (*pb.Version, error) {
	v, err := db.scanOne(ctx, versionSelect+` WHERE s.name=$1 AND v.rev=$2`, strategyName, rev)
	if err != nil {
		return nil, fmt.Errorf("failed to get strategy version: %w", err)
	}

	return v, nil
}

func (db *Version) ListByStrategy(ctx context.Context, strategyName string) ([]*pb.Version, error) {
	rows, err := db.Conn.Query(ctx, versionSelect+` WHERE s.name=$1 ORDER BY v.rev ASC`, strategyName)
	if err != nil {
		return nil, fmt.Errorf("failed to list strategy versions: %w", err)
	}
	defer rows.Close()

	return parseVersionRows(rows)
}

const versionSelect = `
SELECT v.id, v.strategy_id, s.name, v.rev, v.service_image, v.parameters, v.created_at
FROM strategy_version v
JOIN strategy s ON v.strategy_id = s.id`

func (db *Version) scanOne(ctx context.Context, query string, args ...interface{}) (*pb.Version, error) {
	v := pb.Version{}
	var params []byte
	var createdAt time.Time

	err := db.Conn.QueryRow(ctx, query, args...).Scan(
		&v.Id, &v.StrategyId, &v.StrategyName, &v.Rev, &v.ServiceImage, &params, &createdAt,
	)
	if err != nil {
		return nil, err
	}

	v.Parameters, err = parametersFromJSON(params)
	if err != nil {
		return nil, err
	}

	v.CreatedAt = internal_pb.TimeToProtoTimestamp(createdAt)

	return &v, nil
}

func parseVersionRows(rows pgx.Rows) ([]*pb.Version, error) {
	versions := []*pb.Version{}

	for rows.Next() {
		v := pb.Version{}
		var params []byte
		var createdAt time.Time

		err := rows.Scan(
			&v.Id, &v.StrategyId, &v.StrategyName, &v.Rev, &v.ServiceImage, &params, &createdAt,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to scan strategy version: %w", err)
		}

		v.Parameters, err = parametersFromJSON(params)
		if err != nil {
			return nil, err
		}

		v.CreatedAt = internal_pb.TimeToProtoTimestamp(createdAt)
		versions = append(versions, &v)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("failed to read strategy versions: %w", err)
	}

	return versions, nil
}

func parametersToJSON(s *structpb.Struct) ([]byte, error) {
	if s == nil {
		return nil, nil
	}

	b, err := s.MarshalJSON()
	if err != nil {
		return nil, fmt.Errorf("failed to encode parameters: %w", err)
	}

	return b, nil
}

func parametersFromJSON(raw []byte) (*structpb.Struct, error) {
	if len(raw) == 0 {
		return nil, nil
	}

	s := &structpb.Struct{}
	if err := s.UnmarshalJSON(raw); err != nil {
		return nil, fmt.Errorf("failed to decode parameters: %w", err)
	}

	return s, nil
}
