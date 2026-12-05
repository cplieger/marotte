package marotte

import (
	"encoding/json"
	"errors"
	"slices"
)

// ErrSettled is a log's answer for a tool_call or tool_result entry Settle refused: the call already holds that
// create or a final result, so nothing was filed. It is not a write failure.
var ErrSettled = errors.New("tool call already settled")

// Settlement is a log's record of how far each tool call settled, keyed by turn and call id. Settle is the one
// decision on what a call's next create or result files, whichever path writes it; not safe for concurrent use.
type Settlement struct {
	calls map[settleKey]*callFate
	// open is each turn's calls in create order, the order a close aborts them in.
	open map[string][]string
}

type settleKey struct{ turn, call string }

type callFate struct {
	// carry is the provisional abort's card fields (provisionalCarry), which an engine result omitting them keeps.
	carry map[string]json.RawMessage
	// tool is what the create says it runs, which a refusal's intercept must name (InterceptFits).
	tool  callIdentity
	stage settleStage
	// ran is whether any frame showed the call reached a terminal, so no hook refused it.
	ran bool
	// settledCreate is a create filed with a terminal status (a hook's card), which a close never aborts.
	settledCreate bool
}

// provisionalCarry are the fields a close's abort records from the call's fold (ClosedResult) and a late engine
// result may omit: without them the reloaded card joins the create's partial input and title.
var provisionalCarry = []string{"title", "kind", "input", "disclosed"}

type callIdentity struct {
	id, name string
	kind     ToolKind
}

type settleStage uint8

const (
	stageUnseen settleStage = iota
	stageOpen
	// stageProvisional is a close's aborted result, which the engine's own result for the call still replaces.
	stageProvisional
	stageFinal
)

// NewSettlement is an empty record.
func NewSettlement() *Settlement {
	return &Settlement{calls: make(map[settleKey]*callFate), open: make(map[string][]string)}
}

func (s *Settlement) fate(turn, id string) *callFate {
	k := settleKey{turn, id}
	f := s.calls[k]
	if f == nil {
		f = &callFate{}
		s.calls[k] = f
	}
	return f
}

// Settle decides whether e, a tool_call, tool_result or tool_ran entry of turn e.Turn, files; any other kind always
// does. A create files once per (turn, call); a close's provisional result only over an open create; the first engine
// result over anything but a final one, replacing a provisional abort unless it is a pre-execution refusal of another
// tool; a tool_ran once, before the call's final result. A result for a call that ran has its hook_refusal cleared in
// e.Payload. The caller runs commit once e is filed, which records the call's new stage.
func (s *Settlement) Settle(e *Entry) (commit func(), ok bool) {
	switch e.Kind {
	case EntryKindToolCall:
		return s.settleCreate(e)
	case EntryKindToolResult:
		return s.settleResult(e)
	case EntryKindToolRan:
		return s.settleRan(e)
	default:
		return func() {}, true
	}
}

// settleFacts is the part of a tool payload Settle reads.
type settleFacts struct {
	HookRefusal *HookRefusal `json:"hook_refusal"`
	Status      ToolStatus   `json:"status"`
	TerminalID  string       `json:"terminal_id"`
	Output      string       `json:"output"`
	ToolID      string       `json:"tool_id"`
	ToolName    string       `json:"tool_name"`
	Kind        ToolKind     `json:"kind"`
	Provisional bool         `json:"provisional"`
}

func (s *Settlement) settleCreate(e *Entry) (func(), bool) {
	if e.ID == "" || isSteeringCall(e.ID) {
		return func() {}, true
	}
	var c settleFacts
	_ = json.Unmarshal(e.Payload, &c)
	ran := c.TerminalID != ""
	if s.stage(e.Turn, e.ID) != stageUnseen {
		return nil, false
	}
	return func() {
		f := s.fate(e.Turn, e.ID)
		f.ran = f.ran || ran
		f.stage, f.settledCreate = stageOpen, c.Status.Terminal()
		f.tool = callIdentity{id: c.ToolID, name: c.ToolName, kind: c.Kind}
		if !f.settledCreate {
			s.open[e.Turn] = append(s.open[e.Turn], e.ID)
		}
	}, true
}

func (s *Settlement) settleResult(e *Entry) (func(), bool) {
	id := ToolCallIDOfResult(e.ID)
	if id == "" {
		return nil, false
	}
	var r settleFacts
	_ = json.Unmarshal(e.Payload, &r)
	f := s.calls[settleKey{e.Turn, id}]
	if r.Provisional {
		if f == nil || f.stage != stageOpen || f.settledCreate {
			return nil, false
		}
		return func() {
			s.settle(e.Turn, id, stageProvisional, false)
			f.carry = carriedFields(e.Payload)
		}, true
	}
	if f != nil && f.stage == stageFinal {
		return nil, false
	}
	ran := r.TerminalID != "" || s.Ran(e.Turn, id)
	if f.abortStandsOver(&r, ran) {
		return nil, false
	}
	if r.HookRefusal != nil && (ran || !f.refusedBy(r.Output)) {
		clearHookRefusal(e)
	}
	if f != nil && f.stage == stageProvisional {
		carryOnto(e, f.carry)
	}
	return func() {
		s.settle(e.Turn, id, stageFinal, ran)
		s.fate(e.Turn, id).carry = nil
	}, true
}

// carriedFields is payload's provisionalCarry fields, nil for none.
func carriedFields(payload json.RawMessage) map[string]json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(payload, &fields) != nil {
		return nil
	}
	var out map[string]json.RawMessage
	for _, k := range provisionalCarry {
		if v, ok := fields[k]; ok {
			if out == nil {
				out = make(map[string]json.RawMessage, len(provisionalCarry))
			}
			out[k] = v
		}
	}
	return out
}

// carryOnto adds to e's payload each carry field it omits.
func carryOnto(e *Entry, carry map[string]json.RawMessage) {
	if len(carry) == 0 {
		return
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(e.Payload, &fields) != nil {
		return
	}
	added := false
	for k, v := range carry {
		if _, ok := fields[k]; !ok {
			fields[k], added = v, true
		}
	}
	if !added {
		return
	}
	if raw, err := json.Marshal(fields); err == nil {
		e.Payload = raw
	}
}

// settleRan files a call's execution evidence once, so a log rescan rebuilds Ran; a call already final needs none.
func (s *Settlement) settleRan(e *Entry) (func(), bool) {
	id := ToolCallIDOfRan(e.ID)
	if id == "" || s.Ran(e.Turn, id) || s.stage(e.Turn, id) == stageFinal {
		return nil, false
	}
	return func() { s.fate(e.Turn, id).ran = true }, true
}

// refusedBy reports whether an intercept text refuses the call f's create announced: one f knows nothing of fits.
func (f *callFate) refusedBy(output string) bool {
	if f == nil || f.stage == stageUnseen {
		return true
	}
	named, ok := InterceptedTool(output)
	return ok && InterceptFits(named, f.tool.id, f.tool.name, f.tool.kind)
}

// abortStandsOver reports whether r, a late result for a call whose close filed a provisional abort, is another call's
// pre-execution refusal: failed, with no execution evidence (ran), its intercept text naming another tool than f's
// create announced. The card then keeps its close's abort. A result that completed or ran is the call's own, whatever
// its output quotes.
func (f *callFate) abortStandsOver(r *settleFacts, ran bool) bool {
	return f != nil && f.stage == stageProvisional && r.Status == ToolFailed && !ran && f.interceptsAnother(r.Output)
}

// interceptsAnother reports whether output is kiro-cli's whole intercept envelope (HookRefusalOf) refusing another tool
// than f's create announced. A header alone is no proof: an ordinary failure quoting one keeps its diagnostic.
func (f *callFate) interceptsAnother(output string) bool {
	refusal, named := HookRefusalOf(output)
	return refusal != nil && !InterceptFits(named, f.tool.id, f.tool.name, f.tool.kind)
}

func (s *Settlement) stage(turn, id string) settleStage {
	if f := s.calls[settleKey{turn, id}]; f != nil {
		return f.stage
	}
	return stageUnseen
}

func (s *Settlement) settle(turn, id string, stage settleStage, ran bool) {
	f := s.fate(turn, id)
	f.stage, f.ran = stage, f.ran || ran
	s.dropOpen(turn, id)
}

func (s *Settlement) dropOpen(turn, id string) {
	s.open[turn] = slices.DeleteFunc(s.open[turn], func(o string) bool { return o == id })
}

// clearHookRefusal drops hook_refusal from a tool_result entry's payload, leaving every other field as filed.
func clearHookRefusal(e *Entry) {
	var fields map[string]json.RawMessage
	if json.Unmarshal(e.Payload, &fields) != nil {
		return
	}
	delete(fields, "hook_refusal")
	if raw, err := json.Marshal(fields); err == nil {
		e.Payload = raw
	}
}

// NoteRan records that a frame showed call id of turn reached a terminal, create or not, in memory only: a log files
// a tool_ran entry instead, which Settle records.
func (s *Settlement) NoteRan(turn, id string) {
	if id != "" {
		s.fate(turn, id).ran = true
	}
}

// Ran reports whether any frame showed call id of turn reached a terminal.
func (s *Settlement) Ran(turn, id string) bool {
	f := s.calls[settleKey{turn, id}]
	return f != nil && f.ran
}

// Holds reports whether turn holds a create or a result for call id.
func (s *Settlement) Holds(turn, id string) bool {
	return s.stage(turn, id) != stageUnseen
}

// Owner is the turn of turns, in file order, a frame for call id belongs to when the frame names no turn: the newest
// knowing the call by a create, a result or its execution evidence. final reports the frame files nothing: that
// turn's call holds its engine result, so the frame repeats it, or an older turn knows the id too and the newest's
// call is not open, so the frame cannot say which issuance it settles. ok is false when none of turns knows the call.
// An older turn a newer reuse of the id shadows takes no such frame: its card keeps a close's abort rather than
// another turn's data.
func (s *Settlement) Owner(id string, turns []string) (turn string, final, ok bool) {
	for i, turn := range slices.Backward(turns) {
		if f := s.calls[settleKey{turn, id}]; f != nil {
			return turn, f.stage == stageFinal || f.stage != stageOpen && s.knownBefore(id, turns[:i]), true
		}
	}
	return "", false, false
}

// knownBefore reports whether any of turns knows call id.
func (s *Settlement) knownBefore(id string, turns []string) bool {
	return slices.ContainsFunc(turns, func(turn string) bool { return s.calls[settleKey{turn, id}] != nil })
}

// Open is turn's calls with a create and no result, in create order: what a close aborts.
func (s *Settlement) Open(turn string) []string {
	return slices.Clone(s.open[turn])
}

// SupersedeResult replaces a record's aborted result with the engine's own, rec the record's and engine the
// replay's: its status, and its refusal with the refusal's text as output unless the record saw the call reach a
// terminal, ran for a tool_ran it holds. The caller owns the decision that engine supersedes rec.
func SupersedeResult(rec, engine *EntryToolResult, ran bool) {
	rec.Status, rec.Provisional = engine.Status, false
	if !ran && rec.TerminalID == "" && engine.HookRefusal != nil {
		rec.HookRefusal, rec.Output = engine.HookRefusal, engine.Output
	}
}

// ClosedResult is the result a turn's close files for a call still in flight: aborted and provisional, carrying the
// fold's title, kind and disclosure so a reload titles the card as the live one was. A call kiro-cli moved into a
// background job returned to the model already, so it is sealed completed with its whole fold.
func ClosedResult(fold *ToolCall) EntryToolResult {
	if fold.Job != nil {
		r := EntryToolResultOf(fold)
		r.Status = ToolCompleted
		return r
	}
	return EntryToolResult{Title: fold.Title, Kind: fold.Kind, Status: ToolAborted, Disclosed: fold.Disclosed, Provisional: true}
}

// StopGrade is a settled call's status once marotte stopped its turn: KAS reports a cancelled call failed, and the
// stop is marotte's own fact. Never clears.
func StopGrade(status ToolStatus, stopped bool) ToolStatus {
	if stopped && status == ToolFailed {
		return ToolAborted
	}
	return status
}

func isSteeringCall(id string) bool {
	return len(id) >= len(SteeringCallIDPrefix) && id[:len(SteeringCallIDPrefix)] == SteeringCallIDPrefix
}
