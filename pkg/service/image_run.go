package service

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/rs/zerolog/log"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/postgres"
)

// RunImage is the container reference a strategy version or a service run
// starts. A pinned digest becomes repository@sha256:…. A version with no
// algorithm and no digest of its own uses the service's current digest.
// A version that already has an algorithm and no digest does not: that
// row was saved before a digest was known, and the service digest may be
// newer. That case is *PreDigestVersionError: a later check does not
// stamp a digest onto the row. A :local tag stays the tag. A remote
// image with no digest is *container.ImageDigestMissingError.
func RunImage(ctx context.Context, db postgres.Query, image, versionID, serviceID string) (string, error) {
	if db == nil {
		return "", errors.New("could not read the service")
	}
	image = strings.TrimSpace(image)
	versionID = strings.TrimSpace(versionID)
	serviceID = strings.TrimSpace(serviceID)
	got, err := readRunDigest(ctx, db, image, versionID, serviceID)
	if err != nil {
		return "", err
	}
	if got.versionMissing {
		shown := image
		if shown == "" {
			shown = versionID
		}
		return "", fmt.Errorf("service image %q not found", shown)
	}
	if strings.TrimSpace(got.image) != "" {
		image = strings.TrimSpace(got.image)
	}
	if got.preDigest && !container.LocalTag(image) {
		return "", &PreDigestVersionError{Image: image}
	}
	return container.PinnedRef(image, got.digest)
}

// PreDigestVersionError is a strategy version that already has an
// algorithm and no image digest. A later check does not add a digest
// to that row, so the run is refused instead of following a newer image.
type PreDigestVersionError struct {
	Image string
}

func (e *PreDigestVersionError) Error() string {
	if e == nil || strings.TrimSpace(e.Image) == "" {
		return "strategy version was saved before image digests were recorded"
	}
	return fmt.Sprintf("strategy version of %s was saved before image digests were recorded", e.Image)
}

type runDigest struct {
	digest         string
	image          string
	preDigest      bool
	versionMissing bool
}

func readRunDigest(ctx context.Context, db postgres.Query, image, versionID, serviceID string) (runDigest, error) {
	var digest *string
	var stored string
	var matched bool
	var preDigest bool
	var err error
	switch {
	case environment.GetAuthEnabled() && versionID != "":
		err = db.QueryRow(ctx, `
			SELECT COALESCE(version.image_digest, service.image_digest),
			       service.image,
			       TRUE,
			       version.algorithm IS NOT NULL AND version.image_digest IS NULL
			FROM strategy_version AS version
			JOIN service ON service.id = version.service_id
			WHERE version.id = $1`, versionID).Scan(&digest, &stored, &matched, &preDigest)
		if err == nil && image != "" && stored != image {
			return runDigest{versionMissing: true}, nil
		}
	case versionID != "":
		err = db.QueryRow(ctx, `
			SELECT CASE
			         WHEN version.id IS NULL THEN NULL
			         ELSE COALESCE(version.image_digest, service.image_digest)
			       END,
			       service.image,
			       version.id IS NOT NULL,
			       version.id IS NOT NULL
			         AND version.algorithm IS NOT NULL
			         AND version.image_digest IS NULL
			FROM service
			LEFT JOIN strategy_version AS version
			  ON version.id = $2 AND version.service_image = service.image
			WHERE service.image = $1`, image, versionID).Scan(&digest, &stored, &matched, &preDigest)
		if err == nil && !matched {
			return runDigest{versionMissing: true}, nil
		}
	case serviceID != "":
		err = db.QueryRow(ctx, `SELECT image_digest, image, TRUE, FALSE FROM service WHERE id = $1`, serviceID).Scan(&digest, &stored, &matched, &preDigest)
	default:
		if image == "" {
			return runDigest{}, errors.New("service image is empty")
		}
		err = db.QueryRow(ctx, `SELECT image_digest, image, TRUE, FALSE FROM service WHERE image = $1`, image).Scan(&digest, &stored, &matched, &preDigest)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		shown := image
		if shown == "" {
			shown = serviceID
		}
		if shown == "" {
			shown = versionID
		}
		return runDigest{}, fmt.Errorf("service image %q not found", shown)
	}
	if err != nil {
		log.Error().Err(err).Str("image", image).Str("version", versionID).Msg("error reading the service image digest")
		return runDigest{}, errors.New("could not read the service")
	}
	out := runDigest{image: stored, preDigest: preDigest}
	if digest != nil {
		out.digest = *digest
	}
	return out, nil
}
