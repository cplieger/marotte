package agent

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/translate"
)

func profileSwitchesOf(t *testing.T, entries []marotte.Entry) []marotte.EntryProfileSwitched {
	t.Helper()
	var out []marotte.EntryProfileSwitched
	for i := range entries {
		if entries[i].Kind != marotte.EntryKindProfileSwitched {
			continue
		}
		var p marotte.EntryProfileSwitched
		if err := json.Unmarshal(entries[i].Payload, &p); err != nil {
			t.Fatalf("decode profile_switched %q: %v", entries[i].ID, err)
		}
		out = append(out, p)
	}
	return out
}

// pickProfile is set_security_profile's move of chatID to to.
func pickProfile(t *testing.T, h *Runtime, chatID marotte.ChatID, to string) {
	t.Helper()
	if _, _, err := h.MoveChatProfile(t.Context(), chatID, to); err != nil {
		t.Errorf("MoveChatProfile(%s, %s) = %v", chatID, to, err)
	}
}

func TestMoveChatProfile_AnIdlePickRecordsOneLineAtOnce(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.SecurityProfile = "A", policyfile.ProfileTrusted
		return true
	})
	finishedTurn(t, h, "c1")

	pickProfile(t, h, "c1", policyfile.ProfileReadOnly)

	entries := logOf(t, cs, "c1")
	got := profileSwitchesOf(t, entries)
	want := []marotte.EntryProfileSwitched{{From: policyfile.ProfileTrusted, To: policyfile.ProfileReadOnly}}
	if !slices.Equal(got, want) {
		t.Fatalf("profile_switched entries = %+v, want %+v", got, want)
	}
	if last := entries[len(entries)-1]; last.Kind != marotte.EntryKindProfileSwitched {
		t.Errorf("the newest entry is %s, want the profile_switched line after the finished turn", last.Kind)
	}
}

// profiledChat is a chat on Trusted with one finished turn and an open session.
func profiledChat(t *testing.T) (*Runtime, *sharedBridge) {
	t.Helper()
	h, _ := reopenFixture(t)
	setChatProfile(t, h, "c1", policyfile.ProfileTrusted)
	finishedTurn(t, h, "c1")
	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("Setup: open c1: %v", err)
	}
	return h, sb
}

func profilesOf(t *testing.T, h *Runtime) (picked, running string) {
	t.Helper()
	c, _, err := h.chatStore.Lookup(t.Context(), "c1")
	if err != nil {
		t.Fatalf("Lookup: %v", err)
	}
	return c.SecurityProfile, c.RunningProfile
}

func linesOf(t *testing.T, h *Runtime) []marotte.EntryProfileSwitched {
	t.Helper()
	cs, _ := h.chatStore.(*testChatStore)
	return profileSwitchesOf(t, logOf(t, cs, "c1"))
}

// The session goes on under the profile it opened with while anything holds it, and the record says so; the line stands
// where the next session takes the new one.
func TestMoveChatProfile_AnOpenSessionRunsItsProfileUntilItsNextOne(t *testing.T) {
	t.Parallel()
	for name, hold := range map[string]func(h *Runtime) (release func()){
		"a turn": func(h *Runtime) func() {
			h.coord.WireTurnStart(t.Context(), "c1", translate.TurnStartFrame{})
			return func() { h.coord.WireTurnEnd(t.Context(), "c1", marotte.StopReasonEndTurn) }
		},
		"a workflow's step": func(h *Runtime) func() {
			h.coord.turns.holdStep("c1", "step-1")
			return func() { h.coord.turns.endStep("c1", "step-1") }
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, first := profiledChat(t)
			release := hold(h)

			pickProfile(t, h, "c1", policyfile.ProfileGuarded)
			pickProfile(t, h, "c1", policyfile.ProfileReadOnly)

			if picked, running := profilesOf(t, h); picked != policyfile.ProfileReadOnly || running != policyfile.ProfileTrusted {
				t.Errorf("while it is held: picked %q, running %q; want %q, %q", picked, running, policyfile.ProfileReadOnly, policyfile.ProfileTrusted)
			}
			if got := linesOf(t, h); len(got) != 0 {
				t.Errorf("lines while it is held = %+v, want none", got)
			}
			release()
			awaitNextGeneration(t, h, "c1", first)
			if picked, running := profilesOf(t, h); picked != policyfile.ProfileReadOnly || running != "" {
				t.Errorf("on the next session: picked %q, running %q; want %q alone", picked, running, policyfile.ProfileReadOnly)
			}
			want := []marotte.EntryProfileSwitched{{From: policyfile.ProfileTrusted, To: policyfile.ProfileReadOnly}}
			if got := linesOf(t, h); !slices.Equal(got, want) {
				t.Errorf("lines on the next session = %+v, want %+v", got, want)
			}
		})
	}
}

func TestMoveChatProfile_APickTakenBackBeforeTheNextSessionRecordsNoLine(t *testing.T) {
	t.Parallel()
	h, first := profiledChat(t)
	h.coord.turns.holdStep("c1", "step-1")

	pickProfile(t, h, "c1", policyfile.ProfileReadOnly)
	pickProfile(t, h, "c1", policyfile.ProfileTrusted)

	if picked, running := profilesOf(t, h); picked != policyfile.ProfileTrusted || running != "" {
		t.Errorf("picked %q, running %q; want %q alone", picked, running, policyfile.ProfileTrusted)
	}
	h.coord.turns.endStep("c1", "step-1")
	awaitNextGeneration(t, h, "c1", first)
	if got := linesOf(t, h); len(got) != 0 {
		t.Errorf("lines = %+v, want none", got)
	}
}

// A session that opened with the profile from before a pick leaves the pick waiting for the one after it.
func TestLandProfile_APickMadeWhileTheSessionOpenedGoesOnWaiting(t *testing.T) {
	t.Parallel()
	h, _ := profiledChat(t)
	h.coord.turns.holdStep("c1", "step-1")
	pickProfile(t, h, "c1", policyfile.ProfileGuarded)
	pickProfile(t, h, "c1", policyfile.ProfileReadOnly)

	h.coord.landProfile(t.Context(), "c1", policyfile.ProfileGuarded)

	if picked, running := profilesOf(t, h); picked != policyfile.ProfileReadOnly || running != policyfile.ProfileGuarded {
		t.Errorf("picked %q, running %q; want %q waiting on %q", picked, running, policyfile.ProfileReadOnly, policyfile.ProfileGuarded)
	}
	want := []marotte.EntryProfileSwitched{{From: policyfile.ProfileTrusted, To: policyfile.ProfileGuarded}}
	if got := linesOf(t, h); !slices.Equal(got, want) {
		t.Errorf("lines = %+v, want %+v", got, want)
	}
}

func TestMoveChatProfile_AnUnstartedChatRecordsNoLine(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.SecurityProfile = "A", policyfile.ProfileTrusted
		return true
	})

	pickProfile(t, h, "c1", policyfile.ProfileReadOnly)

	if got := logOf(t, cs, "c1"); len(got) != 0 {
		t.Errorf("log after a pick on an unstarted chat = %+v, want no entry", got)
	}
}

// pickOnGet makes a pick of to when the store's nth Get from now runs. Where the caller holds the moves' lock there,
// the pick waits for it in its own goroutine, as a second device's would, instead of deadlocking inside it; the
// returned channel closes once the pick is done.
func pickOnGet(t *testing.T, h *Runtime, cs *testChatStore, chatID marotte.ChatID, nth int, to string) <-chan struct{} {
	t.Helper()
	picked := make(chan struct{})
	n := 0
	hook := func(marotte.ChatID) {
		if n++; n < nth {
			return
		}
		cs.onLookup.Store(nil)
		pick := func() {
			defer close(picked)
			pickProfile(t, h, chatID, to)
		}
		if !h.coord.profileMoves.TryLock() {
			go pick()
			return
		}
		h.coord.profileMoves.Unlock()
		pick()
	}
	cs.onLookup.Store(&hook)
	return picked
}

func awaitPick(t *testing.T, picked <-chan struct{}) {
	t.Helper()
	select {
	case <-picked:
	case <-time.After(5 * time.Second):
		t.Fatal("the injected pick never finished")
	}
}

// Two picks between turns, the second made while the first files its line, file their lines in the order they moved
// the header.
func TestMoveChatProfile_IdlePicksFileTheirLinesInTheOrderTheyMoved(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.SecurityProfile = "A", policyfile.ProfileTrusted
		return true
	})
	finishedTurn(t, h, "c1")

	// The first pick's only Get is its append's.
	picked := pickOnGet(t, h, cs, "c1", 1, policyfile.ProfileReadOnly)
	pickProfile(t, h, "c1", policyfile.ProfileGuarded)
	awaitPick(t, picked)

	got := profileSwitchesOf(t, logOf(t, cs, "c1"))
	want := []marotte.EntryProfileSwitched{
		{From: policyfile.ProfileTrusted, To: policyfile.ProfileGuarded},
		{From: policyfile.ProfileGuarded, To: policyfile.ProfileReadOnly},
	}
	if !slices.Equal(got, want) {
		t.Errorf("profile_switched entries in log order = %+v, want %+v", got, want)
	}
}

func TestMoveChatProfile_WritesOnlyThatChatsHeader(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	for _, id := range []marotte.ChatID{"c1", "c2"} {
		_, _ = cs.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
			c.SecurityProfile = policyfile.ProfileTrusted
			return true
		})
	}

	found, changed, err := h.MoveChatProfile(t.Context(), "c1", policyfile.ProfileReadOnly)

	if err != nil || !found || !changed {
		t.Fatalf("MoveChatProfile = found %v, changed %v, %v; want a found, changed chat", found, changed, err)
	}
	for id, want := range map[marotte.ChatID]string{"c1": policyfile.ProfileReadOnly, "c2": policyfile.ProfileTrusted} {
		if rec, _, _ := cs.Lookup(t.Context(), id); rec.SecurityProfile != want {
			t.Errorf("%s security_profile = %q, want %q", id, rec.SecurityProfile, want)
		}
	}
}

func TestMoveChatProfile_TheSameProfileChangesNothing(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.SecurityProfile = "A", policyfile.ProfileTrusted
		return true
	})
	finishedTurn(t, h, "c1")

	found, changed, err := h.MoveChatProfile(t.Context(), "c1", policyfile.ProfileTrusted)

	if err != nil || !found || changed {
		t.Errorf("MoveChatProfile = found %v, changed %v, %v; want found and unchanged", found, changed, err)
	}
	if got := profileSwitchesOf(t, logOf(t, cs, "c1")); len(got) != 0 {
		t.Errorf("profile_switched entries = %+v, want none", got)
	}
}

func TestMoveChatProfile_AnUnknownChatIsNotCreated(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)

	found, changed, err := h.MoveChatProfile(t.Context(), "nope", policyfile.ProfileReadOnly)

	if err != nil || found || changed {
		t.Errorf("MoveChatProfile = found %v, changed %v, %v; want not found", found, changed, err)
	}
	if _, ok, _ := cs.Lookup(t.Context(), "nope"); ok {
		t.Error("the move created the chat")
	}
}
