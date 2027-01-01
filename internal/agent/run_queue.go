package agent

// The glue between a chat's run list (run_list.go) and everything around it. Every operation runs in one lc.mu
// section, writes the list's projection to the chat record in that section (lifecycle, then store) and carries out
// the effects the list recorded: a take's launch, or a row's offer as a steer, on its own goroutine.

import (
	"cmp"
	"context"
	"errors"
	"log/slog"
	"maps"
	"math"
	"reflect"
	"slices"
	"sync"
	"time"

	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/settings"
	"github.com/cplieger/marotte/internal/subject"
)

var _ runEffectsHost = (*bridgeCoordinator)(nil)

// runEffectsHost carries out what a chat's run list owes outside it; nil (a bare registry in tests) carries out
// nothing.
type runEffectsHost interface {
	// storedRun reads the chat's stored list, its version and whether the chat is a paused Bot, false for no record.
	// Called under r.mu.
	storedRun(chatID marotte.ChatID) (stored []marotte.RunEntry, version uint64, botPaused, ok bool)
	// writeRun applies mutate to the chat's record, which declines (false) for a missing record.
	writeRun(chatID marotte.ChatID, mutate func(c *marotte.Chat) bool) error
	// startEntry carries out a take's launch on its own goroutine.
	startEntry(lc *chatLifecycle, e *runEntry)
	// steerEntry carries out a row's offer as a steer on its own goroutine.
	steerEntry(lc *chatLifecycle, e *runEntry)
	// spawnRun runs fn on the process's in-flight count, refused once shutdown began.
	spawnRun(fn func())
	// attentionClosed hands the run-attention ledger the ends of a chat's attention entries. Called with no lock held.
	attentionClosed(chatID marotte.ChatID, closes []attentionClose)
	// attentionRead tells the run-attention ledger the chat's agent read an attention entry. Called with no lock held.
	attentionRead(chatID marotte.ChatID)
	// afterRun runs fn after d on the process's in-flight count, refused once shutdown began.
	afterRun(d time.Duration, fn func())
}

var errRunRecordGone = errors.New("agent: the chat has no record for its run list")

// advanceLocked runs the list's one taker and carries out what it owes; wakeLocked calls it. Caller holds mu.
func (lc *chatLifecycle) advanceLocked() {
	if lc.reg == nil || lc.ended {
		return
	}
	f := lc.orderFactsLocked()
	lc.run.advance(&f)
	lc.flushRunLocked()
}

// flushRunLocked writes the projection when the list changed (or a failed write is owed) and starts each take.
// Caller holds mu.
func (lc *chatLifecycle) flushRunLocked() {
	fx := lc.run.takeEffects()
	lc.dropGateContinueLocked()
	if lc.ended || lc.reg == nil || lc.reg.runHost == nil {
		return
	}
	host := lc.reg.runHost
	written := true
	if fx.changed || lc.run.dirty {
		written = lc.writeRunLocked()
	}
	for _, e := range fx.launch {
		host.startEntry(lc, e)
	}
	// A steer reaches kiro-cli only once the list holding its row is stored: the stored list is what a restart reads
	// to keep the row's words (chat.Store's boot settle). One the write did not store goes back, as a refused one does.
	for _, e := range fx.steer {
		if written {
			host.steerEntry(lc, e)
		} else {
			lc.run.steerFates([]entryFate{{id: e.id, offer: e.offer, fate: fateBack}})
		}
	}
	if len(fx.closed) > 0 {
		chatID, closes := lc.chatID, fx.closed
		host.spawnRun(func() { host.attentionClosed(chatID, closes) })
	}
	if fx.attentionRead {
		chatID := lc.chatID
		host.spawnRun(func() { host.attentionRead(chatID) })
	}
	if !fx.gateAt.IsZero() {
		lc.armGateLocked(fx.gateAt)
	}
}

// dropGateContinueLocked takes the continue the life put in the model gate's queue out of it once it no longer waits
// on the list, or the life ended. Caller holds mu.
func (lc *chatLifecycle) dropGateContinueLocked() {
	id := lc.gateContinue
	if id == "" {
		return
	}
	if _, e := lc.run.find(id); !lc.ended && e != nil && e.state == marotte.RunPending {
		return
	}
	lc.gateContinue = ""
	lc.reg.gate.dropContinue(id)
}

// queueContinueLocked puts continue e, due in this chat at due, in the model gate's queue and answers its release.
// The queue wakes the chat's taker on another goroutine: it runs under another chat's lc.mu. Caller holds mu.
func (lc *chatLifecycle) queueContinueLocked(e *runEntry, due time.Time) time.Time {
	r := lc.reg
	if r.gate == nil {
		return time.Time{}
	}
	if lc.gateContinue != "" && lc.gateContinue != e.id {
		r.gate.dropContinue(lc.gateContinue)
	}
	lc.gateContinue = e.id
	r.gate.queueContinue(e.id, due, func() {
		if r.runHost == nil {
			return
		}
		r.runHost.spawnRun(func() {
			lc.mu.Lock()
			defer lc.mu.Unlock()
			lc.wakeLocked()
		})
	})
	return r.gate.release(e.id)
}

// armGateLocked runs the taker again once the model gate opens at at, unless a run is already due no later. Caller
// holds mu.
func (lc *chatLifecycle) armGateLocked(at time.Time) {
	if (!lc.gateAt.IsZero() && !lc.gateAt.After(at)) || lc.reg.runHost == nil {
		return
	}
	lc.gateAt = at
	lc.reg.runHost.afterRun(max(at.Sub(lc.reg.gate.clock()), 0), func() {
		lc.mu.Lock()
		defer lc.mu.Unlock()
		if lc.gateAt.Equal(at) {
			lc.gateAt = time.Time{}
		}
		lc.wakeLocked()
	})
}

// writeRunLocked stores the list (runList.kept) by the version rule: the stored version and the list's, plus one. A
// missing record declines; a failed write marks the list dirty, so the next write
// carries it, and answers false. Caller holds mu.
func (lc *chatLifecycle) writeRunLocked() bool {
	kept := lc.run.kept()
	var version uint64
	err := lc.reg.runHost.writeRun(lc.chatID, func(c *marotte.Chat) bool {
		c.Run = kept
		c.RunVersion = max(c.RunVersion+1, lc.run.version)
		version = c.RunVersion
		return true
	})
	switch {
	case err == nil:
		if version != 0 {
			lc.run.version, lc.runWritten = version, version
		}
		lc.run.stored, lc.run.dirty = kept, false
	case errors.Is(err, errRunRecordGone), errors.Is(err, chat.ErrTombstoned):
		slog.Debug("run list not written: the chat has no record", "chat_id", lc.chatID, "error", err)
		lc.run.dirty = false
	default:
		slog.Warn("run list write failed; the next change carries it", "chat_id", lc.chatID, "error", err)
		lc.run.dirty = true
		return false
	}
	return true
}

// orderFactsLocked gathers the lifecycle's facts the list's operations read. Caller holds mu.
func (lc *chatLifecycle) orderFactsLocked() orderFacts {
	r := lc.reg
	may := lc.kas.may()
	now := time.Now()
	if r.gate != nil {
		now = r.gate.clock()
	}
	return orderFacts{
		reserve: func(e *runEntry, stamp uint64) (command.Reservation, takeAnswer) {
			a := r.reserveLocked(lc, sourceOfEntry(e), stamp, messageIDOfEntry(e))
			switch {
			case a.gone:
				return command.Reservation{}, takeGone
			case a.verdict == gateClosedSince:
				return command.Reservation{}, takeClosed
			case a.verdict == gateWait:
				lc.parkGateLocked(a.idle)
				return command.Reservation{}, takeWait
			case a.res.Token == 0:
				return command.Reservation{}, takeWait
			}
			return a.res, takeGranted
		},
		newOffer: func() uint64 { return r.offerTokens.Add(1) },
		gate: func(e *runEntry) (bool, time.Time) {
			if r.gate == nil {
				return true, time.Time{}
			}
			return r.gate.check(e.id)
		},
		gateStart: func(e *runEntry) (bool, time.Time) {
			if r.gate == nil {
				return true, time.Time{}
			}
			return r.gate.start(e.id)
		},
		gateUnstart: func(e *runEntry) {
			if r.gate != nil {
				r.gate.unstart(e.id)
			}
		},
		account:       r.account,
		queueContinue: lc.queueContinueLocked,
		now:           now,
		stamp:         lc.stamp,
		nextSeq:       lc.nextSeq,
		stopSeq:       lc.stopSeq,
		admit:         may.admit,
		profileOwed:   lc.profileOwedLocked(),
	}
}

func sourceOfEntry(e *runEntry) marotte.TurnOpenSource {
	switch e.kind {
	case marotte.RunKindRetry:
		return marotte.TurnSourceEmptyRetry
	case marotte.RunKindRevert, marotte.RunKindCompaction:
		return marotte.TurnSourceRevert
	case marotte.RunKindTurn, marotte.RunKindRow:
	}
	return marotte.TurnSourcePrompt
}

func messageIDOfEntry(e *runEntry) string {
	if e.row != nil {
		return e.row.ID
	}
	return e.id
}

// parkGateLocked waits out a held close's gate on one goroutine per chat, then runs the taker again. Caller holds mu.
func (lc *chatLifecycle) parkGateLocked(idle <-chan struct{}) {
	if lc.gatePark || idle == nil || lc.reg.runHost == nil {
		return
	}
	lc.gatePark = true
	lc.reg.runHost.spawnRun(func() {
		select {
		case <-idle:
		case <-lc.ctx.Done():
		}
		lc.mu.Lock()
		lc.gatePark = false
		lc.wakeLocked()
		lc.mu.Unlock()
	})
}

// loadRunLocked seeds a new life's list from the chat's stored one. Caller holds r.mu.
func (r *turnRegistry) loadRunLocked(lc *chatLifecycle) {
	if r.runHost == nil {
		return
	}
	stored, version, botPaused, ok := r.runHost.storedRun(lc.chatID)
	if !ok {
		return
	}
	lc.run.load(marotte.SanitizeRun(stored, false), stored, version)
	lc.run.loadBotPause(botPaused)
	lc.runWritten = version
}

// endRunLocked is the run list's part of the life's end: every waiter is answered, and the list the next life
// starts from is recorded for writeFinalRun. Caller holds mu.
func (lc *chatLifecycle) endRunLocked() {
	final, steers, lost := lc.run.endLife()
	lc.dropGateContinueLocked()
	lc.runSteers = steers
	lc.attentionLost = append(lc.attentionLost, lost...)
	// Per entry, so an empty list matches whether it is stored as nil or as an empty slice.
	same := slices.EqualFunc(final, lc.run.stored, func(a, b marotte.RunEntry) bool { return reflect.DeepEqual(a, b) })
	if same && !lc.run.dirty {
		return
	}
	lc.runFinal, lc.runFinalOwed = final, true
}

// takeEndedSteers answers, once, the steers the life's end took off the list: a close notes their words as not read.
func (lc *chatLifecycle) takeEndedSteers() []marotte.RunEntry {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	steers := lc.runSteers
	lc.runSteers = nil
	return steers
}

// writeFinalRun stores the list an ended life left, once, as a compare-and-set on the version this life last wrote,
// so a later life's write is never overwritten. Called with no lock held.
func (lc *chatLifecycle) writeFinalRun() {
	lc.mu.Lock()
	final, owed, written := lc.runFinal, lc.runFinalOwed, lc.runWritten
	lc.runFinal, lc.runFinalOwed = nil, false
	lost := lc.attentionLost
	lc.attentionLost = nil
	lc.mu.Unlock()
	if len(lost) > 0 && lc.reg != nil && lc.reg.runHost != nil {
		closes := make([]attentionClose, len(lost))
		for i, id := range lost {
			closes[i] = attentionClose{entryID: id, outcome: attnLost}
		}
		lc.reg.runHost.attentionClosed(lc.chatID, closes)
	}
	if !owed || lc.reg == nil || lc.reg.runHost == nil {
		return
	}
	err := lc.reg.runHost.writeRun(lc.chatID, func(c *marotte.Chat) bool {
		if c.RunVersion != written {
			return false
		}
		c.Run = final
		c.RunVersion++
		return true
	})
	if err != nil && !errors.Is(err, errRunRecordGone) && !errors.Is(err, chat.ErrTombstoned) {
		slog.Warn("the run list a closed chat left could not be written", "chat_id", lc.chatID, "error", err)
	}
}

func (bc *bridgeCoordinator) storedRun(chatID marotte.ChatID) (stored []marotte.RunEntry, version uint64, botPaused, ok bool) {
	c, ok := recordOrSkip(context.Background(), bc.chatStore, chatID, "stored run list")
	if !ok {
		return nil, 0, false, false
	}
	return slices.Clone(c.Run), c.RunVersion, c.Bot != nil && c.Bot.Paused, true
}

func (bc *bridgeCoordinator) writeRun(chatID marotte.ChatID, mutate func(c *marotte.Chat) bool) error {
	gone := false
	_, err := bc.chatStore.Mutate(durable.Context(context.Background()), chatID, func(c *marotte.Chat, exists bool) bool {
		if !exists {
			gone = true
			return false
		}
		return mutate(c)
	})
	if err == nil && gone {
		return errRunRecordGone
	}
	return err
}

// startEntry carries out one take: a revert or a summary is its caller's (TakeIdle), a compaction is the reader's
// press (compactPresses.start), and every other turn-kind entry goes to the command package's launcher. Caller holds
// lc.mu.
func (bc *bridgeCoordinator) startEntry(lc *chatLifecycle, e *runEntry) {
	if e.kind == marotte.RunKindCompaction {
		bc.compact.start(lc, e.res, e.compactValue)
		return
	}
	if e.kind == marotte.RunKindRevert || e.origin == marotte.RunFromSummary {
		return
	}
	l := &command.EntryLaunch{
		Kind: e.kind, Replaces: e.replaces, Res: e.res, Awaited: e.opts.awaited,
		Fence: command.TurnFence{Epoch: lc.epoch, Seq: math.MaxUint64},
	}
	if e.row != nil {
		l.Row = *e.row
	}
	switch {
	case e.unread:
		carryUnread(l, e)
	case e.offer != 0:
		// An offer kiro-cli refused may stand in its log under the steer key (3.2.0 persists a steer it drops).
		l.Resends = []string{marotte.SteerIDFor(e.id)}
	}
	if e.opts.composer {
		id := e.id
		l.Claim = func() bool {
			lc.mu.Lock()
			defer lc.mu.Unlock()
			return lc.run.claimComposer(id)
		}
	}
	bc.spawnRun(func() {
		var (
			turnID string
			err    = errLaunchUnwired
		)
		if bc.launchEntry != nil {
			turnID, err = bc.launchEntry(context.Background(), lc.chatID, l)
		}
		bc.entryLaunched(lc, e.id, l.Res.Token, turnID, err)
	})
}

var errLaunchUnwired = errors.New("agent: no launcher for the chat's run list")

// carryUnread makes l the one prompt of an Unread lead and the rows it joined (composedRow), naming their dock keys.
func carryUnread(l *command.EntryLaunch, lead *runEntry) {
	l.Row = composedRow(lead)
	l.Resends = make([]string, 0, 1+len(lead.joined))
	for _, m := range append([]*runEntry{lead}, lead.joined...) {
		l.Resends = append(l.Resends, marotte.SteerIDFor(m.id))
	}
}

// composedRow is the one prompt of an Unread lead and the rows it joined: their words in order, under a new message
// id. Each row stays a part with its own id, words and typed record, and the prompt is typed only when every row is.
func composedRow(lead *runEntry) marotte.QueuedPrompt {
	row := *lead.row
	members := append([]*runEntry{lead}, lead.joined...)
	texts := make([]string, 0, len(members))
	row.Parts = make([]marotte.PromptPart, 0, len(members))
	for _, m := range members {
		texts = append(texts, m.row.Text)
		row.Parts = append(row.Parts, marotte.PromptPart{ID: m.row.ID, Text: m.row.Text, Typed: m.row.Typed})
		row.Typed = row.Typed && m.row.Typed
	}
	row.ID, row.Text = "m-"+newMessageID(), joinSteers(texts)
	return row
}

// steerEntry carries out one offer of a row as a steer. A refusal before any send puts the row back on the list at
// once; kiro-cli's answer, the read and a turn end reach the list as the steer record's fates (runFactsChanged).
// Caller holds lc.mu.
func (bc *bridgeCoordinator) steerEntry(lc *chatLifecycle, e *runEntry) {
	var offeredTo string
	if lc.own != nil {
		offeredTo = lc.own.ID
	}
	s := &command.EntrySteer{Entry: e.id, Text: e.row.Text, Caller: e.row.Caller, Offer: e.offer, Resent: e.resent, Typed: e.row.Typed}
	bc.spawnRun(func() {
		// Before the send: an ask opened after it may be the agent acting on the steer.
		var open []askRef
		if bc.ownAskRefs != nil {
			open = bc.ownAskRefs(lc.chatID)
		}
		refuse, accepted := command.SteerRefuseNoTurn, false
		if bc.sendEntrySteer != nil {
			refuse, accepted = bc.sendEntrySteer(context.Background(), lc.chatID, s)
		}
		if refuse == "" {
			if accepted && s.Caller == nil {
				bc.settleQueuedSteer(lc, offeredTo, open)
			}
			return
		}
		lc.mu.Lock()
		lc.run.steerFates([]entryFate{{id: s.Entry, offer: s.Offer, fate: fateBack}})
		lc.wakeLocked()
		lc.mu.Unlock()
	})
}

// settleQueuedSteer settles a person's steer kiro-cli queued into the turn: the asks open when it was sent are declined
// for them, so the steer is read, and later asks wait for them. A steer it dropped, one never sent and a failed call
// reached nobody, so only this case runs. Caller does not hold lc.mu.
func (bc *bridgeCoordinator) settleQueuedSteer(lc *chatLifecycle, offeredTo string, open []askRef) {
	lc.mu.Lock()
	if t := lc.own; t != nil && t.ID == offeredTo {
		t.unattended = false
	}
	lc.mu.Unlock()
	if bc.supersedeAsks != nil && len(open) > 0 {
		bc.supersedeAsks(context.Background(), lc.chatID, open)
	}
}

// spawnRun runs fn on the process's in-flight count, or on a bare goroutine with no lifetime (tests).
func (bc *bridgeCoordinator) spawnRun(fn func()) {
	if bc.lifecycle == nil {
		go fn()
		return
	}
	if !bc.lifecycle.goUnlessDraining(fn) {
		slog.Debug("run list: a take was not started, the server is shutting down")
	}
}

// goUnlessDraining runs work on the process's in-flight count unless Shutdown began, reporting whether it did, or on
// a bare goroutine with no lifetime (tests).
func (bc *bridgeCoordinator) goUnlessDraining(work func()) bool {
	if bc.lifecycle == nil {
		go work()
		return true
	}
	return bc.lifecycle.goUnlessDraining(work)
}

// entryLaunched applies a launch's result to the list (runList.launched). A tangent delivery opened with a receipt
// hold its submitter no longer waits on releases that hold here; a refused row whose submitter still waits on an
// ended life is removed from the record too, so the next life never sends the text the client kept as its draft.
func (bc *bridgeCoordinator) entryLaunched(lc *chatLifecycle, id string, token uint64, turnID string, err error) {
	refusal := launchRefusalOf(turnID, err)
	if refusal == launchOpened {
		err = nil
	}
	lc.mu.Lock()
	_, e := lc.run.find(id)
	release := e != nil && refusal == launchOpened && e.opts.awaited && !e.submitter
	ended := lc.ended
	removed := lc.run.launched(id, token, turnID, refusal, err)
	lc.wakeLocked()
	lc.mu.Unlock()
	if release {
		bc.turns.release(lc.chatID, turnID)
	}
	if removed && ended {
		bc.dropRefusedRow(lc, id)
	}
}

// launchRefusalOf is the refusal a launch that answered turnID and err carries: none once its turn opened.
func launchRefusalOf(turnID string, err error) launchRefusal {
	switch {
	case turnID != "":
		return launchOpened
	case errors.Is(err, command.ErrTakeWithdrawn):
		return launchWithdrawn
	case errors.Is(err, command.ErrRuleEventWithdrawn):
		return launchRuleWithdrawn
	}
	return launchFailed
}

// dropRefusedRow removes a row a closed chat's launch refused from the record, then from a life that loaded it since.
func (bc *bridgeCoordinator) dropRefusedRow(ended *chatLifecycle, id string) {
	for range 3 {
		err := bc.writeRun(ended.chatID, func(c *marotte.Chat) bool {
			n := len(c.Run)
			c.Run = slices.DeleteFunc(slices.Clone(c.Run), func(e marotte.RunEntry) bool { return e.ID == id })
			if len(c.Run) == n {
				return false
			}
			c.RunVersion++
			return true
		})
		if err != nil && !errors.Is(err, errRunRecordGone) {
			slog.Warn("a refused row could not be removed from the closed chat", "chat_id", ended.chatID, "error", err)
		}
		next, ok := bc.turns.lookup(ended.chatID)
		if !ok || next == ended {
			return
		}
		next.mu.Lock()
		if next.ended {
			next.mu.Unlock()
			continue
		}
		if _, e := next.run.find(id); e != nil && !e.live() {
			next.run.remove(e)
			next.wakeLocked()
		}
		next.mu.Unlock()
		return
	}
}

// runLife is the chat's lifecycle for a request whose intent began at stamp: it waits out a held close up to
// admit, then answers command.ErrSubmitStarting; a close committed since stamp answers
// marotte.ErrChatClosedDuringCall.
func (bc *bridgeCoordinator) runLife(ctx context.Context, chatID marotte.ChatID, stamp uint64, admit time.Duration) (*chatLifecycle, error) {
	wait, cancel := context.WithTimeout(ctx, admit)
	defer cancel()
	lc, err := bc.turns.lifecycleAt(wait, chatID, stamp)
	switch {
	case err == nil:
		return lc, nil
	case errors.Is(err, marotte.ErrChatClosedDuringCall):
		return nil, err
	case ctx.Err() != nil:
		return nil, ctx.Err()
	}
	return nil, command.ErrSubmitStarting
}

// sendMode is what s does beside a steerable turn: its own mode, else the instance's interrupt_mode setting.
func (bc *bridgeCoordinator) sendMode(ctx context.Context, s *command.Submission) marotte.InterruptMode {
	if s.Mode.Valid() {
		return s.Mode
	}
	return settings.InterruptModeIn(ctx, bc.lifecycle.configDir)
}

// Submit places a sent message on the chat's run list (command.runQueue.Submit).
func (bc *bridgeCoordinator) Submit(ctx context.Context, chatID marotte.ChatID, stamp uint64, s *command.Submission) (command.SubmitAnswer, error) {
	lc, err := bc.runLife(ctx, chatID, stamp, cmp.Or(s.AdmitWait, bc.lifecycle.admissionWait))
	if err != nil {
		return command.SubmitAnswer{}, err
	}
	mode := bc.sendMode(ctx, s)
	lc.mu.Lock()
	if lc.ended {
		lc.mu.Unlock()
		return command.SubmitAnswer{}, marotte.ErrChatClosedDuringCall
	}
	// Under mu, so two sends of one id cannot both pass the claim before either is placed.
	claimErr := bc.claimLocked(ctx, lc, chatID, s)
	byUser := s.Row.Caller == nil
	if claimErr == nil && byUser && lc.run.resending(s.Row.Text, time.Now()) {
		claimErr = command.ErrSubmitResent
	}
	if claimErr != nil {
		out := command.SubmitAnswer{Run: lc.runViewLocked()}
		lc.mu.Unlock()
		return out, claimErr
	}
	undo := lc.run.keep()
	var released func()
	out, e, err := lc.submitLocked(stamp, s, mode)
	// A message is taken in once the record holds it, since a restart would lose it. One that is refused changes nothing.
	if err == nil && !lc.saveSubmitLocked() {
		released = bc.turns.undoSubmitLocked(lc, undo)
		out, e, err = command.SubmitAnswer{}, nil, command.ErrSubmitNotSaved
	}
	if err == nil && byUser {
		lc.run.resent = nil
	}
	lc.wakeLocked()
	out.Run = lc.runViewLocked()
	var w *launchWait
	if e != nil {
		// Read under the lock that placed e: a putBack before the wait answers this launch and swaps in a fresh one.
		w = e.launch
	}
	lc.mu.Unlock()
	if released != nil {
		released()
	}
	if err != nil || e == nil {
		return out, err
	}
	testHookSubmitPlaced(chatID)
	return lc.awaitLaunch(ctx, e, w, bc.lifecycle.admissionWait)
}

// saveSubmitLocked writes the list a send changed, and reports whether the record holds it. Caller holds mu.
func (lc *chatLifecycle) saveSubmitLocked() bool {
	if lc.run.fx.changed && !lc.writeRunLocked() {
		return false
	}
	lc.run.fx.changed = false
	return true
}

// undoSubmitLocked takes back a send that could not be saved: what its takes hold outside the list (the model gate's
// start, the chat's reservation), then the list itself, whose undo clears which entry held them. post is
// releaseReservationLocked's. Caller holds lc.mu.
func (r *turnRegistry) undoSubmitLocked(lc *chatLifecycle, undo func()) (post func()) {
	var res command.Reservation
	for _, e := range lc.run.fx.launch {
		res = e.res
		if e.gated() && r.gate != nil {
			r.gate.unstart(e.id)
		}
	}
	undo()
	lc.run.dirty = true // nobody knows what a failed save left
	return r.releaseReservationLocked(lc, res)
}

// claimLocked admits a Claim's id (command.Submission.Claim): ErrSubmitIDInUse when the run list or the chat's log
// holds it as another submission, or the list holds it as an entry of its own with no row (a wire turn, a revert),
// which no submission is. A retry of the same submission goes on to submitLocked, which answers one the list holds.
// Caller holds lc.mu.
func (bc *bridgeCoordinator) claimLocked(ctx context.Context, lc *chatLifecycle, chatID marotte.ChatID, s *command.Submission) error {
	if !s.Claim {
		return nil
	}
	_, have := lc.run.find(s.Row.ID)
	if have = cmp.Or(have, lc.run.taking(s.Row.ID)); have != nil {
		if have.row == nil || !have.row.SameSubmission(&s.Row) {
			return command.ErrSubmitIDInUse
		}
		return nil
	}
	held, err := bc.chatStore.HeldSubmission(ctx, chatID, &s.Row)
	switch {
	case err != nil:
		return err
	case held == chat.HeldOther:
		return command.ErrSubmitIDInUse
	}
	return nil
}

// testHookSubmitPlaced runs once Submit has placed its entry and released the chat's lock, before it waits: the
// window where a Stop's putBack swaps the entry's wait.
var testHookSubmitPlaced = func(marotte.ChatID) {}

// submitLocked decides a send by VerbFor and places it, answering the entry whose first outcome the caller waits on
// (nil when it answers at once). Caller holds mu.
func (lc *chatLifecycle) submitLocked(stamp uint64, s *command.Submission, mode marotte.InterruptMode) (command.SubmitAnswer, *runEntry, error) {
	row := s.Row
	if lc.run.taking(row.ID) != nil {
		return command.SubmitAnswer{As: command.SubmitStarted}, nil, nil
	}
	if _, have := lc.run.find(row.ID); have != nil {
		as := command.SubmitQueued
		if have.live() {
			as = command.SubmitStarted
		}
		return command.SubmitAnswer{As: as}, nil, nil
	}
	if s.Origin == marotte.RunFromNotify {
		return lc.doorSubmitLocked(stamp, s, mode)
	}
	entries := lc.run.project()
	if lc.run.botPaused && injectedRow(&row) {
		return lc.heldSubmitLocked(stamp, s, entries)
	}
	verb, err := submitVerb(entries, s, mode)
	if err != nil {
		return command.SubmitAnswer{}, nil, err
	}
	e := &runEntry{
		id: row.ID, kind: marotte.RunKindRow, origin: s.Origin, row: &row, retry: s.Retry,
		opts: launchOpts{model: row.Model, composer: s.Composer, awaited: s.Awaited},
		want: marotte.WantFor(entries, mode, s.Kind),
	}
	if s.NoSteer {
		e.want = marotte.RunWantPrompt
	}
	waits := s.Wait && verb != marotte.SendQueue
	f := lc.orderFactsLocked()
	a := lc.run.submit(e, &f, stamp, waits)
	switch {
	case a.refused == takeClosed:
		return command.SubmitAnswer{}, nil, marotte.ErrChatClosedDuringCall
	case a.refused == takeGone:
		return command.SubmitAnswer{}, nil, command.ErrChatNotFound
	case a.taken && waits, a.steering:
		return command.SubmitAnswer{}, e, nil
	}
	return command.SubmitAnswer{As: command.SubmitQueued, Settle: s.Composer}, nil, nil
}

// heldSubmitLocked places an outside sender's send to a paused Bot as a held row (runList.join), whatever its verb
// asked: every injected message waits for Resume Bot, refused only by the queue's own caps. Caller holds mu.
func (lc *chatLifecycle) heldSubmitLocked(stamp uint64, s *command.Submission, entries []marotte.RunEntry) (command.SubmitAnswer, *runEntry, error) {
	row := s.Row
	if err := queueRefusal(entries, &row); err != nil {
		return command.SubmitAnswer{}, nil, err
	}
	e := &runEntry{
		id: row.ID, kind: marotte.RunKindRow, origin: s.Origin, row: &row, retry: s.Retry,
		opts: launchOpts{model: row.Model}, want: marotte.RunWantPrompt,
	}
	f := lc.orderFactsLocked()
	switch a := lc.run.submit(e, &f, stamp, false); a.refused {
	case takeClosed:
		return command.SubmitAnswer{}, nil, marotte.ErrChatClosedDuringCall
	case takeGone:
		return command.SubmitAnswer{}, nil, command.ErrChatNotFound
	case takeGranted, takeWait:
	}
	return command.SubmitAnswer{As: command.SubmitQueued}, nil, nil
}

// doorSubmitLocked places a notify-door send (runList.doorSend) and answers at once, never with an entry to wait on:
// its caller is answered on placement, and the delivery runs after. Caller holds mu.
func (lc *chatLifecycle) doorSubmitLocked(stamp uint64, s *command.Submission, mode marotte.InterruptMode) (command.SubmitAnswer, *runEntry, error) {
	row := s.Row
	e := &runEntry{id: row.ID, kind: marotte.RunKindRow, origin: s.Origin, row: &row, retry: s.Retry}
	if mode == marotte.InterruptQueue {
		e.want = marotte.RunWantPrompt
	}
	f := lc.orderFactsLocked()
	a, place, holder := lc.run.doorSend(e, &f, stamp)
	switch {
	case place == doorTooBig:
		return command.SubmitAnswer{}, nil, command.ErrSubmitTooBig
	case place == doorWithKAS:
		return command.SubmitAnswer{As: command.SubmitSteered, MessageID: holder}, nil, nil
	case place == doorReplaced:
		return command.SubmitAnswer{As: command.SubmitQueued, MessageID: holder}, nil, nil
	case a.refused == takeClosed:
		return command.SubmitAnswer{}, nil, marotte.ErrChatClosedDuringCall
	case a.refused == takeGone:
		return command.SubmitAnswer{}, nil, command.ErrChatNotFound
	case a.taken:
		return command.SubmitAnswer{As: command.SubmitStarted, MessageID: holder}, nil, nil
	}
	return command.SubmitAnswer{As: command.SubmitQueued, MessageID: holder}, nil, nil
}

// submitVerb is where s goes on a list holding entries (VerbFor, with steering ruled out by NoSteer), or why it is
// refused there.
func submitVerb(entries []marotte.RunEntry, s *command.Submission, mode marotte.InterruptMode) (marotte.SendVerb, error) {
	verb := marotte.VerbFor(entries, mode, s.Kind)
	if verb == marotte.SendSteer && s.NoSteer {
		verb = marotte.SendQueue
	}
	if s.SteerOnly && verb != marotte.SendSteer {
		return verb, command.ErrSubmitNoSteer
	}
	switch verb {
	case marotte.SendSteer:
		if s.PromptOnly {
			return verb, command.ErrSubmitPromptOnly
		}
		return verb, steerBudgetRefusal(entries, &s.Row)
	case marotte.SendPrompt:
		if s.Kind == marotte.SendQueuePrompt {
			return verb, command.ErrSubmitNoTurn
		}
	case marotte.SendQueue:
		return verb, queueRefusal(entries, &s.Row)
	}
	return verb, nil
}

// queueRefusal is why row may not queue behind entries: past the draft cap behind a running turn of marotte's, or
// past the queue's caps. Nil when it may.
func queueRefusal(entries []marotte.RunEntry, row *marotte.QueuedPrompt) error {
	if turnRuns(entries) && len(row.Text) > marotte.MaxDraftBytes {
		return command.ErrSubmitTooBig
	}
	return command.RowCapsRefusal(cappedRows(entries), row)
}

// turnRuns reports a turn of marotte's starting or running at the head of entries.
func turnRuns(entries []marotte.RunEntry) bool {
	for _, h := range marotte.LivePrefix(entries) {
		if h.Kind.TurnKind() && h.Origin != marotte.RunFromRun &&
			(h.State == marotte.RunRunning || h.State == marotte.RunStarting) {
			return true
		}
	}
	return false
}

// steerBudgetRefusal is command.ErrSteerFull when row, bound for the running turn as a steer, would take the user's
// steers offered, in kiro-cli or in flight past the steer record's row or byte cap, else nil.
func steerBudgetRefusal(entries []marotte.RunEntry, row *marotte.QueuedPrompt) error {
	n, bytes := 1, marotte.CarryCost(row.Text)
	view := marotte.RunViewOf(entries, 0)
	for i := range view.Entries {
		v := &view.Entries[i]
		if v.Row != nil && v.ByUser() && (v.State == marotte.RunOffered || v.State == marotte.RunInKAS || v.SteerInFlight) {
			n++
			bytes += marotte.CarryCost(v.Row.Text)
		}
	}
	if n > maxSteerRows || bytes > maxSteerBytes {
		return command.ErrSteerFull
	}
	return nil
}

// cappedRows are the rows the queue's caps count: every row on the list but the notify door's, which holds one entry
// per caller (runList.doorSend), and a steer offered, in kiro-cli or in flight, which the steer cap counts.
func cappedRows(entries []marotte.RunEntry) []*marotte.QueuedPrompt {
	view := marotte.RunViewOf(entries, 0)
	var rows []*marotte.QueuedPrompt
	for i := range view.Entries {
		v := &view.Entries[i]
		if v.Origin == marotte.RunFromNotify || v.State == marotte.RunOffered || v.State == marotte.RunInKAS ||
			v.SteerInFlight {
			continue
		}
		rows = append(rows, marotte.RunRows([]marotte.RunEntry{v.RunEntry})...)
	}
	return rows
}

// awaitLaunch waits on w, the first outcome of submit's own entry e (its turn open, kiro-cli holding its steer), up to
// wait; past it, one section answers queued unless the outcome answered first.
func (lc *chatLifecycle) awaitLaunch(ctx context.Context, e *runEntry, w *launchWait, wait time.Duration) (command.SubmitAnswer, error) {
	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-w.ch:
	case <-timer.C:
	case <-ctx.Done():
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if !w.closed {
		settle := answerQueued(e)
		return command.SubmitAnswer{As: command.SubmitQueued, Settle: settle, Run: lc.runViewLocked()}, nil
	}
	view := lc.runViewLocked()
	switch {
	case w.err != nil:
		return command.SubmitAnswer{Run: view}, w.err
	case w.queued:
		return command.SubmitAnswer{As: command.SubmitQueued, Settle: w.composer, Run: view}, nil
	case w.steered:
		return command.SubmitAnswer{As: command.SubmitSteered, Run: view}, nil
	}
	return command.SubmitAnswer{As: command.SubmitStarted, TurnID: w.turnID, Run: view}, nil
}

// runViewLocked is the list as the header draws it. Caller holds mu.
func (lc *chatLifecycle) runViewLocked() marotte.RunView {
	return marotte.RunViewOf(lc.run.kept(), lc.run.version)
}

// RunView is the chat's run list as the header draws it: the live list, else the stored one.
func (bc *bridgeCoordinator) RunView(ctx context.Context, chatID marotte.ChatID) marotte.RunView {
	if lc, ok := bc.turns.lookup(chatID); ok {
		lc.mu.Lock()
		defer lc.mu.Unlock()
		if !lc.ended {
			return lc.runViewLocked()
		}
	}
	c, ok := recordOrSkip(ctx, bc.chatStore, chatID, "run view")
	if !ok {
		return marotte.RunViewOf(nil, 0)
	}
	return marotte.RunViewOf(c.Run, c.RunVersion)
}

// wakeOnChangeLocked wakes the chat's waiters only when a look changed the list. A waiter that woke on every look of
// its own would close the channel it is about to wait on, and two such waiters would wake each other in turn.
// Caller holds mu.
func (lc *chatLifecycle) wakeOnChangeLocked() {
	if lc.run.owesEffects() {
		lc.wakeLocked()
	}
}

// takeIdleLocked is one look at an idle take of e: its answer, and false while it waits. Caller holds mu.
func (lc *chatLifecycle) takeIdleLocked(e *runEntry, stamp uint64) (command.IdleAdmission, bool) {
	if lc.ended {
		return command.IdleClosed, true
	}
	f := lc.orderFactsLocked()
	lc.run.intentRefused = takeGranted
	a := lc.run.takeIdle(e, &f, stamp)
	refused := lc.run.intentRefused
	lc.wakeOnChangeLocked()
	switch {
	case a == idleGranted:
		return command.IdleAcquired, true
	case a == idleBusy:
		return command.IdleTurnOpen, true
	case refused == takeClosed || refused == takeGone:
		lc.run.idleExpired(e)
		lc.wakeLocked()
		if refused == takeGone {
			return command.IdleChatGone, true
		}
		return command.IdleClosed, true
	}
	return 0, false
}

// TakeIdle takes the chat for a revert or a summary, which run now or not at all (command.runQueue.TakeIdle).
func (bc *bridgeCoordinator) TakeIdle(
	ctx context.Context, chatID marotte.ChatID, kind command.IdleKind, stamp uint64,
) (command.IdleAdmission, command.Reservation, string) {
	deadline, cancel := context.WithTimeout(ctx, bc.lifecycle.admissionWait)
	defer cancel()
	lc, err := bc.turns.lifecycleAt(deadline, chatID, stamp)
	switch {
	case errors.Is(err, marotte.ErrChatClosedDuringCall):
		return command.IdleClosed, command.Reservation{}, ""
	case err != nil:
		return command.IdleHeld, command.Reservation{}, ""
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	e := &runEntry{kind: marotte.RunKindRevert, origin: marotte.RunFromRewind}
	if kind == command.IdleSummary {
		e.kind, e.origin = marotte.RunKindTurn, marotte.RunFromSummary
	}
	e.id = lc.run.mint(string(e.origin) + "-")
	for {
		if out, done := lc.takeIdleLocked(e, stamp); done {
			if out != command.IdleAcquired {
				return out, command.Reservation{}, ""
			}
			return out, e.res, e.id
		}
		changed := lc.changed
		lc.mu.Unlock()
		select {
		case <-changed:
			lc.mu.Lock()
		case <-deadline.Done():
			lc.mu.Lock()
			granted := lc.run.idleExpired(e)
			lc.wakeLocked()
			if granted {
				return command.IdleAcquired, e.res, e.id
			}
			return command.IdleHeld, command.Reservation{}, ""
		}
	}
}

// SummaryLaunched reports a granted summary's open, or its refusal before the open (command.runQueue).
func (bc *bridgeCoordinator) SummaryLaunched(chatID marotte.ChatID, entryID string, res command.Reservation, turnID string, err error) {
	lc, ok := bc.turns.lookup(chatID)
	if !ok || entryID == "" {
		return
	}
	bc.entryLaunched(lc, entryID, res.Token, turnID, err)
}

// SendNow moves a row to the front and stops the turn the press was drawn against (command.runQueue.SendNow).
func (bc *bridgeCoordinator) SendNow(ctx context.Context, chatID marotte.ChatID, stamp uint64, id, stop string, hasStop bool) (command.RunStop, error) {
	lc, err := bc.runLife(ctx, chatID, stamp, bc.lifecycle.admissionWait)
	if err != nil {
		return command.RunStop{}, err
	}
	lc.mu.Lock()
	h, err := lc.run.sendNow(id, stop, hasStop)
	var rs command.RunStop
	var post func()
	switch {
	case errors.Is(err, errRowHeld):
		err = command.ErrRowHeld
	case errors.Is(err, errRowNotQueued), errors.Is(err, errRowSending):
		err = nil
	case h != nil:
		token := bc.turns.stopTokens.Add(1)
		rs, post = bc.turns.carryStopLocked(lc, lc.run.readerStop(h.id, token), token, marotte.TurnStopReader)
	}
	lc.wakeLocked()
	lc.mu.Unlock()
	if post != nil {
		post()
	}
	return rs, err
}

// ClearNext undoes a send-now whose stop was not delivered.
func (bc *bridgeCoordinator) ClearNext(chatID marotte.ChatID, id string) {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		return
	}
	lc.mu.Lock()
	lc.run.clearNext(id)
	lc.wakeLocked()
	lc.mu.Unlock()
}

// leadSteer marks the steer the list handed to kiro-cli as entry id as the send-now arrow's lead (runList.leadSteer).
func (bc *bridgeCoordinator) leadSteer(chatID marotte.ChatID, id string) bool {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		return false
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	marked := lc.run.leadSteer(id)
	lc.wakeLocked()
	return marked
}

// Unqueue removes a waiting row, giving back the reservation of a continue it withdrew (runList.unqueue); an unknown
// id is success.
func (bc *bridgeCoordinator) Unqueue(ctx context.Context, chatID marotte.ChatID, id string) error {
	lc, err := bc.runLife(ctx, chatID, bc.LifeStamp(), bc.lifecycle.admissionWait)
	if err != nil {
		return err
	}
	lc.mu.Lock()
	res, err := lc.run.unqueue(id)
	var post func()
	if res.Token != 0 {
		post = bc.turns.releaseReservationLocked(lc, res)
	}
	lc.wakeLocked()
	lc.mu.Unlock()
	if post != nil {
		post()
	}
	switch {
	case errors.Is(err, errRowSending):
		return command.ErrRowSending
	case errors.Is(err, errCompactLive):
		return command.ErrCompactionStarted
	case errors.Is(err, errRowInKAS):
		return command.ErrRowInKAS
	}
	return nil
}

// HoldInjected is Pause Bot (on) and Resume Bot (off) on the chat's live list (runList.holdInjected). A chat with no
// live list needs nothing: its next life reads the pause from the record (loadRunLocked).
func (bc *bridgeCoordinator) HoldInjected(chatID marotte.ChatID, on bool) {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.ended {
		return
	}
	f := lc.orderFactsLocked()
	lc.run.holdInjected(on, &f)
	// The released rows' mark must be stored before Resume answers, so a restart from here still sends them.
	lc.flushRunLocked()
	lc.wakeLocked()
}

// Resume lets the rows a stop paused go in order (command.runQueue.Resume).
func (bc *bridgeCoordinator) Resume(ctx context.Context, chatID marotte.ChatID, stamp uint64) error {
	lc, err := bc.runLife(ctx, chatID, stamp, bc.lifecycle.admissionWait)
	if err != nil {
		return err
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	lc.run.resumeQueue()
	lc.wakeLocked()
	return nil
}

const resendReleasedMsg = "resending a prompt that failed before it ran, now its remedy succeeded"

// remedyMarks is when each engine-wide remedy last succeeded.
type remedyMarks struct {
	at [resendSignIn + 1]time.Time
	mu sync.Mutex
}

func (m *remedyMarks) mark(r resendRemedy, at time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.at[r] = at
}

func (m *remedyMarks) since(r resendRemedy, t time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.at[r].After(t)
}

// remediedSince reports whether remedy succeeded for lc's chat after opened: a success that landed while a failed
// turn was still closing found no debt to release.
func (bc *bridgeCoordinator) remediedSince(lc *chatLifecycle, remedy resendRemedy, opened time.Time) bool {
	if remedy != resendCompact {
		return bc.remedied.since(remedy, opened)
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	return lc.compactedAt.After(opened)
}

// releaseResend releases chatID's resend owed to remedy, which succeeded on that chat (runList.releaseResend).
func (bc *bridgeCoordinator) releaseResend(chatID marotte.ChatID, remedy resendRemedy) {
	if lc, ok := bc.turns.lookup(chatID); ok && remedy == resendCompact {
		lc.mu.Lock()
		lc.compactedAt = time.Now()
		lc.mu.Unlock()
	}
	bc.releaseOn(chatID, func(l *runList, f *orderFacts, id string, took func(string) draftFind) (resendRemedy, bool) {
		return remedy, l.releaseResend(f, id, remedy, time.Now(), took)
	})
}

// DraftSaved is chatID's draft saved as text, which can release a handed-back resend (runList.draftSaved) or end
// the claim of one that was sent (runList.draftWritten).
func (bc *bridgeCoordinator) DraftSaved(chatID marotte.ChatID, text string) {
	if lc, ok := bc.turns.lookup(chatID); ok {
		lc.mu.Lock()
		lc.run.draftWritten(text)
		lc.mu.Unlock()
	}
	bc.releaseOn(chatID, func(l *runList, f *orderFacts, id string, took func(string) draftFind) (resendRemedy, bool) {
		remedy := l.owed.remedy
		return remedy, l.draftSaved(f, id, text, time.Now(), took)
	})
}

// releaseOn runs one release of chatID's owed resend under its life's lock, then sends the draft it took and logs it.
func (bc *bridgeCoordinator) releaseOn(chatID marotte.ChatID, release func(l *runList, f *orderFacts, id string, took func(string) draftFind) (resendRemedy, bool)) {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		return
	}
	ctx := bc.lifeContext()
	var (
		taken    *marotte.ServerEvent
		remedy   resendRemedy
		released bool
	)
	lc.mu.Lock()
	if !lc.ended && lc.run.owed != nil {
		f := lc.orderFactsLocked()
		remedy, released = release(&lc.run, &f, "m-"+newMessageID(), func(text string) draftFind {
			var found draftFind
			taken, found = bc.takeHandedBack(ctx, chatID, text)
			return found
		})
		if released {
			lc.wakeLocked()
		}
	}
	lc.mu.Unlock()
	if taken != nil {
		bc.broadcast(ctx, *taken)
	}
	if released {
		slog.Info(resendReleasedMsg, "chat_id", chatID, "remedy", remedy.String())
	}
}

// takenDraft is the words a handed-back resend took from chatID's message box (runList.takenDraft), for the
// transcript GET (chat.WithTakenDraft): a device that missed the draft_changed frame drops them from its box.
func (bc *bridgeCoordinator) takenDraft(chatID marotte.ChatID) string {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		return ""
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.ended {
		return ""
	}
	return lc.run.takenDraft(time.Now())
}

// takeHandedBack clears chatID's saved draft while it is still exactly text, the words the client handed back to
// the message box, and answers the draft_changed frame that tells every device. Lock order lifecycle.mu -> chat
// record lock.
func (bc *bridgeCoordinator) takeHandedBack(ctx context.Context, chatID marotte.ChatID, text string) (*marotte.ServerEvent, draftFind) {
	var (
		found = draftMoved
		state marotte.ComposerState
	)
	version, err := bc.chatStore.Mutate(ctx, chatID, func(c *marotte.Chat, exists bool) bool {
		switch {
		case !exists:
			return false
		case c.Draft == "":
			found = draftEmpty
			return false
		case c.Draft != text:
			return false
		}
		c.Draft, c.DraftSource, found = "", "", draftTaken
		state = c.Composer()
		return true
	})
	if err != nil {
		slog.Warn("resend: the handed-back draft could not be taken", "chat_id", chatID, "error", err)
		return nil, draftMoved
	}
	if found != draftTaken {
		return nil, found
	}
	frame := marotte.NewEvent(marotte.EventDraftChanged, chatID, marotte.DraftChangedPayload{
		Text: "", Taken: text, Attachments: state.Attachments,
	})
	frame.Subject = marotte.NewSubjectStamp(string(subject.KindChat), string(chatID), version)
	return &frame, draftTaken
}

// lifeContext is the process's lifetime, or a bare one in tests with no lifecycle.
func (bc *bridgeCoordinator) lifeContext() context.Context {
	if bc.lifecycle == nil {
		return context.Background()
	}
	return bc.lifecycle.shutdownCtx
}

// releaseResends releases every live chat's resend owed to remedy, which succeeded for the whole engine.
func (bc *bridgeCoordinator) releaseResends(remedy resendRemedy) {
	bc.remedied.mark(remedy, time.Now())
	for _, chatID := range bc.turns.chatIDs() {
		bc.releaseResend(chatID, remedy)
	}
}

// dropForeignResends drops every chat's resend another account than the signed-in one owes.
func (bc *bridgeCoordinator) dropForeignResends() {
	now := bc.signin.account()
	for _, chatID := range bc.turns.chatIDs() {
		lc, ok := bc.turns.lookup(chatID)
		if !ok {
			continue
		}
		lc.mu.Lock()
		if !lc.ended && lc.run.dropForeignResends(now) {
			lc.wakeLocked()
		}
		lc.mu.Unlock()
	}
}

// Stop stops the live entry target names, or RunView.Cancel's with target "" (command.runQueue.Stop).
func (bc *bridgeCoordinator) Stop(_ context.Context, chatID marotte.ChatID, target string) command.RunStop {
	lc, ok := bc.turns.lookup(chatID)
	if !ok {
		return command.RunStop{}
	}
	lc.mu.Lock()
	token := bc.turns.stopTokens.Add(1)
	rs, post := bc.turns.carryStopLocked(lc, lc.run.readerStop(target, token), token, marotte.TurnStopReader)
	lc.wakeLocked()
	lc.mu.Unlock()
	if post != nil {
		post()
	}
	return rs
}

// carryStopLocked does a stop plan's lifecycle part in its section: a withdrawn take's reservation is given back
// (post runs its idle report once mu is released), an opened unsent turn is kept unsent, and a running turn or
// kiro-cli's run gets the stop record, under cause, its session/cancel goes out under. Caller holds lc.mu.
func (r *turnRegistry) carryStopLocked(
	lc *chatLifecycle, plan stopPlan, token uint64, cause marotte.TurnStopCause,
) (rs command.RunStop, post func()) {
	switch plan.arm {
	case stopNothing:
		return command.RunStop{Arm: command.StopNothing}, nil
	case stopWithdraw:
		post := r.releaseReservationLocked(lc, plan.res)
		return command.RunStop{Arm: command.StopQuiet, Stop: &command.TurnStop{Chat: lc.chatID}}, post
	case stopUnsent:
		stop := r.requestStopLocked(lc, token, cause)
		if t := lc.liveLocked(plan.entry.turnID); t != nil && t.awaitsSend() && !t.finalizing {
			t.stopped = true
		}
		return command.RunStop{Arm: command.StopQuiet, Stop: stop}, nil
	case stopSession:
		return command.RunStop{Arm: command.StopSession, Stop: r.requestStopLocked(lc, token, cause)}, nil
	case stopRunning, stopRun:
	}
	return command.RunStop{Arm: command.StopCancel, Stop: r.requestStopLocked(lc, token, cause)}, nil
}

// StopUndone restores what a stop whose session/cancel was not delivered marked.
func (bc *bridgeCoordinator) StopUndone(chatID marotte.ChatID, stop *command.TurnStop) {
	lc, ok := bc.turns.lookup(chatID)
	if !ok || stop == nil {
		return
	}
	lc.mu.Lock()
	lc.run.stopUndone(stop.Token, func(turnID string) bool { return lc.liveLocked(turnID) != nil })
	lc.wakeLocked()
	lc.mu.Unlock()
}

// runFactsChanged hands chatID's list the steer record's facts (endsApplied).
func (bc *bridgeCoordinator) runFactsChanged(chatID marotte.ChatID) {
	if lc, ok := bc.turns.lookup(chatID); ok {
		bc.endsApplied(lc)
	}
}

// endsApplied takes the steer record's entry fates (runList.steerFates), then reads its pending ends
// (runList.endsChanged), and applies both in one lc.mu section; the record's lock is never taken under lc.mu.
// factsMu pairs each take and read with its apply: a read landing between another's take and apply would count no
// end owed while the words those fates give back are not on the list yet, and a wake behind them would take their turn.
func (bc *bridgeCoordinator) endsApplied(lc *chatLifecycle) {
	lc.factsMu.Lock()
	defer lc.factsMu.Unlock()
	var fs []entryFate
	if bc.takeEntryFates != nil {
		fs = bc.takeEntryFates(lc.chatID)
	}
	ends, seq, read := 0, uint64(0), bc.steerFacts != nil
	if read {
		ends, seq = bc.steerFacts(lc.chatID)
	}
	if len(fs) == 0 && !read {
		return
	}
	lc.mu.Lock()
	lc.run.steerFates(fs)
	if read {
		lc.run.endsChanged(seq, ends)
	}
	lc.wakeLocked()
	lc.mu.Unlock()
}

// awaitReleased waits until the entry whose turn is turnID has given its reservation back, or is gone: a holder a
// close's steer resolve then sees is another turn, not this close's prompt. It gives up at budget or ctx end.
func (lc *chatLifecycle) awaitReleased(ctx context.Context, turnID string, budget time.Duration) {
	timer := time.NewTimer(budget)
	defer timer.Stop()
	for {
		lc.mu.Lock()
		_, e := lc.run.byTurn(turnID)
		done, changed := e == nil || e.released, lc.changed
		lc.mu.Unlock()
		if done {
			return
		}
		select {
		case <-changed:
		case <-timer.C:
			return
		case <-ctx.Done():
			return
		}
	}
}

// endTail is a close tail's end: the close's KAS hold is released and the closing entry learns its tail ended, in one
// section, so nothing is taken between them. A release KAS refused (it reported a run) answers false and the tail
// waits again; a stand-down ends the entry outright. An ended life's tail hands nothing on: its list was written at
// its end.
func (lc *chatLifecycle) endTail(cf *closeFacts, standDown bool) bool {
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.ended {
		return true
	}
	in := kasReleaseOwn
	if standDown {
		in = kasStandDownOwn
	}
	_, released := lc.kas.step(in, cf.fence.Seq)
	if !standDown && !released {
		lc.wakeLocked()
		return false
	}
	if _, e := lc.run.byTurn(cf.turnID); e != nil {
		lc.run.tailEnded(e.id, standDown)
	}
	lc.wakeLocked()
	// After the take, whose reservation now holds the session, and before its door, which closes a marked session only
	// when nothing else holds it.
	delete(lc.tails, cf.tail)
	return true
}

// endEveryAutoContinue ends every chat's continue schedule: the Settings switch was turned off.
func (r *turnRegistry) endEveryAutoContinue() {
	r.mu.Lock()
	ids := slices.Collect(maps.Keys(r.chats))
	r.mu.Unlock()
	for _, id := range ids {
		r.endAutoContinue(id, true)
	}
}

// endAutoContinue ends the chat's continue schedule (runList.endAutoContinue). wake runs the chat's taker for what
// waited behind the continue; a dead bridge's caller only flushes, since its engine is gone.
func (r *turnRegistry) endAutoContinue(chatID marotte.ChatID, wake bool) {
	lc, ok := r.lookup(chatID)
	if !ok {
		return
	}
	lc.mu.Lock()
	defer lc.mu.Unlock()
	if lc.ended || !lc.run.endAutoContinue() {
		return
	}
	if wake {
		lc.wakeLocked()
		return
	}
	lc.flushRunLocked()
}

// closeRunEntryLocked places a turn's close on the list (runList.turnClosed), with the close's facts finalizeTurn
// recorded on the turn. Caller holds mu.
func (lc *chatLifecycle) closeRunEntryLocked(t *activeTurn) {
	c := listClose{}
	if t.closeFacts != nil {
		c = *t.closeFacts
	}
	c.turnID, c.seq = t.ID, t.Seq
	if c.throttled && lc.reg != nil && lc.reg.gate != nil {
		lc.reg.gate.sawThrottle()
	}
	f := lc.orderFactsLocked()
	lc.run.turnClosed(&c, &f)
}

func (bc *bridgeCoordinator) attentionClosed(chatID marotte.ChatID, closes []attentionClose) {
	if bc.onAttentionClosed == nil {
		return
	}
	for _, c := range closes {
		bc.onAttentionClosed(chatID, c.entryID, c.outcome)
	}
}

func (bc *bridgeCoordinator) attentionRead(chatID marotte.ChatID) {
	if bc.onAttentionRead != nil {
		bc.onAttentionRead(chatID)
	}
}

func (bc *bridgeCoordinator) afterRun(d time.Duration, fn func()) {
	bc.lifecycle.afterUnlessDraining(d, fn)
}
