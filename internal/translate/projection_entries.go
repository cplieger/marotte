package translate

// The ENTRY projection: a chat's turn log rebuilt from a `session/load` replay. A compaction
// separator closes no turn, a resent steer is not inferred, and a user row settles at its
// arrival position.

import (
	"cmp"
	"encoding/json"
	"log/slog"
	"maps"
	"slices"
	"strings"

	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rpcerr"
	"github.com/cplieger/marotte/internal/turnlog"
)

// ProjectedTurn is one turn as the replay describes it, entries in KAS order with Seq
// unassigned (the merge assigns positions). The merge's rule-one key is the turn_open prompt
// id: KAS's record id for the opening user row.
type ProjectedTurn struct {
	// Tag is the userMessageTag its turn_start echoed: the marotte turn id a chat prompt sent. Never persisted.
	Tag     string
	Entries []marotte.Entry
}

// boundaryRecovered is a replayed bracket's boundarySource when KAS synthesized it because its
// record holds none: a recovered turn_end is KAS's guess (cancelled), never a seen end.
const boundaryRecovered = "recovered"

// replaySteerSource is `_meta.kiro.source` on all four steering shapes: it marks the CHANNEL,
// so the workflow-progress and empty-boundary drops must run before it decides anything.
const replaySteerSource = "steer"

// subagentInvocationKind is `_meta.kiro.kind` on the tool_call that starts a delegate, filed
// in the issuer's lane; the stamp alone cannot say so.
const subagentInvocationKind = "agent-subtask"

// replayInvocationSuffix is what KAS's session record appends to an invocation's live tool call
// id, and its completion is renamed to the same id on replay; trimmed, the replayed card pairs
// with the live one by id.
const replayInvocationSuffix = "-sub-agent-start"

// laneSay is the say one lane is still accumulating: its entry id and its kind, so a
// thinking delta arriving over an open text say is treated as the barrier it is.
type laneSay struct {
	id   string
	kind marotte.EntryKind
}

// projectedFacts are the open turn's turn_close inputs, held because turn_completion arrives
// before the turn_end the close keys on.
type projectedFacts struct {
	// conclusion is the turn_end's; nil means no turn_end reached this turn (merge rule 4 closes it).
	conclusion *marotte.TurnConclusion
	// refusal is first-wins, like the live turn's: the tagged chunk latches it, and
	// turn_end's stopDetails fills it only for a turn whose chunk carried none.
	refusal *marotte.RefusalInfo
	// engine is the replayed display_error, last write winning like the live latch.
	engine *displayErrorBlock
	// footer is the asks, request ids, breakdown, first output, recoveries and steering, the
	// live turn's own accumulator applied to the replayed frames.
	footer    turnlog.Facts
	credits   float64
	elapsedMs float64
	// endTs is the turn_end's own timestamp, zero when it carried none.
	endTs int64
}

// EntryProjection accumulates a replayed transcript as entries. Not safe for
// concurrent use; one belongs to one in-flight `session/load`.
type EntryProjection struct {
	newID func() string
	// prompt is the user row the next turn opens with, and its ID is the merge's
	// rule-one key.
	prompt *marotte.EntryPrompt
	// sayAt maps a say id to its entry's index in cur and sayText to its text, so a later delta
	// EXTENDS that entry: two entries under one id would give the merge two candidates for a key.
	sayAt   map[string]int
	sayText map[string]string
	// carry is the marker filter's withheld tail per lane, carrySay the say it belongs to.
	carry    map[string]string
	carrySay map[string]string
	// minted holds the say ids sayIDFor made up for id-less deltas.
	minted map[string]bool
	// calls maps each tool_call the turn filed to the lane its result belongs in, fixed at the create frame.
	calls map[string]string
	// callTools is each unsettled call's tool, which its hook refusal's intercept must name, and whether any frame
	// showed it reached a terminal.
	callTools map[string]callTool
	// heldCreates are the turn's settled, never-asked creates, held until their terminal update for a hook refusal
	// to file.
	heldCreates map[string]*acpToolCallWire
	// ledger is how far each call of the projection settled, by turn, as a log's (marotte.Settlement).
	ledger *marotte.Settlement
	// jobCalls are the unsettled calls KAS moved into a background job, which the close seals as
	// the live closer does (turnlog.closedResult).
	jobCalls map[string]*marotte.BackgroundJob
	// jobCards maps every job the replay saw to its tool call, across turns, so a notice names its card.
	jobCards map[string]string
	// kasTurns maps each KAS turn id a bracket opened to its projected turn, which a tool frame naming it files in.
	kasTurns map[string]string
	// laneOpen is the say each lane is accumulating, so an id-less delta extends it; cleared when
	// another kind seals the lane.
	laneOpen map[string]laneSay
	// turns are the settled turns, oldest first.
	turns []ProjectedTurn
	// cur is the newest turn's entries, turn_open at index 0. Not moved into turns at the close:
	// content after a turn_end with no turn_start continues that turn.
	cur []marotte.Entry
	// heldSteering is the steering sets replayed between turns, for the next turn to open with.
	heldSteering []heldSteering
	// workDir is the workspace root a projected diff path is made relative to. A plain
	// string keeps the projection dependency-free.
	workDir string
	// curID is the newest turn's id, carried by every entry of it.
	curID string
	// curTag is the newest turn's ProjectedTurn.Tag.
	curTag string
	// curKAS is the newest turn's KAS turn id, "" until a bracket or a tool frame names it.
	curKAS string
	// lane is the lane the newest text or thinking delta arrived in, which is the
	// ISSUER's lane for a subagent invocation: the lane whose text was open when the
	// frame arrived.
	lane string
	// The user row being accumulated. Its identity is its FIRST chunk's, so a row with another id
	// flushes the first.
	userID       string
	userText     string
	userSeverity string
	userSender   string
	facts        projectedFacts
	userTs       int64
	// promptTs is the pending prompt's own timestamp, held beside it because flushUser
	// clears the accumulating row before the next turn_start reads it.
	promptTs int64
	// compactAt is where a summarization_separator landed in cur, or -1. The summary
	// that follows lands there rather than at the tail.
	compactAt int
	// emptySummaries counts this projection's empty-summary compactions: the k in
	// CompactionEntryID's `compaction-empty-<k>`.
	emptySummaries int
	// closed reports that cur's close already ran, so a second turn_end appends no
	// second turn_close — the merge requires one turn_open and one turn_close per turn.
	closed      bool
	userSteer   bool
	userPending bool
}

// NewEntryProjection returns an empty EntryProjection. newID mints unique ids for the bracket
// entries and id-less deltas (injected for determinism); workDir relativizes diff paths.
func NewEntryProjection(newID func() string, workDir string) *EntryProjection {
	return &EntryProjection{
		newID: newID, workDir: workDir, compactAt: -1,
		jobCards: map[string]string{}, kasTurns: map[string]string{}, callTools: map[string]callTool{}, heldCreates: map[string]*acpToolCallWire{}, ledger: marotte.NewSettlement(),
	}
}

func (p *EntryProjection) relPath(ref string) string {
	return relPathIn(p.workDir, ref)
}

// Ingest folds one replayed session/update frame into the projection; unknown kinds, and
// `hook_update` (record-only, no twin to pair on), are ignored.
func (p *EntryProjection) Ingest(kind marotte.ACPUpdateKind, raw json.RawMessage) {
	switch kind {
	case marotte.ACPUpdateSessionInfo:
		p.ingestInfo(raw)
	case marotte.ACPUpdateAgentChunk:
		p.ingestAgentText(raw, marotte.EntryKindText)
	case marotte.ACPUpdateThoughtChunk:
		p.ingestAgentText(raw, marotte.EntryKindThinking)
	case marotte.ACPUpdateToolCall:
		p.ingestToolCall(raw)
	case marotte.ACPUpdateToolUpdate:
		p.ingestToolUpdate(raw)
	default:
		// user_message_chunk's kind constant is outside the ACPUpdate* set.
		if kind == UserChunkKind {
			p.ingestUserText(raw)
		}
	}
}

// Turns closes the newest turn and answers the projected turns as a fresh slice, so
// a caller appending cannot write into the projection's backing array. Idempotent:
// every step below is a no-op once it has run.
func (p *EntryProjection) Turns() []ProjectedTurn {
	p.flushUser()
	// A trailing prompt with no bracket is a turn the process never ran; it is kept because it
	// carries rule one's key.
	if p.prompt != nil {
		p.openTurn()
	}
	if len(p.heldSteering) > 0 {
		p.ensureTurn(marotte.TurnOpenNameWireTurnStart)
		p.drainSteering()
	}
	p.closeTurn()
	p.sealCur()
	return slices.Clone(p.turns)
}

func (p *EntryProjection) ingestUserText(raw json.RawMessage) {
	var c replayChunk
	if json.Unmarshal(raw, &c) != nil {
		return
	}
	// A workflow-progress row also carries the steering source, so this drop leads.
	if isWorkflowProgress(&c.Meta) {
		return
	}
	// The wake it started reads it in its turn's header.
	if isJobCheckIn(&c.Meta) {
		return
	}
	if end, ok := jobNoticeOf(&c.Meta, c.Content.Text); ok {
		end.ToolCallID = p.jobCards[end.JobID]
		p.flushUser()
		p.ensureTurn(marotte.TurnOpenNameEvent)
		p.sealLanes()
		p.appendEntry(marotte.EntryKindJobEnded, marotte.JobEndedID(end.JobID), "", replayTS(c.Meta.Kiro.Timestamp), end)
		return
	}
	// Without this, an empty steering-boundary row would hijack the following prompt's identity
	// and mark the reader's own words as a steer.
	if id := c.Meta.Kiro.MessageID; p.userPending && id != "" && id != p.userID {
		p.flushUser()
	}
	if !p.userPending {
		// On a replayed chunk `_meta.kiro.messageId` is KAS's record id: rule one's key.
		p.userID = c.Meta.Kiro.MessageID
		p.userTs = replayTS(c.Meta.Kiro.Timestamp)
		p.userSteer = c.Meta.Kiro.Source == replaySteerSource
		p.userSeverity = c.Meta.Kiro.Notification.Status
		p.userSender = c.Meta.Kiro.Notification.Sender
	}
	p.userText += c.Content.Text
	p.userPending = true
}

// flushUser settles the accumulated user row: a prompt-class row becomes the NEXT turn's
// turn_open.prompt; a steer row is an entry at its own arrival (queue) position.
func (p *EntryProjection) flushUser() {
	if !p.userPending {
		return
	}
	text, id, ts := p.userText, p.userID, p.userTs
	steer, severity, sender := p.userSteer, p.userSeverity, p.userSender
	p.userText, p.userID, p.userTs, p.userSeverity, p.userSender = "", "", 0, "", ""
	p.userSteer, p.userPending = false, false
	// The empty steering-boundary row, which says nothing and opens nothing.
	if text == "" {
		return
	}
	if !steer {
		p.prompt, p.promptTs = &marotte.EntryPrompt{ID: id, Text: text}, ts
		return
	}
	// Lane-less: it settles every lane's carry and lands in the newest turn, after its close when
	// it had ended.
	p.ensureTurn(marotte.TurnOpenNameEvent)
	p.sealLanes()
	// state stays empty; a steer with no record twin is stamped `dropped, restart` by the merge.
	steerRow := marotte.EntrySteer{Text: text, Origin: projectedSteerOrigin(id, sender), Severity: severity}
	if steerRow.Origin.WorkflowMessage() {
		// KAS persists a workflow message's row at the send.
		steerRow.ProducedTs = ts
	}
	p.appendEntry(marotte.EntryKindSteer, id, "", ts, steerRow)
}

// projectedSteerOrigin is a replayed steer's origin from its id (`steer-` is the reader's) and
// KAS's send_message sender; the merge takes the record's origin where it has one.
func projectedSteerOrigin(id, sender string) marotte.SteerOrigin {
	switch {
	case strings.HasPrefix(id, marotte.SteerIDPrefix):
		return marotte.SteerOriginUser
	case sender == senderParent:
		return marotte.SteerOriginParent
	case sender == senderStep:
		return marotte.SteerOriginStep
	case sender == senderPeer:
		return marotte.SteerOriginPeer
	default:
		return marotte.SteerOriginAgent
	}
}

func (p *EntryProjection) ingestAgentText(raw json.RawMessage, kind marotte.EntryKind) {
	var c replayChunk
	if json.Unmarshal(raw, &c) != nil || c.Content.Text == "" {
		return
	}
	p.flushUser()
	p.ensureTurn(marotte.TurnOpenNameWireTurnStart)
	lane := c.Meta.Kiro.AgentSubtaskID
	p.lane = lane
	// markRefusal's rule: the tagged chunk seals the lane and never becomes prose.
	if r := refusalFrom(c.Meta.Kiro.Refusal); r != nil {
		p.sealLane(lane)
		if p.facts.refusal == nil {
			p.facts.refusal = r
		}
		return
	}
	sayID := p.sayIDFor(kind, lane, c.Meta.Kiro.MessageID)
	// Another message, or thinking over text, is a barrier: settle the held carry first so a `[`
	// tail stays off the next say's head. A minted say is no evidence of another message
	// (turnlog.TakeCarry's rule), so its carry joins.
	if held, ok := p.heldSay(lane); ok && (held.kind != kind || (held.id != sayID && !p.minted[held.id])) {
		p.sealLane(lane)
	}
	text := c.Content.Text
	if kind == marotte.EntryKindText {
		// The live marker filter, required here: KAS replays the acks it never scrubbed, so without it
		// the projected text outgrows the record's. The acks are discarded.
		emit, held, _ := stripSteerAcks(p.carry[lane], text)
		p.setCarry(lane, sayID, held)
		text = emit
		if text == "" {
			return
		}
	}
	p.extendSay(kind, sayID, lane, replayTS(c.Meta.Kiro.Timestamp), text)
}

// sayIDFor is the say a delta belongs to (`<uuid>-say`, or `<reasoningActionId>-say` for a
// thought). An id-less frame extends the lane's current say of that kind; only a lane with
// none mints one.
func (p *EntryProjection) sayIDFor(kind marotte.EntryKind, lane, sayID string) string {
	if sayID != "" {
		return sayID
	}
	if held, ok := p.heldSay(lane); ok && held.kind == kind {
		return held.id
	}
	id := p.newID()
	p.minted[id] = true
	return id
}

// heldSay is the say a lane is still accumulating: its open entry, or the say a carry
// belongs to when every byte of it so far was withheld and no entry exists yet.
func (p *EntryProjection) heldSay(lane string) (laneSay, bool) {
	if open, ok := p.laneOpen[lane]; ok {
		return open, true
	}
	if say, ok := p.carrySay[lane]; ok {
		return laneSay{id: say, kind: marotte.EntryKindText}, true
	}
	return laneSay{}, false
}

// extendSay appends delta to the turn's entry for id, opening one if needed: one entry per say
// id per turn, whatever the frame order.
func (p *EntryProjection) extendSay(kind marotte.EntryKind, id, lane string, ts int64, delta string) {
	p.laneOpen[lane] = laneSay{id: id, kind: kind}
	if at, held := p.sayAt[id]; held {
		p.sayText[id] += delta
		p.rewritePayload(at, payloadForSay(kind, p.sayText[id]))
		return
	}
	// The index is recorded AFTER the append: insertEntry shifts every index at or past its own.
	at := len(p.cur)
	if !p.insertEntry(at, kind, id, lane, ts, payloadForSay(kind, delta)) {
		return
	}
	p.sayAt[id], p.sayText[id] = at, delta
}

// payloadForSay is the payload for a text or thinking entry. Two types carrying one
// field, so the kind decides which.
func payloadForSay(kind marotte.EntryKind, text string) any {
	if kind == marotte.EntryKindThinking {
		return marotte.EntryThinking{Text: text}
	}
	return marotte.EntryText{Text: text}
}

func (p *EntryProjection) setCarry(lane, sayID, held string) {
	if held == "" {
		delete(p.carry, lane)
		delete(p.carrySay, lane)
		return
	}
	p.carry[lane] = held
	p.carrySay[lane] = sayID
}

// sealLane settles one lane's carry and closes its say: turnlog.SealDropsSteerCarry owns which
// carry is dropped; anything else returns to its say.
func (p *EntryProjection) sealLane(lane string) {
	held, sayID := p.carry[lane], p.carrySay[lane]
	p.setCarry(lane, "", "")
	if held != "" && !turnlog.SealDropsSteerCarry(held) {
		p.extendSay(marotte.EntryKindText, sayID, lane, 0, held)
	}
	delete(p.laneOpen, lane)
}

// sealLanes seals every lane, which is what a lane-less entry and a turn's close both do
// first. Sorted, so a lane-less entry's own position is deterministic.
func (p *EntryProjection) sealLanes() {
	for _, lane := range slices.Sorted(maps.Keys(p.laneOpen)) {
		p.sealLane(lane)
	}
	for _, lane := range slices.Sorted(maps.Keys(p.carry)) {
		p.sealLane(lane)
	}
}

func (p *EntryProjection) ingestToolCall(raw json.RawMessage) {
	var tc acpToolCallWire
	if json.Unmarshal(raw, &tc) != nil {
		return
	}
	tc.gate()
	tc.ToolCallID = strings.TrimSuffix(tc.ToolCallID, replayInvocationSuffix)
	// The live path's suppression: KAS's log stores the cloud-config fetch it announced.
	if tc.ToolCallID == "" || isInternalTool(tc.Meta.Kiro.ToolID) {
		return
	}
	// Before the ask and lane reads, so a prompt with no turn_start reads its own turn's.
	p.enterTurn()
	// KAS announces a call live only once it runs or awaits approval, and replays the state it recorded
	// at that moment: one replayed already settled reached the live chat as a bare update, which the
	// live fold drops unless a PreToolUse hook refused it, so the create is held for that refusal's
	// update and dropped otherwise. A call that asked was on the live chat with its ask, though KAS
	// records it only once it settled.
	if tc.Status.Terminal() && !p.facts.footer.Asked(tc.ToolCallID) {
		p.ensureTurn(marotte.TurnOpenNameWireTurnStart)
		if parseToolContent(p.relPath, tc.ToolCallID, tc.Content).terminalID != "" {
			p.ledger.NoteRan(p.curID, tc.ToolCallID)
		}
		p.heldCreates[tc.ToolCallID] = &tc
		return
	}
	lane := tc.Meta.Kiro.AgentSubtaskID
	subtask := ""
	if tc.Meta.Kiro.Kind == subagentInvocationKind {
		// An invocation is filed in the ISSUER's lane; its stamp (the DELEGATE's uuid) keys the
		// delegate's own lane.
		lane, subtask = p.lane, tc.Meta.Kiro.AgentSubtaskID
	}
	p.fileCall(&tc, lane, subtask)
}

// fileCall files a replayed create in lane, with the live path's own builder so one frame decodes one way; false when
// the ledger already holds a create or result for the call in this turn.
func (p *EntryProjection) fileCall(tc *acpToolCallWire, lane, subtask string) bool {
	p.flushUser()
	p.ensureTurn(marotte.TurnOpenNameWireTurnStart)
	ts := p.frameTS(tc.Meta.Kiro.Timestamp)
	wire := toolCallFromWire(tc, "", parseToolContent(p.relPath, tc.ToolCallID, tc.Content), ts)
	call := marotte.EntryToolCallOf(&wire)
	call.AgentSubtaskID = subtask
	// A laned entry seals its own lane first.
	p.sealLane(lane)
	if !p.fileTool(p.curID, marotte.EntryKindToolCall, tc.ToolCallID, lane, ts, call) {
		return false
	}
	p.calls[tc.ToolCallID] = lane
	p.callTools[tc.ToolCallID] = callToolOf(&wire)
	return true
}

// enterTurn opens a pending prompt's turn, so a frame after a prompt KAS bracketed with no turn_start reads that turn's
// call maps, never the previous turn's.
func (p *EntryProjection) enterTurn() {
	p.flushUser()
	if p.prompt != nil {
		p.ensureTurn(marotte.TurnOpenNameWireTurnStart)
	}
}

// callTurn is the turn a frame for call id belongs to: the one kasTurn, the frame's KAS turn id, opened, else as the
// live fold picks it, the newest knowing the call (marotte.Settlement.Owner), else the current one. ok is false for a
// frame that files nothing: its named turn never held the call, or the call is final there and the frame repeats it.
func (p *EntryProjection) callTurn(id, kasTurn string) (turn string, ok bool) {
	turn, named := p.kasTurns[kasTurn]
	if !named && kasTurn != "" && p.curID != "" && p.curKAS == "" {
		// A prompt KAS bracketed with no turn_start opened the current turn under no id, so the frame names it.
		turn, named, p.curKAS = p.curID, true, kasTurn
		p.kasTurns[kasTurn] = turn
	}
	if !named {
		if _, held := p.heldCreates[id]; held {
			return p.curID, true
		}
		ids := make([]string, 0, len(p.turns)+1)
		for i := range p.turns {
			ids = append(ids, p.turns[i].Entries[0].Turn)
		}
		if p.curID != "" {
			ids = append(ids, p.curID)
		}
		owner, final, known := p.ledger.Owner(id, ids)
		if !known {
			return p.curID, true
		}
		return owner, !final
	}
	_, final, known := p.ledger.Owner(id, []string{turn})
	return turn, !final && (known || turn == p.curID)
}

// fileRan files a progress frame's terminal for call id of turn as its tool_ran, as the live log does; with no turn
// yet the evidence stays in the ledger.
func (p *EntryProjection) fileRan(turn, id, terminalID string, ts int64) {
	if turn == "" {
		p.ledger.NoteRan(turn, id)
		return
	}
	lane, _, _ := p.callIn(turn, id)
	p.fileTool(turn, marotte.EntryKindToolRan, marotte.ToolRanID(id), lane, ts, marotte.EntryToolRan{TerminalID: terminalID})
}

// noteRan records an update's terminal id as its call's execution evidence in turn.
func (p *EntryProjection) noteRan(turn string, tu *acpToolCallUpdateWire, content toolUpdateContent) {
	switch {
	case content.terminalID == "":
	case tu.Status.Terminal():
		// The frame's result carries the terminal id, as the live fold's does.
		p.ledger.NoteRan(turn, tu.ToolCallID)
	default:
		p.fileRan(turn, tu.ToolCallID, content.terminalID, p.frameTS(tu.Meta.Kiro.Timestamp))
	}
}

// fileHookRefusal files the call of a failed update a PreToolUse hook refused, from its held create merged with the
// update, as the live fileUnannouncedRefusal does. A call any frame showed reaching a terminal ran, so no hook refused
// it; one whose create the ledger already holds files nothing. It reports the call's lane, the refusal and its text,
// or false for any other update.
func (p *EntryProjection) fileHookRefusal(tu *acpToolCallUpdateWire, held *acpToolCallWire, content toolUpdateContent) (lane string, refusal *marotte.HookRefusal, text string, ok bool) {
	if p.ledger.Ran(p.curID, tu.ToolCallID) {
		return "", nil, "", false
	}
	create := refusedCreate(held, tu)
	wire := toolCallFromWire(&create, "", toolUpdateContent{}, 0)
	if refusal, text = hookRefusalOf(tu, content, callToolOf(&wire)); refusal == nil {
		return "", nil, "", false
	}
	lane = refusedLane(&create, p.lane)
	if !p.fileCall(&create, lane, "") {
		return "", nil, "", false
	}
	return lane, refusal, text, true
}

// settledCall is a terminal update's call lane, hook refusal and output in turn; false when it settles no call turn
// holds and no hook refused it.
func (p *EntryProjection) settledCall(turn string, tu *acpToolCallUpdateWire, content toolUpdateContent) (lane string, refusal *marotte.HookRefusal, output string, ok bool) {
	output = toolUpdateOutput("", tu.Status, tu, content)
	if turn != p.curID {
		var tool callTool
		lane, tool, ok = p.callIn(turn, tu.ToolCallID)
		if ok {
			refusal, output = refusalOver(tu, content, tool, output)
		}
		return lane, refusal, output, ok
	}
	held := p.heldCreates[tu.ToolCallID]
	delete(p.heldCreates, tu.ToolCallID)
	if lane, ok = p.calls[tu.ToolCallID]; ok {
		tool := p.callTools[tu.ToolCallID]
		tool.ran = p.ledger.Ran(turn, tu.ToolCallID)
		refusal, output = refusalOver(tu, content, tool, output)
		return lane, refusal, output, true
	}
	// No create in this turn (dropped as internal or settled, or malformed): nothing to settle, unless a hook
	// refused it.
	return p.fileHookRefusal(tu, held, content)
}

// callIn is call id's lane and tool in an earlier projected turn's entries.
func (p *EntryProjection) callIn(turn, id string) (lane string, tool callTool, ok bool) {
	for _, e := range *p.entriesOf(turn) {
		if e.Kind != marotte.EntryKindToolCall || e.ID != id {
			continue
		}
		var c marotte.EntryToolCall
		if json.Unmarshal(e.Payload, &c) != nil {
			return "", tool, false
		}
		tool = callTool{id: c.ToolID, name: c.ToolName, kind: c.Kind, ran: p.ledger.Ran(turn, id)}
		return e.Lane, tool, true
	}
	return "", tool, false
}

// noteJobProgress records a non-terminal update's background job against its call.
func (p *EntryProjection) noteJobProgress(tu *acpToolCallUpdateWire) {
	job := jobFrom(tu.Meta.Kiro.Job)
	if job == nil {
		return
	}
	if _, known := p.calls[tu.ToolCallID]; known {
		p.jobCalls[tu.ToolCallID] = job
	}
	p.jobCards[job.ID] = tu.ToolCallID
}

// A non-terminal update leaves the call open for the close's abort rule.
func (p *EntryProjection) ingestToolUpdate(raw json.RawMessage) {
	var tu acpToolCallUpdateWire
	if json.Unmarshal(raw, &tu) != nil {
		return
	}
	tu.gate()
	tu.ToolCallID = strings.TrimSuffix(tu.ToolCallID, replayInvocationSuffix)
	if tu.ToolCallID == "" {
		return
	}
	p.enterTurn()
	content := updateContent(p.relPath, &tu)
	turn, ok := p.callTurn(tu.ToolCallID, cmp.Or(tu.Meta.Kiro.TurnID, tu.Meta.Kiro.ExecutionID))
	if !ok {
		slog.Debug("entry projection: tool_call_update for no unsettled call of its turn dropped",
			"turn", turn, "tool_call", tu.ToolCallID, "status", tu.Status)
		return
	}
	p.noteRan(turn, &tu, content)
	if !tu.Status.Terminal() {
		p.noteJobProgress(&tu)
		return
	}
	lane, refusal, output, known := p.settledCall(turn, &tu, content)
	if !known {
		return
	}
	if turn == "" {
		turn = p.curID
	}
	if stamp := tu.Meta.Kiro.AgentSubtaskID; stamp != "" && stamp != lane {
		// The call's lane is fixed at the create frame; the replayed update carries no stamp.
		slog.Warn("entry projection: tool_call_update lane disagrees with its call's lane",
			"turn", turn, "tool_call", tu.ToolCallID, "call_lane", lane, "update_lane", stamp)
	}
	res := marotte.EntryToolResult{
		Title:      displayText(tu.Title),
		Kind:       tu.Kind,
		Status:     tu.Status,
		Output:     output,
		TerminalID: content.terminalID,
		Diffs:      content.diffs,
		Locations:  tu.Locations,
		Checkpoint: checkpointFrom(tu.Meta.Kiro.Checkpoint),
		Disclosed:  disclosedFrom(tu.Meta.Kiro.DisclosedContext),
		Offload:    offloadFrom(tu.Meta.Kiro.OutputTransformation),
		Job:        jobFrom(tu.Meta.Kiro.Job),
		// The meta read carries the id on a replay; rawOutput is the live path's spelling.
		WorkflowID: cmp.Or(tu.Meta.Kiro.WorkflowID, rawOutputWorkflowID(tu.RawOutput)),
	}
	res.HookRefusal = refusal
	res.Denial = cmp.Or(denialFrom(tu.Meta.Kiro.PolicyDenial), engineRefusal(tu.Status, res.TerminalID, res.Output))
	res.ClassifierApproved = tu.Meta.Kiro.TrustClassifierApproved
	res.ClassifierNote = classifierNote(tu.Meta.Kiro.TrustClassifier)
	if inputRevision(tu.RawInput) {
		res.Input = tu.RawInput
	}
	res.Status, res.DelegateStop = delegateGrade(res.Status, tu.Meta.Kiro.StopReason, "")
	if res.Job != nil {
		p.jobCards[res.Job.ID] = tu.ToolCallID
	}
	payload := &res
	if turn == p.curID {
		p.sealLane(lane)
		payload = p.facts.footer.WithInteraction(tu.ToolCallID, &res)
	}
	if p.fileTool(turn, marotte.EntryKindToolResult, marotte.ToolResultID(tu.ToolCallID), lane,
		p.frameTS(tu.Meta.Kiro.Timestamp), *payload) && turn == p.curID {
		p.settleCall(tu.ToolCallID)
	}
}

// checkpointFrom maps KAS's checkpoint block onto the domain type, nil for the tool
// calls that touch no file.
func checkpointFrom(in *acpCheckpointMeta) *marotte.ToolCheckpoint {
	if in == nil || (in.Original == "" && in.Modified == "" && in.Local == "") {
		return nil
	}
	return &marotte.ToolCheckpoint{Original: in.Original, Modified: in.Modified, Local: in.Local}
}

// Outside a turn there is nothing to record it on.
func (p *EntryProjection) noteAskFact(k *replayInfoKiro) {
	if p.cur == nil {
		return
	}
	switch {
	case k.PendingInteraction != nil:
		q := k.PendingInteraction
		p.facts.footer.NoteAsk(q.ToolCallID, q.InteractionType, q.askOptions())
	case k.InteractionResolved != nil:
		r := k.InteractionResolved
		p.facts.footer.NoteAnswer(r.ToolCallID, r.Outcome, displayText(r.SelectedOption))
	}
}

func (p *EntryProjection) ingestInfo(raw json.RawMessage) {
	var u replayInfoMeta
	if json.Unmarshal(raw, &u) != nil {
		return
	}
	switch u.Meta.Kiro.Kind {
	case infoKindTurnStart:
		// Close, THEN flush, THEN open: flushing first would attribute an old-bracket steer to the new turn.
		p.closeTurn()
		p.flushUser()
		k := &u.Meta.Kiro
		p.openTurnAt(cmp.Or(k.TurnID, k.ExecutionID), replayTS(k.Timestamp))
		p.curTag = k.UserMessageTag
	case infoKindTurnCompletion:
		p.noteTurnMetering(u.Meta.Kiro.PromptTurnSummaries, u.Meta.Kiro.ElapsedTime)
		k := &u.Meta.Kiro
		p.facts.footer.NoteTurnCompletion(&turnlog.Completion{
			RequestIDs:       boundedIDs(k.RequestIDs),
			Recoveries:       boundedIDs(k.Recoveries),
			ContextBreakdown: contextBreakdownFrom(k.ContextBreakdown),
		})
	case infoKindPendingInteraction, infoKindInteractionResolved:
		p.noteAskFact(&u.Meta.Kiro)
	case infoKindSteeringInclusion:
		p.ingestSteering(&u.Meta.Kiro)
	case infoKindTurnTiming:
		p.facts.footer.NoteFirstOutput(firstOutputFrom(u.Meta.Kiro.TTFT))
	case infoKindDisplayError:
		p.noteDisplayError(u.Meta.Kiro.DisplayError)
	case infoKindTurnEnd:
		// The payload BEFORE the close, so closeTurn can stamp it; the close keys on the KIND. A recovered
		// end concludes nothing, so the turn keeps the record's own unterminated closer (merge rule 4).
		if u.Meta.Kiro.BoundarySource != boundaryRecovered {
			p.noteTurnEnd(u.Meta.Kiro.TurnEnd)
			p.facts.endTs = replayTS(u.Meta.Kiro.Timestamp)
		}
		p.closeTurn()
	case infoKindSeparator:
		// No close: a separator inside a bracket lands the compaction inside the open turn. The seal
		// runs here, where the compaction lands, so a released carry's say precedes it.
		p.flushUser()
		p.ensureTurn(marotte.TurnOpenNameEvent)
		p.sealLanes()
		p.compactAt = len(p.cur)
	case infoKindSummary:
		p.applySummary(u.Meta.Kiro.SummaryMessage)
	case infoKindModelRouted:
		p.flushUser()
		p.ensureTurn(marotte.TurnOpenNameEvent)
		p.sealLanes()
		p.appendEntry(marotte.EntryKindModelRouted, p.newID(), "", p.frameTS(""),
			modelRoutedPayload(u.Meta.Kiro.Message))
	case infoKindModelFallback, infoKindModelFallbackPromoted:
		p.ingestModelFallback(&u.Meta.Kiro)
	}
}

// noteDisplayError keeps d as the open turn's engine error, unless it is an MCP connection error or carries no
// message.
func (p *EntryProjection) noteDisplayError(d *displayErrorBlock) {
	if d != nil && p.cur != nil && d.ErrorType != displayErrorMCPConnection && d.Message != "" {
		p.facts.engine = d
	}
}

// ingestModelFallback is the replayed twin of handleModelFallback: a frame the transcript does
// not show seals nothing.
func (p *EntryProjection) ingestModelFallback(k *replayInfoKiro) {
	payload, show := modelFallbackPayload(k.Kind, &k.modelFallbackFields)
	if !show {
		return
	}
	p.flushUser()
	p.ensureTurn(marotte.TurnOpenNameEvent)
	p.sealLanes()
	p.appendEntry(marotte.EntryKindModelFallback, p.newID(), "", p.frameTS(""), payload)
}

// Credits and elapsed sum as turnlog.Turn.Meter does live: an empty unit or the credit unit counts,
// anything else is a dimension this does not price.
func (p *EntryProjection) noteTurnMetering(summaries []promptTurnSummary, elapsedMs float64) {
	for i := range summaries {
		if summaries[i].Unit == "" || summaries[i].Unit == meteringUnitCredit {
			p.facts.credits += summaries[i].Usage
		}
	}
	p.facts.elapsedMs += elapsedMs
}

// A bracket carrying no payload records ConcludeStopReason's answer for an unstated reason, because
// the wire requires an outcome on every turn_close. The mapping is delegated, never re-implemented.
func (p *EntryProjection) noteTurnEnd(e *turnEndBlock) {
	if e == nil {
		c := marotte.ConcludeStopReason("")
		p.facts.conclusion = &c
		return
	}
	c := marotte.ConcludeStopReason(marotte.StopReason(e.StopReason))
	p.facts.conclusion = &c
	if p.facts.refusal == nil {
		p.facts.refusal = stopDetailsRefusal(e.StopDetails)
	}
}

// applySummary appends the compaction entry at the separator's own position, with the
// summary-derived id both sides mint from the same bytes — which is what makes the
// live entry and its replayed twin one entry to the merge.
func (p *EntryProjection) applySummary(sum *struct {
	Content string `json:"content"`
},
) {
	if sum == nil || p.compactAt < 0 {
		return
	}
	at := min(p.compactAt, len(p.cur))
	p.compactAt = -1
	summary := []byte(sum.Content)
	if len(summary) == 0 {
		p.emptySummaries++
	}
	id := marotte.CompactionEntryID(summary, p.emptySummaries)
	// summary_message carries no timestamp: inherit the neighbour's, not the load's clock.
	var ts int64
	if at > 0 {
		ts = p.cur[at-1].Ts
	}
	p.insertEntry(at, marotte.EntryKindCompaction, id, "", ts,
		marotte.EntryCompaction{Summary: sum.Content})
}

// ensureTurn opens the turn an entry lands in: a pending prompt opens its own; else the newest
// turn, open or CLOSED, takes it; only with none does a headerless turn open with `source`.
func (p *EntryProjection) ensureTurn(source marotte.TurnOpenSourceName) {
	if p.prompt != nil {
		p.openTurn()
		return
	}
	if p.cur != nil {
		return
	}
	p.startTurn(source, nil, 0, "")
}

func (p *EntryProjection) openTurn() { p.openTurnAt("", 0) }

// openTurnAt opens the pending prompt's turn, or a headerless wire turn, under KAS's turn id and dated by the
// prompt, else by bracketTs.
func (p *EntryProjection) openTurnAt(kasTurn string, bracketTs int64) {
	p.closeTurn()
	p.sealCur()
	prompt, ts := p.prompt, cmp.Or(p.promptTs, bracketTs)
	p.prompt, p.promptTs = nil, 0
	source := marotte.TurnOpenNameWireTurnStart
	if prompt != nil {
		source = marotte.TurnOpenNamePrompt
	}
	p.startTurn(source, prompt, ts, kasTurn)
}

// `n` stays zero: the merged log numbers turns.
func (p *EntryProjection) startTurn(source marotte.TurnOpenSourceName, prompt *marotte.EntryPrompt, ts int64, kasTurn string) {
	p.curID = p.newID()
	p.curTag, p.curKAS = "", kasTurn
	p.cur = nil
	p.sayAt = map[string]int{}
	p.sayText = map[string]string{}
	p.carry = map[string]string{}
	p.carrySay = map[string]string{}
	p.minted = map[string]bool{}
	p.laneOpen = map[string]laneSay{}
	p.calls = map[string]string{}
	p.callTools = map[string]callTool{}
	p.heldCreates = map[string]*acpToolCallWire{}
	p.jobCalls = map[string]*marotte.BackgroundJob{}
	p.lane = ""
	p.closed = false
	p.compactAt = -1
	p.facts = projectedFacts{}
	if kasTurn != "" {
		p.kasTurns[kasTurn] = p.curID
	}
	p.appendEntry(marotte.EntryKindTurnOpen, p.curID, "", ts, marotte.EntryTurnOpen{
		Prompt:    prompt,
		Source:    source,
		KASTurnID: kasTurn,
	})
	p.drainSteering()
}

// closeTurn settles the newest turn and appends its turn_close when a turn_end reached it.
// A closed turn gets no second closer; one no turn_end reached gets none here (merge rule 4).
func (p *EntryProjection) closeTurn() {
	if p.cur == nil {
		return
	}
	p.settle()
	c := p.facts.conclusion
	if p.closed || c == nil {
		return
	}
	p.closed = true
	reason, kind := c.Reason, c.FailureKind
	e := p.facts.engine
	switch {
	case e == nil || reason != "" || marotte.SeverityOf(c.Outcome) != marotte.TurnSeverityBroken:
	case rpcerr.AuthClass(e.ErrorType):
		reason, kind = marotte.SignInFailedReason, marotte.FailureKindSignIn
	default:
		text, overflow := rpcerr.Account(rpcerr.Mapped{ErrorType: e.ErrorType, RetryErrorType: e.RetryErrorType}, e.Message)
		reason, _ = textsafe.SanitizeSingleLineCapped(text, maxDisplayErrorBytes, "...")
		if overflow {
			kind = marotte.FailureKindContextLimit
		}
	}
	footer := marotte.EntryTurnClose{
		Outcome:       c.Outcome,
		StopReasonRaw: string(c.RawStop),
		FailureReason: reason,
		FailureKind:   kind,
		Truncated:     c.Truncated,
		Credits:       p.facts.credits,
		ElapsedMs:     p.facts.elapsedMs,
		Refusal:       p.facts.refusal,
	}
	p.facts.footer.Stamp(&footer)
	if e != nil {
		footer.EngineErrorClass = turnlog.EngineClass(e.ErrorType, c.Outcome)
	}
	p.appendEntry(marotte.EntryKindTurnClose, p.newID(), "", p.facts.endTs, footer)
}

// settle seals every lane's carry and aborts every tool call the replay never settled, which is what the live closer
// does to a turn's open content: the abort is provisional, so the call's own later result still replaces it.
func (p *EntryProjection) settle() {
	p.sealLanes()
	for _, id := range p.ledger.Open(p.curID) {
		res := marotte.ClosedResult(&marotte.ToolCall{Job: p.jobCalls[id]})
		p.fileTool(p.curID, marotte.EntryKindToolResult, marotte.ToolResultID(id), p.calls[id], 0,
			*p.facts.footer.WithInteraction(id, &res))
	}
}

func (p *EntryProjection) sealCur() {
	if p.cur == nil {
		return
	}
	p.turns = append(p.turns, ProjectedTurn{Entries: p.cur, Tag: p.curTag})
	p.cur = nil
	p.curID = ""
	p.curTag = ""
}

func (p *EntryProjection) settleCall(id string) {
	delete(p.jobCalls, id)
}

// fileTool files a tool_call or tool_result entry in turn when the ledger admits it: a result over the close's
// provisional abort replaces that entry where it stands, so the turn_close stays the turn's last entry.
func (p *EntryProjection) fileTool(turn string, kind marotte.EntryKind, id, lane string, ts int64, payload any) bool {
	raw, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("entry projection: could not marshal a replayed payload", "turn", turn, "kind", kind, "error", err)
		return false
	}
	e := marotte.Entry{ID: id, Turn: turn, Lane: lane, Kind: kind, Payload: raw, Ts: ts}
	commit, ok := p.ledger.Settle(&e)
	if !ok {
		return false
	}
	commit()
	entries := p.entriesOf(turn)
	if kind == marotte.EntryKindToolResult {
		for i := range *entries {
			if (*entries)[i].Kind == kind && (*entries)[i].ID == id {
				(*entries)[i].Payload = e.Payload
				return true
			}
		}
	}
	if turn != p.curID {
		*entries = append(*entries, e)
		return true
	}
	return p.insertEntry(len(p.cur), kind, id, lane, ts, e.Payload)
}

// entriesOf is turn's entries: the current turn's, or an earlier projected one's.
func (p *EntryProjection) entriesOf(turn string) *[]marotte.Entry {
	for i := range p.turns {
		if len(p.turns[i].Entries) > 0 && p.turns[i].Entries[0].Turn == turn {
			return &p.turns[i].Entries
		}
	}
	return &p.cur
}

// frameTS is a frame's own timestamp, falling back to the turn's turn_open when the
// frame carries none.
func (p *EntryProjection) frameTS(timestamp string) int64 {
	if ts := replayTS(timestamp); ts != 0 {
		return ts
	}
	if len(p.cur) > 0 {
		return p.cur[0].Ts
	}
	return 0
}

// appendEntry appends one entry to the newest turn. Seq is left unassigned.
func (p *EntryProjection) appendEntry(kind marotte.EntryKind, id, lane string, ts int64, payload any) {
	p.insertEntry(len(p.cur), kind, id, lane, ts, payload)
}

// insertEntry places one entry at `at`, shifting the say index for what moved, and reports
// whether it landed.
func (p *EntryProjection) insertEntry(at int, kind marotte.EntryKind, id, lane string, ts int64, payload any) bool {
	raw, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("entry projection: could not marshal a replayed payload",
			"turn", p.curID, "kind", kind, "error", err)
		return false
	}
	e := marotte.Entry{ID: id, Turn: p.curID, Lane: lane, Kind: kind, Payload: raw, Ts: ts}
	p.cur = slices.Insert(p.cur, at, e)
	for say, idx := range p.sayAt {
		if idx >= at {
			p.sayAt[say] = idx + 1
		}
	}
	return true
}

func (p *EntryProjection) rewritePayload(at int, payload any) {
	raw, err := json.Marshal(payload)
	if err != nil {
		slog.Warn("entry projection: could not marshal an extended say",
			"turn", p.curID, "error", err)
		return
	}
	p.cur[at].Payload = raw
}
