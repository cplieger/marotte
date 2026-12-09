package agent

// An attached launch: POST /api/runs creates the run on its chat_id's session, which parents it, as the chat's own
// agent's launch is parented. Every refusal answers before any run exists.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// attachedLaunch is POST /api/runs naming chatID: attended, parented on the chat's session, no schedule row.
func attachedLaunch(chatID marotte.ChatID) launchOrigin {
	return launchOrigin{origin: runlease.OriginAttached, chatID: string(chatID)}
}

// attachRefusalError is an attached launch refused before any run was created; cause is what found it, for the log.
type attachRefusalError struct {
	cause error
	code  marotte.RunLaunchRefusal
}

func refuseAttach(code marotte.RunLaunchRefusal, cause error) *attachRefusalError {
	return &attachRefusalError{code: code, cause: cause}
}

func (r *attachRefusalError) Error() string { return attachRefusals[r.code].text }

// attachRefusals answers each refusal's status and the sentence naming its fix.
var attachRefusals = map[marotte.RunLaunchRefusal]struct {
	text   string
	status int
}{
	marotte.RunLaunchChatRequired: {status: http.StatusBadRequest, text: "The request names no chat, so no run was " +
		"created. Pass chat_id, the chat the run reports to: the id in the chat's address (/chat/<id>) or the ref of " +
		"its chat tab in GET /api/tabs."},
	marotte.RunLaunchChatNotFound: {status: http.StatusBadRequest, text: "No chat has this id, so no run was created. " +
		"Pass chat_id, the chat the run reports to: the id in the chat's address (/chat/<id>) or the ref of its chat " +
		"tab in GET /api/tabs."},
	marotte.RunLaunchChatClosed: {status: http.StatusConflict, text: "The chat is closed, so no run was created. " +
		"Reopen it from History, then launch again."},
	marotte.RunLaunchChatSessionUnavailable: {status: http.StatusServiceUnavailable, text: "The chat's session could not be loaded, " +
		"so no run was created. Open the chat in marotte to see why, then launch again."},
	marotte.RunLaunchChatAutonomous: {status: http.StatusConflict, text: "The chat is in Autonomous mode, where kiro-cli runs no " +
		"workflows, so no run was created. Switch the chat to another mode, then launch again."},
	marotte.RunLaunchChatNoFolder: {status: http.StatusConflict, text: "The chat's session has no folder open, so kiro-cli cannot " +
		"start a workflow from it and no run was created. Launch from a chat opened on the workspace."},
}

func writeLaunchRefusal(w http.ResponseWriter, err error) bool {
	r, ok := errors.AsType[*attachRefusalError](err)
	if !ok {
		return false
	}
	slog.Info("attached run launch refused", "code", r.code, "error", r.cause)
	httpserver.WriteJSONStatus(w, attachRefusals[r.code].status, httpreply.ErrorJSONWithCode(r.Error(), string(r.code)))
	return true
}

// attachableChat refuses what the chat's record and tabs settle before anything is opened: an id no chat has, an
// unreadable record, or a chat no tab shows, which is the user's closed chat.
func (rs *Runs) attachableChat(ctx context.Context, chatID marotte.ChatID) error {
	if !ids.ValidChatID(string(chatID)) {
		return refuseAttach(marotte.RunLaunchChatNotFound, fmt.Errorf("chat id %q is not a chat's", logsafe.Field(string(chatID))))
	}
	_, found, err := rs.chats.Lookup(ctx, chatID)
	switch {
	case err != nil:
		return refuseAttach(marotte.RunLaunchChatSessionUnavailable, err)
	case !found:
		return refuseAttach(marotte.RunLaunchChatNotFound, fmt.Errorf("%w: %s", command.ErrChatGone, chatID))
	}
	if !rs.coord.chatHasTab(chatID) {
		return refuseAttach(marotte.RunLaunchChatClosed, fmt.Errorf("no tab shows chat %s", chatID))
	}
	return nil
}

// openChatSeat makes the chat's session resident, loading it when it is not, and holds it open until the launch
// returns. A chat in Autonomous mode is refused here, on the mode its record holds, which its door and every mode
// change write.
func (rs *Runs) openChatSeat(ctx, pctx context.Context, chatID marotte.ChatID) (*launchSeat, error) {
	sb, release, err := rs.coord.openBridge(pctx, chatID, "")
	if err != nil {
		return nil, attachDoorErr(ctx, err)
	}
	if sb.SessionID() == "" {
		release()
		return nil, refuseAttach(marotte.RunLaunchChatSessionUnavailable, errors.New("the chat's door answered no session id"))
	}
	if pctx.Err() != nil {
		release()
		return nil, unanswered(ctx, pctx.Err())
	}
	// Detached: the budget held at the check above, and a deadline landing now must not read as an unloadable session.
	c, found, err := rs.chats.Lookup(context.WithoutCancel(pctx), chatID)
	switch {
	case err != nil:
		release()
		return nil, refuseAttach(marotte.RunLaunchChatSessionUnavailable, err)
	case !found:
		release()
		return nil, refuseAttach(marotte.RunLaunchChatNotFound, fmt.Errorf("%w: %s", command.ErrChatGone, chatID))
	case c.CurrentModeID == marotte.AutonomousModeID:
		release()
		return nil, refuseAttach(marotte.RunLaunchChatAutonomous, nil)
	}
	return &launchSeat{sb: sb, release: release, chat: chatID}, nil
}

// attachDoorErr classes a failed open of the chat's session; an engine that did not answer stays errEngineSlow, which
// the caller may retry.
func attachDoorErr(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, command.ErrChatGone):
		return refuseAttach(marotte.RunLaunchChatNotFound, err)
	case errors.Is(err, marotte.ErrChatClosedDuringCall):
		return refuseAttach(marotte.RunLaunchChatClosed, err)
	}
	if slow := unanswered(ctx, err); errors.Is(slow, errEngineSlow) {
		return slow
	}
	return refuseAttach(marotte.RunLaunchChatSessionUnavailable, err)
}

// attachNewRefusal is workflow/new's typed refusal of the chat's session as the launch's refusal, nil for any other
// failure. KAS refuses Autonomous mode untyped, so that refusal keeps KAS's own sentence.
func attachNewRefusal(err error) error {
	m, ok := rpcerr.MappedOf(err)
	switch {
	case !ok:
		return nil
	case m.ErrorType == workflow.SessionRootlessClass:
		return refuseAttach(marotte.RunLaunchChatNoFolder, err)
	case m.ErrorType == workflow.SessionUnknownClass:
		return refuseAttach(marotte.RunLaunchChatSessionUnavailable, err)
	}
	return nil
}

// grantAttached grants an attached run's lease with its chat as the keep holder, the mark first as startRunMarks
// orders them, so no moment exists where the lease is held and its chat is not kept.
func (rs *Runs) grantAttached(ctx context.Context, wfID, recipe string, o *launchOrigin) {
	holders := []marotte.ChatID{marotte.ChatID(o.chatID)}
	rs.markRunAlive(ctx, wfID, holders)
	rs.grantKeeping(ctx, wfID, recipe, o, nil, &leaseKeep{chats: chatIDs(holders)})
}
