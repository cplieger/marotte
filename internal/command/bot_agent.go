package command

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"time"

	"github.com/cplieger/marotte/internal/apicaller"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/policyfile"
)

// agentBots is what a save of a Bot by an agent asks beside the chats.
type agentBots interface {
	// Allowed reports whether the person lets agents set up Bots.
	Allowed() bool
	// NewChat is the security profile a new chat begins with, and whether it is supervised.
	NewChat() (profile string, supervised bool)
	// Tell shows the person n about the Bot chatID.
	Tell(ctx context.Context, chatID marotte.ChatID, n *marotte.NotificationPayload)
}

var (
	errAgentBotsOff = errors.New("an agent cannot set up or change a Bot yet. The person can allow it on marotte's page: " +
		"Settings, Permissions, Agents may set up Bots")
	errAgentUnknown = errors.New("no chat has the id you sent as \"chat\", so nothing was saved. Send your own chat's: " +
		"/api/bots/guide has it")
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

// agentOf is the agent behind cmd, of the chat id it names, nil for a save from marotte's page. It refuses while the
// person has not allowed it, an id no chat has, and a Bot's, which could multiply.
func agentOf(ctx context.Context, roles *botRoles, cmd *marotte.ClientCommand, id marotte.ChatID) (*botMaker, error) {
	if cmd.From == nil {
		return nil, nil
	}
	if roles.agents == nil || !roles.agents.Allowed() {
		slog.Warn(msgOwnerOnlyRefused, "type", cmd.Type)
		return nil, StatusErrorReason(http.StatusForbidden, apicaller.ReasonOwnerOnly, errAgentBotsOff)
	}
	if !validChatID(id) {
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
	profile, newSupervised := roles.agents.NewChat()
	own, bot := cmp.Or(s.maker.profile, profile), cmp.Or(cur.SecurityProfile, profile)
	supervised := cur.SupervisedMode
	switch {
	case cur.Bot.StartedAt == 0:
		supervised = supervised || s.maker.supervised || newSupervised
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

// sign notes who saved c's Bot: an agent whose save changed it, or found a draft no agent had made, and a person's save
// takes that away. It reports whether it wrote.
func (s *botSave) sign(c *marotte.Chat, started bool, changes botChanges) bool {
	b := *c.Bot
	switch {
	case s.maker == nil:
		b.ChangedBy = nil
		if c.Bot.ChangedBy == nil {
			return false
		}
	case len(changes) == 0 && (started || b.MadeBy != nil):
		return false
	default:
		by := s.maker.BotAgent
		by.At = time.Now().UnixMilli()
		b.ChangedBy = &by
		if !started && b.MadeBy == nil {
			b.MadeBy = &by
		}
	}
	c.Bot = &b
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
	t := notice.BotTarget(chatID, w.rec.Name)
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
