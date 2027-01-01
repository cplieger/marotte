package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
)

type fakeKey struct {
	err   error
	state marotte.KeyFile
	begun int
}

func (k *fakeKey) Fault() marotte.KeyFault { return k.state.Fault }

func (k *fakeKey) State(context.Context) (marotte.KeyFile, error) { return k.state, k.err }

func (k *fakeKey) BeginAnew(context.Context) error { k.begun++; return k.err }

func TestHandleKeyFile(t *testing.T) {
	k := &fakeKey{state: marotte.KeyFile{Fault: marotte.KeyMissing, Path: "/config/keys/marotte.key", GitAccounts: 2}}
	s := &Server{keyFile: k}
	get := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		s.handleKeyFile(rec, httptest.NewRequest(http.MethodGet, "/api/key-file", http.NoBody))
		return rec
	}
	if rec := get(); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"fault":"key_file_missing","path":"/config/keys/marotte.key","reason":"","later_key_at":0,"kiro_sign_ins":0,"api_keys":0,"git_accounts":2`) {
		t.Errorf("GET = %d %s", rec.Code, rec.Body)
	}
	k.err = errors.New("the disk is gone")
	if rec := get(); rec.Code != http.StatusServiceUnavailable || strings.Contains(rec.Body.String(), "gone") {
		t.Errorf("GET of what cannot be counted = %d %s", rec.Code, rec.Body)
	}
}

func TestHandleNewKey_TakesAPerson(t *testing.T) {
	k := &fakeKey{}
	s := &Server{keyFile: k}
	post := func(page bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest(http.MethodPost, "/api/key-file/new", http.NoBody)
		if page {
			r.Header.Set("Origin", "http://marotte.test")
		}
		rec := httptest.NewRecorder()
		s.handleNewKey(rec, r)
		return rec
	}
	if rec := post(false); rec.Code != http.StatusForbidden || k.begun != 0 {
		t.Errorf("a program = %d, %d new keys; want 403 and none", rec.Code, k.begun)
	}
	if rec := post(true); rec.Code != http.StatusNoContent || k.begun != 1 {
		t.Errorf("a person = %d %s", rec.Code, rec.Body)
	}
	k.err = store.ErrKeyFits
	if rec := post(true); rec.Code != http.StatusConflict {
		t.Errorf("with a key that fits = %d, want 409", rec.Code)
	}
	k.err = errors.New("the disk is full")
	if rec := post(true); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "the disk is full") {
		t.Errorf("a key that was not made = %d %s", rec.Code, rec.Body)
	}
}

func TestHandleHealth_NamesTheKeyFile(t *testing.T) {
	k := &fakeKey{}
	s := &Server{keyFile: k}
	s.ready.Store(true)
	for fault, want := range map[marotte.KeyFault]int{
		marotte.KeyFine: http.StatusOK, marotte.KeyMissing: http.StatusServiceUnavailable, marotte.KeyForeign: http.StatusServiceUnavailable,
	} {
		k.state.Fault = fault
		rec, got := probeHealth(t, s)
		if rec.Code != want || slices.Contains(got.Reasons, string(fault)) != (want != http.StatusOK) {
			t.Errorf("%q = %d %v, want %d with its name", fault, rec.Code, got.Reasons, want)
		}
	}
}
