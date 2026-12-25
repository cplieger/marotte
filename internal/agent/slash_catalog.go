package agent

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"sync"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

var (
	_ translate.SlashCatalog   = (*slashCatalog)(nil)
	_ translate.SteeringIssues = (*steeringIssues)(nil)
)

// slashCatalog is the slash menu: each chat's own session list, since KAS lists per session (its bundled /review only
// for a session with code review), and the workspace list, the newest from an observer pass, which a chat with no
// session of its own reads. A chat's list never becomes the workspace list: it carries its session's own entries.
type slashCatalog struct {
	// seeded closes on the first workspace list, which may be empty.
	seeded chan struct{}
	// updated closes on every workspace list, changed or not, and is then replaced.
	updated chan struct{}
	byChat  map[marotte.ChatID][]marotte.SlashCommand
	// refresh re-reads the workspace list through an observer pass (Runtime.RefreshSlashCommands); nil reads none.
	refresh func()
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

// setWorkspace replaces the workspace list with an observer pass's and marks it seeded, reporting whether the list changed.
func (c *slashCatalog) setWorkspace(cmds []marotte.SlashCommand) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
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

// SetChat takes chatID's session list as that chat's, reporting whether it changed. A changed list unlike the
// workspace list, or one before any workspace list, starts a refresh: KAS's watcher pushes reach resident sessions
// only, so the list a chat with no session reads would otherwise keep a prompt or skill changed outside marotte.
func (c *slashCatalog) SetChat(chatID marotte.ChatID, cmds []marotte.SlashCommand) bool {
	c.mu.Lock()
	if prev, ok := c.byChat[chatID]; ok && slashCommandsEqual(prev, cmds) {
		c.mu.Unlock()
		return false
	}
	c.byChat[chatID] = slices.Clone(cmds)
	refresh := c.refresh
	if isClosed(c.seeded) && slashCommandsEqual(c.cmds, cmds) {
		refresh = nil
	}
	c.mu.Unlock()
	if refresh != nil {
		refresh()
	}
	return true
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

// steeringIssues keeps documents_changed's configuration issues and context_usage's size findings
// apart, so neither producer's frame erases the other's.
type steeringIssues struct {
	issues map[string][]marotte.SteeringIssue
	size   map[string][]marotte.SteeringIssue
	total  *marotte.SteeringIssue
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

// SetSize replaces the size layer, reporting whether it changed. One layer for every chat is
// right because KAS counts only user, workspace and cloud-user steering, which every chat shares.
func (s *steeringIssues) SetSize(perDoc map[string][]marotte.SteeringIssue, total *marotte.SteeringIssue) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	sameTotal := (s.total == nil) == (total == nil) &&
		(total == nil || steeringIssuesEqual([]marotte.SteeringIssue{*s.total}, []marotte.SteeringIssue{*total}))
	if sameTotal && maps.EqualFunc(s.size, perDoc, steeringIssuesEqual) {
		return false
	}
	s.size = maps.Clone(perDoc)
	s.total = nil
	if total != nil {
		t := *total
		t.Patterns = slices.Clone(total.Patterns)
		s.total = &t
	}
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

// snapshot returns a copy of both layers as GET /api/steering/issues's reply, Issues never nil:
// a document's configuration issues, then its size findings.
func (s *steeringIssues) snapshot() marotte.SteeringIssuesResponse {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make(map[string][]marotte.SteeringIssue, len(s.issues)+len(s.size))
	for k, v := range s.issues {
		out[k] = slices.Clone(v)
	}
	for k, v := range s.size {
		out[k] = append(out[k], v...)
	}
	resp := marotte.SteeringIssuesResponse{Issues: out}
	if s.total != nil {
		t := *s.total
		t.Patterns = slices.Clone(t.Patterns)
		resp.AlwaysTotal = &t
	}
	return resp
}

// handleSlashCommands: GET /api/slash-commands[?chat_id=<id>].
func (rt *Runtime) handleSlashCommands(w http.ResponseWriter, r *http.Request) {
	cmds, ready := rt.slash.snapshot(marotte.ChatID(r.URL.Query().Get("chat_id")))
	httpserver.WriteJSON(w, marotte.SlashCommandsResponse{Commands: cmds, Ready: ready})
}

// handleSteeringIssues: GET /api/steering/issues.
func (rt *Runtime) handleSteeringIssues(w http.ResponseWriter, _ *http.Request) {
	httpserver.WriteJSON(w, rt.steeringIssues.snapshot())
}

// applySlashCommands takes an observer pass's available_commands_update as the workspace list.
func (rt *Runtime) applySlashCommands(update json.RawMessage) {
	cmds, ok := translate.ReadSlashCatalog(update)
	if !ok || !rt.slash.setWorkspace(cmds) {
		return
	}
	rt.Broadcast(rt.lifecycle.shutdownCtx, marotte.NewEvent(marotte.EventSlashCommandsChanged, "", marotte.SlashCommandsChangedPayload{}))
}
