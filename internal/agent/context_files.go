package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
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
		return marotte.EditContextResult{}, command.StatusError(http.StatusServiceUnavailable,
			fmt.Errorf("%w: %w", errChatUnreadable, err))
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
	sessionID := sb.SessionID()
	if edit.Subcommand == marotte.SessionContextRemove {
		matchStoredPaths(ctx, sb, sessionID, rt.lifecycle.workDir, calls)
	}
	for _, c := range calls {
		c.params.SessionID = sessionID
		r, err := sessionContext(ctx, sb, &c.params)
		line := &res.Lines[c.line]
		if err != nil {
			line.Message = contextCallFailed(err)
			continue
		}
		line.Success, line.Message = r.Success, r.Message
		if edit.Subcommand == marotte.SessionContextShow && r.Success {
			res.Entries = r.Entries
		}
	}
	return res, nil
}

// contextCallFailed is the line for a call that failed: KAS's own refusal, else the call's loss, after which an add
// may still have landed.
func contextCallFailed(err error) string {
	if _, ok := errors.AsType[*marotte.RPCError](err); ok {
		return "kiro-cli refused this change: " + rpcerr.Text(err)
	}
	return "kiro-cli did not answer this change, so it may not have landed. /context show lists what the chat holds."
}

// contextCall is one _kiro/session/context call and the result line it answers.
type contextCall struct {
	params marotte.SessionContextParams
	line   int
}

// matchStoredPaths points each remove call at the string the session stored for its path, read from one show: KAS
// removes by that exact string, and a pin added before marotte resolved paths is stored as typed. A path with no
// stored match, or a failed show, keeps its resolved path.
func matchStoredPaths(ctx context.Context, sb acpCaller, sessionID marotte.SessionID, workDir string, calls []contextCall) {
	r, err := sessionContext(ctx, sb, &marotte.SessionContextParams{SessionID: sessionID, Subcommand: marotte.SessionContextShow})
	if err != nil || !r.Success {
		return
	}
	for i := range calls {
		for _, e := range r.Entries {
			if workspacePath(workDir, e.Path) == calls[i].params.Path {
				calls[i].params.Path = e.Path
				break
			}
		}
	}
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
		path := workspacePath(workDir, strings.TrimSpace(typed))
		lines = append(lines, marotte.ContextFileLine{Path: path})
		if edit.Subcommand == marotte.SessionContextAdd && namesNoFile(path) {
			lines[len(lines)-1].Message = contextWildcardRefused
			continue
		}
		calls = append(calls, contextCall{
			params: marotte.SessionContextParams{
				Subcommand: edit.Subcommand, Path: path, Force: edit.Force && edit.Subcommand == marotte.SessionContextAdd,
			},
			line: len(lines) - 1,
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
		return marotte.SessionContextResult{}, fmt.Errorf("decode the context reply %s: %w", resp.Result, err)
	}
	return r, nil
}
