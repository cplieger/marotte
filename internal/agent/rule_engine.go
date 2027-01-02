package agent

import (
	"context"
	"encoding/json"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/ruleengine"
)

// ruleTaps is the rule engine's turn and run taps. turnID is the turn_open entry's id, never the lifecycle's Seq,
// which starts again with every life; caller is the opening prompt's, nil for a turn no caller's prompt opened; wake
// says the turn took a wake hold. TurnOpened answers the waking run's lease depth.
type ruleTaps interface {
	TurnOpened(chatID marotte.ChatID, turnID string, source marotte.TurnOpenSource, caller *marotte.Caller,
		wake bool) (leaseDepth int)
	TurnClosed(chatID marotte.ChatID, turnID string, caller *marotte.Caller)
	LaunchDepth(chatID marotte.ChatID) int
	RunEnded(parent marotte.ChatID, workflowID string, depth int)
	SessionEnded(chatID marotte.ChatID)
}

// GitLook is ruleengine.Deps's Look.
type GitLook func(ctx context.Context, spec *rule.Spec, t *rule.Trigger, last json.RawMessage, now time.Time) (rule.Found, error)

// ruleEngine is the rule engine as the runtime wires it: its taps, the Bot commands' way in, and the setup's view.
type ruleEngine interface {
	ruleTaps
	command.RuleEngine
	Status(chatID marotte.ChatID) ruleengine.Status
	ZoneMoved()
}

var _ ruleEngine = (*ruleengine.Engine)(nil)

// SetRuleEngine wires the rule engine into the turn taps, the Bot commands, the tab coordinator's closes and reopens,
// and the Bot setup route. A setter because the engine delivers through this runtime; call it before the runtime
// serves.
func (rt *Runtime) SetRuleEngine(e ruleEngine) {
	rt.rules = e
	rt.coord.turns.rules = e
	rt.dispatcher.SetRuleEngine(e)
	if rt.membership != nil {
		rt.membership.SetRuleIndex(e)
	}
}

// SetGitAccounts wires where the rules and a Bot file's import read the accounts at git sites. Call it before RuleDeps.
func (rt *Runtime) SetGitAccounts(read func() ([]rule.Account, bool)) { rt.gitAccounts = read }

// SetGitLook wires how a rule looks at a git site. Call it before RuleDeps.
func (rt *Runtime) SetGitLook(look GitLook) { rt.gitLook = look }

// RuleDeps answers the rule engine's dependencies on this runtime, over store: the notify door's delivery, the drain
// and readiness gates the HTTP notify door is built with, each chat's turn and waiting state, the wake hold, and the
// push for a prompt the engine gave up on.
func (rt *Runtime) RuleDeps(store ruleengine.Store) *ruleengine.Deps {
	return &ruleengine.Deps{
		Store:    store,
		Notifier: ruleDoor{rt: rt},
		Enter:    rt.lifecycle.enterUnlessDraining,
		Ready:    rt.engine.isReady,
		TurnLive: rt.turnLive,
		Waiting:  rt.bus.chatStatus.waiting,
		Accounts: rt.gitAccounts,
		Look:     rt.gitLook,
		Blocked:  rt.coord.turnsBlocked,
		WakeHold: wakeHoldBound,
		NotDelivered: func(ctx context.Context, chatID marotte.ChatID, ruleName string, cause error) {
			n := notice.RuleNotDelivered(rt.coord.NoticeTarget(ctx, chatID, ""), ruleName, cause)
			rt.coord.Notify(ctx, chatID, &n)
		},
	}
}

// ruleDoor is the rule engine's way into a Bot's chat.
type ruleDoor struct{ rt *Runtime }

func (d ruleDoor) Notify(ctx context.Context, chatID marotte.ChatID, text string, from *marotte.Caller,
	opts command.NotifyOptions,
) (string, error) {
	r, err := d.rt.dispatcher.Notify(ctx, chatID, text, from, opts)
	return r.MessageID, err
}

func (d ruleDoor) Unqueue(ctx context.Context, chatID marotte.ChatID, messageID string) error {
	return d.rt.Unqueue(ctx, chatID, messageID)
}

// promptCaller is p's caller, nil for no prompt.
func promptCaller(p *marotte.EntryPrompt) *marotte.Caller {
	if p == nil {
		return nil
	}
	return p.Caller
}
