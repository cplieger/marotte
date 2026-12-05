package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
)

// contextEditTimeout bounds one _kiro/session/context call.
const contextEditTimeout = 10 * time.Second

// contextWildcardRefused is the line for a path holding a wildcard that names no file: KAS stats one literal path per
// entry and expands no pattern, so it would refuse it as missing, or pin a name that never matches when forced.
const contextWildcardRefused = "Not sent: kiro-cli reads one exact path per context entry and expands no wildcard, so name each file."

// EditContext runs one /context form on the chat's session (command.contextEditor).
func (rt *Runtime) EditContext(
	ctx context.Context, chatID marotte.ChatID, edit marotte.EditContextCommand,
) (marotte.EditContextResult, error) {
	rec, found, err := rt.chatStore.Lookup(ctx, chatID)
	switch {
	case err != nil:
		slog.Warn("context edit: the chat record could not be read", "chat", chatID, "error", err)
		return marotte.EditContextResult{}, command.StatusError(http.StatusServiceUnavailable, errChatUnreadable)
	case !found:
		return marotte.EditContextResult{}, command.ErrChatNotFound
	}
	// Only a draft becomes a started Bot, so refusing it here leaves no start for the edit to race.
	if refusal := command.BotDraftRefusal(rec); refusal != nil {
		return marotte.EditContextResult{}, refusal
	}
	// A started Bot's door keeps its memory file as the session's context (holdBotMemory).
	if rec.IsStartedBot() && edit.Subcommand != marotte.SessionContextShow {
		return marotte.EditContextResult{}, command.ErrBotContextOwned
	}
	lines, calls := contextEditCalls(rt.lifecycle.workDir, edit)
	res := marotte.EditContextResult{Lines: lines}
	if len(calls) == 0 {
		return res, nil
	}
	sb, release, err := rt.coord.openBridge(ctx, chatID, "")
	defer release()
	if err != nil {
		return marotte.EditContextResult{}, err
	}
	if sb == nil {
		return marotte.EditContextResult{}, marotte.ErrSessionClosed
	}
	runContextCalls(ctx, sb, rt.lifecycle.workDir, edit.Subcommand, calls, &res)
	return res, nil
}

// runContextCalls sends calls on sb's session and writes each answer into its line of res; a remove first finds the
// stored strings (matchStoredPaths), and a failed list answers every remove line instead.
func runContextCalls(
	ctx context.Context, sb *sharedBridge, workDir, subcommand string, calls []contextCall, res *marotte.EditContextResult,
) {
	sessionID := sb.SessionID()
	if subcommand == marotte.SessionContextRemove {
		matched, ok := matchStoredPaths(ctx, sb, sessionID, workDir, calls, res)
		if !ok {
			for _, c := range calls {
				res.Lines[c.line].Message = contextListFailed
			}
			return
		}
		calls = matched
	}
	for _, c := range calls {
		c.params.SessionID = sessionID
		r, err := sessionContext(ctx, sb, &c.params)
		line := &res.Lines[c.line]
		if err != nil {
			line.Message = contextCallFailed(err)
			continue
		}
		line.Success, line.Message = r.Success, contextOutcome(subcommand, r)
		if subcommand == marotte.SessionContextShow && r.Success {
			res.Entries = r.Entries
		}
	}
}

// contextCallFailed is the line for a call that failed: KAS's own refusal, else the call's loss, after which an add
// may still have landed.
func contextCallFailed(err error) string {
	if e, ok := errors.AsType[*marotte.RPCError](err); ok {
		return fmt.Sprintf("kiro-cli refused this change (error %d).", e.Code)
	}
	return "kiro-cli did not answer this change, so it may not have landed. /context show lists what the chat holds."
}

// The lines of a context call KAS answered, in marotte's words.
const (
	contextAdded       = "Pinned to this chat's context."
	contextAlreadyHeld = "Already pinned to this chat's context."
	contextRemoved     = "Removed from this chat's context."
	contextNotHeld     = "Not pinned to this chat's context, so nothing was removed."
	contextCleared     = "Cleared this chat's pinned files."
	contextNotFound    = "Not pinned: no file or folder is at this path."
	contextRefused     = "kiro-cli refused this change."
)

// contextOutcome is a line's message in marotte's words: KAS's message can echo what it was sent, so it is only
// matched against the shapes kiro-cli words, never shown.
func contextOutcome(subcommand string, r marotte.SessionContextResult) string {
	switch {
	case !r.Success && strings.HasPrefix(r.Message, "Path not found"):
		return contextNotFound
	case !r.Success:
		return contextRefused
	case subcommand == marotte.SessionContextAdd && strings.HasSuffix(r.Message, " is already in context"):
		return contextAlreadyHeld
	case subcommand == marotte.SessionContextAdd:
		return contextAdded
	case subcommand == marotte.SessionContextRemove && strings.HasSuffix(r.Message, " is not in context"):
		return contextNotHeld
	case subcommand == marotte.SessionContextRemove:
		return contextRemoved
	case subcommand == marotte.SessionContextClear:
		return contextCleared
	}
	return ""
}

// contextListFailed is a remove's line when the session's pins could not be listed to find the stored string.
const contextListFailed = "Not removed: kiro-cli did not list this chat's pinned files, so marotte could not tell which one this names."

// contextCall is one _kiro/session/context call and the result line it answers.
type contextCall struct {
	// typed is the operand as typed, trimmed.
	typed  string
	params marotte.SessionContextParams
	line   int
}

// Lines of a remove matchStoredPaths sends nothing for.
const (
	contextRemoveRepeated  = "Not removed again: another line of this change already names this pin."
	contextRemoveAmbiguous = "Not removed: this chat pins this file under more than one spelling. Name the one /context show lists."
)

// matchStoredPaths points each remove call at the string the session stored for its path, read from one show: KAS
// removes by that exact string, and a pin added before marotte resolved paths is stored as typed. The stored strings
// equal to a line as typed are reserved first, across the whole batch, so a later line resolving to the same file
// never takes one an earlier line named exactly; a second line naming a reserved string is refused. A line with no
// exact match takes the one unreserved string that resolves to its path, is refused when several do, and is refused
// as a repeat when only reserved ones do. A path with no stored match keeps its resolved path. It answers the calls to send, the refused lines written into res; a failed show
// answers false.
func matchStoredPaths(
	ctx context.Context, sb acpCaller, sessionID marotte.SessionID, workDir string, calls []contextCall,
	res *marotte.EditContextResult,
) ([]contextCall, bool) {
	r, err := sessionContext(ctx, sb, &marotte.SessionContextParams{SessionID: sessionID, Subcommand: marotte.SessionContextShow})
	if err != nil || !r.Success {
		return nil, false
	}
	pins := storedPins{entries: r.Entries, claimed: make([]bool, len(r.Entries))}
	exact := make([]int, len(calls))
	for i := range calls {
		exact[i] = slices.IndexFunc(r.Entries, func(e marotte.ContextFileEntry) bool { return e.Path == calls[i].typed })
	}
	refused := make([]string, len(calls))
	for i, j := range exact {
		switch {
		case j < 0:
		case pins.claimed[j]:
			refused[i] = contextRemoveRepeated
		default:
			pins.claimed[j] = true
			calls[i].params.Path = r.Entries[j].Path
		}
	}
	for i := range calls {
		c := &calls[i]
		if exact[i] >= 0 {
			continue
		}
		resolves := func(p string) bool { return workspacePath(workDir, p) == c.params.Path }
		j, n := pins.pick(resolves)
		switch {
		case n > 1:
			refused[i] = contextRemoveAmbiguous
		case n == 1:
			pins.claimed[j] = true
			c.params.Path = r.Entries[j].Path
		case pins.anyClaimed(resolves):
			refused[i] = contextRemoveRepeated
		}
	}
	sent := calls[:0:0]
	for i := range calls {
		if refused[i] != "" {
			res.Lines[calls[i].line].Message = refused[i]
			continue
		}
		sent = append(sent, calls[i])
	}
	return sent, true
}

// storedPins is one show's pinned entries and which of them a remove has claimed.
type storedPins struct {
	entries []marotte.ContextFileEntry
	claimed []bool
}

// anyClaimed reports whether a claimed entry's stored string match accepts.
func (s storedPins) anyClaimed(match func(string) bool) bool {
	for j, e := range s.entries {
		if s.claimed[j] && match(e.Path) {
			return true
		}
	}
	return false
}

// pick is the first unclaimed entry whose stored string match accepts, and how many unclaimed entries it accepts.
func (s storedPins) pick(match func(string) bool) (found, n int) {
	found = -1
	for j, e := range s.entries {
		if s.claimed[j] || !match(e.Path) {
			continue
		}
		if found < 0 {
			found = j
		}
		n++
	}
	return found, n
}

// contextEditCalls is edit's result lines, a refused path's already written, and the calls that answer the rest. Add and
// remove send the resolved path, which a remove then matches to the stored one (matchStoredPaths). Only an add is
// screened for wildcards: a remove names a stored string, whatever is on disk now.
func contextEditCalls(workDir string, edit marotte.EditContextCommand) ([]marotte.ContextFileLine, []contextCall) {
	if edit.Subcommand == marotte.SessionContextShow || edit.Subcommand == marotte.SessionContextClear {
		return []marotte.ContextFileLine{{}}, []contextCall{{params: marotte.SessionContextParams{Subcommand: edit.Subcommand}}}
	}
	lines := make([]marotte.ContextFileLine, 0, len(edit.Paths))
	var calls []contextCall
	for _, typed := range edit.Paths {
		typed = strings.TrimSpace(typed)
		path := workspacePath(workDir, typed)
		lines = append(lines, marotte.ContextFileLine{Path: path})
		if edit.Subcommand == marotte.SessionContextAdd && namesNoFile(path) {
			lines[len(lines)-1].Message = contextWildcardRefused
			continue
		}
		calls = append(calls, contextCall{
			params: marotte.SessionContextParams{
				Subcommand: edit.Subcommand, Path: path, Force: edit.Force && edit.Subcommand == marotte.SessionContextAdd,
			},
			typed: typed,
			line:  len(lines) - 1,
		})
	}
	return lines, calls
}

// namesNoFile reports a path holding a wildcard that names nothing on disk; an existing file named with one ("[id].ts")
// is sent as it is.
func namesNoFile(path string) bool {
	if !strings.ContainsAny(path, "*?[") {
		return false
	}
	_, err := os.Lstat(path)
	return err != nil
}

// workspacePath resolves a typed path against workDir, the session's first workspace path, and a leading "~" against
// the home directory, which KAS does not expand.
func workspacePath(workDir, p string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, p[1:])
		}
	}
	if filepath.IsAbs(p) {
		return filepath.Clean(p)
	}
	return filepath.Join(workDir, p)
}

// sessionContext sends one context-file call and decodes KAS's reply, a refusal it handled included.
func sessionContext(ctx context.Context, s acpCaller, params *marotte.SessionContextParams) (marotte.SessionContextResult, error) {
	cctx, cancel := context.WithTimeout(ctx, contextEditTimeout)
	defer cancel()
	resp, err := s.Call(cctx, marotte.MethodSessionContext, params)
	if err != nil {
		return marotte.SessionContextResult{}, err
	}
	var r marotte.SessionContextResult
	if resp == nil {
		return r, errors.New("kiro-cli answered the context call with no result")
	}
	if err := json.Unmarshal(resp.Result, &r); err != nil {
		return marotte.SessionContextResult{}, fmt.Errorf("the context reply (%d bytes) is not a context result", len(resp.Result))
	}
	return r, nil
}
