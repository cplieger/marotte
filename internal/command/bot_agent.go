package command

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/policyfile"
	"github.com/cplieger/marotte/internal/settings"
)

// agentBots is what a save of a Bot by an agent asks beside the chats.
type agentBots interface {
	// ChatOfSession answers the chat an agent's session works for, a sub-agent's and a workflow step's included, "" for
	// none. An error is that it cannot be told now.
	ChatOfSession(ctx context.Context, session string) (marotte.ChatID, error)
	// NewChatProfile is the security profile a new chat begins with.
	NewChatProfile(ctx context.Context) string
	// Tell shows the person n about the Bot chatID.
	Tell(ctx context.Context, chatID marotte.ChatID, n *marotte.NotificationPayload)
}

var (
	errAgentBotsOff = errors.New("an agent cannot set up or change a Bot yet. The person can allow it on marotte's page: " +
		"Settings, Permissions, Agents may set up Bots")
	errNoAgentSession  = errors.New("say who saves: send your own session as \"session\", the value of $KIRO_SESSION_ID")
	errAgentUnknown    = errors.New("no chat holds the session you sent, so nothing was saved. Send the value of $KIRO_SESSION_ID")
	errBotMakesBot     = errors.New("a Bot cannot set up or change Bots, itself included")
	errBotUnsupervised = errors.New("you cannot change this Bot, since your chat is supervised and the Bot is not. " +
		"The person can change the Bot on its page, or turn Supervised off in your chat")
	errKeepSupervised = errors.New("an agent cannot turn Supervised off. Leave the field out, and tell the person where it is")
)

// botMaker is the agent behind a save, and what its chat may do.
type botMaker struct {
	profile string
	marotte.BotAgent
	supervised bool
}

// agentOf is the agent behind cmd, nil for a save from marotte's page. It refuses while the person has not allowed it, a
// session no chat holds, and a Bot's, which could multiply.
func agentOf(ctx context.Context, roles *botRoles, cmd *marotte.ClientCommand, session string) (*botMaker, error) {
	if cmd.From == nil {
		return nil, nil
	}
	if roles.agents == nil || !settings.BotsByAgents(ctx, roles.configDir) {
		return nil, StatusErrorReason(http.StatusForbidden, apicaller.ReasonOwnerOnly, errAgentBotsOff)
	}
	if session == "" {
		return nil, StatusError(http.StatusBadRequest, errNoAgentSession)
	}
	id, err := roles.agents.ChatOfSession(ctx, session)
	if err != nil {
		return nil, StatusError(http.StatusServiceUnavailable, err)
	}
	if id == "" {
		return nil, StatusError(http.StatusBadRequest, errAgentUnknown)
	}
	c, found, err := roles.chats.Lookup(ctx, id)
	if err != nil {
		return nil, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	switch {
	case !found:
		return nil, StatusError(http.StatusBadRequest, errAgentUnknown)
	case c.Bot != nil:
		return nil, StatusErrorReason(http.StatusForbidden, apicaller.ReasonOwnerOnly, errBotMakesBot)
	}
	return &botMaker{
		ChatID: id, Name: cmp.Or(c.Name, marotte.DefaultChatName),
		profile: c.SecurityProfile, supervised: c.SupervisedMode,
	}, nil
}

// limitAgent holds an agent's save to the rights it may give. A Bot not yet started gets the narrowest security profile
// of a new chat, the agent's own chat and its own, and is supervised when one of them is; a started one that may do more
// than the agent's chat is the person's to change; Supervised is never turned off.
func limitAgent(ctx context.Context, roles *botRoles, cur *marotte.Chat, s *botSave) error {
	if s.maker == nil {
		return nil
	}
	profile := roles.agents.NewChatProfile(ctx)
	own, bot := cmp.Or(s.maker.profile, profile), cmp.Or(cur.SecurityProfile, profile)
	supervised := cur.SupervisedMode
	switch {
	case cur.Bot.StartedAt == 0:
		supervised = supervised || s.maker.supervised || supervisedDefaultSetting(ctx, roles.configDir)
		s.profile = policyfile.Narrower(policyfile.Narrower(profile, own), bot)
	case policyfile.Narrower(bot, own) != bot:
		return StatusErrorReason(http.StatusForbidden, apicaller.ReasonOwnerOnly,
			fmt.Errorf("you cannot change this Bot, since it may do more than your chat: its security profile is %s, your chat's is %s. "+
				"The person can change the Bot on its page, or give your chat a wider profile", policyfile.Name(bot), policyfile.Name(own)))
	case s.maker.supervised && !supervised:
		return StatusErrorReason(http.StatusForbidden, apicaller.ReasonOwnerOnly, errBotUnsupervised)
	}
	if s.supervised != nil && !*s.supervised && supervised {
		return statusErrorFields(http.StatusForbidden, apicaller.ReasonOwnerOnly,
			[]fieldError{{Field: fieldSupervised, Error: errKeepSupervised.Error()}}, errKeepSupervised)
	}
	if supervised {
		s.supervised = &supervised
	}
	return nil
}

// sign notes who saved b, whose changes are changes: an agent's on a Bot that has not started makes it, a later one
// changes it, and a person's save takes that away. It reports whether it wrote.
func (s *botSave) sign(b *marotte.Bot, started bool, changes botChanges, now int64) bool {
	switch {
	case s.maker == nil:
		was := b.ChangedBy
		b.ChangedBy = nil
		return was != nil
	case started && len(changes) == 0, !started && b.MadeBy != nil:
		return false
	}
	by := s.maker.BotAgent
	by.At = now
	if started {
		b.ChangedBy = &by
	} else {
		b.MadeBy = &by
	}
	return true
}

// fieldWords are the parts of a Bot's setup as its page calls them.
var fieldWords = map[string]string{
	fieldName: "name", fieldGoal: "goal", fieldSteering: "steering", fieldMemory: "memory", fieldModel: "model",
	fieldEffort: "effort", fieldSupervised: "Supervised switch", fieldRules: "rules",
}

// tellOfAgent shows the person that an agent started the Bot, or changed one that runs. Nobody hears of a draft.
func tellOfAgent(ctx context.Context, roles *botRoles, chatID marotte.ChatID, s *botSave, w *botWrite) {
	if s.maker == nil || w.rec.Bot.StartedAt == 0 || len(w.changes) == 0 {
		return
	}
	t := notice.ChatTarget(chatID, w.rec.Name)
	if w.changes.has(fieldStarted) {
		roles.agents.Tell(ctx, chatID, new(notice.BotStarted(t, s.maker.Name)))
		return
	}
	words := make([]string, len(w.changes))
	for i, field := range w.changes {
		words[i] = fieldWords[field]
	}
	roles.agents.Tell(ctx, chatID, new(notice.BotChanged(t, s.maker.Name, words)))
}
