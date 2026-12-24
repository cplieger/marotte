package agent

// The run-attention ledger: per leased run, how it stands (workflow.Health) and which of its state entries its
// launching chat is owed; per launching chat, an outbox that wakes the chat through the notify door once per state
// entry and re-delivers, on a backoff, a wake whose carrying turn did not settle. In memory only: a restart re-derives
// every wake from the boot pass's reads.

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cplieger/go/keyenc"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/workflow"
)

const (
	// attentionCoalesce is how long an outbox waits after its first owed item, so a burst (a boot pass over many runs,
	// the seats of one parallel throttling together) is one wake.
	attentionCoalesce = 5 * time.Second
	// attentionBackoffBase doubles per failed delivery up to attentionBackoffCap, which then holds while an item is
	// owed: waiting longer does not raise the next turn's odds after a throttle, so the cap bounds the cost.
	attentionBackoffBase = 60 * time.Second
	attentionBackoffCap  = 960 * time.Second
	// attentionBlockedMax is a billing cycle, by which spent credits have reset, for when the reset day is not known.
	attentionBlockedMax = 31 * 24 * time.Hour
	// attentionRenudge is when an unanswered question is re-nudged: 186 of 197 parent answers came within it.
	attentionRenudge = 10 * time.Minute
	// attentionUnknownAfter outlasts a boot pass's reads and an engine restart's failed ones.
	attentionUnknownAfter = 10 * time.Minute
	// attentionForgetFor outlasts a grade or read already under way when a lease ended, each bounded by
	// clientRequestBudget, so none brings the run back as a live one.
	attentionForgetFor = 10 * time.Minute
	// attentionWarnAt is the re-delivery, 31 minutes after the first failure, whose own failure is logged at Warn.
	attentionWarnAt     = 5
	attentionMaxLines   = 20
	attentionLineBytes  = 300
	attentionQuoteBytes = 120
	// attentionNextBytes bounds a next move: the empty-answer advice is about 620 bytes, and a refusal's model
	// explanation is the unbounded part.
	attentionNextBytes = 1024
)

// attentionTickEvery is the period of the time-driven rules.
const attentionTickEvery = 60 * time.Second

const wakeLead = "[marotte] marotte (automated, not the user): "

// The ends of an attention entry that are no turn's outcome (effAttentionClosed). attnNeedsPerson is a turn that failed
// on what only a person can clear: the account's credits are used up, or nobody is signed in to Kiro.
const (
	attnLost        marotte.TurnOutcome = "lost"
	attnDiscarded   marotte.TurnOutcome = "discarded"
	attnNeedsPerson marotte.TurnOutcome = "needs_person"
)

// attentionSettles reports an outcome after which the chat was told: the agent read the wake, or the person acted on
// the chat. Every other end keeps the carried items owed.
func attentionSettles(o marotte.TurnOutcome) bool {
	switch o {
	case marotte.TurnOutcomeCompleted, marotte.TurnOutcomeCancelled, marotte.TurnOutcomeRefused, attnDiscarded:
		return true
	case marotte.TurnOutcomeRunning, marotte.TurnOutcomeInterrupted, marotte.TurnOutcomeFailed,
		marotte.TurnOutcomeUnknown, marotte.TurnOutcomeEmpty, attnLost, attnNeedsPerson:
	}
	return false
}

// attentionInput is the ask cell's newest read of a run.
type attentionInput struct {
	workflowID string
	asks       []workflow.Ask
	reply      workflow.Inspect
	// seq orders the snapshots of every cell (runAsks.attnSeq), so an older one handed over late is dropped; zero for a
	// run with no cell.
	seq        uint64
	reachable  bool
	readFailed bool
	// gone: kiro-cli answered the newest read that it holds no such run.
	gone bool
}

// attnLease is what the lease store and the run log hold of a leased run.
type attnLease struct {
	stoppedAt time.Time
	steps     attnSteps
	chat      marotte.ChatID
	name      string
	healTry   int
}

// attnEntry is where an attention entry stands on its chat's run list.
type attnEntry uint8

const (
	// attnEntryWaiting: pending or paused on the list; a notify from marotte replaces its text.
	attnEntryWaiting attnEntry = iota
	// attnEntryUnread: kiro-cli holds it as a steer the agent has not read; a notify adds nothing.
	attnEntryUnread
	// attnEntryCarried: a turn took it, as its own prompt or as a steer it read; that turn's close is its end.
	attnEntryCarried
	// attnEntryGone: the list neither holds it nor has a turn carrying it, so no close will come for it.
	attnEntryGone
)

// attentionHost is the run host as the ledger reads and delivers through it; every call runs with no ledger lock held.
type attentionHost interface {
	attentionLease(workflowID string) (attnLease, bool)
	attentionHeld(workflowID string) bool
	attentionCell(workflowID string) (attentionInput, bool)
	attentionEntry(chat marotte.ChatID, entryID string) attnEntry
	attentionNotify(ctx context.Context, chat marotte.ChatID, text string) (command.NotifyReceipt, error)
	attentionCreditsReset() (time.Time, error)
	attentionGo(work func()) bool
	// attentionAfter runs fn after d unless the runtime drains first.
	attentionAfter(d time.Duration, fn func()) *time.Timer
}

// attnGrade is a step's newest unfinished grade. n is its path's newest turn ordinal when it was graded (attnTurn);
// sessionID and refusal are what its next move names.
type attnGrade struct {
	at         time.Time
	toldAt     time.Time
	refusal    *marotte.RefusalInfo
	kind       workflow.UnfinishedKind
	turnID     string
	sessionID  string
	n          int
	superseded bool
}

type attnRun struct {
	healingSince time.Time
	stoppedAt    time.Time
	grades       map[string]*attnGrade
	// seen is each state entry's first sight in this process, by its base key.
	seen map[string]time.Time
	// delivered is, per slot, the key of the state entry a settled wake carried.
	delivered map[string]string
	steps     attnSteps
	chat      marotte.ChatID
	name      string
	health    workflow.RunHealth
	in        attentionInput
	healTry   int
	// stopThrottled: marotte stopped resuming the run after model throttles (stopAutoResume).
	stopThrottled bool
}

// attnItem is one state entry a launching chat is owed.
type attnItem struct {
	dueAt time.Time
	since time.Time
	step  *workflow.StepHealth
	key   string
	slot  string
	state workflow.HealthState
}

type attnCarry struct {
	workflowID, slot, key string
	grade                 bool
}

// attnDelivery is one wake on a chat's run list and the state entries its text carries.
type attnDelivery struct {
	// goneAt is when a sweep first found the entry gone (attnEntryGone).
	goneAt  time.Time
	entryID string
	carried []attnCarry
	frozen  []uint64
}

// attnFrozen is the line of an ended run's unfinished step, which no recompute can reach.
type attnFrozen struct {
	dueAt time.Time
	line  string
	id    uint64
}

type attnOutbox struct {
	nextAt    time.Time
	notBefore time.Time
	inflight  map[string]*attnDelivery
	// early holds closes that arrived, while a Notify was out, for an entry the ledger does not hold yet.
	early map[string]marotte.TurnOutcome
	// owed is every item the chat was owed at the last classification, by run and key: a new one resets the backoff.
	owed map[string]bool
	// replacing is the waiting entry the Notify out is replacing; replaceClosed says its close came meanwhile, with
	// replaceOutcome, so the receipt naming it is not a delivery any close will end.
	replacing      string
	replaceOutcome marotte.TurnOutcome
	frozen         []attnFrozen
	attempt        int
	// readSeq counts the chat's reads of an unread wake (read), so a hold decided on an older probe is not kept.
	readSeq       uint64
	sending       bool
	replaceClosed bool
	// followUp: an owed item waits while kiro-cli holds a wake unread; a read or the wake's end lifts it.
	followUp bool
	warned   bool
}

// runAttention's mutex is a leaf: no other lock is taken and nothing is called out while it is held.
type runAttention struct {
	host attentionHost
	now  func() time.Time
	runs map[string]*attnRun
	// forgotten is when each run forget dropped stopped holding its lease; a new lease clears it (granted).
	forgotten map[string]time.Time
	boxes     map[marotte.ChatID]*attnOutbox
	timer     *time.Timer
	timerAt   time.Time
	// blockedUntil holds every chat's wakes (block), zero when nothing does.
	blockedUntil time.Time
	// serverAddr is where a process in the container reaches marotte's server, which a wake's Details line names;
	// "" leaves the line out.
	serverAddr string
	frozenSeq  uint64
	mu         sync.Mutex
}

func newRunAttention() *runAttention {
	return &runAttention{
		now: time.Now, runs: map[string]*attnRun{}, forgotten: map[string]time.Time{}, boxes: map[marotte.ChatID]*attnOutbox{},
	}
}

// loop ticks until done closes: the time-driven rules and any due delivery.
func (a *runAttention) loop(done <-chan struct{}) {
	t := time.NewTicker(attentionTickEvery)
	defer t.Stop()
	for {
		select {
		case <-done:
			return
		case <-t.C:
			a.tick()
		}
	}
}

// tick re-evaluates every run from the facts marotte holds, no engine call, ends the wakes whose entries are gone,
// and delivers every due outbox.
func (a *runAttention) tick() {
	if a == nil || a.host == nil {
		return
	}
	a.mu.Lock()
	ids := slices.Sorted(maps.Keys(a.runs))
	cut := a.now().Add(-attentionForgetFor)
	maps.DeleteFunc(a.forgotten, func(_ string, at time.Time) bool { return at.Before(cut) })
	a.mu.Unlock()
	a.refresh(ids)
	a.sweep()
	a.deliverDue()
}

// sweep ends, as lost, every wake in flight whose entry two probes at least attentionCoalesce apart found gone: no
// close will come for it, and while it stays in flight the items it carries are never sent again. The gap lets a
// close already on its way land first.
func (a *runAttention) sweep() {
	a.mu.Lock()
	probes := map[marotte.ChatID][]string{}
	for chat, b := range a.boxes {
		for id := range b.inflight {
			probes[chat] = append(probes[chat], id)
		}
	}
	a.mu.Unlock()
	for chat, ids := range probes {
		gone := map[string]bool{}
		for _, id := range ids {
			gone[id] = a.host.attentionEntry(chat, id) == attnEntryGone
		}
		a.mu.Lock()
		now, b := a.now(), a.boxLocked(chat)
		for id, isGone := range gone {
			d := b.inflight[id]
			switch {
			case d == nil:
			case !isGone:
				d.goneAt = time.Time{}
			case d.goneAt.IsZero():
				d.goneAt = now
			case now.Sub(d.goneAt) >= attentionCoalesce:
				slog.Warn("run attention: a wake left its chat's list with no end; it is re-delivered", "chat_id", chat,
					"entry", id)
				a.closedLocked(chat, b, id, attnLost)
			}
		}
		a.scheduleLocked(chat, now)
		a.mu.Unlock()
	}
}

// observe classifies a run from in, the cell's newest read, with the lease and run log facts.
func (a *runAttention) observe(in *attentionInput) {
	if a == nil || a.host == nil {
		return
	}
	l, held := a.host.attentionLease(in.workflowID)
	if !held {
		a.forget(in.workflowID)
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if r := a.observeLocked(in, &l); r != nil && r.chat != "" {
		a.scheduleLocked(r.chat, a.now())
	}
}

// observeLocked is observe's classification of a held run, nil when the run ended; it leaves the chat's outbox to the
// caller to schedule. A read older than the one held is dropped, but l still applies: it was taken after the held one's.
func (a *runAttention) observeLocked(in *attentionInput, l *attnLease) *attnRun {
	if _, ended := a.forgotten[in.workflowID]; ended {
		return nil
	}
	r := a.runLocked(in.workflowID)
	r.chat, r.name, r.stoppedAt, r.steps, r.healTry = l.chat, l.name, l.stoppedAt, l.steps, l.healTry
	if in.seq == 0 || in.seq >= r.in.seq {
		r.in = *in
		if in.reply.OK && in.reply.State != nil && in.reply.State.Status != string(marotte.RunStatusPaused) {
			r.healingSince = time.Time{}
		}
	}
	a.reclassifyLocked(r, a.now())
	return r
}

// recompute classifies a run again from the cell's held read.
func (a *runAttention) recompute(workflowID string) {
	a.refresh([]string{workflowID})
}

// refresh classifies each run of ids again from its cell's held read, then schedules each chat's outbox once: an
// outbox's due time reads every run of its chat, so scheduling it per run is quadratic in the chat's runs.
func (a *runAttention) refresh(ids []string) {
	if a == nil || a.host == nil {
		return
	}
	type held struct {
		l  attnLease
		in attentionInput
	}
	reads := make([]held, 0, len(ids))
	for _, id := range ids {
		in, ok := a.host.attentionCell(id)
		if !ok {
			in = attentionInput{workflowID: id}
		}
		l, leased := a.host.attentionLease(id)
		if !leased {
			a.forget(id)
			continue
		}
		reads = append(reads, held{in: in, l: l})
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	chats := map[marotte.ChatID]bool{}
	for i := range reads {
		if r := a.observeLocked(&reads[i].in, &reads[i].l); r != nil && r.chat != "" {
			chats[r.chat] = true
		}
	}
	now := a.now()
	for _, c := range slices.Sorted(maps.Keys(chats)) {
		a.scheduleLocked(c, now)
	}
}

// healing marks a run marotte's heal or restart sweep is resuming, try being the resume's number.
func (a *runAttention) healing(workflowID string, try int) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ended := a.forgotten[workflowID]; ended {
		return
	}
	r := a.runLocked(workflowID)
	if r.healingSince.IsZero() {
		r.healingSince = a.now()
	}
	r.healTry = try
	a.classifyLocked(r)
}

// stopped records that marotte stopped resuming the run, throttled saying it kept pausing on model throttles.
func (a *runAttention) stopped(workflowID string, throttled bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ended := a.forgotten[workflowID]; ended {
		return
	}
	a.runLocked(workflowID).stopThrottled = throttled
}

// healed clears the mark: the resume did not take the run.
func (a *runAttention) healed(workflowID string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	r, ok := a.runs[workflowID]
	if !ok || r.healingSince.IsZero() {
		return
	}
	r.healingSince = time.Time{}
	a.classifyLocked(r)
}

// attnGradeOf is a step's unfinished grade as the grade's caller hands it over: the lease node_complete held (chat and
// name, the only record left of an ended run), whether the grade's trigger knows the run ended, and newest, the
// path's newest turn in the run log, open or closed, once the graded one closed.
type attnGradeOf struct {
	grade    *attnGrade
	chat     marotte.ChatID
	name     string
	nodePath string
	newest   attnTurn
	ended    bool
}

// grade records a step's unfinished grade. An ended run's grade is a frozen line at once: one the trigger knows ended,
// one with no lease, or one forget dropped since the lease was checked.
func (a *runAttention) grade(workflowID string, in *attnGradeOf) {
	if a == nil || a.host == nil {
		return
	}
	held := a.host.attentionHeld(workflowID)
	a.mu.Lock()
	defer a.mu.Unlock()
	g := in.grade
	g.at = a.now()
	_, forgotten := a.forgotten[workflowID]
	if in.ended || !held || forgotten {
		if in.chat != "" {
			a.freezeLocked(in.chat, frozenLine(workflowID, in.name, nodeOfPath(in.nodePath), g, g.at))
		}
		return
	}
	r := a.runLocked(workflowID)
	// A run no read classified yet has no chat, and forget freezes only a run with one.
	r.chat, r.name = cmp.Or(r.chat, in.chat), cmp.Or(r.name, in.name)
	if r.grades == nil {
		r.grades = map[string]*attnGrade{}
	}
	// A newer turn that opened before the grade came supersedes it at once; else a later turn is one past its ordinal.
	g.n, g.superseded = in.newest.n, in.newest.id != "" && g.turnID != "" && in.newest.id != g.turnID
	r.grades[in.nodePath] = g
	a.classifyLocked(r)
}

// nodeOfPath is the node id a step PathKey ends with.
func nodeOfPath(path string) string {
	if parts, err := keyenc.Split(path); err == nil && len(parts) > 0 {
		return parts[len(parts)-1]
	}
	return path
}

// forget drops a run whose lease ended, which no later observe, heal mark or grade brings back until a new lease
// (granted). Its still-owed unfinished steps become frozen lines with the finished-run advice, since a step in the
// run's last node is graded at or after its end.
func (a *runAttention) forget(workflowID string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.forgotten[workflowID] = a.now()
	r, ok := a.runs[workflowID]
	if !ok {
		return
	}
	delete(a.runs, workflowID)
	if r.chat == "" {
		return
	}
	b := a.boxLocked(r.chat)
	maps.DeleteFunc(b.owed, func(k string, _ bool) bool { return strings.HasPrefix(k, workflowID+"\x01") })
	for _, it := range itemsOf(r, a.now()) {
		if it.state != workflow.HealthUnfinishedStep || it.step == nil {
			continue
		}
		if g := r.grades[it.slot]; g != nil {
			a.freezeLocked(r.chat, frozenLine(workflowID, r.name, it.step.NodeID, g, a.now()))
		}
	}
}

// granted lifts forget's hold on a run id granted a lease again, as a retry reuses its id.
func (a *runAttention) granted(workflowID string) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	delete(a.forgotten, workflowID)
}

// runAttentionFacts is a run as the health read serves it. health is a copy of the ledger's newest classification
// with every undated state's first sight as its since; next is each listed slot's next move by step PathKey ("" for
// the run's own); head and why are the run's line in a wake's words, "" for a healthy run.
type runAttentionFacts struct {
	next      map[string]string
	head, why string
	health    workflow.RunHealth
	reachable bool
}

// facts is run workflowID as the health read serves it, name naming it before a read did. A run the ledger holds no
// classification of reads as one marotte has not read yet.
func (a *runAttention) facts(workflowID, name string) runAttentionFacts {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	r := a.runs[workflowID]
	if r == nil {
		r = &attnRun{in: attentionInput{workflowID: workflowID}, health: workflow.Health(workflow.Inspect{}, &workflow.HealthFacts{}, now)}
	}
	h := r.health
	h.Steps = slices.Clone(h.Steps)
	if h.State == workflow.HealthUnknown {
		// The steps are the last good read's, which the wake does not offer either (itemsOf).
		h.Steps, h.Lead = nil, -1
	}
	for _, s := range slotsOf(&h) {
		first := r.seen[baseKey(s.slot, s.state, s.disc)]
		switch {
		case s.step != nil && s.step.Since.IsZero():
			s.step.Since = first
		case s.step == nil && h.Since.IsZero():
			h.Since = first
		}
	}
	if h.Lead >= 0 && h.Since.IsZero() {
		h.Since = h.Steps[h.Lead].Since
	}
	f := runAttentionFacts{health: h, next: nextOf(r, &h), reachable: r.in.reachable}
	if h.State != workflow.HealthHealthy {
		it, more := leadItem(&h)
		f.head, f.why = lineParts(workflowID, cmp.Or(r.name, name), h.Why, &it, more, now)
	}
	return f
}

// leadItem is the state a run's line names, its lead step's or its own, and how many other steps call on the chat;
// a throttled step calls on nobody.
func leadItem(h *workflow.RunHealth) (it attnItem, more int) {
	it = attnItem{state: h.State, since: h.Since}
	if h.Lead >= 0 {
		st := &h.Steps[h.Lead]
		it.step, it.state, it.since = st, st.State, st.Since
	}
	if !h.Owner && h.State != workflow.HealthUnknown {
		for i := range h.Steps {
			if s := h.Steps[i].State; i != h.Lead && s != workflow.HealthHealthy && s != workflow.HealthThrottled {
				more++
			}
		}
	}
	return it, more
}

// frozenLines is the ended runs' lines chat's outbox still owes, every chat's when chat is "".
func (a *runAttention) frozenLines(chat marotte.ChatID) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, c := range slices.Sorted(maps.Keys(a.boxes)) {
		if chat == "" || c == chat {
			for _, f := range a.boxes[c].frozen {
				out = append(out, f.line)
			}
		}
	}
	return out
}

func (a *runAttention) runLocked(workflowID string) *attnRun {
	r, ok := a.runs[workflowID]
	if !ok {
		r = &attnRun{in: attentionInput{workflowID: workflowID}, seen: map[string]time.Time{}, delivered: map[string]string{}}
		a.runs[workflowID] = r
	}
	return r
}

// classifyLocked runs workflow.Health over what the ledger holds of r, dates each state entry's first sight, clears
// the delivered key of every slot that went healthy, and schedules the chat's outbox.
func (a *runAttention) classifyLocked(r *attnRun) {
	now := a.now()
	a.reclassifyLocked(r, now)
	if r.chat != "" {
		a.scheduleLocked(r.chat, now)
	}
}

// reclassifyLocked is classifyLocked short of scheduling the outbox. A grade is superseded once the run log holds a
// turn on its path, open or already closed, opened after the graded one.
func (a *runAttention) reclassifyLocked(r *attnRun, now time.Time) {
	f := workflow.HealthFacts{
		AutoResumeStoppedAt: r.stoppedAt, HealingSince: r.healingSince, HealTry: r.healTry,
		Asks: r.in.asks, Reachable: r.in.reachable, ReadFailed: r.in.readFailed, Gone: r.in.gone, Launched: r.chat != "",
		Steps: map[string]workflow.StepFacts{}, ProgressAt: r.steps.progressAt,
	}
	if s := r.in.reply.State; s != nil {
		f.InterruptedPause = resumablePause(s.PauseReason, nil)
	}
	maps.Copy(f.Steps, r.steps.live)
	for path, g := range r.grades {
		sf := f.Steps[path]
		sf.Grade = &workflow.StepGrade{
			At: g.at, Kind: g.kind, TurnID: g.turnID, ToldAt: g.toldAt,
			Superseded: g.superseded || r.steps.newest[path].n > g.n,
		}
		f.Steps[path] = sf
	}
	r.health = workflow.Health(r.in.reply, &f, now)
	touched := map[string]bool{}
	slots := map[string]bool{}
	for _, s := range slotsOf(&r.health) {
		base := baseKey(s.slot, s.state, s.disc)
		touched[base] = true
		slots[s.slot] = true
		if _, ok := r.seen[base]; !ok {
			r.seen[base] = now
		}
	}
	maps.DeleteFunc(r.seen, func(k string, _ time.Time) bool { return !touched[k] })
	maps.DeleteFunc(r.delivered, func(slot, _ string) bool { return !slots[slot] })
	if r.chat != "" {
		a.noteOwedLocked(r, now)
	}
}

// noteOwedLocked records r's owed items on its chat's outbox; an item owed for the first time puts a re-delivery
// backoff back at its first wait.
func (a *runAttention) noteOwedLocked(r *attnRun, now time.Time) {
	b := a.boxLocked(r.chat)
	prefix := r.in.workflowID + "\x01"
	owedNow := map[string]bool{}
	for _, it := range itemsOf(r, now) {
		k := prefix + it.key
		owedNow[k] = true
		if !b.owed[k] && !b.nextAt.IsZero() {
			b.attempt, b.nextAt = 1, earlier(b.nextAt, now.Add(attentionBackoffBase))
		}
	}
	maps.DeleteFunc(b.owed, func(k string, _ bool) bool { return strings.HasPrefix(k, prefix) && !owedNow[k] })
	maps.Copy(b.owed, owedNow)
}

// attnSlot is one non-healthy slot of a run: a step's, or the run's own ("").
type attnSlot struct {
	step  *workflow.StepHealth
	slot  string
	disc  string
	state workflow.HealthState
}

func slotsOf(h *workflow.RunHealth) []attnSlot {
	var out []attnSlot
	if h.Lead < 0 && h.State != workflow.HealthHealthy {
		out = append(out, attnSlot{slot: "", state: h.State, disc: h.Key})
	}
	for i := range h.Steps {
		if st := &h.Steps[i]; st.State != workflow.HealthHealthy {
			out = append(out, attnSlot{step: st, slot: st.PathKey, state: st.State, disc: st.Key})
		}
	}
	return out
}

func baseKey(slot string, state workflow.HealthState, disc string) string {
	return slot + "\x00" + string(state) + "\x00" + disc
}

// itemsOf is what r's launching chat is owed now: no item while the run is in an owner state; for an unreadable run
// its own slot alone, after attentionUnknownAfter; else each step's waking state and the run's own engine pause.
func itemsOf(r *attnRun, now time.Time) []attnItem {
	h := &r.health
	if r.chat == "" || h.Owner {
		return nil
	}
	var out []attnItem
	for _, s := range slotsOf(h) {
		if h.State == workflow.HealthUnknown && s.step != nil {
			continue
		}
		if it, owed := itemOf(r, &s, now); owed {
			out = append(out, it)
		}
	}
	return out
}

// itemOf is slot s's item, owed when its state wakes, it is due (a state that wakes at entry is due at once) and its
// key was not delivered to the slot.
func itemOf(r *attnRun, s *attnSlot, now time.Time) (attnItem, bool) {
	base := baseKey(s.slot, s.state, s.disc)
	seen := r.seen[base]
	it := attnItem{key: base, slot: s.slot, state: s.state, step: s.step, since: seen, dueAt: seen.Add(attentionCoalesce)}
	if s.disc == "" {
		it.key += stamp(seen)
	}
	switch {
	case s.step != nil && !s.step.Since.IsZero():
		it.since = s.step.Since
	case s.step == nil && !r.health.Since.IsZero():
		it.since = r.health.Since
	}
	timed := true
	switch s.state {
	case workflow.HealthParkedSilently, workflow.HealthEnginePaused, workflow.HealthUnfinishedStep:
		timed = false
	case workflow.HealthHung:
		it.dueAt = s.step.LastAt.Add(workflow.DefaultHungAfter)
	case workflow.HealthWaitingOnParent:
		it.key, it.dueAt = base+"\x00renudge", seen.Add(attentionRenudge)
	case workflow.HealthUnknown:
		it.dueAt = seen.Add(attentionUnknownAfter)
	default:
		return attnItem{}, false
	}
	if r.delivered[s.slot] == it.key || (timed && now.Before(it.dueAt)) {
		return attnItem{}, false
	}
	return it, true
}

func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func (a *runAttention) boxLocked(chat marotte.ChatID) *attnOutbox {
	b, ok := a.boxes[chat]
	if !ok {
		b = &attnOutbox{inflight: map[string]*attnDelivery{}, early: map[string]marotte.TurnOutcome{}, owed: map[string]bool{}}
		a.boxes[chat] = b
	}
	return b
}

// runOwed is one run's owed items no other wake in flight carries.
type runOwed struct {
	r     *attnRun
	id    string
	items []attnItem
}

// unsentLocked is what chat is owed that no wake in flight carries, except the waiting wake replace names, whose text
// a new wake replaces.
func (a *runAttention) unsentLocked(chat marotte.ChatID, b *attnOutbox, replace string, now time.Time) ([]runOwed, []attnFrozen) {
	carried, held := carriedBy(b, replace)
	var runs []runOwed
	for _, id := range slices.Sorted(maps.Keys(a.runs)) {
		r := a.runs[id]
		if r.chat != chat {
			continue
		}
		items := slices.DeleteFunc(itemsOf(r, now), func(it attnItem) bool { return carried[id+"\x01"+it.key] })
		if len(items) > 0 {
			runs = append(runs, runOwed{r: r, id: id, items: items})
		}
	}
	var frozen []attnFrozen
	if b != nil {
		frozen = slices.DeleteFunc(slices.Clone(b.frozen), func(f attnFrozen) bool { return held[f.id] })
	}
	return runs, frozen
}

// carriedBy is the run items, by run and key, and the frozen lines the outbox's wakes in flight carry, except.
func carriedBy(b *attnOutbox, except string) (carried map[string]bool, held map[uint64]bool) {
	carried, held = map[string]bool{}, map[uint64]bool{}
	if b == nil {
		return carried, held
	}
	for id, d := range b.inflight {
		if id == except {
			continue
		}
		for _, c := range d.carried {
			carried[c.workflowID+"\x01"+c.key] = true
		}
		for _, f := range d.frozen {
			held[f] = true
		}
	}
	return carried, held
}

// dueLocked is when chat's outbox delivers next, false for never: on its re-delivery backoff, else once its earliest
// owed item not carried by a wake in flight is due, never before notBefore or blockedUntil.
func (a *runAttention) dueLocked(chat marotte.ChatID, now time.Time) (time.Time, bool) {
	b := a.boxes[chat]
	if b != nil && (b.sending || (b.followUp && len(b.inflight) > 0)) {
		return time.Time{}, false
	}
	runs, frozen := a.unsentLocked(chat, b, "", now)
	var due time.Time
	soonest := func(at time.Time) {
		if due.IsZero() || at.Before(due) {
			due = at
		}
	}
	for _, ro := range runs {
		for _, it := range ro.items {
			soonest(it.dueAt)
		}
	}
	for _, f := range frozen {
		soonest(f.dueAt)
	}
	if due.IsZero() {
		return time.Time{}, false
	}
	if b != nil {
		if !b.nextAt.IsZero() {
			due = b.nextAt
		}
		due = later(due, b.notBefore)
	}
	return later(due, a.blockedUntil), true
}

// scheduleLocked arms the ledger's one timer for chat's next delivery, when it is sooner than the one armed.
func (a *runAttention) scheduleLocked(chat marotte.ChatID, now time.Time) {
	due, ok := a.dueLocked(chat, now)
	if b := a.boxes[chat]; !ok && b != nil && !b.sending && len(b.inflight) == 0 {
		// Nothing is owed any more: a later item starts over at the first wait.
		b.attempt, b.nextAt, b.warned = 0, time.Time{}, false
	}
	if !ok || a.host == nil || (a.timer != nil && !a.timerAt.After(due)) {
		return
	}
	if a.timer != nil {
		a.timer.Stop()
	}
	a.timerAt = due
	a.timer = a.host.attentionAfter(max(due.Sub(now), 0), func() {
		a.mu.Lock()
		a.timer = nil
		a.mu.Unlock()
		a.deliverDue()
	})
}

// deliverDue starts the delivery of every outbox that is due, each on its own goroutine.
func (a *runAttention) deliverDue() {
	if a == nil || a.host == nil {
		return
	}
	a.mu.Lock()
	now := a.now()
	var due []marotte.ChatID
	for _, chat := range a.chatsLocked() {
		if at, ok := a.dueLocked(chat, now); ok && !now.Before(at) {
			a.boxLocked(chat).sending = true
			due = append(due, chat)
		} else if ok {
			a.scheduleLocked(chat, now)
		}
	}
	a.mu.Unlock()
	for _, chat := range due {
		if !a.host.attentionGo(func() { a.deliver(chat) }) {
			a.mu.Lock()
			a.boxLocked(chat).sending = false
			a.mu.Unlock()
		}
	}
}

// chatsLocked is every chat a run names or an outbox still owes, sorted.
func (a *runAttention) chatsLocked() []marotte.ChatID {
	chats := map[marotte.ChatID]bool{}
	for _, r := range a.runs {
		if r.chat != "" {
			chats[r.chat] = true
		}
	}
	for chat, b := range a.boxes {
		if len(b.frozen) > 0 || !b.nextAt.IsZero() {
			chats[chat] = true
		}
	}
	return slices.Sorted(maps.Keys(chats))
}

// deliver wakes chat with what it is owed, recomputed first: one Notify, which replaces the text of an in-flight wake
// still waiting on the list or else places a new one. While kiro-cli holds a wake unread it waits for the read
// (read) or the wake's end instead, since a notify then adds nothing.
func (a *runAttention) deliver(chat marotte.ChatID) {
	a.mu.Lock()
	var ids []string
	for id, r := range a.runs {
		if r.chat == chat {
			ids = append(ids, id)
		}
	}
	a.mu.Unlock()
	for _, id := range ids {
		a.recompute(id)
	}
	a.mu.Lock()
	b := a.boxLocked(chat)
	inflight := slices.Sorted(maps.Keys(b.inflight))
	seq := b.readSeq
	a.mu.Unlock()
	replace, unread := "", false
	for _, id := range inflight {
		switch a.host.attentionEntry(chat, id) {
		case attnEntryWaiting:
			replace = cmp.Or(replace, id)
		case attnEntryUnread:
			unread = true
		case attnEntryCarried, attnEntryGone:
		}
	}
	a.mu.Lock()
	b = a.boxLocked(chat)
	if unread {
		b.sending = false
		a.holdLocked(chat, b, seq)
		a.mu.Unlock()
		return
	}
	if b.inflight[replace] == nil {
		replace = ""
	}
	text, d := a.buildLocked(chat, b, replace)
	if text == "" {
		b.sending = false
		if len(b.inflight) == 0 {
			b.attempt, b.nextAt, b.warned = 0, time.Time{}, false
		}
		a.mu.Unlock()
		slog.Debug("run attention: nothing is owed to the chat any more", "chat_id", chat)
		return
	}
	b.replacing, b.replaceClosed, b.replaceOutcome = replace, false, ""
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), clientRequestBudget)
	rcpt, err := a.host.attentionNotify(ctx, chat, text)
	cancel()
	a.mu.Lock()
	defer a.mu.Unlock()
	b = a.boxLocked(chat)
	if err != nil {
		a.refusedLocked(chat, b, d, err)
	} else {
		a.placedLocked(chat, b, d, rcpt, seq)
	}
	b.sending, b.replacing, b.replaceClosed, b.replaceOutcome = false, "", false, ""
	clear(b.early)
	a.scheduleLocked(chat, a.now())
}

// holdLocked has chat's owed items wait while kiro-cli holds a wake unread, unless the chat read one since seq.
func (a *runAttention) holdLocked(chat marotte.ChatID, b *attnOutbox, seq uint64) {
	if b.readSeq == seq {
		b.followUp = true
		return
	}
	a.scheduleLocked(chat, a.now())
}

// read is the chat's agent reading a wake kiro-cli held as a steer: what waited on it can go now.
func (a *runAttention) read(chat marotte.ChatID) {
	if a == nil {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.boxLocked(chat)
	b.readSeq++
	b.followUp = false
	a.scheduleLocked(chat, a.now())
}

// placedLocked records a Notify's receipt: a new wake, a replaced one's new carried keys, or a hold while the earlier
// wake is unread. A receipt naming a replaced entry whose close already came means the replace landed first, so that
// close ended this text: a settling one marks d's keys delivered, and any other already backed off.
func (a *runAttention) placedLocked(chat marotte.ChatID, b *attnOutbox, d *attnDelivery, rcpt command.NotifyReceipt, seq uint64) {
	if rcpt.MessageID == b.replacing && b.replaceClosed {
		slog.Debug("run attention: the wake a notify replaced ended first", "chat_id", chat, "entry", rcpt.MessageID,
			"outcome", string(b.replaceOutcome))
		if attentionSettles(b.replaceOutcome) {
			a.markDeliveredLocked(b, d)
			a.classifyChatLocked(chat)
		}
		return
	}
	b.nextAt = time.Time{}
	switch have := b.inflight[rcpt.MessageID]; {
	case rcpt.Held:
		a.holdLocked(chat, b, seq)
		return
	case have != nil:
		have.carried, have.frozen = d.carried, d.frozen
	default:
		d.entryID = rcpt.MessageID
		b.inflight[d.entryID] = d
	}
	if o, ok := b.early[rcpt.MessageID]; ok {
		delete(b.early, rcpt.MessageID)
		a.closedLocked(chat, b, rcpt.MessageID, o)
	}
}

// refusedLocked acts on a Notify refusal: a chat that is gone drops what it is owed, and any other refusal keeps it
// owed on the backoff.
func (a *runAttention) refusedLocked(chat marotte.ChatID, b *attnOutbox, d *attnDelivery, err error) {
	runs := carriedRuns(d)
	switch command.ClassifyNotifyError(err) {
	case command.NotifyUnknownChat, command.NotifySessionClosed, command.NotifyBotClosed:
		slog.Info("run attention: the launching chat is closed or gone; its wake is dropped",
			"chat_id", chat, "workflow_ids", runs, "error", err)
		a.markDeliveredLocked(b, d)
		return
	case command.NotifyBadText:
		slog.Error("run attention: the notify door refused a wake's text; the wake is dropped", "chat_id", chat,
			"workflow_ids", runs, "error", err)
		a.markDeliveredLocked(b, d)
		return
	case command.NotifyFailed:
		slog.Error("run attention: a wake could not be placed", "chat_id", chat, "workflow_ids", runs, "error", err)
	case command.NotifyRetryLater:
		slog.Debug("run attention: the chat cannot take a wake yet", "chat_id", chat, "error", err)
	}
	a.backoffLocked(chat, b, "", runs)
}

// block holds every chat's wakes after a turn failed on what only a person can clear, since the next one fails the same
// way: until unblock, at the latest until the account's credits reset.
func (a *runAttention) block() {
	a.mu.Lock()
	now := a.now()
	if a.blockedUntil.After(now) {
		a.mu.Unlock()
		return
	}
	until := now.Add(attentionBlockedMax)
	a.blockedUntil = until
	a.mu.Unlock()
	slog.Warn("run attention: the credits are used up or nobody is signed in; wakes wait until that changes")
	a.host.attentionGo(func() {
		reset, err := a.host.attentionCreditsReset()
		if err != nil {
			slog.Info("run attention: the day the credits reset is not known", "error", err)
			return
		}
		if !reset.After(now) {
			// The reset has a day and no hour, so it may still be ahead on its own day.
			reset = now.Truncate(24 * time.Hour).Add(24 * time.Hour)
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.blockedUntil.Equal(until) {
			a.blockedUntil = reset
		}
	})
}

// unblock ends block's hold: a turn completed, or the sign-in can be answered again. Each chat's backoff still spaces
// its wakes, so another chat's success costs no burst.
func (a *runAttention) unblock() {
	if a == nil {
		return
	}
	a.mu.Lock()
	held := !a.blockedUntil.IsZero()
	a.blockedUntil = time.Time{}
	a.mu.Unlock()
	if held {
		slog.Info("run attention: wakes go again")
		a.deliverDue()
	}
}

// closed is the end of an attention entry on chat's run list (effAttentionClosed).
func (a *runAttention) closed(chat marotte.ChatID, entryID string, outcome marotte.TurnOutcome) {
	if a == nil {
		return
	}
	if outcome == attnNeedsPerson {
		a.block()
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	b := a.boxLocked(chat)
	if _, ok := b.inflight[entryID]; !ok {
		// Only the Notify out can name an entry the ledger does not hold yet.
		if b.sending && len(b.early) < attentionMaxLines {
			b.early[entryID] = outcome
		}
		return
	}
	a.closedLocked(chat, b, entryID, outcome)
	a.scheduleLocked(chat, a.now())
}

func (a *runAttention) closedLocked(chat marotte.ChatID, b *attnOutbox, entryID string, outcome marotte.TurnOutcome) {
	d := b.inflight[entryID]
	delete(b.inflight, entryID)
	if entryID == b.replacing {
		b.replaceClosed, b.replaceOutcome = true, outcome
	}
	if !attentionSettles(outcome) {
		slog.Info("run attention: a wake's turn did not settle; it is re-delivered", "chat_id", chat, "entry", entryID,
			"outcome", string(outcome), "attempt", b.attempt+1)
		b.followUp = false
		a.backoffLocked(chat, b, entryID, carriedRuns(d))
		return
	}
	slog.Debug("run attention: a wake settled", "chat_id", chat, "entry", entryID, "outcome", string(outcome))
	a.markDeliveredLocked(b, d)
	b.attempt, b.nextAt, b.warned, b.followUp = 0, time.Time{}, false, false
	b.notBefore = a.now().Add(attentionCoalesce)
	a.classifyChatLocked(chat)
}

func (a *runAttention) classifyChatLocked(chat marotte.ChatID) {
	for _, r := range a.runs {
		if r.chat == chat {
			a.classifyLocked(r)
		}
	}
}

// markDeliveredLocked records every state entry d carried as told, and drops the frozen lines it carried.
func (a *runAttention) markDeliveredLocked(b *attnOutbox, d *attnDelivery) {
	for _, c := range d.carried {
		r, ok := a.runs[c.workflowID]
		if !ok {
			continue
		}
		r.delivered[c.slot] = c.key
		if g := r.grades[c.slot]; c.grade && g != nil && g.toldAt.IsZero() {
			g.toldAt = a.now()
		}
	}
	b.frozen = slices.DeleteFunc(b.frozen, func(f attnFrozen) bool { return slices.Contains(d.frozen, f.id) })
}

// backoffLocked schedules a re-delivery: 60 s after the first failure, doubling to 960 s, then every 960 s while an
// item is owed. b.attempt counts the failed sends, so the fifth re-delivery's failure is the sixth.
func (a *runAttention) backoffLocked(chat marotte.ChatID, b *attnOutbox, entryID string, runs []string) {
	b.attempt++
	wait := min(attentionBackoffBase<<min(b.attempt-1, 5), attentionBackoffCap)
	b.nextAt = a.now().Add(wait)
	if b.attempt == attentionWarnAt+1 && !b.warned {
		b.warned = true
		slog.Warn("a launching chat has not taken a run-attention wake for 31 minutes", "chat_id", chat,
			"entry", entryID, "workflow_ids", runs)
	}
}

func carriedRuns(d *attnDelivery) []string {
	var out []string
	for _, c := range d.carried {
		if !slices.Contains(out, c.workflowID) {
			out = append(out, c.workflowID)
		}
	}
	return out
}

func (a *runAttention) freezeLocked(chat marotte.ChatID, line string) {
	a.frozenSeq++
	now := a.now()
	b := a.boxLocked(chat)
	b.frozen = append(b.frozen, attnFrozen{id: a.frozenSeq, line: line, dueAt: now.Add(attentionCoalesce)})
	a.scheduleLocked(chat, now)
}

// buildLocked is chat's wake text and what it carries: one line per run with an owed item, each run's highest by the
// step precedence, then the frozen ended-run lines. Items another wake in flight carries are left out, except those
// of the waiting wake replace names, whose text this one replaces. "" when nothing is owed.
func (a *runAttention) buildLocked(chat marotte.ChatID, b *attnOutbox, replace string) (string, *attnDelivery) {
	now := a.now()
	runs, frozen := a.unsentLocked(chat, b, replace, now)
	d := &attnDelivery{}
	lines := make([]string, 0, len(runs)+len(frozen))
	for _, ro := range runs {
		items := ro.items
		slices.SortStableFunc(items, func(x, y attnItem) int { return cmp.Compare(x.state.Precedence(), y.state.Precedence()) })
		for _, it := range items {
			grade := it.state == workflow.HealthUnfinishedStep
			d.carried = append(d.carried, attnCarry{workflowID: ro.id, slot: it.slot, key: it.key, grade: grade})
		}
		lines = append(lines, runLine(ro.id, ro.r, &items[0], len(items)-1, now))
	}
	for _, f := range frozen {
		d.frozen = append(d.frozen, f.id)
		lines = append(lines, f.line)
	}
	if len(lines) == 0 {
		return "", d
	}
	return wakeText(lines, a.detailsLocked(chat)), d
}

// detailsLocked is the wake's last line, which names the health read of chat; "" with no server address.
func (a *runAttention) detailsLocked(chat marotte.ChatID) string {
	if a.serverAddr == "" {
		return ""
	}
	return `Details: curl -s "` + a.serverAddr + "/api/runs/health?chat=" + string(chat) + `"`
}

// wakeText is the wake: its opening line, which counts the runs, at most attentionMaxLines lines, then details.
func wakeText(lines []string, details string) string {
	var sb strings.Builder
	sb.WriteString(wakeLead)
	n := len(lines)
	if n == 1 {
		sb.WriteString("1 of your workflow runs needs attention.")
	} else {
		sb.WriteString(strconv.Itoa(n) + " of your workflow runs need attention.")
	}
	for _, l := range lines[:min(n, attentionMaxLines)] {
		sb.WriteString("\n" + l)
	}
	if n > attentionMaxLines {
		sb.WriteString("\nand " + strconv.Itoa(n-attentionMaxLines) + " more")
		if details != "" {
			sb.WriteString(", which the read below lists")
		}
	}
	if details != "" {
		sb.WriteString("\n" + details)
	}
	return sb.String()
}

// runLine is a run's line for its highest owed item: "- <id> (<name>): <state> since <time>: <why>" (lineParts).
func runLine(id string, r *attnRun, it *attnItem, more int, now time.Time) string {
	head, why := lineParts(id, r.name, r.health.Why, it, more, now)
	if why == "" {
		return head
	}
	return head + ": " + why
}

// lineParts is a line's head and its why, which together fit attentionLineBytes. Untrusted values are made one line
// with no context mention, and the line passes the notify door's own text check: a quote that fails it is dropped,
// and a why that still fails is dropped ("").
func lineParts(id, name, runWhy string, it *attnItem, more int, now time.Time) (head, why string) {
	head = "- " + id
	if n := attnClean(name, 64); n != "" {
		head += " (" + n + ")"
	}
	head += ": " + strings.ReplaceAll(string(it.state), "_", " ") + " since " + attnTime(it.since, now)
	why, quote := runWhy, ""
	if st := it.step; st != nil {
		why = "step " + attnClean(st.NodeID, 64) + ": " + st.Why
		if st.State == workflow.HealthParkedSilently {
			quote = attnClean(st.Quote, attentionQuoteBytes)
		}
	}
	why = attnClean(why, attentionLineBytes)
	if it.state == workflow.HealthUnfinishedStep {
		why += "; the health read's next field has the call"
	}
	if more > 0 {
		why += "; " + strconv.Itoa(more) + " more " + plural(more, "step needs", "steps need") + " attention"
	}
	if quote != "" {
		if withQuote := why + `; its last words: "` + quote + `"`; len(head)+2+len(withQuote) <= attentionLineBytes &&
			command.CheckNotifyText(head+": "+withQuote) == nil {
			return head, withQuote
		}
	}
	why = attnClean(why, attentionLineBytes-len(head)-2)
	if command.CheckNotifyText(head+": "+why) != nil {
		return head, ""
	}
	return head, why
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// attnClean makes s one line of at most n bytes with no context-mention token. The rewrite lengthens the text, so it
// comes before the cap; sanitizing maps runes one for one and cannot form a token.
func attnClean(s string, n int) string {
	s, _ = textsafe.SanitizeSingleLineCapped(strings.ReplaceAll(s, "#[[", "#[ ["), n, "...")
	return strings.TrimSpace(s)
}

// attnTime is a time as a line names it: UTC, with the date when it is not today's.
func attnTime(t, now time.Time) string {
	if t.IsZero() {
		t = now
	}
	t, now = t.UTC(), now.UTC()
	if t.YearDay() == now.YearDay() && t.Year() == now.Year() {
		return t.Format("15:04") + " UTC"
	}
	return t.Format("2006-01-02 15:04") + " UTC"
}

// runResume is how the launching agent resumes a run: kiro-cli's update_workflow has no resume action.
const runResume = "update_workflow update_status running, nodeId omitted"

// runPauseResume is how the launching agent moves a running run's held or stuck step: kiro-cli retries it on resume.
const runPauseResume = "update_workflow update_status paused, then running, nodeId omitted"

// stepEnd is how the launching agent ends a paused step; kiro-cli refuses update_status on a step that is not paused.
const stepEnd = "update_workflow update_status completed or failed and its nodeId"

// stepAnswer is how the launching agent answers a step: a session/prompt must reach the step's own session.
const stepAnswer = "send_message to the step's session (inspect_workflow names it)"

// stateNext is the next move of each state whose advice names no run fact.
var stateNext = map[workflow.HealthState]string{
	workflow.HealthParkedSilently:  "Send the step its next instruction with " + stepAnswer + ", or end it with " + stepEnd + ".",
	workflow.HealthWaitingOnParent: "Answer it with " + stepAnswer + ", or end the step with " + stepEnd + ".",
	workflow.HealthWaitingOnPerson: "A person answers it, in the Run tab or on the request's card; tell the user it waits.",
	workflow.HealthHung: "Read the step's tail; if its open call is stuck, pause then resume the run " +
		"(" + runPauseResume + "), which retries the step; the pause also " +
		"cancels every other step's in-flight turn, which goes on when the run resumes, and rolls back no work already " +
		"done. Or stop the run (update_status aborted).",
	workflow.HealthUnknown: "Read the run with inspect_workflow; if kiro-cli no longer has it, start it again with run_workflow.",
	workflow.HealthAtCap: "A repeat reached its iteration cap: grant it more with update_workflow extend_repeat " +
		"(its nodeId and additionalIterations), or end the loop with update_workflow update_status completed and its nodeId.",
	workflow.HealthHealing: "marotte is resuming the run; read it again in a minute.",
	workflow.HealthThrottled: "The model is rate-limiting the account and the run recovers on its own; nothing to do " +
		"unless it reads engine_paused.",
	workflow.HealthPaused: "Whoever paused it resumes it (" + runResume + ").",
}

// stepEndHeld is what ending a step held in a live parallel does (kirodotdev/Kiro#12281).
const stepEndHeld = stepEnd + ", which completes it without re-running it; its lane still waits for its siblings"

// branchPausedNext is an engine-paused step's next move: kiro-cli holds the branch until its siblings finish.
const branchPausedNext = "Wait for its siblings to finish, then resume the run (" + runResume + "); a resume before they " +
	"finish moves its lane on at once but interrupts every sibling's in-flight turn. Or end the step now with " +
	stepEndHeld + "."

// blockedNext is the next move of a launched run's step whose ask a running sibling blocks: kiro-cli refuses a reply
// then and runs it as a plain turn beside the step (kirodotdev/Kiro#11863).
const blockedNext = "It cannot be answered while a sibling runs: a reply is refused and runs as a plain turn beside it. " +
	"Wait for its siblings to finish, then read the run again and answer it as its next move says; or end it now with " +
	stepEndHeld + "."

// nextOf is the next move of each slot h lists, the full advice beside a line's short one, sanitized to one line.
func nextOf(r *attnRun, h *workflow.RunHealth) map[string]string {
	out := map[string]string{}
	put := func(slot, next string) {
		if next != "" {
			out[slot] = textsafe.SanitizeSingleLineBounded(next, attentionNextBytes)
		}
	}
	if h.Lead < 0 && h.State == workflow.HealthEnginePaused {
		put("", enginePausedNext(r, h.Status))
	} else if h.Lead < 0 {
		put("", stateNext[h.State])
	}
	for i := range h.Steps {
		st := &h.Steps[i]
		switch {
		case st.Grade != "":
			put(st.PathKey, gradeNext(r, st.PathKey))
		case st.State == workflow.HealthEnginePaused && st.Stalled:
			put(st.PathKey, enginePausedNext(r, h.Status))
		case st.State == workflow.HealthEnginePaused:
			put(st.PathKey, branchPausedNext)
		case !st.Blocked || st.State == workflow.HealthPaused: // A paused step is resumed, not answered.
			put(st.PathKey, stateNext[st.State])
		case r.chat != "":
			put(st.PathKey, blockedNext)
		default:
			put(st.PathKey, stateNext[workflow.HealthWaitingOnPerson])
		}
	}
	return out
}

// gradeNext is an unfinished step's next move while its run is live: the note builders' advice.
func gradeNext(r *attnRun, path string) string {
	g := r.grades[path]
	if g == nil {
		return ""
	}
	switch g.kind {
	case workflow.UnfinishedRefused:
		return stepRefusalNoteText(cmp.Or(r.name, "Workflow run"), path, g.refusal)
	case workflow.UnfinishedModelCallLimit:
		return stepModelCallLimitNoteText(cmp.Or(r.name, "Workflow run"), path)
	case workflow.UnfinishedEmptyAnswer:
	}
	return stepEmptyAnswerNoteText(r.in.workflowID, r.name, path, g.sessionID, false)
}

// stalledBranchNext is a stalled throttled step's next move while its run runs.
const stalledBranchNext = "Pause then resume the run (" + runPauseResume + "), which retries " +
	"the step; the pause interrupts every sibling's in-flight turn, which goes on when the run resumes. Or end the step " +
	"now with " + stepEndHeld + "."

// enginePausedNext is the next move of an engine pause, the run's own or a stalled throttled step's, by the run's
// status. stopThrottled is lost on a restart, so a stop is also read as throttled from the pause the cell holds.
func enginePausedNext(r *attnRun, status string) string {
	if status == string(marotte.RunStatusRunning) {
		if !r.stoppedAt.IsZero() {
			return "marotte stopped resuming the run on its own: it kept pausing again soon after each resume. " +
				stalledBranchNext
		}
		return "No sibling is progressing: " + stalledBranchNext
	}
	if !r.stoppedAt.IsZero() {
		s := r.in.reply.State
		throttled := r.stopThrottled || (s != nil && workflow.ThrottleCode(s.Pause.DetailCode))
		return autoResumeStopNoteText(r.in.workflowID, r.name, throttled)
	}
	return "Resume the run (" + runResume + ") once its cause is cleared, or stop it (update_status aborted)."
}

// frozenLine is an ended run's unfinished step's line, with the finished-run advice: update_workflow can no longer
// replace a finished run's steps.
func frozenLine(workflowID, name, node string, g *attnGrade, now time.Time) string {
	head := "- " + workflowID
	if n := attnClean(name, 64); n != "" {
		head += " (" + n + ")"
	}
	head += ": unfinished step since " + attnTime(g.at, now) + ": step " + attnClean(node, 64) + ": "
	var why string
	switch g.kind {
	case workflow.UnfinishedRefused:
		why = "was declined by the model; the run has finished, so change its prompt or model and start a new run with run_workflow"
	case workflow.UnfinishedModelCallLimit:
		why = "stopped at its model-call limit; the run has finished, so start a new run with run_workflow that re-runs its work"
	default:
		why = "ended on an empty model answer; the run has finished, so start a new run with run_workflow that re-runs its work"
	}
	return attnClean(head+why, attentionLineBytes)
}
