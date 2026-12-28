package agent

// The reader's Compact is one compaction entry on the chat's run list per press, never retried: it runs at once at
// rest and at the turn's end mid-turn, and every send waits while it runs (marotte.RunKindCompaction). It settles
// from its own compaction's terminal compaction_update (run). kiro-cli compacts inside a turn by itself, at the
// threshold every chat door sends (chatSessionOpts).

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// compactCallBudget bounds one compaction call: a minute above KAS's 300 s cap on the summary's model call, since KAS
// loads the chat before that cap begins and answers a summary that used it after 306 to 310 s. Matching compaction
// hooks run to their own timeouts on top of the cap (kiro-cli hooks, "PreCompact").
const compactCallBudget = 360 * time.Second

// compactRefusedDetail is the toast for a bare {success: false} with no compaction_update: KAS refused the call before
// its summary started (admitCompaction), since a started summary always sends its terminal update.
const compactRefusedDetail = "The compaction did not start: the agent was busy, a message was still being saved, " +
	"or a compaction was already running."

// compactCallFailedDetail is the toast for a call that ended in an error; the error itself goes to the log only.
const compactCallFailedDetail = "The compaction did not run: the call to kiro-cli failed or timed out."

// compactLostDetail is the toast for a press whose compaction was heard starting and sent no terminal update before
// the call ended, so its outcome is unknown.
const compactLostDetail = "The compaction's outcome is unknown: kiro-cli did not say how it ended."

// compactCall is a chat's running press, on its chatLifecycle (compactPress) under lc.mu.
type compactCall struct {
	instructions string
	// id is the compaction the translator named this press's, and outcome its terminal status, "" for none heard.
	id      string
	outcome translate.CompactionOutcome
	// press is the press's number from translate.BeginPressCompaction, which its compaction's updates carry.
	press uint64
}

type compactPresses struct {
	turns *turnRegistry
	// bridgeOf is the chat's live entry, nil for none; the call is one lease on it.
	bridgeOf func(marotte.ChatID) *sharedBridge
	compact  func(context.Context, command.CompactBridge, string) (bool, uint64, error)
	// budget bounds one call, extended through an engine stall; folded waits until the frames before a reply's lane
	// position are folded.
	budget func(context.Context, time.Duration) (context.Context, context.CancelFunc)
	folded func(ctx context.Context, chatID marotte.ChatID, seq uint64) bool
	// setMark writes Chat.Compacting from the chat's life, which the header projects (ChatHeader.Compacting).
	setMark func(ctx context.Context, lc *chatLifecycle)
	toast   func(ctx context.Context, chatID marotte.ChatID, detail string)
	spawn   func(func()) bool
	// keep saves a press's words in the chat (keepCompactWords).
	keep func(ctx context.Context, chatID marotte.ChatID, words string) error
	// begin is translate.BeginPressCompaction, called right before a press's call: the press's own failure is shown
	// even inside an in-turn failure's streak, and the next compaction to start is named the press's, whatever turn
	// opens meanwhile, until the end it answers runs once the call returned. Wired once the translator exists.
	begin func(context.Context, marotte.ChatID) (press uint64, end func())
}

func newCompactPresses(bc *bridgeCoordinator) *compactPresses {
	return &compactPresses{
		turns: bc.turns,
		bridgeOf: func(chatID marotte.ChatID) *sharedBridge {
			if !bc.bridgeLive(chatID) {
				return nil
			}
			if sb := bc.bridgeFor(chatID); sb != nil && sb.hasSession() {
				return sb
			}
			return nil
		},
		compact: command.Compact,
		budget:  bc.engine.stallAware,
		folded:  bc.turns.awaitPosition,
		setMark: bc.setMark,
		toast: func(ctx context.Context, chatID marotte.ChatID, detail string) {
			bc.broadcast(ctx, marotte.NewEvent(marotte.EventError, chatID, marotte.ErrorPayload{
				Code: marotte.ErrCodeCompactionFailed, Message: detail,
			}))
		},
		spawn: bc.goUnlessDraining,
		keep:  bc.keepCompactWords,
	}
}

var errCompactNoSession = errors.New("agent: the chat has no live session to compact")

// errCompactWordsNotKept refuses a press whose words could not be saved, so the client gives them back.
var errCompactWordsNotKept = errors.New("your instructions could not be saved, so the compaction was not started")

var errCompactDuringRewind = errors.New("the chat is being rewound, so the compaction was not started")

var errCompactNothingYet = errors.New("the chat has no message to compact yet")

// request is the reader's press: it puts the chat's one compaction entry on its run list, which takes it at once
// when nothing is live, and answers without waiting for the call. The press's words are saved in the chat first; one
// another device's press overtakes meanwhile is refused with its words already there, which costs a second line.
func (p *compactPresses) request(
	ctx context.Context, chatID marotte.ChatID, instructions string,
) (command.CompactOutcome, error) {
	if p.bridgeOf(chatID) == nil {
		return command.CompactNoSession, nil
	}
	lc, err := p.turns.lifecycleAt(ctx, chatID, p.turns.gates.stamp())
	if err != nil {
		return command.CompactNoSession, err
	}
	if instructions != "" {
		lc.mu.Lock()
		out, refused := lc.compactRefusalLocked()
		rewinding := slices.ContainsFunc(lc.run.entries, func(e *runEntry) bool {
			return e.kind == marotte.RunKindRevert && e.live()
		})
		lc.mu.Unlock()
		switch {
		case refused:
			return out, nil
		case rewinding:
			// The rewind hides every line up to the chat's newest once kiro-cli answers, these words' among them.
			return command.CompactNoSession, errCompactDuringRewind
		}
		if err := p.keep(ctx, chatID, instructions); err != nil {
			return command.CompactNoSession, fmt.Errorf("%w: %w", errCompactWordsNotKept, err)
		}
	}
	lc.mu.Lock()
	if lc.ended {
		lc.mu.Unlock()
		return command.CompactNoSession, marotte.ErrChatClosedDuringCall
	}
	out := lc.pressCompactLocked(instructions)
	lc.mu.Unlock()
	// The header shows a press taken at once before it answers, so a reader who reloads keeps the running row.
	p.setMark(ctx, lc)
	return out, nil
}

// compactRefusalLocked is how a press is refused while a compaction runs or waits, false when it is not. Caller holds
// mu.
func (lc *chatLifecycle) compactRefusalLocked() (command.CompactOutcome, bool) {
	for _, e := range lc.run.entries {
		switch {
		case e.kind != marotte.RunKindCompaction:
		case e.live():
			return command.CompactRunning, true
		default:
			return command.CompactQueued, true
		}
	}
	if lc.summaryID != "" && lc.run.liveLen() == 0 {
		// KAS answers a press during its own summary with a bare {success: false} before that summary lands.
		return command.CompactRunning, true
	}
	return command.CompactStarted, false
}

// pressCompactLocked places the press at the front of the pending entries, so it runs before what waits. Caller holds
// mu.
func (lc *chatLifecycle) pressCompactLocked(instructions string) command.CompactOutcome {
	if out, refused := lc.compactRefusalLocked(); refused {
		return out
	}
	e := &runEntry{
		id: lc.run.mint(string(marotte.RunFromCompact) + "-"), kind: marotte.RunKindCompaction,
		origin: marotte.RunFromCompact, state: marotte.RunPending, compactValue: instructions,
	}
	lc.run.insert(lc.run.liveLen(), e)
	lc.advanceLocked()
	return command.CompactStarted
}

// start runs the taken compaction entry holding res, which its end gives back, with the press's instructions. Caller
// holds lc.mu.
func (p *compactPresses) start(lc *chatLifecycle, res command.Reservation, instructions string) {
	call := &compactCall{instructions: instructions}
	lc.compactPress = call
	if !p.spawn(func() { p.run(lc, call, res) }) {
		lc.compactPress = nil
		slog.Debug("compaction: not started, the server is shutting down", "chat_id", lc.chatID)
	}
}

// run makes the press's call on the chat's life and settles it from its own compaction, which the translator names: a
// failure's row and toast already went out (handleCompactionFailed), and a cancel is silent. A start heard with no
// terminal has an unknown outcome and says so, whatever the call answered; with neither, a failed call says so, and a
// refused one toasts its start refusal while an accepted one had no history to compact.
func (p *compactPresses) run(lc *chatLifecycle, call *compactCall, res command.Reservation) {
	p.setMark(lc.ctx, lc)
	accepted, err := false, errCompactNoSession
	if b := p.bridgeOf(lc.chatID); b != nil {
		press, end := p.begin(lc.ctx, lc.chatID)
		lc.mu.Lock()
		call.press = press
		lc.mu.Unlock()
		accepted, err = p.call(lc.ctx, lc.chatID, b, call.instructions)
		end()
	}
	// Told before the entry ends, so a reader who sees the entry gone has its toast too.
	lc.mu.Lock()
	started, outcome := call.id != "", call.outcome
	lc.mu.Unlock()
	attrs := []any{"chat_id", lc.chatID}
	switch {
	case errors.Is(err, marotte.ErrChatClosedDuringCall), lc.ctx.Err() != nil:
		slog.Debug("compaction stood down: the chat closed", append(attrs, "error", err)...)
	case outcome == translate.CompactionOutcomeCompleted:
		slog.Info("compaction completed", attrs...)
	case outcome == translate.CompactionOutcomeFailed:
		slog.Info("compaction failed: its row and toast went out", attrs...)
	case outcome == translate.CompactionOutcomeCancelled:
		slog.Debug("compaction cancelled", attrs...)
	case started:
		slog.Warn("compaction outcome unknown: kiro-cli sent no terminal update", append(attrs, "error", err)...)
		p.toast(lc.ctx, lc.chatID, compactLostDetail)
	case err != nil:
		slog.Warn("compaction did not run", append(attrs, "reason", err.Error())...)
		p.toast(lc.ctx, lc.chatID, compactCallFailedDetail)
	case !accepted:
		slog.Warn("compaction did not start", append(attrs, "reason", "refused: kiro-cli answered success false")...)
		p.toast(lc.ctx, lc.chatID, compactRefusedDetail)
	default:
		slog.Info("compaction skipped: no history to compact", attrs...)
	}
	p.end(lc, call, res)
}

// end gives the entry's reservation back, which ends the entry and delivers what waited behind it, and rewrites the
// mark.
func (p *compactPresses) end(lc *chatLifecycle, call *compactCall, res command.Reservation) {
	lc.mu.Lock()
	if lc.compactPress == call {
		lc.compactPress = nil
		// The press's own compaction is over once its call returned, since KAS sends its terminal update ahead of the
		// reply. A lost terminal would otherwise hold the header on Compacting and answer every later press
		// CompactRunning; a compaction that started since (a wake turn's) keeps its mark.
		if call.id != "" && lc.summaryID == call.id {
			lc.summaryID = ""
		}
	}
	lc.mu.Unlock()
	p.turns.releaseReservation(res)
	p.setMark(lc.ctx, lc)
}

// setMark writes Chat.Compacting from lc's state as it stands under markMu: each change is followed by a setMark, so
// the last write holds the last state whatever order two writers ran in.
func (bc *bridgeCoordinator) setMark(ctx context.Context, lc *chatLifecycle) {
	lc.markMu.Lock()
	defer lc.markMu.Unlock()
	lc.mu.Lock()
	on := lc.compactPress != nil || lc.summaryID != ""
	lc.mu.Unlock()
	bc.markCompacting(ctx, lc.chatID, on)
}

// markCompacting writes Chat.Compacting detached: the clear runs once the chat's life ended the call too.
func (bc *bridgeCoordinator) markCompacting(ctx context.Context, chatID marotte.ChatID, on bool) {
	if _, err := bc.chatStore.Mutate(durable.Context(ctx), chatID, func(c *marotte.Chat, ok bool) bool {
		changed := ok && c.Compacting != on
		c.Compacting = on
		return changed
	}); err != nil {
		slog.Warn("compaction: the header's running mark was not written", "chat_id", chatID, "error", err)
	}
}

// ObserveCompactionCompleted hears kiro-cli's compaction land on chatID, which releases a resend a context limit owed.
func (bc *bridgeCoordinator) ObserveCompactionCompleted(chatID marotte.ChatID) {
	bc.releaseResend(chatID, resendCompact)
}

// ObserveCompactionRunning marks compaction id in the header until its outcome, and binds it to a running press that
// is named its own.
func (bc *bridgeCoordinator) ObserveCompactionRunning(ctx context.Context, chatID marotte.ChatID, id string, press uint64) {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		bc.markCompacting(ctx, chatID, true)
		return
	}
	lc.mu.Lock()
	lc.summaryID = id
	if call := lc.compactPress; call != nil && press != 0 && press == call.press {
		call.id = id
	}
	lc.mu.Unlock()
	bc.setMark(ctx, lc)
}

// ObserveCompactionEnded clears the summary mark on any compaction's outcome, whatever its id: KAS runs one compaction
// per session, and a forwarded sub-agent start (kirodotdev/Kiro#11899) must not hold the mark past the real one's
// outcome. The outcome of a compaction named the press's own is kept for its settle.
func (bc *bridgeCoordinator) ObserveCompactionEnded(
	ctx context.Context, chatID marotte.ChatID, id string, outcome translate.CompactionOutcome, press uint64,
) {
	if lc, ok := bc.turns.lookup(chatID); ok {
		lc.mu.Lock()
		if call := lc.compactPress; call != nil && press != 0 && press == call.press {
			call.id, call.outcome = id, outcome
		}
		lc.mu.Unlock()
	}
	bc.clearSummaryMark(ctx, chatID)
}

func (bc *bridgeCoordinator) clearSummaryMark(ctx context.Context, chatID marotte.ChatID) {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		bc.markCompacting(ctx, chatID, false)
		return
	}
	lc.mu.Lock()
	lc.summaryID = ""
	lc.mu.Unlock()
	bc.setMark(ctx, lc)
}

// closeSummaryMark ends kiro-cli's summary when its turn closed with no outcome: a set life flag is cleared, and
// otherwise a header still reading Compacting (a lost write) is cleared, through setMark when the chat has a life, so
// a running press keeps its mark.
func (bc *bridgeCoordinator) closeSummaryMark(ctx context.Context, chatID marotte.ChatID) {
	if lc, ok := bc.turns.lookup(chatID); ok {
		lc.mu.Lock()
		running := lc.summaryID != ""
		lc.mu.Unlock()
		if running {
			bc.clearSummaryMark(ctx, chatID)
			return
		}
	}
	if c, ok := recordOrSkip(ctx, bc.chatStore, chatID, "summary mark"); ok && c.Compacting {
		bc.clearSummaryMark(ctx, chatID)
	}
}

// call makes one compaction call. A call KAS answered waits for the frames before its reply, so the compaction's
// terminal update, which KAS queues ahead of the reply, is heard before the outcome is settled.
func (p *compactPresses) call(
	ctx context.Context, chatID marotte.ChatID, b *sharedBridge, instructions string,
) (bool, error) {
	callCtx, cancel := p.budget(ctx, compactCallBudget)
	defer cancel()
	var (
		accepted bool
		seq      uint64
	)
	err := b.use(callCtx, func(ctx context.Context, s engineSession) error {
		var cErr error
		accepted, seq, cErr = p.compact(ctx, s, instructions)
		return cErr
	})
	if err == nil && !p.folded(callCtx, chatID, seq) {
		slog.Warn("compaction: the frames before its reply never folded", "chat_id", chatID)
	}
	return accepted, err
}
