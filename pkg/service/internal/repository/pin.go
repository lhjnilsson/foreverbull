package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
)

// PinAlgorithms copies the service's current algorithm onto strategy versions
// that reference it and do not have one yet. A version that already has a
// copy is left as it is. The service row is not changed. Call this before
// replacing the service algorithm, so a version keeps the algorithm it was
// running. An empty algorithm is not copied: there is nothing to keep.
func (db *Service) PinAlgorithms(ctx context.Context, image, ownerID string) error {
	image = strings.TrimSpace(image)
	if image == "" {
		return errors.New("service image is empty")
	}
	ownerID = strings.TrimSpace(ownerID)
	if environment.GetAuthEnabled() && ownerID == "" {
		return errors.New("service owner is empty")
	}

	var err error
	if ownerID == "" {
		_, err = db.Conn.Exec(ctx, `
			UPDATE strategy_version AS version
			SET algorithm = service.algorithm
			FROM service
			WHERE service.image = $1
			  AND version.service_image = service.image
			  AND version.algorithm IS NULL
			  AND service.algorithm IS NOT NULL`, image)
	} else {
		_, err = db.Conn.Exec(ctx, `
			UPDATE strategy_version AS version
			SET algorithm = service.algorithm
			FROM service
			WHERE service.image = $1
			  AND service.owner_id = $2
			  AND version.service_id = service.id
			  AND version.algorithm IS NULL
			  AND service.algorithm IS NOT NULL`, image, ownerID)
	}
	if err != nil {
		return fmt.Errorf("failed to pin strategy algorithms: %w", err)
	}
	return nil
}

// PinAndSetAlgorithm copies the current algorithm onto versions that have
// none, then stores the new one, in one statement. The statement locks the
// service row first, so a status change cannot land between the copy and
// the store. Both writes require the row to still be INTERVIEW. changed is
// false when it has moved on. The copy is the definition (functions,
// parameters, and defaults), not the image's code.
func (db *Service) PinAndSetAlgorithm(ctx context.Context, image, ownerID string, a *pb.Algorithm) (bool, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return false, errors.New("service image is empty")
	}
	ownerID = strings.TrimSpace(ownerID)
	if environment.GetAuthEnabled() && ownerID == "" {
		return false, errors.New("service owner is empty")
	}
	algorithm, err := AlgorithmJSON(a)
	if err != nil {
		return false, err
	}

	query := `
		WITH locked AS (
			SELECT service.image, service.algorithm
			FROM service
			WHERE service.image = $1
			  AND status=$3
			FOR UPDATE
		),
		pinned AS (
			UPDATE strategy_version AS version
			SET algorithm = locked.algorithm
			FROM locked
			WHERE version.service_image = locked.image
			  AND version.algorithm IS NULL
			  AND locked.algorithm IS NOT NULL
			RETURNING version.id
		)
		UPDATE service SET algorithm=$2
		FROM locked
		WHERE service.image = locked.image
		  AND status=$3`
	args := []any{image, algorithm, pb.Service_Status_INTERVIEW}
	if ownerID != "" {
		query = `
			WITH locked AS (
				SELECT service.id, service.algorithm
				FROM service
				WHERE service.image = $1
				  AND service.owner_id = $3
				  AND status=$4
				FOR UPDATE
			),
			pinned AS (
				UPDATE strategy_version AS version
				SET algorithm = locked.algorithm
				FROM locked
				WHERE version.service_id = locked.id
				  AND version.algorithm IS NULL
				  AND locked.algorithm IS NOT NULL
				RETURNING version.id
			)
			UPDATE service SET algorithm=$2
			FROM locked
			WHERE service.id = locked.id
			  AND status=$4`
		args = []any{image, algorithm, ownerID, pb.Service_Status_INTERVIEW}
	}
	tag, err := db.Conn.Exec(ctx, query, args...)
	if err != nil {
		return false, fmt.Errorf("failed to pin and set algorithm: %w", err)
	}
	return tag.RowsAffected() == 1, nil
}

// SetAlgorithmFor stores the algorithm on one owner's service.
// The row is unchanged when it is not that owner's. An empty owner stores
// by image while authentication is off, and is refused while it is on.
// PinAndSetAlgorithm is the interview write: it pins and stores together.
func (db *Service) SetAlgorithmFor(ctx context.Context, image, ownerID string, a *pb.Algorithm) error {
	ownerID = strings.TrimSpace(ownerID)
	if environment.GetAuthEnabled() && ownerID == "" {
		return errors.New("service owner is empty")
	}
	if ownerID == "" {
		return db.SetAlgorithm(ctx, image, a)
	}
	algorithm, err := AlgorithmJSON(a)
	if err != nil {
		return err
	}
	tag, err := db.Conn.Exec(ctx,
		`UPDATE service SET algorithm=$2 WHERE image=$1 AND owner_id=$3`,
		image, algorithm, ownerID,
	)
	if err != nil {
		return fmt.Errorf("failed to set algorithm: %w", err)
	}
	if tag.RowsAffected() != 1 {
		return fmt.Errorf("failed to set algorithm")
	}
	return nil
}
