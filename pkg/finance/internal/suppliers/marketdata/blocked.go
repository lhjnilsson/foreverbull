package marketdata

import (
	"bytes"
	"errors"
	"fmt"
	"mime"
	"strings"
)

// ErrProviderBlocked matches every BlockedError with errors.Is.
var ErrProviderBlocked = errors.New("price provider blocked the download")

// BlockedError is returned when a provider answers with a bot-check page,
// a plain-text refusal, or a notice that an API key is required, instead
// of data. The download stops at the first one, because every later
// symbol would hit the same block.
type BlockedError struct {
	Provider string
	Symbol   string
	// Refused is true when the provider answered with a plain-text refusal
	// such as Stooq's "Access denied" rather than an HTML bot-check page.
	Refused bool
	// APIKeyRequired is true when Stooq answered that a download needs an
	// API key, such as its "Get your apikey" line. Yahoo has no API key,
	// so this flag is set only for stooq.
	APIKeyRequired bool
}

// Error is the sentence shown to the user, so it names the provider, the
// symbol, and the provider to retry with.
func (e *BlockedError) Error() string {
	if e.APIKeyRequired {
		return fmt.Sprintf("%s requires an API key to download %s. Retry with --provider %s.",
			providerDisplayName(e.Provider), e.Symbol, alternativeProvider(e.Provider))
	}
	reason := "it returned a bot-check page instead of data"
	if e.Refused {
		reason = "it refused the request instead of returning data"
	}
	return fmt.Sprintf("%s blocked the download for %s (%s). Retry with --provider %s.",
		providerDisplayName(e.Provider), e.Symbol, reason, alternativeProvider(e.Provider))
}

func (e *BlockedError) Is(target error) bool {
	return target == ErrProviderBlocked
}

func providerDisplayName(provider string) string {
	switch provider {
	case "stooq":
		return "Stooq"
	case "yahoo":
		return "Yahoo"
	case "alpaca":
		return "Alpaca"
	default:
		return provider
	}
}

// alternativeProvider is the price source to suggest after a block. Alpaca
// needs a profile, so a blocked Stooq or Alpaca points at Yahoo.
func alternativeProvider(provider string) string {
	if provider == "yahoo" {
		return "stooq"
	}
	return "yahoo"
}

// blockKind says how a response blocked the client.
type blockKind int

const (
	notBlocked blockKind = iota
	blockedByBotCheck
	blockedByRefusal
	blockedByAPIKey
)

// apiKeyBodyLimit is the longest plain-text body that can be Stooq's
// API-key line. That line is a short sentence. A longer body is a file,
// and a JSON body is data: either can mention an API key without being
// the refusal.
const apiKeyBodyLimit = 512

// classifyBlock reports whether a response is a bot-check page, a
// plain-text refusal, or a notice that an API key is required, rather
// than data. Stooq answers a blocked client with an HTML page, with
// text/plain "Access denied", or with a line such as
// "Get your apikey: …&get_apikey". The API-key line is Stooq's, so
// provider "stooq" is the only caller that can return blockedByAPIKey.
// The user sees a different reason for each.
func classifyBlock(provider, contentType string, body []byte) blockKind {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil {
		if mediaType == "text/html" || mediaType == "application/xhtml+xml" {
			return blockedByBotCheck
		}
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return notBlocked
	}
	if trimmed[0] == '<' {
		return blockedByBotCheck
	}
	lower := strings.ToLower(string(trimmed))
	if strings.HasPrefix(lower, "access denied") {
		return blockedByRefusal
	}
	if provider == "stooq" && apiKeyRefusal(contentType, trimmed, lower) {
		return blockedByAPIKey
	}
	return notBlocked
}

// apiKeyRefusal reports Stooq's short plain-text line that a download
// needs an API key. "apikey" matches "Get your apikey: …&get_apikey".
// "api key" matches the same refusal written with a space. JSON is
// data, including a Yahoo headline that says "API key", and a body
// longer than apiKeyBodyLimit is a file. A CSV header
// (Date,Open,High,Low,Close,Volume) contains neither phrase.
func apiKeyRefusal(contentType string, trimmed []byte, lower string) bool {
	if jsonBody(contentType, trimmed) || len(trimmed) > apiKeyBodyLimit {
		return false
	}
	return strings.Contains(lower, "apikey") || strings.Contains(lower, "api key")
}

// jsonBody reports a JSON response. Yahoo search and quote bodies are
// JSON and may mention an API key in a headline. The content type or a
// body that starts with '{' or '[' is enough; a missing type still
// leaves the object or array for the parser.
func jsonBody(contentType string, trimmed []byte) bool {
	if mediaType, _, err := mime.ParseMediaType(contentType); err == nil && mediaType == "application/json" {
		return true
	}
	return trimmed[0] == '{' || trimmed[0] == '['
}

// blockedError returns a BlockedError for a blocked response, or nil.
func blockedError(provider, symbol, contentType string, body []byte) error {
	switch classifyBlock(provider, contentType, body) {
	case blockedByBotCheck:
		return &BlockedError{Provider: provider, Symbol: symbol}
	case blockedByRefusal:
		return &BlockedError{Provider: provider, Symbol: symbol, Refused: true}
	case blockedByAPIKey:
		return &BlockedError{Provider: provider, Symbol: symbol, APIKeyRequired: true}
	case notBlocked:
		return nil
	default:
		return nil
	}
}
