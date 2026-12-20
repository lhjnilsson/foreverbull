package repository

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/service"
)

// PinAlgorithms copies the service's current algorithm and image digest
// onto strategy versions that reference it and do not have that copy yet.
// A version that already has a copy is left as it is. The service row is
// not changed. Call this before replacing the service algorithm, so a
// version keeps the algorithm and the digest it was running. An empty
// algorithm or digest is not copied: there is nothing to keep.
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
			SET algorithm = CASE
					WHEN version.algorithm IS NULL AND service.algorithm IS NOT NULL THEN service.algorithm
					ELSE version.algorithm
				END,
				image_digest = CASE
					WHEN version.image_digest IS NULL AND version.algorithm IS NULL AND service.image_digest IS NOT NULL THEN service.image_digest
					ELSE version.image_digest
				END
			FROM service
			WHERE service.image = $1
			  AND version.service_image = service.image
			  AND (
			    (version.algorithm IS NULL AND service.algorithm IS NOT NULL)
			    OR (version.image_digest IS NULL AND version.algorithm IS NULL AND service.image_digest IS NOT NULL)
			  )`, image)
	} else {
		_, err = db.Conn.Exec(ctx, `
			UPDATE strategy_version AS version
			SET algorithm = CASE
					WHEN version.algorithm IS NULL AND service.algorithm IS NOT NULL THEN service.algorithm
					ELSE version.algorithm
				END,
				image_digest = CASE
					WHEN version.image_digest IS NULL AND version.algorithm IS NULL AND service.image_digest IS NOT NULL THEN service.image_digest
					ELSE version.image_digest
				END
			FROM service
			WHERE service.image = $1
			  AND service.owner_id = $2
			  AND version.service_id = service.id
			  AND (
			    (version.algorithm IS NULL AND service.algorithm IS NOT NULL)
			    OR (version.image_digest IS NULL AND version.algorithm IS NULL AND service.image_digest IS NOT NULL)
			  )`, image, ownerID)
	}
	if err != nil {
		return fmt.Errorf("failed to pin strategy algorithms: %w", err)
	}
	return nil
}

// PinAndSetAlgorithm copies the current algorithm and image digest onto
// versions that have none, then stores the new algorithm and digest, in
// one statement. The statement locks the service row first, so a status
// change cannot land between the copy and the store. Both writes require
// the row to still be INTERVIEW. changed is false when it has moved on.
// digest is sha256 and 64 lowercase hex digits. Empty is only valid for a
// :local tag, which has no registry digest. A remote image with no digest
// is refused, so the check cannot store a definition without the code it
// interviewed. A version that already has an algorithm and no digest is
// left without a digest: that row was saved before a digest was known,
// and a later check must not attach a newer image to it.
func (db *Service) PinAndSetAlgorithm(ctx context.Context, image, ownerID string, a *pb.Algorithm, digest string) (bool, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return false, errors.New("service image is empty")
	}
	ownerID = strings.TrimSpace(ownerID)
	if environment.GetAuthEnabled() && ownerID == "" {
		return false, errors.New("service owner is empty")
	}
	digest, err := canonicalImageDigest(image, digest)
	if err != nil {
		return false, err
	}
	algorithm, err := AlgorithmJSON(a)
	if err != nil {
		return false, err
	}

	query := `
		WITH locked AS (
			SELECT service.image, service.algorithm, service.image_digest
			FROM service
			WHERE service.image = $1
			  AND status=$4
			FOR UPDATE
		),
		pinned AS (
			UPDATE strategy_version AS version
			SET algorithm = CASE
					WHEN version.algorithm IS NULL AND locked.algorithm IS NOT NULL THEN locked.algorithm
					ELSE version.algorithm
				END,
				image_digest = CASE
					WHEN version.image_digest IS NULL AND version.algorithm IS NULL AND locked.image_digest IS NOT NULL THEN locked.image_digest
					ELSE version.image_digest
				END
			FROM locked
			WHERE version.service_image = locked.image
			  AND (
			    (version.algorithm IS NULL AND locked.algorithm IS NOT NULL)
			    OR (version.image_digest IS NULL AND version.algorithm IS NULL AND locked.image_digest IS NOT NULL)
			  )
			RETURNING version.id
		)
		UPDATE service SET algorithm=$2, image_digest = CASE WHEN $3 = '' THEN locked.image_digest ELSE $3 END
		FROM locked
		WHERE service.image = locked.image
		  AND status=$4`
	args := []any{image, algorithm, digest, pb.Service_Status_INTERVIEW}
	if ownerID != "" {
		query = `
			WITH locked AS (
				SELECT service.id, service.algorithm, service.image_digest
				FROM service
				WHERE service.image = $1
				  AND service.owner_id = $4
				  AND status=$5
				FOR UPDATE
			),
			pinned AS (
				UPDATE strategy_version AS version
				SET algorithm = CASE
						WHEN version.algorithm IS NULL AND locked.algorithm IS NOT NULL THEN locked.algorithm
						ELSE version.algorithm
					END,
					image_digest = CASE
						WHEN version.image_digest IS NULL AND version.algorithm IS NULL AND locked.image_digest IS NOT NULL THEN locked.image_digest
						ELSE version.image_digest
					END
				FROM locked
				WHERE version.service_id = locked.id
				  AND (
				    (version.algorithm IS NULL AND locked.algorithm IS NOT NULL)
				    OR (version.image_digest IS NULL AND version.algorithm IS NULL AND locked.image_digest IS NOT NULL)
				  )
				RETURNING version.id
			)
			UPDATE service SET algorithm=$2, image_digest = CASE WHEN $3 = '' THEN locked.image_digest ELSE $3 END
			FROM locked
			WHERE service.id = locked.id
			  AND status=$5`
		args = []any{image, algorithm, digest, ownerID, pb.Service_Status_INTERVIEW}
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

// canonicalImageDigest is the digest stored on the service.
// A :local tag stores nothing. Any other image must be sha256 and 64
// lowercase hex digits. Uppercase hex is refused so one digest has one spelling.
func canonicalImageDigest(image, digest string) (string, error) {
	digest = strings.TrimSpace(digest)
	if strings.HasSuffix(strings.TrimSpace(image), ":local") {
		if digest != "" {
			return "", errors.New("a :local image has no digest to pin")
		}
		return "", nil
	}
	if digest == "" {
		return "", errors.New("service image has no digest")
	}
	hex, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hex) != 64 {
		return "", errors.New("image digest is invalid")
	}
	for _, c := range hex {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return "", errors.New("image digest is invalid")
		}
	}
	return digest, nil
}
