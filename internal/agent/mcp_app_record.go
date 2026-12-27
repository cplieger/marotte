package agent

import (
	"context"
	"encoding/json"
	"log/slog"

	"github.com/cplieger/marotte/internal/durable"
	"github.com/cplieger/marotte/internal/ids"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
	"github.com/cplieger/marotte/internal/wirenum"
)

// mcpAppCallsPerCard bounds the per-call app_call entries one card's log holds; later calls are counted.
const mcpAppCallsPerCard = 200

// appCallsFiled counts the calls of callID's card in turn that hold per-call app_call entries.
func appCallsFiled(entries []marotte.Entry, turn, callID string) int {
	calls := map[string]struct{}{}
	for i := range entries {
		e := &entries[i]
		if e.Kind != marotte.EntryKindAppCall || e.Turn != turn {
			continue
		}
		var p marotte.EntryAppCall
		if json.Unmarshal(e.Payload, &p) == nil && p.ToolCallID == callID && p.More == 0 {
			calls[p.CallID] = struct{}{}
		}
	}
	return len(calls)
}

// startAppCall files call's started row before it reaches the engine, so a restart or a lost end write still
// leaves its row. A call past the card's cap files no row of its own: the mount's first such call files the
// mount's started counter row instead, and every call is counted at its end. An error means the row could not be
// written, and the call must not run.
func (rt *Runtime) startAppCall(m *mcpAppMount, call *appCall) error {
	if !rt.mcpApps.claimRow(m) {
		return rt.startAppCounter(m)
	}
	c := call.EntryAppCall
	c.ToolCallID, c.More, c.Status = m.callID, 0, marotte.AppCallStarted
	if err := rt.appendAppCall(m, marotte.AppCallID(c.CallID), &c); err != nil {
		rt.mcpApps.unclaimRow(m)
		return err
	}
	call.started = true
	return nil
}

// recordAppCall files the end of one call beginCall admitted into m, in its card's turn and lane, or counts it once
// the card holds mcpAppCallsPerCard entries. Its end is broadcast either way: a counted call files no entry
// that would end its live row. The card's last call ending cancels the asks its view calls raised.
func (rt *Runtime) recordAppCall(m *mcpAppMount, call *appCall) {
	file, more, idle := rt.mcpApps.endCall(m, call.CallID, call.started)
	c := call.EntryAppCall
	c.ToolCallID, c.More = m.callID, 0
	switch {
	case call.started:
		_ = rt.appendAppCall(m, marotte.AppCallEndID(c.CallID), &c)
	case file:
		_ = rt.appendAppCall(m, marotte.AppCallID(c.CallID), &c)
	}
	if idle {
		rt.bus.cancelAppViewAsks(context.Background(), m.chat, m.session, m.callID)
	}
	rt.publishAppCallState(m, call, call.Status)
	if more > 0 {
		rt.recordAppCounter(m, more)
	}
}

// startAppCounter files m's started counter row once, before its first call past the card's cap runs.
func (rt *Runtime) startAppCounter(m *mcpAppMount) error {
	m.markerMu.Lock()
	defer m.markerMu.Unlock()
	if m.marker != "" {
		return nil
	}
	marker := m.callID + ":more:" + ids.NewMessageID()
	c := marotte.EntryAppCall{ToolCallID: m.callID, CallID: marker, Status: marotte.AppCallStarted, More: 1}
	if err := rt.appendAppCall(m, marotte.AppCallID(marker), &c); err != nil {
		return err
	}
	m.marker = marker
	return nil
}

// recordAppCounter files one counter for more calls of m past its card's cap: the end row of m's started counter
// row, or a counter of its own when no call past the cap reached the engine. A log is append-only, so each mount
// that went past the cap files its own counter once, at its end.
func (rt *Runtime) recordAppCounter(m *mcpAppMount, more int) {
	m.markerMu.Lock()
	marker := m.marker
	m.markerMu.Unlock()
	if marker == "" {
		_ = rt.appendAppCall(m, marotte.AppCallID(m.callID+":more:"+ids.NewMessageID()),
			&marotte.EntryAppCall{ToolCallID: m.callID, More: wirenum.Int(more)})
		return
	}
	_ = rt.appendAppCall(m, marotte.AppCallEndID(marker), &marotte.EntryAppCall{ToolCallID: m.callID, CallID: marker, More: wirenum.Int(more)})
}

func (rt *Runtime) appendAppCall(m *mcpAppMount, id string, p *marotte.EntryAppCall) error {
	raw, err := json.Marshal(p)
	if err != nil {
		slog.Error("mcp app: encode app_call", "chat_id", m.chat, "error", err)
		return err
	}
	// Not the mount's context: a call that ends as its mount does is still recorded.
	ctx := durable.Context(context.Background())
	e := &marotte.Entry{ID: id, Turn: m.turn, Lane: m.lane, Kind: marotte.EntryKindAppCall, Payload: raw}
	if err := rt.coord.chatStore.Sink(m.chat).Append(ctx, e); err != nil {
		slog.Warn("mcp app: record app_call", "chat_id", m.chat, "turn", m.turn, "tool_call_id", m.callID, "error", err)
		return err
	}
	translate.PublishAppended(ctx, rt.bus, m.chat, "", e)
	return nil
}
