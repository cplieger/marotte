package testsupport

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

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
