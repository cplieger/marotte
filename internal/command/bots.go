package command

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/cplieger/go/core/keylock"
	"github.com/cplieger/marotte/internal/bot"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/rule"
)

const (
	reasonBotDraft     = "bot_draft"
	reasonBotNotFound  = "bot_not_found"
	reasonBotChanged   = "bot_changed"
	reasonChatReplaced = "chat_replaced"
	reasonBotInvalid   = "bot_invalid"
	reasonBotTab       = "bot_tab"
	reasonMemoryOff    = "memory_off"
	reasonSupervised   = "bot_supervised"
)

// botKickoffText is the first prompt a Bot gets, sent as the user's own when Create Bot starts it.
const botKickoffText = "You have just been set up. Read your goal, say in a few lines how you will work toward it " +
	"and what you will check each time a rule prompts you, then start."

// botResumeText is the prompt Resume Bot sends, as the user's own, when its pause stopped a turn of the Bot's.
const botResumeText = "The user paused you and has now resumed you. The pause stopped a turn of yours before it " +
	"finished, and meanwhile a workflow you launched may have ended or a message may have arrived. Check your runs " +
	"with inspect_workflow and read the messages above, then pick up where you left off."

var (
	errBotNotFound = errors.New("this chat is not a Bot")
	errBotChanged  = errors.New("this Bot was changed elsewhere; reload its setup and save again")
	// errDeleteBotChanged is a delete whose confirm named an older Bot spec version.
	errDeleteBotChanged = errors.New("this Bot was changed elsewhere; confirm again")
	// errDeleteChatReplaced is a delete whose confirm read a record another one has since replaced at its id.
	errDeleteChatReplaced = errors.New("another chat now holds this Bot's place; nothing was deleted")
	// errDeleteChatGone is a guarded delete whose record is no longer at its id.
	errDeleteChatGone = errors.New("this Bot was deleted elsewhere; nothing was deleted")
	errBotInvalid     = errors.New("some of this Bot's setup cannot be saved")
	errBotTab         = errors.New("a Bot's tab is always top level and never pinned")
	errMemoryOff      = errors.New("this Bot keeps no memory file")
	errSupervised     = errors.New("the model was switched, but supervised mode could not be changed")
)

// BotDraftRefusal answers marotte.ErrBotDraft as 409 bot_draft when c is a Bot not yet started, else nil: a draft
// has no role to run a session, prompt or fork on.
func BotDraftRefusal(c *marotte.Chat) error {
	if c == nil || c.Bot == nil || c.Bot.StartedAt != 0 {
		return nil
	}
	return StatusErrorReason(http.StatusConflict, reasonBotDraft, marotte.ErrBotDraft)
}

// startedBotRefusal answers 409 bot_not_found for a missing record or one with no bot block, 409 bot_draft for a
// draft, else nil.
func startedBotRefusal(c *marotte.Chat, exists bool) error {
	if !exists || c == nil || c.Bot == nil {
		return StatusErrorReason(http.StatusConflict, reasonBotNotFound, errBotNotFound)
	}
	return BotDraftRefusal(c)
}

// readStartedBot is startedBotRefusal over chatID's record, 503 when it cannot be read.
func readStartedBot(ctx context.Context, chats chatStore, chatID marotte.ChatID) (*marotte.Chat, error) {
	c, found, err := chats.Lookup(ctx, chatID)
	if err != nil {
		return nil, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	return c, startedBotRefusal(c, found)
}

// refuseBotDraft is BotDraftRefusal over chatID's record, 503 when it cannot be read; a missing one is left to the
// caller's own path.
func refuseBotDraft(ctx context.Context, chats chatStore, chatID marotte.ChatID) error {
	c, _, err := chats.Lookup(ctx, chatID)
	if err != nil {
		return StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, err))
	}
	return BotDraftRefusal(c)
}

// modelSwitcher applies a model or effort pick the way the model pill's switch_model does.
type modelSwitcher interface {
	SwitchModel(ctx context.Context, chatID marotte.ChatID, p marotte.SwitchModelCommand) error
}

// botRoles are the Bot commands' collaborators.
type botRoles struct {
	chats   chatStore
	bridges bridgeAccess
	renamer SessionRenamer
	reload  BotReloader
	models  modelSwitcher
	// kickoff sends a prompt through the dispatcher's prompt command, as the page's Send does.
	kickoff func(ctx context.Context, chatID marotte.ChatID, p *marotte.PromptCommand) error
	// supervisedLocks is set_supervised_mode's own lock set, so a save and the switch never interleave.
	supervisedLocks *keylock.Set[marotte.ChatID]
	// writes is the dispatcher's botWrites set, held from this save's read through its write (lockedBotSave).
	writes *keylock.Set[marotte.ChatID]
	// rules is the rule engine, nil until composition wires it (Dispatcher.SetRuleEngine).
	rules RuleEngine
	// runq holds what outside senders send a paused Bot (runQueue.HoldInjected); nil holds nothing.
	runq runQueue
	// asks reports a turn waiting on the user's answer, which a pause leaves running; nil reads none waiting.
	asks pendingAskReader
	// runs pauses and resumes the runs a Bot launched; nil pauses none.
	runs botRunHold
	// agents is what a save by an agent asks; nil refuses each.
	agents agentBots
	// configDir holds the settings.
	configDir string
	// stopTurn stops the Bot's live turn as the reader's Stop does (stopReaderTurn); nil stops nothing.
	stopTurn func(ctx context.Context, chatID marotte.ChatID) (bool, error)
	// pauses serialises one Bot's pauses and resumes, so a resume never runs before the pause it continues ends.
	pauses *keylock.Set[marotte.ChatID]
	paths  bot.Paths
}

// botSave is a validated bot_save payload.
type botSave struct {
	supervised *bool
	// maker is the agent that saves, nil for a person, and profile the one it may give a Bot that has not started.
	maker   *botMaker
	profile string
	// rules is nil when the save sends none, which keeps the stored rules; plan is them checked against the record.
	rules    *rulesSave
	name     string
	goal     string
	steering string
	model    string
	effort   marotte.EffortLevel
	plan     []rule.Rule
	base     int
	memory   bool
	start    bool
}

// cmdBotSave writes a Bot's setup, rules included, in one record write, applies what the save changed (a renamed
// started Bot's KAS sessions, a reload mark when the role's text moved, the rule engine's reindex, and on a draft's
// start the memory file and kickoff prompt) and answers the saved Bot as its setup read gives it. The model switch,
// the supervised switch and the save's write each move spec_version when they change the Bot's view, so the answered
// version is above every one published during the save. A stale base_version, or a model pick the switch refuses,
// saves nothing. A supervised switch refused after a model pick that changed the record answers bot_supervised naming
// the field and keeps that pick with spec_version bumped; bot_supervised, whatever its status, leaves the base stale,
// as does a refused model pick whose stop already landed.
func cmdBotSave(ctx context.Context, roles *botRoles, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.BotSaveCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	maker, err := agentOf(ctx, roles, cmd, p.Session)
	if err != nil {
		return nil, err
	}
	s, bad := validBotSave(&p)
	s.maker = maker
	if len(bad) > 0 {
		return nil, statusErrorFields(http.StatusBadRequest, reasonBotInvalid, bad, errBotInvalid)
	}
	w, err := lockedBotSave(ctx, roles, cmd.ChatID, &s)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"chat": w.header, "spec_version": w.version, "setup": w.rec.BotSetup()}
	if w.changes.has(fieldStarted) {
		if msg := startBot(ctx, roles, cmd.ChatID, &w, maker); msg != "" {
			out["kickoff_error"] = msg
		}
	}
	tellOfAgent(ctx, roles, cmd.ChatID, &s, &w)
	return responseWith(out), nil
}

// lockedBotSave runs s from the base check through its write and the session renames under the Bot's botWrites
// lock, and releases it before the start's kickoff, which waits on kiro-cli and writes nothing a save checks.
func lockedBotSave(ctx context.Context, roles *botRoles, chatID marotte.ChatID, s *botSave) (botWrite, error) {
	unlock, lockErr := lockSessionChange(ctx, roles.writes, chatID)
	if lockErr != nil {
		return botWrite{}, lockErr
	}
	defer unlock()
	cur, found, readErr := roles.chats.Lookup(ctx, chatID)
	if readErr != nil {
		return botWrite{}, StatusError(http.StatusServiceUnavailable, fmt.Errorf("%w: %w", errChatUnread, readErr))
	}
	if !found || cur.Bot == nil {
		return botWrite{}, StatusErrorReason(http.StatusConflict, reasonBotNotFound, errBotNotFound)
	}
	if cur.Bot.SpecVersion != s.base {
		return botWrite{}, StatusErrorReason(http.StatusConflict, reasonBotChanged, errBotChanged)
	}
	if err := limitAgent(ctx, roles, cur, s); err != nil {
		return botWrite{}, err
	}
	if err := planBotRules(s); err != nil {
		return botWrite{}, err
	}
	read := cur.BotView()
	if err := pickBotModel(ctx, roles.models, chatID, &read, s); err != nil {
		return botWrite{}, refusedChoice(ctx, roles.chats, chatID, &read, err, false)
	}
	if s.supervised != nil && *s.supervised != read.Supervised {
		if err := applySupervised(ctx, roles.bridges, roles.chats, roles.supervisedLocks, chatID, *s.supervised); err != nil {
			return botWrite{}, refusedChoice(ctx, roles.chats, chatID, &read, err, true)
		}
	}
	w, err := writeBotSave(ctx, roles.chats, chatID, &read, s)
	if err != nil {
		return botWrite{}, err
	}
	applyBotSave(ctx, roles, chatID, &w)
	return w, nil
}

// applyBotSave logs a save's changes, renames a renamed started Bot's sessions and marks an edited one for reload.
func applyBotSave(ctx context.Context, roles *botRoles, chatID marotte.ChatID, w *botWrite) {
	if len(w.changes) > 0 {
		slog.Info("bots: Bot saved", "chat_id", chatID, "changed", w.changes, "spec_version", w.version)
	}
	if w.rulesWritten {
		reindex(roles.rules, chatID)
	}
	if w.rec.Bot.StartedAt == 0 {
		return
	}
	if w.changes.has(fieldName) {
		renameSessions(ctx, roles.renamer, chatID, w.chain, w.rec.Name)
	}
	if !w.changes.has(fieldStarted) && w.changes.has(fieldName, fieldGoal, fieldSteering, fieldMemory) {
		roles.reload.MarkBotReload(chatID)
	}
}

// ValidateBotFields checks a Bot's name, goal, steering, model and effort as bot_save does, every refusal at its
// field; it holds no start check, so an empty goal passes.
func ValidateBotFields(name, goal, steering, model, effort string) []rule.FieldError {
	return botFieldErrors(name, goal, steering, model, effort, false)
}

func botFieldErrors(name, goal, steering, model, effort string, start bool) []rule.FieldError {
	var bad []rule.FieldError
	refuse := func(field string, err error) {
		kind := rule.KindOther
		if errors.Is(err, errRenameTooLong) || errors.Is(err, errBotTextLong) {
			kind = rule.KindOverBound
		}
		bad = append(bad, rule.FieldError{Field: field, Error: err.Error(), Kind: kind})
	}
	if _, err := userChatName(name); err != nil {
		refuse("name", err)
	}
	if err := botText(goal, marotte.MaxBotGoalBytes); err != nil {
		refuse("goal", err)
	} else if start && strings.TrimSpace(goal) == "" {
		refuse("goal", errBotNoGoal)
	}
	if err := botText(steering, marotte.MaxBotSteeringBytes); err != nil {
		refuse("steering", err)
	}
	if !ids.ValidIdent(model) {
		refuse("model", ErrInvalidPayload)
	}
	if e := marotte.EffortLevel(effort); e != "" && e != marotte.SwitchEffortOff && !e.Valid() {
		refuse("effort", ErrInvalidPayload)
	}
	return bad
}

// validBotSave trims and checks p, naming every field it refuses.
func validBotSave(p *marotte.BotSaveCommand) (botSave, []fieldError) {
	errs := botFieldErrors(p.Name, p.Goal, p.Steering, p.Model, p.Effort, p.Start)
	bad := make([]fieldError, 0, len(errs))
	for _, e := range errs {
		bad = append(bad, fieldError{Field: e.Field, Error: e.Error})
	}
	name, _ := userChatName(p.Name) // its error is botFieldErrors' name refusal
	return botSave{
		rules:      decodeRulesSave(p),
		supervised: p.Supervised, name: name, goal: p.Goal, steering: p.Steering, model: p.Model,
		effort: marotte.EffortLevel(p.Effort), base: p.BaseVersion, memory: p.Memory, start: p.Start,
	}, bad
}

var (
	errBotNoGoal    = errors.New("a goal is needed to create the Bot")
	errBotTextLong  = errors.New("this text is too long")
	errBotTextRunes = errors.New("this text holds a character it cannot keep")
)

// botText refuses text past limit bytes or holding a control character other than a newline or tab. The JSON decode
// already replaced any invalid UTF-8.
func botText(text string, limit int) error {
	if len(text) > limit {
		return errBotTextLong
	}
	for _, r := range text {
		if unicode.IsControl(r) && r != '\n' && r != '\t' {
			return errBotTextRunes
		}
	}
	return nil
}

// pickBotModel hands the save's model and effort to the model pill's switch when they differ from the Bot's view;
// an empty one keeps the view's. The switch decides what the pick changes, and the view's diff counts it.
func pickBotModel(ctx context.Context, models modelSwitcher, chatID marotte.ChatID, read *marotte.BotView, s *botSave) error {
	model := cmp.Or(s.model, read.Model)
	if model == read.Model && (s.effort == "" || string(s.effort) == read.Effort) {
		return nil
	}
	return models.SwitchModel(ctx, chatID, marotte.SwitchModelCommand{Model: model, Effort: s.effort})
}

// refusedChoice answers a refused model pick or supervised switch. A supervised refusal after a switch that changed
// the record answers 502 bot_supervised naming the field.
func refusedChoice(
	ctx context.Context, chats chatStore, chatID marotte.ChatID, read *marotte.BotView, err error, supervised bool,
) error {
	w, wErr := writeBotSave(ctx, chats, chatID, read, nil)
	switch {
	case wErr != nil:
		return wErr
	case !supervised || len(w.changes) == 0:
		return err
	}
	code, _, _ := StatusOf(err)
	return statusErrorFields(cmp.Or(code, http.StatusInternalServerError), reasonSupervised,
		[]fieldError{{Field: "supervised", Error: rpcerr.Text(err)}}, errSupervised)
}

// The BotView fields a save can change, as botChanges names them.
const (
	fieldName       = "name"
	fieldGoal       = "goal"
	fieldSteering   = "steering"
	fieldMemory     = "memory"
	fieldStarted    = "started"
	fieldModel      = "model"
	fieldEffort     = "effort"
	fieldSupervised = "supervised"
	fieldRules      = "rules"
)

// botChanges names each field where two views of one Bot differ.
type botChanges []string

func diffBotViews(was, now *marotte.BotView) botChanges {
	var out botChanges
	for _, d := range []struct {
		field  string
		differ bool
	}{
		{fieldName, was.Name != now.Name},
		{fieldGoal, was.Goal != now.Goal},
		{fieldSteering, was.Steering != now.Steering},
		{fieldMemory, was.Memory != now.Memory},
		{fieldStarted, was.Started != now.Started},
		{fieldModel, was.Model != now.Model},
		{fieldEffort, was.Effort != now.Effort},
		{fieldSupervised, was.Supervised != now.Supervised},
		{fieldRules, was.Rules != now.Rules},
	} {
		if d.differ {
			out = append(out, d.field)
		}
	}
	return out
}

func (c botChanges) has(fields ...string) bool {
	return slices.ContainsFunc(fields, func(f string) bool { return slices.Contains(c, f) })
}

// botWrite is what writeBotSave wrote.
type botWrite struct {
	rec     *marotte.Chat
	chain   []string
	changes botChanges
	header  marotte.ChatHeader
	version int
	// rulesWritten says the write changed a rule's spec or status, which the rule engine reads again.
	rulesWritten bool
}

// writeBotSave writes s onto chatID's Bot block as a user command write that moves spec_version, nil writing
// nothing, and answers the record with its changes against read, which count what the save's switches already
// landed. It refuses a record that stopped being a Bot.
func writeBotSave(
	ctx context.Context, chats chatStore, chatID marotte.ChatID, read *marotte.BotView, s *botSave,
) (botWrite, error) {
	var w botWrite
	var refused error
	write := marotte.BotWriter(func(c *marotte.Chat, _ bool) bool {
		return s != nil && putBotSave(c, s, &w)
	})
	if _, err := chats.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
		if !exists || c.Bot == nil {
			refused = StatusErrorReason(http.StatusConflict, reasonBotNotFound, errBotNotFound)
			return false
		}
		wrote := write(c, exists)
		now := c.BotView()
		w.changes = diffBotViews(read, &now)
		if s != nil {
			b := *c.Bot
			if s.sign(&b, read.Started, w.changes, time.Now().UnixMilli()) {
				c.Bot, wrote = &b, true
			}
		}
		w.version = c.Bot.SpecVersion
		w.chain = c.SessionChain()
		rec := *c
		w.rec = &rec
		w.header = c.Header()
		return wrote
	}); err != nil {
		return w, StatusError(http.StatusInternalServerError, err)
	}
	return w, refused
}

// putBotSave writes s onto c's Bot block and reports whether it changed it, setting w.rulesWritten when it wrote a
// rule.
func putBotSave(c *marotte.Chat, s *botSave, w *botWrite) bool {
	was := *c.Bot
	b := was
	named := c.SetUserName(s.name)
	b.Goal, b.Memory, b.Steering = s.goal, s.memory, s.steering
	narrowed := s.profile != "" && c.SecurityProfile != s.profile
	if narrowed {
		c.SecurityProfile = s.profile
	}
	now := time.Now()
	if s.start && b.StartedAt == 0 {
		b.StartedAt = now.UnixMilli()
	}
	switch {
	case s.rules != nil:
		applyRules(&b, &was, s.plan, now)
		w.rulesWritten = true
	case !rulesArmed(&was) && rulesArmed(&b):
		w.rulesWritten = armBot(&b, now)
	}
	c.Bot = &b
	return named || narrowed || w.rulesWritten || b.Goal != was.Goal || b.Memory != was.Memory || b.Steering != was.Steering ||
		b.StartedAt != was.StartedAt
}

// startBot makes a just-started Bot's memory file and sends its kickoff, answering the kickoff's refusal as text (a
// close that took the Bot's tab first refuses it, Membership.BeginMessage), or "" once sent. The Bot stays started
// either way. maker is the agent that started it, nil for a person.
func startBot(ctx context.Context, roles *botRoles, chatID marotte.ChatID, w *botWrite, maker *botMaker) string {
	rec := w.rec
	if rec.Bot.Memory {
		if err := bot.EnsureMemory(rec, roles.paths); err != nil {
			slog.Warn("bots: a started Bot's memory file could not be made; its first open tries again",
				"chat_id", chatID, keyError, err)
		}
	}
	var from *marotte.Caller
	if maker != nil {
		from = &marotte.Caller{Label: truncateRunes("an agent in "+maker.Name, maxCallerLabelRunes)}
	}
	err := roles.kickoff(ctx, chatID, &marotte.PromptCommand{
		Text: botKickoffText, MessageID: "m-" + ids.NewMessageID(), DisplayText: "Started " + rec.Name, Caller: from,
	})
	if err != nil {
		slog.Warn("bots: a started Bot's first message was not sent", "chat_id", chatID, keyError, err)
		return rpcerr.Text(err)
	}
	slog.Info("bots: Bot started", "chat_id", chatID)
	return ""
}

// The keys of bot_set_paused's answer.
const (
	keyTurnStopped    = "turn_stopped"
	keyRunsStopped    = "runs_stopped"
	keyRunsResumed    = "runs_resumed"
	keyRunsNotResumed = "runs_not_resumed"
	keyContinueError  = "continue_error"
)

// cmdBotSetPaused pauses or resumes a started Bot, one press at a time per Bot. A pause drops what its rules hold
// waiting but a Run now press, then holds what outside senders send it, stops its live turn unless that turn waits on
// the user's answer, and pauses each run it launched that waits on no one, recording each stop on pause_hold as it
// lands. A resume resumes the runs pause_hold names and sends the carry-on prompt when the pause stopped a turn while
// the Bot is still paused, then arms the rules afresh and clears pause_hold in one write, and only then releases the
// held messages, which go after the carry-on. A closed Bot keeps closed_at, arms nothing and gets no carry-on, and the
// state a Bot already holds writes nothing and answers zero counts.
func cmdBotSetPaused(ctx context.Context, roles *botRoles, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	var p marotte.BotSetPausedCommand
	if err := json.Unmarshal(cmd.Payload, &p); err != nil {
		return nil, StatusError(http.StatusBadRequest, ErrInvalidPayload)
	}
	if roles.pauses != nil {
		unlock, err := lockSessionChange(ctx, roles.pauses, cmd.ChatID)
		if err != nil {
			return nil, err
		}
		defer unlock()
	}
	if !p.Paused {
		out, err := resumeBot(ctx, roles, cmd.ChatID)
		if err != nil {
			return nil, err
		}
		return responseWith(out), nil
	}
	changed, err := flipBotPaused(ctx, roles.chats, cmd.ChatID, true)
	if err != nil {
		return nil, err
	}
	if !changed {
		return responseWith(map[string]any{keyTurnStopped: false, keyRunsStopped: 0}), nil
	}
	slog.Info("bots: Bot paused", "chat_id", cmd.ChatID)
	reindex(roles.rules, cmd.ChatID)
	return responseWith(pauseBot(ctx, roles, cmd.ChatID)), nil
}

// flipBotPaused writes paused onto a started Bot in one record write, reporting whether it changed the record: a
// pause disarms its rules and starts an empty pause_hold, a resume arms them and clears pause_hold.
func flipBotPaused(ctx context.Context, chats chatStore, chatID marotte.ChatID, paused bool) (bool, error) {
	changed := false
	var refused error
	if _, err := chats.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
		if refused = startedBotRefusal(c, exists); refused != nil || c.Bot.Paused == paused {
			return false
		}
		b := *c.Bot
		b.Paused = paused
		if paused {
			disarmBot(&b, true)
			b.PauseHold = &marotte.BotPauseHold{}
		} else {
			armBot(&b, time.Now())
			b.PauseHold = nil
		}
		c.Bot = &b
		changed = true
		return true
	}); err != nil {
		return false, StatusError(http.StatusInternalServerError, err)
	}
	return changed, refused
}

// pauseBot stops what a just-paused Bot is doing and answers what it stopped. The hold goes first, so nothing an
// outside sender sends while the turn and the runs stop starts another turn.
func pauseBot(ctx context.Context, roles *botRoles, chatID marotte.ChatID) map[string]any {
	if roles.runq != nil {
		roles.runq.HoldInjected(chatID, true)
	}
	turn := stopBotTurn(ctx, roles, chatID)
	if turn {
		notePauseHold(ctx, roles.chats, chatID, func(h *marotte.BotPauseHold) {
			if h.CarryOn == "" {
				h.CarryOn = "m-" + ids.NewMessageID()
			}
		})
	}
	runs := 0
	if roles.runs != nil {
		seen := map[string]bool{}
		runs = holdBotRuns(ctx, roles, chatID, seen)
		// A turn the stop had not yet ended may have launched a run since the first read.
		runs += holdBotRuns(ctx, roles, chatID, seen)
	}
	return map[string]any{keyTurnStopped: turn, keyRunsStopped: runs}
}

// stopBotTurn stops a paused Bot's live turn unless it waits on the user's answer, reporting whether it stopped one.
// No lock spans the ask read and the stop, so a question the turn asks between them is cancelled with the turn.
func stopBotTurn(ctx context.Context, roles *botRoles, chatID marotte.ChatID) bool {
	if roles.stopTurn == nil || (roles.asks != nil && roles.asks.HasPendingAsk(chatID, ScopeChatSession)) {
		return false
	}
	stopped, err := roles.stopTurn(ctx, chatID)
	if err != nil {
		slog.Warn("bots: a paused Bot's turn was not stopped", "chat_id", chatID, keyError, err)
		return false
	}
	return stopped
}

// holdBotRuns pauses each run chatID launched that seen does not hold yet, marking each in seen, records each run it
// paused on pause_hold, and answers how many it paused and recorded; a run whose record failed is resumed back.
func holdBotRuns(ctx context.Context, roles *botRoles, chatID marotte.ChatID, seen map[string]bool) int {
	n := 0
	for _, id := range roles.runs.LaunchedRuns(chatID) {
		if seen[id] {
			continue
		}
		seen[id] = true
		held, err := roles.runs.HoldRun(ctx, id)
		if err != nil {
			slog.Warn("bots: a paused Bot's run was not paused", "chat_id", chatID, "workflow_id", id, keyError, err)
			continue
		}
		if !held {
			continue
		}
		if notePauseHold(ctx, roles.chats, chatID, func(h *marotte.BotPauseHold) { h.Runs = append(h.Runs, id) }) {
			n++
			continue
		}
		// Resume Bot resumes only what pause_hold names, so an unrecorded pause would outlive it.
		if _, err := roles.runs.ResumeHeldRun(ctx, id); err != nil {
			slog.Warn("bots: a paused Bot's unrecorded run stays paused", "chat_id", chatID, "workflow_id", id, keyError, err)
		}
	}
	return n
}

// notePauseHold applies note to a paused Bot's pause_hold as a fresh value, in its own record write, reporting whether
// the write landed.
func notePauseHold(ctx context.Context, chats chatStore, chatID marotte.ChatID, note func(h *marotte.BotPauseHold)) bool {
	wrote := false
	if _, err := chats.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
		if !exists || c.Bot == nil || !c.Bot.Paused {
			return false
		}
		var h marotte.BotPauseHold
		if c.Bot.PauseHold != nil {
			h = marotte.BotPauseHold{CarryOn: c.Bot.PauseHold.CarryOn, Runs: slices.Clone(c.Bot.PauseHold.Runs)}
		}
		note(&h)
		b := *c.Bot
		b.PauseHold = &h
		c.Bot = &b
		wrote = true
		return true
	}); err != nil {
		slog.Warn("bots: what a Bot's pause stopped was not recorded", "chat_id", chatID, keyError, err)
		return false
	}
	return wrote
}

// resumeBot continues what a paused Bot's pause stopped and answers how it went: the runs it resumed, those whose
// resume failed, and a carry-on prompt's refusal. The Bot stays paused, pause_hold with it, until the runs and the
// carry-on went, so a restart or a failed write before the flip leaves a Resume Bot press that finishes the rest;
// the carry-on goes under pause_hold's id and is not sent again once the log holds it.
func resumeBot(ctx context.Context, roles *botRoles, chatID marotte.ChatID) (map[string]any, error) {
	c, err := readStartedBot(ctx, roles.chats, chatID)
	if err != nil {
		return nil, err
	}
	if !c.Bot.Paused {
		return map[string]any{keyRunsResumed: 0, keyRunsNotResumed: 0}, nil
	}
	var hold marotte.BotPauseHold
	if c.Bot.PauseHold != nil {
		hold = *c.Bot.PauseHold
	}
	resumed, notResumed := resumeBotRuns(ctx, roles.runs, chatID, hold.Runs)
	out := map[string]any{keyRunsResumed: resumed, keyRunsNotResumed: notResumed}
	if hold.CarryOn != "" && c.Bot.ClosedAt == 0 {
		if cErr := sendCarryOn(ctx, roles, chatID, hold.CarryOn, c.Name); cErr != nil {
			slog.Warn("bots: a resumed Bot's carry-on message was not sent", "chat_id", chatID, keyError, cErr)
			out[keyContinueError] = rpcerr.Text(cErr)
		}
	}
	changed, err := flipBotPaused(ctx, roles.chats, chatID, false)
	if err != nil {
		return nil, err
	}
	if !changed {
		return out, nil
	}
	slog.Info("bots: Bot resumed", "chat_id", chatID)
	reindex(roles.rules, chatID)
	if roles.runq != nil {
		roles.runq.HoldInjected(chatID, false)
	}
	return out, nil
}

// sendCarryOn sends Resume Bot's carry-on prompt under id unless the log already holds it.
func sendCarryOn(ctx context.Context, roles *botRoles, chatID marotte.ChatID, id, name string) error {
	if r, err := roles.chats.PromptReceipt(ctx, chatID, id); err == nil && r.Opened {
		return nil
	}
	return roles.kickoff(ctx, chatID, &marotte.PromptCommand{Text: botResumeText, MessageID: id, DisplayText: "Resumed " + name})
}

// resumeBotRuns resumes each of a Bot's runs its pause paused, counting those it resumed and those whose resume
// failed; a run with nothing to resume is neither.
func resumeBotRuns(ctx context.Context, runs botRunHold, chatID marotte.ChatID, held []string) (resumed, failed int) {
	if runs == nil {
		return 0, 0
	}
	for _, id := range held {
		ok, err := runs.ResumeHeldRun(ctx, id)
		switch {
		case err != nil:
			failed++
			slog.Warn("bots: a resumed Bot's run was not resumed", "chat_id", chatID, "workflow_id", id, keyError, err)
		case ok:
			resumed++
		}
	}
	return resumed, failed
}

// cmdBotClearMemory rewrites a started Bot's memory file to its starting text; 404 memory_off while memory is off.
func cmdBotClearMemory(ctx context.Context, roles *botRoles, cmd *marotte.ClientCommand) (any, error) {
	if err := requireChatID(cmd); err != nil {
		return nil, err
	}
	c, err := readStartedBot(ctx, roles.chats, cmd.ChatID)
	if err != nil {
		return nil, err
	}
	if !c.Bot.Memory {
		return nil, StatusErrorReason(http.StatusNotFound, reasonMemoryOff, errMemoryOff)
	}
	if err := bot.ClearMemory(c, roles.paths); err != nil {
		slog.Warn("bots: a Bot's memory file could not be cleared", "chat_id", cmd.ChatID, keyError, err)
		return nil, StatusError(http.StatusInternalServerError, err)
	}
	slog.Info("bots: Bot memory cleared", "chat_id", cmd.ChatID)
	return responseWith(nil), nil
}
