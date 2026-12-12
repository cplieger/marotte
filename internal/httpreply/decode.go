package httpreply

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"reflect"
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
	if ct := r.Header.Get("Content-Type"); ct != "" &&
		!strings.HasPrefix(ct, MIMETypeJSON) {
		slog.Debug("httpreply: decode bad content-type",
			"method", r.Method, "path", routePath(r), "content_type", logsafe.Field(ct))
		BadRequest(w, "expected "+MIMETypeJSON)
		return false
	}
	if err := DecodeJSONInto(w, r, v, httpserver.MaxJSONBody); err != nil {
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

// DecodeJSONInto is httpserver.DecodeJSONInto admitting a Unicode noncharacter, raw or escaped, which a listed file
// name, a file or a pasted prompt can hold; every marotte request body goes through it. httpserver v3.0.0-dev.24
// refuses one with no opt-out, and its next dev tag stops refusing them: delete this copy for it then.
// Its error is the *http.MaxBytesError past maxBytes, io.EOF for an empty or blank body or a top-level null into
// a struct, httpserver.ErrUnknownField, httpserver.ErrTrailingData, or jsonx.Unmarshal's own.
func DecodeJSONInto(w http.ResponseWriter, r *http.Request, v any, maxBytes int64) error {
	httpserver.LimitBody(w, r, maxBytes)
	data, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	value := bytes.Trim(data, " \t\r\n")
	if len(value) == 0 || string(value) == "null" && pointsAtStruct(v) {
		return io.EOF
	}
	if err := jsonx.Unmarshal(data, v, jsonx.Limits{MaxBytes: len(data), RefuseUnknownFields: true}); err != nil {
		switch {
		case errors.Is(err, jsonx.ErrTrailingData):
			return httpserver.ErrTrailingData
		case errors.Is(err, jsonx.ErrUnknownField):
			return fmt.Errorf("%w: %w", httpserver.ErrUnknownField, jsonx.ErrUnknownField)
		}
		return err
	}
	return nil
}

// pointsAtStruct reports a non-nil pointer v whose pointer chain ends at a struct. seen stops a pointer type that
// points at itself.
func pointsAtStruct(v any) bool {
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Pointer || rv.IsNil() {
		return false
	}
	t := rv.Type().Elem()
	for seen := map[reflect.Type]bool{}; t.Kind() == reflect.Pointer && !seen[t]; t = t.Elem() {
		seen[t] = true
	}
	return t.Kind() == reflect.Struct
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
