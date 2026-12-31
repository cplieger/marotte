package command

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
)

type spyRenamer struct {
	err   error
	calls []string
}

func (r *spyRenamer) RenameSession(_ context.Context, sessionID, title string) error {
	r.calls = append(r.calls, sessionID+"="+title)
	return r.err
}

func renameReq(t *testing.T, chatID marotte.ChatID, name string) *marotte.ClientCommand {
	t.Helper()
	payload, err := json.Marshal(marotte.RenameChatCommand{Name: &name})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &marotte.ClientCommand{Type: marotte.CmdRenameChat, ChatID: chatID, Payload: payload}
}

func seedRenameChat(t *testing.T, store chatStore, id marotte.ChatID, sessionID string) {
	t.Helper()
	if _, err := store.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = "Agent title"
		c.RecordSession(sessionID)
		return true
	}); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

// seedRenameChain records sessions in order, so the last is current and the rest
// are the chat's prior segments.
func seedRenameChain(t *testing.T, store chatStore, id marotte.ChatID, sessions ...string) {
	t.Helper()
	if _, err := store.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool {
		c.Name = "Agent title"
		for _, s := range sessions {
			c.RecordSession(s)
		}
		return true
	}); err != nil {
		t.Fatalf("seed %s: %v", id, err)
	}
}

func TestCmdRenameChat_RenamesThroughTheEngine(t *testing.T) {
	store := newChats(t)
	seedRenameChat(t, store, "c1", "s1")
	renamer := &spyRenamer{}

	_, err := cmdRenameChat(t.Context(), store, renamer, &botFakes{}, renameReq(t, "c1", "Closed chat"))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("CmdRenameChat status = %d, want 200 (%s)", statusOf(err), errText(err))
	}
	if want := "s1=Closed chat"; len(renamer.calls) != 1 || renamer.calls[0] != want {
		t.Errorf("engine renames = %v, want [%s]", renamer.calls, want)
	}
}

func TestCmdRenameChat_NoSessionSendsNothing(t *testing.T) {
	store := newChats(t)
	seedRenameChat(t, store, "c1", "")
	renamer := &spyRenamer{}

	_, err := cmdRenameChat(t.Context(), store, renamer, &botFakes{}, renameReq(t, "c1", "Fresh"))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("CmdRenameChat status = %d, want 200 (%s)", statusOf(err), errText(err))
	}
	if len(renamer.calls) != 0 {
		t.Errorf("engine renames = %v, want none for a chat with no session", renamer.calls)
	}
}

func TestCmdRenameChat_RenamesEverySessionInTheChain(t *testing.T) {
	cases := []struct {
		name      string
		renameErr error
	}{
		{"every chain session renamed once", nil},
		{"a failed prior rename still answers 200", errors.New("engine down")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newChats(t)
			seedRenameChain(t, store, "c1", "p1", "p2", "s1")
			renamer := &spyRenamer{err: tc.renameErr}

			_, err := cmdRenameChat(t.Context(), store, renamer, &botFakes{}, renameReq(t, "c1", "Named"))

			if statusOf(err) != http.StatusOK {
				t.Fatalf("CmdRenameChat status = %d, want 200 (%s)", statusOf(err), errText(err))
			}
			if want := []string{"p1=Named", "p2=Named", "s1=Named"}; !slices.Equal(renamer.calls, want) {
				t.Errorf("engine renames = %v, want %v", renamer.calls, want)
			}
		})
	}
}

func TestCmdRenameChat_RefusesOverlongNames(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want int
	}{
		{"emoji over the unit cap", strings.Repeat("🙂", 65), http.StatusBadRequest},
		{"exactly the unit cap", strings.Repeat("🙂", 64), http.StatusOK},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newChats(t)
			seedRenameChat(t, store, "c1", "")

			_, err := cmdRenameChat(t.Context(), store, &spyRenamer{}, &botFakes{}, renameReq(t, "c1", tc.in))

			if statusOf(err) != tc.want {
				t.Errorf("CmdRenameChat(%q) status = %d, want %d", tc.in, statusOf(err), tc.want)
			}
			c, _, _ := store.Lookup(t.Context(), "c1")
			if tc.want != http.StatusOK && (c.Name != "Agent title" || c.NameSetByUser) {
				t.Errorf("refused rename changed the record to {%q, %v}", c.Name, c.NameSetByUser)
			}
		})
	}
}

func TestCmdRenameChat_AnEmptyNameGivesTheAutomaticOneBack(t *testing.T) {
	type record struct {
		name  string
		users bool
	}
	cases := []struct {
		name    string
		auto    string
		renames []string
		prompt  string
		want    record
		calls   []string
	}{
		{"the title from before", "Agent title", []string{"Mine", "Mine too"}, "Fix the parser", record{"Agent title", true}, []string{"s1=Agent title"}},
		{"a chat the user did not name", "Agent title", nil, "Fix the parser", record{"Agent title", false}, nil},
		{"named before its first prompt", marotte.DefaultChatName, []string{"Mine"}, "  Fix\nthe parser ", record{"Fix the parser", true}, []string{"s1=Fix the parser"}},
		{"named and never used", marotte.DefaultChatName, []string{"Mine"}, "", record{marotte.DefaultChatName, false}, []string{"s1=New Session"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newChats(t)
			if _, err := store.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name = tc.auto
				c.RecordSession("s1")
				return true
			}); err != nil {
				t.Fatal(err)
			}
			if tc.prompt != "" {
				spec := &chat.TurnSpec{Source: marotte.TurnOpenNamePrompt, Prompt: &marotte.EntryPrompt{ID: "u1", Text: tc.prompt}}
				if _, err := store.OpenTurn(t.Context(), "c1", spec, nil); err != nil {
					t.Fatal(err)
				}
			}
			for _, n := range tc.renames {
				if _, err := cmdRenameChat(t.Context(), store, &spyRenamer{}, &botFakes{}, renameReq(t, "c1", n)); err != nil {
					t.Fatal(err)
				}
			}
			renamer := &spyRenamer{}
			resp, err := cmdRenameChat(t.Context(), store, renamer, &botFakes{}, renameReq(t, "c1", "  "))
			if err != nil {
				t.Fatalf("rename to nothing: %v", err)
			}
			c, _, _ := store.Lookup(t.Context(), "c1")
			if got := (record{c.Name, c.NameSetByUser}); got != tc.want {
				t.Errorf("record = %+v, want %+v", got, tc.want)
			}
			if !slices.Equal(renamer.calls, tc.calls) {
				t.Errorf("engine renames = %v, want %v", renamer.calls, tc.calls)
			}
			if body, _ := json.Marshal(resp); !strings.Contains(string(body), `"name":"`+tc.want.name+`"`) {
				t.Errorf("answer = %s, want the name %q", body, tc.want.name)
			}
		})
	}
}

func TestCmdRenameChat_AMissingNameTakesNothingAway(t *testing.T) {
	for _, payload := range []string{`{}`, `{"name":null}`} {
		store := newChats(t)
		seedRenameChat(t, store, "c1", "s1")
		if _, err := cmdRenameChat(t.Context(), store, &spyRenamer{}, &botFakes{}, renameReq(t, "c1", "Mine")); err != nil {
			t.Fatal(err)
		}
		req := &marotte.ClientCommand{Type: marotte.CmdRenameChat, ChatID: "c1", Payload: json.RawMessage(payload)}
		_, err := cmdRenameChat(t.Context(), store, &spyRenamer{}, &botFakes{}, req)
		if c, _, _ := store.Lookup(t.Context(), "c1"); statusOf(err) != http.StatusBadRequest || c.Name != "Mine" {
			t.Errorf("%s: status %d, name %q; want 400 and Mine", payload, statusOf(err), c.Name)
		}
	}
}

func TestCmdRenameChat_ABotKeepsItsName(t *testing.T) {
	store := newChats(t)
	if _, err := store.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.NameSetByUser, c.Bot = "Watcher", true, &marotte.Bot{}
		return true
	}); err != nil {
		t.Fatal(err)
	}
	_, err := cmdRenameChat(t.Context(), store, &spyRenamer{}, &botFakes{}, renameReq(t, "c1", ""))
	if statusOf(err) != http.StatusBadRequest {
		t.Errorf("status = %d, want 400", statusOf(err))
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); c.Name != "Watcher" {
		t.Errorf("name = %q, want Watcher", c.Name)
	}
}

func TestCmdRenameChat_UnknownChatIs404(t *testing.T) {
	store := newChats(t)

	_, err := cmdRenameChat(t.Context(), store, &spyRenamer{}, &botFakes{}, renameReq(t, "nope", "x"))

	if statusOf(err) != http.StatusNotFound {
		t.Errorf("status = %d, want 404", statusOf(err))
	}
	if _, ok, _ := store.Lookup(t.Context(), "nope"); ok {
		t.Error("a rename created a chat record")
	}
}

func TestCmdRenameChat_ARefusedRPCStillRenamesTheRecord(t *testing.T) {
	store := newChats(t)
	seedRenameChat(t, store, "c1", "s1")

	_, err := cmdRenameChat(t.Context(), store, &spyRenamer{err: errors.New("engine gone")}, &botFakes{}, renameReq(t, "c1", "Kept"))

	if statusOf(err) != http.StatusOK {
		t.Fatalf("status = %d, want 200: the record is canonical", statusOf(err))
	}
	if c, _, _ := store.Lookup(t.Context(), "c1"); c.Name != "Kept" || !c.NameSetByUser {
		t.Errorf("record = {%q, %v}, want {Kept, true}", c.Name, c.NameSetByUser)
	}
}

func TestRenameOutcome_FalseSuccessIsAFailure(t *testing.T) {
	if err := RenameResultOutcome(json.RawMessage(`{"success":false}`)); err == nil {
		t.Error(`RenameResultOutcome({"success":false}) = nil, want an error`)
	}
	if err := RenameResultOutcome(json.RawMessage(`{"success":true}`)); err != nil {
		t.Errorf(`RenameResultOutcome({"success":true}) = %v, want nil`, err)
	}
}

func TestKASStoredTitle_MirrorsKASsCap(t *testing.T) {
	long := strings.Repeat("a", 81)
	if got, want := marotte.KASStoredTitle(long), strings.Repeat("a", 77)+"..."; got != want {
		t.Errorf("KASStoredTitle(81 a) = %q, want %q", got, want)
	}
	if got := marotte.KASStoredTitle(" short "); got != "short" {
		t.Errorf("KASStoredTitle(%q) = %q, want %q", " short ", got, "short")
	}
}

// A user name that equals the default still beats the first-prompt label.
func TestSettleComposerOnPrompt_LeavesAUserNamedChatAlone(t *testing.T) {
	store := newChats(t)
	if _, err := store.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = marotte.DefaultChatName
		c.NameSetByUser = true
		return true
	}); err != nil {
		t.Fatal(err)
	}

	settleComposerOnPrompt(t.Context(), store, &benchDeps{}, "c1", &marotte.PromptCommand{Text: "fix the bug", MessageID: "m1"})

	if c, _, _ := store.Lookup(t.Context(), "c1"); c.Name != marotte.DefaultChatName {
		t.Errorf("Name = %q, want the user's %q kept", c.Name, marotte.DefaultChatName)
	}
}
