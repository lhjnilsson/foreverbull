package openfigi

import "errors"

// ErrNoMatch is OpenFIGI's "No identifier found" for this request.
var ErrNoMatch = errors.New("openfigi found no identifier")

// ErrAmbiguous is more than one share-class FIGI or more than one US composite.
var ErrAmbiguous = errors.New("openfigi returned more than one US share class")

// ErrUnreachable is a timeout or a 5xx. A stored ok answer may still be
// used by the caller that is allowed to.
var ErrUnreachable = errors.New("openfigi is unreachable")

// ErrRateLimited is a 429 after the retries.
var ErrRateLimited = errors.New("openfigi rate limited the request")

// ErrKeyRejected is a 401 or 403.
var ErrKeyRejected = errors.New("openfigi rejected the api key")

// ErrRejected is a request OpenFIGI did not accept: a 3xx, a 400, or a
// body that could not be read.
var ErrRejected = errors.New("openfigi rejected the request")
