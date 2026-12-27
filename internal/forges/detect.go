package forges

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"time"

	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
)

// detectBudget bounds one detection, which asks up to three families in turn.
const detectBudget = 30 * time.Second

var errDetectWebBaseInvalid = errors.New("forges: web_base_url must be a scheme and host:port")

// detectBody is an address and the trust settings that reach it; detection is
// anonymous, so it carries no token.
type detectBody struct {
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
	if errors.Is(err, errProxyInvalid) || errors.Is(err, errProxySOCKS5H) {
		httpreply.BadRequest(w, err.Error())
		return
	}
	if err != nil {
		httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(err.Error(), codeWebBaseInvalid))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), detectBudget)
	defer cancel()
	caps, err := detect(ctx, h.manager, &rec)
	if err != nil {
		writeOpsError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, Detection{Kind: detectedKind(&caps)})
}

// detect opens an anonymous client on spec with no family pinned, which reads
// the instance's family, and closes it; no client is kept, so its read cache is off.
func detect(ctx context.Context, m *Manager, spec *connectionSpec) (forgeapi.ConnectionCaps, error) {
	conn := connectionFor(spec)
	conn.Family, conn.Anonymous = forgeapi.FamilyUnknown, true
	opts := slices.Concat(connOptions(spec), m.extraOpts, []forgeapi.Option{forgeapi.WithReadCache(0)})
	client, err := m.open(ctx, conn, opts...)
	if err != nil {
		return forgeapi.ConnectionCaps{}, err
	}
	caps := client.Caps()
	client.Close()
	return caps, nil
}

func detectedKind(caps *forgeapi.ConnectionCaps) Kind {
	switch caps.Family {
	case forgeapi.FamilyGitHub:
		return KindGitHub
	case forgeapi.FamilyGitLab:
		return KindGitLab
	case forgeapi.FamilyGitea:
		if caps.Instance == forgeapi.Codeberg {
			return KindCodeberg
		}
		return KindGitea
	default:
	}
	return ""
}
