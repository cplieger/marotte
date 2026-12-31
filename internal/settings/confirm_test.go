package settings

import (
	"context"
	"errors"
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
		if _, days := s.DaysKept(); days != want || s.PrunesStepLogs() != want || s.Confirmed() != want ||
			s.Effective().Confirmed != want || s.StartsSupervised() == want || isClosed(s.WhenConfirmed()) != want {
			t.Errorf("%s: days %v, prunes %v, confirmed %v, shown %v, supervised %v, told %v; want %v for all but supervised",
				when, days, s.PrunesStepLogs(), s.Confirmed(), s.Effective().Confirmed, s.StartsSupervised(), isClosed(s.WhenConfirmed()), want)
		}
	}
	check("with data from before", s, false)
	if !s.KeepsClosed() || !s.Known() {
		t.Errorf("KeepsClosed %v, Known %v; want both", s.KeepsClosed(), s.Known())
	}
	mustPatch(t, s, `{"chat_retention_days": 0}`)
	check("after a change", s, false)
	check("at the next start", Open(t.Context(), f, AgentDirs{}, Past{HasData: true}), false)

	undo := storetest.RefuseSaves(t, f.DB, errors.New("the disk is full"))
	if err := s.Confirm(t.Context()); err == nil {
		t.Error("Confirm = nil on a full disk")
	}
	undo()
	check("after a confirmation that was not saved", s, false)

	events = 0
	for range 2 {
		if err := s.Confirm(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	check("confirmed twice", s, true)
	if events != 2 {
		t.Errorf("%d events, want one for each", events)
	}
	check("at the start after it", Open(t.Context(), f, AgentDirs{}, Past{HasData: true}), true)

	unasked := Past{HasData: true, Unasked: true}
	undo = storetest.RefuseSaves(t, f.DB, errors.New("the disk is full"))
	if s := Open(t.Context(), f, AgentDirs{}, unasked); s.Known() || s.Confirmed() {
		t.Errorf("chats nobody saw, on a full disk: known %v, confirmed %v; want neither", s.Known(), s.Confirmed())
	}
	undo()
	check("chats nobody saw", Open(t.Context(), f, AgentDirs{}, unasked), false)
	check("a new installation", Open(t.Context(), newFile(t), AgentDirs{}, Past{}), true)
}
