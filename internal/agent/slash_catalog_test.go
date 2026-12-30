package agent

import (
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// slashFrameOf is a chat session's available_commands_update listing names as saved prompts.
func slashFrameOf(t *testing.T, names ...string) *marotte.RPCResponse {
	t.Helper()
	cmds := make([]map[string]any, 0, len(names))
	for _, n := range names {
		cmds = append(cmds, map[string]any{"name": n, "description": n, "_meta": map[string]any{"kiro": map[string]any{"type": "prompt"}}})
	}
	update := map[string]any{"sessionUpdate": "available_commands_update", "availableCommands": cmds}
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{"update": update})}
}

// slashMenuOf is GET /api/slash-commands's names, with ?chat_id=chatID when it is not empty.
func slashMenuOf(t *testing.T, h *Runtime, chatID marotte.ChatID) (names []string, ready bool) {
	t.Helper()
	target := "/api/slash-commands"
	if chatID != "" {
		target += "?chat_id=" + string(chatID)
	}
	rec := httptest.NewRecorder()
	h.handleSlashCommands(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, http.NoBody))
	var resp marotte.SlashCommandsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode %q: %v", rec.Body.String(), err)
	}
	for _, c := range resp.Commands {
		names = append(names, c.Name)
	}
	return names, resp.Ready
}

// noSlashRefresh keeps h's workspace list as the test sets it: a chat's frame unlike it starts no observer pass.
func noSlashRefresh(h *Runtime) {
	h.slash.mu.Lock()
	defer h.slash.mu.Unlock()
	h.slash.refresh = nil
}

func seedSlashChats(t *testing.T, cs *testChatStore, ids ...marotte.ChatID) {
	t.Helper()
	for _, id := range ids {
		if _, err := cs.Mutate(t.Context(), id, func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true }); err != nil {
			t.Fatalf("seed %s: %v", id, err)
		}
	}
}

// KAS lists its bundled /review only for a session with code review, so a Spec chat opening after an Agent chat must
// leave the Agent chat's menu as its own session listed it.
func TestSlashCatalog_EachChatReadsItsOwnSessionsList(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	noSlashRefresh(h)
	seedSlashChats(t, cs, "c-agent", "c-spec")
	h.translateACPEvent("c-agent", h.originOf("c-agent"), slashFrameOf(t, "style", "review"))
	h.translateACPEvent("c-spec", h.originOf("c-spec"), slashFrameOf(t, "style"))

	if got, ready := slashMenuOf(t, h, "c-agent"); !ready || !slices.Equal(got, []string{"style", "review"}) {
		t.Errorf("the Agent chat's menu = %v (ready %v), want [style review]", got, ready)
	}
	if got, _ := slashMenuOf(t, h, "c-spec"); !slices.Equal(got, []string{"style"}) {
		t.Errorf("the Spec chat's menu = %v, want [style]", got)
	}
}

// A chat with no session of its own, and a read naming no chat, get the workspace list, which only an observer pass
// writes: a chat's frame carries its session's own entries (an Agent chat's /review), which a Spec chat must not offer.
func TestSlashCatalog_AChatWithNoListReadsTheObserversList(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	noSlashRefresh(h)
	seedSlashChats(t, cs, "c-agent")
	h.translateACPEvent("c-agent", h.originOf("c-agent"), slashFrameOf(t, "style", "review"))
	for _, chatID := range []marotte.ChatID{"c-new", ""} {
		if got, _ := slashMenuOf(t, h, chatID); slices.Contains(got, "review") {
			t.Errorf("chat %q: menu = %v, want no other chat's review", chatID, got)
		}
	}
	h.observerUpdate(slashFrameOf(t, "style"))
	for _, chatID := range []marotte.ChatID{"c-new", ""} {
		if got, ready := slashMenuOf(t, h, chatID); !ready || !slices.Equal(got, []string{"style"}) {
			t.Errorf("chat %q: menu = %v (ready %v), want the observer's [style]", chatID, got, ready)
		}
	}
	h.translateACPEvent("c-agent", h.originOf("c-agent"), slashFrameOf(t, "style", "review", "deploy"))
	if got, _ := slashMenuOf(t, h, "c-new"); !slices.Equal(got, []string{"style"}) {
		t.Errorf("after the Agent chat's next frame: a list-less chat's menu = %v, want the observer's [style]", got)
	}
}

// A chat's frame that changes its list names the chat on slash_commands_changed; an observer's that moves the
// workspace list names none, so every page reads its chat's list again.
func TestSlashCatalog_AnnouncesAChangeToItsChat(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	noSlashRefresh(h)
	seedSlashChats(t, cs, "c1", "c2")
	before := h.bus.fanout.Position(sse.All()).Head
	h.translateACPEvent("c1", h.originOf("c1"), slashFrameOf(t, "style"))
	h.translateACPEvent("c2", h.originOf("c2"), slashFrameOf(t, "style"))
	h.translateACPEvent("c2", h.originOf("c2"), slashFrameOf(t, "style"))
	h.observerUpdate(slashFrameOf(t, "style"))
	h.observerUpdate(slashFrameOf(t, "style"))

	var got []marotte.ChatID
	for _, e := range bufferedSince(h, before) {
		var evt marotte.ServerEvent
		if err := json.Unmarshal(e.Event.Data, &evt); err != nil {
			t.Fatal(err)
		}
		if evt.Type == marotte.EventSlashCommandsChanged {
			got = append(got, evt.ChatID)
		}
	}
	if !slices.Equal(got, []marotte.ChatID{"c1", "c2", ""}) {
		t.Errorf("slash_commands_changed chat ids = %q, want [c1 c2 \"\"]", got)
	}
}

// A chat's list dies with its session: a closed or deleted chat reads the workspace list until it sends one again.
func TestSlashCatalog_ChatTeardownDropsItsList(t *testing.T) {
	t.Parallel()
	for name, teardown := range map[string]func(h *Runtime){
		"close":  func(h *Runtime) { h.CloseChatState(t.Context(), "c-agent", false) },
		"delete": func(h *Runtime) { h.DeleteChatStateByChain(t.Context(), "c-agent", nil, command.RunStopChatDeleted) },
	} {
		t.Run(name, func(t *testing.T) {
			h, cs, _ := newTestHub(t)
			noSlashRefresh(h)
			seedSlashChats(t, cs, "c-agent")
			h.observerUpdate(slashFrameOf(t, "style"))
			h.translateACPEvent("c-agent", h.originOf("c-agent"), slashFrameOf(t, "style", "review"))
			if got, _ := slashMenuOf(t, h, "c-agent"); !slices.Equal(got, []string{"style", "review"}) {
				t.Fatalf("before the %s: menu = %v, want its own [style review]", name, got)
			}
			teardown(h)
			if got, _ := slashMenuOf(t, h, "c-agent"); !slices.Equal(got, []string{"style"}) {
				t.Errorf("after the %s: menu = %v, want the workspace's [style]", name, got)
			}
		})
	}
}

// An engine end ends every session, so every chat reads the workspace list, and pages are told to read again.
func TestSlashCatalog_EngineEndDropsEveryChatsList(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	noSlashRefresh(h)
	seedSlashChats(t, cs, "c-agent")
	h.observerUpdate(slashFrameOf(t, "style"))
	h.translateACPEvent("c-agent", h.originOf("c-agent"), slashFrameOf(t, "style", "review"))
	if got, _ := slashMenuOf(t, h, "c-agent"); !slices.Equal(got, []string{"style", "review"}) {
		t.Fatalf("before the engine ended: menu = %v, want its own [style review]", got)
	}
	before := h.bus.fanout.Position(sse.All()).Head
	h.onEngineEnded(1)
	if got, _ := slashMenuOf(t, h, "c-agent"); !slices.Equal(got, []string{"style"}) {
		t.Errorf("after the engine ended: menu = %v, want the workspace's [style]", got)
	}
	if types := extractTypes(t, bufferedSince(h, before)); !slices.Contains(types, string(marotte.EventSlashCommandsChanged)) {
		t.Errorf("events = %v, want a slash_commands_changed", types)
	}
}

// KAS's watcher pushes a prompt changed outside marotte to resident sessions only, so a chat's list that moves away
// from the workspace list re-reads it through an observer pass, which a chat with no session then reads; a chat's
// list equal to the workspace list starts none.
func TestSlashCatalog_AChatsMovedListRefreshesTheWorkspaceList(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	opened := heldPasses(t, h)
	seedSlashChats(t, cs, "c-agent")
	h.observerUpdate(slashFrameOf(t, "style"))
	h.translateACPEvent("c-agent", h.originOf("c-agent"), slashFrameOf(t, "style"))
	if refreshRunning(h) {
		t.Fatal("a chat's list equal to the workspace list started a refresh")
	}

	h.translateACPEvent("c-agent", h.originOf("c-agent"), slashFrameOf(t, "style", "recall"))
	pass := awaitPasses(t, opened, 1)[0]
	pass.deliver(recallCommandsFrame(t, string(pass.SessionID())))
	awaitPassClosed(t, pass)
	if got, ready := slashMenuOf(t, h, "c-new"); !ready || !slices.Equal(got, []string{"recall"}) {
		t.Errorf("a list-less chat's menu = %v (ready %v), want the refresh pass's [recall]", got, ready)
	}
}

// A document's configuration issues come first, then its size findings; a document KAS found only too large is listed.
func TestSteeringIssues_SnapshotMergesSizeAfterConfig(t *testing.T) {
	t.Parallel()
	s := newSteeringIssues()
	config := marotte.SteeringIssue{Code: "contextReferenceUnresolved", Remediation: "Fix it."}
	size := marotte.SteeringIssue{Code: marotte.SteeringIssueAlwaysSize, Reason: "41,000 characters, recommended under 40,000", Remediation: "Set inclusion: auto."}
	total := marotte.SteeringIssue{Code: marotte.SteeringIssueAlwaysSize, Reason: "161,000 characters, recommended under 100,000", Remediation: "Make them smaller."}
	s.Set(map[string][]marotte.SteeringIssue{"w/a.md": {config}})
	s.SetSize(map[string][]marotte.SteeringIssue{"w/a.md": {size}, "team.md": {size}}, &total)

	got := s.snapshot()
	if codes := issueCodes(got.Issues["w/a.md"]); !slices.Equal(codes, []string{config.Code, size.Code}) {
		t.Errorf("w/a.md codes = %v, want the configuration issue then the size finding", codes)
	}
	if codes := issueCodes(got.Issues["team.md"]); !slices.Equal(codes, []string{size.Code}) {
		t.Errorf("team.md codes = %v, want its size finding", codes)
	}
	if got.AlwaysTotal == nil || got.AlwaysTotal.Reason != total.Reason {
		t.Errorf("always_total = %+v, want %+v", got.AlwaysTotal, total)
	}
}

// Each layer is replaced only by its own producer, and an unchanged frame reports no change.
func TestSteeringIssues_SetSizeReportsChangeAndConfigSetKeepsSize(t *testing.T) {
	t.Parallel()
	s := newSteeringIssues()
	size := map[string][]marotte.SteeringIssue{"w/a.md": {{Code: marotte.SteeringIssueAlwaysSize, Reason: "r", Remediation: "x"}}}
	total := marotte.SteeringIssue{Code: marotte.SteeringIssueAlwaysSize, Reason: "t", Remediation: "y"}
	if !s.SetSize(size, &total) {
		t.Error("first SetSize = false, want true")
	}
	if s.SetSize(maps.Clone(size), &marotte.SteeringIssue{Code: total.Code, Reason: total.Reason, Remediation: total.Remediation}) {
		t.Error("an equal SetSize = true, want false so no event is sent")
	}
	if !s.SetSize(size, nil) {
		t.Error("SetSize dropping the total = false, want true")
	}
	s.Set(map[string][]marotte.SteeringIssue{})
	if got := s.snapshot(); len(got.Issues["w/a.md"]) != 1 {
		t.Errorf("issues after an empty documents_changed = %+v, want the size finding kept", got.Issues)
	}
	if !s.SetSize(map[string][]marotte.SteeringIssue{}, nil) {
		t.Error("clearing SetSize = false, want true")
	}
	if got := s.snapshot(); len(got.Issues) != 0 || got.AlwaysTotal != nil {
		t.Errorf("snapshot after clearing = %+v, want empty", got)
	}
}

func issueCodes(issues []marotte.SteeringIssue) []string {
	out := make([]string, 0, len(issues))
	for i := range issues {
		out = append(out, issues[i].Code)
	}
	return out
}
