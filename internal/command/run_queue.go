package command

// The chat's run order as the commands drive it. The agent's runList owns the order: every send, queued row,
// compaction, revert and summary is an entry on it, and only its taker starts one. The commands place entries and
// launch the turn-kind ones the taker hands over (Dispatcher.LaunchEntry).

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

// Submission is one sent message for the chat's run order (runQueue.Submit).
type Submission struct {
	Origin marotte.RunEntryOrigin
	// Mode is what the send does beside a steerable turn; empty takes the interrupt_mode setting.
	Mode marotte.InterruptMode
	Row  marotte.QueuedPrompt
	// AdmitWait is how long a held close of the chat is waited out before ErrSubmitStarting; zero is the queue's
	// admission wait.
	AdmitWait time.Duration
	Kind      marotte.SendKind
	// NoSteer rules steering out: the send is only ever a turn of its own.
	NoSteer bool
	// PromptOnly is text only a prompt carries (PromptCommand.PromptOnly).
	PromptOnly bool
	// Wait: the caller waits for its send's first outcome, its own take's turn open or kiro-cli holding its steer (a
	// prompt POST, a tangent delivery).
	Wait bool
	// Composer: a page's POST, which owes the composer settle once (settleComposerOnPrompt).
	Composer bool
	// Claim: Row.ID is the sender's, naming one submission. Another submission under it is refused ErrSubmitIDInUse.
	Claim bool
	// Awaited opens the turn with TurnOpen.Awaited (a tangent delivery's receipt hold).
	Awaited bool
	// Retry marks a prompt whose turn, ending clean on the wire with nothing emitted, is re-sent once.
	Retry bool
	// SteerOnly places the send only as a steer into the running turn, else refuses it ErrSubmitNoSteer.
	SteerOnly bool
}

// SubmitAs is where a submitted message went.
type SubmitAs string

// A submission started its turn, was steered into the running one, or waits on the list.
const (
	SubmitStarted SubmitAs = "started"
	SubmitSteered SubmitAs = "steered"
	SubmitQueued  SubmitAs = "queued"
)

// SubmitAnswer is Submit's answer. Settle says the caller owes the composer settle before it answers. MessageID, set
// for a notify-door send only, is the run entry that holds its text: its own, or its caller's earlier one.
type SubmitAnswer struct {
	As        SubmitAs
	TurnID    string
	MessageID string
	Run       marotte.RunView
	Settle    bool
}

// Submit's refusals, which the caller answers as HTTP.
var (
	// ErrSubmitNoTurn refuses a queue_prompt with nothing live or waiting to queue behind.
	ErrSubmitNoTurn = errors.New("nothing is running to queue behind, so send this as a prompt instead")
	// ErrSubmitNoSteer refuses a steer-only send the running turn would not take as a steer.
	ErrSubmitNoSteer = errors.New("nothing is running to steer, so send this as a prompt instead")
	// ErrSubmitTooBig refuses a row past the draft cap behind a running turn.
	ErrSubmitTooBig = errors.New("a message queued behind a running turn is capped at the draft size")
	// ErrSubmitPromptOnly refuses prompt-only text that would be steered.
	ErrSubmitPromptOnly = errors.New("a steer cannot carry this message; send it once the turn ends, or queue it")
	// errSubmitFull refuses a row past the queue's row count or encoded size.
	errSubmitFull = errors.New("this chat already holds the most follow-ups it can queue; wait for one to send, then try again")
	// ErrSubmitIDInUse refuses a Claim whose id the list or the chat's log holds as another submission.
	ErrSubmitIDInUse = errors.New("this message id was already sent with other words or by another sender")
	// ErrSubmitResent refuses the user's send of the words a handed-back resend already took from the message box.
	ErrSubmitResent = errors.New("this message was already sent again once the sign-in came back")
	// ErrSubmitNotSaved refuses a submission that would wait on a list the chat's record did not take.
	ErrSubmitNotSaved = errors.New("marotte could not save this message, so it was not sent; the log has the details")
	// ErrSubmitStarting refuses a submission whose life a held close kept from starting within its AdmitWait.
	ErrSubmitStarting = errors.New("the chat is closing or starting; try again in a moment")
	// ErrTakeWithdrawn refuses a launch's turn open: a stop withdrew the take before it opened.
	ErrTakeWithdrawn = errors.New("the queued message was stopped before its turn opened")
	// ErrRuleEventWithdrawn refuses a rule's queued row whose event is no longer due (ruleEventDue).
	ErrRuleEventWithdrawn = errors.New("this Bot's automatic prompt was withdrawn before its turn opened")
	// ErrRowSending refuses an unqueue of a row whose turn is starting or running.
	ErrRowSending = errors.New("this follow-up is already being sent")
	// ErrCompactionStarted refuses an unqueue of the reader's compaction once it was taken: it runs to its end.
	ErrCompactionStarted = errors.New("the compaction already started")
	// ErrRowInKAS answers an unqueue of a row kiro-cli holds as a steer, which only a clear of its buffer removes.
	ErrRowInKAS = errors.New("kiro-cli holds this message as a steer")
	// ErrRowHeld refuses a send-now of a row no turn end sends.
	ErrRowHeld = errors.New("this follow-up was queued before the server restarted; edit it to send it")
)

// IdleKind is a take that runs now or not at all (runQueue.TakeIdle).
type IdleKind uint8

const (
	// IdleRevert is a rewind's checkpoint revert.
	IdleRevert IdleKind = iota
	// IdleSummary is a tangent merge's summary turn.
	IdleSummary
)

// StopArm is how a stop of a run entry is carried out.
type StopArm uint8

const (
	// StopNothing is a target naming nothing a stop may stop.
	StopNothing StopArm = iota
	// StopCancel is a running turn or kiro-cli's run: one session/cancel, then the grace (ArmStopGrace).
	StopCancel
	// StopQuiet is a take whose prompt was never written: withdrawn or kept unsent, with no session/cancel.
	StopQuiet
	// StopSession is StopCancel with no turn running: kiro-cli may still be at something the run order does not know.
	StopSession
)

// RunStop is one stop the run order applied (runQueue.Stop, runQueue.SendNow).
type RunStop struct {
	// Stop is the stop's send hold and captures; nil for StopNothing. The caller releases it.
	Stop *TurnStop
	Arm  StopArm
}

// EntryLaunch is one taken run entry whose turn the launcher opens on Res, which it owns from here. Claim is the
// composer settle's one-shot claim for a page's POST, nil for every other launch.
type EntryLaunch struct {
	Claim    func() bool
	Row      marotte.QueuedPrompt
	Kind     marotte.RunEntryKind
	Replaces string
	// Resends are the dock keys of the steers whose words Row carries, back from kiro-cli unread.
	Resends []string
	Res     Reservation
	// Fence is the take's: a re-fence since (a shutdown, a teardown) refuses the open with ErrTurnSuperseded.
	Fence   TurnFence
	Awaited bool
}

// runQueue is the chat's run order: the agent's runList and its glue.
type runQueue interface {
	// Submit places a sent message: steered into the running turn or taken now (a waiting caller is answered once
	// kiro-cli holds the steer or the turn opens, up to the queue's admission wait, then queued) or queued. A send bound for the
	// running turn past kiro-cli's steer budget is refused ErrSteerFull. A held close is waited out up to s.AdmitWait.
	// stamp is where the send's intent began.
	Submit(ctx context.Context, chatID marotte.ChatID, stamp uint64, s *Submission) (SubmitAnswer, error)
	// TakeIdle takes the chat for a revert or a summary, which run now or not at all: IdleTurnOpen while a turn runs,
	// IdleHeld past the queue's admission wait, IdleClosed after a close committed since stamp, IdleChatGone for a
	// deleted chat.
	TakeIdle(ctx context.Context, chatID marotte.ChatID, kind IdleKind, stamp uint64) (IdleAdmission, Reservation, string)
	// SummaryLaunched reports a granted summary's open (its turn id), or its refusal before the open, for the take res
	// names.
	SummaryLaunched(chatID marotte.ChatID, entryID string, res Reservation, turnID string, err error)
	// SendNow moves the row to the front and stops the turn stop names while it is the lone live turn (hasStop false
	// names RunView.Cancel's target). stamp is where the press's intent began: a close since refuses it.
	SendNow(ctx context.Context, chatID marotte.ChatID, stamp uint64, id, stop string, hasStop bool) (RunStop, error)
	// ClearNext undoes a send-now whose stop was not delivered.
	ClearNext(chatID marotte.ChatID, id string)
	// Unqueue removes a waiting row or compaction; a row whose turn starts or runs (except a throttle continue not yet
	// opened, which is withdrawn), or whose steer is being sent, answers ErrRowSending, a compaction taken
	// ErrCompactionStarted, a steer kiro-cli holds ErrRowInKAS, an unknown id nil.
	Unqueue(ctx context.Context, chatID marotte.ChatID, id string) error
	// Resume lets the rows a stop paused go in order, and a row sent from now on joins the queue unpaused. stamp is
	// where the press's intent began: a close since refuses it.
	Resume(ctx context.Context, chatID marotte.ChatID, stamp uint64) error
	// Stop stops the live entry target names, or RunView.Cancel's with target "".
	Stop(ctx context.Context, chatID marotte.ChatID, target string) RunStop
	// StopUndone restores what a stop whose session/cancel was not delivered marked.
	StopUndone(chatID marotte.ChatID, stop *TurnStop)
	// HoldInjected on holds every message an outside sender sends the chat (the notify door, a run-attention wake, an
	// API caller), and those already waiting, as held rows; off sends them in order behind what waits. A rule's
	// prompt and the user's own send are never held.
	HoldInjected(chatID marotte.ChatID, on bool)
	// RunView is the chat's run order as the header draws it.
	RunView(ctx context.Context, chatID marotte.ChatID) marotte.RunView
	draftWatcher
}

// LaunchEntry opens the turn of a taken run entry on its reservation and answers the opened turn's id, or the
// refusal before the open (the reservation is then released). A retry runs its whole turn before it returns.
func (d *Dispatcher) LaunchEntry(ctx context.Context, chatID marotte.ChatID, l *EntryLaunch) (string, error) {
	if d == nil || d.prompts == nil {
		return "", errLaunchUnreserved
	}
	return launchEntry(ctx, d.prompts, chatID, l)
}

// SteerEntry routes a run-list entry the chat's list offered into its running turn and sends it, under the chat's
// steer lock. A refusal class answers that nothing was sent; kiro-cli's answer is the record's to report. accepted
// is kiro-cli's queued reply to the send carrying the entry: false for no send, a drop, a hook's block or a failed
// call.
func (d *Dispatcher) SteerEntry(ctx context.Context, chatID marotte.ChatID, s *EntrySteer) (refuse string, accepted bool) {
	if d == nil || d.prompts == nil {
		return SteerRefuseNoTurn, false
	}
	return steerEntry(ctx, d.prompts, chatID, s)
}

func steerEntry(ctx context.Context, roles *promptRoles, chatID marotte.ChatID, s *EntrySteer) (refuse string, accepted bool) {
	unlock, err := roles.queue.LockSteerOps(ctx, chatID)
	if err != nil {
		return SteerRefuseNoTurn, false
	}
	defer unlock()
	t := roles.steerTarget(chatID)
	sends, refuse := t.Queue.RouteEntry(chatID, s, steerHolder(roles, chatID))
	if refuse != "" {
		return refuse, false
	}
	key := marotte.SteerIDFor(s.Entry)
	_ = issueSteers(ctx, t, sends, "", func(snd SteerSend, outcome SteerOutcome) {
		t.Queue.SteerSent(t.Key, snd, outcome)
		if outcome == SteerHeld && carries(snd, key) {
			accepted = true
			slog.Info("queued message steered", "chat_id", chatID, "message_id", s.Entry)
		}
	})
	return "", accepted
}

func launchEntry(ctx context.Context, roles *promptRoles, chatID marotte.ChatID, l *EntryLaunch) (string, error) {
	switch l.Kind {
	case marotte.RunKindRetry:
		return launchRetry(ctx, roles, chatID, l)
	case marotte.RunKindRow:
		return launchQueuedRow(ctx, roles, l)
	case marotte.RunKindTurn, marotte.RunKindRevert, marotte.RunKindCompaction:
	}
	roles.admission.ReleaseTurnReservation(l.Res)
	return "", errLaunchUnreserved
}

// launchQueuedRow opens row's turn on the take's reservation, which it owns from here (launchPrompt), with the
// options its submission carried. A rule's row whose event is no longer due opens nothing.
func launchQueuedRow(ctx context.Context, roles *promptRoles, l *EntryLaunch) (string, error) {
	row := &l.Row
	if err := ruleEventDue(ctx, roles.chats, l.Res.Chat, row.Caller); err != nil {
		roles.admission.ReleaseTurnReservation(l.Res)
		logLaunchRefused(l.Res.Chat, row.ID, err)
		return "", err
	}
	p := &marotte.PromptCommand{
		Text: row.Text, MessageID: row.ID, DisplayText: row.Label, Attachments: row.Attachments, Caller: row.Caller,
		Model: row.Model, Typed: row.Typed, Parts: row.Parts,
	}
	turnID, err := startPrompt(ctx, roles, l.Res.Chat, p, &launch{
		res: l.Res, fence: l.Fence, awaited: l.Awaited, claimComposer: l.Claim, resends: l.Resends,
	})
	if err != nil {
		logLaunchRefused(l.Res.Chat, row.ID, err)
		return "", err
	}
	slog.Info("queued prompt dispatched", "chat_id", l.Res.Chat, "message_id", row.ID)
	return turnID, nil
}

// ruleEventDue answers ErrRuleEventWithdrawn for a row a rule's event sent unless that event is still in its rule's
// queue, its rule is on and its Bot is not paused, a Run now press excepted from the last two.
func ruleEventDue(ctx context.Context, chats chatStore, chatID marotte.ChatID, from *marotte.Caller) error {
	if from == nil || from.Kind != marotte.CallerKindRule || from.Event == "" {
		return nil
	}
	c, found, err := chats.Lookup(ctx, chatID)
	if err != nil {
		return err
	}
	if !found || c.Bot == nil {
		return ErrRuleEventWithdrawn
	}
	i := slices.IndexFunc(c.Bot.Rules, func(r rule.Rule) bool { return r.ID == from.Rule })
	if i < 0 {
		return ErrRuleEventWithdrawn
	}
	q := c.Bot.Rules[i].Status.Queue
	j := slices.IndexFunc(q, func(ev rule.QueuedEvent) bool { return ev.EventID == from.Event })
	if j < 0 || ((c.Bot.Paused || !c.Bot.Rules[i].Spec.Enabled) && q[j].Trigger != "") {
		return ErrRuleEventWithdrawn
	}
	return nil
}

// retryDue answers ErrRuleEventWithdrawn for the retry of a prompt a rule's event sent once its Bot is paused, a
// Run now press excepted. It reads the event id, not the rule's queue: the event left the queue when its turn opened.
func retryDue(ctx context.Context, chats chatStore, chatID marotte.ChatID, from *marotte.Caller) error {
	if from == nil || from.Kind != marotte.CallerKindRule || from.Event == "" || rule.IsManualEvent(from.Event) {
		return nil
	}
	c, found, err := chats.Lookup(ctx, chatID)
	if err != nil {
		return err
	}
	if found && c.Bot != nil && c.Bot.Paused {
		return ErrRuleEventWithdrawn
	}
	return nil
}

// launchRetry re-sends a prompt whose turn produced nothing, once, as a turn of its own: on a recreated session, or on
// the same one when that session launched a live run. Its open names the empty turn (Replaces), so a stop pressed
// since refuses it.
func launchRetry(ctx context.Context, roles *promptRoles, chatID marotte.ChatID, l *EntryLaunch) (string, error) {
	defer roles.admission.ReleaseTurnReservation(l.Res)
	if err := retryDue(ctx, roles.chats, chatID, l.Row.Caller); err != nil {
		logLaunchRefused(chatID, l.Row.ID, err)
		return "", err
	}
	sb := roles.bridges.Bridge(chatID)
	if sb == nil {
		return "", marotte.ErrSessionClosed
	}
	p := &marotte.PromptCommand{
		Text: l.Row.Text, MessageID: l.Row.ID, DisplayText: l.Row.Label, Attachments: l.Row.Attachments,
		Caller: l.Row.Caller, Model: l.Row.Model, Typed: l.Row.Typed, Parts: l.Row.Parts,
	}
	params, _ := buildPromptParams(ctx, roles.workspace, sb, p, l.Replaces, historyInlineImages(ctx, roles.chats, chatID))
	slog.Warn("empty turn detected, refreshing its session", "chat_id", chatID)
	switch err := roles.bridges.RefreshForRetry(ctx, chatID, sb); {
	case err == nil:
		slog.Info("empty turn: session refreshed, retrying", "chat_id", chatID)
	case errors.Is(err, ErrSessionBusy):
		slog.Info("empty turn: its session still runs a background job or a workflow; retrying on it", "chat_id", chatID)
	case errors.Is(err, marotte.ErrChatClosedDuringCall):
		slog.Info("empty turn: the chat closed, not retrying", "chat_id", chatID)
		return "", err
	default:
		slog.Error("empty turn: the session refresh failed, so the turn is not retried", "chat_id", chatID, keyError, err)
		return "", err
	}
	return retryEmptyTurnPrompt(ctx, roles, l.Res, l.Replaces, p, params)
}

func logLaunchRefused(chatID marotte.ChatID, messageID string, err error) {
	switch {
	case errors.Is(err, ErrTakeWithdrawn):
		slog.Debug("a queued send was stopped before its turn opened", "chat_id", chatID, "message_id", messageID)
	case errors.Is(err, ErrRuleEventWithdrawn):
		slog.Info("a Bot's automatic prompt was withdrawn before its turn opened", "chat_id", chatID, "message_id", messageID)
	case errors.Is(err, marotte.ErrChatClosedDuringCall):
		slog.Debug("a queued send stood down: the chat closed", "chat_id", chatID, "message_id", messageID)
	default:
		slog.Warn("a queued send could not open its turn", "chat_id", chatID, "message_id", messageID, keyError, err)
	}
}
