package forges

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/cplieger/forgeapi/connect"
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
	// codeGrantNotFound answers a poll for a sign-in this server does not
	// hold: never started, already answered, cancelled, or swept past its
	// expiry.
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
	spec, req, err := h.grantFor(kind, &body)
	if err == nil {
		_, err = settingsOf(&spec, standingUsable)
	}
	var cn *connect.Connector
	if err == nil {
		cn, err = h.manager.connector(&spec)
	}
	var dev connect.Device
	if err == nil {
		dev, err = cn.StartDevice(r.Context(), ownerCaller, &connect.Draft{Key: spec.ID, Connection: connectionFor(&spec)}, req)
	}
	if err != nil {
		writeGrantStartError(w, r, err)
		return
	}
	h.devices.add(dev.Handle, &spec, dev.Expires)
	httpserver.WriteJSON(w, DeviceFlowResponse{
		UserCode: dev.UserCode, VerificationURI: dev.VerificationURI, GrantID: dev.Handle,
		Interval:  int(dev.Interval / time.Second),
		ExpiresIn: int(time.Until(dev.Expires).Round(time.Second) / time.Second),
	})
}

// grantFor is the connection a start signs in and the application it signs in
// with: Marotte's own on the public instance, the body's anywhere else.
func (*HTTPHandler) grantFor(kind Kind, body *grantBody) (connectionSpec, creds.GrantRequest, error) {
	rec, err := body.record(kind, body.Host)
	if err != nil {
		return connectionSpec{}, creds.GrantRequest{}, err
	}
	if rec.Host != kind.defaultHost() {
		if body.ClientID == "" {
			return connectionSpec{}, creds.GrantRequest{}, errClientIDNeeded
		}
		rec.OAuthClientID = body.ClientID
		return rec, creds.GrantRequest{ClientID: body.ClientID, Scopes: grantScopes(kind.family())}, nil
	}
	if body.ClientID != "" {
		return connectionSpec{}, creds.GrantRequest{}, errClientIDPublic
	}
	// handleDeviceGrant admits only a family marotteApp names.
	req, _ := marotteApp(kind.family())
	return rec, req, nil
}

// writeGrantStartError answers a refused start. Every refusal is a non-2xx: a
// 2xx is read as a started grant.
func writeGrantStartError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	switch {
	case errors.Is(err, connect.ErrDeviceBusy):
		httpserver.WriteJSONStatus(w, http.StatusTooManyRequests, httpreply.ErrorJSON(errTooManyGrants.Error()))
	case errors.Is(err, errClientIDNeeded), errors.Is(err, errClientIDPublic):
		httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(err.Error(), codeClientIDInvalid))
	case errors.Is(err, errWebBaseInvalid):
		httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(err.Error(), codeWebBaseInvalid))
	case errors.Is(err, errHostInvalid), errors.Is(err, errProxyInvalid), errors.Is(err, errProxySOCKS5H),
		errors.Is(err, errGitLabAPIBase):
		httpreply.BadRequest(w, err.Error())
	case errors.Is(err, errSettingsTooLarge), errors.Is(err, connect.ErrDraftInvalid):
		httpserver.WriteJSONStatus(w, http.StatusBadRequest, httpreply.ErrorJSONWithCode(err.Error(), codeConnectionInvalid))
	case writeMutationError(w, err):
	default:
		writeOpsError(w, r, err)
	}
}

var errTooManyGrants = errors.New("forges: too many sign-ins are in progress. Finish or cancel one, then try again")

// handleGrantPoll reads the sign-in's state, which connect's poller keeps,
// and saves the connection once the person approved it. Its deadline is taken
// at entry, so the save answers before the browser stops waiting. A refusal
// that ends the sign-in is a terminal status, which the client stops on; a
// failure the sign-in survives is a non-2xx, which the client backs off from
// and polls again.
func (h *HTTPHandler) handleGrantPoll(w http.ResponseWriter, r *http.Request) {
	deadline := h.manager.deadlines.from(time.Now())
	handle, ok := grantIDOf(w, r)
	if !ok {
		return
	}
	res, err := h.pollGrant(r.Context(), deadline, handle)
	switch {
	case r.Context().Err() != nil:
	case err != nil:
		writeLoginError(w, r, err)
	default:
		httpserver.WriteJSON(w, res)
	}
}

func (h *HTTPHandler) pollGrant(ctx context.Context, deadline time.Time, handle string) (PollResult, error) {
	spec, ok := h.devices.get(handle)
	if !ok {
		return notFound(), nil
	}
	cn, err := h.manager.connector(&spec)
	if err != nil {
		return PollResult{}, err
	}
	dev, err := cn.ReadDevice(ownerCaller, handle)
	if err != nil {
		h.devices.forget(handle)
		return notFound(), nil
	}
	switch dev.State {
	case connect.DevicePolling:
		return PollResult{Status: statePending}, nil
	case connect.DeviceSaved:
		h.devices.forget(handle)
		return PollResult{Status: stateComplete, ForgeID: spec.ID}, nil
	case connect.DeviceEnded:
		h.devices.forget(handle)
		return endedResult(dev.Err), nil
	case connect.DeviceGranted:
	}
	_, err = h.manager.signIn(ctx, deadline, &spec, connect.Credential{Device: handle})
	switch {
	case err == nil, errors.Is(err, connect.ErrGrantConsumed):
		h.devices.forget(handle)
		return PollResult{Status: stateComplete, ForgeID: spec.ID}, nil
	// connect holds the granted credential until a save commits, so the next
	// poll saves a sign-in whose browser walked away.
	case ctx.Err() != nil, survivable(err):
		return PollResult{}, err
	}
	h.devices.forget(handle)
	return signInFailed(err), nil
}

// survivable reports whether a granted sign-in's save may be sent again: the
// grant stays held, and a save whose outcome is unknown is decided by its
// resend.
func survivable(err error) bool {
	if ferr, ok := errors.AsType[*forgeapi.Error](err); ok {
		return ferr.Retryable || ferr.Kind == forgeapi.KindTransient || ferr.Kind == forgeapi.KindRateLimited ||
			ferr.Code == forgeapi.CodeOutcomeUnknown
	}
	return errors.Is(err, errSignInTimedOut) || errors.Is(err, errConnectionBusy) ||
		errors.Is(err, connect.ErrConnectionBusy) || errors.Is(err, errConnectionUnusable)
}

func notFound() PollResult {
	return PollResult{Status: statusError, Error: errGrantNotFound.Error(), Code: codeGrantNotFound}
}

var errGrantNotFound = errors.New("forges: no device sign-in in progress under that id")

// endedResult is the terminal status of a sign-in connect ended with err.
func endedResult(err error) PollResult {
	res := PollResult{Status: statusError, Error: "the sign-in ended"}
	if ferr, ok := errors.AsType[*forgeapi.Error](err); ok {
		res.Error, res.Code = logsafe.Field(ferr.Error()), ferr.Code
		switch ferr.Code {
		case forgeapi.CodeGrantDenied:
			res.Status = grantDenied
		case forgeapi.CodeGrantExpired:
			res.Status = grantExpired
		}
		return res
	}
	if errors.Is(err, connect.ErrConnectionChanged) {
		res.Error, res.Code = errConnectionChanged.Error(), codeConnectionChanged
	}
	return res
}

// signInFailed is the terminal status of a granted sign-in whose save was
// refused.
func signInFailed(err error) PollResult {
	res := PollResult{Status: statusError, Error: logsafe.Field(err.Error())}
	if ferr, ok := errors.AsType[*forgeapi.Error](err); ok {
		res.Code = ferr.Code
	}
	if errors.Is(err, errConnectionChanged) || errors.Is(err, connect.ErrConnectionChanged) {
		res.Error, res.Code = errConnectionChanged.Error(), codeConnectionChanged
	}
	return res
}

// It answers 204 whether or not the id named one, so a repeated cancel is not an error.
func (h *HTTPHandler) handleGrantCancel(w http.ResponseWriter, r *http.Request) {
	handle, ok := grantIDOf(w, r)
	if !ok {
		return
	}
	if spec, held := h.devices.get(handle); held {
		h.devices.forget(handle)
		if cn, err := h.manager.connector(&spec); err == nil {
			_ = cn.CancelDevice(ownerCaller, handle)
		}
	}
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
