package agent

// Hooks state: list .kiro/hooks/*.json and flip their enabled flag over KAS's _kiro/hooks/*
// requests. Hooks are workspace-global, so they are engine calls, and the engine enables
// KAS's v2 hook engine (_meta.kiro.hooks={enabled,v2}); without it _kiro/hooks/list throws.
// Chat sessions enable the same engine, and KAS runs runCommand hooks itself.

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/cplieger/go/core/pathinside"
	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/steering"
)

// hookCallTimeout bounds a list or setEnabled round-trip, the wait for the engine included, extended through an
// engine stall (engineOwner.stallAware).
const hookCallTimeout = 45 * time.Second

// actionRunCommand / actionAskAgent are the two KAS hook action types.
const (
	actionRunCommand = "runCommand"
	actionAskAgent   = "askAgent"
)

type kasHookAction struct {
	Type    string `json:"type"` // runCommand | askAgent
	Command string `json:"command"`
	Prompt  string `json:"prompt"`
}

type kasHookMeta struct {
	Trigger        string `json:"trigger"`
	Matcher        string `json:"matcher"`
	FilePath       string `json:"filePath"`
	DisabledReason string `json:"disabledReason"`
	Enabled        bool   `json:"enabled"`
}

type kasHook struct {
	ID     string        `json:"id"`
	Name   string        `json:"name"`
	Action kasHookAction `json:"action"`
	Meta   kasHookMeta   `json:"_meta"`
}

type kasHooksListResult struct {
	Hooks []kasHook `json:"hooks"`
}

type kasHookResult struct {
	Code    string `json:"code"`
	Error   string `json:"error"`
	Success bool   `json:"success"`
}

// ID is a base64url handle of the KAS id. Scope is "workspace" or "global" ($HOME/.kiro/hooks,
// kiro-cli 2.13+, derived from _meta.filePath). A global FilePath is a ~-prefixed display path
// only; filebrowse blocks that tree.
type hookInfo struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Trigger    string `json:"trigger"`
	ActionType string `json:"action_type"` // runCommand | askAgent
	Scope      string `json:"scope"`       // workspace | global
	Command    string `json:"command,omitempty"`
	Prompt     string `json:"prompt,omitempty"`
	Matcher    string `json:"matcher,omitempty"`
	// MatcherWarning is derived by marotte.ClassifyHookMatcher: `missing_tool_matcher` for a tool
	// trigger without matcher, `ineffective` for a matcher on a trigger with nothing to match.
	MatcherWarning string `json:"matcher_warning,omitempty"`
	FilePath       string `json:"file_path,omitempty"`
	DisabledReason string `json:"disabled_reason,omitempty"`
	// Entry is the hook entry's steering.HookDefinition.ID identity, read from its file, which the docs
	// scan's row carries as hook_entry and a toggle presents. Absent when the file could not be read.
	Entry string `json:"entry,omitempty"`
	// Index is the hook's place in its file's hooks array, from KAS's `#hook-<index>` id; -1
	// when the id carries none. With FilePath it names the hook the docs scan's row shows.
	Index   int  `json:"index"`
	Enabled bool `json:"enabled"`
}

// Hook scopes for hookInfo.Scope.
const (
	hookScopeWorkspace = "workspace"
	hookScopeGlobal    = "global"
)

type hooksListResponse struct {
	Hooks []hookInfo `json:"hooks"`
}

// encodeHookID and decodeHookID map a KAS hook id (an absolute path plus "#hook-N") to a
// URL-safe base64url handle.
func encodeHookID(kasID string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(kasID))
}

func decodeHookID(encoded string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// hookScopeAndPath classifies a KAS hook path: under the workspace it is workspace-relative,
// otherwise global, shown ~-prefixed under HOME. pathinside.RelEscapes keeps a "..drafts" directory workspace-scoped.
func (st *Settings) hookScopeAndPath(abs string) (scope, path string) {
	if abs == "" {
		return hookScopeWorkspace, ""
	}
	if rel, err := filepath.Rel(st.lifecycle.workDir, abs); err == nil && !pathinside.RelEscapes(rel) {
		return hookScopeWorkspace, filepath.ToSlash(rel)
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, abs); err == nil && !pathinside.RelEscapes(rel) {
			return hookScopeGlobal, "~/" + filepath.ToSlash(rel)
		}
	}
	return hookScopeGlobal, abs
}

func (st *Settings) hooksListRaw(ctx context.Context) ([]kasHook, error) {
	cctx, cancel := st.engine.stallAware(ctx, hookCallTimeout)
	defer cancel()
	raw, err := st.engine.hooksRaw(cctx, methodKiroHooksList, map[string]any{
		keyWorkspacePaths: []string{st.lifecycle.workDir},
		// includeDisabled, or a disabled hook vanishes and can never be re-enabled from the UI.
		"includeDisabled": true,
	})
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return []kasHook{}, nil
	}
	var res kasHooksListResult
	if uErr := json.Unmarshal(raw, &res); uErr != nil {
		return nil, uErr
	}
	return res.Hooks, nil
}

func (st *Settings) toHookInfo(k *kasHook) hookInfo {
	scope, path := st.hookScopeAndPath(k.Meta.FilePath)
	info := hookInfo{
		ID:             encodeHookID(k.ID),
		Name:           k.Name,
		Trigger:        k.Meta.Trigger,
		ActionType:     k.Action.Type,
		Scope:          scope,
		Matcher:        k.Meta.Matcher,
		MatcherWarning: string(marotte.ClassifyHookMatcher(k.Meta.Trigger, k.Meta.Matcher)),
		FilePath:       path,
		DisabledReason: k.Meta.DisabledReason,
		Index:          hookIndexOf(k.ID),
		Enabled:        k.Meta.Enabled,
	}
	switch k.Action.Type {
	case actionRunCommand:
		info.Command = k.Action.Command
	case actionAskAgent:
		info.Prompt = k.Action.Prompt
	}
	return info
}

// hookIndexOf is the index a KAS hook id `<file>#hook-<index>` ends with, or -1.
func hookIndexOf(kasID string) int {
	_, index, found := strings.CutLast(kasID, "#hook-")
	if !found {
		return -1
	}
	n, err := strconv.Atoi(index)
	if err != nil || n < 0 {
		return -1
	}
	return n
}

func (st *Settings) handleHooksList(w http.ResponseWriter, r *http.Request) {
	hooks, err := st.hooksListRaw(r.Context())
	if err != nil {
		writeHookErr(w, err)
		return
	}
	out := make([]hookInfo, 0, len(hooks))
	files := map[string][]steering.HookDefinition{}
	for i := range hooks {
		info := st.toHookInfo(&hooks[i])
		// One read per file: what a row shows and the identity its toggle presents both come from it.
		if file, index, ok := hookFileOf(hooks[i].ID); ok {
			defs, seen := files[file]
			if !seen {
				if data, err := readHookFile(st.lifecycle.workDir, file); err == nil {
					defs = steering.HookDefinitions(data)
				}
				files[file] = defs
			}
			if index < len(defs) {
				fromFile(&info, &hooks[i], &defs[index])
			}
		}
		out = append(out, info)
	}
	// Workspace hooks first, stable within each group.
	slices.SortStableFunc(out, func(a, b hookInfo) int {
		return hookScopeRank(a.Scope) - hookScopeRank(b.Scope)
	})
	httpserver.WriteJSON(w, hooksListResponse{Hooks: out})
}

// fromFile makes info show d, the entry its file holds now. It carries d's identity, so the row
// can toggle, only while KAS's listing of the hook is that entry: otherwise the state KAS
// reported is another entry's.
func fromFile(info *hookInfo, k *kasHook, d *steering.HookDefinition) {
	info.Name, info.Trigger = d.Name, d.Trigger
	info.Command, info.Prompt = "", ""
	kind := actionRunCommand
	switch d.ActionType {
	case "agent":
		kind = actionAskAgent
		info.Prompt = d.Prompt
	default:
		info.Command = d.Command
	}
	info.ActionType = kind
	if k.Name != d.Name || k.Action.Type != kind || k.Action.Command != info.Command || k.Action.Prompt != info.Prompt {
		return
	}
	info.Entry = d.ID
	// The flag is the file's, which KAS writes before it reloads its own listing; an untrusted
	// workspace still runs no hook.
	info.Enabled = d.Enabled && k.Meta.DisabledReason == ""
}

// hookScopeRank orders hook scopes for the dashboard: workspace first.
func hookScopeRank(scope string) int {
	if scope == hookScopeGlobal {
		return 1
	}
	return 0
}

type hookEnabledReq struct {
	// Entry is the identity of the entry the page showed (hookInfo.Entry).
	Entry   string `json:"entry"`
	Enabled bool   `json:"enabled"`
}

// codeHookChanged answers a toggle whose entry is not the one the page showed.
const codeHookChanged = "hook_changed"

// hookChangedText is what the page shows beside the toggle.
const hookChangedText = "This hook changed since it was shown. Check the new list, then try again."

// KAS writes the flag (_kiro/hooks/setEnabled) and hooks_changed is broadcast.
func (st *Settings) handleHookSetEnabled(w http.ResponseWriter, r *http.Request) {
	hookID, ok := hookIDFromPath(w, r)
	if !ok {
		return
	}
	var body hookEnabledReq
	if !httpreply.DecodeJSON(w, r, &body) {
		return
	}
	file, index, fileBacked := hookFileOf(hookID)
	if !fileBacked {
		httpreply.BadRequest(w, "this hook is not backed by a hook file")
		return
	}
	st.lifecycle.answerEngineMutation(w, r, engineMutation{
		verb:    "hook set enabled",
		changed: st.broadcastHooksChanged,
		call: func(ctx context.Context) engineReply {
			defer st.hookLocks.lock(file)()
			shown, ok := st.hookEntry(file, index, body.Entry)
			if !ok {
				return engineReply{write: writeHookChanged}
			}
			shownParsed := hookParsedIDAt(shown.data, index)
			cctx, cancel := st.engine.stallAware(ctx, hookCallTimeout)
			defer cancel()
			raw, err := st.engine.hooksRaw(cctx, methodKiroHooksSetEnabled, map[string]any{
				"hookId":  hookID,
				"enabled": body.Enabled,
			})
			if err != nil {
				return engineReply{err: err, write: func(w http.ResponseWriter) { writeHookErr(w, err) }}
			}
			res := parseHookResult(raw)
			if !res.Success {
				return engineReply{write: func(w http.ResponseWriter) { writeHookResultErr(w, res) }}
			}
			// A write outside marotte between the check and KAS's read could have put another
			// entry at the index, or set the flag back: the page is told, so it reads the list again.
			// KAS's own rewrite respells numbers, so the entry is matched as JSON.parse reads it.
			if d, ok := st.hookEntryNow(file, index); !ok || hookParsedIDAt(d.data, index) != shownParsed || d.def.Enabled != body.Enabled {
				return engineReply{write: writeHookChanged, applied: true}
			}
			return engineReply{write: httpserver.OK, applied: true}
		},
	})
}

// fileEntry is one entry of a hook file read now, with the file's bytes it was read from.
type fileEntry struct {
	data []byte
	def  steering.HookDefinition
}

// hookEntry is entry index of file as the file holds it now; ok is false unless it has the
// identity claim, an empty claim never.
func (st *Settings) hookEntry(file string, index int, claim string) (fileEntry, bool) {
	e, ok := st.hookEntryNow(file, index)
	if claim == "" || !ok || e.def.ID != claim {
		return fileEntry{}, false
	}
	return e, true
}

// hookEntryNow is entry index of file as the file holds it now; ok is false when it holds none.
func (st *Settings) hookEntryNow(file string, index int) (fileEntry, bool) {
	data, err := readHookFile(st.lifecycle.workDir, file)
	if err != nil {
		return fileEntry{}, false
	}
	defs := steering.HookDefinitions(data)
	if index < 0 || index >= len(defs) {
		return fileEntry{}, false
	}
	return fileEntry{data: data, def: defs[index]}, true
}

// hookParsedIDAt is entry index's steering.HookEntryParsedIDs identity in data, "" when none.
func hookParsedIDAt(data []byte, index int) string {
	ids := steering.HookEntryParsedIDs(data)
	if index < 0 || index >= len(ids) {
		return ""
	}
	return ids[index]
}

func writeHookChanged(w http.ResponseWriter) {
	httpserver.WriteJSONStatus(w, http.StatusConflict, httpreply.ErrorJSONWithCode(hookChangedText, codeHookChanged))
}

// broadcastHooksChanged fans out hooks_changed after a create or toggle and on
// _kiro/hooks/didChange, which is how a hand-edited hook file reaches the UI.
func (st *Settings) broadcastHooksChanged() {
	st.broadcast(context.Background(), marotte.NewEvent(marotte.EventHooksChanged, "", marotte.HooksChangedPayload{}))
}

// hookIDFromPath decodes the {id} segment, writing a 400 and returning false on a malformed one.
func hookIDFromPath(w http.ResponseWriter, r *http.Request) (string, bool) {
	hookID, err := decodeHookID(r.PathValue("id"))
	if err != nil || hookID == "" {
		httpreply.BadRequest(w, "invalid hook id")
		return "", false
	}
	return hookID, true
}

// An empty body is a failure.
func parseHookResult(raw json.RawMessage) kasHookResult {
	if len(raw) == 0 {
		return kasHookResult{}
	}
	var res kasHookResult
	if json.Unmarshal(raw, &res) != nil {
		return kasHookResult{}
	}
	return res
}

func writeHookResultErr(w http.ResponseWriter, res kasHookResult) {
	if res.Code == "hook_not_found" {
		httpreply.NotFound(w, "hook not found")
		return
	}
	msg := strings.TrimSpace(res.Error)
	if msg == "" {
		msg = "hook operation failed"
	}
	httpreply.BadRequest(w, msg)
}

// The engine runs with no chat open, so there is no "open a chat first" case.
func writeHookErr(w http.ResponseWriter, err error) {
	slog.Warn("hooks op failed", "error", err)
	httpserver.WriteJSONStatus(w, http.StatusBadGateway, httpreply.ErrorJSON("hooks request failed"))
}

// There is deliberately no trigger route: it would restore the executeHook shell path.
func (st *Settings) registerHooksRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/hooks", st.handleHooksList)
	mux.HandleFunc("POST /api/hooks/{id}/enabled", st.handleHookSetEnabled)
}
