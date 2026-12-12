package httpreply

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/jsonx"
	"github.com/cplieger/marotte/internal/logsafe"
)

// DecodeJSON is the shared three-step JSON decode prelude: check
// Content-Type, cap body at httpserver.MaxJSONBody via MaxBytesReader, and
// distinguish an oversize request (413) from a malformed body (400).
// Returns true when v was populated successfully; false when an error
// response has already been written to w.
func DecodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSON(w, r, v, httpserver.DecodeJSONInto)
}

// DecodeStoredText is DecodeJSON through DecodeStoredTextInto, for a body that sends back text the client loaded.
func DecodeStoredText(w http.ResponseWriter, r *http.Request, v any) bool {
	return decodeJSON(w, r, v, DecodeStoredTextInto)
}

// DecodeStoredTextInto is httpserver.DecodeJSONInto for a body whose strings carry text the client loaded from
// disk or a store and sends back: it admits a Unicode noncharacter, which is valid text a file can hold (jsonx
// Limits.RefuseNoncharacters), and makes every other refusal. v points at a struct. Its error is io.EOF for an
// empty, blank or null body, the *http.MaxBytesError past maxBytes, or jsonx.Unmarshal's.
func DecodeStoredTextInto(w http.ResponseWriter, r *http.Request, v any, maxBytes int64) error {
	httpserver.LimitBody(w, r, maxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if value := bytes.Trim(data, " \t\r\n"); len(value) == 0 || string(value) == "null" {
		return io.EOF
	}
	return jsonx.Unmarshal(data, v, jsonx.Limits{MaxBytes: len(data), RefuseUnknownFields: true})
}

func decodeJSON(w http.ResponseWriter, r *http.Request, v any,
	decode func(http.ResponseWriter, *http.Request, any, int64) error,
) bool {
	if ct := r.Header.Get("Content-Type"); ct != "" &&
		!strings.HasPrefix(ct, MIMETypeJSON) {
		slog.Debug("httpreply: decode bad content-type",
			"method", r.Method, "path", routePath(r), "content_type", logsafe.Field(ct))
		BadRequest(w, "expected "+MIMETypeJSON)
		return false
	}
	// decode caps, decodes and rejects trailing data but writes nothing, so the
	// 413/400 split and the envelope are written here.
	if err := decode(w, r, v, httpserver.MaxJSONBody); err != nil {
		if refuseTooLarge(w, r, err) {
			return false
		}
		slog.Debug("httpreply: decode invalid json",
			"method", r.Method, "path", routePath(r), "error", logsafe.Field(err.Error()))
		BadRequest(w, "invalid json")
		return false
	}
	return true
}

// routePath is the request's route pattern path for a log line, never the raw path: a path segment can be a
// credential (an MCP App mount id, a preview token). The raw path is kept only for a request no mux routed.
func routePath(r *http.Request) string {
	if i := strings.Index(r.Pattern, "/"); i >= 0 {
		return r.Pattern[i:]
	}
	return logsafe.Field(r.URL.Path)
}

// refuseTooLarge reports whether err is the body-size refusal
// (*http.MaxBytesError), writing the 413 and the Warn line when it is and
// nothing when it is not. Every decode door shares it so the oversize taxonomy
// — status, client-visible message and log line — has one owner; what the doors
// disagree about is the malformed-body policy, which stays at each of them.
func refuseTooLarge(w http.ResponseWriter, r *http.Request, err error) bool {
	maxErr, ok := errors.AsType[*http.MaxBytesError](err)
	if !ok {
		return false
	}
	slog.Warn("httpreply: decode body too large",
		"method", r.Method, "path", routePath(r),
		"limit", httpserver.MaxJSONBody, "error", maxErr)
	httpserver.WriteJSONStatus(w, http.StatusRequestEntityTooLarge,
		map[string]string{jsonKeyError: "request body too large"})
	return true
}
