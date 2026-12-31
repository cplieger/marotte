package settings

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/cplieger/go/sqlitestore/storetest"
	"github.com/cplieger/marotte/internal/marotte"
)

func isClosed(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

func TestConfirm_NothingIsDeletedBefore(t *testing.T) {
	f := newFile(t)
	s := Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
	var events int
	s.OnSave(func(context.Context, marotte.ServerEvent) { events++ })
	check := func(when string, s *Store, want bool) {
		t.Helper()
		if _, days := s.DaysKept(t.Context()); days != want || s.PrunesStepLogs(t.Context()) != want || s.Effective().Confirmed != want ||
			s.Effective().Confirmed != want || s.Now().SupervisedDefault == want || isClosed(s.WhenStarted()) != want {
			t.Errorf("%s: days %v, prunes %v, confirmed %v, shown %v, supervised %v, told %v; want %v for all but supervised",
				when, days, s.PrunesStepLogs(t.Context()), s.Effective().Confirmed, s.Effective().Confirmed, s.Now().SupervisedDefault, isClosed(s.WhenStarted()), want)
		}
	}
	check("with data from before", s, false)
	if !s.KeepsClosed() || !s.Known() {
		t.Errorf("KeepsClosed %v, Known %v; want both", s.KeepsClosed(), s.Known())
	}
	mustPatch(t, s, `{"chat_retention_days": 0}`)
	check("after a change", s, false)
	check("at the next start", Open(t.Context(), f, AgentDirs{}, Past{HasData: true}), false)

	undo := storetest.RefuseSaves(t, f.db, errors.New("the disk is full"))
	if status, _, _ := call(t, s, true, http.MethodPost, "confirm", tagOf(t, s, "sections"), ""); status < 500 {
		t.Errorf("a yes on a full disk = %d", status)
	}
	undo()
	check("after a confirmation that was not saved", s, false)

	seen := tagOf(t, s, "sections")
	mustPatch(t, s, `{"chat_retention_days": 7}`)
	if status, a, _ := call(t, s, true, http.MethodPost, "confirm", seen, ""); status != http.StatusPreconditionFailed || a.Code != "stale_version" {
		t.Errorf("a yes to other values than those of now = %d %s, want stale_version", status, a.Code)
	}
	check("after a yes to what is no longer there", s, false)

	events = 0
	confirm(t, s)
	confirm(t, s)
	if events != 2 {
		t.Errorf("%d events, want one for each", events)
	}
	f.run(t, "delete from settingsapi_shorter")
	s = Open(t.Context(), f, AgentDirs{}, Past{HasData: true})
	check("confirmed twice", s, true)
	check("at the start after it", Open(t.Context(), f, AgentDirs{}, Past{HasData: true}), true)

	unasked := Past{HasData: true, Unasked: true}
	undo = storetest.RefuseSaves(t, f.db, errors.New("the disk is full"))
	if s := Open(t.Context(), f, AgentDirs{}, unasked); s.Known() || s.Effective().Confirmed {
		t.Errorf("chats nobody saw, on a full disk: known %v, confirmed %v; want neither", s.Known(), s.Effective().Confirmed)
	}
	undo()
	check("chats nobody saw", Open(t.Context(), f, AgentDirs{}, unasked), false)
	check("a new installation", Open(t.Context(), newFile(t), AgentDirs{}, Past{}), true)
}
