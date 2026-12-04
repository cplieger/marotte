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
	// turns is each call id's turns in the order they first held it, which Owner reads newest first.
	turns map[string][]string
	// open is each turn's calls in create order, the order a close aborts them in.
	open map[string][]string
}

type settleKey struct{ turn, call string }

type callFate struct {
	// tool is what the create says it runs, which a refusal's intercept must name (InterceptFits).
	tool  callIdentity
	stage settleStage
	// ran is whether any frame showed the call reached a terminal, so no hook refused it.
	ran bool
	// settledCreate is a create filed with a terminal status (a hook's card), which a close never aborts.
	settledCreate bool
}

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
	return &Settlement{calls: make(map[settleKey]*callFate), turns: make(map[string][]string), open: make(map[string][]string)}
}

func (s *Settlement) fate(turn, id string) *callFate {
	k := settleKey{turn, id}
	f := s.calls[k]
	if f == nil {
		f = &callFate{}
		s.calls[k] = f
		s.turns[id] = append(s.turns[id], turn)
	}
	return f
}

// Settle decides whether e, a tool_call or tool_result entry of turn e.Turn, files; any other kind always does.
// A create files once per (turn, call); a close's provisional result only over an open create; the first engine
// result over anything but a final one, replacing a provisional abort. A result for a call that ran has its
// hook_refusal cleared in e.Payload. The caller runs commit once e is filed, which records the call's new stage.
func (s *Settlement) Settle(e *Entry) (commit func(), ok bool) {
	switch e.Kind {
	case EntryKindToolCall:
		return s.settleCreate(e)
	case EntryKindToolResult:
		return s.settleResult(e)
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
		if ran {
			s.NoteRan(e.Turn, e.ID)
		}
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
		return func() { s.settle(e.Turn, id, stageProvisional, false) }, true
	}
	if f != nil && f.stage == stageFinal {
		return nil, false
	}
	ran := r.TerminalID != ""
	if r.HookRefusal != nil && (ran || s.Ran(e.Turn, id) || !f.refusedBy(r.Output)) {
		clearHookRefusal(e)
	}
	return func() { s.settle(e.Turn, id, stageFinal, ran) }, true
}

// refusedBy reports whether an intercept text refuses the call f's create announced: one f knows nothing of fits.
func (f *callFate) refusedBy(output string) bool {
	if f == nil || f.stage == stageUnseen {
		return true
	}
	named, ok := InterceptedTool(output)
	return ok && InterceptFits(named, f.tool.id, f.tool.name, f.tool.kind)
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

// NoteRan records that a frame showed call id of turn reached a terminal, create or not.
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

// Owner is the turn a frame for call id belongs to among turns: the newest that holds the call's create or result,
// else the newest with evidence for it; false when none of them knows the call.
func (s *Settlement) Owner(id string, turns []string) (string, bool) {
	var evidence string
	for _, turn := range slices.Backward(s.turns[id]) {
		if !slices.Contains(turns, turn) {
			continue
		}
		if s.Holds(turn, id) {
			return turn, true
		}
		if evidence == "" {
			evidence = turn
		}
	}
	return evidence, evidence != ""
}

// PendingOwner is the newest of turns holding call id's create with no final result, the turn a late engine frame
// for it settles; a call final in its turn and seen again in a newer turn is that turn's reused id, so false.
func (s *Settlement) PendingOwner(id string, turns []string) (string, bool) {
	for _, turn := range slices.Backward(s.turns[id]) {
		if !slices.Contains(turns, turn) {
			continue
		}
		if st := s.stage(turn, id); st == stageOpen || st == stageProvisional {
			return turn, true
		}
	}
	return "", false
}

// Open is turn's calls with a create and no result, in create order: what a close aborts.
func (s *Settlement) Open(turn string) []string {
	return slices.Clone(s.open[turn])
}

// SupersedeResult replaces a record's aborted result with the engine's own, rec the record's and engine the
// replay's: its status, and its refusal with the refusal's text as output unless the record saw the call reach a
// terminal. The caller owns the decision that engine supersedes rec.
func SupersedeResult(rec, engine *EntryToolResult) {
	rec.Status, rec.Provisional = engine.Status, false
	if rec.TerminalID == "" && engine.HookRefusal != nil {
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

func isSteeringCall(id string) bool {
	return len(id) >= len(SteeringCallIDPrefix) && id[:len(SteeringCallIDPrefix)] == SteeringCallIDPrefix
}
