package agent

import (
	"context"
	"errors"
	"net/http"

	"github.com/cplieger/marotte/internal/marotte"
)

// botAgentRole is what an agent's save of a Bot asks of the runtime (command.Roles.BotAgents).
type botAgentRole struct{ rt *Runtime }

var errAgentChatUnread = errors.New("the chat of your session cannot be told right now, so nothing was saved. Try again")

// ChatOfSession answers the chat whose session it is, else the one that launched the sub-agent or the workflow step
// whose session it is, "" for none.
func (r botAgentRole) ChatOfSession(ctx context.Context, session string) (marotte.ChatID, error) {
	id, _, bad := r.rt.runs.healthChat(ctx, healthSelector{session: session})
	if bad == nil {
		return id, nil
	}
	owner, found, err := r.rt.chatStore.SubagentOwner(ctx, session)
	if err != nil {
		return "", errAgentChatUnread
	}
	if found {
		return owner, nil
	}
	if run, isStep := r.rt.router.StepRun(marotte.SessionID(session)); isStep {
		owner, err := r.rt.runs.RunOwner(ctx, run)
		if err != nil {
			return "", errAgentChatUnread
		}
		return owner.Chat, nil
	}
	if bad.status != http.StatusNotFound {
		return "", errAgentChatUnread
	}
	return "", nil
}

func (r botAgentRole) NewChatProfile(ctx context.Context) string { return r.rt.settingsProfile(ctx) }

func (r botAgentRole) Tell(ctx context.Context, chatID marotte.ChatID, n *marotte.NotificationPayload) {
	r.rt.coord.Notify(ctx, chatID, n)
}
