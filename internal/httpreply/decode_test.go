package httpreply

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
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

// Each bool door proceeds on a noncharacter and writes its 400 on an unknown member.
func TestDecodeDoors_ProceedOnANoncharacterAndWrite400OnAnUnknownMember(t *testing.T) {
	type doc struct {
		Content string `json:"content"`
	}
	doors := map[string]func(http.ResponseWriter, *http.Request, any) bool{
		"DecodeJSON":         DecodeJSON,
		"DecodeBodyOptional": DecodeBodyOptional,
		"DecodeBody": func(w http.ResponseWriter, r *http.Request, v any) bool {
			return DecodeBody(w, r, v, "invalid json")
		},
	}
	for name, decode := range doors {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPatch, "/api/test", strings.NewReader(`{"content":"a\uffffb"}`))
			req.Header.Set("Content-Type", MIMETypeJSON)
			rec := httptest.NewRecorder()
			var got doc
			if !decode(rec, req, &got) || got.Content != "a\uffffb" {
				t.Fatalf("%s(noncharacter) = false or content %q (%s), want true and %q", name, got.Content, rec.Body, "a\uffffb")
			}

			req = httptest.NewRequest(http.MethodPatch, "/api/test", strings.NewReader(`{"content":"x","mode":1}`))
			req.Header.Set("Content-Type", MIMETypeJSON)
			rec = httptest.NewRecorder()
			if decode(rec, req, &got) {
				t.Fatalf("%s(unknown member) = true, want false", name)
			}
			if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid json") {
				t.Errorf("unknown member answered %d %q, want 400 invalid json", rec.Code, rec.Body)
			}
		})
	}
}
