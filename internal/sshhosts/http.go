package sshhosts

import (
	"errors"
	"net/http"

	"github.com/cplieger/go/httpserver"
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
	mux.Handle("/api/ssh/keys/{name}", noStore(h.handleKey))
	mux.Handle("/api/ssh/hosts", noStore(h.handleHosts))
	mux.Handle("/api/ssh/hosts/{alias}", noStore(h.handleHost))
	mux.Handle("/api/ssh/hosts/{alias}/{op}", noStore(h.handleHostOp))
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
	v, err := h.svc.List(r.Context())
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	httpserver.WriteJSON(w, v)
}

// keyRequest is POST /api/ssh/keys: a present private_key, even empty, asks for an import.
type keyRequest struct {
	PrivateKey *string `json:"private_key"`
	Name       string  `json:"name"`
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
		k, err = h.svc.ImportKey(r.Context(), req.Name, []byte(*req.PrivateKey))
	}
	if err != nil {
		h.writeError(w, r, err)
		return
	}
	httpserver.WriteJSONStatus(w, http.StatusCreated, k)
}

func (h *HTTPHandler) handleKey(w http.ResponseWriter, r *http.Request) {
	if !httpreply.RequireMethod(w, r, http.MethodDelete) {
		return
	}
	if err := h.svc.DeleteKey(r.Context(), r.PathValue("name")); err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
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
	if err := h.svc.RemoveHost(r.Context(), r.PathValue("alias")); err != nil {
		h.writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

type trustRequest struct {
	Fingerprints []string `json:"fingerprints"`
}

func (h *HTTPHandler) handleHostOp(w http.ResponseWriter, r *http.Request) {
	op := r.PathValue("op")
	if op != "scan" && op != "trust" && op != "check" {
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
	switch op {
	case "scan":
		v, err = h.svc.Scan(r.Context(), alias)
	case "trust":
		var req trustRequest
		if !httpreply.DecodeJSON(w, r, &req) {
			return
		}
		v, err = h.svc.Trust(r.Context(), alias, req.Fingerprints)
	default:
		v, err = h.svc.Check(r.Context(), alias)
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
	{ErrAliasTaken, ReasonAliasTaken, http.StatusConflict},
	{ErrHandWritten, ReasonHandWritten, http.StatusConflict},
	{ErrUnknownAlias, ReasonUnknownAlias, http.StatusNotFound},
	{ErrJumpInUse, ReasonJumpInUse, http.StatusConflict},
	{ErrKeyExists, ReasonKeyExists, http.StatusConflict},
	{ErrUnknownKey, ReasonUnknownKey, http.StatusNotFound},
	{ErrKeyInUse, ReasonKeyInUse, http.StatusConflict},
	{ErrConfigUnreadable, ReasonConfigUnreadable, http.StatusConflict},
	{ErrSSHUnavailable, ReasonSSHUnavailable, http.StatusServiceUnavailable},
	{ErrResolveFailed, ReasonResolveFailed, http.StatusBadGateway},
	{ErrKeyMoved, ReasonKeyMoved, http.StatusConflict},
	{ErrStateMoved, ReasonStateMoved, http.StatusConflict},
}

func (h *HTTPHandler) writeError(w http.ResponseWriter, r *http.Request, err error) {
	if r.Context().Err() != nil {
		return
	}
	if inv, ok := errors.AsType[*InvalidError](err); ok {
		httpreply.BadRequestFields(w, "invalid request", inv.Fields)
		return
	}
	for _, ref := range refusals {
		if !errors.Is(err, ref.err) {
			continue
		}
		// The sentinel's own text: a wrapped cause can name a path or carry ssh's output.
		body := Refusal{Error: ref.err.Error(), Code: ref.code}
		if inUse, ok := errors.AsType[*InUseError](err); ok {
			body.UsedBy = inUse.UsedBy
		}
		if moved, ok := errors.AsType[*StateMovedError](err); ok {
			body.Scan = &moved.Scan
		}
		if ref.code == ReasonSSHUnavailable {
			h.svc.logger.Warn("ssh: the OpenSSH client is not installed", "path", logsafe.Field(r.URL.Path))
		}
		httpserver.WriteJSONStatus(w, ref.status, body)
		return
	}
	httpreply.ServerError(w, "the SSH directory could not be read or written", err)
}
