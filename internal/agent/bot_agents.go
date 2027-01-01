package agent

import (
	"context"

	"github.com/cplieger/marotte/internal/marotte"
)

// botAgentRole is what an agent's save of a Bot asks of the runtime (command.Roles.BotAgents).
type botAgentRole struct{ rt *Runtime }

func (r botAgentRole) NewChatProfile(ctx context.Context) string { return r.rt.settingsProfile(ctx) }

func (r botAgentRole) Tell(ctx context.Context, chatID marotte.ChatID, n *marotte.NotificationPayload) {
	r.rt.coord.Notify(ctx, chatID, n)
}
