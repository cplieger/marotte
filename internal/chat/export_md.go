package chat

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"html"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/sanitize"
)

// renderChatMarkdown renders a chat's header and log as a self-contained Markdown transcript: metadata, then one
// section per turn, each sub-agent's log right after the turn holding the card that names it (at the end when no card
// does). Pure, so safe on the read path. Tool input and output pass through sanitize.Output so a hostile result
// cannot smuggle escapes or prompt-injection codepoints into the file.
func renderChatMarkdown(c *marotte.Chat, entries []marotte.Entry, children ...subagentRead) string {
	var b strings.Builder
	title := oneLine(c.Name)
	if title == "" {
		title = "Untitled chat"
	}
	fmt.Fprintf(&b, "# %s\n\n", title)
	turns := groupTurns(entries)
	writeChatMetadata(&b, c, len(turns))
	if len(turns) == 0 {
		b.WriteString("_No turns._\n")
		if len(children) > 0 {
			b.WriteString("\n")
		}
	}
	cards := subagentCardTurns(entries)
	byTurn := make(map[string][]*subagentRead)
	var unplaced []*subagentRead
	for i := range children {
		if turn, ok := cards.of(&children[i].child); ok {
			byTurn[turn] = append(byTurn[turn], &children[i])
		} else {
			unplaced = append(unplaced, &children[i])
		}
	}
	woken := wakeFactsOf(entries)
	for _, t := range turns {
		writeTurnMarkdown(&b, t, &woken, "##")
		for _, ch := range byTurn[t[0].Turn] {
			writeSubagentMarkdown(&b, ch)
		}
	}
	for _, ch := range unplaced {
		writeSubagentMarkdown(&b, ch)
	}
	return b.String()
}

// cardTurns is the turn of each tool card by its call id, and by each sub-agent session a call or result names.
type cardTurns struct {
	byCall, bySession map[string]string
}

// of is the turn of the card the child's record names, else of the first card naming its session.
func (c cardTurns) of(child *SubagentChild) (string, bool) {
	if turn, ok := c.byCall[child.Card]; ok && child.Card != "" {
		return turn, true
	}
	turn, ok := c.bySession[child.Session]
	return turn, ok
}

func subagentCardTurns(entries []marotte.Entry) cardTurns {
	out := cardTurns{byCall: make(map[string]string), bySession: make(map[string]string)}
	for i := range entries {
		e := &entries[i]
		var named string
		switch e.Kind {
		case marotte.EntryKindToolCall:
			var call marotte.EntryToolCall
			if decodePayload(e, &call) {
				out.byCall[call.ID] = e.Turn
				named = call.AgentSubtaskID
			}
		case marotte.EntryKindToolResult:
			var res marotte.EntryToolResult
			if decodePayload(e, &res) {
				named = res.AgentSubtaskID
			}
		default:
		}
		if _, seen := out.bySession[named]; named != "" && !seen {
			out.bySession[named] = e.Turn
		}
	}
	return out
}

// writeSubagentMarkdown renders one sub-agent's log as its own section: the agent, session and task, then its turns
// with the chat's turn renderer, one heading level down.
func writeSubagentMarkdown(b *strings.Builder, ch *subagentRead) {
	fmt.Fprintf(b, "## Sub-agent: %s\n\n", cmp.Or(oneLine(ch.child.Agent), "unnamed"))
	fmt.Fprintf(b, "- **Session:** `%s`\n", oneLine(ch.child.Session))
	if d := oneLine(ch.child.Description); d != "" {
		fmt.Fprintf(b, "- **Task:** %s\n", d)
	}
	turns := groupTurns(ch.entries)
	fmt.Fprintf(b, "- **Turns:** %d\n\n", len(turns))
	woken := wakeFactsOf(ch.entries)
	for _, t := range turns {
		writeTurnMarkdown(b, t, &woken, "###")
	}
}

// wakeFacts is what a chat's wakes say across its turns: the workflow messages a turn_wake draws in its header
// (marotte.WakeDrawnSteers), so the row where each was filed renders nothing (static-src's twin skips the same
// card), and each run's name from its run_named entries.
type wakeFacts struct {
	drawn map[string]struct{}
	names map[string]string
}

func wakeFactsOf(entries []marotte.Entry) wakeFacts {
	out := wakeFacts{drawn: map[string]struct{}{}, names: map[string]string{}}
	for i := range entries {
		switch entries[i].Kind {
		case marotte.EntryKindTurnWake:
			var w marotte.EntryTurnWake
			if decodePayload(&entries[i], &w) {
				for _, id := range marotte.WakeDrawnSteers(&w) {
					out.drawn[id] = struct{}{}
				}
			}
		case marotte.EntryKindRunNamed:
			var n marotte.EntryRunNamed
			if decodePayload(&entries[i], &n) && n.Run != "" && n.Name != "" {
				out.names[n.Run] = n.Name
			}
		default:
		}
	}
	return out
}

func (f *wakeFacts) named(e *marotte.Entry) (marotte.EntryTurnWake, bool) {
	var w marotte.EntryTurnWake
	if !decodePayload(e, &w) {
		return w, false
	}
	return marotte.NamedWake(&w, f.names), true
}

func groupTurns(entries []marotte.Entry) [][]marotte.Entry {
	byTurn := make(map[string]int)
	var turns [][]marotte.Entry
	for i := range entries {
		idx, seen := byTurn[entries[i].Turn]
		if !seen {
			idx = len(turns)
			byTurn[entries[i].Turn] = idx
			turns = append(turns, nil)
		}
		turns[idx] = append(turns[idx], entries[i])
	}
	return turns
}

// writeChatMetadata emits the header bullet list (id, model, mode, timestamps, turn count), skipping empty fields.
func writeChatMetadata(b *strings.Builder, c *marotte.Chat, turns int) {
	if c.ID != "" {
		fmt.Fprintf(b, "- **Chat ID:** `%s`\n", oneLine(c.ID))
	}
	if c.Model != "" {
		fmt.Fprintf(b, "- **Model:** %s\n", oneLine(c.Model))
	}
	if c.CurrentModeID != "" {
		fmt.Fprintf(b, "- **Mode:** %s\n", oneLine(c.CurrentModeID))
	}
	if ts := mdTimestamp(c.CreatedAt); ts != "" {
		fmt.Fprintf(b, "- **Created:** %s\n", ts)
	}
	if ts := mdTimestamp(c.UpdatedAt); ts != "" {
		fmt.Fprintf(b, "- **Updated:** %s\n", ts)
	}
	fmt.Fprintf(b, "- **Turns:** %d\n\n", turns)
}

// turnRender is one turn's rendering state: results folded into calls, the turn's call ids, the plan rendered
// once, the one turn_revert that renders (the newest: a second rewind to the same turn replaces the row), and the
// dropped agent notes the turn also read, which KAS's boundary clear names and which are no loss to report.
type turnRender struct {
	results  map[string]*marotte.EntryToolResult
	calls    map[string]struct{}
	readDrop map[string]struct{}
	// fellBack is the ids of KAS's repins a following model_fallback explains (explainedRepins).
	fellBack map[string]struct{}
	woken    *wakeFacts
	// heading is the turn heading's Markdown level, "##" for the chat's turns and "###" for a sub-agent's.
	heading  string
	revert   string
	plan     []marotte.PlanEntry
	planDone bool
}

func newTurnRender(turn []marotte.Entry, woken *wakeFacts) turnRender {
	results, calls := indexResults(turn)
	if woken == nil {
		woken = &wakeFacts{}
	}
	r := turnRender{
		results: results, calls: calls, plan: newestPlan(turn), readDrop: readDrops(turn), woken: woken,
		fellBack: explainedRepins(turn), heading: "##",
	}
	for i := range turn {
		if turn[i].Kind == marotte.EntryKindTurnRevert {
			r.revert = turn[i].ID
		}
	}
	return r
}

// explainedRepins is the ids of the model_switched entries KAS wrote that the next entry in their lane, a chat
// model_fallback to the same model, explains: KAS repins before it sends the notice, and the two are one move
// (block-window.ts fallsBackFrom draws the same one line).
func explainedRepins(turn []marotte.Entry) map[string]struct{} {
	var out map[string]struct{}
	prev := map[string]*marotte.Entry{}
	for i := range turn {
		e := &turn[i]
		p := prev[e.Lane]
		prev[e.Lane] = e
		if e.Kind != marotte.EntryKindModelFallback || p == nil || p.Kind != marotte.EntryKindModelSwitched {
			continue
		}
		var sw marotte.EntryModelSwitched
		var fb marotte.EntryModelFallback
		if !decodePayload(p, &sw) || !decodePayload(e, &fb) {
			continue
		}
		if sw.Reason != "" && !fb.Subagent && fb.Reason == "" && fb.To != "" && sw.To == fb.To {
			if out == nil {
				out = map[string]struct{}{}
			}
			out[p.ID] = struct{}{}
		}
	}
	return out
}

// writeSteer renders a steer unless another entry speaks for it: a wake that names it, or its read twin.
func (r *turnRender) writeSteer(b *strings.Builder, e *marotte.Entry) {
	if _, waker := r.woken.drawn[e.ID]; !waker && !readDropped(r.readDrop, e) {
		writeSteerMarkdown(b, e)
	}
}

// readDropped reports a dropped agent note its turn also read (readDrop, from readDrops); its read twin shares the id
// and still renders.
func readDropped(readDrop map[string]struct{}, e *marotte.Entry) bool {
	if _, named := readDrop[e.ID]; !named {
		return false
	}
	var p marotte.EntrySteer
	return decodePayload(e, &p) && p.State == marotte.SteerStateDropped
}

// readDrops answers the turn's dropped agent notes whose id the same turn read, as a read note or a take-up's
// KASID: block-window.ts readDrops is the client twin.
func readDrops(turn []marotte.Entry) map[string]struct{} {
	read := make(map[string]struct{})
	var dropped []string
	for i := range turn {
		id, ok, isDrop := agentNoteRead(&turn[i])
		switch {
		case !ok:
		case isDrop:
			dropped = append(dropped, id)
		default:
			read[id] = struct{}{}
		}
	}
	out := make(map[string]struct{})
	for _, id := range dropped {
		if _, ok := read[id]; ok {
			out[id] = struct{}{}
		}
	}
	return out
}

// agentNoteRead names the agent-note id an entry speaks for: an agent steer (dropped or not), or a delivered take-up's
// KASID. ok is false for any other entry.
func agentNoteRead(e *marotte.Entry) (id string, ok, dropped bool) {
	switch e.Kind {
	case marotte.EntryKindSteer:
		var p marotte.EntrySteer
		if decodePayload(e, &p) && p.Origin == marotte.SteerOriginAgent {
			return e.ID, true, p.State == marotte.SteerStateDropped
		}
	case marotte.EntryKindSteerDelivered:
		var d marotte.EntrySteerDelivered
		if decodePayload(e, &d) && d.KASID != "" {
			return d.KASID, true, false
		}
	default:
	}
	return "", false, false
}

// writeTurnMarkdown renders one turn: heading (at level heading) and prompt, every rendering entry in file order, the
// footer and a rule.
func writeTurnMarkdown(b *strings.Builder, turn []marotte.Entry, woken *wakeFacts, heading string) {
	r := newTurnRender(turn, woken)
	r.heading = heading
	for i := range turn {
		r.writeEntry(b, &turn[i])
	}
	b.WriteString("---\n\n")
}

func (r *turnRender) writeEntry(b *strings.Builder, e *marotte.Entry) {
	switch e.Kind {
	case marotte.EntryKindTurnOpen:
		writeTurnOpenMarkdown(b, e, r.heading)
	case marotte.EntryKindText, marotte.EntryKindSteerAck:
		// An ack's words are the agent's, under the same `text` key as a text entry.
		writeTextMarkdown(b, e)
	case marotte.EntryKindThinking:
		writeThinkingMarkdown(b, e)
	case marotte.EntryKindToolCall:
		r.writeToolCall(b, e)
	case marotte.EntryKindToolResult:
		r.writeUnpairedResult(b, e)
	case marotte.EntryKindSteer:
		r.writeSteer(b, e)
	case marotte.EntryKindTurnWake:
		if w, ok := r.woken.named(e); ok {
			writeTurnWakeMarkdown(b, &w)
		}
	case marotte.EntryKindPlan:
		r.writePlanOnce(b)
	case marotte.EntryKindTurnRevert:
		if e.ID == r.revert {
			writeTurnRevertMarkdown(b)
		}
	case marotte.EntryKindCompaction, marotte.EntryKindCompactionFailed, marotte.EntryKindCompactAsked,
		marotte.EntryKindSafetyBlocked, marotte.EntryKindModelSwitched, marotte.EntryKindModelRouted,
		marotte.EntryKindModelFallback, marotte.EntryKindModeSwitched, marotte.EntryKindProfileSwitched,
		marotte.EntryKindContextReset, marotte.EntryKindJobEnded, marotte.EntryKindCodeReviewNotice:
		r.writeEvent(b, e)
	case marotte.EntryKindTurnClose:
		writeTurnCloseEntry(b, e)
	case marotte.EntryKindTurnBind, marotte.EntryKindReconciled, marotte.EntryKindToolRan, marotte.EntryKindSteerDelivered,
		marotte.EntryKindSteerCleared, marotte.EntryKindRunNamed, marotte.EntryKindStepGraded, marotte.EntryKindAppCall:
		// None renders: turn_bind is bookkeeping, reconciled a fact about the record, tool_ran that a call ran, steer_delivered a time on its
		// message's row, steer_cleared an epoch's end, run_named a name its wakes show, step_graded a run-log
		// step's grade, which the run's step_ends shows, and app_call a call its card's view made.
	}
}

// writeEvent writes an event entry unless it is a repin the fallback after it states (fellBack).
func (r *turnRender) writeEvent(b *strings.Builder, e *marotte.Entry) {
	if _, explained := r.fellBack[e.ID]; !explained {
		writeEventMarkdown(b, e)
	}
}

func writeEventMarkdown(b *strings.Builder, e *marotte.Entry) {
	switch e.Kind {
	case marotte.EntryKindCompaction:
		writeCompactionMarkdown(b, e)
	case marotte.EntryKindCompactionFailed:
		writeCompactionFailedMarkdown(b, e)
	case marotte.EntryKindCompactAsked:
		writeCompactAskedMarkdown(b, e)
	case marotte.EntryKindSafetyBlocked:
		writeSafetyBlockedMarkdown(b, e)
	case marotte.EntryKindModelSwitched:
		writeModelSwitchedMarkdown(b, e)
	case marotte.EntryKindModelRouted:
		writeModelRoutedMarkdown(b, e)
	case marotte.EntryKindModelFallback:
		writeModelFallbackMarkdown(b, e)
	case marotte.EntryKindModeSwitched:
		writeModeSwitchedMarkdown(b, e)
	case marotte.EntryKindProfileSwitched:
		writeProfileSwitchedMarkdown(b, e)
	case marotte.EntryKindContextReset:
		writeContextResetMarkdown(b, e)
	case marotte.EntryKindJobEnded:
		writeJobEndedMarkdown(b, e)
	case marotte.EntryKindCodeReviewNotice:
		writeCodeReviewNoticeMarkdown(b, e)
	default:
	}
}

// writeTurnRevertMarkdown renders the revert's boundary row: the rule, then the client's REVERT_LABELS words. The
// payload is not read: the entry's presence is the cut, and the client's Record over TurnRevertCause keeps the wording
// total.
func writeTurnRevertMarkdown(b *strings.Builder) {
	b.WriteString("---\n\n**Rewound to here**\n\n")
}

func (r *turnRender) writeToolCall(b *strings.Builder, e *marotte.Entry) {
	var call marotte.EntryToolCall
	if decodePayload(e, &call) {
		writeLaneNote(b, e.Lane)
		writeToolCallMarkdown(b, &call, r.results[call.ID])
	}
}

// paired results fold into their call.
func (r *turnRender) writeUnpairedResult(b *strings.Builder, e *marotte.Entry) {
	if _, paired := r.calls[marotte.ToolCallIDOfResult(e.ID)]; paired {
		return
	}
	var res marotte.EntryToolResult
	if decodePayload(e, &res) {
		writeLaneNote(b, e.Lane)
		writeToolResultMarkdown(b, &res)
	}
}

func (r *turnRender) writePlanOnce(b *strings.Builder) {
	if r.planDone || len(r.plan) == 0 {
		return
	}
	writePlanMarkdown(b, r.plan)
	r.planDone = true
}

func writeTextMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryText
	if decodePayload(e, &p) {
		writeLaneNote(b, e.Lane)
		writeParagraph(b, p.Text)
	}
}

func writeThinkingMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryThinking
	if !decodePayload(e, &p) {
		return
	}
	text := strings.TrimSpace(p.Text)
	if text == "" {
		return
	}
	writeLaneNote(b, e.Lane)
	b.WriteString("<details>\n<summary>Reasoning</summary>\n\n")
	b.WriteString(text)
	b.WriteString("\n\n</details>\n\n")
}

// writeTurnWakeMarkdown renders a wake as a prompt renders: its label in bold, then its message.
func writeTurnWakeMarkdown(b *strings.Builder, w *marotte.EntryTurnWake) {
	label, body := marotte.WakeLine(w)
	fmt.Fprintf(b, "**%s**\n\n", oneLine(label))
	writeParagraph(b, body)
}

func writeSteerMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntrySteer
	if decodePayload(e, &p) {
		b.WriteString(steerHeading(&p))
		writeParagraph(b, p.Text)
	}
}

func writeCompactionMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryCompaction
	if !decodePayload(e, &p) {
		return
	}
	b.WriteString("**Event: compacted**\n\n")
	if summary := strings.TrimSpace(p.Summary); summary != "" {
		b.WriteString("<details>\n<summary>Summary</summary>\n\n")
		b.WriteString(summary)
		b.WriteString("\n\n</details>\n\n")
	}
}

func writeCompactionFailedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryCompactionFailed
	if decodePayload(e, &p) {
		fmt.Fprintf(b, "**Event: compaction_failed** %s\n\n", oneLine(p.Reason))
	}
}

func writeCompactAskedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryCompactAsked
	if decodePayload(e, &p) {
		fmt.Fprintf(b, "**Event: compact_asked** %s\n\n", oneLine(p.Instructions))
	}
}

func writeSafetyBlockedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntrySafetyBlocked
	if !decodePayload(e, &p) {
		return
	}
	b.WriteString("**Event: infra_safety_blocked**\n\n")
	for _, prop := range p.Properties {
		fmt.Fprintf(b, "- %s\n", oneLine(prop))
	}
	b.WriteString("\n")
}

func writeModelSwitchedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryModelSwitched
	if !decodePayload(e, &p) {
		return
	}
	line := "**Event: model_switched** " + modelSwitchedDetail(&p)
	if p.Reason != "" {
		line += ", switched by KAS: " + oneLine(string(p.Reason))
	}
	fmt.Fprintf(b, "%s\n\n", line)
}

func writeModelRoutedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryModelRouted
	if !decodePayload(e, &p) {
		return
	}
	fmt.Fprintf(b, "**Event: model_routed** %s\n\n", oneLine(p.Message))
}

// writeModelFallbackMarkdown names KAS's decision in its own codes, as the log stores them: the
// transcript's wording is the client's. A retry says whether its model now serves the session or
// this turn only; a sub-agent's fallback is left out, as the transcript leaves it out.
func writeModelFallbackMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryModelFallback
	if !decodePayload(e, &p) || p.Subagent {
		return
	}
	line := "**Event: model_fallback** " + oneLine(p.Trigger) + ": " + oneLine(p.From)
	if p.To != "" {
		line += " → " + oneLine(p.To)
	}
	switch {
	case p.Reason != "":
		line += ", declined: " + oneLine(p.Reason)
	case p.To != "" && p.Scope == marotte.ModelFallbackScopeSession:
		line += ", now serves the session"
	case p.To != "" && p.Scope == marotte.ModelFallbackScopeTurn:
		line += ", this turn only"
	}
	fmt.Fprintf(b, "%s\n\n", line)
}

// writeContextResetMarkdown names the cause in its wire code, as the log stores it: the transcript's wording is the
// client's.
func writeContextResetMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryContextReset
	if decodePayload(e, &p) {
		fmt.Fprintf(b, "**Event: context_reset** %s\n\n", oneLine(string(p.Cause)))
	}
}

// writeJobEndedMarkdown writes the job's end as one bold line.
func writeJobEndedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryJobEnded
	if !decodePayload(e, &p) {
		return
	}
	what := oneLine(cmp.Or(p.Description, p.JobID))
	if p.End.Status == marotte.BackgroundJobDetached {
		fmt.Fprintf(b, "**Job %s left running**\n\n", what)
		return
	}
	fmt.Fprintf(b, "**Job %s ended: %s**\n\n", what, jobOutcomeWords[p.End.Status])
}

func writeCodeReviewNoticeMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryCodeReviewNotice
	if decodePayload(e, &p) {
		fmt.Fprintf(b, "**Code review %s:** %s\n\n", oneLine(p.ReviewID), oneLine(p.Text))
	}
}

// jobOutcomeWords is how a job's end reads in a sentence, lowercased from the card's words (JOB_OUTCOME_WORDS).
var jobOutcomeWords = map[marotte.BackgroundJobState]string{
	marotte.BackgroundJobCompleted:      "completed",
	marotte.BackgroundJobFailed:         "failed",
	marotte.BackgroundJobCancelled:      "cancelled",
	marotte.BackgroundJobTimedOut:       "timed out",
	marotte.BackgroundJobOutcomeUnknown: "outcome unknown",
}

func writeProfileSwitchedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryProfileSwitched
	if decodePayload(e, &p) {
		fmt.Fprintf(b, "**Event: profile_switched** %s → %s\n\n", oneLine(p.From), oneLine(p.To))
	}
}

func writeModeSwitchedMarkdown(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryModeSwitched
	if !decodePayload(e, &p) {
		return
	}
	// Mode ids, not names: the export does not carry the catalog.
	line := fmt.Sprintf("**Event: mode_switched** %s → %s", oneLine(p.From), oneLine(p.To))
	if p.Source == marotte.ModeSwitchSourceAgent {
		line += ", switched by the agent"
	}
	fmt.Fprintf(b, "%s\n\n", line)
}

// modelSwitchedDetail mirrors the transcript row: one kind, two triggers told apart by From == To
// (marotte.EntryModelSwitched). The tier is the wire value, not a label.
func modelSwitchedDetail(p *marotte.EntryModelSwitched) string {
	tier := oneLine(p.Effort)
	if p.Unoffered != "" {
		tier = strings.TrimPrefix(tier+"; ", "; ") + oneLine(p.Unoffered) + " is not offered"
	}
	if tier == "" {
		return fmt.Sprintf("%s → %s", oneLine(p.From), oneLine(p.To))
	}
	if p.From == p.To {
		return "reasoning effort: " + tier
	}
	return fmt.Sprintf("%s → %s (%s)", oneLine(p.From), oneLine(p.To), tier)
}

func writeTurnCloseEntry(b *strings.Builder, e *marotte.Entry) {
	var p marotte.EntryTurnClose
	if decodePayload(e, &p) {
		writeTurnCloseMarkdown(b, &p)
	}
}

// A result whose call was cut away renders alone.
func indexResults(turn []marotte.Entry) (results map[string]*marotte.EntryToolResult, calls map[string]struct{}) {
	results = make(map[string]*marotte.EntryToolResult)
	calls = make(map[string]struct{})
	for i := range turn {
		switch turn[i].Kind {
		case marotte.EntryKindToolCall:
			calls[turn[i].ID] = struct{}{}
		case marotte.EntryKindToolResult:
			var res marotte.EntryToolResult
			if json.Unmarshal(turn[i].Payload, &res) == nil {
				results[marotte.ToolCallIDOfResult(turn[i].ID)] = &res
			}
		default:
		}
	}
	return results, calls
}

func newestPlan(turn []marotte.Entry) []marotte.PlanEntry {
	for _, e := range slices.Backward(turn) {
		if e.Kind != marotte.EntryKindPlan {
			continue
		}
		var p marotte.EntryPlan
		if json.Unmarshal(e.Payload, &p) == nil {
			return p.Entries
		}
	}
	return nil
}

// An undecodable entry is skipped.
func decodePayload(e *marotte.Entry, p any) bool {
	return json.Unmarshal(e.Payload, p) == nil
}

func writeTurnOpenMarkdown(b *strings.Builder, e *marotte.Entry, heading string) {
	var open marotte.EntryTurnOpen
	if !decodePayload(e, &open) {
		fmt.Fprintf(b, "%s Turn\n\n", heading)
		return
	}
	fmt.Fprintf(b, "%s Turn %d\n\n", heading, open.N)
	if ts := mdTimestamp(e.Ts); ts != "" {
		fmt.Fprintf(b, "_%s_\n\n", ts)
	}
	if open.Prompt == nil {
		if open.Source != "" {
			fmt.Fprintf(b, "_Opened by %s_\n\n", oneLine(string(open.Source)))
		}
		return
	}
	who := "User"
	if c := open.Prompt.Caller; c != nil {
		who = oneLine(c.SentBy())
	}
	fmt.Fprintf(b, "**%s**\n\n", who)
	writeParagraph(b, open.Prompt.Text)
	if len(open.Prompt.Attachments) > 0 {
		b.WriteString("Attachments:\n\n")
		for _, att := range open.Prompt.Attachments {
			fmt.Fprintf(b, "- `%s`\n", oneLine(att.Path))
		}
		b.WriteString("\n")
	}
}

// lane "" gets no note.
func writeLaneNote(b *strings.Builder, lane string) {
	if lane != "" {
		fmt.Fprintf(b, "_Delegate `%s`_\n\n", oneLine(lane))
	}
}

func writeParagraph(b *strings.Builder, text string) {
	if text = strings.TrimSpace(text); text != "" {
		b.WriteString(text)
		b.WriteString("\n\n")
	}
}

// steerHeading names a mid-turn message's origin, or the step on a workflow message's far end where the row names
// one, and, for a user or main-agent message, whether the agent read it, so an unseen correction stays distinct from
// the prompt.
func steerHeading(p *marotte.EntrySteer) string {
	who := "User"
	dropped := ""
	if p.State == marotte.SteerStateDropped {
		dropped = ", not delivered"
	}
	switch p.Origin {
	case marotte.SteerOriginAgent:
		return "**Agent note**\n\n"
	case marotte.SteerOriginParent:
		if p.Step != "" {
			return fmt.Sprintf("**Message to step %#q%s**\n\n", oneLine(p.Step), dropped)
		}
		who = "Main agent"
	case marotte.SteerOriginStep:
		if p.Step != "" {
			return fmt.Sprintf("**Message from step %#q%s**\n\n", oneLine(p.Step), dropped)
		}
		return "**Message to the main agent**\n\n"
	case marotte.SteerOriginPeer:
		return peerHeading(p, dropped)
	case marotte.SteerOriginUser:
		if p.Caller != nil {
			who = oneLine(p.Caller.SentBy())
		}
	}
	if p.State == marotte.SteerStateDropped {
		return "**" + who + " (mid-turn, not delivered)**\n\n"
	}
	return "**" + who + " (mid-turn)**\n\n"
}

// peerHeading names a chat-to-chat message's direction from the row: only the receiver's row carries ToSession.
func peerHeading(p *marotte.EntrySteer, dropped string) string {
	dir, chat := "from", "another chat"
	if p.ToSession == "" {
		dir = "to"
	}
	if p.Chat != "" {
		chat = fmt.Sprintf("chat %#q", oneLine(string(p.Chat)))
	}
	return fmt.Sprintf("**Message %s %s%s**\n\n", dir, chat, dropped)
}

// writePlanMarkdown renders the plan as a GFM task list: completed [x], in progress [ ] with a suffix.
func writePlanMarkdown(b *strings.Builder, plan []marotte.PlanEntry) {
	b.WriteString("**Plan**\n\n")
	for i := range plan {
		box, suffix := "[ ]", ""
		switch plan[i].Status {
		case marotte.PlanCompleted:
			box = "[x]"
		case marotte.PlanInProgress:
			suffix = " _(in progress)_"
		case marotte.PlanPending:
		}
		fmt.Fprintf(b, "- %s %s%s\n", box, oneLine(plan[i].Content), suffix)
	}
	b.WriteString("\n")
}

const untitledTool = "tool"

// writeToolCallMarkdown renders one tool call as a collapsible block: summary, duration, locations, then sanitised
// input and output in fences. A held result supplies the settled status, output and locations.
func writeToolCallMarkdown(b *strings.Builder, call *marotte.EntryToolCall, res *marotte.EntryToolResult) {
	settled := marotte.SettledToolCall(call, res)
	drawn, _ := marotte.ToolCard(&settled)
	title := oneLine(drawn)
	if title == "" {
		title = oneLine(string(settled.Kind))
	}
	if title == "" {
		title = untitledTool
	}
	status, declined := call.Status, call.Declined
	output, locations, durationMs := call.Output, call.Locations, call.DurationMs
	if res != nil {
		status, declined = res.Status, res.Declined
		output, durationMs = res.Output, res.DurationMs
		if len(res.Locations) > 0 {
			locations = res.Locations
		}
	}
	// Escaped: a <summary> is raw HTML, and a command title's `<` redirection would open a tag.
	fmt.Fprintf(b, "<details>\n<summary>Tool: %s — %s</summary>\n\n", html.EscapeString(title), html.EscapeString(toolStatusWord(status, declined)))
	if durationMs > 0 {
		fmt.Fprintf(b, "Duration: %dms\n\n", durationMs)
	}
	writeToolLocations(b, locations)
	if in := formatToolInput(call.Input); in != "" {
		b.WriteString("Input:\n\n")
		b.WriteString(fencedCode(sanitize.Output(in), "json"))
	}
	if out := strings.TrimSpace(output); out != "" {
		b.WriteString("Output:\n\n")
		b.WriteString(fencedCode(sanitize.Output(out), ""))
	}
	b.WriteString("</details>\n\n")
}

// writeToolResultMarkdown renders a result whose call the turn no longer holds.
func writeToolResultMarkdown(b *strings.Builder, res *marotte.EntryToolResult) {
	settled := marotte.SettledToolCall(nil, res)
	drawn, _ := marotte.ToolCard(&settled)
	title := oneLine(drawn)
	if title == "" {
		title = untitledTool
	}
	fmt.Fprintf(b, "<details>\n<summary>Tool result: %s — %s</summary>\n\n", html.EscapeString(title), html.EscapeString(toolStatusWord(res.Status, res.Declined)))
	if res.DurationMs > 0 {
		fmt.Fprintf(b, "Duration: %dms\n\n", res.DurationMs)
	}
	writeToolLocations(b, res.Locations)
	if out := strings.TrimSpace(res.Output); out != "" {
		b.WriteString("Output:\n\n")
		b.WriteString(fencedCode(sanitize.Output(out), ""))
	}
	b.WriteString("</details>\n\n")
}

// A declined call says declined rather than its bare `completed`, as the card paints a fifth
// outcome.
func toolStatusWord(status marotte.ToolStatus, declined bool) string {
	if declined {
		return "declined"
	}
	if status == "" {
		return "unknown"
	}
	return string(status)
}

func writeToolLocations(b *strings.Builder, locs []marotte.ToolLocation) {
	if len(locs) == 0 {
		return
	}
	b.WriteString("Locations:\n\n")
	for _, loc := range locs {
		if loc.Line > 0 {
			fmt.Fprintf(b, "- `%s:%d`\n", oneLine(loc.Path), loc.Line)
		} else {
			fmt.Fprintf(b, "- `%s`\n", oneLine(loc.Path))
		}
	}
	b.WriteString("\n")
}

// writeTurnCloseMarkdown emits the turn footer: outcome, elapsed, credits, model and any failure reason.
func writeTurnCloseMarkdown(b *strings.Builder, p *marotte.EntryTurnClose) {
	parts := []string{"Outcome: " + oneLine(string(p.Outcome))}
	if p.ElapsedMs > 0 {
		parts = append(parts, fmt.Sprintf("%.1fs", p.ElapsedMs/1000))
	}
	if p.Credits > 0 {
		parts = append(parts, creditFigure(p.Credits)+" credits")
	}
	if p.Model != "" {
		parts = append(parts, oneLine(p.Model))
	}
	fmt.Fprintf(b, "_%s_\n\n", strings.Join(parts, " · "))
	if reason := oneLine(p.FailureReason); reason != "" {
		fmt.Fprintf(b, "_Reason: %s_\n\n", reason)
	}
}

// creditFigure renders a positive credit charge to the cent, or "<0.01" under half a cent (the
// client's creditFigure threshold in static-src/strings.ts), so a turn that spent never reads "0.00".
func creditFigure(credits float64) string {
	if credits < 0.005 {
		return "<0.01"
	}
	return fmt.Sprintf("%.2f", credits)
}

// Empty or null yields "".
func formatToolInput(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return ""
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, raw, "", "  "); err == nil {
		return pretty.String()
	}
	return s
}

// mdTimestamp formats a millisecond epoch as a UTC datetime, or "" for zero or negative.
func mdTimestamp(ms int64) string {
	if ms <= 0 {
		return ""
	}
	return time.UnixMilli(ms).UTC().Format("2006-01-02 15:04:05 UTC")
}

// oneLine collapses CR/LF to spaces and trims, so a value cannot break its heading, list item or cell.
func oneLine(s string) string {
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	return strings.TrimSpace(s)
}

// fencedCode wraps content in a fence longer than its longest backtick run, so embedded fences cannot close it.
func fencedCode(content, lang string) string {
	longest, run := 0, 0
	for _, r := range content {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
		} else {
			run = 0
		}
	}
	fenceLen := 3
	if longest >= fenceLen {
		fenceLen = longest + 1
	}
	fence := strings.Repeat("`", fenceLen)
	var b strings.Builder
	b.WriteString(fence)
	b.WriteString(lang)
	b.WriteByte('\n')
	b.WriteString(strings.TrimRight(content, "\n"))
	b.WriteByte('\n')
	b.WriteString(fence)
	b.WriteString("\n\n")
	return b.String()
}
