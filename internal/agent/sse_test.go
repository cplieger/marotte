package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/go/slogx/capture"
	"github.com/cplieger/go/sse/v2"
	"github.com/cplieger/go/sse/v2/ssetest"
	"github.com/cplieger/marotte/internal/launchrule"
	"github.com/cplieger/marotte/internal/liveness"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/runlease"
	"github.com/cplieger/marotte/internal/subject"
	"github.com/cplieger/marotte/internal/wirenum"
)

// The transport is github.com/cplieger/go/sse's and tested there; these pin marotte's layer: emit and its
// topics, the frame-cap substitute, the handshake, the initial-state hook, the draining gate.

func TestEmit_AppendsToReplayBuffer(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	base := h.bus.fanout.Position().Head
	h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c1"})
	h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c2"})

	evts := ringSince(h, base)
	if len(evts) != 2 {
		t.Fatalf("replay len = %d, want 2", len(evts))
	}
	if evts[0].Offset >= evts[1].Offset {
		t.Errorf("event offsets not monotonic: %d → %d", evts[0].Offset, evts[1].Offset)
	}
	if !strings.Contains(string(evts[0].Event.Data), `"chat_id":"c1"`) {
		t.Errorf("payload not the marshaled ServerEvent: %s", evts[0].Event.Data)
	}
}

func TestEmit_CapsBufferAtReplayBufSize(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	for range replayBufSize + 100 {
		h.bus.emit(marotte.ServerEvent{Type: "test"})
	}
	pos := h.bus.fanout.Position()
	if pos.Head-pos.Floor+1 != uint64(replayBufSize) {
		t.Errorf("window = %d, want cap %d", pos.Head-pos.Floor+1, replayBufSize)
	}
}

// TestEmit_PublishesOnTheEventsTopic pins the publish topics: a chat's frame and a global one ride the
// broadcast topic "", which every connection receives, and a run's log frame rides "run:<workflowID>".
func TestEmit_PublishesOnTheEventsTopic(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	base := h.bus.fanout.Position().Head
	h.bus.emit(marotte.ServerEvent{Type: marotte.EventChatUpdated, ChatID: "c1"})
	h.bus.emit(marotte.ServerEvent{Type: marotte.EventConnected})
	h.bus.emit(marotte.ServerEvent{Type: marotte.EventEntryDelta, Topic: "run:wf_1"})

	got := ringSince(h, base)
	if len(got) != 3 {
		t.Fatalf("buffered = %d events, want 3", len(got))
	}
	wantTopics := []string{"", "", "run:wf_1"}
	for i, e := range got {
		if e.Event.Topic != wantTopics[i] {
			t.Errorf("event %d topic = %q, want %q", i, e.Event.Topic, wantTopics[i])
		}
	}
	if strings.Contains(string(got[2].Event.Data), "run:wf_1") {
		t.Errorf("the topic reached the frame's JSON: %s", got[2].Event.Data)
	}
}

// TestEmit_ARunChatsWorkingLabelIsNotPublished pins that a run step's working label, which no tab reads (a run
// chat id names no chat in the client's store), reaches no connection, while a chat's still does.
func TestEmit_ARunChatsWorkingLabelIsNotPublished(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	base := h.bus.fanout.Position().Head
	label := marotte.WorkingLabelPayload{Label: marotte.WorkingLabelThinking}
	h.bus.emit(marotte.NewEvent(marotte.EventWorkingLabel, marotte.RunHostChatID("wf_1"), label))
	h.bus.emit(marotte.NewEvent(marotte.EventWorkingLabel, "c1", label))

	got := ringSince(h, base)
	if len(got) != 1 || !strings.Contains(string(got[0].Event.Data), `"chat_id":"c1"`) {
		t.Fatalf("published %d frames, want only the chat's working label: %+v", len(got), got)
	}
}

// TestEmit_TheSubstituteRidesTheRefusedFramesTopic pins that an over-cap run frame's subject_changed reaches the
// connections the refused frame would have reached, and no others.
func TestEmit_TheSubstituteRidesTheRefusedFramesTopic(t *testing.T) {
	logs := &logCapture{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(logs, nil)))
	h, _, _ := newTestHub()
	base := len(h.bus.fanout.Snapshot())

	big := marotte.NewEvent(marotte.EventEntryAppended, "", marotte.EntryAppendedPayload{
		Entry: textEntry(t, "t1", 1, strings.Repeat("o", sse.MaxFrameBytes+1)), WorkflowID: "wf_1",
	})
	big.Topic = "run:wf_1"
	big.Subject = &marotte.SubjectStamp{Kind: "run_turn", Ref: "wf_1/t1", Version: "3"}
	h.bus.emit(big)

	ring := h.bus.fanout.Snapshot()[base:]
	if len(ring) != 1 {
		t.Fatalf("ring holds %d frames, want the one substitute", len(ring))
	}
	if !strings.Contains(string(ring[0].Event.Data), `"type":"subject_changed"`) {
		t.Fatalf("ring[0] is not the substitute: %.120s", ring[0].Event.Data)
	}
	if ring[0].Event.Topic != "run:wf_1" {
		t.Errorf("substitute topic = %q, want the refused frame's %q", ring[0].Event.Topic, "run:wf_1")
	}
}

// TestEmit_AStampedFrameOverTheCapBecomesSubjectChanged pins that an entry_appended past sse.MaxFrameBytes becomes one
// subject_changed carrying its stamp, with a Warn; a frame under the cap publishes intact.
func TestEmit_AStampedFrameOverTheCapBecomesSubjectChanged(t *testing.T) {
	logs := &logCapture{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	h, _, _ := newTestHub()
	base := len(h.bus.fanout.Snapshot())

	stamped := marotte.NewEvent(marotte.EventEntryAppended, "c1", marotte.EntryAppendedPayload{
		Entry: textEntry(t, "t1", 1, strings.Repeat("o", sse.MaxFrameBytes+1)),
	})
	stamped.Subject = &marotte.SubjectStamp{Kind: string(subject.KindChat), Ref: "c1", Version: "7"}
	h.bus.emit(stamped)

	small := marotte.NewEvent(marotte.EventEntryAppended, "c1", marotte.EntryAppendedPayload{
		Entry: textEntry(t, "t1", 2, strings.Repeat("o", 64<<10)),
	})
	h.bus.emit(small)

	ring := h.bus.fanout.Snapshot()[base:]
	if len(ring) != 2 {
		t.Fatalf("ring holds %d frames, want 2 (the substitute and the intact entry_appended)", len(ring))
	}
	var substitute marotte.ServerEvent
	if err := reencodeBytes(ring[0].Event.Data, &substitute); err != nil {
		t.Fatalf("decode ring[0]: %v", err)
	}
	if substitute.Type != marotte.EventSubjectChanged || substitute.ChatID != "c1" {
		t.Fatalf("ring[0] = %s for %q, want subject_changed for c1", substitute.Type, substitute.ChatID)
	}
	if substitute.Subject == nil || *substitute.Subject != *stamped.Subject {
		t.Errorf("subject_changed Subject = %+v, want the refused frame's %+v", substitute.Subject, *stamped.Subject)
	}
	if !strings.Contains(string(ring[1].Event.Data), `"type":"entry_appended"`) || !strings.Contains(string(ring[1].Event.Data), `"seq":2`) {
		t.Errorf("ring[1] is not the intact second entry_appended: %.80s", ring[1].Event.Data)
	}
	if !strings.Contains(logs.String(), "level=WARN") || !strings.Contains(logs.String(), "type=entry_appended") || !strings.Contains(logs.String(), "bytes=") {
		t.Errorf("no Warn naming entry_appended and the size: %s", logs.String())
	}
}

// textEntry is a sealed text entry of the given size in turn t1, the one frame able to outgrow the cap.
func textEntry(t *testing.T, turn string, seq uint64, text string) marotte.Entry {
	t.Helper()
	payload, err := json.Marshal(marotte.EntryText{Text: text})
	if err != nil {
		t.Fatalf("marshal text entry: %v", err)
	}
	return marotte.Entry{ID: fmt.Sprintf("%s-%d", turn, seq), Turn: turn, Kind: marotte.EntryKindText, Payload: payload, Seq: wirenum.CounterOf(seq)}
}

// TestEmit_AnUnstampedFrameOverTheCapIsDroppedWithAnError pins that no subject, no fetch to substitute.
func TestEmit_AnUnstampedFrameOverTheCapIsDroppedWithAnError(t *testing.T) {
	logs := &logCapture{}
	capture.SwapDefault(t, slog.New(slog.NewTextHandler(logs, nil)))
	h, _, _ := newTestHub()
	base := len(h.bus.fanout.Snapshot())

	h.bus.emit(marotte.NewEvent(marotte.EventError, "c1", marotte.ErrorPayload{
		Code: "huge", Message: strings.Repeat("x", sse.MaxFrameBytes+1),
	}))

	if n := len(h.bus.fanout.Snapshot()) - base; n != 0 {
		t.Errorf("ring holds %d frames, want 0: an unstamped over-cap frame has no substitute", n)
	}
	if !strings.Contains(logs.String(), "level=ERROR") || !strings.Contains(logs.String(), "type=error") {
		t.Errorf("no Error naming the dropped frame: %s", logs.String())
	}
}

func reencodeBytes(data []byte, into any) error {
	return reencode(rawJSON(data), into)
}

// rawJSON lets reencode carry encoded bytes without re-marshalling.
type rawJSON []byte

func (r rawJSON) MarshalJSON() ([]byte, error) { return []byte(r), nil }

// TestHandleSSE_AdvertisesReconnectDelay pins the hub's reconnect hint, which carries no type or id to assert otherwise.
func TestHandleSSE_AdvertisesReconnectDelay(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c1"})

	body := coldConnect(t, h, "").Body.String()
	want := fmt.Sprintf("retry: %d\n\n", liveness.ReconnectDelay.Milliseconds())
	if n := strings.Count(body, "retry: "); n != 1 {
		t.Fatalf("body carries %d retry: lines, want exactly 1 (a property of the connection, not of a frame): %q", n, body)
	}
	// Ahead of the replay and handshake, so it applies before the first drop.
	if !strings.HasPrefix(body, want) {
		t.Errorf("body does not open with %q: %q", want, body)
	}
}

// TestHandleSSE_KeepaliveIsANamedIDLessFrameOutsideTheRing pins the named keepalive: the client's name, no id:
// (Last-Event-ID stays put), never in the ring. Serial: it writes a package var read at construction.
func TestHandleSSE_KeepaliveIsANamedIDLessFrameOutsideTheRing(t *testing.T) {
	prev := keepaliveInterval
	keepaliveInterval = 10 * time.Millisecond
	t.Cleanup(func() { keepaliveInterval = prev })
	// The 120 ms window is bubble time, which moves only while the stream waits, so a slow connect cannot spend it
	// before the first beat.
	synctest.Test(t, func(t *testing.T) {
		h, _, _ := newTestHub()
		t.Cleanup(func() { shutdownHub(t, h) })
		h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c1"})
		headBefore := h.bus.fanout.Position().Head

		ctx, cancel := context.WithTimeout(t.Context(), 120*time.Millisecond)
		defer cancel()
		req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
		rec := httptest.NewRecorder()

		h.handleSSE(rec, req)

		body := rec.Body.String()
		var beats []string
		for frame := range strings.SplitSeq(body, "\n\n") {
			if strings.Contains(frame, "event: heartbeat") {
				beats = append(beats, frame)
			}
		}
		if len(beats) == 0 {
			t.Fatalf("handleSSE body carries no event: heartbeat frame, want at least one: %q", body)
		}
		for _, frame := range beats {
			hasData := false
			for line := range strings.SplitSeq(frame, "\n") {
				if strings.HasPrefix(line, "id:") {
					t.Errorf("handleSSE keepalive frame %q carries an id: line, want none", frame)
				}
				if strings.HasPrefix(line, "data: ") {
					hasData = true
				}
			}
			if !hasData {
				t.Errorf("handleSSE keepalive frame %q carries no data: line, want one so the browser dispatches it", frame)
			}
		}
		if headAfter := h.bus.fanout.Position().Head; headAfter != headBefore {
			t.Errorf("handleSSE ring head after keepalives = %d, want %d (a keepalive must not enter the replay ring)", headAfter, headBefore)
		}
	})
}

// ringSince is the replay ring after offset base, the head a test read before it emitted.
func ringSince(h *Runtime, base uint64) []sse.ReplayEvent {
	var out []sse.ReplayEvent
	for _, e := range h.bus.fanout.Snapshot() {
		if e.Offset > base {
			out = append(out, e)
		}
	}
	return out
}

func cursorAt(h *Runtime, offset uint64) string {
	return sse.Cursor{Epoch: h.bus.fanout.Position().Epoch, Offset: offset}.String()
}

func TestHandleSSE_ReplaysSinceLastEventID(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	base := h.bus.fanout.Position().Head

	h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c1"})
	h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c2"})
	h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c3"})

	ctx := hookOnlyContext(t)
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	req.Header.Set(wireHeader, "1")
	req.Header.Set("Last-Event-ID", cursorAt(h, base+1)) // skip c1 only
	rec := httptest.NewRecorder()

	h.handleSSE(rec, req)

	body := rec.Body.String()
	if strings.Contains(body, `"chat_id":"c1"`) {
		t.Errorf("replay included event <= Last-Event-ID: %s", body)
	}
	if !strings.Contains(body, `"chat_id":"c2"`) || !strings.Contains(body, `"chat_id":"c3"`) {
		t.Errorf("replay missed events after Last-Event-ID: %s", body)
	}
	if !strings.Contains(body, `"resumed":true`) {
		t.Errorf("the hello does not report the cursor as resumed: %s", body)
	}
}

// A resume past the reply cap is a gap: the hello says so and nothing is replayed.
func TestHandleSSE_AResumePastTheReplyCapIsAGap(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	for i := 1; i <= replyMaxEvents+50; i++ {
		h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: marotte.ChatID(fmt.Sprintf("c%d", i))})
	}

	ctx := hookOnlyContext(t)
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	req.Header.Set(wireHeader, "1")
	req.Header.Set("Last-Event-ID", cursorAt(h, 1))
	rec := httptest.NewRecorder()

	h.handleSSE(rec, req)

	frames, err := ssetest.ReadFrames(strings.NewReader(rec.Body.String()), 0)
	if err != nil {
		t.Fatalf("parse frames: %v", err)
	}
	replayed := 0
	for _, f := range frames {
		if f.ID != "" {
			replayed++
		}
	}
	if replayed != 0 {
		t.Errorf("a resume %d frames behind replayed %d ring frames, want 0 past the %d cap", replyMaxEvents+49, replayed, replyMaxEvents)
	}
	if !strings.Contains(rec.Body.String(), `"verdict":"gap_budget"`) {
		t.Errorf("the hello does not report gap_budget: %.300s", rec.Body.String())
	}
}

func TestHandleSSE_RejectsNonFlusher(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	rec := &nonFlusherWriter{}
	req := httptest.NewRequest(http.MethodGet, "/api/events", nil)
	h.handleSSE(rec, req)
	if rec.status != http.StatusInternalServerError {
		t.Errorf("status = %d, want 500", rec.status)
	}
}

// Through the mux: the gate is a registration-time wrapper. An ungated route is checked too: a health probe
// must report the wind-down.
func TestRegisterRoutes_DrainingGate(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name   string
		method string
		path   string
		body   string
	}{
		{"event stream", http.MethodGet, "/api/events", ""},
		{"command", http.MethodPost, "/api/command", `{"type":"create_chat","request_id":"r1"}`},
		{"sync", http.MethodPost, "/api/sync", `{}`},
		{"run launch", http.MethodPost, "/api/runs", `{}`},
		{"run step verb", http.MethodPost, "/api/runs/wf_1/steps/a/cancel", ""},
		{"run delete", http.MethodDelete, "/api/runs/wf_1", ""},
		{"launch rule create", http.MethodPost, "/api/launch-rules", `{}`},
		{"launch rule replace", http.MethodPut, "/api/launch-rules/r1", `{}`},
		{"launch rule delete", http.MethodDelete, "/api/launch-rules/r1", ""},
		{"engine restart", http.MethodPost, "/api/engine/restart", ""},
		{"merge status", http.MethodGet, "/api/chats/c1/merges/op1", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := newDrainGateHub(t)
			mux := http.NewServeMux()
			h.RegisterRoutes(mux)
			h.lifecycle.draining.Store(true)

			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			// Bounded, so a regression fails fast instead of blocking on an open stream.
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			req := httptest.NewRequest(tc.method, tc.path, body).WithContext(ctx)
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != http.StatusServiceUnavailable {
				t.Errorf("status = %d, want 503 while draining", rec.Code)
			}
			if !strings.Contains(rec.Body.String(), "shutting down") {
				t.Errorf("body = %q, want marotte's shutting-down envelope", rec.Body.String())
			}
		})
	}

	t.Run("an ungated route still answers while draining", func(t *testing.T) {
		h := newDrainGateHub(t)
		mux := http.NewServeMux()
		h.RegisterRoutes(mux)
		h.lifecycle.draining.Store(true)

		for _, path := range []string{"/api/config-template", "/api/runs/live", "/api/launch-rules", "/api/engine"} {
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
			if rec.Code == http.StatusServiceUnavailable {
				t.Errorf("GET %s answered 503: the drain gate has become global", path)
			}
		}
	})
}

// newDrainGateHub carries a launch-rule store, so the launch-rule routes are registered at all.
func newDrainGateHub(t *testing.T) *Runtime {
	t.Helper()
	h, _, _ := newTestHub()
	t.Cleanup(func() { shutdownHub(t, h) })
	st, _, err := launchrule.NewStore(t.TempDir())
	if err != nil {
		t.Fatalf("launchrule.NewStore: %v", err)
	}
	h.runs.launchRules = st
	return h
}

type nonFlusherWriter struct {
	hdr    http.Header
	body   strings.Builder
	status int
}

func (w *nonFlusherWriter) Header() http.Header {
	if w.hdr == nil {
		w.hdr = make(http.Header)
	}
	return w.hdr
}
func (w *nonFlusherWriter) Write(p []byte) (int, error) { return w.body.Write(p) }
func (w *nonFlusherWriter) WriteHeader(code int)        { w.status = code }

// BenchmarkEmit measures marshal and publish (fan-out is benchmarked in the sse library).
func BenchmarkEmit(b *testing.B) {
	h, _, _ := newTestHub()
	evt := marotte.ServerEvent{Type: "chat_updated", ChatID: "bench"}
	b.ResetTimer()
	b.ReportAllocs()
	for b.Loop() {
		h.bus.emit(evt)
	}
}

// The hook's post-handshake state: a permission dialog aged out of the ring would block the agent unseen. v3
// rides the aggregate, legacy its own frame; neither synthesizes a turn_state.
func TestHandleSSE_ReplaysTheStateAClientCannotDeriveFromTheEventLog(t *testing.T) {
	t.Parallel()
	h, _, br := newTestHub()

	h.bus.pendingPerms.add(9, "", marotte.NewEvent(marotte.EventPermissionNeeded, "c1",
		marotte.PermissionNeededPayload{RequestID: 9}), nil)
	h.insertBridgeNow("c1", testBridge(br, bridgeReady))
	h.stagePromptTurn(t, "c1")

	for _, legacy := range []bool{false, true} {
		frames := connectFrames(t, h, legacy)
		if _, ok := frameOfType(frames, marotte.EventConnected); !ok {
			t.Fatalf("legacy=%v: no handshake, so the stream never opened", legacy)
		}
		if !busySetOf(connectedOf(t, frames))["c1"] {
			t.Errorf("legacy=%v: the chat mid-turn is absent from busy_chats", legacy)
		}
		if n := countType(frames, marotte.EventType("turn_state")); n != 0 {
			t.Errorf("legacy=%v: the connect synthesized %d turn_state frames; that channel is gone", legacy, n)
		}
		if legacy {
			if n := countType(frames, marotte.EventPermissionNeeded); n != 1 {
				t.Errorf("legacy connect replayed %d permission_needed frames, want 1", n)
			}
			continue
		}
		snap, ok := frameOfType(frames, marotte.EventPendingSnapshot)
		if !ok {
			t.Fatal("v3 connect wrote no pending_snapshot")
		}
		var payload marotte.PendingSnapshotPayload
		if err := reencode(snap.Payload, &payload); err != nil {
			t.Fatalf("decode pending_snapshot: %v", err)
		}
		if len(payload.Items) != 1 || !strings.Contains(string(payload.Items[0]), `"type":"permission_needed"`) {
			t.Errorf("v3 pending_snapshot items = %s, want the one permission_needed envelope", payload.Items)
		}
	}
}

// Every connect carries every leased run's asks in its pending_snapshot, and a run whose lease ended is
// not named, so a client that missed the run's last frame drops its card on the next connect.
func TestHandleSSE_ThePendingSnapshotNamesEveryLeasedRunAndNoEndedOne(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	leaseRun(t, h, runlease.Lease{WorkflowID: "wf_1", ChatID: "c1", Origin: runlease.OriginAgent})
	c := h.runs.cellFor("wf_1")
	c.mu.Lock()
	h.runs.publishLocked(t.Context(), c, []marotte.RunAsk{{
		AskID: "a1", NodeID: "review", NodePath: []string{"wf_1", "review"}, StepSessionID: "sess_step",
		Text: "which branch?", TextSource: marotte.RunAskTextAsked,
	}}, true)
	c.mu.Unlock()

	v3 := coldConnectAs(t, h, false).Body.String()
	if !strings.Contains(v3, `"type":"run_asks"`) || !strings.Contains(v3, "which branch?") {
		t.Fatalf("the v3 pending_snapshot does not carry the run's asks: %q", v3)
	}
	// The connect re-read the run on the engine; its republish is a live frame, not the legacy connect's replay.
	joinInflight(h)
	if legacy := coldConnectAs(t, h, true).Body.String(); strings.Contains(legacy, `"type":"run_asks"`) {
		t.Errorf("a legacy connect carried run_asks, which a v2 bundle cannot decode: %q", legacy)
	}

	h.runs.releaseLease(t.Context(), "wf_1")
	if after := coldConnectAs(t, h, false).Body.String(); strings.Contains(after, "which branch?") || strings.Contains(after, `"type":"run_asks"`) {
		t.Errorf("a run whose lease ended rode a later pending_snapshot: %q", after)
	}
}

func TestHandleSSE_OnlyAReconnectAppliesNotificationTogglesEditedWhileTheStreamWasDown(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		lastEventID bool
		wantPushes  int
	}{
		{name: "a reconnect applies them", lastEventID: true, wantPushes: 1},
		{name: "a fresh connection does not", lastEventID: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cs := newTestChatStore()
			configDir := t.TempDir()
			rec := newLiveRecorder(t)
			h := newRuntimeOn(context.Background(), t.TempDir(),
				fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs, WithConfigDir(configDir), WithPush(rec))
			cs.wire(h)
			h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c1"})
			h.bus.emit(marotte.ServerEvent{Type: "chat_updated", ChatID: "c2"})
			rewriteConfigByHand(t, configDir, `{"notify_pr_status":true}`)

			ctx := hookOnlyContext(t)
			req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
			if tc.lastEventID {
				req.Header.Set("Last-Event-ID", cursorAt(h, 2))
			}
			h.handleSSE(httptest.NewRecorder(), req)

			rec.mu.Lock()
			prefs := slices.Clone(rec.prefs)
			rec.mu.Unlock()
			if len(prefs) != tc.wantPushes {
				t.Fatalf("handleSSE with a Last-Event-ID %v pushed notification toggles %v, want %d push(es)",
					tc.lastEventID, prefs, tc.wantPushes)
			}
			if tc.wantPushes > 0 && !prefs[0][marotte.PushKindPRStatus] {
				t.Errorf("the reconnect pushed toggles %v, want pr_status on as the hand edit set it", prefs[0])
			}
		})
	}
}

func commandAsk(id int64, text string) marotte.ServerEvent {
	return marotte.NewEvent(marotte.EventPermissionNeeded, "c1", marotte.PermissionNeededPayload{
		RequestID: wirenum.Int64(id), Command: &marotte.PermissionCommand{Text: text},
	})
}

func marshalLen(t *testing.T, evt marotte.ServerEvent) int {
	t.Helper()
	data, err := json.Marshal(evt)
	if err != nil {
		t.Fatalf("Setup: marshal: %v", err)
	}
	return len(data) + 1
}

func askCommandOf(t *testing.T, item json.RawMessage) *marotte.PermissionCommand {
	t.Helper()
	var evt struct {
		Payload marotte.PermissionNeededPayload `json:"payload"`
	}
	if err := json.Unmarshal(item, &evt); err != nil {
		t.Fatalf("decode item: %v", err)
	}
	return evt.Payload.Command
}

func TestFitPendingItems_PastTheBudgetTheRemainingAsksLoseTheirCommandText(t *testing.T) {
	t.Parallel()
	text := strings.Repeat("x", 1000)
	events := []marotte.ServerEvent{
		commandAsk(1, text), commandAsk(2, text), commandAsk(3, text), commandAsk(4, text),
		marotte.NewEvent(marotte.EventSteerQueued, "c1", marotte.SteerQueuedPayload{}),
	}
	slimAsk := marshalLen(t, marotte.NewEvent(marotte.EventPermissionNeeded, "c1", marotte.PermissionNeededPayload{
		RequestID: 3, Command: &marotte.PermissionCommand{OmittedBytes: wirenum.Int(len(text))},
	}))
	budget := marshalLen(t, events[0]) + marshalLen(t, events[1]) + 2*slimAsk + marshalLen(t, events[4])

	items := fitPendingItems(events, budget)
	if len(items) != len(events) {
		t.Fatalf("got %d items, want all %d: every one fits once its command text is dropped", len(items), len(events))
	}
	used := 0
	for _, it := range items {
		used += len(it) + 1
	}
	if used > budget {
		t.Errorf("items take %d bytes, over the %d budget", used, budget)
	}
	for i, want := range []string{text, text, "", ""} {
		c := askCommandOf(t, items[i])
		if c == nil || c.Text != want {
			t.Fatalf("ask %d lost its command, or kept the wrong text; want %d bytes", i+1, len(want))
		}
		if want == "" && int(c.OmittedBytes) != len(text) {
			t.Errorf("ask %d omitted_bytes = %d, want %d so the card states what it hides", i+1, c.OmittedBytes, len(text))
		}
	}
	if !strings.Contains(string(items[4]), `"type":"steer_queued"`) {
		t.Errorf("the steer did not survive the budget: %s", items[4])
	}
	if got := fitPendingItems(events, 1<<20); askCommandOf(t, got[3]).Text != text {
		t.Error("a set within the budget lost command text")
	}
}

// A create-session ask's task rides the snapshot as a command does, so past the budget it is cut to its byte count too.
func TestFitPendingItems_PastTheBudgetACreateSessionAskLosesItsTaskText(t *testing.T) {
	t.Parallel()
	task := strings.Repeat("t", 1000)
	ask := marotte.NewEvent(marotte.EventPermissionNeeded, "c1", marotte.PermissionNeededPayload{
		RequestID: 1, CreateSession: &marotte.CreateSessionAsk{Prompt: marotte.PermissionCommand{Text: task}, Agent: "reviewer"},
	})
	items := fitPendingItems([]marotte.ServerEvent{ask}, marshalLen(t, ask)-1)
	if len(items) != 1 {
		t.Fatalf("got %d items, want the ask without its task text", len(items))
	}
	var evt struct {
		Payload marotte.PermissionNeededPayload `json:"payload"`
	}
	if err := json.Unmarshal(items[0], &evt); err != nil {
		t.Fatal(err)
	}
	want := marotte.CreateSessionAsk{Prompt: marotte.PermissionCommand{OmittedBytes: wirenum.Int(len(task))}, Agent: "reviewer"}
	if got := evt.Payload.CreateSession; got == nil || *got != want {
		t.Errorf("CreateSession = %+v, want %+v", got, want)
	}
}

func TestFitPendingItems_AnItemTooLargeEvenWithoutItsCommandIsLeftOut(t *testing.T) {
	t.Parallel()
	huge := marotte.NewEvent(marotte.EventPermissionNeeded, "c1", marotte.PermissionNeededPayload{
		RequestID: 1, Title: strings.Repeat("t", 4000), Command: &marotte.PermissionCommand{Text: "ls"},
	})
	small := commandAsk(2, "pwd")
	items := fitPendingItems([]marotte.ServerEvent{huge, small}, marshalLen(t, small)+100)
	if len(items) != 1 || askCommandOf(t, items[0]).Text != "pwd" {
		t.Fatalf("got %d items, want only the small ask, whole", len(items))
	}
}

// A pending set larger than one frame still opens the stream: a refused connect frame would fail every reconnect while it stood.
func TestHandleSSE_APendingSetOverOneFrameStillOpensTheStream(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	const asks = 160
	for i := range asks {
		h.bus.pendingPerms.add(int64(i+1), "", marotte.NewEvent(marotte.EventPermissionNeeded, "c1",
			marotte.PermissionNeededPayload{RequestID: wirenum.Int64(i + 1), Command: &marotte.PermissionCommand{
				Text: strings.Repeat("h", 4<<10), Tail: strings.Repeat("t", 4<<10), OmittedBytes: 100,
			}}), nil)
	}

	frames := connectFrames(t, h, false)
	snap, ok := frameOfType(frames, marotte.EventPendingSnapshot)
	if !ok {
		t.Fatal("v3 connect wrote no pending_snapshot")
	}
	if _, ok := frameOfType(frames, marotte.EventStatusSnapshot); !ok {
		t.Error("the stream stopped after pending_snapshot")
	}
	var payload marotte.PendingSnapshotPayload
	if err := reencode(snap.Payload, &payload); err != nil {
		t.Fatalf("decode pending_snapshot: %v", err)
	}
	if len(payload.Items) != asks {
		t.Fatalf("pending_snapshot carries %d asks, want all %d", len(payload.Items), asks)
	}
	first, last := askCommandOf(t, payload.Items[0]), askCommandOf(t, payload.Items[asks-1])
	if first.Text == "" {
		t.Error("the first ask lost its command text, though the budget holds it")
	}
	if last.Text != "" || last.OmittedBytes != 8<<10+100 {
		t.Errorf("the last ask's command = text %d bytes, omitted %d; want no text and %d omitted",
			len(last.Text), last.OmittedBytes, 8<<10+100)
	}
}

func TestHandleSSE_AFrameOverTheCapIsSkippedAndTheConnectGoesOn(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub()
	h.bus.pendingPerms.add(1, "", marotte.NewEvent(marotte.EventPermissionNeeded, "c1",
		marotte.PermissionNeededPayload{RequestID: 1, Title: strings.Repeat("t", sse.MaxFrameBytes)}), nil)
	h.bus.pendingPerms.add(2, "", marotte.NewEvent(marotte.EventPermissionNeeded, "c1",
		marotte.PermissionNeededPayload{RequestID: 2}), nil)

	frames := connectFrames(t, h, true)
	if n := countType(frames, marotte.EventPermissionNeeded); n != 1 {
		t.Errorf("legacy connect replayed %d permission_needed frames, want the one that fits", n)
	}
}
