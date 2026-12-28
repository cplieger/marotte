package translate

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"github.com/cplieger/marotte/internal/marotte"
)

// adoptedSession is one LocalSessionCreated call.
type adoptedSession struct {
	creator marotte.ChatID
	session string
	prompt  string
}

// adoptionLedger records every session the translator hands to the adopter.
type adoptionLedger struct {
	calls []adoptedSession
	mu    sync.Mutex
}

func (l *adoptionLedger) LocalSessionCreated(_ context.Context, creator marotte.ChatID, session, prompt string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls = append(l.calls, adoptedSession{creator: creator, session: session, prompt: prompt})
}

func (l *adoptionLedger) seen() []adoptedSession {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]adoptedSession(nil), l.calls...)
}

// TestPermission_CreateSessionAskCarriesItsTask pins the ask KAS raises before it creates a session: the task and
// the agent, model and effort the agent requested reach the card, display-treated, and the census reads the member.
// Serial: it swaps slog's default and resets the census ledger.
func TestPermission_CreateSessionAskCarriesItsTask(t *testing.T) {
	resetCensus(t)
	var logbuf bytes.Buffer
	captureSlog(t, &logbuf)
	ask := func(t *testing.T, kiro map[string]any) marotte.PermissionNeededPayload {
		t.Helper()
		base, events := newEventCaptureDeps()
		tr := New(rolesOf(&pendingCaptureDeps{baseDeps: base}))
		id := int64(7)
		tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: &id, Params: mustJSON(t, map[string]any{
			"sessionId": "sess_creator",
			"toolCall":  map[string]any{"toolCallId": "tc-1", "title": "Create a local session?", "kind": "other"},
			"options":   []map[string]any{{"optionId": "allow", "name": "Allow", "kind": "allow_once"}},
			"_meta":     map[string]any{"kiro": kiro},
		})})
		got, ok := findPermissionNeeded(t, events)
		if !ok {
			t.Fatal("no permission_needed event broadcast")
		}
		return got
	}

	t.Run("a task with requested agent, model and effort", func(t *testing.T) {
		got := ask(t, map[string]any{"createSession": map[string]any{
			"location":  "local",
			"prompt":    "Run the tests\nthen report\u202e back",
			"requested": map[string]any{"agent": "reviewer", "modelId": "claude-sonnet-4.5", "effortLevel": "high"},
		}})
		want := marotte.CreateSessionAsk{
			Prompt: marotte.PermissionCommand{Text: "Run the tests\nthen report<U+202E> back"},
			Agent:  "reviewer", Model: "claude-sonnet-4.5", Effort: "high",
		}
		if got.CreateSession == nil || *got.CreateSession != want {
			t.Errorf("CreateSession = %+v, want %+v", got.CreateSession, want)
		}
	})
	t.Run("a task with nothing requested", func(t *testing.T) {
		got := ask(t, map[string]any{"createSession": map[string]any{"location": "local", "prompt": "Fix the lint"}})
		want := marotte.CreateSessionAsk{Prompt: marotte.PermissionCommand{Text: "Fix the lint"}}
		if got.CreateSession == nil || *got.CreateSession != want {
			t.Errorf("CreateSession = %+v, want %+v", got.CreateSession, want)
		}
	})
	t.Run("an ordinary ask", func(t *testing.T) {
		if got := ask(t, map[string]any{"askKind": "tool_approval"}); got.CreateSession != nil {
			t.Errorf("CreateSession = %+v on an ask with no createSession, want nil", got.CreateSession)
		}
	})
	if strings.Contains(strings.ToLower(logbuf.String()), "createsession") {
		t.Errorf("the census reports createSession as unread: %s", logbuf.String())
	}
}

// createSessionCall opens a local create_session call for task on chat c1 and returns the translator, its adopter
// and the captured stream, cleared of the create.
func createSessionCall(t *testing.T, task string) (*Translator, *adoptionLedger, *lineDeps, *[]marotte.ServerEvent) {
	t.Helper()
	deps, _, events := newLineCaptureDeps()
	roles := rolesOf(deps)
	ledger := &adoptionLedger{}
	roles.LocalSessions = ledger
	tr := New(roles)
	tr.HandleToolCall(t.Context(), "c1", mustJSON(t, map[string]any{
		"toolCallId": "tc-1",
		"title":      "Create Session",
		"kind":       "other",
		"status":     "pending",
		"rawInput":   map[string]any{"location": "local", "prompt": task},
	}), FrameAttribution{})
	stashCreatedThenClear(t, deps, events)
	return tr, ledger, deps, events
}

// kasCreated is KAS's local creation result, the rawOutput of a create_session call that created session.
func kasCreated(session string) map[string]any {
	return map[string]any{"sessionId": session, "relationshipRecorded": true, "firstPrompt": map[string]any{"status": "sent"}}
}

// TestToolUpdate_CreateSessionNamesItsChild pins that a live create_session completion names the session it created
// on its card and hands it to the adopter once, and that nothing else does.
func TestToolUpdate_CreateSessionNamesItsChild(t *testing.T) {
	t.Parallel()
	complete := func(t *testing.T, tr *Translator, raw any, attr FrameAttribution) {
		t.Helper()
		tr.HandleToolCallUpdate(t.Context(), "c1", mustJSON(t, map[string]any{
			"toolCallId": "tc-1", "status": "completed", "rawOutput": raw,
		}), attr)
	}

	t.Run("a live completion", func(t *testing.T) {
		t.Parallel()
		tr, ledger, deps, events := createSessionCall(t, "Check the build")
		complete(t, tr, kasCreated("sess_child"), FrameAttribution{})
		complete(t, tr, kasCreated("sess_child"), FrameAttribution{})
		got, ok := lastToolCallUpdate(t, deps, events)
		if !ok {
			t.Fatal("no tool_result frame emitted")
		}
		if got.CreatedSession != "sess_child" {
			t.Errorf("CreatedSession = %q, want sess_child", got.CreatedSession)
		}
		want := []adoptedSession{{creator: "c1", session: "sess_child", prompt: "Check the build"}}
		if calls := ledger.seen(); len(calls) != 1 || calls[0] != want[0] {
			t.Errorf("LocalSessionCreated calls = %+v, want %+v", calls, want)
		}
	})
	for _, tc := range []struct {
		raw  any
		name string
	}{
		{name: "a result with no relationshipRecorded", raw: map[string]any{"sessionId": "sess_child"}},
		{name: "an unsafe session id", raw: kasCreated("../sess_child")},
		{name: "a prose result", raw: "Created local session sess_child."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tr, ledger, deps, events := createSessionCall(t, "Check the build")
			complete(t, tr, tc.raw, FrameAttribution{})
			if got, _ := lastToolCallUpdate(t, deps, events); got.CreatedSession != "" {
				t.Errorf("CreatedSession = %q, want none", got.CreatedSession)
			}
			if calls := ledger.seen(); len(calls) != 0 {
				t.Errorf("LocalSessionCreated calls = %+v, want none", calls)
			}
		})
	}
}

// corpusFrame is one inbound frame of a capture.
type corpusFrame struct {
	ID     *int64          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// inboundFrames is every inbound frame of the named capture, in order.
func inboundFrames(t *testing.T, name string) []corpusFrame {
	t.Helper()
	c := loadKASCapture(t, name)
	var out []corpusFrame
	for line := range bytes.Lines(c.raw) {
		var l struct {
			Dir   string      `json:"dir"`
			Frame corpusFrame `json:"frame"`
		}
		if json.Unmarshal(line, &l) == nil && l.Dir == "in" {
			out = append(out, l.Frame)
		}
	}
	return out
}

// TestKASCorpus_LocalSession replays the creating chat's side of kiro-cli's live local create_session: the ask shows
// the task KAS sent, and the completion names the session KAS created and hands it to the adopter once.
func TestKASCorpus_LocalSession(t *testing.T) {
	frames := inboundFrames(t, "local_session")
	var creator string
	var ask corpusFrame
	for _, f := range frames {
		if f.Method == marotte.MethodRequestPermission && bytes.Contains(f.Params, []byte(`"createSession"`)) {
			ask = f
			var p struct {
				SessionID string `json:"sessionId"`
			}
			_ = json.Unmarshal(f.Params, &p)
			creator = p.SessionID
			break
		}
	}
	if creator == "" {
		t.Fatal("the capture holds no create_session ask")
	}

	base, events := newEventCaptureDeps()
	deps := &lineDeps{baseDeps: base, rec: &lineRec{}}
	roles := rolesOf(deps)
	ledger := &adoptionLedger{}
	roles.LocalSessions = ledger
	tr := New(roles)
	tr.HandlePermissionRequest(t.Context(), "c1", nopOrigin{}, &marotte.RPCResponse{ID: ask.ID, Method: ask.Method, Params: ask.Params})
	shown, ok := findPermissionNeeded(t, events)
	if !ok || shown.CreateSession == nil || !strings.HasPrefix(shown.CreateSession.Prompt.Text, "Run the shell command") {
		t.Errorf("the ask shows %+v, want the task KAS sent", shown.CreateSession)
	}

	var created string
	for _, f := range frames {
		if f.Method != marotte.MethodSessionUpdate {
			continue
		}
		env, kind, ok := DecodeSessionUpdate(f.Params)
		if !ok || env.SessionID != creator {
			continue
		}
		switch kind.Kind {
		case marotte.ACPUpdateToolCall:
			tr.HandleToolCall(t.Context(), "c1", env.Update, FrameAttribution{SessionID: creator})
		case marotte.ACPUpdateToolUpdate:
			var out struct {
				SessionID            string `json:"sessionId"`
				RelationshipRecorded *bool  `json:"relationshipRecorded"`
			}
			var u struct {
				RawOutput json.RawMessage `json:"rawOutput"`
			}
			if json.Unmarshal(env.Update, &u) == nil && json.Unmarshal(u.RawOutput, &out) == nil && out.RelationshipRecorded != nil {
				created = out.SessionID
			}
			tr.HandleToolCallUpdate(t.Context(), "c1", env.Update, FrameAttribution{SessionID: creator})
		case marotte.ACPUpdateAgentChunk, marotte.ACPUpdateThoughtChunk, marotte.ACPUpdatePlan,
			marotte.ACPUpdateModeChange, marotte.ACPUpdateSessionInfo, marotte.ACPUpdateAvailableCommands,
			marotte.ACPUpdateConfigOption, marotte.ACPUpdateUsage:
		}
	}
	if created == "" {
		t.Fatal("the capture holds no create_session completion")
	}
	want := adoptedSession{creator: "c1", session: created}
	calls := ledger.seen()
	if len(calls) != 1 || calls[0].creator != want.creator || calls[0].session != want.session ||
		!strings.HasPrefix(calls[0].prompt, "Run the shell command") {
		t.Errorf("LocalSessionCreated calls = %+v, want one for %s with the task", calls, created)
	}
}
