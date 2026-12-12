package httpreply

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/go/jsonx"
)

// TestDecodeJSON_ReportsWhetherTheHandlerMayProceed pins the return value every handler branches
// on, in both directions: true only when v was populated, false only with a response written.
func TestDecodeJSON_ReportsWhetherTheHandlerMayProceed(t *testing.T) {
	type payload struct {
		Name string `json:"name"`
	}

	t.Run("a well-formed body decodes and leaves the response untouched", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(`{"name":"marotte"}`))
		req.Header.Set("Content-Type", MIMETypeJSON)
		rec := httptest.NewRecorder()

		var got payload
		if !DecodeJSON(rec, req, &got) {
			t.Fatalf("DecodeJSON(valid body) = false, want true (body %q)", `{"name":"marotte"}`)
		}
		if got.Name != "marotte" {
			t.Errorf("decoded name = %q, want %q", got.Name, "marotte")
		}
		if rec.Body.Len() != 0 {
			t.Errorf("DecodeJSON wrote %q on the success path, want nothing", rec.Body.String())
		}
	})

	t.Run("a malformed body is refused with 400", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(`{not json`))
		req.Header.Set("Content-Type", MIMETypeJSON)
		rec := httptest.NewRecorder()

		var got payload
		if DecodeJSON(rec, req, &got) {
			t.Fatalf("DecodeJSON(%q) = true, want false", `{not json`)
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
		if !strings.Contains(rec.Body.String(), "invalid json") {
			t.Errorf("body = %q, want it to name the invalid json", rec.Body.String())
		}
	})

	t.Run("a non-JSON content type is refused before the body is read", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/test", strings.NewReader(`{"name":"marotte"}`))
		req.Header.Set("Content-Type", "text/plain")
		rec := httptest.NewRecorder()

		var got payload
		if DecodeJSON(rec, req, &got) {
			t.Fatalf("DecodeJSON(text/plain) = true, want false")
		}
		if rec.Code != http.StatusBadRequest {
			t.Errorf("status = %d, want %d", rec.Code, http.StatusBadRequest)
		}
		if got.Name != "" {
			t.Errorf("decoded name = %q, want the destination untouched", got.Name)
		}
	})
}

// TestDecodeStoredTextInto_AdmitsANoncharacterAndRefusesTheRest pins the one refusal it drops from
// httpserver.DecodeJSONInto: a Unicode noncharacter, raw or escaped, decodes; every other refusal stays.
func TestDecodeStoredTextInto_AdmitsANoncharacterAndRefusesTheRest(t *testing.T) {
	type doc struct {
		Content string `json:"content"`
	}
	for _, c := range []struct {
		name, body, want string
		wantErr          error
	}{
		{name: "raw U+FFFF", body: "{\"content\":\"a\uffffb\"}", want: "a\uffffb"},
		{name: "escaped U+FFFF", body: `{"content":"a\uffffb"}`, want: "a\uffffb"},
		{name: "raw U+FDD0", body: "{\"content\":\"a\ufdd0b\"}", want: "a\ufdd0b"},
		{name: "empty", body: "", wantErr: io.EOF},
		{name: "blank", body: " \n", wantErr: io.EOF},
		{name: "null", body: "null", wantErr: io.EOF},
		{name: "unknown member", body: `{"content":"x","mode":1}`, wantErr: jsonx.ErrUnknownField},
		{name: "trailing data", body: `{"content":"x"} {}`, wantErr: jsonx.ErrTrailingData},
		{name: "invalid UTF-8", body: "{\"content\":\"a\xffb\"}", wantErr: jsonx.ErrInvalidUTF8},
		{name: "lone surrogate", body: `{"content":"a\ud800b"}`, wantErr: jsonx.ErrInvalidUTF8},
		{name: "malformed", body: `{not json`, wantErr: jsonx.ErrMalformed},
	} {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPut, "/api/test", strings.NewReader(c.body))
			got := doc{Content: "untouched"}
			err := DecodeStoredTextInto(httptest.NewRecorder(), req, &got, 1<<10)
			if c.wantErr != nil {
				if !errors.Is(err, c.wantErr) {
					t.Fatalf("DecodeStoredTextInto(%q) = %v, want %v", c.body, err, c.wantErr)
				}
				return
			}
			if err != nil || got.Content != c.want {
				t.Fatalf("DecodeStoredTextInto(%q) = %v, content %q; want nil, %q", c.body, err, got.Content, c.want)
			}
		})
	}

	t.Run("past the cap", func(t *testing.T) {
		body := `{"content":"` + strings.Repeat("a", 64) + `"}`
		req := httptest.NewRequest(http.MethodPut, "/api/test", strings.NewReader(body))
		var got doc
		err := DecodeStoredTextInto(httptest.NewRecorder(), req, &got, 16)
		if _, ok := errors.AsType[*http.MaxBytesError](err); !ok {
			t.Fatalf("DecodeStoredTextInto(64-byte content, cap 16) = %v, want *http.MaxBytesError", err)
		}
	})
}

func TestDecodeStoredText_ProceedsOnANoncharacterAndWrites400OnAnUnknownMember(t *testing.T) {
	type doc struct {
		Content string `json:"content"`
	}
	req := httptest.NewRequest(http.MethodPatch, "/api/test", strings.NewReader(`{"content":"a\uffffb"}`))
	req.Header.Set("Content-Type", MIMETypeJSON)
	rec := httptest.NewRecorder()
	var got doc
	if !DecodeStoredText(rec, req, &got) || got.Content != "a\uffffb" {
		t.Fatalf("DecodeStoredText(noncharacter) = false or content %q (%s), want true and %q", got.Content, rec.Body, "a\uffffb")
	}

	req = httptest.NewRequest(http.MethodPatch, "/api/test", strings.NewReader(`{"content":"x","mode":1}`))
	req.Header.Set("Content-Type", MIMETypeJSON)
	rec = httptest.NewRecorder()
	if DecodeStoredText(rec, req, &got) {
		t.Fatal("DecodeStoredText(unknown member) = true, want false")
	}
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid json") {
		t.Errorf("unknown member answered %d %q, want 400 invalid json", rec.Code, rec.Body)
	}
}
