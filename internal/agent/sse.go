package agent

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/cplieger/go/sse/v2"
	"github.com/cplieger/marotte/internal/logsafe"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/wirenum"
	"github.com/cplieger/marotte/internal/workspace"
)

// Without it the connect is a v2 bundle, which still needs numeric floor/head on `connected` and
// the per-item pending replay.
const wireHeader = "SSE-Wire"

const clientTagHeader = "SSE-Client"

// Broadcast publishes evt on its topic: every connection receives the broadcast topic "", and a run topic reaches
// only a connection whose scope holds it.
func (b *bus) Broadcast(_ context.Context, evt marotte.ServerEvent) {
	b.emit(evt)
}

// It touches evt.Subject only for chat_status, taking the stamp MergeStamped minted with the
// payload.
func (b *bus) emit(evt marotte.ServerEvent) {
	if b.observe != nil {
		b.observe(&evt)
	}
	switch evt.Type {
	case marotte.EventChatStatus:
		// A producer of this event must not hold chatLifecycle.mu: stageStatusDesc takes it (non-reentrant).
		if p, ok := evt.Payload.(marotte.ChatStatusPayload); ok {
			// The raw description: Turn.statusDesc is this turn's declaration.
			b.stageStatusDesc(evt.ChatID, p.Description)
			// The merged payload, since the client replaces both fields. evt is a value.
			evt.Payload, evt.Subject = b.chatStatus.mergeStamped(evt.ChatID, p)
		}
	case marotte.EventTurnClosed:
		b.chatStatus.clearAtTurnEnd(evt.ChatID)
	case marotte.EventWorkingLabel:
		// No tab reads it: a run chat id names no chat in the client's store, and the run tab paints from its log.
		if marotte.IsRunHostChat(evt.ChatID) {
			return
		}
	default:
	}
	data, err := json.Marshal(evt)
	if err != nil {
		slog.Error("emit marshal", "type", evt.Type, "error", err)
		return
	}
	_, err = b.fanout.Publish(sse.Event{Topic: evt.Topic, Data: data})
	if err == nil {
		return
	}
	if !errors.Is(err, sse.ErrFrameTooLarge) {
		slog.Error("emit publish", "type", evt.Type, "error", err)
		return
	}
	// The hub refused the frame. A stamped frame is recovered through subject_changed's refetch; an unstamped one
	// that large is dropped and logged.
	if evt.Subject == nil {
		slog.Error("emit: frame exceeds the hub's cap and carries no subject; dropped",
			"type", evt.Type, "chat_id", evt.ChatID, "bytes", len(data), "cap", sse.MaxFrameBytes)
		return
	}
	slog.Warn("emit: frame exceeds the hub's cap; publishing subject_changed instead",
		"type", evt.Type, "chat_id", evt.ChatID, "bytes", len(data), "cap", sse.MaxFrameBytes,
		"kind", evt.Subject.Kind, "ref", logsafe.Field(evt.Subject.Ref))
	substitute := marotte.NewEvent(marotte.EventSubjectChanged, evt.ChatID, marotte.SubjectChangedPayload{})
	substitute.Subject = evt.Subject
	substitute.Topic = evt.Topic
	data, err = json.Marshal(substitute)
	if err != nil {
		slog.Error("emit marshal", "type", substitute.Type, "error", err)
		return
	}
	if _, err := b.fanout.Publish(sse.Event{Topic: substitute.Topic, Data: data}); err != nil {
		slog.Error("emit publish", "type", substitute.Type, "error", err)
	}
}

// The sse library owns the transport; marotte owns the connected handshake and the initial state
// the event log cannot give.
func (rt *Runtime) handleSSE(w http.ResponseWriter, r *http.Request) {
	legacy := r.Header.Get(wireHeader) == ""
	tag := r.Header.Get(clientTagHeader)
	client := "v3"
	if legacy {
		client = "legacy"
	}

	// A reconnect brings the server's own live settings, notification toggles included, up to a hand edit made while
	// the stream was down.
	if r.Header.Get("Last-Event-ID") != "" {
		rt.syncProcessLive(r.Context())
	}

	// Counted and logged in the hook, which runs only for a connection Serve accepts: a refused
	// SSE-Topics, the cap and a missing flusher answer before it.
	connected := false
	rt.bus.fanout.Serve(armedWriter(&rt.bus.closeAfter, w), r,
		sse.WithRequestScope(principalOf(r)),
		sse.WithClientTag(tag),
		sse.WithOnConnect(func(sw *sse.Writer, h sse.Hello) error {
			connected = true
			if legacy {
				rt.bus.legacyConnects.Add(1)
			} else {
				rt.bus.v3Connects.Add(1)
			}
			slog.Info("SSE connected", "client", client,
				"last_event_id", logsafe.Field(r.Header.Get("Last-Event-ID")))
			return rt.streamInitialState(sw, &h, legacy)
		}),
	)
	if connected {
		slog.Info("SSE disconnected", "client", client)
	}
}

// The connect payload's two list bounds, policy numbers: exceeding one is the defect, never the constant.
const (
	// maxBusyChats bounds the handshake's busy list: 256 rows of ~116 bytes ≈ 30 KiB, far past any real chat count.
	maxBusyChats = 256
	// maxConnectLiveRuns bounds the handshake's live-run inventory: 128 rows of ~100 bytes ≈ 12.8 KiB. The single-run
	// rule is a product rule, not a bound; stale leases are what inflate it.
	maxConnectLiveRuns = 128
)

// streamInitialState is the WithOnConnect body: `connected`, then workspace state the event log cannot give. A v3
// connect gets pending_snapshot and status_snapshot, each whole and stamped; a legacy one gets the per-item
// replay and numeric floor/head. Frames are id-less and unnamed (v2 reads onmessage); `connected` has no Subject.
func (rt *Runtime) streamInitialState(sw *sse.Writer, h *sse.Hello, legacy bool) error {
	busy, busyRev := rt.coord.turns.busyState()
	// Withheld rather than truncated, so the client retracts nothing.
	busyStated := len(busy) <= maxBusyChats
	if !busyStated {
		slog.Warn("connect busy-chat list withheld: over cap", "cap", maxBusyChats, "count", len(busy))
		busy = nil
	}
	liveRuns, liveRunsStamp := rt.runs.liveRunRowsStamped()
	liveRunsStated := len(liveRuns) <= maxConnectLiveRuns
	if !liveRunsStated {
		slog.Warn("connect live-run inventory withheld: over cap",
			"cap", maxConnectLiveRuns, "count", len(liveRuns))
		liveRuns = nil
	}
	connected := marotte.ConnectedPayload{
		Workspace:       rt.lifecycle.workDir,
		KiroSteering:    workspace.KiroSteeringDir(),
		Busy:            busy,
		BusyRev:         busyRev,
		LiveRuns:        liveRuns,
		BusyStated:      busyStated,
		LiveRunsStated:  liveRunsStated,
		LiveRunsVersion: liveRunsStamp.Version,
		Build:           rt.build,
	}
	if legacy {
		// The v2 bundle reads floor 0 as "not resumed, refetch".
		var floor wirenum.Counter
		if h.Resumed {
			floor = wirenum.CounterOf(h.Floor)
		}
		connected.Floor, connected.Head = &floor, new(wirenum.CounterOf(h.Head))
	}
	writeEvent := func(evt marotte.ServerEvent) error {
		data, err := json.Marshal(evt)
		if err != nil {
			slog.Error("connect: marshal frame", "type", evt.Type, "error", err)
			return nil //nolint:nilerr // skip the unmarshalable frame, keep the stream
		}
		err = sw.Event("", data)
		if errors.Is(err, sse.ErrFrameTooLarge) {
			// Refused before any byte is written, so the stream is intact; failing the hook would fail every connect.
			slog.Error("connect: frame exceeds the hub's cap; skipped", "type", evt.Type, "bytes", len(data),
				"cap", sse.MaxFrameBytes)
			return nil
		}
		return err
	}
	if err := writeEvent(marotte.NewEvent(marotte.EventConnected, "", connected)); err != nil {
		return err
	}
	if legacy {
		return rt.replayLegacyState(writeEvent)
	}
	pending, pendingStamp := rt.pendingSnapshotStamped()
	pendingFrame := marotte.NewEvent(marotte.EventPendingSnapshot, "", pending)
	pendingFrame.Subject = pendingStamp
	if err := writeEvent(pendingFrame); err != nil {
		return err
	}
	// A reconnect is a trigger: every run marotte answers for is read again.
	rt.runs.kickAllAsks()
	status, statusStamp := rt.bus.chatStatus.snapshotStamped(rt.coord.turns.ownTurns())
	statusFrame := marotte.NewEvent(marotte.EventStatusSnapshot, "", status)
	statusFrame.Subject = statusStamp
	return writeEvent(statusFrame)
}

// replayLegacyState is the per-item replay v2 decoders know: pending permissions and steers, then
// waiting statuses of idle chats. Kept while a v2 bundle can exist.
func (rt *Runtime) replayLegacyState(writeEvent func(marotte.ServerEvent) error) error {
	if err := rt.replayPendingPermissions(writeEvent); err != nil {
		return err
	}
	// KAS holds the steering buffer and nothing can read it back (replayPendingSteers).
	if err := rt.replayPendingSteers(writeEvent); err != nil {
		return err
	}
	return rt.replayWaitingStatus(writeEvent, rt.coord.turns.ownTurns())
}

// replayWaitingStatus emits chat_status for every chat left waiting on a person whose turn is not running.
func (rt *Runtime) replayWaitingStatus(
	writeFn func(marotte.ServerEvent) error,
	open map[marotte.ChatID]*activeTurn,
) error {
	for id, p := range rt.bus.chatStatus.snapshot() {
		if _, busy := open[id]; busy {
			continue
		}
		if p.Status != marotte.ChatStatusWaitingOnUser {
			continue
		}
		if err := writeFn(marotte.NewEvent(marotte.EventChatStatus, id, p)); err != nil {
			return err
		}
	}
	return nil
}

// replayPendingPermissions sends every unresolved permission_needed to a new client, however old: KAS holds the request open until answered.
func (rt *Runtime) replayPendingPermissions(writeFn func(marotte.ServerEvent) error) error {
	for _, evt := range rt.bus.pendingPerms.list("") {
		if err := writeFn(evt); err != nil {
			return err
		}
	}
	return nil
}
