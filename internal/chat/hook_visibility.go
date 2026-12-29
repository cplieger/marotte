package chat

import (
	"encoding/json"
	"slices"
	"strings"

	"github.com/cplieger/marotte/internal/marotte"
)

// internalToolTitle is the engine bookkeeping call the transcript never mounts, twin of static-src/tool-schema.ts
// INTERNAL_TOOL_TITLES: it neither joins nor breaks a tool-card run.
const internalToolTitle = "Fetching your cloud config"

// searchView is entries less what the transcript draws nothing for: every hidden hook's tool_call and tool_result
// while hooks.showStatus is off. entries itself is never modified.
func (s *Store) searchView(entries []marotte.Entry) []marotte.Entry {
	if s.hooksShown() {
		return entries
	}
	return withoutQuietHooks(entries)
}

func (s *Store) hooksShown() bool { return s.hookStatusShown == nil || s.hookStatusShown() }

func withoutQuietHooks(entries []marotte.Entry) []marotte.Entry {
	hidden := hiddenHookIDs(entries)
	if len(hidden) == 0 {
		return entries
	}
	return slices.DeleteFunc(slices.Clone(entries), func(e marotte.Entry) bool {
		id := e.ID
		switch e.Kind {
		case marotte.EntryKindToolCall:
		case marotte.EntryKindToolResult:
			id = marotte.ToolCallIDOfResult(e.ID)
		default:
			return false
		}
		_, gone := hidden[callKey{turn: e.Turn, id: id}]
		return gone
	})
}

// searchViews is each sub-agent's log through searchView, in place.
func (s *Store) searchViews(children []subagentRead) []subagentRead {
	for i := range children {
		children[i].entries = s.searchView(children[i].entries)
	}
	return children
}

// callKey is a call's turn and id: a call id is unique only within its turn.
type callKey struct {
	turn string
	id   string
}

// toolRunKey is one lane of one turn, the scope a lane's plan card, rewind row and prose run live in.
type toolRunKey struct {
	turn string
	lane string
}

// hiddenHookIDs are the quiet hooks' tool_calls, which the transcript mounts no card for while hooks.showStatus is
// off: the twin of static-src/hook-fold.ts hookRenders.
func hiddenHookIDs(entries []marotte.Entry) map[callKey]struct{} {
	results := settledResults(entries)
	hidden := make(map[callKey]struct{})
	for i := range entries {
		e := &entries[i]
		if e.Kind != marotte.EntryKindToolCall {
			continue
		}
		var call marotte.EntryToolCall
		key := callKey{turn: e.Turn, id: e.ID}
		if json.Unmarshal(e.Payload, &call) == nil && call.Kind == marotte.ToolKindHook && hookQuiet(&call, results[key]) {
			hidden[key] = struct{}{}
		}
	}
	return hidden
}

// silentSteers are the indexes of the steers that draw nothing where they were filed: a row a wake draws in its
// header (wakeFacts.drawn, chat-wide), and a dropped agent note its own turn read (readDrops).
func silentSteers(entries []marotte.Entry) map[int]struct{} {
	drawn := wakeFactsOf(entries).drawn
	readDrop := readDropsByTurn(entries)
	out := make(map[int]struct{})
	for i := range entries {
		e := &entries[i]
		if e.Kind != marotte.EntryKindSteer {
			continue
		}
		if _, woken := drawn[e.ID]; woken || readDropped(readDrop[e.Turn], e) {
			out[i] = struct{}{}
		}
	}
	return out
}

// readDropsByTurn is readDrops per turn, over the steer and steer_delivered entries it reads.
func readDropsByTurn(entries []marotte.Entry) map[string]map[string]struct{} {
	byTurn := make(map[string][]marotte.Entry)
	for i := range entries {
		if k := entries[i].Kind; k == marotte.EntryKindSteer || k == marotte.EntryKindSteerDelivered {
			byTurn[entries[i].Turn] = append(byTurn[entries[i].Turn], entries[i])
		}
	}
	out := make(map[string]map[string]struct{}, len(byTurn))
	for turn, es := range byTurn {
		out[turn] = readDrops(es)
	}
	return out
}

// newestReverts is each lane's newest turn_revert index per turn, the one row the transcript draws.
func newestReverts(entries []marotte.Entry) map[toolRunKey]int {
	out := make(map[toolRunKey]int)
	for i := range entries {
		if e := &entries[i]; e.Kind == marotte.EntryKindTurnRevert {
			out[toolRunKey{turn: e.Turn, lane: e.Lane}] = i
		}
	}
	return out
}

// settledResults maps each tool_call to its tool_result.
func settledResults(entries []marotte.Entry) map[callKey]*marotte.EntryToolResult {
	out := make(map[callKey]*marotte.EntryToolResult)
	for i := range entries {
		e := &entries[i]
		if e.Kind != marotte.EntryKindToolResult {
			continue
		}
		var res marotte.EntryToolResult
		if json.Unmarshal(e.Payload, &res) == nil {
			out[callKey{turn: e.Turn, id: marotte.ToolCallIDOfResult(e.ID)}] = &res
		}
	}
	return out
}

// hookQuiet is a hook that settled completed and printed nothing, its whole output read through Printed where a bound
// cut it: the twin of static-src/hook-fold.ts hookQuiet.
func hookQuiet(call *marotte.EntryToolCall, res *marotte.EntryToolResult) bool {
	status, output, printed := call.Status, call.Output, call.Printed
	if res != nil {
		status = res.Status
		if res.Output != "" {
			output, printed = res.Output, res.Printed
		}
	}
	return status == marotte.ToolCompleted && !printed && strings.TrimSpace(output) == ""
}
