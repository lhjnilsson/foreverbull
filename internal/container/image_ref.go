package container

import (
	"errors"
	"fmt"
	"strings"

	"github.com/lhjnilsson/foreverbull/internal/environment"
	corev1 "k8s.io/api/core/v1"
)

// ErrImageDigestMissing is a remote image with no pinned sha256 digest.
// A run must not start that tag: the tag can move.
var ErrImageDigestMissing = errors.New("service image has no pinned digest")

// ImageDigestMissingError is ErrImageDigestMissing for one image.
// Image is the reference the caller asked to run.
type ImageDigestMissingError struct {
	Image string
}

func (e *ImageDigestMissingError) Error() string {
	if e == nil || strings.TrimSpace(e.Image) == "" {
		return ErrImageDigestMissing.Error()
	}
	return fmt.Sprintf("service image %s has no pinned digest", e.Image)
}

func (e *ImageDigestMissingError) Unwrap() error {
	return ErrImageDigestMissing
}

// LocalTag reports an image whose tag is the Kind-loaded :local tag.
// The cluster cannot pull that tag, and it has no registry digest to pin.
func LocalTag(image string) bool {
	return strings.HasSuffix(strings.TrimSpace(image), ":local")
}

// NormalizeDigest returns sha256 and 64 lowercase hex digits.
// An empty raw value is empty. The value may be the digest alone or a
// longer reference that contains one sha256 digest. Anything else is an error.
func NormalizeDigest(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	lower := strings.ToLower(raw)
	const prefix = "sha256:"
	idx := strings.LastIndex(lower, prefix)
	if idx < 0 {
		return "", errors.New("image id has no sha256 digest")
	}
	hex := lower[idx+len(prefix):]
	if len(hex) < 64 {
		return "", errors.New("image id digest is not 64 hex digits")
	}
	if len(hex) > 64 && isHex(rune(hex[64])) {
		return "", errors.New("image id digest is not 64 hex digits")
	}
	hex = hex[:64]
	for _, c := range hex {
		if !isHex(c) {
			return "", errors.New("image id digest is not 64 hex digits")
		}
	}
	return prefix + hex, nil
}

// RegistryDigest is a pullable sha256 from a runtime image ID.
// name@sha256:<64 hex> is accepted, including a docker-pullable:// prefix.
// A bare sha256:<id> or docker://sha256:<id> is a local image ID. It is
// not a registry digest, so the result is empty. A broken sha256 is an error.
func RegistryDigest(imageID string) (string, error) {
	imageID = strings.TrimSpace(imageID)
	if imageID == "" {
		return "", nil
	}
	lower := strings.ToLower(imageID)
	const pullable = "docker-pullable://"
	if strings.HasPrefix(lower, pullable) {
		imageID = strings.TrimSpace(imageID[len(pullable):])
		lower = strings.ToLower(imageID)
	}
	if strings.HasPrefix(lower, "docker://") {
		imageID = strings.TrimSpace(imageID[len("docker://"):])
		if !strings.Contains(imageID, "@") {
			if _, err := NormalizeDigest(imageID); err != nil {
				return "", err
			}
			return "", nil
		}
	}
	name, digest, ok := strings.Cut(imageID, "@")
	if !ok {
		if _, err := NormalizeDigest(imageID); err != nil {
			return "", err
		}
		return "", nil
	}
	if strings.TrimSpace(name) == "" || strings.Contains(name, "@") {
		return "", errors.New("image id has no registry digest")
	}
	normalized, err := NormalizeDigest(digest)
	if err != nil || normalized == "" {
		return "", err
	}
	if !strings.EqualFold(strings.TrimSpace(digest), normalized) {
		return "", errors.New("image id digest is not 64 hex digits")
	}
	return normalized, nil
}

func isHex(c rune) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')
}

// DigestFromReference returns the digest already written in image.
// ok is false when image is a tag. A malformed @sha256 suffix is an error.
func DigestFromReference(image string) (string, bool, error) {
	image = strings.TrimSpace(image)
	name, digest, ok := strings.Cut(image, "@")
	if !ok {
		return "", false, nil
	}
	if name == "" || strings.Contains(name, "@") {
		return "", false, errors.New("image digest reference is invalid")
	}
	normalized, err := NormalizeDigest(digest)
	if err != nil || normalized == "" {
		return "", false, errors.New("image digest reference is invalid")
	}
	// The digest must be the whole suffix. A tag after it is not a digest ref.
	if !strings.EqualFold(strings.TrimSpace(digest), normalized) {
		return "", false, errors.New("image digest reference is invalid")
	}
	return normalized, true, nil
}

// RepositoryName is the image name without a tag or digest.
func RepositoryName(image string) (string, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return "", errors.New("image is empty")
	}
	if _, _, err := DigestFromReference(image); err != nil {
		return "", err
	}
	name, _, ok := strings.Cut(image, "@")
	if ok {
		image = name
	}
	slash := strings.LastIndex(image, "/")
	colon := strings.LastIndex(image, ":")
	if colon > slash {
		image = image[:colon]
	}
	image = strings.TrimSpace(image)
	if image == "" || strings.ContainsAny(image, " @") {
		return "", errors.New("image repository is empty")
	}
	return image, nil
}

// PinnedRef is the image a run starts.
// A digest is repository@sha256:…. A :local tag stays the tag.
// A remote tag with no digest is ImageDigestMissingError.
// A reference whose digest differs from digest is an error.
func PinnedRef(image, digest string) (string, error) {
	image = strings.TrimSpace(image)
	if image == "" {
		return "", errors.New("image is empty")
	}
	requested, hasDigest, err := DigestFromReference(image)
	if err != nil {
		return "", err
	}
	digest, err = NormalizeDigest(digest)
	if err != nil {
		return "", err
	}
	if digest == "" {
		if LocalTag(image) || hasDigest {
			return image, nil
		}
		return "", &ImageDigestMissingError{Image: image}
	}
	if hasDigest && requested != digest {
		return "", fmt.Errorf("running digest %s does not match image digest %s", digest, requested)
	}
	repo, err := RepositoryName(image)
	if err != nil {
		return "", err
	}
	return repo + "@" + digest, nil
}

// ServicePullPolicy is the pull policy for one service pod.
// An empty SERVICE_POD_PULL_POLICY keeps the default: :local and a
// pinned digest use IfNotPresent, and any other tag uses Always.
// Always, IfNotPresent, and Never replace that for every service pod.
func ServicePullPolicy(image string) (corev1.PullPolicy, error) {
	override, err := environment.GetServicePodPullPolicy()
	if err != nil {
		return "", err
	}
	if override != "" {
		return corev1.PullPolicy(override), nil
	}
	image = strings.TrimSpace(image)
	if LocalTag(image) {
		return corev1.PullIfNotPresent, nil
	}
	if _, ok, err := DigestFromReference(image); err != nil {
		return "", err
	} else if ok {
		return corev1.PullIfNotPresent, nil
	}
	return corev1.PullAlways, nil
}
