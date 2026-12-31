package testsupport

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cplieger/go/core/sealed"
	"github.com/cplieger/go/sqlitestore"
	"github.com/cplieger/marotte/internal/settings"
)

// Settings is a store in memory that holds text, the body of a PATCH, over the defaults.
func Settings(t testing.TB, text string) *settings.Store {
	t.Helper()
	s := settings.InMemory(settings.AgentDirs{})
	Set(t, s, text)
	return s
}

// Set saves text, the body of a PATCH, in s.
func Set(t testing.TB, s *settings.Store, text string) {
	t.Helper()
	var patch map[string]json.RawMessage
	err := json.Unmarshal([]byte(text), &patch)
	if err == nil {
		_, err = s.Patch(t.Context(), settings.ByPage, patch)
	}
	if err != nil {
		t.Fatalf("save the settings %s: %v", text, err)
	}
}

// UnreadSettings is a store whose marotte.db is not open: nobody knows what was chosen, and nothing can be saved.
func UnreadSettings(t testing.TB) *settings.Store {
	t.Helper()
	return settings.Open(t.Context(), shutFile{}, settings.AgentDirs{}, settings.Past{HasData: true})
}

type shutFile struct{}

var errShut = errors.New("marotte.db is not open in this test")

func (shutFile) Read(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	return errShut
}

func (shutFile) Save(context.Context, func(context.Context, *sqlitestore.Tx) error) error {
	return errShut
}
func (shutFile) Err() error { return errShut }

func (shutFile) DB() (*sqlitestore.DB, error) { return nil, errShut }

// CallSettings sends one call below /api/settings/ to s, from marotte's page or from a program, with tag in If-Match
// where it is not empty, and answers the status and the body.
func CallSettings(t testing.TB, s *settings.Store, page bool, method, path, tag, body string) (status int, answer map[string]any) {
	t.Helper()
	h, err := s.Handler(sealed.New([32]byte{1}))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), method, "/api/settings/"+path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if page {
		r.Header.Set("Origin", "http://marotte.test")
	}
	if tag != "" {
		r.Header.Set("If-Match", `"`+tag+`"`)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &answer); err != nil {
			t.Fatalf("%s %s = %d %s: %v", method, path, rec.Code, rec.Body, err)
		}
	}
	return rec.Code, answer
}

// Confirm is a person's yes to the settings of s as they are.
func Confirm(t testing.TB, s *settings.Store) {
	t.Helper()
	_, list := CallSettings(t, s, true, http.MethodGet, "sections", "", "")
	tag, _ := list["tag"].(string)
	if status, answer := CallSettings(t, s, true, http.MethodPost, "confirm", tag, ""); status != http.StatusNoContent {
		t.Fatalf("settings.confirm = %d %v", status, answer)
	}
}
