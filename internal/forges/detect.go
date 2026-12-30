package forges

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/families"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// detectBudget bounds one detection, which asks up to three families in turn.
const detectBudget = 30 * time.Second

var errDetectWebBaseInvalid = errors.New("forges: web_base_url must be a scheme and host:port")

// detectBody is an address and the token the connect after it will use: no
// family constructor builds a client without a credential.
type detectBody struct {
	Token      string `json:"token"`
	WebBaseURL string `json:"web_base_url"`
	trustFields
}

// record is the connection b describes, refused unless its web base is an
// origin the connect route could then take.
func (b *detectBody) record() (connectionSpec, error) {
	u, err := url.Parse(b.WebBaseURL)
	if err != nil || !validHost(u.Host) || !originOn(b.WebBaseURL, u.Host) {
		return connectionSpec{}, errDetectWebBaseInvalid
	}
	spec, err := b.specOn(u.Host)
	if err != nil {
		return connectionSpec{}, err
	}
	spec.WebBaseURL = u.Scheme + "://" + u.Host
	return spec, nil
}

// handleDetect serves POST /api/forges/detect: the kind of forge at an address
// nobody has named a kind for. It stores nothing.
func (h *HTTPHandler) handleDetect(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	var body detectBody
	if err := httpserver.DecodeJSONInto(w, r, &body, httpserver.MaxJSONBody); err != nil {
		httpreply.BadRequest(w, "invalid json")
		return
	}
	rec, err := body.record()
	if errors.Is(err, errProxyInvalid) {
		httpreply.BadRequest(w, err.Error())
		return
	}
	if err != nil {
		httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(err.Error(), codeWebBaseInvalid))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), detectBudget)
	defer cancel()
	family, err := detect(ctx, h.manager, &rec, masked.NewSecret(body.Token))
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, Detection{Kind: detectedKind(family, rec.Host)})
}

// No client is kept: families.Open closes the candidates it rejects and detect closes the one that
// answered, so its read cache is off.
func detect(ctx context.Context, m *Manager, spec *connectionSpec, token masked.Secret) (forgeapi.Family, error) {
	opts := slices.Concat(connOptions(spec), m.extraOpts, []forgeapi.Option{forgeapi.WithReadCache(0)})
	// With no source at all the constructors refuse anonymous_refused before
	// sending; an empty static token would be sent.
	if !token.IsZero() {
		opts = append(opts, forgeapi.WithCredentialSource(staticSource{token}))
	}
	core, family, err := families.Open(ctx, connectionFor(spec), opts...)
	if err != nil {
		return family, err
	}
	core.Close()
	return family, nil
}

func detectedKind(family forgeapi.Family, host string) Kind {
	switch family {
	case forgeapi.FamilyGitHub:
		return KindGitHub
	case forgeapi.FamilyGitLab:
		return KindGitLab
	case forgeapi.FamilyGitea:
		if host == KindCodeberg.defaultHost() {
			return KindCodeberg
		}
		return KindGitea
	default:
	}
	return ""
}
