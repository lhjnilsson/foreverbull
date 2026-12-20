package stream

import (
	"errors"

	"github.com/lhjnilsson/foreverbull/internal/container"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/pkg/service"
)

// ImageRunError is the sentence a failed image resolution shows.
// A version saved before digests were recorded asks for a new version.
// A remote image with no digest asks for another check. Any other error
// is returned as it is.
func ImageRunError(err error, image, strategy string) error {
	if err == nil {
		return nil
	}
	var pre *service.PreDigestVersionError
	if errors.As(err, &pre) {
		return errors.New(usercopy.ExperimentPreDigest(image, strategy))
	}
	var missing *container.ImageDigestMissingError
	if errors.As(err, &missing) {
		return errors.New(usercopy.ExperimentDigestMissing(image, strategy))
	}
	return err
}
