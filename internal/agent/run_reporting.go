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
	errRunNoChat = errors.New("this run reports to no chat, so nothing was sent to it. Start a new run from " +
		"the chat it should report to")
	errRunChatClosed = errors.New("the chat this run reports to is closed, so nothing was sent to it. Reopen " +
		"the chat from History, then try again")
)

// reportingChat refuses a person's verb that restarts or advances workflowID when nothing live reports on it
// (unreported). parent answers the run's launching session, read only when the lease does not settle it.
func (rs *Runs) reportingChat(ctx context.Context, workflowID string, parent func() (string, error)) error {
	l, held := rs.lease(workflowID)
	if held && byRule(l.Origin) {
		return nil
	}
	var launch *runlease.Lease
	session := ""
	if held {
		launch = &runlease.Lease{ChatID: l.ChatID, Origin: l.Origin}
		session = l.ParentSessionID
	}
	if session == "" && (!held || !l.Origin.ChatParented() || l.ChatID == "") {
		p, err := parent()
		if err != nil {
			return err
		}
		session = p
	}
	scan := rs.chats.SessionOwners(ctx)
	launchers, _ := RunHolders([]string{session}, launch, scan.Owners)
	if len(launchers) == 0 && !scan.Complete && !rs.parentlessHost(ctx, workflowID, session) {
		return command.StatusError(http.StatusServiceUnavailable, errLauncherUnread)
	}
	return rs.unreported(ctx, workflowID, session, launchers)
}

// unreported is the refusal of a person's verb on workflowID, launched from session by launchers (the lease's ChatID
// and the chats owning session, from an owner scan that read every chat or found one): a scheduled or triggered run
// reports to its launch rule, a chat-launched one to a launcher a tab shows (409 RunControlChatClosed otherwise), and
// a run marotte launched parentless with no rule's origin recorded, a launch from before POST /api/runs required a
// chat, reports to nothing (409 RunControlNoChat). A run marotte did not launch is not its to refuse.
func (rs *Runs) unreported(ctx context.Context, workflowID, session string, launchers []marotte.ChatID) error {
	if l, held := rs.lease(workflowID); held && byRule(l.Origin) {
		return nil
	}
	switch {
	case len(launchers) == 0 && rs.parentlessHost(ctx, workflowID, session) && !rs.launchedByRule(ctx, workflowID):
		slog.Info("run control refused: the run reports to no chat", "workflow_id", workflowID)
		return command.StatusErrorReason(http.StatusConflict, string(marotte.RunControlNoChat), errRunNoChat)
	case len(launchers) > 0 && rs.coord != nil && rs.coord.chatHasTab != nil &&
		!slices.ContainsFunc(launchers, rs.coord.chatHasTab):
		slog.Info("run control refused: no tab shows the chat the run reports to", "workflow_id", workflowID)
		return command.StatusErrorReason(http.StatusConflict, string(marotte.RunControlChatClosed), errRunChatClosed)
	}
	return nil
}

func byRule(o runlease.Origin) bool {
	return o == runlease.OriginScheduled || o == runlease.OriginTriggered
}

// launchedByRule reports whether the origin recorded beside workflowID's host record is a scheduled or triggered
// launch. A record that cannot be read answers false, the refusing direction.
func (rs *Runs) launchedByRule(ctx context.Context, workflowID string) bool {
	origin, err := rs.log.launchOrigin(ctx, workflowID)
	if err != nil {
		slog.Warn("a run's launch origin could not be read, so no launch rule is taken to report on it",
			"workflow_id", workflowID, "error", err)
		return false
	}
	return byRule(origin)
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
