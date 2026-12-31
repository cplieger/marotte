package sshhosts

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
)

// maxKeyBody caps POST /api/ssh/keys: a private key of at most 16 KiB, JSON-escaped.
const maxKeyBody = 32 << 10

// HTTPHandler serves a Service under /api/ssh. No answer carries private key bytes, and none may be cached.
type HTTPHandler struct {
	svc *Service
}

// NewHTTPHandler returns the /api/ssh routes over svc.
func NewHTTPHandler(svc *Service) *HTTPHandler { return &HTTPHandler{svc: svc} }

// RegisterRoutes installs the /api/ssh mux entries.
func (h *HTTPHandler) RegisterRoutes(mux *http.ServeMux) {
	mux.Handle("/api/ssh", noStore(h.handleView))
	mux.Handle("/api/ssh/keys", noStore(h.handleKeys))
	mux.Handle("/api/ssh/hosts", noStore(h.handleHosts))
	mux.Handle("/api/ssh/hosts/{alias}", noStore(h.handleHost))
	mux.Handle("/api/ssh/hosts/{alias}/{op}", noStore(h.handleHostOp))
}

// Off answers every /api/ssh route while marotte cannot use the SSH directory, for the reason Err.
type Off struct{ Err error }

// RegisterRoutes installs the refusal.
func (o Off) RegisterRoutes(mux *http.ServeMux) {
	why := o.Err.Error()
	if de, ok := errors.AsType[*dirError](o.Err); ok && de.Detail != "" && !strings.Contains(de.Reason, " ") {
		why = de.Detail // without the code in front, which is for the log
	}
	refuse := noStore(func(w http.ResponseWriter, _ *http.Request) {
		httpserver.WriteJSONStatus(w, http.StatusServiceUnavailable, Refusal{
			Error: "SSH hosts are off: " + why + ". marotte looks again when it starts.", Code: reasonOff,
		})
	})
	mux.Handle("/api/ssh", refuse)
	mux.Handle("/api/ssh/", refuse)
}

func noStore(fn http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		fn(w, r)
	})
}

func (h *HTTPHandler) handleView(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodGet) {
		return
	}
	v, err := h.svc.list(r.Context())
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, v)
}

// keyRequest is POST /api/ssh/keys: an absent private_key generates, a string (even empty) imports. RawMessage
// keeps null apart from absent, which a *string would merge into a generate.
type keyRequest struct {
	Name       string          `json:"name"`
	PrivateKey json.RawMessage `json:"private_key"`
}

func (h *HTTPHandler) handleKeys(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodPost) {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxKeyBody)
	var req keyRequest
	if !httpreply.DecodeJSON(w, r, &req) {
		return
	}
	var (
		k   Key
		err error
	)
	if req.PrivateKey == nil {
		k, err = h.svc.GenerateKey(r.Context(), req.Name)
	} else {
		var pem string
		if req.PrivateKey[0] != '"' || json.Unmarshal(req.PrivateKey, &pem) != nil {
			httpreply.BadRequestFields(w, "invalid request",
				[]httpreply.FieldError{{Field: fieldPrivateKey, Error: errPrivateKeyNotString}})
			return
		}
		k, err = h.svc.importKey(r.Context(), req.Name, []byte(pem))
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	httpserver.WriteJSONStatus(w, http.StatusCreated, k)
}

func (h *HTTPHandler) handleHosts(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodPost) {
		return
	}
	var in HostInput
	if !httpreply.DecodeJSON(w, r, &in) {
		return
	}
	v, err := h.svc.SaveHost(r.Context(), &in)
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, v)
}

func (h *HTTPHandler) handleHost(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodDelete) {
		return
	}
	revision := r.URL.Query().Get("revision")
	if err := validRevision(revision); err != nil {
		httpreply.BadRequestFields(w, "invalid request", []httpreply.FieldError{{Field: "revision", Error: err.Error()}})
		return
	}
	if err := h.svc.removeHost(r.Context(), r.PathValue("alias"), revision); err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// The host operations under /api/ssh/hosts/{alias}/.
const (
	opScan  = "scan"
	opTrust = "trust"
	opCheck = "check"
)

// hostOpRequest is a Trust or Check body. HostPattern is the known_hosts name the confirming scan read, so a
// request whose alias now resolves elsewhere is refused before any connection.
type hostOpRequest struct {
	HostPattern  string   `json:"host_pattern"`
	Fingerprints []string `json:"fingerprints"`
}

func (h *HTTPHandler) handleHostOp(w http.ResponseWriter, r *http.Request) {
	op := r.PathValue("op")
	if op != opScan && op != opTrust && op != opCheck {
		httpreply.NotFound(w, "unknown SSH host operation")
		return
	}
	if !httpreply.RequireMethod(w, r, http.MethodPost) {
		return
	}
	alias := r.PathValue("alias")
	var (
		v   any
		err error
	)
	var req hostOpRequest
	if op != opScan && !httpreply.DecodeJSON(w, r, &req) {
		return
	}
	switch op {
	case opScan:
		v, err = h.svc.scan(r.Context(), alias)
	case opTrust:
		v, err = h.svc.trust(r.Context(), alias, req.HostPattern, req.Fingerprints)
	default:
		v, err = h.svc.check(r.Context(), alias, req.HostPattern)
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, v)
}

// refusals maps each sentinel a Service method answers to its status and code.
var refusals = []struct {
	err    error
	code   Reason
	status int
}{
	{errAliasTaken, ReasonAliasTaken, http.StatusConflict},
	{errHandWritten, ReasonHandWritten, http.StatusConflict},
	{errUnknownAlias, ReasonUnknownAlias, http.StatusNotFound},
	{errJumpInUse, ReasonJumpInUse, http.StatusConflict},
	{errHostMoved, ReasonHostMoved, http.StatusConflict},
	{errRemoveUnverified, ReasonRemoveUnverified, http.StatusInternalServerError},
	{errConfigUnreadable, ReasonConfigUnreadable, http.StatusConflict},
	{errOverridden, ReasonOverridden, http.StatusConflict},
	{errConfigMismatch, ReasonConfigMismatch, http.StatusConflict},
	{errConfigUnsupported, ReasonConfigUnsupported, http.StatusConflict},
	{errConfigTooLarge, ReasonConfigTooLarge, http.StatusConflict},
	{errConfigChanged, ReasonConfigChanged, http.StatusConflict},
	{errConfigConflict, ReasonConfigConflict, http.StatusConflict},
	{errIncludeMissing, ReasonIncludeMissing, http.StatusConflict},
	{errConfigWriteFailed, ReasonConfigWriteFailed, http.StatusInternalServerError},
	{errSSHUnavailable, ReasonSSHUnavailable, http.StatusServiceUnavailable},
	{errResolveFailed, ReasonResolveFailed, http.StatusBadGateway},
	{errKeyMoved, ReasonKeyMoved, http.StatusConflict},
	{errKeyUnusable, ReasonKeyUnusable, http.StatusConflict},
	{errStateMoved, ReasonStateMoved, http.StatusConflict},
	{errTargetMoved, ReasonTargetMoved, http.StatusConflict},
	{errNotPinned, ReasonNotPinned, http.StatusConflict},
	{errSSHDirMoved, ReasonSSHDirMoved, http.StatusConflict},
	{errChangedDuringCheck, ReasonConfigChangedDuringCheck, http.StatusConflict},
	{errLookupIncomplete, ReasonLookupIncomplete, http.StatusConflict},
}

func (h *HTTPHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	if inv, ok := errors.AsType[*invalidError](err); ok {
		httpreply.BadRequestFields(w, "invalid request", inv.Fields)
		return
	}
	if pe, ok := errors.AsType[*keyPublishError](err); ok {
		h.writeKeyRefusal(w, pe)
		return
	}
	for _, ref := range refusals {
		if !errors.Is(err, ref.err) {
			continue
		}
		// The sentinel's own text: a wrapped cause can name a path or carry ssh's output.
		body := refusalBody(ref.err, ref.code, err)
		if ref.code == ReasonSSHUnavailable {
			h.svc.logger.Warn("ssh: the OpenSSH client is not installed", "path", logsafe.Field(r.URL.Path))
		}
		httpserver.WriteJSONStatus(w, ref.status, body)
		return
	}
	httpreply.ServerError(w, "the SSH directory could not be read or written", err)
}

// refusalBody is the answer for sentinel with the detail fields err's typed errors carry.
func refusalBody(sentinel error, code Reason, err error) Refusal {
	body := Refusal{Error: sentinel.Error(), Code: code}
	if inUse, ok := errors.AsType[*inUseError](err); ok {
		body.UsedBy = inUse.UsedBy
	}
	if big, ok := errors.AsType[*configTooLargeError](err); ok {
		body.File = big.File
	}
	if moved, ok := errors.AsType[*hostMovedError](err); ok {
		body.Revision = moved.Revision
	}
	if unv, ok := errors.AsType[*removeUnverifiedError](err); ok {
		body.File = unv.File
	}
	if ie, ok := errors.AsType[*includeError](err); ok {
		body.Step, body.Surviving, body.ConflictFile, body.Observed = ie.Step, ie.Surviving, ie.ConflictFile, ie.Observed
		body.Mapping, body.MappingDetail = ie.Mapping, ie.MappingDetail
	}
	if ov, ok := errors.AsType[*overriddenError](err); ok {
		body.Fields = wireFields(ov.Fields)
	}
	if cm, ok := errors.AsType[*configMismatchError](err); ok {
		body.Fields = wireFields(cm.Fields)
	}
	checkRefusalDetail(&body, err)
	return body
}

func wireFields(fields []httpreply.FieldError) []FieldError {
	out := make([]FieldError, 0, len(fields))
	for _, f := range fields {
		out = append(out, FieldError{Field: f.Field, Error: f.Error})
	}
	return out
}

// checkRefusalDetail fills body with the detail fields of the config and host-key check errors err carries.
func checkRefusalDetail(body *Refusal, err error) {
	if un, ok := errors.AsType[*unsupportedError](err); ok {
		body.Alias, body.File, body.Line, body.Directive = un.Alias, un.File, un.Line, un.Directive
		body.Criterion, body.Detail = un.Criterion, un.Reason
	}
	if ur, ok := errors.AsType[*unreadableFileError](err); ok {
		body.File = ur.File
	}
	if ku, ok := errors.AsType[*keyUnusableError](err); ok {
		body.Ref, body.Status = ku.Ref, ku.Status
	}
	if cd, ok := errors.AsType[*changedDuringCheckError](err); ok {
		body.File = cd.File
		if cd.Published {
			body.Step = stepPublished
		}
	}
	if moved, ok := errors.AsType[*stateMovedError](err); ok {
		body.Scan = &moved.Scan
	}
	if moved, ok := errors.AsType[*targetMovedError](err); ok {
		body.HostPattern = moved.HostPattern
	}
	if li, ok := errors.AsType[*lookupIncompleteError](err); ok {
		body.Source, body.Detail = li.Source, li.Reason
	}
}

// keyRefusals is each key publication code's status and message.
var keyRefusals = map[Reason]struct {
	msg    error
	status int
}{
	ReasonKeyExists:             {ErrKeyExists, http.StatusConflict},
	ReasonKeyStorageUnsupported: {errKeyStorageUnsupported, http.StatusConflict},
	ReasonKeyWriteFailed:        {errKeyWriteFailed, http.StatusInternalServerError},
	ReasonKeyWriteUncertain:     {errKeyWriteUncertain, http.StatusInternalServerError},
}

func (h *HTTPHandler) writeKeyRefusal(w http.ResponseWriter, pe *keyPublishError) {
	ref, ok := keyRefusals[pe.Code]
	if !ok {
		httpreply.ServerError(w, "the SSH directory could not be read or written", pe)
		return
	}
	if ref.status >= http.StatusInternalServerError {
		h.svc.logger.Error("ssh: key write failed", "code", string(pe.Code), "visible", pe.Visible, "error", pe.Err)
	}
	httpserver.WriteJSONStatus(w, ref.status, Refusal{Error: ref.msg.Error(), Code: pe.Code, Visible: pe.Visible})
}
