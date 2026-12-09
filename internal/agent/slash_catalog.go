package agent

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

var (
	_ translate.SlashCatalog   = (*slashCatalog)(nil)
	_ translate.SteeringIssues = (*steeringIssues)(nil)
)

// slashCatalog is the slash menu: each chat's own session list, since KAS lists per session (its bundled /review only
// for a session with code review), and the workspace list, the newest from any session, which a chat with no
// session of its own reads.
type slashCatalog struct {
	// seeded closes on the first list KAS sent, which may be empty.
	seeded chan struct{}
	// updated closes on every list KAS sends, changed or not, and is then replaced.
	updated chan struct{}
	byChat  map[marotte.ChatID][]marotte.SlashCommand
	cmds    []marotte.SlashCommand
	mu      sync.Mutex
}

func newSlashCatalog() *slashCatalog {
	return &slashCatalog{seeded: make(chan struct{}), updated: make(chan struct{}), byChat: map[marotte.ChatID][]marotte.SlashCommand{}}
}

// nextUpdate closes on the next list Set takes after this call.
func (c *slashCatalog) nextUpdate() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.updated
}

// Set replaces the workspace list with a session frame's and marks it seeded, reporting whether the list changed.
func (c *slashCatalog) Set(cmds []marotte.SlashCommand) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.setLocked(cmds)
}

// SetChat takes chatID's session list as that chat's and as the workspace list, reporting which changed.
func (c *slashCatalog) SetChat(chatID marotte.ChatID, cmds []marotte.SlashCommand) (chat, workspace bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	workspace = c.setLocked(cmds)
	if prev, ok := c.byChat[chatID]; ok && slashCommandsEqual(prev, cmds) {
		return false, workspace
	}
	c.byChat[chatID] = slices.Clone(cmds)
	return true, workspace
}

// forgetChat drops chatID's list, so the chat reads the workspace list until its session sends one again.
func (c *slashCatalog) forgetChat(chatID marotte.ChatID) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byChat, chatID)
}

// forgetChats drops every chat's list, reporting whether there was one: the lists die with the engine's sessions.
func (c *slashCatalog) forgetChats() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	had := len(c.byChat) > 0
	clear(c.byChat)
	return had
}

func (c *slashCatalog) setLocked(cmds []marotte.SlashCommand) bool {
	close(c.updated)
	c.updated = make(chan struct{})
	if isClosed(c.seeded) && slashCommandsEqual(c.cmds, cmds) {
		return false
	}
	if !isClosed(c.seeded) {
		close(c.seeded)
	}
	c.cmds = slices.Clone(cmds)
	return true
}

func isClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func slashCommandsEqual(a, b []marotte.SlashCommand) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := &a[i], &b[i]
		if x.Name != y.Name || x.Description != y.Description || x.Kind != y.Kind ||
			x.Hint != y.Hint || !slices.Equal(x.Arguments, y.Arguments) {
			return false
		}
	}
	return true
}

// snapshot returns a copy of chatID's list, else of the workspace list, never nil, and whether KAS has sent it.
func (c *slashCatalog) snapshot(chatID marotte.ChatID) (cmds []marotte.SlashCommand, ready bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	src, ok := c.byChat[chatID]
	if !ok {
		src = c.cmds
	}
	out := make([]marotte.SlashCommand, len(src))
	copy(out, src)
	return out, ok || isClosed(c.seeded)
}

type steeringIssues struct {
	issues map[string][]marotte.SteeringIssue
	// seeded closes once the first documents_changed frame KAS sent, success or failed, is applied.
	seeded chan struct{}
	mu     sync.Mutex
}

func newSteeringIssues() *steeringIssues { return &steeringIssues{seeded: make(chan struct{})} }

// Seen closes seeded: KAS answered the steering read. It leaves the map as it is.
func (s *steeringIssues) Seen() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !isClosed(s.seeded) {
		close(s.seeded)
	}
}

// Set replaces the map, reporting whether it changed.
func (s *steeringIssues) Set(issues map[string][]marotte.SteeringIssue) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if maps.EqualFunc(s.issues, issues, steeringIssuesEqual) {
		return false
	}
	s.issues = maps.Clone(issues)
	return true
}

func steeringIssuesEqual(a, b []marotte.SteeringIssue) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := &a[i], &b[i]
		if x.Code != y.Code || x.Reference != y.Reference || x.Reason != y.Reason ||
			x.Remediation != y.Remediation || !slices.Equal(x.Patterns, y.Patterns) {
			return false
		}
	}
	return true
}

// snapshot returns a copy of the map, never nil.
func (s *steeringIssues) snapshot() map[string][]marotte.SteeringIssue {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string][]marotte.SteeringIssue, len(s.issues))
	for k, v := range s.issues {
		out[k] = slices.Clone(v)
	}
	return out
}

// handleSlashCommands: GET /api/slash-commands[?chat_id=<id>].
func (rt *Runtime) handleSlashCommands(w http.ResponseWriter, r *http.Request) {
	cmds, ready := rt.slash.snapshot(marotte.ChatID(r.URL.Query().Get("chat_id")))
	httpserver.WriteJSON(w, marotte.SlashCommandsResponse{Commands: cmds, Ready: ready})
}

// handleSteeringIssues: GET /api/steering/issues.
func (rt *Runtime) handleSteeringIssues(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, marotte.SteeringIssuesResponse{Issues: rt.steeringIssues.snapshot()})
}

// applySlashCommands takes an observer pass's available_commands_update, the menu's seed before any chat opened.
func (rt *Runtime) applySlashCommands(update json.RawMessage) {
	cmds, ok := translate.ReadSlashCatalog(update)
	if !ok || !rt.slash.Set(cmds) {
		return
	}
	rt.Broadcast(rt.lifecycle.shutdownCtx, marotte.NewEvent(marotte.EventSlashCommandsChanged, "", marotte.SlashCommandsChangedPayload{}))
}
