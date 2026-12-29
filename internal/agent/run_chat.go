package agent

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
)

// Which chat a run belongs to: the one its lease names, else the one whose session chain holds the run's launching
// session. While a lease names no chat no chat is deleted by age, so each pass asks again (nameLeases).

// chatOfSession is the chat whose chain holds session, "" for none. complete is false when a chat could not be read,
// and then "" is no answer.
func (rs *Runs) chatOfSession(ctx context.Context, session string) (chatID marotte.ChatID, complete bool) {
	scan := rs.chats.SessionOwners(ctx)
	if owners := scan.Owners.Of(session); len(owners) > 0 {
		return owners[0], true
	}
	return "", scan.Complete
}

// leaseStarted grants the lease of a run that started, or names its chat on the one it holds. chatID is the chat whose
// lane told of the start, "" on the engine's lane: a resume of a run whose lease a restart lost arrives there while
// its chat is not resident.
func (rs *Runs) leaseStarted(ctx context.Context, chatID marotte.ChatID, f *lifecycleFrame) {
	if !ids.ValidChatID(f.WorkflowID) {
		slog.Warn("run start: the workflow id is not a plain name, so the run is not leased",
			"workflow_id", logsafe.Field(f.WorkflowID))
		return
	}
	if chatID == "" {
		chatID, _ = rs.chatOfSession(ctx, f.ParentSessionID)
	}
	if l, held := rs.lease(f.WorkflowID); held {
		rs.nameChat(ctx, &l, chatID)
		return
	}
	l := runlease.Lease{
		WorkflowID: f.WorkflowID, Recipe: f.WorkflowName, ChatID: string(chatID), ParentSessionID: f.ParentSessionID,
	}
	if chatID == "" {
		slog.Warn("run start: no chat holds the session that launched it", "workflow_id", f.WorkflowID)
	} else {
		l.Depth = rs.launchDepth(chatID)
	}
	_ = rs.grant(ctx, &l) // logged by grant; the run goes on under the lease in memory
}

// nameChat records chatID on a lease that names no chat yet, and on the run's questions; "" records nothing.
func (rs *Runs) nameChat(ctx context.Context, l *runlease.Lease, chatID marotte.ChatID) {
	if l.ChatID != "" || chatID == "" {
		return
	}
	if err := rs.leaseStore().SetChatID(ctx, l.WorkflowID, string(chatID)); err != nil {
		slog.Warn("run lease: its chat was not recorded on disk", "workflow_id", l.WorkflowID, "error", err)
	}
	rs.nameAsks(ctx, l.WorkflowID, chatID)
	slog.Info("run lease: the chat that started the run is named", "workflow_id", l.WorkflowID, "chat_id", chatID)
}

// nameLeases names the chat of every lease that has none, as far as one is there now, and reads such a run as at a
// boot (bootReadOne), which resumes it.
func (rs *Runs) nameLeases(ctx context.Context) {
	leases := rs.leaseStore().List()
	for i := range leases {
		l := &leases[i]
		if l.ChatID != "" {
			continue
		}
		chatID, _ := rs.chatOfSession(ctx, l.ParentSessionID)
		if chatID == "" {
			continue
		}
		rs.nameChat(ctx, l, chatID)
		if now, held := rs.lease(l.WorkflowID); held {
			rs.bootReadOne(asAutomaticVerb(ctx), &now)
		}
	}
}

var (
	errRetryChatPurging = errors.New("the chat that launched this run is being deleted, so nothing was retried")
	errRetryChatUnread  = errors.New("a chat file could not be read, so which chat launched this run is unknown " +
		"and nothing was retried. Try again")
)

// retryChat names the chat of a run about to be retried in o. It refuses a run whose launching session is in teardown,
// and one that no chat is found for while a chat could not be read.
func (rs *Runs) retryChat(ctx context.Context, workflowID string, o *runOrigin) error {
	if o.parent.session != "" && rs.chats.SessionInTeardown(o.parent.session) {
		slog.Info("retry refused: the run's launching chat is being deleted", "workflow_id", workflowID)
		return command.StatusError(http.StatusConflict, errRetryChatPurging)
	}
	if owner, complete := rs.chatOfSession(ctx, o.parent.session); owner != "" {
		o.parent.chat = owner
	} else if l, _ := rs.lease(workflowID); l.ChatID != "" {
		o.parent.chat = marotte.ChatID(l.ChatID)
	} else if !complete {
		return command.StatusError(http.StatusServiceUnavailable, errRetryChatUnread)
	}
	return nil
}
