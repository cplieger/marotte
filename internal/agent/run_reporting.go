package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/httpreply"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

var (
	errRunNoChat = errors.New("this run was not started from a chat here, so marotte can only show, stop or delete " +
		"it. Ask the agent in a chat to start a new one")
	errRunChatClosed = errors.New("the chat this run reports to is closed, so nothing was sent to it. Reopen " +
		"the chat from History, then try again")
)

// errNoChatHere is the 409 for a verb that needs the session of the chat that started the run.
func errNoChatHere() error {
	return command.StatusErrorReason(http.StatusConflict, string(marotte.RunControlNoChat), errRunNoChat)
}

// reportingChat refuses a person's verb that restarts or advances workflowID when nothing live reports on it
// (unreported). parent answers the run's launching session, read only when the lease does not settle it.
func (rs *Runs) reportingChat(ctx context.Context, workflowID string, parent func() (string, error)) error {
	l, held := rs.lease(workflowID)
	var launch *runlease.Lease
	if held {
		launch = &runlease.Lease{ChatID: l.ChatID}
	}
	session := l.ParentSessionID
	if session == "" && l.ChatID == "" {
		p, err := parent()
		if err != nil {
			return err
		}
		session = p
	}
	scan := rs.chats.SessionOwners(ctx)
	launchers, _ := RunHolders([]string{session}, launch, scan.Owners)
	if len(launchers) == 0 && !scan.Complete {
		return command.StatusError(http.StatusServiceUnavailable, errLauncherUnread)
	}
	return rs.unreported(workflowID, launchers)
}

// unreported is the refusal of a person's verb on workflowID, which launchers started (the lease's chat and the chats
// owning its launching session, from an owner scan that read every chat or found one): a run no chat here started
// (409 RunControlNoChat), and one whose chat no tab shows (409 RunControlChatClosed).
func (rs *Runs) unreported(workflowID string, launchers []marotte.ChatID) error {
	switch {
	case len(launchers) == 0:
		slog.Info("run control refused: no chat here started the run", "workflow_id", workflowID)
		return errNoChatHere()
	case rs.coord != nil && rs.coord.chatHasTab != nil && !slices.ContainsFunc(launchers, rs.coord.chatHasTab):
		slog.Info("run control refused: no tab shows the chat the run reports to", "workflow_id", workflowID)
		return command.StatusErrorReason(http.StatusConflict, string(marotte.RunControlChatClosed), errRunChatClosed)
	}
	return nil
}

// reportsSomewhere answers a person's verb that restarts or advances run id and reports false when reportingChat
// refuses it. head is the verb's own read of the run, nil to read it here when the lease does not settle the run.
func (rr *runRoutes) reportsSomewhere(w http.ResponseWriter, r *http.Request, verb, id string, head *runHead) bool {
	err := rr.runs.reportingChat(r.Context(), id, func() (string, error) {
		if head != nil {
			return head.ParentSessionID, nil
		}
		h, err := rr.head(r.Context(), id)
		if err != nil || h.Status == "" {
			return "", errRunUnreadByGate
		}
		return h.ParentSessionID, nil
	})
	switch {
	case err == nil, errors.Is(err, errRunUnreadByGate):
		return true
	case !writeStatusErr(w, err):
		slog.Warn("run control: the reporting check failed", "verb", verb, "workflow_id", logsafe.Field(id), "error", err)
		httpreply.InternalError(w, errors.New(verb+" failed"))
	}
	return false
}

// errRunUnreadByGate is a run reportsSomewhere could not read: the verb's own read answers what that is (not found,
// unreadable, kiro-cli not answering), and a run nobody can read is no legacy launch the gate knows to refuse.
var errRunUnreadByGate = errors.New("the run could not be read")
