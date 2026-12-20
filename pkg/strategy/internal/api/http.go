package api

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"unicode"

	"github.com/distribution/reference"

	"github.com/lhjnilsson/foreverbull/internal/auth"
	"github.com/lhjnilsson/foreverbull/internal/environment"
	"github.com/lhjnilsson/foreverbull/internal/usercopy"
	"github.com/lhjnilsson/foreverbull/internal/web"
	pb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy"
	servicePb "github.com/lhjnilsson/foreverbull/pkg/pb/strategy/service"
	"github.com/lhjnilsson/foreverbull/pkg/strategy/internal/repository"
)

// StrategyHTTP is the in-process read API for GET /api/strategies.
// *StrategyServer satisfies it. POST /api/strategies inserts through StrategyWriter.
type StrategyHTTP interface {
	ListStrategies(context.Context, *servicePb.ListStrategiesRequest) (*servicePb.ListStrategiesResponse, error)
	GetStrategy(context.Context, *servicePb.GetStrategyRequest) (*servicePb.GetStrategyResponse, error)
}

var _ StrategyHTTP = (*StrategyServer)(nil)

// StrategyWriter is the stored-strategy insert. *repository.Strategy satisfies it.
// Description is omitted (nil). CreateStrategy calls Create, or CreateOwned when auth is on.
type StrategyWriter interface {
	Create(ctx context.Context, name string, description *string) (*pb.Strategy, error)
}

var _ StrategyWriter = (*repository.Strategy)(nil)

type strategyRoutes struct {
	api    StrategyHTTP
	writer StrategyWriter
}

// RegisterHTTP mounts strategy reads and create on mux.
// The handler calls StrategyServer and the strategy repository in-process and does not dial gRPC.
// A nil writer leaves POST unmounted.
func RegisterHTTP(mux *http.ServeMux, strategies StrategyHTTP, writer StrategyWriter) {
	if mux == nil || strategies == nil {
		return
	}
	routes := strategyRoutes{api: strategies, writer: writer}
	mux.HandleFunc("GET /api/strategies", routes.list)
	mux.HandleFunc("GET /api/strategies/{name}", routes.get)
	if writer != nil {
		mux.HandleFunc("POST /api/strategies", routes.create)
	}
}

type strategyCreateBody struct {
	Name string `json:"name"`
}

const (
	// strategyNameMaxRunes is the longest strategy name. strategy.name is
	// unbounded text. 256 is the cap already used for a stored algorithm name.
	strategyNameMaxRunes = 256

	// serviceImageTagMaxRunes is the longest Docker tag: one character,
	// then up to 127 more.
	serviceImageTagMaxRunes = 128

	// serviceImageDigestRunes is the digest this broker stores: "sha256:"
	// and 64 hex digits.
	serviceImageDigestRunes = len("sha256:") + 64

	// serviceImageMaxRunes is a repository name, a tag, and a sha256 digest.
	// The repository cap is distribution/reference's. service.image and
	// strategy_version.service_image are unbounded text.
	serviceImageMaxRunes = reference.RepositoryNameTotalLengthMax +
		len(":") + serviceImageTagMaxRunes +
		len("@") + serviceImageDigestRunes
)

// textProblem is why a trimmed name or image cannot be stored.
// textOK means the text can be stored.
type textProblem int

const (
	textOK textProblem = iota
	textEmpty
	textControl
	textTooLong
)

// requiredText trims a name or image, then refuses an empty result, a
// control character (including NUL), or a value over limit characters.
// POST /api/strategies and the create RPCs share it, so a space-only
// value is not stored and a NUL does not reach Postgres.
func requiredText(raw string, limit int) (string, textProblem, int) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", textEmpty, 0
	}
	runes := 0
	for _, r := range text {
		if unicode.IsControl(r) {
			return "", textControl, 0
		}
		runes++
	}
	if runes > limit {
		return "", textTooLong, runes
	}
	return text, textOK, runes
}

// strategyCreateText is the stored name, or the sentence POST /api/strategies
// and CreateStrategy return. An accepted name has an empty sentence.
func strategyCreateText(raw string) (string, string) {
	text, problem, runes := requiredText(raw, strategyNameMaxRunes)
	switch problem {
	case textOK:
		return text, ""
	case textEmpty:
		return "", usercopy.StrategyCreateNeedsName()
	case textControl:
		return "", usercopy.StrategyNameHasControl()
	case textTooLong:
		return "", usercopy.StrategyNameTooLong(runes, strategyNameMaxRunes)
	default:
		return "", usercopy.StrategyCreateNeedsName()
	}
}

// versionStrategyText is the stored strategy name, or the sentence
// CreateVersion returns. An accepted name has an empty sentence.
func versionStrategyText(raw string) (string, string) {
	text, problem, runes := requiredText(raw, strategyNameMaxRunes)
	switch problem {
	case textOK:
		return text, ""
	case textEmpty:
		return "", usercopy.VersionNeedsStrategyName()
	case textControl:
		return "", usercopy.VersionStrategyNameHasControl()
	case textTooLong:
		return "", usercopy.VersionStrategyNameTooLong(runes, strategyNameMaxRunes)
	default:
		return "", usercopy.VersionNeedsStrategyName()
	}
}

// versionImageText is the stored service image, or the sentence
// CreateVersion returns. name is the strategy, already accepted.
// An accepted image has an empty sentence.
func versionImageText(name, raw string) (string, string) {
	text, problem, runes := requiredText(raw, serviceImageMaxRunes)
	switch problem {
	case textOK:
		return text, ""
	case textEmpty:
		return "", usercopy.VersionNeedsImage(name)
	case textControl:
		return "", usercopy.VersionImageHasControl(name)
	case textTooLong:
		return "", usercopy.VersionImageTooLong(name, runes, serviceImageMaxRunes)
	default:
		return "", usercopy.VersionNeedsImage(name)
	}
}

// optionalDescription stores a trimmed description, or nil when the caller
// omitted it or sent only spaces. An empty string is not a description.
func optionalDescription(raw *string) *string {
	if raw == nil {
		return nil
	}
	text := strings.TrimSpace(*raw)
	if text == "" {
		return nil
	}
	return &text
}

func (h strategyRoutes) create(w http.ResponseWriter, r *http.Request) {
	if h.writer == nil {
		web.WriteError(w, errors.New("strategy writer is not configured"))
		return
	}
	var body strategyCreateBody
	if err := web.ReadJSON(r, &body); err != nil {
		web.BadRequest(w)
		return
	}
	name, sentence := strategyCreateText(body.Name)
	if sentence != "" {
		web.BadRequestSentence(w, sentence)
		return
	}
	if environment.GetAuthEnabled() {
		h.createOwned(w, r, name)
		return
	}
	// The form has no description. Persist nil rather than an empty string.
	item, err := h.writer.Create(r.Context(), name, nil)
	if err != nil {
		web.WriteError(w, err)
		return
	}
	if item == nil {
		web.WriteError(w, errors.New("create strategy returned nothing"))
		return
	}
	web.WriteMessage(w, item)
}

func (h strategyRoutes) createOwned(w http.ResponseWriter, r *http.Request, name string) {
	account, ok := auth.FromContext(r.Context())
	if !ok || account.ID == "" {
		web.Unauthorized(w)
		return
	}
	if err := auth.MayCreate(account); err != nil {
		auth.WriteHTTP(w, err)
		return
	}
	owned, ok := h.writer.(interface {
		CreateOwned(ctx context.Context, ownerID, name string, description *string) (*pb.Strategy, error)
	})
	if !ok {
		web.Forbidden(w)
		return
	}
	item, err := owned.CreateOwned(r.Context(), account.ID, name, nil)
	if err != nil {
		auth.WriteHTTP(w, err)
		return
	}
	if item == nil {
		web.WriteError(w, errors.New("create strategy returned nothing"))
		return
	}
	web.WriteMessage(w, item)
}

func (h strategyRoutes) list(w http.ResponseWriter, r *http.Request) {
	resp, err := h.api.ListStrategies(r.Context(), &servicePb.ListStrategiesRequest{})
	if err != nil {
		web.WriteError(w, err)
		return
	}
	web.WriteMessages(w, resp.GetStrategies())
}

func (h strategyRoutes) get(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if name == "" {
		web.NotFound(w)
		return
	}
	resp, err := h.api.GetStrategy(r.Context(), &servicePb.GetStrategyRequest{
		Name:  name,
		Owner: r.URL.Query().Get("owner"),
	})
	if err != nil {
		web.WriteError(w, err)
		return
	}
	if resp.GetStrategy() == nil {
		web.NotFound(w)
		return
	}
	web.WriteMessage(w, resp.GetStrategy())
}
