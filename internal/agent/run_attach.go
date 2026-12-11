package agent

// An attached launch: POST /api/runs creates the run on its chat_id's session, which parents it, as the chat's own
// agent's launch is parented. Every refusal answers before any run exists.

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/httpserver/v3"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/workflow"
)

// attachedLaunch is POST /api/runs naming chatID: attended, parented on the chat's session, no schedule row.
func attachedLaunch(chatID marotte.ChatID) launchOrigin {
	return launchOrigin{origin: runlease.OriginAttached, chatID: string(chatID)}
}

// attachRefusalError is an attached launch refused before any run was created. It carries its code alone: what found
// the refusal can name the request's chat_id or the engine's words, which neither the log nor the answer repeats.
type attachRefusalError struct {
	code marotte.RunLaunchRefusal
}

func refuseAttach(code marotte.RunLaunchRefusal) *attachRefusalError {
	return &attachRefusalError{code: code}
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
	slog.Info("attached run launch refused", "code", r.code)
	httpserver.WriteJSONStatus(w, attachRefusals[r.code].status, httpreply.ErrorJSONWithCode(r.Error(), string(r.code)))
	return true
}

// attachableChat refuses what the chat's record and tabs settle before anything is opened: an id no chat has, an
// unreadable record, or a chat no tab shows, which is the user's closed chat. It answers the chat's gate stamp, taken
// before the tab check, so the chat's door refuses a close or delete that lands after the check.
func (rs *Runs) attachableChat(ctx context.Context, chatID marotte.ChatID) (stamp uint64, err error) {
	if !ids.ValidChatID(string(chatID)) {
		return 0, refuseAttach(marotte.RunLaunchChatNotFound)
	}
	stamp = rs.coord.turns.gates.stamp()
	_, found, err := rs.chats.Lookup(ctx, chatID)
	switch {
	case err != nil:
		return 0, refuseAttach(marotte.RunLaunchChatSessionUnavailable)
	case !found:
		return 0, refuseAttach(marotte.RunLaunchChatNotFound)
	}
	if !rs.coord.chatHasTab(chatID) {
		return 0, refuseAttach(marotte.RunLaunchChatClosed)
	}
	return stamp, nil
}

// openChatSeat makes the chat's session resident, loading it when it is not, and holds it open until the launch
// returns, its run work counted on the chat's life (workLaunch) so a close's teardown waits for the run it creates.
// The door runs at the stamp attachableChat took, so a close since refuses it. A chat in Autonomous mode is refused
// here, on the mode its record holds, which its door and every mode change write.
func (rs *Runs) openChatSeat(ctx, pctx context.Context, chatID marotte.ChatID, stamp uint64) (*launchSeat, error) {
	// Counted before the door, so an empty-turn refresh either sees this launch or holds the door it opens.
	endLaunch := rs.coord.launches.hold(chatID)
	seat, err := rs.openCountedChatSeat(ctx, pctx, chatID, stamp)
	if err != nil {
		endLaunch()
		return nil, err
	}
	release := seat.release
	seat.release = func() { release(); endLaunch() }
	return seat, nil
}

// openCountedChatSeat is openChatSeat once the launch is counted.
func (rs *Runs) openCountedChatSeat(ctx, pctx context.Context, chatID marotte.ChatID, stamp uint64) (*launchSeat, error) {
	sb, release, err := rs.coord.openBridgeAt(pctx, chatID, "", command.Reservation{Chat: chatID, Stamp: stamp})
	if err != nil {
		return nil, rs.attachDoorErr(ctx, chatID, err)
	}
	if sb.SessionID() == "" {
		release()
		return nil, refuseAttach(marotte.RunLaunchChatSessionUnavailable)
	}
	life, ok := rs.coord.turns.lookup(chatID)
	if !ok {
		release()
		return nil, rs.closedSinceCheck(ctx, chatID)
	}
	_, done, ok := life.beginWork(workLaunch)
	if !ok {
		release()
		return nil, rs.closedSinceCheck(ctx, chatID)
	}
	held := release
	release = func() { done(); held() }
	if pctx.Err() != nil {
		release()
		return nil, unanswered(ctx, pctx.Err())
	}
	// Detached: the budget held at the check above, and a deadline landing now must not read as an unloadable session.
	c, found, err := rs.chats.Lookup(context.WithoutCancel(pctx), chatID)
	switch {
	case err != nil:
		release()
		return nil, refuseAttach(marotte.RunLaunchChatSessionUnavailable)
	case !found:
		release()
		return nil, refuseAttach(marotte.RunLaunchChatNotFound)
	case c.CurrentModeID == marotte.AutonomousModeID:
		release()
		return nil, refuseAttach(marotte.RunLaunchChatAutonomous)
	}
	return &launchSeat{sb: sb, release: release, chat: chatID, life: life}, nil
}

// attachDoorErr classes a failed open of the chat's session; an engine that did not answer stays errEngineSlow, which
// the caller may retry.
func (rs *Runs) attachDoorErr(ctx context.Context, chatID marotte.ChatID, err error) error {
	switch {
	case errors.Is(err, command.ErrChatGone):
		return refuseAttach(marotte.RunLaunchChatNotFound)
	case errors.Is(err, marotte.ErrChatClosedDuringCall):
		return rs.closedSinceCheck(ctx, chatID)
	}
	if slow := unanswered(ctx, err); errors.Is(slow, errEngineSlow) {
		return slow
	}
	return refuseAttach(marotte.RunLaunchChatSessionUnavailable)
}

// closedSinceCheck refuses a launch whose chat closed after attachableChat checked it: chat_not_found when the close
// was the chat's deletion, its record gone, else chat_closed.
func (rs *Runs) closedSinceCheck(ctx context.Context, chatID marotte.ChatID) error {
	if _, found, err := rs.chats.Lookup(context.WithoutCancel(ctx), chatID); err == nil && !found {
		return refuseAttach(marotte.RunLaunchChatNotFound)
	}
	return refuseAttach(marotte.RunLaunchChatClosed)
}

// attachNewRefusal is workflow/new's typed refusal of the chat's session as the launch's refusal, nil for any other
// failure. KAS refuses Autonomous mode untyped, so that refusal answers launch_refused (writeLaunchErr).
func attachNewRefusal(err error) error {
	m, ok := rpcerr.MappedOf(err)
	switch {
	case !ok:
		return nil
	case m.ErrorType == workflow.SessionRootlessClass:
		return refuseAttach(marotte.RunLaunchChatNoFolder)
	case m.ErrorType == workflow.SessionUnknownClass:
		return refuseAttach(marotte.RunLaunchChatSessionUnavailable)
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
