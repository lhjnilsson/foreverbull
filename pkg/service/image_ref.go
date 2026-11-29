package service

import (
	"strings"

	"github.com/distribution/reference"
)

// imageHasUserinfo reports a username or password in the reference.
// A scheme is ignored. An '@' before the first '/', or anywhere when
// there is no '/', is userinfo. A digest '@sha256:' after the name is not.
func imageHasUserinfo(ref string) bool {
	ref = stripImageScheme(ref)
	if digestAfterName(ref) {
		return false
	}
	at := strings.IndexByte(ref, '@')
	if at < 0 {
		return false
	}
	slash := strings.IndexByte(ref, '/')
	if slash < 0 {
		return true
	}
	return at < slash
}

func stripImageScheme(ref string) string {
	lower := strings.ToLower(ref)
	for _, scheme := range []string{"https://", "http://", "docker://"} {
		if strings.HasPrefix(lower, scheme) {
			return ref[len(scheme):]
		}
	}
	return ref
}

func digestAfterName(ref string) bool {
	name, digest, ok := strings.Cut(ref, "@")
	if !ok || name == "" || strings.Contains(name, "@") {
		return false
	}
	hex, ok := strings.CutPrefix(digest, "sha256:")
	if !ok || len(hex) != 64 {
		return false
	}
	for _, c := range hex {
		switch {
		case c >= '0' && c <= '9', c >= 'a' && c <= 'f', c >= 'A' && c <= 'F':
		default:
			return false
		}
	}
	return true
}

// validImageReference is a tagged or digested image name.
func validImageReference(ref string) bool {
	named, err := reference.ParseNormalizedNamed(ref)
	if err != nil {
		return false
	}
	_, tagged := named.(reference.Tagged)
	_, digested := named.(reference.Digested)
	return tagged || digested
}
