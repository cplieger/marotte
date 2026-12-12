package httpreply

import (
	"bytes"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/go/slogx/capture"
)

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	buf := &bytes.Buffer{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	return buf
}

func TestNamedResponseHelpers(t *testing.T) {
	tests := []struct {
		call     func(http.ResponseWriter)
		name     string
		wantBody string
		wantCode int
	}{
		{
			name:     "BadRequest",
			call:     func(w http.ResponseWriter) { BadRequest(w, "bad input") },
			wantCode: http.StatusBadRequest,
			wantBody: `{"error":"bad input"}`,
		},
		{
			name:     "Forbidden",
			call:     func(w http.ResponseWriter) { Forbidden(w, "origin not allowed") },
			wantCode: http.StatusForbidden,
			wantBody: `{"error":"origin not allowed"}`,
		},
		{
			name:     "NotFound",
			call:     func(w http.ResponseWriter) { NotFound(w, "no such chat") },
			wantCode: http.StatusNotFound,
			wantBody: `{"error":"no such chat"}`,
		},
		{
			name:     "Conflict",
			call:     func(w http.ResponseWriter) { Conflict(w, "busy") },
			wantCode: http.StatusConflict,
			wantBody: `{"error":"busy"}`,
		},
		{
			name:     "MethodNotAllowed",
			call:     func(w http.ResponseWriter) { MethodNotAllowed(w, http.MethodPost) },
			wantCode: http.StatusMethodNotAllowed,
			wantBody: `{"error":"method not allowed"}`,
		},
		{
			name:     "InternalError",
			call:     func(w http.ResponseWriter) { InternalError(w, os.ErrPermission) },
			wantCode: http.StatusInternalServerError,
			wantBody: `{"error":"internal error"}`,
		},
		{
			name:     "InternalError_nil_err",
			call:     func(w http.ResponseWriter) { InternalError(w, nil) },
			wantCode: http.StatusInternalServerError,
			wantBody: `{"error":"internal error"}`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tt.call(rec)
			if rec.Code != tt.wantCode {
				t.Errorf("%s status = %d, want %d", tt.name, rec.Code, tt.wantCode)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tt.wantBody {
				t.Errorf("%s body = %q, want %q", tt.name, got, tt.wantBody)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("%s Content-Type = %q, want application/json", tt.name, ct)
			}
			if xcto := rec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
				t.Errorf("%s X-Content-Type-Options = %q, want nosniff", tt.name, xcto)
			}
		})
	}
}

type errWriter struct{ hdr http.Header }

func (e *errWriter) Header() http.Header {
	if e.hdr == nil {
		e.hdr = http.Header{}
	}
	return e.hdr
}
func (*errWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }
func (*errWriter) WriteHeader(int)           {}

func TestWriteRawJSON_passes_bytes_through_verbatim(t *testing.T) {
	tests := []struct {
		name string
		data []byte
	}{
		{"object", []byte(`{"ok":true}`)},
		{"array", []byte(`[1,2,3]`)},
		{"scalar", []byte(`42`)},
		{"null", []byte(`null`)},
		{"string literal", []byte(`"hello"`)},
		{"empty", []byte{}},
		{"nested whitespace preserved", []byte(`{ "a" :   1 }`)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			WriteRawJSON(rec, tt.data)
			if rec.Code != http.StatusOK {
				t.Errorf("WriteRawJSON(%q) status = %d, want 200", string(tt.data), rec.Code)
			}
			if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
				t.Errorf("WriteRawJSON(%q) Content-Type = %q, want application/json", string(tt.data), ct)
			}
			if xcto := rec.Header().Get("X-Content-Type-Options"); xcto != "nosniff" {
				t.Errorf("WriteRawJSON(%q) X-Content-Type-Options = %q, want nosniff", string(tt.data), xcto)
			}
			if got := rec.Body.Bytes(); !bytes.Equal(got, tt.data) {
				t.Errorf("WriteRawJSON(%q) body = %q, want %q", string(tt.data), string(got), string(tt.data))
			}
		})
	}
}

func TestWriteRawJSON_write_failure_logs_and_does_not_panic(t *testing.T) {
	buf := captureSlog(t)
	defer func() {
		if r := recover(); r != nil {
			t.Errorf("WriteRawJSON panicked on writer error: %v", r)
		}
	}()
	WriteRawJSON(&errWriter{}, []byte(`{"x":1}`))
	if !strings.Contains(buf.String(), "raw json write failed") {
		t.Errorf("write failure: want debug log, got %q", buf.String())
	}
}

func TestWriteRawJSON_no_log_on_success(t *testing.T) {
	buf := captureSlog(t)
	WriteRawJSON(httptest.NewRecorder(), []byte(`{"k":1}`))
	if strings.Contains(buf.String(), "raw json write failed") {
		t.Errorf("clean write: want no log, got %q", buf.String())
	}
}

func TestInternalError_logs_cause_when_nonnil(t *testing.T) {
	buf := captureSlog(t)
	rec := httptest.NewRecorder()
	InternalError(rec, os.ErrPermission)
	if !strings.Contains(buf.String(), "httpreply: internal error") {
		t.Errorf("InternalError(err): want error log, got %q", buf.String())
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("InternalError status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}

func TestInternalError_does_not_log_when_nil(t *testing.T) {
	buf := captureSlog(t)
	rec := httptest.NewRecorder()
	InternalError(rec, nil)
	if strings.Contains(buf.String(), "httpreply: internal error") {
		t.Errorf("InternalError(nil): want no error log, got %q", buf.String())
	}
	if rec.Code != http.StatusInternalServerError {
		t.Errorf("InternalError(nil) status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
}

// TestDecodeBodyOptional_ProceedsWhenTheBodyIsAdvisory pins the bodies this door waves through,
// leaving the response untouched.
func TestDecodeBodyOptional_ProceedsWhenTheBodyIsAdvisory(t *testing.T) {
	type payload struct {
		Repo string `json:"repo"`
	}

	tests := []struct {
		name     string
		body     string
		wantRepo string
	}{
		{name: "absent", body: ""},
		{name: "valid", body: `{"repo":"marotte"}`, wantRepo: "marotte"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/git/push", strings.NewReader(tt.body))
			rec := httptest.NewRecorder()

			var got payload
			if !DecodeBodyOptional(rec, req, &got) {
				t.Fatalf("DecodeBodyOptional(%q) = false, want true", tt.body)
			}
			if got.Repo != tt.wantRepo {
				t.Errorf("DecodeBodyOptional(%q) left repo = %q, want %q", tt.body, got.Repo, tt.wantRepo)
			}
			if rec.Body.Len() != 0 {
				t.Errorf("DecodeBodyOptional(%q) wrote %q, want nothing", tt.body, rec.Body.String())
			}
		})
	}
}

// A malformed body lost whatever it named, so proceeding would act on the zero value.
func TestDecodeBodyOptional_RefusesAMalformedBody(t *testing.T) {
	for _, body := range []string{`{not json`, `{"repo":"marotte"`, `{"repo":"marotte"}{"repo":"other"}`} {
		t.Run(body, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/api/git/push", strings.NewReader(body))
			rec := httptest.NewRecorder()

			var got struct {
				Repo string `json:"repo"`
			}
			if DecodeBodyOptional(rec, req, &got) {
				t.Fatalf("DecodeBodyOptional(%q) = true, want false", body)
			}
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid json") {
				t.Errorf("DecodeBodyOptional(%q) wrote %d %s, want 400 invalid json", body, rec.Code, rec.Body.String())
			}
		})
	}
}

// TestDecodeBodyOptional_RefusesAnOversizeBody asserts that the server stopped reading before the value
// arrived, so proceeding would act on a body it never saw.
func TestDecodeBodyOptional_RefusesAnOversizeBody(t *testing.T) {
	var got struct {
		Repo string `json:"repo"`
	}
	body := `{"repo":"` + strings.Repeat("A", int(httpserver.MaxJSONBody)) + `"}`
	buf := captureSlog(t)
	req := httptest.NewRequest(http.MethodPost, "/api/git/push", strings.NewReader(body))
	rec := httptest.NewRecorder()

	if DecodeBodyOptional(rec, req, &got) {
		t.Fatalf("DecodeBodyOptional(%d-byte body, cap %d) = true, want false", len(body), httpserver.MaxJSONBody)
	}
	if got.Repo != "" {
		t.Errorf("DecodeBodyOptional(oversize) left repo = %q, want it empty", got.Repo)
	}
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("DecodeBodyOptional(oversize) status = %d, want %d", rec.Code, http.StatusRequestEntityTooLarge)
	}
	if !strings.Contains(rec.Body.String(), "request body too large") {
		t.Errorf("DecodeBodyOptional(oversize) body = %q, want it to name the refusal", rec.Body.String())
	}
	if !strings.Contains(buf.String(), "httpreply: decode body too large") {
		t.Errorf("DecodeBodyOptional(oversize) logged %q, want the too-large Warn line", buf.String())
	}
}

// TestRefuse_WritesMarottesEnvelopeForHttpserverRefusals pins the body httpserver's gates and
// Recoverer write through Refuse and RefuseHost: marotte's {"error"} key with the code and the
// request id, never httpserver v3's {"message"} envelope.
func TestRefuse_WritesMarottesEnvelopeForHttpserverRefusals(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	withID := req.WithContext(httpserver.WithRequestID(req.Context(), "rid1"))
	tests := []struct {
		name     string
		handler  http.Handler
		wantBody string
		wantCode int
	}{
		{
			name: "recovered panic",
			handler: httpserver.Recoverer(httpserver.WithRecoverResponder(Refuse))(
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }),
			),
			wantCode: http.StatusInternalServerError,
			wantBody: `{"error":"internal error","code":"internal_error","request_id":"rid1"}`,
		},
		{
			name: "host refusal",
			handler: mustHostPolicy(t).Middleware()(
				http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("refused host reached the handler") }),
			),
			wantCode: http.StatusForbidden,
			wantBody: `{"error":"` + MsgHostNotAllowed + `","code":"host_not_allowed","request_id":"rid1"}`,
		},
	}
	captureSlog(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			tc.handler.ServeHTTP(rec, withID)
			if rec.Code != tc.wantCode {
				t.Errorf("status = %d, want %d", rec.Code, tc.wantCode)
			}
			if got := strings.TrimSpace(rec.Body.String()); got != tc.wantBody {
				t.Errorf("body = %s, want %s", got, tc.wantBody)
			}
		})
	}
}

func mustHostPolicy(t *testing.T) *httpserver.HostPolicy {
	t.Helper()
	policy, invalid := httpserver.ParseHostList([]string{"marotte.example.com"}, httpserver.WithHostResponder(RefuseHost))
	if len(invalid) > 0 {
		t.Fatalf("invalid entries at %v", invalid)
	}
	return policy
}

func TestRouteTimeout_AnswersAnExpiredRouteInMarottesEnvelope(t *testing.T) {
	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
		w.WriteHeader(http.StatusOK)
	})
	req := httptest.NewRequest(http.MethodPost, "/api/sync", http.NoBody)
	req = req.WithContext(httpserver.WithRequestID(req.Context(), "digestRequest1"))
	rec := httptest.NewRecorder()

	RouteTimeout(slow, 10*time.Millisecond, "digest timed out").ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("expired route = %d %q, want 503 as JSON", rec.Code, rec.Header().Get("Content-Type"))
	}
	if got, want := strings.TrimSpace(rec.Body.String()), `{"error":"digest timed out","code":"timeout","request_id":"digestRequest1"}`; got != want {
		t.Errorf("expired route body = %s, want %s", got, want)
	}
}
