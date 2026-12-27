package server

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject/subjecttest"
	"github.com/cplieger/marotte/internal/tabs"
)

// A GET /api/tabs held at its encoder blocks none of the tab store's mutations.
func TestBlockedEncoder_Tabs(t *testing.T) {
	s, st := newTabsServer(t)
	var a, b, listed marotte.TabSubject
	open := func(spec marotte.OpenTab, into *marotte.TabSubject) func(t *testing.T) {
		return func(t *testing.T) {
			sub, _, _, err := st.Open(t.Context(), spec)
			if err != nil {
				t.Errorf("Open(%+v): %v", spec, err)
			}
			*into = sub
		}
	}
	step := func(name string, fn func(t *testing.T) error) func(t *testing.T) {
		return func(t *testing.T) {
			if err := fn(t); err != nil {
				t.Errorf("%s: %v", name, err)
			}
		}
	}
	pin := step("SetPinned", func(t *testing.T) error {
		_, err := st.SetPinned(t.Context(), b.ID, true, nil)
		return err
	})
	reorder := step("Reorder", func(t *testing.T) error {
		_, err := st.Reorder(t.Context(), []string{listed.ID, b.ID, a.ID})
		return err
	})
	nest := step("Reparent", func(t *testing.T) error {
		_, err := st.Reparent(t.Context(), b.ID, a.ID)
		return err
	})
	closeA := step("Close", func(t *testing.T) error {
		_, _, _, err := st.Close(t.Context(), a.ID, nil, map[string]tabs.RecentFacts{})
		return err
	})
	chatA := marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-a"}
	specB := marotte.OpenTab{Kind: marotte.TabKindSpec, Ref: "/workspace/.kiro/specs/ci"}
	listed, _, _, err := st.Open(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-listed"})
	if err != nil {
		t.Fatalf("Setup: open a listed tab: %v", err)
	}
	subjecttest.BlockedRead(t, http.HandlerFunc(s.handleTabs), func() *http.Request {
		return httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/tabs", http.NoBody)
	}, []subjecttest.Mutation{
		{Name: "open a chat tab", Change: open(chatA, &a), Same: open(chatA, &a)},
		{Name: "open a spec tab", Change: open(specB, &b), Same: open(specB, &b)},
		{Name: "pin", Change: pin, Same: pin},
		{Name: "reorder", Change: reorder, Same: reorder},
		{Name: "reparent", Change: nest, Same: nest},
		{Name: "close", Change: closeA, Same: closeA},
	})
}
