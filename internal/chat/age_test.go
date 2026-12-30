package chat

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/store"
	"github.com/cplieger/marotte/internal/testsupport"
)

const purgeWindow = 24 * time.Hour

// deleteByAge asks for the deletion by age of the record chat id has now, as the pass does.
func deleteByAge(t *testing.T, s *Store, id marotte.ChatID, record marotte.RecordID) (chain []string, err error) {
	t.Helper()
	edited, err := s.Save(t.Context(), []Edit{{Chat: id, Record: record, Delete: true, UnusedSince: time.Now().Add(-purgeWindow)}}, nil)
	if err != nil {
		return nil, err
	}
	return edited[0].Chain, nil
}

func saveBeside(t *testing.T, s *Store, write func(ctx context.Context, c *store.Change) error) {
	t.Helper()
	if err := s.db.Save(t.Context(), write); err != nil {
		t.Fatalf("Setup: %v", err)
	}
}

func openTabs(t *testing.T, s *Store, tabs ...marotte.TabSubject) {
	t.Helper()
	saveBeside(t, s, func(ctx context.Context, c *store.Change) error { return c.PutTabs(ctx, tabs, nil) })
}

func lease(t *testing.T, s *Store, chat string) {
	t.Helper()
	saveBeside(t, s, func(ctx context.Context, c *store.Change) error {
		return c.PutLease(ctx, &store.Lease{Workflow: "wf_1", Chat: chat, JSON: []byte("{}")})
	})
}

// Every reason alone keeps a chat nobody used for three windows, none of them lets it go, and what Judge says and what
// the deletion does is the same.
func TestDaysKept_EveryReasonAloneKeepsAChat(t *testing.T) {
	edit := func(fn func(c *marotte.Chat)) func(*testing.T, *Store) {
		return func(t *testing.T, s *Store) { rewriteChat(t, s, "c1", fn) }
	}
	for name, tc := range map[string]struct {
		setup func(t *testing.T, s *Store)
		by    string
		// used is a chat inside the window: kept by its age, so no reason is named.
		used bool
	}{
		"nothing": {},
		"its tab": {by: store.KeptByTab, setup: func(t *testing.T, s *Store) {
			openTabs(t, s, marotte.TabSubject{ID: "t1", Kind: marotte.TabKindChat, Ref: "c1", Chat: "c1"})
		}},
		"the tab of a workflow it started": {by: store.KeptByTab, setup: func(t *testing.T, s *Store) {
			openTabs(t, s, marotte.TabSubject{ID: "t1", Kind: marotte.TabKindRun, Ref: "wf_1", Chat: "c1"})
		}},
		"another chat's tab": {setup: func(t *testing.T, s *Store) {
			openTabs(t, s, marotte.TabSubject{ID: "t1", Kind: marotte.TabKindChat, Ref: "c2"})
		}},
		"a workflow of it":           {by: store.KeptByRun, setup: func(t *testing.T, s *Store) { lease(t, s, "c1") }},
		"a workflow of nobody knows": {by: store.KeptByRun, setup: func(t *testing.T, s *Store) { lease(t, s, "") }},
		"a workflow of another chat": {setup: func(t *testing.T, s *Store) { lease(t, s, "c2") }},
		"a draft":                    {by: keptByWords, setup: edit(func(c *marotte.Chat) { c.Draft = "half a thought" })},
		"a queued prompt":            {by: keptByWords, setup: edit(func(c *marotte.Chat) { c.Run = []marotte.RunEntry{rowEntry("m-1", marotte.RunPaused)} })},
		"a turn's own line of the list": {setup: edit(func(c *marotte.Chat) {
			c.Run = []marotte.RunEntry{{ID: "t-1", Kind: marotte.RunKindTurn, State: marotte.RunRunning, Turn: "t-1"}}
		})},
		"a started Bot":        {by: keptByBot, setup: edit(func(c *marotte.Chat) { c.Bot = &marotte.Bot{Goal: "Watch CI.", StartedAt: 1} })},
		"a closed Bot":         {by: keptByBot, setup: edit(func(c *marotte.Chat) { c.Bot = &marotte.Bot{Goal: "Watch CI.", StartedAt: 1, ClosedAt: 2} })},
		"a Bot nobody started": {setup: edit(func(c *marotte.Chat) { c.Bot = &marotte.Bot{} })},
		"a use a moment ago": {used: true, setup: func(t *testing.T, s *Store) {
			if err := s.UseChat(t.Context(), "c1"); err != nil {
				t.Fatalf("UseChat: %v", err)
			}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			seedChat(t, s, "c1", "sess_a")
			ageChat(t, s, "c1", 3*purgeWindow)
			if tc.setup != nil {
				tc.setup(t, s)
			}
			goes := tc.by == "" && !tc.used

			v, err := s.Judge(t.Context(), "c1", time.Now().Add(-purgeWindow), nil)
			if err != nil || v.Goes != goes || v.KeptBy != tc.by {
				t.Errorf("Judge = %+v, %v; want goes %v, kept by %q", v, err, goes, tc.by)
			}
			_, err = deleteByAge(t, s, "c1", currentRecord(t, s, "c1"))
			if goes && err != nil || !goes && !errors.Is(err, ErrInUse) {
				t.Errorf("the deletion = %v, want it done %v", err, goes)
			}
			if _, found, _ := s.Lookup(t.Context(), "c1"); found == goes {
				t.Errorf("the chat is there: %v, want %v", found, !goes)
			}
		})
	}
}

func TestJudge_AWorkflowKiroHasNotFinishedKeepsTheChatThatStartedIt(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1", "sess_old", "sess_now")
	ageChat(t, s, "c1", 3*purgeWindow)

	for session, by := range map[string]string{"sess_old": store.KeptByRun, "sess_now": store.KeptByRun, "sess_other": ""} {
		v, err := s.Judge(t.Context(), "c1", time.Now().Add(-purgeWindow), map[string]struct{}{session: {}})
		if err != nil || v.KeptBy != by || v.Goes != (by == "") {
			t.Errorf("Judge with an unfinished workflow of %s = %+v, %v; want kept by %q", session, v, err, by)
		}
	}
}

func TestJudge_SaysWhenAChatWasLastUsed(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1")
	ageChat(t, s, "c1", 20*time.Hour)
	last := time.UnixMilli(readChat(t, s, "c1").UpdatedAt)

	v, err := s.Judge(t.Context(), "c1", time.Now().Add(-purgeWindow), nil)

	if err != nil || v.Goes || v.KeptBy != "" || !v.LastUse.Equal(last) {
		t.Errorf("Judge = %+v, %v; want a chat kept by its age alone, last used %v", v, err, last)
	}
}

func TestOpenTurn_IsAUseOfTheChat(t *testing.T) {
	const refused = " begin select raise(abort, 'planted'); end"
	for name, tc := range map[string]struct {
		fault       string
		opens, uses bool
	}{
		"a turn that opens":             {opens: true, uses: true},
		"one that cannot be saved":      {fault: "create trigger planted before insert on entries" + refused},
		"one whose use cannot be noted": {opens: true, fault: "create trigger planted before update on chats" + refused},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			seedChat(t, s, "c1")
			ageChat(t, s, "c1", 3*purgeWindow)
			if tc.fault != "" {
				testsupport.ChatSQL(t, s.dir, tc.fault)
			}

			opened, err := s.OpenTurn(t.Context(), "c1", &TurnSpec{Source: marotte.TurnOpenNameWireTurnStart}, nil)

			if (err == nil) != tc.opens || (opened != nil) != tc.opens {
				t.Errorf("OpenTurn() = %+v, %v; want a turn: %v", opened, err, tc.opens)
			}
			if v, err := s.Judge(t.Context(), "c1", time.Now().Add(-purgeWindow), nil); err != nil || v.Goes == tc.uses {
				t.Errorf("Judge() after it = %+v, %v; want the chat used: %v", v, err, tc.uses)
			}
		})
	}
}

func TestJudge_AnAbsentChatIsNoChatAndAnUnreadableOneIsAnError(t *testing.T) {
	s, _ := newTestStore(t)
	seedChat(t, s, "c1")
	ageChat(t, s, "c1", 3*purgeWindow)
	corruptHeader(t, s, "c1")

	if v, err := s.Judge(t.Context(), "c1", time.Now(), nil); err == nil || v.Goes {
		t.Errorf("Judge of a record that does not decode = %+v, %v; want an error", v, err)
	}
	if v, err := s.Judge(t.Context(), "c2", time.Now(), nil); err != nil || v.Record != "" || v.Goes {
		t.Errorf("Judge of no chat = %+v, %v; want nothing and no error", v, err)
	}
}

// The removal answers the chain, tombstones the id, tells the pages with the minted version, and holds the chat and its
// chain in teardown until the caller ends it.
func TestDeleteByAge_TearsDownUntilEndTeardown(t *testing.T) {
	s, b := newTestStore(t)
	seedChat(t, s, "c1", "sess_a", "sess_b")
	ageChat(t, s, "c1", 3*purgeWindow)
	b.reset()

	chain, err := deleteByAge(t, s, "c1", currentRecord(t, s, "c1"))

	if want := []string{"sess_a", "sess_b"}; err != nil || !slices.Equal(chain, want) {
		t.Fatalf("the deletion = %v, %v; want the chain %v", chain, err, want)
	}
	frames := b.snapshot()
	if len(frames) != 1 || frames[0].Type != marotte.EventChatDeleted || frames[0].Subject == nil || frames[0].Subject.Version == "" {
		t.Errorf("broadcast %+v, want one chat_deleted stamped with the chats version", frames)
	}
	if err := s.UseChat(t.Context(), "c1"); !errors.Is(err, ErrInTeardown) || !s.SessionInTeardown("sess_a") {
		t.Errorf("a use during the teardown = %v, session in teardown %v; want ErrInTeardown and true", err, s.SessionInTeardown("sess_a"))
	}

	s.EndTeardown("c1", chain)

	if err := s.UseChat(t.Context(), "c1"); errors.Is(err, ErrInTeardown) || !errors.Is(err, ErrTombstoned) || s.SessionInTeardown("sess_a") {
		t.Errorf("a use after EndTeardown = %v, session in teardown %v; want ErrTombstoned alone and false", err, s.SessionInTeardown("sess_a"))
	}
}

// A save that is refused in the middle leaves every chat, tab and fence of it as it was, and tells nobody.
func TestSave_LandsWholeOrNotAtAll(t *testing.T) {
	s, b := newTestStore(t)
	seedChat(t, s, "c1", "sess_a")
	seedChat(t, s, "c2")
	b.reset()
	refused := errors.New("refused")

	_, err := s.Save(t.Context(), []Edit{
		{Chat: "c1", Record: currentRecord(t, s, "c1"), Delete: true},
		{Chat: "c2", Mutate: func(c *marotte.Chat, _ bool) bool { c.Name = "renamed"; return true }},
	}, func(ctx context.Context, c *store.Change) error {
		if err := c.PutTabs(ctx, []marotte.TabSubject{{ID: "t1", Kind: marotte.TabKindChat, Ref: "c2"}}, nil); err != nil {
			return err
		}
		return refused
	})

	if !errors.Is(err, refused) {
		t.Fatalf("Save = %v, want the refusal", err)
	}
	if c := readChat(t, s, "c2"); c.Name != "c2" {
		t.Errorf("c2 is named %q, want its name kept", c.Name)
	}
	if _, found, _ := s.Lookup(t.Context(), "c1"); !found || s.inTeardown("c1") || s.SessionInTeardown("sess_a") {
		t.Errorf("c1 is there %v, fenced %v; want it there and free", found, s.inTeardown("c1"))
	}
	if tabs, _, err := s.db.Tabs(t.Context()); err != nil || len(tabs) != 0 {
		t.Errorf("tabs = %v, %v; want none", tabs, err)
	}
	if frames := b.snapshot(); len(frames) != 0 {
		t.Errorf("a refused save told %+v", frames)
	}
}
