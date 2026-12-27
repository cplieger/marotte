package translate

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/cplieger/go/pathinside"
	"github.com/cplieger/go/textsafe"
	"github.com/cplieger/marotte/internal/buffer"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/sanitize"
	"github.com/cplieger/marotte/internal/turnlog"
)

// HandleToolCall appends a tool_call entry in the lane fixed for the call's whole life:
// the frame's agent_subtask_id, or for a subagent invocation the ISSUER's lane, with the
// delegate's uuid in the payload as the lane it opens.
func (t *Translator) HandleToolCall(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr FrameAttribution) {
	var tc acpToolCallWire
	if json.Unmarshal(raw, &tc) != nil || tc.ToolCallID == "" {
		return
	}
	tc.gate()
	// Dropped before the fold target, which would open a wire turn and split the user's own
	// (the cloud-config fetch runs during session creation).
	if isInternalTool(tc.Meta.Kiro.ToolID) {
		t.internalCalls.add(chatID, tc.ToolCallID)
		return
	}
	turn, sc, ok := t.foldTarget(ctx, chatID, attr, tc.Meta.Kiro.TurnID)
	if !ok {
		return
	}
	if tc.Meta.Kiro.AgentInitiated && attr.ChatOwned() {
		t.recordWake(ctx, chatID, turn, tc.Meta.Kiro.TurnID, tc.Meta.Kiro.AgentInitiatedReason)
	}
	if !attr.Subagent {
		t.workflowMessageWoke(ctx, chatID, attr, tc.Meta.Kiro.AgentInitiatedReason)
	}
	// The create frame does NOT adopt content.output: the following update repeats it.
	content := t.parseToolUpdateContent(tc.ToolCallID, tc.Content)
	call := toolCallFromWire(&tc, tc.Meta.Kiro.AgentSubtaskID, content, time.Now().UnixMilli())
	entry := marotte.EntryToolCallOf(&call)
	var sealed []turnlog.Sealed
	var err error
	lane := call.AgentSubtaskID
	if tc.Meta.Kiro.Kind == subagentInvocationKind {
		lane = turn.IssuerLane()
		sealed, err = turn.Invocation(ctx, lane, tc.Meta.Kiro.AgentSubtaskID, &entry)
	} else {
		sealed, err = turn.ToolCall(ctx, lane, &entry)
	}
	t.publishSealed(ctx, sc, sealed)
	if err != nil {
		appendFailed(sc, "tool_call", err)
		return
	}
	if call.McpAppView != nil && !call.Status.Terminal() {
		t.announceCreatedView(ctx, sc, turn, &entry, &call)
	}
	if len(content.diffs) > 0 {
		isNew := tc.Kind == marotte.ToolKindEdit && tc.Status == marotte.ToolPending
		t.trackFileChanges(turn, content.diffs, isNew)
		t.lines.RecordFromDiffs(chatID, content.diffs, recency(), string(tc.Kind))
	}
	if attr.Subagent {
		return
	}
	title, _ := marotte.ToolCard(&call)
	t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventWorkingLabel, chatID,
		marotte.WorkingLabelPayload{Label: marotte.WorkingLabelForKind(tc.Kind, title)}))
}

// announceCreatedView keeps the view a create names on the open call, which the turn rebuilt from the entry that
// does not carry it, and ships it to the client as the create's delta.
func (t *Translator) announceCreatedView(ctx context.Context, sc entryScope, turn *turnlog.Turn, entry *marotte.EntryToolCall, call *marotte.ToolCall) {
	turn.SetOpenCall(call.ID, call)
	if sc.runID == "" {
		created := marotte.ToolCallOfEntry(entry)
		t.bus.Broadcast(ctx, sc.event(marotte.EventToolProgress, toolProgress(turn.ID(), &created, call)))
	}
}

func (*Translator) trackFileChanges(turn *turnlog.Turn, diffs []marotte.ToolDiff, isNew bool) {
	for _, d := range diffs {
		added, removed := buffer.LineDelta(d.OldText, d.NewText)
		turn.ChangedFile(d.Path, added, removed, isNew)
	}
}

// Shared with the run host session's path and the session/load replay so one frame decodes one way. ts is
// the caller's: a replayed call keeps the frame's own timestamp.
func toolCallFromWire(
	tc *acpToolCallWire, subtask string, content toolUpdateContent, ts int64,
) marotte.ToolCall {
	toolName, mcp := callIdentity(tc)
	return marotte.ToolCall{
		ID:             tc.ToolCallID,
		Title:          displayText(tc.Title),
		ToolName:       toolName,
		ToolID:         tc.Meta.Kiro.ToolID,
		MCP:            mcp,
		Kind:           tc.Kind,
		Status:         tc.Status,
		Input:          tc.RawInput,
		AgentSubtaskID: subtask,
		TerminalID:     content.terminalID,
		Locations:      tc.Locations,
		Diffs:          content.diffs,
		Disclosed:      disclosedFrom(tc.Meta.Kiro.DisclosedContext),
		Denial:         denialFrom(tc.Meta.Kiro.PolicyDenial),
		McpAppView:     viewFrom(tc.Meta.Kiro.McpApp),
		Ts:             ts,

		ClassifierApproved: tc.Meta.Kiro.TrustClassifierApproved,
		ClassifierNote:     classifierNote(tc.Meta.Kiro.TrustClassifier),
	}
}

// classifierNote is the reason Kiro's safety check gave for handing a call to a person, made safe to
// display; empty for any other decision.
func classifierNote(in *acpTrustClassifier) string {
	if in == nil || in.Decision != classifierAsksPerson {
		return ""
	}
	return displayText(in.Reason)
}

// HandleToolCallUpdate folds an update into the call's in-flight value. A chat's
// non-terminal frame is announced as tool_progress (the fold's delta), a run step's
// is not (the run tab reads its log); a terminal one seals the settled value as the
// tool_result entry.
func (t *Translator) HandleToolCallUpdate(ctx context.Context, chatID marotte.ChatID, raw json.RawMessage, attr FrameAttribution) {
	var tu acpToolCallUpdateWire
	if json.Unmarshal(raw, &tu) != nil || tu.ToolCallID == "" {
		return
	}
	tu.gate()
	// Before the fold target, so an internal call's settle opens no turn and folds into no real call.
	if t.internalCalls.holds(chatID, tu.ToolCallID) {
		if tu.Status.Terminal() {
			t.settleInternalCall(ctx, chatID, &tu)
		}
		return
	}
	content := updateContent(t.relPath, &tu)
	sc := scopeOf(chatID, attr)
	// An update never OPENS a turn; with none open it is an orphan (chat) or a late frame
	// for a closed step turn.
	turn, ok := t.updateTarget(chatID, attr)
	if !ok {
		t.lateRan(ctx, chatID, attr, &tu, content)
		t.lateUpdate(ctx, chatID, attr, &tu, content)
		t.lateJobEnd(ctx, chatID, attr, &tu, content)
		return
	}
	open, ok := turn.OpenCallFor(tu.ToolCallID)
	t.fileRan(ctx, sc, turn, &tu, content, ok)
	if !ok {
		t.unannouncedUpdate(ctx, chatID, sc, turn, &tu, content, attr)
		return
	}
	// Folded on a COPY and written back: the fold reaches the terminal registry, the line
	// tracker and the event bus.
	before := open.Call
	tc := open.Call
	t.applyToolCallUpdate(ctx, chatID, attr, turn, &open, &tc, &tu, content)
	t.noteMCPDisconnect(ctx, chatID, attr, &tc, &tu)
	if tc.CreatedSession != before.CreatedSession {
		t.localSessionCreated(ctx, chatID, attr, &tc)
	}
	if tc.Job != nil && sc.chatLog() {
		t.jobs.noteCard(chatID, tc.Job.ID, tc.ID, displayText(tu.Meta.Kiro.Job.OutputFile))
		t.noteSubagentCard(ctx, chatID, &tc, tu.Meta.Kiro.Job)
	}
	if !tc.Status.Terminal() {
		turn.SetOpenCall(tu.ToolCallID, &tc)
		if sc.runID == "" {
			t.bus.Broadcast(ctx, sc.event(marotte.EventToolProgress, toolProgress(turn.ID(), &before, &tc)))
		}
		return
	}
	t.fileOpenResult(ctx, chatID, attr, turn, &open, &tc, tu.Meta.Kiro.AgentSubtaskID)
	if sc.chatLog() {
		t.jobEndOfCall(ctx, chatID, &tc)
	}
}

// noteMCPDisconnect reports a failed MCP call whose server answered not connected.
func (t *Translator) noteMCPDisconnect(
	ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, tc *marotte.ToolCall, tu *acpToolCallUpdateWire,
) {
	if tc.Status == marotte.ToolFailed && tc.MCP != nil && rawOutputNotConnected(tu.RawOutput) {
		t.mcp.NoteMCPCallDisconnected(ctx, chatID, marotte.SessionID(attr.SessionID), tc.MCP.ServerName)
	}
}

// localSessionCreated hands the session tc created to the adopter, for a chat's live frame only (a replayed frame
// takes the replay ingest, never this fold); a step's or a run host's call adopts nothing.
func (t *Translator) localSessionCreated(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, tc *marotte.ToolCall) {
	prompt, ok := localSessionPrompt(tc.Input)
	if t.localSessions == nil || !ok || attr.Step || marotte.IsRunHostChat(chatID) {
		return
	}
	t.localSessions.LocalSessionCreated(ctx, chatID, tc.CreatedSession, prompt)
}

// localSessionPrompt is the task a create_session call's input gives a local session; false for any other input.
func localSessionPrompt(input json.RawMessage) (string, bool) {
	var in struct {
		Location string `json:"location"`
		Prompt   string `json:"prompt"`
	}
	if json.Unmarshal(input, &in) != nil || in.Location != "local" {
		return "", false
	}
	return in.Prompt, true
}

// fileRan files a frame's terminal as its call's tool_ran. A terminal frame for an open call is its last, and the
// result it files carries the terminal id itself; one for no open call files no result.
func (t *Translator) fileRan(ctx context.Context, sc entryScope, turn *turnlog.Turn, tu *acpToolCallUpdateWire, content toolUpdateContent, open bool) {
	if content.terminalID == "" || open && tu.Status.Terminal() {
		return
	}
	sealed, err := turn.NoteRan(ctx, tu.ToolCallID, content.terminalID)
	t.publishSealed(ctx, sc, sealed)
	if err != nil {
		appendFailed(sc, "tool_ran", err)
	}
}

// fileOpenResult files the settled fold tc of open, an open call of turn, as its tool_result.
func (t *Translator) fileOpenResult(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, turn *turnlog.Turn, open *turnlog.OpenCall, tc *marotte.ToolCall, updateLane string) {
	sc := scopeOf(chatID, attr)
	res := marotte.EntryToolResultOf(tc)
	if !bytes.Equal(tc.Input, open.Created.Input) {
		res.Input = tc.Input
	}
	sealed, err := turn.ToolResult(ctx, updateLane, tc.ID, &res)
	t.publishSealed(ctx, sc, sealed)
	switch {
	case errors.Is(err, turnlog.ErrClosed):
		// The close beat this result after OpenCallFor: its provisional abort gives way to this result.
		e := marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID(tc.ID), Lane: open.Lane}
		setPayload(&e, res)
		t.fileLate(ctx, chatID, attr, &chat.LateResult{Result: &e}, &open.Created)
	case err != nil:
		appendFailed(sc, "tool_result", err)
	}
}

// unannouncedUpdate handles an update for a call the open turn holds no create for: a late frame for the call's
// owner (turnlog.Turn.CallOwner), a hook refusal kiro-cli never announced, else a background job's late end. A call
// final in its owner takes only a job's end: the frame repeats its result.
func (t *Translator) unannouncedUpdate(ctx context.Context, chatID marotte.ChatID, sc entryScope, turn *turnlog.Turn, tu *acpToolCallUpdateWire, content toolUpdateContent, attr FrameAttribution) {
	switch _, final, known := turn.CallOwner(tu.ToolCallID); {
	case known && !final:
		t.lateUpdate(ctx, chatID, attr, tu, content)
	case known || !t.fileUnannouncedRefusal(ctx, chatID, sc, turn, tu, content, attr):
		t.lateJobEnd(ctx, chatID, attr, tu, content)
	}
}

// fileUnannouncedRefusal files a call a PreToolUse hook refused before kiro-cli announced it: for a refused
// invoke_sub_agent or run_workflow, kiro-cli 3.8.0 sends only the failed tool_call_update, while its session record
// replays a create and that update. The pair is filed as the replay files it, so the live card is the reloaded one;
// a turn that closed first takes it late. A call any frame showed running was not refused.
func (t *Translator) fileUnannouncedRefusal(ctx context.Context, chatID marotte.ChatID, sc entryScope, turn *turnlog.Turn, tu *acpToolCallUpdateWire, content toolUpdateContent, attr FrameAttribution) bool {
	if turn.Ran(tu.ToolCallID) {
		return false
	}
	call, res, lane, ok := unannouncedRefusal(tu, content, turn.IssuerLane())
	if !ok {
		return false
	}
	sealed, err := turn.RefusedCall(ctx, lane, &call, &res)
	t.publishSealed(ctx, sc, sealed)
	switch {
	case errors.Is(err, turnlog.ErrClosed):
		late := lateRefusal(&call, &res, lane, false)
		late.Turn = turn.ID()
		t.fileLate(ctx, chatID, attr, late, nil)
	case err != nil:
		appendFailed(sc, "hook refusal", err)
	}
	return true
}

// unannouncedRefusal is the call entry, its result and its lane for a failed update a PreToolUse hook refused with no
// create on hand; ok is false for any other update.
func unannouncedRefusal(tu *acpToolCallUpdateWire, content toolUpdateContent, issuerLane string) (call marotte.EntryToolCall, res marotte.EntryToolResult, lane string, ok bool) {
	if tu.ToolCallID == "" {
		return call, res, "", false
	}
	create := refusedCreate(nil, tu)
	tc := toolCallFromWire(&create, "", toolUpdateContent{}, time.Now().UnixMilli())
	refusal, text := hookRefusalOf(tu, content, callToolOf(&tc))
	if refusal == nil {
		return call, res, "", false
	}
	lane = refusedLane(&create, issuerLane)
	call = marotte.EntryToolCallOf(&tc)
	tc.Output, tc.HookRefusal = text, refusal
	mergeToolMeta(&tc, tu)
	res = marotte.EntryToolResultOf(&tc)
	// The update's own title and kind, so a card the turn already holds keeps its own over the create's defaults.
	res.Title, res.Kind = displayText(tu.Title), tu.Kind
	return call, res, lane, true
}

// refusedCreate is the create a hook-refused call files: held, the replay's create when it sent one, with the update's
// title, input, locations and attribution over the fields it lacks, gated as any create.
func refusedCreate(held *acpToolCallWire, tu *acpToolCallUpdateWire) acpToolCallWire {
	var c acpToolCallWire
	if held != nil {
		c = *held
	}
	c.ToolCallID, c.Status = tu.ToolCallID, tu.Status
	c.Title = cmp.Or(c.Title, tu.Title)
	c.Kind = cmp.Or(c.Kind, tu.Kind)
	if !inputRevision(c.RawInput) {
		c.RawInput = tu.RawInput
	}
	if len(c.Locations) == 0 {
		c.Locations = tu.Locations
	}
	k, u := &c.Meta.Kiro, &tu.Meta.Kiro
	k.Kind = cmp.Or(k.Kind, u.Kind)
	k.AgentSubtaskID = cmp.Or(k.AgentSubtaskID, u.AgentSubtaskID)
	k.ToolID = cmp.Or(k.ToolID, u.ToolID)
	k.ServerName = cmp.Or(k.ServerName, u.ServerName)
	k.Timestamp = cmp.Or(k.Timestamp, u.Timestamp)
	c.gate()
	return c
}

// refusedLane is the lane a refused call files in. A sub-agent invocation's frame stamps the call's own id as its
// subtask, which names no delegate, so the stamp is cleared and the call files as an ordinary one in issuerLane.
func refusedLane(c *acpToolCallWire, issuerLane string) string {
	if c.Meta.Kiro.Kind != subagentInvocationKind {
		return c.Meta.Kiro.AgentSubtaskID
	}
	c.Meta.Kiro.Kind, c.Meta.Kiro.AgentSubtaskID = "", ""
	return issuerLane
}

// hookRefusalOf is the refusal a failed update that reached no terminal states in one of its engine result fields, with
// that field as the call's output. Each field is read on its own, so a diagnostic block beside the refusal neither
// hides it nor joins its text. The intercept must name the call's tool (marotte.InterceptFits).
func hookRefusalOf(tu *acpToolCallUpdateWire, content toolUpdateContent, tool callTool) (refusal *marotte.HookRefusal, text string) {
	if tu.Status != marotte.ToolFailed || content.terminalID != "" {
		return nil, ""
	}
	for _, field := range resultFields(tu) {
		text = sanitize.Output(field)
		var named string
		if refusal, named = marotte.HookRefusalOf(text); refusal != nil && marotte.InterceptFits(named, tool.id, tool.name, tool.kind) {
			return refusal, text
		}
	}
	return nil, ""
}

// refusalOver is an open call's hook refusal and the output its result files: the refusal's own text over output.
func refusalOver(tu *acpToolCallUpdateWire, content toolUpdateContent, tool callTool, output string) (refusal *marotte.HookRefusal, text string) {
	if !tool.ran {
		if refusal, text = hookRefusalOf(tu, content, tool); refusal != nil {
			return refusal, text
		}
	}
	return nil, output
}

// callTool is what a call's create says it runs: the engine's tool id, the transcript's tool name and its kind; ran
// is whether it reached a terminal, which no refused call does.
type callTool struct {
	id   string
	name string
	kind marotte.ToolKind
	ran  bool
}

// callToolOf is the identity a call's create states.
func callToolOf(tc *marotte.ToolCall) callTool {
	return callTool{id: tc.ToolID, name: tc.ToolName, kind: tc.Kind}
}

// resultFields is each text an update's result can carry: rawOutput as a string, its message and its error, and each
// content text.
func resultFields(tu *acpToolCallUpdateWire) []string {
	var fields []string
	var text string
	var out acpRawOutput
	switch {
	case json.Unmarshal(tu.RawOutput, &text) == nil:
		fields = append(fields, text)
	case json.Unmarshal(tu.RawOutput, &out) == nil:
		for _, f := range [...]string{out.Message, out.Error} {
			if f != "" {
				fields = append(fields, f)
			}
		}
	}
	for _, item := range tu.Content {
		if item.Type == contentTypeContent && item.Content.Text != "" {
			fields = append(fields, item.Content.Text)
		}
	}
	return fields
}

// updateTarget is the turn an update folds into: the run's turn for the step path,
// opened when the path has none, else the chat's own open turn, never opened here.
func (t *Translator) updateTarget(chatID marotte.ChatID, attr FrameAttribution) (*turnlog.Turn, bool) {
	if attr.Step {
		return t.runs.RunFoldTarget(context.Background(), runStepOf(&attr), chatID)
	}
	if attr.Subagent {
		return t.subagentLogs.SubagentOpenTurn(chatID, attr.SessionID)
	}
	return t.turns.OwnTurn(chatID)
}

// lateUpdate files a terminal update no open turn holds the call of, in the turn that does: KAS's own account of how
// a call its turn's close aborted ended, or a hook refusal kiro-cli never announced, filed with its call (a refused
// invocation in that turn's issuer lane). A chat files only a completion or a refusal: its close's abort
// stands for a call the reader's stop ended. A non-terminal late frame is dropped.
func (t *Translator) lateUpdate(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, tu *acpToolCallUpdateWire, content toolUpdateContent) {
	if !tu.Status.Terminal() {
		return
	}
	if call, res, lane, ok := unannouncedRefusal(tu, content, ""); ok {
		invocation := tu.Meta.Kiro.Kind == subagentInvocationKind
		t.fileLate(ctx, chatID, attr, lateRefusal(&call, &res, lane, invocation), nil)
		return
	}
	if !attr.Step && tu.Status != marotte.ToolCompleted {
		return
	}
	tc := marotte.ToolCall{ID: tu.ToolCallID, Title: displayText(tu.Title), Kind: tu.Kind}
	tc.Output = toolUpdateOutput("", tu.Status, tu, content)
	tc.Status = tu.Status
	tc.Diffs = content.diffs
	tc.Locations = tu.Locations
	tc.TerminalID = content.terminalID
	t.adoptTerminalOutput(chatID, &tc)
	mergeCheckpoint(&tc, tu.Meta.Kiro.Checkpoint)
	mergeToolMeta(&tc, tu)
	tc.Status, tc.DelegateStop = delegateGrade(tc.Status, tu.Meta.Kiro.StopReason, "")
	res := marotte.EntryToolResultOf(&tc)
	if inputRevision(tu.RawInput) {
		res.Input = tu.RawInput
	}
	e := marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID(tu.ToolCallID), Lane: tu.Meta.Kiro.AgentSubtaskID}
	setPayload(&e, res)
	t.fileLate(ctx, chatID, attr, &chat.LateResult{Result: &e}, nil)
}

// lateRan files a late progress frame's terminal as its call's tool_ran, so a refusal after it labels no call that ran.
func (t *Translator) lateRan(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, tu *acpToolCallUpdateWire, content toolUpdateContent) {
	if content.terminalID == "" || tu.Status.Terminal() {
		return
	}
	e := marotte.Entry{Kind: marotte.EntryKindToolRan, ID: marotte.ToolRanID(tu.ToolCallID), Lane: tu.Meta.Kiro.AgentSubtaskID}
	setPayload(&e, marotte.EntryToolRan{TerminalID: content.terminalID})
	t.fileLate(ctx, chatID, attr, &chat.LateResult{Result: &e}, nil)
}

// lateRefusal is a hook-refused call's late pair, the call filed in lane, or in its turn's issuer lane.
func lateRefusal(call *marotte.EntryToolCall, res *marotte.EntryToolResult, lane string, inIssuerLane bool) *chat.LateResult {
	ce := marotte.Entry{Kind: marotte.EntryKindToolCall, ID: call.ID, Lane: lane}
	setPayload(&ce, call)
	re := marotte.Entry{Kind: marotte.EntryKindToolResult, ID: marotte.ToolResultID(call.ID), Lane: lane}
	setPayload(&re, res)
	return &chat.LateResult{Call: &ce, Result: &re, InIssuerLane: inIssuerLane}
}

// fileLate files late in its call's turn, the step path's for a step frame, else the chat's, and announces what it
// filed; card titles a result filed alone, nil when the log's own call does.
func (t *Translator) fileLate(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, late *chat.LateResult, card *marotte.EntryToolCall) {
	if attr.Step {
		if err := t.runs.RunAppendLate(ctx, attr.RunID, attr.NodePath, late); err != nil {
			appendFailed(runScope(attr.RunID), "late tool_result", err)
		}
		return
	}
	if attr.Subagent {
		if err := t.subagentLogs.SubagentAppendLate(ctx, chatID, attr.SessionID, late); err != nil {
			appendFailed(subagentScope(chatID, attr.SessionID), "late tool_result", err)
		}
		return
	}
	sc := entryScope{chatID: chatID}
	filed, err := t.turns.AppendLate(ctx, chatID, late)
	sealed := make([]turnlog.Sealed, 0, len(filed))
	for _, e := range filed {
		if e.Kind == marotte.EntryKindToolCall {
			card = nil
			if c, ok := decodeCall(e); ok {
				card = &c
			}
			sealed = append(sealed, turnlog.Sealed{Entry: e})
			continue
		}
		sealed = append(sealed, turnlog.Sealed{Entry: e, Call: card})
	}
	t.publishSealed(ctx, sc, sealed)
	if err != nil {
		appendFailed(sc, "late tool_result", err)
	}
}

// decodeCall is a tool_call entry's payload.
func decodeCall(e *marotte.Entry) (marotte.EntryToolCall, bool) {
	var c marotte.EntryToolCall
	return c, json.Unmarshal(e.Payload, &c) == nil
}

// Every omitted field means "unchanged", so applying it to `before` reconstructs `after` exactly;
// the client keeps no accumulation rules.
func toolProgress(turn string, before, after *marotte.ToolCall) marotte.ToolProgressPayload {
	d := marotte.ToolProgressPayload{Turn: turn, ToolCallID: after.ID}
	if after.Title != before.Title {
		d.Title = after.Title
	}
	if after.Kind != before.Kind {
		d.Kind = after.Kind
	}
	if after.Status != before.Status {
		d.Status = after.Status
	}
	if after.DurationMs != before.DurationMs {
		d.DurationMs = after.DurationMs
	}
	d.OutputDelta, d.OutputReplace = outputDelta(before.Output, after.Output)
	deltaContent(&d, before, after)
	deltaAttachments(&d, before, after)
	deltaMarks(&d, before, after)
	deltaCard(&d, before, after)
	return d
}

// deltaCard sends the card title and loaded list when the frame changed them.
func deltaCard(d *marotte.ToolProgressPayload, before, after *marotte.ToolCall) {
	title, loaded := marotte.ToolCard(after)
	was, wasLoaded := marotte.ToolCard(before)
	if title != was {
		d.CardTitle = title
	}
	if !slices.Equal(loaded, wasLoaded) {
		d.Loaded = loaded
	}
}

// Only Diffs accumulates; the others are absolute and go entire whenever they change.
func deltaContent(d *marotte.ToolProgressPayload, before, after *marotte.ToolCall) {
	if !slices.Equal(after.OutputSpans, before.OutputSpans) {
		d.OutputSpans = after.OutputSpans
	}
	// Diffs only append (applyToolCallDiffs), so the tail is the whole change.
	if len(after.Diffs) > len(before.Diffs) {
		d.DiffsAppended = after.Diffs[len(before.Diffs):]
	}
	if !slices.Equal(after.Locations, before.Locations) {
		d.Locations = after.Locations
	}
	if !bytes.Equal(after.Input, before.Input) {
		d.Input = after.Input
	}
	if after.CodeIndex != nil && !reflect.DeepEqual(before.CodeIndex, after.CodeIndex) {
		d.CodeIndex = after.CodeIndex
	}
}

// Each is adopted once and never overwritten, so it appears on at most one frame per call.
func deltaAttachments(d *marotte.ToolProgressPayload, before, after *marotte.ToolCall) {
	if after.TerminalID != before.TerminalID {
		d.TerminalID = after.TerminalID
	}
	if after.AgentSubtaskID != before.AgentSubtaskID {
		d.AgentSubtaskID = after.AgentSubtaskID
	}
	if after.WorkflowID != before.WorkflowID {
		d.WorkflowID = after.WorkflowID
	}
	if after.Checkpoint != nil && *after.Checkpoint != derefCheckpoint(before.Checkpoint) {
		d.Checkpoint = after.Checkpoint
	}
	deltaMetaBlocks(d, before, after)
	if after.Job != nil && (before.Job == nil || (before.Job.End == nil) != (after.Job.End == nil)) {
		d.Job = after.Job
	}
}

// deltaMetaBlocks carries the _meta.kiro blocks mergeToolMeta adopts once: each appears only
// on the frame that first sets it.
func deltaMetaBlocks(d *marotte.ToolProgressPayload, before, after *marotte.ToolCall) {
	if before.Disclosed == nil && after.Disclosed != nil {
		d.Disclosed = after.Disclosed
	}
	if before.Denial == nil && after.Denial != nil {
		d.Denial = after.Denial
	}
	if before.Offload == nil && after.Offload != nil {
		d.Offload = after.Offload
	}
	if before.McpApp == nil && after.McpApp != nil {
		d.McpApp = after.McpApp
	}
	if before.McpAppView == nil && after.McpAppView != nil {
		d.McpAppView = after.McpAppView
	}
}

// One-way: the fold never clears a mark, so only the frame that SETS it carries it.
func deltaMarks(d *marotte.ToolProgressPayload, before, after *marotte.ToolCall) {
	if after.Declined && !before.Declined {
		d.Declined = true
	}
	if after.ClassifierApproved && !before.ClassifierApproved {
		d.ClassifierApproved = true
	}
	if before.ClassifierNote == "" && after.ClassifierNote != "" {
		d.ClassifierNote = after.ClassifierNote
	}
}

// outputDelta describes the change from one accumulated output to the next: the appended
// tail, or the whole new value when it does not extend the old (adoptTerminalOutput's
// replace at completion).
func outputDelta(before, after string) (delta string, replace bool) {
	if after == before {
		return "", false
	}
	if strings.HasPrefix(after, before) {
		return after[len(before):], false
	}
	return after, true
}

// derefCheckpoint returns the checkpoint's value, or the zero value for nil, so
// a nil-to-set transition compares as a change without a second nil branch.
func derefCheckpoint(c *marotte.ToolCheckpoint) marotte.ToolCheckpoint {
	if c == nil {
		return marotte.ToolCheckpoint{}
	}
	return *c
}

// parseToolUpdateContent extracts the sanitized output delta, any file diffs (made
// workspace-relative), and the terminal id from a tool_call_update's content blocks.
// A terminal block's text is not folded in: its bytes arrive on terminal/*.
func (t *Translator) parseToolUpdateContent(toolCallID string, items []acpToolCallContentBlock) toolUpdateContent {
	return parseToolContent(t.relPath, toolCallID, items)
}

// parseToolContent is the parser, taking the path normalizer so the session/load replay
// reuses it rather than a second switch over the content union. A func rather than a
// workDir string avoids two adjacent same-typed strings.
func parseToolContent(
	relPath func(string) string, toolCallID string, items []acpToolCallContentBlock,
) toolUpdateContent {
	var out toolUpdateContent
	var outputDelta, rawDelta strings.Builder
	for _, item := range items {
		switch {
		case item.Type == contentTypeContent && item.Content.Text != "":
			outputDelta.WriteString(sanitize.Output(item.Content.Text))
			outputDelta.WriteByte('\n')
			rawDelta.WriteString(item.Content.Text)
			rawDelta.WriteByte('\n')
		case item.Type == contentTypeDiff && item.Path != "":
			out.diffs = append(out.diffs, marotte.ToolDiff{
				Path: relPath(item.Path), OldText: item.OldText, NewText: item.NewText,
			})
		case item.Type == contentTypeTerminal && item.TerminalID != "":
			out.terminalID = item.TerminalID
		case !knownToolContentType(item.Type):
			// Guarded on the TYPE, not a bare default, which would also catch a known type whose
			// payload arm did not match.
			slog.Debug("tool call content block of an unmodelled type, dropped",
				"tool_call_id", toolCallID, "type", item.Type)
		}
	}
	out.output = outputDelta.String()
	out.rawText = rawDelta.String()
	// Once per frame, and only when nothing was extracted, so a claim-only tool logs nothing.
	if len(items) > 0 && out.output == "" && out.diffs == nil && out.terminalID == "" {
		slog.Debug("tool call carried content blocks that produced nothing to render",
			"tool_call_id", toolCallID, "blocks", len(items))
	}
	return out
}

// updateContent parses an update's content blocks, shared by the live fold and the replay. A failed update
// contributes no diff: KAS's diff then describes a write that never happened (a str_replace whose oldStr was
// not found sends the whole file against "").
func updateContent(relPath func(string) string, tu *acpToolCallUpdateWire) toolUpdateContent {
	content := parseToolContent(relPath, tu.ToolCallID, tu.Content)
	if tu.Status == marotte.ToolFailed {
		content.diffs = nil
	}
	return content
}

// Separate from the switch, whose arms pair a type with a payload condition.
func knownToolContentType(t string) bool {
	switch t {
	case contentTypeContent, contentTypeDiff, contentTypeTerminal:
		return true
	default:
		return false
	}
}

type toolUpdateContent struct {
	output string
	// rawText is output before sanitizing, compared against the unsanitized rawOutput.
	rawText    string
	terminalID string
	diffs      []marotte.ToolDiff
}

// applyToolCallUpdate folds a parsed tool_call_update into the in-flight tool call:
// status, appended output, replaced locations, appended diffs with line tracking.
func (t *Translator) applyToolCallUpdate(ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, turn *turnlog.Turn, open *turnlog.OpenCall, tc *marotte.ToolCall, tu *acpToolCallUpdateWire, content toolUpdateContent) {
	// Read off the wire fields before the output choice and the stop grading rewrite either.
	tool := callToolOf(tc)
	tool.kind, tool.ran = open.Created.Kind, tc.TerminalID != ""
	refusal, refusalText := refusalOver(tu, content, tool, "")
	// KAS sends title and kind nullish on an update; applying them unconditionally wipes the
	// initial tool_call's values.
	if tu.Title != "" {
		tc.Title = displayText(tu.Title)
	}
	if tu.Kind != "" {
		tc.Kind = tu.Kind
	}
	// BEFORE the status fold: one frame can carry both the link and `completed`, and the
	// completion's adoption needs the id or the output is never persisted.
	if tc.TerminalID == "" && content.terminalID != "" {
		tc.TerminalID = content.terminalID
	}
	t.applyToolCallStatus(ctx, chatID, attr, open.StartedTs, tc, tu)
	// A streamed call's terminal content restates the whole stream.
	if open.Streamed && tc.Status.Terminal() && content.output != "" {
		tc.Output = ""
	}
	tc.Output = toolUpdateOutput(tc.Output, tc.Status, tu, content)
	if refusal != nil {
		tc.Output, tc.HookRefusal = refusalText, refusal
	}
	t.gradeStoppedCall(chatID, turn, tc)
	if len(tu.Locations) > 0 {
		tc.Locations = tu.Locations
	}
	// The create frame's input can be partial (fs_append streams {path} first), and KAS's
	// permission request carries none, so the update's rawInput is the only full copy.
	if inputRevision(tu.RawInput) {
		tc.Input = tu.RawInput
	}
	t.applyToolCallDiffs(chatID, turn, tc, content.diffs)
	if tu.Meta.Kiro.AgentSubtaskID != "" && tu.Meta.Kiro.AgentSubtaskID != open.Lane {
		slog.Warn("tool_call_update lane disagrees with its call's lane; folding where the call is",
			"chat_id", chatID, "tool_call_id", tc.ID, "call_lane", open.Lane, "update_lane", tu.Meta.Kiro.AgentSubtaskID)
	}
	// AFTER the two folds above: it only grades a settled call and never competes for the output.
	applyRefusal(tc, tu.RawOutput)
	// Adopted once: a later frame cannot name a different run. An update call is excluded
	// because `update_workflow` echoes the same `workflowId` while starting nothing; without
	// this a refused plan update inherits the run's card and its refusal renders nowhere.
	// KAS names no tool on an ordinary call, so the payload shape is the only discriminator.
	if isUpdate := rawOutputStatesUpdate(tu.RawOutput); tc.WorkflowID == "" && !isUpdate {
		tc.WorkflowID = rawOutputWorkflowID(tu.RawOutput)
	}
	adoptCreatedSession(tc, tu.RawOutput)
	mergeCheckpoint(tc, tu.Meta.Kiro.Checkpoint)
	mergeToolMeta(tc, tu)
	// Last, so engineRefusal and gradeStoppedCall read KAS's own status.
	tc.Status, tc.DelegateStop = delegateGrade(tc.Status, tu.Meta.Kiro.StopReason, tc.DelegateStop)
}

// adoptCreatedSession records the session a local create_session call created, once: a later frame cannot name
// another.
func adoptCreatedSession(tc *marotte.ToolCall, raw json.RawMessage) {
	if tc.CreatedSession == "" {
		tc.CreatedSession = rawOutputCreatedSession(raw)
	}
}

// delegateGrade is a sub-agent result's status and stop, shared by the live fold and the replay so a
// reloaded card paints what the live one did. held is the stop already adopted ("" before any).
func delegateGrade(status marotte.ToolStatus, raw, held string) (graded marotte.ToolStatus, stop string) {
	if raw == "" {
		return status, held
	}
	stop = textsafe.SanitizeSingleLineBounded(raw, maxDelegateStopBytes)
	if !marotte.ConcludeStopReason(marotte.StopReason(stop)).Known && census.claimValue("delegateStopReason="+stop) {
		slog.Warn("wire census: UNKNOWN sub-agent stop reason, graded as stopped", "stop_reason", stop)
	}
	return marotte.DelegateStatus(status, marotte.StopReason(stop)), stop
}

// jsonNull is JSON's null literal, as a raw value spells it.
const jsonNull = "null"

// maxDelegateStopBytes bounds a stop reason: KAS's values are short identifiers.
const maxDelegateStopBytes = 64

// inputRevision reports whether an update's rawInput replaces the call's input. KAS's stream-error
// path sends the streamed args, which are {} for a call aborted before they landed.
func inputRevision(raw json.RawMessage) bool {
	switch string(bytes.TrimSpace(raw)) {
	case "", jsonNull, "{}":
		return false
	}
	return true
}

// One-way: keyed on a workflow tool's verdict field (rawOutputVerdict is present=false for every
// other tool), absent means taken, it only marks a call already settled `completed`, and never
// clears the mark. It reads a domain fact no other channel carries, never a restated outcome.
func applyRefusal(tc *marotte.ToolCall, raw json.RawMessage) {
	if tc.Status != marotte.ToolCompleted {
		return
	}
	if accepted, present := rawOutputVerdict(raw); present && !accepted {
		tc.Declined = true
	}
}

func toolCallContentOutput(tu *acpToolCallUpdateWire, content toolUpdateContent) string {
	if content.output == "" {
		return ""
	}
	if message := stringifiedRawOutputMessage(tu.RawOutput, content.rawText); message != "" {
		return sanitize.Output(message) + "\n"
	}
	return content.output
}

// gradeStoppedCall grades a call settling after a stop on this turn (marotte.StopGrade).
func (t *Translator) gradeStoppedCall(chatID marotte.ChatID, turn *turnlog.Turn, tc *marotte.ToolCall) {
	if tc.Status == marotte.ToolFailed {
		tc.Status = marotte.StopGrade(tc.Status, t.turns.StopCauseAfter(chatID, turn.ID()) != marotte.TurnStopNone)
	}
}

// appendOutputSegment joins a content segment onto the accumulated output on a line boundary:
// every content segment ends in '\n', but an adopted terminal snapshot may stop mid-line.
func appendOutputSegment(output, segment string) string {
	if output != "" && segment != "" && !strings.HasSuffix(output, "\n") {
		return output + "\n" + segment
	}
	return output + segment
}

// toolUpdateOutput is prior with one update's output appended, shared by the live fold and the
// replay projection. Content wins unless it is the stringified copy (stringifiedRawOutputMessage).
// With nothing accumulated, a bare rawOutput string is the fallback: KAS's only channel for a
// sub-agent's result, live and replayed, and for an edit whose diff block it suppressed.
func toolUpdateOutput(prior string, status marotte.ToolStatus, tu *acpToolCallUpdateWire, content toolUpdateContent) string {
	if out := appendOutputSegment(prior, toolCallContentOutput(tu, content)); out != "" {
		return out
	}
	text := rawOutputString(tu.RawOutput)
	if text == "" && status == marotte.ToolFailed {
		text = rawOutputFailureText(tu.RawOutput)
	}
	return sanitize.Output(text)
}

// applyToolCallStatus folds the update's status; a settled call puts the chat's working label back to thinking,
// unless a sub-agent session's call settled.
func (t *Translator) applyToolCallStatus(
	ctx context.Context, chatID marotte.ChatID, attr FrameAttribution, startedTs int64,
	tc *marotte.ToolCall, tu *acpToolCallUpdateWire,
) {
	if tu.Status == "" {
		return
	}
	tc.Status = tu.Status
	if tu.Status != marotte.ToolCompleted && tu.Status != marotte.ToolFailed {
		return
	}
	// KAS can send several terminal status frames for one call; the first measurement stands.
	if tc.DurationMs == 0 && startedTs > 0 {
		tc.DurationMs = int(time.Now().UnixMilli() - startedTs)
	}
	t.adoptTerminalOutput(chatID, tc)
	if attr.Subagent {
		return
	}
	t.bus.Broadcast(ctx, marotte.NewEvent(marotte.EventWorkingLabel, chatID,
		marotte.WorkingLabelPayload{Label: marotte.WorkingLabelThinking}))
}

// applyToolCallDiffs appends an update's diffs to the card and, once the tool succeeded,
// records the file changes. Only `completed` feeds the ledger: KAS repeats a write's
// diff on every streaming frame, so a failed write would otherwise count.
func (t *Translator) applyToolCallDiffs(
	chatID marotte.ChatID, turn *turnlog.Turn, tc *marotte.ToolCall, diffs []marotte.ToolDiff,
) {
	if len(diffs) == 0 {
		return
	}
	tc.Diffs = append(tc.Diffs, diffs...)
	if tc.Status != marotte.ToolCompleted {
		return
	}
	t.trackFileChanges(turn, diffs, false)
	t.lines.RecordFromDiffs(chatID, diffs, recency(), string(tc.Kind))
}

func recency() int {
	return int(time.Now().UnixMilli())
}

// adoptTerminalOutput copies a finished terminal's output onto its tool call so it
// survives a reload. A one-time copy because the terminal's first output precedes the
// update naming it; it wins over earlier ACP fragments. A miss is logged: an empty card
// looks exactly like a command that printed nothing.
func (t *Translator) adoptTerminalOutput(chatID marotte.ChatID, tc *marotte.ToolCall) {
	if tc.TerminalID == "" {
		return
	}
	text, spans, ok := t.terminals.Output(tc.TerminalID)
	if !ok {
		slog.Warn("terminal output missing at completion",
			"chat_id", chatID, "tool_call_id", tc.ID,
			"terminal_id", tc.TerminalID, "status", tc.Status,
			"output_bytes", len(tc.Output))
		return
	}
	if text == "" {
		return
	}
	tc.Output = text
	tc.OutputSpans = spans
}

// mergeToolMeta folds a tool_call_update's disclosure, denial, offload, code index and safety-check
// metadata into the buffered call, never overwriting a held value but the code index (mergeCodeIndex).
// A denial can arrive on the update, or be recognised from KAS's refusal text, which a policyDenial
// outranks.
func mergeToolMeta(tc *marotte.ToolCall, tu *acpToolCallUpdateWire) {
	if tc.Disclosed == nil {
		tc.Disclosed = disclosedFrom(tu.Meta.Kiro.DisclosedContext)
	}
	if tc.Denial == nil {
		tc.Denial = denialFrom(tu.Meta.Kiro.PolicyDenial)
	}
	if tc.Denial == nil {
		tc.Denial = engineRefusal(tu.Status, tc.TerminalID, tc.Output)
	}
	if tc.Offload == nil {
		tc.Offload = offloadFrom(tu.Meta.Kiro.OutputTransformation)
	}
	if ci := codeIndexFrom(tu.Meta.Kiro.CodeIndex); ci != nil {
		tc.CodeIndex = mergeCodeIndex(tc.CodeIndex, ci)
	}
	if tc.McpApp == nil {
		tc.McpApp = mcpAppFrom(tu.Meta.Kiro.McpApp)
	}
	if tc.McpAppView == nil && !tu.Status.Terminal() {
		tc.McpAppView = viewFrom(tu.Meta.Kiro.McpApp)
	}
	// One-way: a job is adopted once and gains its end once.
	if j := jobFrom(tu.Meta.Kiro.Job); j != nil && (tc.Job == nil || tc.Job.End == nil) {
		tc.Job = j
	}
	if tc.AgentSubtaskID == "" {
		tc.AgentSubtaskID = subagentJobID(tu.Meta.Kiro.Job)
	}
	tc.ClassifierApproved = tc.ClassifierApproved || tu.Meta.Kiro.TrustClassifierApproved
	if tc.ClassifierNote == "" {
		tc.ClassifierNote = classifierNote(tu.Meta.Kiro.TrustClassifier)
	}
}

// offloadFrom maps KAS's outputTransformation block onto the domain type: nil
// unless KAS offloaded the output to an absolute path.
func offloadFrom(in *acpOutputTransformation) *marotte.ToolOffload {
	if in == nil || in.Kind != "offloaded" || !filepath.IsAbs(in.AbsFilePath) || in.TotalChars < 0 {
		return nil
	}
	return &marotte.ToolOffload{Path: filepath.Clean(in.AbsFilePath), TotalChars: in.TotalChars}
}

// mergeCodeIndex folds frame into held: a frame with an outcome is the answer and replaces the list, and an
// outcome-less build-progress frame, which KAS sends per building folder, replaces only its own folders. It
// returns a new value, since deltaContent compares the held and folded values to decide what to send.
func mergeCodeIndex(held, frame *marotte.ToolCodeIndex) *marotte.ToolCodeIndex {
	if held == nil || frame.Outcome != "" {
		return frame
	}
	out := &marotte.ToolCodeIndex{Outcome: held.Outcome, Folders: slices.Clone(held.Folders)}
	for _, f := range frame.Folders {
		if i := slices.IndexFunc(out.Folders, func(h marotte.ToolCodeIndexFolder) bool {
			return h.WorkspaceRoot == f.WorkspaceRoot
		}); i >= 0 {
			out.Folders[i] = f
		} else {
			out.Folders = append(out.Folders, f)
		}
	}
	return out
}

// codeIndexFrom maps KAS's codeIndex block onto the domain type, every string made safe to display
// and kept as sent; a folder naming no root is dropped, and nil means the block said nothing.
func codeIndexFrom(in *acpCodeIndexMeta) *marotte.ToolCodeIndex {
	if in == nil {
		return nil
	}
	out := &marotte.ToolCodeIndex{Outcome: displayText(in.Outcome)}
	for i := range in.Folders {
		f := &in.Folders[i]
		if f.WorkspaceRoot == "" {
			continue
		}
		folder := marotte.ToolCodeIndexFolder{
			WorkspaceRoot: displayText(filepath.Clean(f.WorkspaceRoot)),
			Outcome:       displayText(f.Outcome),
		}
		if s := f.Store; s != nil {
			folder.Store = &marotte.CodeIndexStore{State: displayText(s.State), Summary: s.Summary}
		}
		if b := f.Build; b != nil {
			folder.Build = &marotte.CodeIndexBuild{State: displayText(b.State), Phase: displayText(b.Phase)}
		}
		out.Folders = append(out.Folders, folder)
	}
	if out.Outcome == "" && len(out.Folders) == 0 {
		return nil
	}
	return out
}

// mcpAppFrom maps KAS's mcpApp block onto the domain type: nil unless it names a view (namesView).
func mcpAppFrom(in *acpMcpApp) *marotte.ToolMcpApp {
	if !namesView(in) {
		return nil
	}
	app := &marotte.ToolMcpApp{
		ServerName: in.ServerName, ToolName: in.ToolName, ResourceURI: in.ResourceURI,
		ResultOmitted: in.ResultOmitted,
	}
	if len(in.Result) > 0 && string(in.Result) != "null" {
		app.Result = in.Result
	}
	return app
}

// viewFrom is the view a running call's mcpApp block names, with no result; nil unless it names a view (namesView).
func viewFrom(in *acpMcpApp) *marotte.ToolMcpAppView {
	if !namesView(in) {
		return nil
	}
	return &marotte.ToolMcpAppView{ServerName: in.ServerName, ToolName: in.ToolName, ResourceURI: in.ResourceURI}
}

// namesView is a block naming a server and a `ui://` resource, the only scheme an MCP App view is served from.
func namesView(in *acpMcpApp) bool {
	return in != nil && in.ServerName != "" && len(in.ResourceURI) > len("ui://") &&
		strings.EqualFold(in.ResourceURI[:len("ui://")], "ui://")
}

// disclosedFrom maps KAS's disclosedContext block onto the domain type; nil for anything
// but a disclose_context.
func disclosedFrom(in *acpDisclosedContext) *marotte.ToolDisclosed {
	if in == nil {
		return nil
	}
	return &marotte.ToolDisclosed{Type: in.Type, DisplayName: in.DisplayName, URI: in.URI}
}

// denialFrom maps KAS's policyDenial block onto the domain type. The outer `effect` is
// always "deny" and dropped; the rule's own effect is kept (an unanswered "ask" lands here).
func denialFrom(in *acpPolicyDenial) *marotte.ToolDenial {
	if in == nil {
		return nil
	}
	out := &marotte.ToolDenial{
		Capability: in.Capability,
		Resource:   in.Resource,
		Scope:      in.Scope,
		Source:     in.Source,
	}
	if in.MatchedRule != nil {
		out.Rule = &marotte.ToolDenialRule{
			Capability: in.MatchedRule.Capability,
			Effect:     in.MatchedRule.Effect,
			Match:      in.MatchedRule.Match,
			Exclude:    in.MatchedRule.Exclude,
		}
	}
	return out
}

// mergeCheckpoint folds a tool_call_update's _meta.kiro.checkpoint into the buffered call
// field by field: the key set varies between frames, so replacing the struct is lossy.
func mergeCheckpoint(tc *marotte.ToolCall, in *acpCheckpointMeta) {
	if in == nil || (in.Original == "" && in.Modified == "" && in.Local == "") {
		return
	}
	if tc.Checkpoint == nil {
		tc.Checkpoint = &marotte.ToolCheckpoint{}
	}
	if in.Original != "" {
		tc.Checkpoint.Original = in.Original
	}
	if in.Modified != "" {
		tc.Checkpoint.Modified = in.Modified
	}
	if in.Local != "" {
		tc.Checkpoint.Local = in.Local
	}
}

// localPath converts a wire path reference (KAS sends some as file:// URIs) to a local
// filesystem path. Anything that is not a LOCAL file:// URI is returned unchanged.
func localPath(ref string) string {
	// Cheap gate: this runs on every location and diff of every tool call.
	if !strings.Contains(ref, "://") {
		return ref
	}
	u, err := url.Parse(ref)
	if err != nil || u.Scheme != "file" || u.Path == "" {
		return ref
	}
	if u.Host != "" && u.Host != "localhost" {
		return ref
	}
	// u.Path is percent-decoded: "file:///w/hello%20world.sh" is "hello world.sh".
	return u.Path
}

// A path outside the workspace is returned unchanged. URI normalising lives here because that
// branch returns its input. The escape test is separator-precise (pathinside.RelEscapes).
func (t *Translator) relPath(ref string) string {
	return relPathIn(t.workDir, ref)
}

// relPathIn is relPath's rule without a Translator, for the session/load replay: a path
// left absolute would key ChangedFiles differently and leak the workspace root.
func relPathIn(workDir, ref string) string {
	abs := localPath(ref)
	if workDir == "" {
		return abs
	}
	clean := filepath.Clean(abs)
	root := filepath.Clean(workDir)
	rel, err := filepath.Rel(root, clean)
	if err != nil || pathinside.RelEscapes(rel) {
		return abs
	}
	return filepath.ToSlash(rel)
}
