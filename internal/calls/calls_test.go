package calls_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/cplieger/go/api"
	"github.com/cplieger/marotte/internal/calls"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// core records the commands it gets and answers them all with answer or err.
type core struct {
	got     []*marotte.ClientCommand
	answer  any
	err     error
	working bool
	asking  bool
	waited  int
}

func (c *core) Command(_ context.Context, cmd *marotte.ClientCommand) (any, error) {
	c.got = append(c.got, cmd)
	return c.answer, c.err
}

func (c *core) AwaitRest(context.Context, marotte.ChatID) (working, asking bool) {
	c.waited++
	return c.working, c.asking
}

type fixture struct {
	t     *testing.T
	core  *core
	store *chat.Store
	h     http.Handler
}

func newFixture(t *testing.T, opts ...chat.StoreOption) *fixture {
	t.Helper()
	store, err := chat.NewStore(t.TempDir(), opts...)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, core: &core{}, store: store}
	list, err := calls.New(calls.Core{Chats: store, Commands: f.core}, calls.ProgramGuard(t.Context()), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(list.Stop)
	f.h = list.Bare()
	return f
}

// ask sends one request and reads the answer into out.
func (f *fixture) ask(method, path, body string, out any) int {
	f.t.Helper()
	r := httptest.NewRequestWithContext(f.t.Context(), method, path, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			f.t.Fatalf("%s %s = %d %s: %v", method, path, w.Code, w.Body, err)
		}
	}
	return w.Code
}

func (f *fixture) refused(method, path, body string) (status int, code string) {
	f.t.Helper()
	var e struct {
		Code string `json:"code"`
	}
	status = f.ask(method, path, body, &e)
	return status, e.Code
}

// talk opens a turn in chat c1 and writes one entry of each given kind into it.
func (f *fixture) talk(prompt *marotte.EntryPrompt, entries ...marotte.Entry) string {
	f.t.Helper()
	open, err := f.store.OpenTurn(f.t.Context(), "c1", &chat.TurnSpec{Source: marotte.TurnOpenNamePrompt, Prompt: prompt},
		func(c *marotte.Chat) { c.Name = "first" })
	if err != nil {
		f.t.Fatal(err)
	}
	for i := range entries {
		e := entries[i]
		e.Turn = open.Turn
		if err := f.store.Append(f.t.Context(), "c1", &e); err != nil {
			f.t.Fatal(err)
		}
	}
	return open.Turn
}

func entry(id string, kind marotte.EntryKind, payload any) marotte.Entry {
	raw, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return marotte.Entry{ID: id, Kind: kind, Payload: raw}
}

// TestDescription_IsOfTheseCalls: the file the program carries is what cmd/api-codegen writes today.
func TestDescription_IsOfTheseCalls(t *testing.T) {
	list, err := calls.New(calls.Core{}, calls.ProgramGuard(t.Context()), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	want, _, err := list.Generate()
	if err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile("openapi.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Error("internal/calls/openapi.json is out of date: go run ./cmd/api-codegen")
	}
}

func TestRead_PutsATurnTogether(t *testing.T) {
	var tail []chat.OpenTurnTail
	f := newFixture(t,
		chat.WithLiveTurn(func(marotte.ChatID) (bool, marotte.LiveRev) { return true, marotte.LiveRev{Epoch: "e", N: 1} }),
		chat.WithOpenTurns(func(marotte.ChatID) []chat.OpenTurnTail { return tail }))
	first := f.talk(&marotte.EntryPrompt{ID: "m1", Text: "do it", Caller: &marotte.Caller{Label: "grelot"}},
		entry("e1", marotte.EntryKindThinking, marotte.EntryThinking{Text: "a thought"}),
		entry("e2", marotte.EntryKindText, marotte.EntryText{Text: "one"}),
		entry("e3", marotte.EntryKindText, marotte.EntryText{Text: "two"}),
		entry("e4", marotte.EntryKindTurnClose, marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeFailed, FailureReason: "why"}))
	second := f.talk(&marotte.EntryPrompt{ID: "m2", Text: "again"})
	tail = []chat.OpenTurnTail{{ID: second, Entries: []marotte.OpenEntry{
		{Turn: second, ID: "o1", Kind: marotte.EntryKindText, Text: "still wri"},
		{Turn: second, ID: "o2", Kind: marotte.EntryKindText, Text: "a sub-agent's words", Lane: "x"},
	}}}

	var page calls.ChatPage
	if code := f.ask("GET", "/api/chats/c1", "", &page); code != http.StatusOK {
		t.Fatalf("status %d", code)
	}
	if len(page.Turns) != 2 || page.Chat.Name != "first" || !page.Working || page.Older {
		t.Fatalf("page = %+v", page)
	}
	one, two := page.Turns[0], page.Turns[1]
	if one.ID != first || one.Number != 1 || one.Message != "do it" || one.From != "grelot" || one.Ended != "failed" || one.Failure != "why" {
		t.Errorf("first turn = %+v", one)
	}
	if one.Reply != "one\n\ntwo" {
		t.Errorf("reply = %q, want the texts without the thought", one.Reply)
	}
	if two.Reply != "still wri" || two.Ended != "" {
		t.Errorf("open turn = %+v, want what is written so far, without a sub-agent's words", two)
	}
	if one.Entries != nil {
		t.Errorf("entries = %+v without entries=true", one.Entries)
	}

	page = calls.ChatPage{}
	f.ask("GET", "/api/chats/c1?turns=1&entries=true&before="+second, "", &page)
	if len(page.Turns) != 1 || page.Turns[0].ID != first {
		t.Fatalf("before %s = %+v", second, page.Turns)
	}
	var kinds []string
	for _, e := range page.Turns[0].Entries {
		kinds = append(kinds, e.Kind)
		if (e.Text == "") == (e.Detail == nil) {
			t.Errorf("entry %s has text %q and detail %s, want exactly one", e.Kind, e.Text, e.Detail)
		}
	}
	if got := strings.Join(kinds, " "); got != "turn_open thinking text text turn_close" {
		t.Errorf("entries = %s", got)
	}
}

func TestRead_RefusesWhatIsNotThere(t *testing.T) {
	f := newFixture(t)
	f.talk(&marotte.EntryPrompt{ID: "m1", Text: "x"})
	for path, want := range map[string]string{
		"/api/chats/c2":                    "chat_not_found",
		"/api/chats/c2/export":             "chat_not_found",
		"/api/chats/c2/rest":               "chat_not_found",
		"/api/chats/c1?before=t-gone":      "turn_not_found",
		"/api/chats/c1?before=a%20b":       "turn_not_found",
		"/api/chats/c1?turns=201":          "invalid_request",
		"/api/chats/%2e%2e%2fconfig":       "not_found",
		"/api/chats/a.b":                   "invalid_request",
		"/api/chats/search":                "invalid_request",
		"/api/chats/c1/messages/elsewhere": "not_found",
	} {
		if status, code := f.refused("GET", path, ""); code != want {
			t.Errorf("GET %s = %d %s, want %s", path, status, code, want)
		}
	}
	if f.core.waited != 0 {
		t.Error("a wait began for a chat that does not exist")
	}
}

func TestListSearchExport(t *testing.T) {
	f := newFixture(t)
	f.talk(&marotte.EntryPrompt{ID: "m1", Text: "find the zanzibar"})
	var list calls.ChatList
	if f.ask("GET", "/api/chats", "", &list); len(list.Chats) != 1 || list.Chats[0].ID != "c1" || list.Chats[0].Waiting == nil {
		t.Errorf("list = %+v", list)
	}
	var found calls.ChatsFound
	if f.ask("GET", "/api/chats/search?words=zanzibar", "", &found); found.All != 1 || len(found.Chats) != 1 || found.Chats[0].ID != "c1" {
		t.Errorf("found = %+v", found)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/api/chats/c1/export", http.NoBody))
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "find the zanzibar") {
		t.Errorf("export = %d %s", w.Code, w.Body)
	}
}

func TestSend_IsThePromptCommandOfAProgram(t *testing.T) {
	f := newFixture(t)
	f.talk(&marotte.EntryPrompt{ID: "m1", Text: "x"})
	f.core.answer = map[string]any{"ok": true, "message_id": "m9", "as": command.SubmitQueued, "run": marotte.RunView{}}
	var sent calls.MessageSent
	code := f.ask("POST", "/api/chats/c1/messages",
		`{"text":"look","when":"after","message_id":"m9","from":"Animap","files":["docs/a.md"]}`, &sent)
	if code != http.StatusOK || sent != (calls.MessageSent{MessageID: "m9", As: "queued"}) {
		t.Fatalf("sent = %d %+v", code, sent)
	}
	got := f.core.got[0]
	var p marotte.PromptCommand
	if err := json.Unmarshal(got.Payload, &p); err != nil {
		t.Fatal(err)
	}
	if got.Type != marotte.CmdPrompt || got.ChatID != "c1" || got.Caller != "Animap" {
		t.Errorf("command = %+v", got)
	}
	if p.Text != "look" || p.MessageID != "m9" || p.InterruptMode != marotte.InterruptQueue || p.Composer ||
		len(p.Attachments) != 1 || p.Attachments[0] != (marotte.Attachment{Path: "docs/a.md", Name: "a.md"}) {
		t.Errorf("payload = %+v", p)
	}

	held := marotte.RunView{Entries: []marotte.RunEntryView{{
		ID: "m9", State: marotte.RunHeld, Row: &marotte.QueuedPrompt{ID: "m9", Text: "look"},
	}}}
	f.core.answer = map[string]any{"message_id": "m9", "as": command.SubmitQueued, "run": held}
	if f.ask("POST", "/api/chats/c1/messages", `{"text":"look","message_id":"m9"}`, &sent); !sent.Held {
		t.Errorf("sent = %+v, want held: it waits for a person", sent)
	}

	f.core.got = f.core.got[:1]
	f.ask("POST", "/api/chats/c1/messages", `{"text":"look"}`, &sent)
	if err := json.Unmarshal(f.core.got[1].Payload, &p); err != nil || p.MessageID == "" || p.MessageID == "m9" {
		t.Errorf("a message without an id went out as %q (%v), want a new one", p.MessageID, err)
	}
}

// TestChange_OfAnUnknownChatReachesNoCommand: the core would make the chat.
func TestChange_OfAnUnknownChatReachesNoCommand(t *testing.T) {
	f := newFixture(t)
	for _, c := range [][3]string{
		{"POST", "/api/chats/nope/messages", `{"text":"x"}`},
		{"POST", "/api/chats/nope/stop", ""},
		{"PUT", "/api/chats/nope/name", `{"name":"x"}`},
	} {
		if status, code := f.refused(c[0], c[1], c[2]); status != http.StatusNotFound || code != "chat_not_found" {
			t.Errorf("%s %s = %d %s", c[0], c[1], status, code)
		}
	}
	if len(f.core.got) != 0 {
		t.Errorf("commands = %+v, want none", f.core.got)
	}
}

func TestWait_SaysHowTheChatStands(t *testing.T) {
	f := newFixture(t)
	f.talk(&marotte.EntryPrompt{ID: "m1", Text: "x"}, entry("e1", marotte.EntryKindText, marotte.EntryText{Text: "done"}))
	f.core.working, f.core.asking = true, true
	var rest calls.ChatRest
	f.ask("GET", "/api/chats/c1/rest", "", &rest)
	if !rest.Working || !rest.Asking || rest.Turn == nil || rest.Turn.Reply != "done" {
		t.Errorf("rest = %+v", rest)
	}
}

// TestWait_ATurnThatBeganSinceIsNoRest: a message can arrive between the end of the wait and the read of the page.
func TestWait_ATurnThatBeganSinceIsNoRest(t *testing.T) {
	f := newFixture(t, chat.WithLiveTurn(func(marotte.ChatID) (bool, marotte.LiveRev) { return true, marotte.LiveRev{Epoch: "e", N: 2} }))
	f.talk(&marotte.EntryPrompt{ID: "m1", Text: "x"})
	var rest calls.ChatRest
	if f.ask("GET", "/api/chats/c1/rest", "", &rest); !rest.Working {
		t.Errorf("rest = %+v beside a running turn", rest)
	}
}

// TestRefusal_KeepsAPathOutOfTheAnswer: what a failed read or an engine says can carry one.
func TestRefusal_KeepsAPathOutOfTheAnswer(t *testing.T) {
	f := newFixture(t)
	f.talk(&marotte.EntryPrompt{ID: "m1", Text: "x"})
	for _, err := range []error{
		command.StatusError(http.StatusServiceUnavailable, errors.New("open /config/chats/c1: denied")),
		command.StatusError(http.StatusInternalServerError, errors.New("open /config/chats/c1: denied")),
	} {
		f.core.err = err
		var e struct {
			Message string `json:"message"`
		}
		if f.ask("POST", "/api/chats/c1/messages", `{"text":"x"}`, &e); strings.Contains(e.Message, "/config") || e.Message == "" {
			t.Errorf("message = %q", e.Message)
		}
	}
}

func TestRefusals_NameTheCoresReasons(t *testing.T) {
	f := newFixture(t)
	f.talk(&marotte.EntryPrompt{ID: "m1", Text: "x"})
	for _, c := range []struct {
		err    error
		code   string
		status int
	}{
		{command.StatusErrorReason(http.StatusConflict, "chat_closed", errors.New("x")), "chat_closed", http.StatusGone},
		{command.StatusErrorReason(http.StatusGone, "session_closed", errors.New("x")), "chat_closed", http.StatusGone},
		{command.StatusErrorReason(http.StatusUnprocessableEntity, "id_in_use", errors.New("x")), "id_in_use", http.StatusConflict},
		{command.StatusErrorReason(http.StatusForbidden, "owner_only", errors.New("x")), "owner_only", http.StatusForbidden},
		{command.StatusErrorReason(http.StatusConflict, "a_new_reason", errors.New("x")), "not_now", http.StatusConflict},
		{command.StatusError(http.StatusBadRequest, errors.New("x")), "not_accepted", http.StatusBadRequest},
		{command.StatusError(http.StatusRequestEntityTooLarge, errors.New("x")), "too_long", http.StatusRequestEntityTooLarge},
		{command.StatusError(http.StatusBadGateway, errors.New("x")), "unavailable", http.StatusServiceUnavailable},
		{command.StatusError(http.StatusInternalServerError, errors.New("x")), "internal_error", http.StatusInternalServerError},
		{errors.New("a path nobody may see"), "internal_error", http.StatusInternalServerError},
	} {
		f.core.err = c.err
		status, code := f.refused("POST", "/api/chats/c1/messages", `{"text":"x"}`)
		if code != c.code || status != c.status {
			t.Errorf("%v = %d %s, want %d %s", c.err, status, code, c.status, c.code)
		}
	}
}

// TestProgramGuard_AdmitsNoOwnersPermission: whoever reaches the socket may be an agent.
func TestProgramGuard_AdmitsNoOwnersPermission(t *testing.T) {
	guard := calls.ProgramGuard(t.Context())
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", http.NoBody)
	for _, need := range []string{"approvals.answer", "rules.change", "bots.write", "connections.manage", ""} {
		if _, err := guard(r, need); err == nil {
			t.Errorf("a program was admitted to %q", need)
		}
	}
	for _, need := range []string{"chats.read", "chats.write", api.SignedIn} {
		if _, err := guard(r, need); err != nil {
			t.Errorf("a program was refused %q: %v", need, err)
		}
	}
}
