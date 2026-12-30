package forges

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/core/masked"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// detectBudget bounds one detection, which asks up to three families in turn.
const detectBudget = 30 * time.Second

var errDetectWebBaseInvalid = errors.New("forges: web_base_url must be a scheme and host:port")

// detectBody is an address and the token the connect after it will use, for a site that answers nobody else.
type detectBody struct {
	Token      string `json:"token"`
	WebBaseURL string `json:"web_base_url"`
	trustFields
}

// spec is the connection b describes, refused unless its web base is an
// origin the connect route could then take.
func (b *detectBody) spec() (spec, error) {
	u, err := url.Parse(b.WebBaseURL)
	if err != nil || !validHost(u.Host) || !originOn(b.WebBaseURL, u.Host) {
		return spec{}, errDetectWebBaseInvalid
	}
	s, err := b.specOn(u.Host)
	s.WebBaseURL = u.Scheme + "://" + u.Host
	return s, err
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
	s, err := body.spec()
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
	family, err := h.manager.detect(ctx, &s, masked.NewSecret(body.Token))
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, Detection{Kind: detectedKind(family, s.Host)})
}

// detect asks the address which kind of site it is, with the token where there is one. No client is kept.
func (m *Manager) detect(ctx context.Context, s *spec, token masked.Secret) (forgeapi.Family, error) {
	opts := slices.Concat(m.shared, s.options())
	conn := s.connection()
	conn.Anonymous = token.IsZero()
	if !conn.Anonymous {
		src, err := forgeapi.NewStaticSource(conn, token, opts...)
		if err != nil {
			return forgeapi.FamilyUnknown, err
		}
		conn.Credential = src
	}
	c, err := m.openSite(ctx, conn, opts...)
	if err != nil {
		return forgeapi.FamilyUnknown, err
	}
	defer c.Close()
	return c.Caps().Family, nil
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
