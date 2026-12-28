package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// recordContext records every _kiro/session/context call b is sent, installed before b serves a door; the reader it
// returns lists their params in call order.
func recordContext(b *fakeBridge) func() []map[string]any {
	var mu sync.Mutex
	var sent []map[string]any
	b.onCallFails = func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method == marotte.MethodSessionContext {
			mu.Lock()
			sent = append(sent, p)
			mu.Unlock()
		}
		return nil, nil, false, nil
	}
	return func() []map[string]any {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(sent)
	}
}

// contextStore answers _kiro/session/context as KAS's handleContext does: paths kept as the exact strings added
// (seed is what the session already holds), removed only by that same string, listed by show. It answers the remove
// requests sent so far, each the string named; failRemove makes every remove a refusal KAS handled.
func contextStore(b *fakeBridge, seed ...string) (removes func() []string, failRemove func()) {
	var mu sync.Mutex
	held := map[string]bool{}
	var removed []string
	refuse := false
	for _, p := range seed {
		held[p] = true
	}
	b.setOnCall(func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != marotte.MethodSessionContext {
			return nil, nil, false
		}
		mu.Lock()
		defer mu.Unlock()
		path, _ := p["path"].(string)
		var r marotte.SessionContextResult
		switch p["subcommand"] {
		case marotte.SessionContextAdd:
			r = marotte.SessionContextResult{Success: true, Message: "Added '" + path + "' to context"}
			if held[path] {
				r.Message = "'" + path + "' is already in context"
			}
			held[path] = true
		case marotte.SessionContextRemove:
			removed = append(removed, path)
			r = marotte.SessionContextResult{Success: true, Message: "'" + path + "' is not in context"}
			if refuse {
				r = marotte.SessionContextResult{Message: "Failed to remove '" + path + "'"}
			} else if held[path] {
				r.Message = "Removed '" + path + "' from context"
				delete(held, path)
			}
		case marotte.SessionContextShow:
			r.Success = true
			for p := range held {
				r.Entries = append(r.Entries, marotte.ContextFileEntry{Path: p, Category: "file"})
			}
		}
		raw, _ := json.Marshal(r)
		return raw, nil, true
	})
	removes = func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(removed)
	}
	failRemove = func() {
		mu.Lock()
		defer mu.Unlock()
		refuse = true
	}
	return removes, failRemove
}

func editContext(t *testing.T, h *Runtime, edit marotte.EditContextCommand) marotte.EditContextResult {
	t.Helper()
	res, err := h.EditContext(t.Context(), "c1", edit)
	if err != nil {
		t.Fatalf("EditContext(%+v): %v", edit, err)
	}
	return res
}

func TestEditContext_AddSendsTheResolvedAbsolutePath(t *testing.T) {
	br := newFakeBridge()
	contextParams := recordContext(br)
	h, cs := botRuntime(t, br)
	seedModeChat(t, cs, "c1", false, true)

	res := editContext(t, h, marotte.EditContextCommand{Subcommand: "add", Paths: []string{"docs/a.md"}})

	sent := contextParams()
	want := map[string]any{"sessionId": botSessionID(t, cs, "c1"), "subcommand": "add", "path": "/tmp/work/docs/a.md"}
	if len(sent) != 1 || !jsonEqual(t, sent[0], want) {
		t.Errorf("sent %v, want one %v", sent, want)
	}
	if len(res.Lines) != 1 || res.Lines[0].Path != "/tmp/work/docs/a.md" || !res.Lines[0].Success {
		t.Errorf("lines = %+v, want one successful line for /tmp/work/docs/a.md", res.Lines)
	}
}

func TestEditContext_RemoveMatchesARelativeAdd(t *testing.T) {
	for _, tc := range []struct{ name, remove string }{
		{"removed as typed", "docs/a.md"},
		{"removed by its absolute path", "/tmp/work/docs/a.md"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			br := newFakeBridge()
			contextStore(br)
			h, cs := botRuntime(t, br)
			seedModeChat(t, cs, "c1", false, true)

			editContext(t, h, marotte.EditContextCommand{Subcommand: "add", Paths: []string{"docs/a.md"}})
			res := editContext(t, h, marotte.EditContextCommand{Subcommand: "remove", Paths: []string{tc.remove}})

			want := marotte.ContextFileLine{Path: "/tmp/work/docs/a.md", Message: contextRemoved, Success: true}
			if len(res.Lines) != 1 || res.Lines[0] != want {
				t.Errorf("lines = %+v, want %+v", res.Lines, want)
			}
		})
	}
}

// A pin the session already holds is removed by the string it stored: as typed for one added before marotte resolved
// paths, and a literal wildcard name whose file is gone.
func TestEditContext_RemoveSendsTheStoredPath(t *testing.T) {
	for _, tc := range []struct{ name, stored, remove string }{
		{"a relative pin", "docs/a.md", "docs/a.md"},
		{"a relative pin named by its absolute path", "docs/a.md", "/tmp/work/docs/a.md"},
		{"a deleted file named with a bracket", "/tmp/work/[id].ts", "[id].ts"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			br := newFakeBridge()
			removes, _ := contextStore(br, tc.stored)
			h, cs := botRuntime(t, br)
			seedModeChat(t, cs, "c1", false, true)

			res := editContext(t, h, marotte.EditContextCommand{Subcommand: "remove", Paths: []string{tc.remove}})

			if sent := removes(); len(res.Lines) != 1 || res.Lines[0].Message != contextRemoved || !slices.Equal(sent, []string{tc.stored}) {
				t.Errorf("lines = %+v, removes sent %q; want %q removed", res.Lines, sent, tc.stored)
			}
		})
	}
}

// With a pin stored under two spellings, each remove takes the spelling it names, and a batch naming both removes both.
func TestEditContext_RemoveTellsTwoSpellingsApart(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove []string
		want   []string
	}{
		{"the relative one", []string{"docs/a.md"}, []string{"docs/a.md"}},
		{"the absolute one", []string{"/tmp/work/docs/a.md"}, []string{"/tmp/work/docs/a.md"}},
		{"both in one batch", []string{"/tmp/work/docs/a.md", "docs/a.md"}, []string{"/tmp/work/docs/a.md", "docs/a.md"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			br := newFakeBridge()
			removes, _ := contextStore(br, "docs/a.md", "/tmp/work/docs/a.md")
			h, cs := botRuntime(t, br)
			seedModeChat(t, cs, "c1", false, true)

			res := editContext(t, h, marotte.EditContextCommand{Subcommand: "remove", Paths: tc.remove})

			if sent := removes(); !slices.Equal(sent, tc.want) {
				t.Errorf("removes sent %q, want %q", sent, tc.want)
			}
			for i := range tc.want {
				if i >= len(res.Lines) || res.Lines[i].Message != contextRemoved {
					t.Errorf("lines = %+v, want line %d removed", res.Lines, i)
				}
			}
		})
	}
}

// With a pin stored under two spellings, a line naming neither exactly is refused rather than guessed, and a batch
// naming one spelling twice removes it once and never falls through to the other.
func TestEditContext_RemoveRefusesAGuessAndARepeat(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove []string
		want   []string
		kept   []string
	}{
		{"a third spelling", []string{"./docs/a.md"}, []string{contextRemoveAmbiguous}, []string{"docs/a.md", "/tmp/work/docs/a.md"}},
		{
			"one spelling twice",
			[]string{"/tmp/work/docs/a.md", "/tmp/work/docs/a.md"},
			[]string{contextRemoved, contextRemoveRepeated},
			[]string{"docs/a.md"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			br := newFakeBridge()
			contextStore(br, "docs/a.md", "/tmp/work/docs/a.md")
			h, cs := botRuntime(t, br)
			seedModeChat(t, cs, "c1", false, true)

			res := editContext(t, h, marotte.EditContextCommand{Subcommand: "remove", Paths: tc.remove})
			shown := editContext(t, h, marotte.EditContextCommand{Subcommand: "show"})

			for i, want := range tc.want {
				if i >= len(res.Lines) || res.Lines[i].Message != want {
					t.Errorf("lines = %+v, want %q at %d", res.Lines, want, i)
				}
			}
			var kept []string
			for _, e := range shown.Entries {
				kept = append(kept, e.Path)
			}
			slices.Sort(kept)
			want := slices.Sorted(slices.Values(tc.kept))
			if !slices.Equal(kept, want) {
				t.Errorf("pins left = %v, want %v", kept, want)
			}
		})
	}
}

// A line resolving to a pin an earlier exact line of the batch already claimed is a repeat, in either order, and is
// never sent, whether the first remove lands or is refused.
func TestEditContext_RemoveRefusesAnAliasOfAClaimedPin(t *testing.T) {
	for _, tc := range []struct {
		name   string
		remove []string
		want   []string
	}{
		{"alias after the exact line", []string{"/tmp/work/a", "./a"}, []string{contextRemoved, contextRemoveRepeated}},
		{"alias before the exact line", []string{"./docs/a.md", "/tmp/work/docs/a.md"}, []string{contextRemoveRepeated, contextRemoved}},
	} {
		for _, fail := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s, first remove refused %v", tc.name, fail), func(t *testing.T) {
				br := newFakeBridge()
				exact := tc.remove[slices.IndexFunc(tc.remove, filepath.IsAbs)]
				removes, failRemove := contextStore(br, exact)
				if fail {
					failRemove()
				}
				h, cs := botRuntime(t, br)
				seedModeChat(t, cs, "c1", false, true)

				res := editContext(t, h, marotte.EditContextCommand{Subcommand: "remove", Paths: tc.remove})

				if sent := removes(); !slices.Equal(sent, []string{exact}) {
					t.Errorf("removes sent %q, want only %q", sent, exact)
				}
				want := slices.Clone(tc.want)
				if fail {
					want[slices.Index(want, contextRemoved)] = contextRefused
				}
				for i, w := range want {
					if i >= len(res.Lines) || res.Lines[i].Message != w {
						t.Errorf("lines = %+v, want %q at %d", res.Lines, w, i)
					}
				}
			})
		}
	}
}

// A KAS reply is shown in marotte's words: a refusal's message, an RPC error's text and data, and an undecodable reply
// reach no line.
func TestEditContext_LinesCarryNoEngineText(t *testing.T) {
	const marker = "x-api-key: M4RK3R"
	for name, answer := range map[string]func() (json.RawMessage, error){
		"a handled refusal": func() (json.RawMessage, error) {
			return json.RawMessage(`{"success":false,"message":"` + marker + `"}`), nil
		},
		"an RPC error": func() (json.RawMessage, error) {
			return nil, &marotte.RPCError{Code: -32603, Message: marker, Data: json.RawMessage(`{"details":"` + marker + `"}`)}
		},
		"an undecodable reply": func() (json.RawMessage, error) {
			return json.RawMessage(`{"success":true,"message":{"v":"` + marker + `"}}`), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			br := newFakeBridge()
			br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
				if method != marotte.MethodSessionContext {
					return nil, nil, false, nil
				}
				raw, err := answer()
				return raw, nil, err == nil, err
			}
			h, cs := botRuntime(t, br)
			seedModeChat(t, cs, "c1", false, true)
			logs := captureLogs(t)

			res := editContext(t, h, marotte.EditContextCommand{Subcommand: "add", Paths: []string{"a.md"}})

			if len(res.Lines) != 1 || res.Lines[0].Success || strings.Contains(res.Lines[0].Message, "M4RK3R") {
				t.Errorf("lines = %+v, want one failed line without the marker", res.Lines)
			}
			if strings.Contains(logs.String(), "M4RK3R") {
				t.Errorf("log holds the marker: %s", logs.String())
			}
		})
	}
}

// A remove whose list read fails sends nothing and says so, never a guessed spelling.
func TestEditContext_RemoveAfterAFailedListSendsNothing(t *testing.T) {
	br := newFakeBridge()
	var removes int
	br.setOnCall(func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool) {
		if method != marotte.MethodSessionContext {
			return nil, nil, false
		}
		if p["subcommand"] == marotte.SessionContextRemove {
			removes++
		}
		raw, _ := json.Marshal(marotte.SessionContextResult{})
		return raw, nil, true
	})
	h, cs := botRuntime(t, br)
	seedModeChat(t, cs, "c1", false, true)

	res := editContext(t, h, marotte.EditContextCommand{Subcommand: "remove", Paths: []string{"docs/a.md"}})

	if removes != 0 || len(res.Lines) != 1 || res.Lines[0].Success || res.Lines[0].Message != contextListFailed {
		t.Errorf("removes = %d, lines = %+v; want none sent and the list failure", removes, res.Lines)
	}
}

// A draft has no role to open a session on, and the start that would make it a Bot cannot overtake an edit refused here.
func TestEditContext_RefusesADraftBot(t *testing.T) {
	br := newFakeBridge()
	contextParams := recordContext(br)
	h, cs := botRuntime(t, br)
	seedModeChat(t, cs, "c1", true, false)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Bot.StartedAt = 0
		return true
	}); err != nil {
		t.Fatal(err)
	}

	_, err := h.EditContext(t.Context(), "c1", marotte.EditContextCommand{Subcommand: "clear"})

	if _, reason, _ := command.StatusOf(err); !errors.Is(err, marotte.ErrBotDraft) || reason != "bot_draft" {
		t.Errorf("err = %v (reason %q), want 409 bot_draft", err, reason)
	}
	if n := br.startCount(); n != 0 {
		t.Errorf("%d doors ran for a draft, want none", n)
	}
	if sent := contextParams(); len(sent) != 0 {
		t.Errorf("sent %v, want nothing", sent)
	}
}

// A record that could not be read may still exist, so it is no 404.
func TestEditContext_AnUnreadableRecordIsNotNotFound(t *testing.T) {
	cs := newTestChatStore(t)
	store := &unreadableOnce{testChatStore: cs, chatID: "c1"}
	h := newRuntimeOn(context.Background(), t.TempDir(), fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), store)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })
	cs.seed(t, "c1", func(c *marotte.Chat) { c.Name = "A" })
	store.failing.Store(true)

	_, err := h.EditContext(t.Context(), "c1", marotte.EditContextCommand{Subcommand: "show"})

	if code, _, _ := command.StatusOf(err); code != http.StatusServiceUnavailable || !errors.Is(err, errChatUnreadable) {
		t.Errorf("err = %v (status %d), want errChatUnreadable at 503", err, code)
	}
	if strings.Contains(err.Error(), "chat header unreadable") {
		t.Errorf("err = %v, want the storage cause kept out of the answer", err)
	}
}

func TestEditContext_RefusesAStartedBotsEdits(t *testing.T) {
	for _, edit := range []marotte.EditContextCommand{
		{Subcommand: "add", Paths: []string{"notes.md"}},
		{Subcommand: "remove", Paths: []string{"notes.md"}},
		{Subcommand: "clear"},
	} {
		t.Run(edit.Subcommand, func(t *testing.T) {
			br := reporting(marotte.BotRoleID, marotte.DefaultModeID, marotte.BotRoleID)
			contextParams := recordContext(br)
			h, cs := botRuntime(t, br)
			seedModeChat(t, cs, "c1", true, true)

			_, err := h.EditContext(t.Context(), "c1", edit)

			if !errors.Is(err, command.ErrBotContextOwned) {
				t.Errorf("err = %v, want ErrBotContextOwned", err)
			}
			if sent := contextParams(); len(sent) != 0 {
				t.Errorf("sent %v, want nothing", sent)
			}
		})
	}
	t.Run("show is served", func(t *testing.T) {
		br := reporting(marotte.BotRoleID, marotte.DefaultModeID, marotte.BotRoleID)
		contextParams := recordContext(br)
		h, cs := botRuntime(t, br)
		seedModeChat(t, cs, "c1", true, true)

		res := editContext(t, h, marotte.EditContextCommand{Subcommand: "show"})

		sent := contextParams()
		if len(sent) == 0 || sent[len(sent)-1]["subcommand"] != "show" {
			t.Errorf("sent %v, want a show last", sent)
		}
		if len(res.Lines) != 1 || !res.Lines[0].Success {
			t.Errorf("lines = %+v, want one successful line", res.Lines)
		}
	})
}

func TestEditContext_ResumesABridgelessChat(t *testing.T) {
	br := newFakeBridge()
	contextParams := recordContext(br)
	h, cs := botRuntime(t, br)
	seedModeChat(t, cs, "c1", false, true)
	if h.coord.bridgeFor("c1") != nil {
		t.Fatal("the chat has a bridge before the edit")
	}

	editContext(t, h, marotte.EditContextCommand{Subcommand: "add", Paths: []string{"/abs/a.md"}})

	if n := br.startCount(); n != 1 {
		t.Errorf("%d doors ran, want 1", n)
	}
	sent := contextParams()
	if len(sent) != 1 || sent[0]["sessionId"] != "sess_c1" {
		t.Errorf("sent %v, want one call on the resumed session sess_c1", sent)
	}
}

func TestEditContext_RefusesAWildcardAndSendsNothing(t *testing.T) {
	br := newFakeBridge()
	contextParams := recordContext(br)
	h, cs := botRuntime(t, br)
	seedModeChat(t, cs, "c1", false, true)

	res := editContext(t, h, marotte.EditContextCommand{Subcommand: "add", Paths: []string{"*.md"}, Force: true})

	if len(res.Lines) != 1 || res.Lines[0].Success || res.Lines[0].Message != contextWildcardRefused {
		t.Errorf("lines = %+v, want one wildcard refusal", res.Lines)
	}
	if n := br.startCount(); n != 0 {
		t.Errorf("%d doors ran for an edit with nothing to send, want none", n)
	}
	if sent := contextParams(); len(sent) != 0 {
		t.Errorf("sent %v, want nothing", sent)
	}
}

// An existing file whose name holds a wildcard character names one literal path, which KAS stats as it is.
func TestEditContext_SendsAnExistingFileNamedWithABracket(t *testing.T) {
	file := filepath.Join(t.TempDir(), "[id].ts")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	br := newFakeBridge()
	contextParams := recordContext(br)
	h, cs := botRuntime(t, br)
	seedModeChat(t, cs, "c1", false, true)

	editContext(t, h, marotte.EditContextCommand{Subcommand: "add", Paths: []string{file}})

	if sent := contextParams(); len(sent) != 1 || sent[0]["path"] != file {
		t.Errorf("sent %v, want one add of %s", sent, file)
	}
}

func TestEditContext_ClearAndShowSendNoPath(t *testing.T) {
	entries := []marotte.ContextFileEntry{{Path: "docs/a.md", Category: "file", Matched: true}}
	for _, sub := range []string{"clear", "show"} {
		t.Run(sub, func(t *testing.T) {
			br := newFakeBridge()
			raw, _ := json.Marshal(marotte.SessionContextResult{Success: true, Entries: entries})
			br.setCallResult(marotte.MethodSessionContext, raw)
			contextParams := recordContext(br)
			h, cs := botRuntime(t, br)
			seedModeChat(t, cs, "c1", false, true)

			res := editContext(t, h, marotte.EditContextCommand{Subcommand: sub})

			sent := contextParams()
			want := map[string]any{"sessionId": botSessionID(t, cs, "c1"), "subcommand": sub}
			if len(sent) != 1 || !jsonEqual(t, sent[0], want) {
				t.Errorf("sent %v, want one %v", sent, want)
			}
			wantEntries := entries
			if sub == "clear" {
				wantEntries = nil
			}
			if !slices.Equal(res.Entries, wantEntries) {
				t.Errorf("entries = %+v, want %+v", res.Entries, wantEntries)
			}
		})
	}
}

func TestEditContext_AFailedCallFailsItsLineOnly(t *testing.T) {
	br := newFakeBridge()
	var mu sync.Mutex
	br.onCallFails = func(method string, p map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if method != marotte.MethodSessionContext {
			return nil, nil, false, nil
		}
		mu.Lock()
		defer mu.Unlock()
		if p["path"] == "/tmp/work/lost.md" {
			return nil, nil, false, errors.New("write: broken pipe")
		}
		return json.RawMessage(`{"success":true,"message":"Added '/tmp/work/kept.md' to context"}`), nil, true, nil
	}
	h, cs := botRuntime(t, br)
	seedModeChat(t, cs, "c1", false, true)

	res := editContext(t, h, marotte.EditContextCommand{Subcommand: "add", Paths: []string{"lost.md", "kept.md"}})

	if len(res.Lines) != 2 || res.Lines[0].Success || res.Lines[0].Message == "" || !res.Lines[1].Success {
		t.Errorf("lines = %+v, want a failed line for lost.md then a successful one for kept.md", res.Lines)
	}
}

func TestEditContext_AnUnknownChatIsNotFound(t *testing.T) {
	h, _ := botRuntime(t)

	_, err := h.EditContext(t.Context(), "c-none", marotte.EditContextCommand{Subcommand: "show"})

	if !errors.Is(err, command.ErrChatNotFound) {
		t.Errorf("err = %v, want ErrChatNotFound", err)
	}
}

func TestWorkspacePath(t *testing.T) {
	t.Parallel()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, typed, want string }{
		{"relative", "docs", "/tmp/work/docs"},
		{"relative cleaned", "a/../b", "/tmp/work/b"},
		{"absolute", "/abs//path/", "/abs/path"},
		{"home", "~/notes/a.md", filepath.Join(home, "notes/a.md")},
		{"home alone", "~", home},
		{"a tilde that names no home", "~user/a", "/tmp/work/~user/a"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := workspacePath("/tmp/work", tc.typed); got != tc.want {
				t.Errorf("workspacePath(%q) = %q, want %q", tc.typed, got, tc.want)
			}
		})
	}
}
