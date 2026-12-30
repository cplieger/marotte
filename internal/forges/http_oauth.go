package forges

import (
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/forgewire"
	"github.com/cplieger/forgeapi/v3"
	"github.com/cplieger/forgeapi/v3/creds"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
)

// DeviceFlowResponse is a started device grant as a client renders it. The
// grant is named by an id the server minted; the device code never leaves the
// server.
type DeviceFlowResponse struct {
	UserCode        string `json:"user_code"`
	VerificationURI string `json:"verification_uri"`
	GrantID         string `json:"grant_id"`
	Interval        int    `json:"interval"`
	ExpiresIn       int    `json:"expires_in"`
}

// PollResult is one poll of a device grant: pending, complete, expired, denied
// or error, with the refusal's code where there is one. It never carries a
// token.
type PollResult struct {
	Status string `json:"status"`
	Error  string `json:"error,omitempty"`
	Code   string `json:"code,omitempty"`
	// ForgeID is the id the server minted for the saved connection, on complete.
	ForgeID string `json:"forge_id,omitempty"`
}

// The poll statuses.
const (
	statePending  = "pending"
	stateComplete = "complete"
	statusError   = "error"
	grantDenied   = "denied"
	grantExpired  = "expired"
)

const (
	// codeGrantNotFound answers a poll for a grant this server does not hold:
	// never started, already answered, cancelled, or swept past its expiry.
	codeGrantNotFound = "grant_not_found"
	// codeClientIDInvalid answers a start whose client id does not fit its host.
	codeClientIDInvalid = "client_id_invalid"
)

var (
	errClientIDNeeded = errors.New("forges: an instance other than the public one signs in with its own " +
		"OAuth application, named by client_id")
	errClientIDPublic = errors.New("forges: the public instance signs in with Marotte's own OAuth application, " +
		"so client_id names none")
)

// grantBody is a device-grant start: the instance, and the OAuth application
// it signs in with when the instance is not the public one.
type grantBody struct {
	Host     string `json:"host"`
	ClientID string `json:"client_id"`
	connectionFields
}

func (h *HTTPHandler) handleDeviceGrant(w http.ResponseWriter, r *http.Request) {
	name, op, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/api/forges/oauth/"), "/")
	kind := Kind(name)
	if _, ok := marotteApp(kind.family()); !ok {
		httpreply.NotFound(w, "no device grant for that forge")
		return
	}
	if r.Method != http.MethodPost {
		httpreply.MethodNotAllowed(w, http.MethodPost)
		return
	}
	switch op {
	case "start":
		h.handleGrantStart(w, r, kind)
	case "poll":
		h.handleGrantPoll(w, r)
	case "cancel":
		h.handleGrantCancel(w, r)
	default:
		httpreply.NotFound(w, "unknown device-grant operation")
	}
}

func (h *HTTPHandler) handleGrantStart(w http.ResponseWriter, r *http.Request, kind Kind) {
	var body grantBody
	if err := httpserver.DecodeJSONInto(w, r, &body, httpserver.MaxJSONBody); err != nil && !errors.Is(err, io.EOF) {
		httpreply.BadRequest(w, "invalid json")
		return
	}
	s, req, err := h.grantFor(kind, &body)
	var started forgewire.Device
	if err == nil {
		started, err = h.manager.startGrant(r.Context(), &s, req)
	}
	if err != nil {
		writeGrantStartError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, DeviceFlowResponse{
		UserCode: started.UserCode, VerificationURI: started.VerificationURI, GrantID: started.Handle,
		Interval:  int(started.Interval / time.Second),
		ExpiresIn: int(time.Until(started.Expires).Round(time.Second) / time.Second),
	})
}

// grantFor is the connection a start signs in and the application it signs in
// with: Marotte's own on the public instance, the body's anywhere else.
func (*HTTPHandler) grantFor(kind Kind, body *grantBody) (spec, creds.GrantRequest, error) {
	s, err := body.spec(kind, body.Host)
	if err != nil {
		return spec{}, creds.GrantRequest{}, err
	}
	if s.Host != kind.defaultHost() {
		if body.ClientID == "" {
			return spec{}, creds.GrantRequest{}, errClientIDNeeded
		}
		return s, creds.GrantRequest{ClientID: body.ClientID, Scopes: grantScopes(kind.family())}, nil
	}
	if body.ClientID != "" {
		return spec{}, creds.GrantRequest{}, errClientIDPublic
	}
	// handleDeviceGrant admits only a family marotteApp names.
	req, _ := marotteApp(kind.family())
	return s, req, nil
}

// writeGrantStartError answers a refused start. Every refusal is a non-2xx: a
// 2xx is read as a started grant.
func writeGrantStartError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	switch {
	case errors.Is(err, forgewire.ErrDeviceBusy):
		httpserver.WriteJSONStatus(w, http.StatusTooManyRequests,
			httpreply.ErrorJSON("too many sign-ins are in progress. Finish or cancel one, then try again"))
	case errors.Is(err, errClientIDNeeded), errors.Is(err, errClientIDPublic):
		httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(err.Error(), codeClientIDInvalid))
	case errors.Is(err, errWebBaseInvalid):
		httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(err.Error(), codeWebBaseInvalid))
	case errors.Is(err, errHostInvalid), errors.Is(err, errProxyInvalid):
		httpreply.BadRequest(w, err.Error())
	case writeMutationError(w, err):
	default:
		writeOpsError(w, r, err)
	}
}

// handleGrantPoll takes its deadline at entry, so the sign-in after an approval answers before the browser stops waiting.
func (h *HTTPHandler) handleGrantPoll(w http.ResponseWriter, r *http.Request) {
	deadline := h.manager.deadlines.from(time.Now())
	handle, ok := grantIDOf(w, r)
	if !ok {
		return
	}
	id, done, err := h.manager.pollGrant(r.Context(), deadline, handle)
	switch {
	case r.Context().Err() != nil:
	case done:
		httpserver.WriteJSON(w, PollResult{Status: stateComplete, ForgeID: id})
	case err == nil:
		httpserver.WriteJSON(w, PollResult{Status: statePending})
	default:
		httpserver.WriteJSON(w, pollRefused(err))
	}
}

// pollRefused is a device sign-in that ended without an account.
func pollRefused(err error) PollResult {
	res := PollResult{Status: statusError, Error: logsafe.Field(err.Error())}
	if ferr, ok := errors.AsType[*forgeapi.Error](err); ok {
		res.Error, res.Code = logsafe.Field(sentenceOf(ferr)), ferr.Code
		switch ferr.Code {
		case forgeapi.CodeGrantDenied:
			res.Status = grantDenied
		case forgeapi.CodeGrantExpired:
			res.Status = grantExpired
		}
	}
	switch {
	case errors.Is(err, forgewire.ErrDeviceNotFound):
		res.Error, res.Code = "no sign-in is in progress under that id. Start it again", codeGrantNotFound
	case errors.Is(err, errSignInTimedOut):
		res.Code = codeSignInTimedOut
	case errors.Is(err, errConnectionBusy):
		res.Code = codeConnectionBusy
	}
	return res
}

// It answers 204 whether or not the id named one, so a repeated cancel is not an error.
func (h *HTTPHandler) handleGrantCancel(w http.ResponseWriter, r *http.Request) {
	id, ok := grantIDOf(w, r)
	if !ok {
		return
	}
	h.manager.cancelGrant(id)
	w.WriteHeader(http.StatusNoContent)
}

func grantIDOf(w http.ResponseWriter, r *http.Request) (string, bool) {
	var body struct {
		GrantID string `json:"grant_id"`
	}
	if err := httpserver.DecodeJSONInto(w, r, &body, httpserver.MaxJSONBody); err != nil {
		httpreply.BadRequest(w, "invalid json")
		return "", false
	}
	if body.GrantID == "" {
		httpreply.BadRequest(w, "missing grant_id")
		return "", false
	}
	return body.GrantID, true
}
