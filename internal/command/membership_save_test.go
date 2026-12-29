package command

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/tabs"
	"github.com/cplieger/marotte/internal/testsupport"
)

// saveHost is a coordinator over a chat store whose saves can fail.
type saveHost struct {
	mem   *Membership
	chats *failingSaves
	tabs  *tabs.Store
	bus   *tabBus
}

func newSaveHost(t *testing.T) *saveHost {
	t.Helper()
	h := &saveHost{chats: &failingSaves{Store: newChats(t)}, bus: &tabBus{}}
	h.tabs = openTabs(t, h.chats)
	h.mem = newMembership(&membershipDeps{
		Teardown: &recordingTeardown{}, Chats: h.chats, Tabs: h.tabs, Bus: h.bus, Sessions: h.chats, Runs: &fakeRunOwner{},
	})
	return h
}

// unusedFor puts the last use of id back by d, as time does.
func (h *saveHost) unusedFor(t *testing.T, id marotte.ChatID, d time.Duration) {
	t.Helper()
	testsupport.ChatSQL(t, h.chats.Dir(), `update chats set used_at = ?1, updated_at = ?1 where id = ?2`, time.Now().Add(-d).UnixMilli(), string(id))
}

func (h *saveHost) closeTabOf(t *testing.T, id marotte.ChatID) {
	t.Helper()
	tab := h.mem.tabForChat(id)
	if tab == "" {
		t.Fatalf("no tab shows %s", id)
	}
	if _, _, err := h.mem.closeTab(t.Context(), tab, "op-close", true, nil); err != nil {
		t.Fatalf("closeTab(%s): %v", id, err)
	}
}

// used reports whether id counts as used within the last minute.
func (h *saveHost) used(t *testing.T, id marotte.ChatID) bool {
	t.Helper()
	return time.UnixMilli(keeper(t, h.chats, id).LastUse).After(time.Now().Add(-time.Minute))
}

// A chat's open tab keeps it, and the opening and the close of a tab are uses of the chat, on every way a tab opens.
func TestATabKeepsItsChatAndItsOpenAndCloseAreUses(t *testing.T) {
	h := newSaveHost(t)
	id := marotte.ChatID(createChat(t, h.mem, "op-a").Chat.ID)
	opens := map[string]func() error{
		"open_tab": func() error {
			_, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: string(id), Owns: true}, "op-open")
			return err
		},
		"a replay of the create": func() error {
			_, err := h.mem.CreateChatAndOpen(t.Context(), &ChatCreate{OpID: "op-a", Init: func(*marotte.Chat) {}})
			return err
		},
		"a create that names the chat": func() error {
			_, err := h.mem.CreateChatAndOpen(t.Context(), &ChatCreate{OpID: "op-b", ChatID: id, Init: func(*marotte.Chat) {}})
			return err
		},
		"the tab of a run it started": func() error {
			h.mem.runs = &fakeRunOwner{chats: map[string]marotte.ChatID{"wf_1": id}}
			_, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}, "op-run")
			return err
		},
	}
	for name, open := range opens {
		t.Run(name, func(t *testing.T) {
			h.closeTabOf(t, id)
			if k := keeper(t, h.chats, id); k.By != "" {
				t.Fatalf("a chat without a tab is kept by %q", k.By)
			}
			if !h.used(t, id) {
				t.Error("the close of its tab was no use of the chat")
			}
			h.unusedFor(t, id, 48*time.Hour)

			if err := open(); err != nil {
				t.Fatalf("open: %v", err)
			}

			if k := keeper(t, h.chats, id); k.By != store.KeptByTab {
				t.Errorf("a chat with an open tab is kept by %q, want %q", k.By, store.KeptByTab)
			}
			if !h.used(t, id) {
				t.Error("the opening of its tab was no use of the chat")
			}
		})
	}
}

// A run's tab that opens under the open tab of its chat is a use of the chat too.
func TestOpenTab_ARunsTabIsAUseOfItsChat(t *testing.T) {
	h := newSaveHost(t)
	id := marotte.ChatID(createChat(t, h.mem, "op-a").Chat.ID)
	h.mem.runs = &fakeRunOwner{chats: map[string]marotte.ChatID{"wf_1": id}}
	h.unusedFor(t, id, 48*time.Hour)

	if _, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}, "op-run"); err != nil {
		t.Fatalf("OpenTab(run): %v", err)
	}

	if !h.used(t, id) {
		t.Error("the run's tab was no use of the chat that started it")
	}
}

// The page of a sub-agent keeps its chat without the chat's own tab, as a link to it opens it, and is a use of it. One
// whose chat is gone opens all the same.
func TestOpenTab_ASubagentsPageKeepsItsChat(t *testing.T) {
	h := newSaveHost(t)
	seedNamed(t, h.chats.Store, "c-a", "Alpha")
	h.unusedFor(t, "c-a", 48*time.Hour)

	for _, ref := range []string{"c-a/task_1", "c-gone/task_1"} {
		if _, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindSubagent, Ref: ref}, "op-"+ref); err != nil {
			t.Fatalf("OpenTab(%s): %v", ref, err)
		}
	}

	if k := keeper(t, h.chats, "c-a"); k.By != store.KeptByTab || !h.used(t, "c-a") {
		t.Errorf("the chat is kept by %q and used %v, want its sub-agent's page to do both", k.By, h.used(t, "c-a"))
	}
}

// The close of a chat's tab closes the tabs under it, and every chat of them is let go in the same save.
func TestCloseTab_LetsGoOfEveryChatItLeftWithoutATab(t *testing.T) {
	h := newSaveHost(t)
	parent := marotte.ChatID(createChat(t, h.mem, "op-parent").Chat.ID)
	fork, err := h.mem.CreateChatAndOpen(t.Context(), &ChatCreate{OpID: "op-fork", ParentChat: parent, Init: func(*marotte.Chat) {}})
	if err != nil {
		t.Fatalf("Setup: fork: %v", err)
	}
	other := marotte.ChatID(createChat(t, h.mem, "op-other").Chat.ID)
	forkID := marotte.ChatID(fork.Chat.ID)
	h.unusedFor(t, forkID, 48*time.Hour)

	h.closeTabOf(t, parent)

	for id, want := range map[marotte.ChatID]string{parent: "", forkID: "", other: store.KeptByTab} {
		if got := keeper(t, h.chats, id).By; got != want {
			t.Errorf("%s is kept by %q, want %q", id, got, want)
		}
	}
	if !h.used(t, forkID) {
		t.Error("the close that took the fork's tab was no use of it")
	}
}

// An open whose save fails changes nothing: no tab, no use, and a closed Bot stays closed.
func TestOpenTab_AFailedSaveChangesNothing(t *testing.T) {
	h := newSaveHost(t)
	closedBot(t, h.chats, "c-bot", false)
	h.unusedFor(t, "c-bot", 48*time.Hour)
	h.chats.fail.Store(true)

	_, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindChat, Ref: "c-bot", Owns: true}, "op-open")

	if statusOf(err) != http.StatusInternalServerError {
		t.Errorf("OpenTab = %d %v, want 500", statusOf(err), err)
	}
	if h.mem.tabForChat("c-bot") != "" || len(h.bus.frames(t)) != 0 {
		t.Error("an open that was not saved left a tab or told the pages")
	}
	if k := keeper(t, h.chats, "c-bot"); k.By != "" || h.used(t, "c-bot") {
		t.Errorf("an open that was not saved keeps or uses the chat: %+v", k)
	}
	if c := botOf(t, h.chats, "c-bot"); c.Bot.ClosedAt != 2 {
		t.Errorf("closed_at = %d after an open that was not saved, want 2 kept", c.Bot.ClosedAt)
	}
}

func TestOpenRefusal_MapsEachRefusal(t *testing.T) {
	cases := []struct {
		name   string
		err    error
		status int
		want   error
	}{
		{name: "in teardown", err: chat.ErrInTeardown, status: http.StatusConflict, want: errChatPurging},
		{name: "tombstoned", err: chat.ErrTombstoned, status: http.StatusNotFound, want: errOpenChatUnknown},
		{name: "not found", err: chat.ErrChatNotFound, status: http.StatusNotFound, want: errOpenChatUnknown},
		{name: "too many tabs", err: tabs.ErrTooMany, status: http.StatusConflict, want: errTabsFull},
		{name: "not saved", err: errDiskFull, status: http.StatusInternalServerError, want: errDiskFull},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := openRefusal(tc.err)
			if code, _, _ := StatusOf(got); code != tc.status || !errors.Is(got, tc.want) {
				t.Errorf("openRefusal(%v) = %v (status %d), want %v (status %d)", tc.err, got, code, tc.want, tc.status)
			}
		})
	}
}

type ownerScan chat.OwnerScan

func (o ownerScan) SessionOwners(context.Context) chat.OwnerScan { return chat.OwnerScan(o) }

func TestCreateChatAndOpen_ClaimSessionRefusesASessionItCannotOwn(t *testing.T) {
	cases := []struct {
		name   string
		scan   chat.OwnerScan
		status int
		want   error
	}{
		{name: "another chat owns it", scan: chat.OwnerScan{Owners: chat.SessionOwners{"sess_1": {"c-other"}}, Complete: true}, status: http.StatusConflict, want: errSessionClaimed},
		{name: "an incomplete scan found no owner", scan: chat.OwnerScan{Owners: chat.SessionOwners{}, Skipped: []marotte.ChatID{"c-x"}}, status: http.StatusServiceUnavailable, want: errChatUnread},
		{name: "unclaimed on a complete scan", scan: chat.OwnerScan{Owners: chat.SessionOwners{}, Complete: true}},
		{name: "its own chat owns it (a replay)", scan: chat.OwnerScan{Owners: chat.SessionOwners{"sess_1": {"c-self"}}, Skipped: []marotte.ChatID{"c-x"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSaveHost(t)
			h.mem.sessions = ownerScan(tc.scan)
			h.checkClaim(t, tc.status, tc.want)
		})
	}
}

func TestCreateChatAndOpen_RefusesASessionThatLaunchedALiveOrShownRun(t *testing.T) {
	cases := []struct {
		name    string
		runs    *fakeRunOwner
		showRun bool
		status  int
		want    error
	}{
		{name: "a live run", runs: &fakeRunOwner{parented: map[string][]string{"sess_1": {"wf_live"}}}, status: http.StatusConflict, want: errSessionParentsRun},
		{name: "a finished run a tab shows", runs: &fakeRunOwner{parentedAll: map[string][]string{"sess_1": {"wf_1"}}}, showRun: true, status: http.StatusConflict, want: errSessionParentsRun},
		{name: "the session's runs could not be read", runs: &fakeRunOwner{parentedErr: errors.New("runs/ not read yet")}, status: http.StatusServiceUnavailable, want: errChatUnread},
		{name: "a finished run no tab shows", runs: &fakeRunOwner{parentedAll: map[string][]string{"sess_1": {"wf_1"}}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSaveHost(t)
			h.mem.runs = tc.runs
			if tc.showRun {
				if _, err := h.mem.OpenTab(t.Context(), marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}, "op-run"); err != nil {
					t.Fatalf("Setup: open the run's tab: %v", err)
				}
			}
			h.checkClaim(t, tc.status, tc.want)
		})
	}
}

// checkClaim creates chat c-self on session sess_1 and expects want with status, or the chat when want is nil.
func (h *saveHost) checkClaim(t *testing.T, status int, want error) {
	t.Helper()
	_, err := h.mem.CreateChatAndOpen(t.Context(), &ChatCreate{
		OpID: "op-resume", ChatID: "c-self", ClaimSession: "sess_1",
		Init: func(c *marotte.Chat) { c.RecordSession("sess_1") },
	})
	if want == nil {
		if err != nil {
			t.Errorf("CreateChatAndOpen = %v, want it created", err)
		}
		return
	}
	if code, _, _ := StatusOf(err); code != status || !errors.Is(err, want) {
		t.Errorf("CreateChatAndOpen = %v (status %d), want %v (status %d)", err, code, want, status)
	}
	if _, found, _ := h.chats.Lookup(t.Context(), "c-self"); found {
		t.Error("a refused claim still wrote the record")
	}
}

// purged deletes id and leaves its teardown running, as the purge does until its teardown returned.
func (h *saveHost) purged(t *testing.T, id marotte.ChatID) {
	t.Helper()
	if _, err := h.chats.Delete(t.Context(), id, testsupport.RecordAt(t.Context(), h.chats, id)); err != nil {
		t.Fatalf("Setup: delete %s: %v", id, err)
	}
}

func TestOpenTab_ANewRunTabIsRefusedWhenItsOwnerIsNotSettled(t *testing.T) {
	run := marotte.OpenTab{Kind: marotte.TabKindRun, Ref: "wf_1"}
	cases := []struct {
		setup  func(t *testing.T, h *saveHost) (runOwner, marotte.OpenTab)
		want   error
		name   string
		status int
	}{
		{
			name: "no source names the run",
			setup: func(*testing.T, *saveHost) (runOwner, marotte.OpenTab) {
				return &fakeRunOwner{unknown: map[string]bool{"wf_1": true}}, run
			},
			status: http.StatusServiceUnavailable, want: errRunUnknown,
		},
		{
			name: "its owner could not be read and the caller named an open parent",
			setup: func(t *testing.T, h *saveHost) (runOwner, marotte.OpenTab) {
				under := run
				under.Parent = createChat(t, h.mem, "op-parent").Subject.ID
				return &fakeRunOwner{chatErr: errors.New("engine draining")}, under
			},
			status: http.StatusServiceUnavailable, want: errRunLauncherUnread,
		},
		{
			name: "its launcher's teardown still runs",
			setup: func(t *testing.T, h *saveHost) (runOwner, marotte.OpenTab) {
				seedSessionedRecord(t, h.chats, "c-gone", "sess_launch")
				h.purged(t, "c-gone")
				return &fakeRunOwner{parents: map[string]string{"wf_1": "sess_launch"}}, run
			},
			status: http.StatusConflict, want: errRunPurging,
		},
		{
			name: "its chat's record cannot be read",
			setup: func(t *testing.T, h *saveHost) (runOwner, marotte.OpenTab) {
				seedRecord(t, h.chats.Store, "c-torn")
				testsupport.SpoilChatHead(t, h.chats.Dir(), "c-torn")
				return &fakeRunOwner{chats: map[string]marotte.ChatID{"wf_1": "c-torn"}}, run
			},
			status: http.StatusServiceUnavailable, want: errRunLauncherUnread,
		},
		{
			name:   "no run owner is wired",
			setup:  func(*testing.T, *saveHost) (runOwner, marotte.OpenTab) { return nil, run },
			status: http.StatusServiceUnavailable, want: errRunLauncherUnread,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := newSaveHost(t)
			runs, spec := tc.setup(t, h)
			h.mem.runs = runs

			_, err := h.mem.OpenTab(t.Context(), spec, "op-run")

			if code, _, _ := StatusOf(err); code != tc.status || !errors.Is(err, tc.want) {
				t.Errorf("OpenTab(run) = %v (status %d), want %v (status %d)", err, code, tc.want, tc.status)
			}
			if h.mem.runTabOpen("wf_1") {
				t.Error("a refused open made a run tab")
			}
		})
	}
}

// With tabs nobody could read, no run is removed: one of them may show it.
func TestAdmitRunPurge_RefusesWhileTheTabsCouldNotBeRead(t *testing.T) {
	h := newSaveHost(t)
	unread := errors.New("the tabs do not decode")
	h.mem.tabs = unreadTabs{Store: h.tabs, err: unread}

	if _, refused := h.mem.AdmitRunPurge(t.Context(), "wf_1", "sess_host"); !errors.Is(refused, unread) {
		t.Errorf("AdmitRunPurge with the tabs unread = %v, want a refusal that says why", refused)
	}
}

type unreadTabs struct {
	*tabs.Store
	err error
}

func (u unreadTabs) Err() error { return u.err }

func TestAdmitRunPurge_RefusesARunWhoseLauncherIsInTeardown(t *testing.T) {
	h := newSaveHost(t)
	seedSessionedRecord(t, h.chats, "c-launcher", "sess_launcher")
	h.purged(t, "c-launcher")

	if _, refused := h.mem.AdmitRunPurge(t.Context(), "wf_1", "sess_launcher"); refused == nil {
		t.Error("AdmitRunPurge admitted a run whose launching chat's teardown still runs, want a refusal")
	}
	h.chats.EndTeardown("c-launcher", []string{"sess_launcher"})
	done, refused := h.mem.AdmitRunPurge(t.Context(), "wf_1", "sess_launcher")
	if refused != nil {
		t.Fatalf("AdmitRunPurge after the teardown ended = %v, want it admitted", refused)
	}
	done()
}
