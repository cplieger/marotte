package command

import (
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/subject/subjecttest"
	"github.com/cplieger/marotte/internal/testsupport"
)

func (b *tabBus) all() []marotte.ServerEvent {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]marotte.ServerEvent(nil), b.events...)
}

// Every path the membership coordinator mutates the open-tab set through publishes one `tabs` stamped
// frame, and none when it writes the value the set already holds.
func TestSubjectWriters_Tabs(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	mem, _, bus := newTabbedMembership(t, store)
	seedChatNamed(t, store, "c-a", "A")
	seedChatNamed(t, store, "c-b", "B")
	var a, b, spec marotte.TabSubject
	open := func(t *testing.T, want marotte.OpenTab) marotte.TabSubject {
		t.Helper()
		opened, err := mem.OpenTab(t.Context(), want, "op-open")
		if err != nil {
			t.Errorf("OpenTab(%+v): %v", want, err)
		}
		return opened.Subject
	}
	specTab := marotte.OpenTab{Kind: marotte.TabKindSpec, Ref: "/workspace/.kiro/specs/ci"}
	pin := func(t *testing.T) {
		if _, err := mem.setPinned(t.Context(), b.ID, true, nil, "op-pin"); err != nil {
			t.Errorf("setPinned: %v", err)
		}
	}
	reorder := func(t *testing.T) {
		if _, err := mem.reorderTabs(t.Context(), []string{b.ID, a.ID, spec.ID}, "op-drag"); err != nil {
			t.Errorf("reorderTabs: %v", err)
		}
	}
	nest := func(t *testing.T) {
		if _, _, err := mem.reparent(t.Context(), spec.ID, a.ID, "op-nest"); err != nil {
			t.Errorf("reparent: %v", err)
		}
	}
	closeB := func(t *testing.T) {
		if _, _, err := mem.closeTab(t.Context(), b.ID, "op-close", true, nil); err != nil {
			t.Errorf("closeTab: %v", err)
		}
	}
	subjecttest.Writers(t, subject.KindTabs, bus.all, []subjecttest.Mutation{
		{
			Name:   "open a chat tab",
			Change: func(t *testing.T) { a = open(t, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-a"}) },
			Same:   func(t *testing.T) { open(t, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-a"}) },
		},
		{
			Name:   "open a second chat tab",
			Change: func(t *testing.T) { b = open(t, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-b"}) },
			Same:   func(t *testing.T) { open(t, marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-b"}) },
		},
		{
			Name:   "open a spec tab",
			Change: func(t *testing.T) { spec = open(t, specTab) },
			Same:   func(t *testing.T) { open(t, specTab) },
		},
		{Name: "pin", Change: pin, Same: pin},
		{Name: "reorder", Change: reorder, Same: reorder},
		{Name: "reparent", Change: nest, Same: nest},
		{Name: "close", Change: closeB, Same: closeB},
	})
}
