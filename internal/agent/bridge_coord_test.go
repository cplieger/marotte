package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/cplieger/go/sse/v3"
	"github.com/cplieger/marotte/internal/chat"
	"github.com/cplieger/marotte/internal/chat/chattest"
	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/notice"
	"github.com/cplieger/marotte/internal/translate"
)

type recordingStartBridge struct {
	*fakeBridge
	lastDoor marotte.SessionOpts
	recMu    sync.Mutex
}

func newRecordingStartBridge() *recordingStartBridge {
	return &recordingStartBridge{fakeBridge: newFakeBridge()}
}

func (b *recordingStartBridge) door(ctx context.Context, so *marotte.SessionOpts, eo *marotte.EngineOpts, load bool) error {
	b.recMu.Lock()
	b.lastDoor = *so
	b.recMu.Unlock()
	return b.fakeBridge.door(ctx, so, eo, load)
}

func (b *recordingStartBridge) startOpts() marotte.SessionOpts {
	b.recMu.Lock()
	defer b.recMu.Unlock()
	return b.lastDoor
}

func newRecordingStartHub(t *testing.T) (*Runtime, *testChatStore, *recordingStartBridge) {
	t.Helper()
	cs := newTestChatStore(t)
	rb := newRecordingStartBridge()
	h := newRuntimeOn(t.Context(), "/tmp/rec-start", fakeEngineOf(func() engineSession { return rb }, laneOf(rb)), cs)
	t.Cleanup(func() { shutdownHub(t, h) })
	cs.wire(h)
	return h, cs, rb
}

// recordingPush records each delivered notice's body on a channel, plus the latest subject and chat
// name (last). Deliveries run on concurrent goroutines, so every field but sends is read under mu.
type recordingPush struct {
	pushStub
	sends chan string
	// noSubs flips HasSubscribers to false; the zero value keeps a subscriber.
	noSubs  atomic.Bool
	subject marotte.PushSubject
	title   string
	// retracted records each Settled call's subject and ask, in order; asks records each delivery's ask.
	retracted []retraction
	asks      []string
	mu        sync.Mutex
}

// retraction is one Settled call.
type retraction struct {
	subject marotte.PushSubject
	ask     string
}

func (p *recordingPush) HasSubscribers() bool { return !p.noSubs.Load() }
func (p *recordingPush) Settled(subj marotte.PushSubject, ask string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.retracted = append(p.retracted, retraction{subject: subj, ask: ask})
}

func (p *recordingPush) Raise(_ context.Context, _ marotte.ChatID, n *marotte.NotificationPayload, _ uint64) func(context.Context) {
	return func(context.Context) {
		if p.noSubs.Load() {
			return
		}
		p.mu.Lock()
		p.asks = append(p.asks, n.Ask)
		p.subject = n.PushSubject
		p.title = n.Title
		p.mu.Unlock()
		select {
		case p.sends <- n.Body:
		default:
		}
	}
}

// last is the latest delivered notice's subject and title.
func (p *recordingPush) last() (marotte.PushSubject, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.subject, p.title
}

// On session/new the override model wins over the stored value, and the persisted model comes from the opened session.
func TestOpenBridge_ANewSessionTakesTheOverrideModel(t *testing.T) {
	t.Parallel()
	h, cs, rb := newRecordingStartHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.Model = "m-chat"
		return true // no ACPSessionID -> fresh session/new path
	})

	if _, err := h.coord.openReleased(ctx, "c1", "model-override"); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	opts := rb.startOpts()
	if opts.Model != "model-override" {
		t.Errorf("SessionOpts.Model = %q, want %q (override must beat chat.Model)", opts.Model, "model-override")
	}

	c, _, _ := cs.Lookup(ctx, "c1")
	if c.Model != "fake-model" {
		t.Errorf("persisted chat.Model = %q, want %q (bridge model must be copied into the chat)", c.Model, "fake-model")
	}
}

// A resume carries the chat's supervised choice on its door: KAS's fork copies no autopilot.
func TestOpenBridge_CarriesSupervisedOntoTheLoadDoor(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var opened []*recordingStartBridge
	cs := newTestChatStore(t)
	h := newRuntimeOn(t.Context(), t.TempDir(), fakeEngineOf(func() engineSession {
		rb := newRecordingStartBridge()
		mu.Lock()
		opened = append(opened, rb)
		mu.Unlock()
		return rb
	}, nil), cs)
	cs.wire(h)

	ctx := t.Context()
	const acpSession = "sess_forked"
	if _, err := cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.SupervisedMode = true
		c.RecordSession(acpSession) // -> the session/load path
		return true
	}); err != nil {
		t.Fatalf("seed the chat: %v", err)
	}

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	var opts marotte.SessionOpts
	var found bool
	mu.Lock()
	for _, rb := range opened {
		if o := rb.startOpts(); o.SessionID == acpSession && o.Role == marotte.SessionRoleChat {
			opts, found = o, true
		}
	}
	mu.Unlock()
	if !found {
		// Without a door naming the stored session there is no load to assert on.
		t.Fatalf("no chat door loaded SessionID %q, so the resume never happened", acpSession)
	}
	if !opts.Supervised {
		t.Error("the resume's SessionOpts.Supervised = false although the chat is supervised, " +
			"so KAS runs the loaded session in autopilot and its writes are applied unreviewed")
	}
}

// A successful SetModel returns true and re-applies the effort level, which KAS reconciles against the new model's tiers.
func TestApplyModelSwitch_SucceedsAndReAppliesEffort(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; c.Model = "m-old"; return true })
	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	if got := h.coord.switchedOK(ctx, "c1", &effortDecision{to: "m-new", sent: "max"}); got != true {
		t.Errorf("ApplyModelSwitch(success) = %v, want true", got)
	}
	if got := br.lastEffort(); got != "max" {
		t.Errorf("effort re-applied after the swap = %q, want %q; KAS resets the level inside the model swap", got, "max")
	}
}

// A switch never touches a turn: the session survives, and the reply on every screen stays.
func TestApplyModelSwitch_TouchesNoOpenTurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; c.Model = "m-old"; return true })
	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	id, log := streamingPromptTurn(t, h, "c1", "the user's own reply, still streaming")

	if got := h.coord.switchedOK(ctx, "c1", &effortDecision{to: "m-new"}); !got {
		t.Fatalf("ApplyModelSwitch = %v, want true", got)
	}

	if after := h.liveTurn("c1"); after != log {
		t.Errorf("open turn after the swap = %p, want the prompt's own %s (%p) still open", after, id, log)
	}
	if closes := closesOf(t, logOf(t, cs, "c1")); len(closes) != 0 {
		t.Errorf("the log holds %d turn_close after the swap, want 0: a switch closes no turn", len(closes))
	}
}

// A chat with no chosen level sends no effort call.
func TestApplyModelSwitch_NoEffortChoiceSendsNoEffortCall(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; c.Model = "m-old"; return true })
	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	if got := h.coord.switchedOK(ctx, "c1", &effortDecision{to: "m-new"}); got != true {
		t.Errorf("ApplyModelSwitch(success) = %v, want true", got)
	}
	if got := br.lastEffort(); got != "" {
		t.Errorf("effort applied = %q, want none for a chat that chose no level", got)
	}
}

// A prompt on an already-open bridge re-asserts the level KAS moved on its own.
func TestOpenBridge_RepairsTheEffortOnAnOpenBridge(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.Effort = "max"
		return true
	})
	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	// Stand in for KAS moving the level.
	br.mu.Lock()
	br.effort = "high"
	br.mu.Unlock()

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge (reopen): %v", err)
	}

	if got := br.lastEffort(); got != "max" {
		t.Errorf("effort after a prompt on the open bridge = %q, want %q", got, "max")
	}
}

// No choice and no seed asks for nothing.
func TestOpenBridge_RepairsNothingWithoutAChoice(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true })
	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	br.mu.Lock()
	br.effort = ""
	br.mu.Unlock()

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge (reopen): %v", err)
	}

	if got := br.lastEffort(); got != "" {
		t.Errorf("effort applied = %q, want none for a chat with no choice and no seed", got)
	}
}

// A chat holding no level reads the seed for its own model, refusing a malformed level; a
// well-formed seed flows while no session has reported the model. No catalog is loaded here.
func TestLevelRanOrFirst_ReadsTheSeedForItsOwnModel(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		model string
		seed  map[string]string
		want  string
	}{
		"the model's seed answers":              {model: "m1", seed: map[string]string{"m1": "xhigh"}, want: "xhigh"},
		"no seed sends none":                    {model: "m1", want: ""},
		"a malformed seed level is refused":     {model: "m1", seed: map[string]string{"m1": "TURBO"}, want: ""},
		"a well-formed unknown level flows":     {model: "m1", seed: map[string]string{"m1": "none"}, want: "none"},
		"another model's entry is not this one": {model: "m2", seed: map[string]string{"m1": "max"}, want: ""},
		"a modelless chat never takes a seed":   {model: "", seed: map[string]string{"m1": "max"}, want: ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if test.seed != nil {
				writeEffortSeed(t, dir, test.seed)
			}
			h, _, _ := newTestHub(t, WithConfigDir(dir))

			if got, _ := h.coord.levelRanOrFirst(&marotte.Chat{Model: test.model}); got != test.want {
				t.Errorf("levelRanOrFirst(%q, chat.modelDefaults=%v) = %q, want %q",
					test.model, test.seed, got, test.want)
			}
		})
	}
}

// A pick on one model must not retract another model's saved level.
func TestModelDefaults_OneModelsPickDoesNotRetractAnother(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeEffortSeed(t, dir, map[string]string{"m1": "max", "m2": "low"})
	h, _, _ := newTestHub(t, WithConfigDir(dir))
	h.coord.catalog.SetModels([]marotte.SessionModel{
		catalogModel(t, "m1", `{"kiro":{"effortSchemaPath":"output_config","effortLevels":["low","high","max"]}}`),
	})

	h.coord.RememberEffort(t.Context(), "c1", "m1", "high")

	for model, want := range map[string]string{"m1": "high", "m2": "low"} {
		if got := h.lifecycle.kiroModelDefaults.effortFor(model); got != want {
			t.Errorf("effortFor(%q) = %q, want %q: each model keeps its own saved level", model, got, want)
		}
	}
}

// A default-off model with thinking never chosen has its session level capped as KAS caps it.
func TestSessionEffort_CapsAHighTierOnADefaultOffModel(t *testing.T) {
	t.Parallel()
	five := []marotte.SessionEffortLevel{{ID: "low"}, {ID: "medium"}, {ID: "high"}, {ID: "xhigh"}, {ID: "max"}}
	tests := []struct {
		name       string
		thinking   string
		defaultOff bool
		want       string
	}{
		{name: "default-off model, no choice", defaultOff: true, want: "high"},
		{name: "default-off model, thinking chosen on", thinking: marotte.ThinkingOn, defaultOff: true, want: "max"},
		{name: "default-on model, no choice", want: "max"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			h, _, _ := newTestHub(t, WithConfigDir(t.TempDir()))
			h.coord.catalog.SetModels([]marotte.SessionModel{{ID: "m1", ThinkingToggleable: true, ThinkingDefaultOff: tc.defaultOff}})
			rec := &marotte.Chat{ID: "c1", Model: "m1", Effort: "max", Thinking: tc.thinking, EffortLevels: five}

			if got := h.coord.sessionEffort(rec); got != tc.want {
				t.Errorf("sessionEffort(Effort max, Thinking %q, defaultOff %v) = %q, want %q",
					tc.thinking, tc.defaultOff, got, tc.want)
			}
		})
	}
}

// A chat holding no level resolves against its model: the seed, else the catalog default.
func TestLevelRanOrFirst_SeedThenModelDefault(t *testing.T) {
	t.Parallel()
	tiers := []string{"low", "medium", "high", "max"}
	catalog := []marotte.SessionModel{
		{ID: "m1", DefaultEffortLevel: "high", EffortTiers: tiers},
		{ID: "m2", DefaultEffortLevel: "medium", EffortTiers: tiers},
	}
	tests := map[string]struct {
		seed   map[string]string
		target string
		want   string
	}{
		"the target's own entry wins":            {seed: map[string]string{"m2": "max"}, target: "m2", want: "max"},
		"another model's entry yields a default": {seed: map[string]string{"m1": "max"}, target: "m2", want: "medium"},
		"no seed yields the target's default":    {target: "m1", want: "high"},
		"unknown target yields nothing":          {target: "m9", want: ""},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if test.seed != nil {
				writeEffortSeed(t, dir, test.seed)
			}
			h, _, _ := newTestHub(t, WithConfigDir(dir))
			h.coord.catalog.SetModels(catalog)

			if got, _ := h.coord.levelRanOrFirst(&marotte.Chat{Model: test.target}); got != test.want {
				t.Errorf("levelRanOrFirst(target=%q, chat.modelDefaults=%v) = %q, want %q",
					test.target, test.seed, got, test.want)
			}
		})
	}
}

// An open session is held to the record's level only: the seed is another chat's last pick.
func TestSessionEffort_NeverReadsTheSeed(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	writeEffortSeed(t, dir, map[string]string{"m1": "max"})
	h, _, _ := newTestHub(t, WithConfigDir(dir))
	h.coord.catalog.SetModels([]marotte.SessionModel{{ID: "m1", DefaultEffortLevel: "high"}})

	if got := h.coord.sessionEffort(&marotte.Chat{ID: "c1", Model: "m1"}); got != "" {
		t.Errorf("sessionEffort(chat on m1 holding no level) = %q, want none: neither the seed nor the default is this chat's", got)
	}
}

// A non-cancelled turn fires the "Agent finished" push.
func TestSettleTurnOnResponse_NonCancelledFiresPush(t *testing.T) {
	t.Parallel()
	cs := newTestChatStore(t)
	fp := &recordingPush{sends: make(chan string, 4)}
	h := newRuntimeOn(t.Context(), "/tmp/push", fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs, WithPush(fp))
	cs.wire(h)
	ctx := t.Context()

	id, log := h.stagePromptTurn(t, "c1")
	sayText(t, log)
	resp := &marotte.RPCResponse{Result: mustJSON(t, map[string]any{"stopReason": "end_turn"})}
	h.SettleTurnOnResponse(ctx, "c1", id, 0, resp)

	select {
	case body := <-fp.sends:
		if body != "Response complete" {
			t.Errorf("push body = %q, want %q", body, "Response complete")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no push sent for a non-cancelled turn")
	}
}

// A notification is titled by the tab its click opens: the chat's name from its record, the
// tab strip's default for a chat with none, and the run's label for a run.
func TestNoticeTarget_TitlesTheTabTheClickOpens(t *testing.T) {
	t.Parallel()
	cs := newTestChatStore(t)
	fp := &recordingPush{sends: make(chan string, 4)}
	h := newRuntimeOn(t.Context(), t.TempDir(), fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs, WithPush(fp))
	cs.wire(h)
	cs.seed(t, "c1", func(c *marotte.Chat) { c.Name = "Fix the parser" })

	for _, tc := range []struct {
		chatID    marotte.ChatID
		runID     string
		want      string
		wantSubjs marotte.PushSubject
	}{
		{"c1", "", "Fix the parser", marotte.ChatSubject("c1")},
		{"gone", "", marotte.DefaultChatName, marotte.ChatSubject("gone")},
		{"c1", "wf_0123456789", "wf_01234567", marotte.RunSubject("wf_0123456789")},
	} {
		target := h.coord.NoticeTarget(t.Context(), tc.chatID, tc.runID)
		n := notice.TurnFinished(target, "")
		h.coord.Notify(t.Context(), tc.chatID, &n)
		select {
		case <-fp.sends:
		case <-time.After(2 * time.Second):
			t.Fatalf("no push sent for %q/%q", tc.chatID, tc.runID)
		}
		if subj, title := fp.last(); title != tc.want || subj != tc.wantSubjs {
			t.Errorf("NoticeTarget(%q, %q) pushed title %q under %+v, want %q under %+v",
				tc.chatID, tc.runID, title, subj, tc.want, tc.wantSubjs)
		}
	}
}

// A settled turn whose seal and close land logs no error.
func TestSettleTurnOnResponse_NoErrorLogOnSuccess(t *testing.T) {
	h, _, _ := newTestHub(t)
	ctx := t.Context()
	id, _ := streamingPromptTurn(t, h, "c1", "the reply")

	logs := captureLogs(t)
	resp := &marotte.RPCResponse{Result: mustJSON(t, map[string]any{"stopReason": "cancelled"})}
	h.SettleTurnOnResponse(ctx, "c1", id, 0, resp)

	if got := logs.String(); strings.Contains(got, `"level":"ERROR"`) {
		t.Errorf("an ERROR line on a turn that settled cleanly: %s", got)
	}
}

// PersistModelSwitch logs nothing when the entry append and header write both succeed.
func TestPersistModelSwitch_NoErrorLogOnSuccess(t *testing.T) {
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	finishedTurn(t, h, "c1")
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; c.Model = "m-old"; return true })

	logs := captureLogs(t)
	h.coord.persistModelSwitch(ctx, "c1", &effortDecision{from: "m-old", to: "m-new"}, 1234)
	if got := logs.String(); strings.Contains(got, "switch_model:") {
		t.Errorf("unexpected switch_model error log on success: %s", got)
	}
	if switches := switchesOf(t, logOf(t, cs, "c1")); len(switches) != 1 {
		t.Errorf("model_switched entries = %+v, want the one this switch appended", switches)
	}
}

// A landed switch is one model_switched entry plus a header taking the pick: pending_model
// cleared, the old tier replaced by the switch's, usage reset to the new context size with the
// credit figure kept.
func TestPersistModelSwitch_RecordsTheSwitchAndClearsThePendingPick(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	finishedTurn(t, h, "c1")
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.Model = "m-old"
		c.PendingModel = "m-new"
		c.Effort = "max"
		c.Usage = marotte.Usage{ContextSize: 100, Credits: 7, LastTurnMs: 900}
		return true
	})

	h.coord.persistModelSwitch(ctx, "c1", &effortDecision{from: "m-old", to: "m-new", pref: "high", sent: "high"}, 1234)

	entries := logOf(t, cs, "c1")
	switches := switchesOf(t, entries)
	if len(switches) != 1 || switches[0] != (marotte.EntryModelSwitched{From: "m-old", To: "m-new", Effort: "high"}) {
		t.Errorf("model_switched entries = %+v, want one {From: m-old, To: m-new, Effort: high}", switches)
	}
	if closes := closesOf(t, entries); len(closes) != 1 {
		t.Errorf("the log holds %d turn_close, want the finished turn's 1: the switch opened and closed no turn", len(closes))
	}

	c, ok, _ := cs.Lookup(ctx, "c1")
	if !ok {
		t.Fatal("the chat vanished")
	}
	// The switch's level stays on the record, so a later door re-sends it rather than the moving seed.
	if c.Model != "m-new" || c.PendingModel != "" || c.Effort != "high" {
		t.Errorf("header after the switch = {Model %q, PendingModel %q, Effort %q}, want {m-new, \"\", high}",
			c.Model, c.PendingModel, c.Effort)
	}
	if c.Usage.ContextSize != 1234 || c.Usage.LastTurnMs != 0 || c.Usage.Credits != 7 {
		t.Errorf("Usage after the switch = %+v, want ContextSize 1234, LastTurnMs 0 and Credits still 7", c.Usage)
	}
}

// KAS's session_usage stays one running total across a model switch, so the figure keeps counting
// from the pre-switch total, as the kiro-cli TUI's does.
func TestPersistModelSwitch_KeepsCountingTheSessionCredits(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	finishedTurn(t, h, "c1")
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.Model = "m-old"
		c.RecordSession("s1")
		c.SetSessionCredits("s1", 0.5, false)
		return true
	})

	h.coord.persistModelSwitch(ctx, "c1", &effortDecision{from: "m-old", to: "m-new"}, 1234)

	if c, _, _ := cs.Lookup(ctx, "c1"); c.Usage.Credits != 0.5 {
		t.Errorf("Usage.Credits right after the switch = %v, want the session's 0.5", c.Usage.Credits)
	}
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { return c.SetSessionCredits("s1", 0.75, false) })
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Usage.Credits != 0.75 {
		t.Errorf("Usage.Credits after the next session_usage = %v, want its running total 0.75", c.Usage.Credits)
	}
}

// Picked between turns, the effort change is appended alone; From == To marks it as not a model switch.
func TestPersistEffortChange_AppendsTheTierBetweenTurns(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; c.Model = "model-a-5"; return true })
	finishedTurn(t, h, "c1")

	h.coord.PersistEffortChange(ctx, "c1", "model-a-5", marotte.EffortMax)

	switches := switchesOf(t, logOf(t, cs, "c1"))
	want := marotte.EntryModelSwitched{From: "model-a-5", To: "model-a-5", Effort: "max"}
	if len(switches) != 1 || switches[0] != want {
		t.Errorf("model_switched entries = %+v, want one %+v", switches, want)
	}
}

// When a started chat's log holds no turn to append after, the event turn minted to carry the change is closed on
// disk and on the wire: a client reads a turn with no turn_close as running, so the dot would pulse.
func TestPersistEffortChange_OnAnEmptyLogAnnouncesAClosedCarrier(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.Model = "model-a-5"
		c.TurnCount = 1
		return true
	})

	h.coord.PersistEffortChange(ctx, "c1", "model-a-5", marotte.EffortLevel("medium"))

	var kinds []string
	for _, e := range logOf(t, cs, "c1") {
		kinds = append(kinds, string(e.Kind))
	}
	if want := "turn_open,turn_close,model_switched"; strings.Join(kinds, ",") != want {
		t.Errorf("log kinds = %v, want %s", kinds, want)
	}
	var wire []string
	for _, typ := range extractTypes(t, bufferedSince(h, 0)) {
		switch marotte.EventType(typ) {
		case marotte.EventTurnOpened, marotte.EventTurnClosed, marotte.EventEntryAppended:
			wire = append(wire, typ)
		default:
		}
	}
	if want := "turn_opened,turn_closed,entry_appended"; strings.Join(wire, ",") != want {
		t.Errorf("announced %v, want %s", wire, want)
	}
}

// Picked during a turn, it folds into that turn.
func TestPersistEffortChange_FoldsTheTierIntoAnOpenTurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; c.Model = "model-a-5"; return true })
	turnID, _ := streamingPromptTurn(t, h, "c1", "the reply")

	h.coord.PersistEffortChange(ctx, "c1", "model-a-5", "high")

	entries := logOf(t, cs, "c1")
	switches := switchesOf(t, entries)
	want := marotte.EntryModelSwitched{From: "model-a-5", To: "model-a-5", Effort: "high"}
	if len(switches) != 1 || switches[0] != want {
		t.Fatalf("model_switched entries = %+v, want one %+v", switches, want)
	}
	for i := range entries {
		if entries[i].Kind == marotte.EntryKindModelSwitched && entries[i].Turn != turnID {
			t.Errorf("the entry sits in turn %q, want the open turn %q", entries[i].Turn, turnID)
		}
	}
}

// A chat with no model writes nothing: a model_switched with an empty To names no model.
func TestPersistEffortChange_AChatWithNoModelWritesNothing(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true })

	h.coord.PersistEffortChange(ctx, "c1", "", "high")

	if switches := switchesOf(t, logOf(t, cs, "c1")); len(switches) != 0 {
		t.Errorf("model_switched entries = %+v, want none for a modelless chat", switches)
	}
}

// finishedTurn returns once the close's follow-ups (afterTurnClose) are done: the queue drain's
// brief admission reservation otherwise makes a caller's next applier read the chat as busy.
func finishedTurn(t *testing.T, h *Runtime, chatID marotte.ChatID) {
	t.Helper()
	id, _ := h.stagePromptTurn(t, chatID)
	endTurn(t, h, chatID, id)
	joinInflight(h)
	if c, ok, _ := h.chatStore.Lookup(t.Context(), chatID); !ok || c.TurnCount != 1 {
		t.Fatalf("after one finished turn the header reads %+v, want turn_count 1", c)
	}
}

func TestPersistSwitches_RecordNothingBeforeTheFirstPrompt(t *testing.T) {
	t.Parallel()
	tests := map[string]func(h *Runtime){
		"effort": func(h *Runtime) {
			h.coord.PersistEffortChange(t.Context(), "c1", "model-a-5", "high")
		},
		"mode": func(h *Runtime) {
			h.coord.PersistModeSwitch(t.Context(), "c1",
				marotte.EntryModeSwitched{From: "", To: "spec", Source: marotte.ModeSwitchSourceUser})
		},
		"model": func(h *Runtime) {
			h.coord.persistModelSwitch(t.Context(), "c1", &effortDecision{from: "model-a-5", to: "model-b-5"}, 1234)
		},
	}
	for name, persist := range tests {
		t.Run(name, func(t *testing.T) {
			h, cs, _ := newTestHub(t)
			_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool { c.Name = "A"; c.Model = "model-a-5"; return true })

			persist(h)

			if got := logOf(t, cs, "c1"); len(got) != 0 {
				t.Errorf("log after a %s switch on an unstarted chat = %+v, want no entry", name, got)
			}
			if c, _, _ := cs.Lookup(t.Context(), "c1"); c.TurnCount != 0 {
				t.Errorf("turn_count = %d after a %s switch on an unstarted chat, want 0", c.TurnCount, name)
			}
		})
	}
}

func TestPersistModelSwitch_UnstartedChatTakesThePickOnTheHeader(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.Model = "model-a-5"
		c.PendingModel = "model-b-5"
		return true
	})

	h.coord.persistModelSwitch(t.Context(), "c1", &effortDecision{from: "model-a-5", to: "model-b-5"}, 1234)

	c, _, _ := cs.Lookup(t.Context(), "c1")
	if c.Model != "model-b-5" || c.PendingModel != "" || c.Usage.ContextSize != 1234 {
		t.Errorf("header = {Model %q, PendingModel %q, ContextSize %d}, want {model-b-5, \"\", 1234}",
			c.Model, c.PendingModel, c.Usage.ContextSize)
	}
}

// TestAdoptKASTitle pins all four arms: adopting "New Session" or overwriting an existing name both compile cleanly.
func TestAdoptKASTitle(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name  string
		start string
		title string
		want  string
	}{
		{
			name:  "adopts a real title onto a default-named chat",
			start: marotte.DefaultChatName,
			title: "Marotte conversational surface",
			want:  "Marotte conversational surface",
		},
		{
			name:  "refuses KAS's own placeholder",
			start: marotte.DefaultChatName,
			title: translate.KASDefaultSessionTitle,
			want:  marotte.DefaultChatName,
		},
		{
			name:  "refuses an empty title",
			start: marotte.DefaultChatName,
			title: "",
			want:  marotte.DefaultChatName,
		},
		{
			name:  "never overwrites a first-prompt label",
			start: "fix the reaper so it stops eating live sessions",
			title: "Reaper fix",
			want:  "fix the reaper so it stops eating live sessions",
		},
		{
			name:  "never overwrites an agent-authored focus title",
			start: "Reaper live-session exemption",
			title: translate.KASDefaultSessionTitle,
			want:  "Reaper live-session exemption",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &marotte.Chat{Name: tc.start}
			adoptKASTitle(c, tc.title)
			if c.Name != tc.want {
				t.Errorf("adoptKASTitle(%q, %q) left name %q, want %q",
					tc.start, tc.title, c.Name, tc.want)
			}
		})
	}
}

// A stored KAS title gets the same door treatment as the live focus channel, one case per part:
// it was never sanitized, and a resume names a default-named chat.
func TestAdoptKASTitle_AppliesTheWholeDoorTreatment(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		title string
		want  string
	}{
		{
			// Verbatim from a real poisoned chat record.
			name:  "a_stored_model_refusal",
			title: "I need more context to generate a title. Could you share the user's first mes...",
			want:  marotte.DefaultChatName,
		},
		{
			name:  "a_stored_truncation_of_the_first_prompt",
			title: "Safari on Mac throws this console error for marotte: [Error] ResizeObserver l...",
			want:  marotte.DefaultChatName,
		},
		{
			// Pins the outcome: an unbounded title never reaches Chat.Name. Two rules refuse it
			// independently; the log test pins the bound.
			name:  "an_unbounded_stored_title",
			title: strings.Repeat("x", 700),
			want:  marotte.DefaultChatName,
		},
		{
			// The sanitizer runs before the rules: the stored form is what gets compared and kept.
			name:  "a_stored_title_carrying_ansi_and_a_newline",
			title: "\x1b[31mRelease\x1b[0m\ncheck",
			want:  "Release check",
		},
		{
			name:  "a_real_stored_title_is_still_adopted",
			title: "Fix ResizeObserver Error In Safari",
			want:  "Fix ResizeObserver Error In Safari",
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c := &marotte.Chat{Name: marotte.DefaultChatName}
			adoptKASTitle(c, tc.title)
			if c.Name != tc.want {
				t.Errorf("adoptKASTitle(%q) left name %q, want %q", tc.title, c.Name, tc.want)
			}
		})
	}
}

// The refusal line carries the SANITIZED title plus the rule that fired; logging the raw
// argument puts unbounded control text into the log.
func TestAdoptKASTitle_LogsTheSanitizedTitleWithItsReason(t *testing.T) {
	logs := captureLogs(t)
	stored := "\x1b[31m" + strings.Repeat("x", 700) + "\nmore"

	adoptKASTitle(&marotte.Chat{Name: marotte.DefaultChatName}, stored)

	var rec struct {
		Title  string `json:"title"`
		Reason string `json:"reason"`
	}
	line := strings.TrimSpace(logs.String())
	if err := json.Unmarshal([]byte(line), &rec); err != nil {
		t.Fatalf("adoptKASTitle logged %q, want one JSON record: %v", line, err)
	}
	if rec.Reason == "" {
		t.Errorf("adoptKASTitle logged reason %q, want the rule that fired", rec.Reason)
	}
	if strings.ContainsAny(rec.Title, "\x1b\n") {
		t.Errorf("adoptKASTitle logged title %q, want it sanitized of ANSI and newlines", rec.Title)
	}
	if len(rec.Title) >= len(stored) {
		t.Errorf("adoptKASTitle logged %d title bytes for a %d-byte stored title, want it bounded",
			len(rec.Title), len(stored))
	}
}

// testReaperWorkDir is both the runtime's workDir and the root every fixture session claims:
// the reaper reaps only for its own workspace.
const testReaperWorkDir = "/tmp/work"

// Without one the reaper retains (doubt). The record names its own id, as kiro-cli's does.
func writeSessionRecord(t *testing.T, sessionDir, workspaceRoot string) {
	t.Helper()
	body := `{"id":"` + filepath.Base(sessionDir) + `","workspacePaths":["` + workspaceRoot + `"]}`
	if err := os.WriteFile(filepath.Join(sessionDir, "session.json"), []byte(body), 0o600); err != nil {
		t.Fatalf("write session record in %s: %v", sessionDir, err)
	}
}

// The 10-minute guard is a create-race cushion, not a liveness test: the on-disk sweep spares every resident
// session, a run's chat session included, which no chat file names.
func TestHeldSessions_CoversEveryResidentSession(t *testing.T) {
	t.Parallel()
	cs := newTestChatStore(t)
	h := newRuntimeOn(t.Context(), testReaperWorkDir, fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs)
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })

	setSession := func(chatID marotte.ChatID, sessionID string) {
		t.Helper()
		sb, _ := h.bridge.mgr.orInsertNow(chatID)
		fb := newFakeBridge()
		fb.sessionID = sessionID
		sb.attach(fb)
	}

	setSession("chatA", "sess_chatA")
	setSession("chatB", "sess_chatB")
	setSession(runChatOf("wf_1"), "sess_host")
	// An entry with no session yet contributes nothing.
	setSession("chatC", "")

	got, err := h.HeldSessions(t.Context())
	if err != nil {
		t.Errorf("HeldSessions() error = %v, want nil", err)
	}
	slices.Sort(got)
	want := []string{"sess_chatA", "sess_chatB", "sess_host"}
	if !slices.Equal(got, want) {
		t.Errorf("HeldSessions() = %v, want %v", got, want)
	}
}

// TestApplyLoadedSessionFacts_KeepsWhatTheResultOmitted pins that a fact the load omitted is
// not written: a fresh bridge answers zero values. catalog owns the catalogs' rule.
func TestApplyLoadedSessionFacts_KeepsWhatTheResultOmitted(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		mode     string
		wantMode string
	}{
		"a silent result changes nothing":       {mode: "", wantMode: "spec"},
		"what the result DOES carry is written": {mode: "vibe", wantMode: "vibe"},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			c := &marotte.Chat{Name: "A", CurrentModeID: "spec"}
			br := &fakeBridge{currentMode: tc.mode}

			_, _ = applyLoadedSessionFacts(c, br, "")

			if c.CurrentModeID != tc.wantMode {
				t.Errorf("CurrentModeID = %q, want %q", c.CurrentModeID, tc.wantMode)
			}
		})
	}
}

// TestPersistNewSessionMetadata_ReportsAModeThatWasNotApplied pins the report: the record
// takes the actual mode, so an unreported refusal silently converts a pinned chat.
func TestPersistNewSessionMetadata_ReportsAModeThatWasNotApplied(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name       string
		requested  string
		actual     string
		wantReport bool
	}{
		{"a refused mode is reported", "spec", "vibe", true},
		{"the applied mode is not reported", "spec", "spec", false},
		{"a chat that asked for nothing is not reported", "", "vibe", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h, cs, br := newTestHub(t)
			br.mu.Lock()
			br.currentMode = tc.actual
			br.mu.Unlock()
			_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name = "A"
				c.CurrentModeID = tc.requested
				return true
			})

			since := h.bus.fanout.Position(sse.All()).Head
			h.coord.persistNewSessionMetadata(t.Context(), "c1", br, firstLevel{})

			// The record always holds the mode the session is really in.
			c, _, _ := cs.Lookup(t.Context(), "c1")
			if c.CurrentModeID != tc.actual {
				t.Errorf("chat.CurrentModeID = %q, want the actual mode %q", c.CurrentModeID, tc.actual)
			}

			var reported bool
			for _, p := range errorPayloadsSince(t, h, since) {
				if p.Code != marotte.ErrCodeModeNotApplied {
					continue
				}
				reported = true
				if !strings.Contains(p.Message, tc.requested) {
					t.Errorf("message %q does not name the requested mode %q", p.Message, tc.requested)
				}
			}
			if reported != tc.wantReport {
				t.Errorf("mode_not_applied reported = %v, want %v", reported, tc.wantReport)
			}
		})
	}
}

// TestOpenGeneration_ReportsSupervisedThatWasNotApplied pins that a refused `autopilot: off`
// reaches the user. The third case is why the report cannot key on the session's flag alone.
func TestOpenGeneration_ReportsSupervisedThatWasNotApplied(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		supervised  bool
		assertFails bool
		wantReport  bool
	}{
		{"a refused assert is reported", true, true, true},
		{"an accepted assert is not reported", true, false, false},
		{"a chat that asked for nothing is not reported", false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cs := newTestChatStore(t)
			br := newFakeBridge()
			br.mu.Lock()
			br.supervisedAssertFails = tc.assertFails
			br.mu.Unlock()
			h := newRuntimeOn(t.Context(), "/tmp/work", fakeEngineOf(func() engineSession { return br }, laneOf(br)), cs)
			cs.wire(h)
			_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name = "A"
				c.SupervisedMode = tc.supervised
				return true
			})

			since := h.bus.fanout.Position(sse.All()).Head
			if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
				t.Fatalf("OpenBridge: %v", err)
			}

			// The chat keeps the request: supervised is the safer intent, so the next session door re-asserts.
			c, _, _ := cs.Lookup(t.Context(), "c1")
			if c.SupervisedMode != tc.supervised {
				t.Errorf("chat.SupervisedMode = %v, want the request %v kept for the next session door",
					c.SupervisedMode, tc.supervised)
			}

			var reported bool
			for _, p := range errorPayloadsSince(t, h, since) {
				if p.Code == marotte.ErrCodeSupervisedNotApplied {
					reported = true
				}
			}
			if reported != tc.wantReport {
				t.Errorf("supervised_not_applied reported = %v, want %v; a silent refusal leaves the "+
					"chat writing unreviewed with the checkbox still ticked", reported, tc.wantReport)
			}
		})
	}
}

// TestChatTeardown_CloseKeepsSessionDeleteReapsIt pins that close keeps the KAS session and
// delete reaps it; the delete arm proves the reaper is wired.
func TestChatTeardown_CloseKeepsSessionDeleteReapsIt(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name        string
		teardown    func(h *Runtime, ctx context.Context, id marotte.ChatID)
		wantSurvive bool
	}{
		{
			name:        "close keeps the session on disk",
			teardown:    func(h *Runtime, ctx context.Context, id marotte.ChatID) { h.CloseChatState(ctx, id, false) },
			wantSurvive: true,
		},
		{
			name: "delete reaps it (control)",
			teardown: func(h *Runtime, ctx context.Context, id marotte.ChatID) {
				h.DeleteChatStateByChain(ctx, id, []string{"sess_owned"}, command.RunStopChatDeleted)
			},
			wantSurvive: false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessionsDir := testSessionsDir(t)
			sessDir := filepath.Join(sessionsDir, "hash01", "sess_owned")
			if err := os.MkdirAll(sessDir, 0o700); err != nil {
				t.Fatalf("mkdir session: %v", err)
			}
			writeSessionRecord(t, sessDir, testReaperWorkDir)

			cs := newTestChatStore(t)
			h := newRuntimeOn(t.Context(), testReaperWorkDir, fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs,
				WithSessionReaper(diskReaper(t, sessionsDir, testReaperWorkDir)))
			cs.wire(h)
			t.Cleanup(func() { shutdownHub(t, h) })

			ctx := t.Context()
			if _, err := cs.Mutate(ctx, "c-owner", func(c *marotte.Chat, _ bool) bool {
				c.Name = "owner"
				c.RecordSession("sess_owned")
				return true
			}); err != nil {
				t.Fatalf("seed chat: %v", err)
			}

			tc.teardown(h, ctx, "c-owner")

			_, err := os.Stat(sessDir)
			survived := err == nil
			if survived != tc.wantSurvive {
				t.Errorf("session survived = %v, want %v", survived, tc.wantSurvive)
			}
		})
	}
}

// TestChatTeardown_DeleteByChainReapsWithoutTheRecord pins a reap driven from the chain
// captured before the record went.
func TestChatTeardown_DeleteByChainReapsWithoutTheRecord(t *testing.T) {
	t.Parallel()
	sessionsDir := testSessionsDir(t)
	sessDir := filepath.Join(sessionsDir, "hash01", "sess_owned")
	if err := os.MkdirAll(sessDir, 0o700); err != nil {
		t.Fatalf("mkdir session: %v", err)
	}
	writeSessionRecord(t, sessDir, testReaperWorkDir)

	cs := newTestChatStore(t)
	h := newRuntimeOn(t.Context(), testReaperWorkDir, fakeEngineOf(func() engineSession { return newFakeBridge() }, nil), cs,
		WithSessionReaper(diskReaper(t, sessionsDir, testReaperWorkDir)))
	cs.wire(h)
	t.Cleanup(func() { shutdownHub(t, h) })

	// No chat record: every delete removes it before the teardown.
	h.DeleteChatStateByChain(t.Context(), "c-doomed", []string{"sess_owned"}, command.RunStopTabClosed)

	if _, err := os.Stat(sessDir); err == nil {
		t.Errorf("session %s survived a by-chain delete with the record gone, want it reaped", sessDir)
	}
}

// TestSessionLoad_HealsTheChatsRestartPausedRuns pins that a resumed chat heals the runs KAS
// paused when its bridge died. The sweep is off the session-open path, so it is awaited.
func TestSessionLoad_HealsTheChatsRestartPausedRuns(t *testing.T) {
	t.Parallel()
	h, cs, br := newTestHub(t)
	const chatID marotte.ChatID = "c1"
	br.callResults = map[string]json.RawMessage{
		methodKiroWorkflowList: kasRuns(t, map[string]any{
			"workflowId": "wf_1", "status": "paused", "parentSessionId": "sess_owned",
		}),
		methodKiroWorkflowInspect: fromParent(t, inspectPaused(t, "wf_1", stalePauseReason), "sess_owned"),
		methodKiroWorkflowResume:  json.RawMessage(`{}`),
	}
	if _, err := cs.Mutate(t.Context(), chatID, func(c *marotte.Chat, _ bool) bool {
		c.Name = "A"
		c.RecordSession("sess_owned")
		return true
	}); err != nil {
		t.Fatalf("seed the chat: %v", err)
	}

	if _, err := h.coord.openReleased(t.Context(), chatID, ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	waitForCall(t, br, methodKiroWorkflowResume)
}

// TurnFoldTarget reads the chat store only to open a turn: a fold runs per delta on a
// 256-slot channel's only consumer. No benchmark sees it.
func TestTurnFoldTarget_ReadsTheChatOnlyWhenItOpensATurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	ctx := t.Context()
	const chatID marotte.ChatID = "c1"
	_, _ = cs.Mutate(ctx, chatID, func(c *marotte.Chat, _ bool) bool { c.Name = "A"; return true })

	// The first frame opens a turn and pays for the facts.
	first := h.coord.foldTargetNow(ctx, chatID)
	if first == nil {
		t.Fatal("TurnFoldTarget opened no turn, so there is no fold path to measure")
	}
	before := cs.Lookups.Load()

	for range 20 {
		if got := h.coord.foldTargetNow(ctx, chatID); got != first {
			t.Fatalf("a folded frame's target = %p, want the open turn %p", got, first)
		}
	}

	if got := cs.Lookups.Load(); got != before {
		t.Errorf("chat reads = %d after 20 folded frames, want %d: the fold path reads the "+
			"chat header per frame", got-before, 0)
	}
}

// OwnTurn on an idle chat answers, opens and reads nothing.
func TestOwnTurn_DoesNotOpenATurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	before := cs.Lookups.Load()

	if log, ok := h.coord.OwnTurn("c1"); ok || log != nil {
		t.Errorf("OwnTurn(no open turn) = (%v, %t), want (nil, false)", log, ok)
	}
	if h.coord.turns.live("c1") {
		t.Error("OwnTurn opened a turn")
	}
	if got := cs.Lookups.Load(); got != before {
		t.Errorf("chat reads = %d, want %d", got, before)
	}
}

func TestApplyLoadedSessionFacts_RefreshesTheEntitlementSet(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		catalog []marotte.SessionModel
		want    []string
	}{
		"absent keeps the seed": {want: []string{"seed"}},
		"present replaces the seed": {
			catalog: []marotte.SessionModel{{ID: "old", Description: "[Deprecated]"}, {ID: "new"}},
			want:    []string{"old", "new"},
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			chat := &marotte.Chat{ServedModelIDs: []string{"seed"}}
			_, _ = applyLoadedSessionFacts(chat, &fakeBridge{catalog: tc.catalog}, "")
			if !slices.Equal(chat.ServedModelIDs, tc.want) {
				t.Errorf("ServedModelIDs = %v, want %v", chat.ServedModelIDs, tc.want)
			}
		})
	}
}

// A saved model is judged at load: absent from the catalogue it is neither sent nor kept; an empty catalogue decides nothing.
func TestLoad_ASavedModelIsJudgedAgainstTheServedCatalogue(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		served    []string
		catalog   []marotte.SessionModel
		wantSent  string
		wantModel string
		wantEff   string
	}{
		"absent from a non-empty catalogue: cleared and not sent": {
			served: []string{"m-other"}, catalog: []marotte.SessionModel{{ID: "m-other"}},
		},
		"present in the catalogue: sent and kept": {
			served: []string{"m-saved"}, catalog: []marotte.SessionModel{{ID: "m-saved"}},
			wantSent: "m-saved", wantModel: "m-saved", wantEff: "max",
		},
		"empty catalogue: kept and not cleared": {
			wantSent: "m-saved", wantModel: "m-saved", wantEff: "max",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h, _, _ := newTestHub(t)
			rec := &marotte.Chat{Name: "A", Model: "m-saved", Effort: "max", ServedModelIDs: tc.served}

			sent := h.coord.sessionChoices(t.Context(), "c1", rec, "").model
			_, _ = applyLoadedSessionFacts(rec, &fakeBridge{catalog: tc.catalog}, "")

			if sent != tc.wantSent {
				t.Errorf("sessionChoices model = %q, want %q", sent, tc.wantSent)
			}
			if rec.Model != tc.wantModel || rec.Effort != tc.wantEff {
				t.Errorf("after load: model = %q, effort = %q; want %q, %q",
					rec.Model, rec.Effort, tc.wantModel, tc.wantEff)
			}
		})
	}
}

func TestOpenBridge_RecordsAWithheldModelAsAnUnavailableSwitch(t *testing.T) {
	t.Parallel()
	h, cs, rb := newRecordingStartHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model, c.Effort, c.ServedModelIDs = "A", "m-gone", "max", []string{"m-other"}
		c.TurnCount = 1
		return true
	})

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	if got := rb.startOpts().Model; got != "" {
		t.Errorf("SessionOpts.Model = %q, want the unserved model withheld", got)
	}
	want := []marotte.EntryModelSwitched{{From: "m-gone", To: "fake-model", Reason: marotte.ModelSwitchReasonUnavailable}}
	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, want) {
		t.Errorf("model_switched entries = %+v, want %+v", got, want)
	}
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "fake-model" || c.Effort != "" {
		t.Errorf("header = {Model %q, Effort %q}, want {fake-model, \"\"}", c.Model, c.Effort)
	}
}

func TestOpenBridge_RecordsAModelTheLoadDropped(t *testing.T) {
	t.Parallel()
	h, cs, rb := newRecordingStartHub(t)
	rb.catalog = []marotte.SessionModel{{ID: "fake-model"}}
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "m-gone"
		c.RecordSession("sess_saved")
		c.TurnCount = 1
		return true
	})

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	want := []marotte.EntryModelSwitched{{From: "m-gone", To: "fake-model", Reason: marotte.ModelSwitchReasonUnavailable}}
	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, want) {
		t.Errorf("model_switched entries = %+v, want %+v", got, want)
	}
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "fake-model" {
		t.Errorf("header Model = %q, want the running model", c.Model)
	}
}

// A loaded session the door moved off a model the catalog does not list moves the record with it, auto included.
func TestLoadUnservedAutoMovesRecord(t *testing.T) {
	t.Parallel()
	for _, saved := range []string{marotte.ModelAuto, "m-gone"} {
		t.Run(saved, func(t *testing.T) {
			h, cs, rb := newRecordingStartHub(t)
			rb.catalog = []marotte.SessionModel{{ID: "fake-model"}}
			ctx := t.Context()
			_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name, c.Model, c.ServedModelIDs = "A", saved, []string{"fake-model"}
				c.RecordSession("sess_saved")
				c.TurnCount = 1
				return true
			})

			if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
				t.Fatalf("OpenBridge: %v", err)
			}

			want := []marotte.EntryModelSwitched{{From: saved, To: "fake-model", Reason: marotte.ModelSwitchReasonUnavailable}}
			if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, want) {
				t.Errorf("model_switched entries = %+v, want %+v", got, want)
			}
			if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "fake-model" {
				t.Errorf("header Model = %q, want the running model", c.Model)
			}
		})
	}
}

func TestOpenBridge_ServedOrFailedOpenRecordsNoUnavailableSwitch(t *testing.T) {
	t.Parallel()
	t.Run("served", func(t *testing.T) {
		h, cs, _ := newRecordingStartHub(t)
		ctx := t.Context()
		_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
			c.Name, c.Model, c.ServedModelIDs = "A", "fake-model", []string{"fake-model"}
			return true
		})
		if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
			t.Fatalf("OpenBridge: %v", err)
		}
		if got := switchesOf(t, logOf(t, cs, "c1")); len(got) != 0 {
			t.Errorf("model_switched entries = %+v, want none", got)
		}
	})
	t.Run("failed_spawn", func(t *testing.T) {
		h, cs, rb := newRecordingStartHub(t)
		rb.startErr = errors.New("session open refused")
		ctx := t.Context()
		_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
			c.Name, c.Model, c.Effort, c.ServedModelIDs = "A", "m-gone", "max", []string{"m-other"}
			return true
		})
		if _, err := h.coord.openReleased(ctx, "c1", ""); err == nil {
			t.Fatal("OpenBridge = nil, want the open's error")
		}
		if got := switchesOf(t, logOf(t, cs, "c1")); len(got) != 0 {
			t.Errorf("model_switched entries = %+v, want none", got)
		}
		if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "m-gone" || c.Effort != "max" {
			t.Errorf("header = {Model %q, Effort %q}, want {m-gone, max} back for the next session open to withhold and record",
				c.Model, c.Effort)
		}
	})
}

func TestOpenBridge_AnUnservedModelTheSessionRunsKeepsItsSelection(t *testing.T) {
	t.Parallel()
	cases := map[string]func(c *marotte.Chat){
		"withheld at the door": func(c *marotte.Chat) { c.ServedModelIDs = []string{"m-other"} },
		"dropped by the load":  func(c *marotte.Chat) { c.RecordSession("sess_saved") },
	}
	for name, seed := range cases {
		t.Run(name, func(t *testing.T) {
			h, cs, rb := newRecordingStartHub(t)
			rb.catalog = []marotte.SessionModel{{ID: "m-other"}}
			rb.modelID = "m-gone"
			ctx := t.Context()
			_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
				c.Name, c.Model, c.Effort = "A", "m-gone", "max"
				seed(c)
				return true
			})

			if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
				t.Fatalf("OpenBridge: %v", err)
			}

			if got := switchesOf(t, logOf(t, cs, "c1")); len(got) != 0 {
				t.Errorf("model_switched entries = %+v, want none", got)
			}
			if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "m-gone" || c.Effort != "max" {
				t.Errorf("header = {Model %q, Effort %q}, want {m-gone, max}", c.Model, c.Effort)
			}
		})
	}
}

func TestReconcileUserName(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("n", 100)
	cases := []struct {
		name       string
		chat       marotte.Chat
		stored     string
		setByUser  bool
		wantName   string
		wantUser   bool
		wantRename string
	}{
		{"unlatched successor gets the user's name", marotte.Chat{Name: "Mine", NameSetByUser: true}, "New Session", false, "Mine", true, "Mine"},
		{"already latched sends nothing", marotte.Chat{Name: "Mine", NameSetByUser: true}, "Mine", true, "Mine", true, ""},
		{"a long name compares against KAS's capped copy", marotte.Chat{Name: long, NameSetByUser: true}, marotte.KASStoredTitle(long), true, long, true, ""},
		{"a different user title elsewhere loses to the record", marotte.Chat{Name: "Mine", NameSetByUser: true}, "From TUI", true, "Mine", true, "Mine"},
		{"a TUI rename is adopted without the shape rules", marotte.Chat{Name: marotte.DefaultChatName}, "Fix Dr. Smith import", true, "Fix Dr. Smith import", true, ""},
		{"an unlatched title of the same shape is still refused", marotte.Chat{Name: marotte.DefaultChatName}, "Fix Dr. Smith import", false, marotte.DefaultChatName, false, ""},
		{"the placeholder is never adopted", marotte.Chat{Name: marotte.DefaultChatName}, "New Session", true, marotte.DefaultChatName, false, ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := tc.chat
			got := reconcileUserName(&c, tc.stored, tc.setByUser)
			if got != tc.wantRename || c.Name != tc.wantName || c.NameSetByUser != tc.wantUser {
				t.Errorf("reconcileUserName(%q, %v) = %q, chat {%q, %v}; want %q, {%q, %v}",
					tc.stored, tc.setByUser, got, c.Name, c.NameSetByUser, tc.wantRename, tc.wantName, tc.wantUser)
			}
		})
	}
}

// A successor session of a user-named chat starts unlatched, so the door renames it; an agent-named chat's is left alone.
func TestPersistNewSessionMetadata_RenamesASuccessorOfAUserNamedChat(t *testing.T) {
	t.Parallel()
	for _, userNamed := range []bool{true, false} {
		h, cs, br := newTestHub(t)
		br.mu.Lock()
		br.sessionTitle = "New Session"
		br.mu.Unlock()
		_, _ = cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
			c.Name = "Mine"
			c.NameSetByUser = userNamed
			return true
		})

		h.coord.persistNewSessionMetadata(t.Context(), "c1", br, firstLevel{})

		params, renamed := br.paramsFor(marotte.MethodSessionRename), br.called(marotte.MethodSessionRename)
		if renamed != userNamed {
			t.Errorf("user-named=%v: rename sent = %v, want %v", userNamed, renamed, userNamed)
		}
		if userNamed && params["title"] != "Mine" {
			t.Errorf("rename title = %v, want Mine", params["title"])
		}
		if c, _, _ := cs.Lookup(t.Context(), "c1"); c.Name != "Mine" {
			t.Errorf("user-named=%v: chat name = %q, want Mine", userNamed, c.Name)
		}
	}
}

// KAS names the session holding its agent slot by ACP session id; the lookup answers the chat resident on it.
func TestChatForACPSession_NamesTheResidentChat(t *testing.T) {
	t.Parallel()
	h, cs, _ := newTestHub(t)
	defer shutdownHub(t, h)
	var n atomic.Int32
	fakeSourceOf(t, h).setFactory(func() engineSession {
		b := newFakeBridge()
		b.sessionID = fmt.Sprintf("sess-%d", n.Add(1))
		return b
	})
	sessions := map[marotte.ChatID]string{}
	for _, chatID := range []marotte.ChatID{"c1", "c2"} {
		cs.seed(t, chatID, func(c *marotte.Chat) { c.Name = string(chatID) })
		sb, err := h.coord.openReleased(t.Context(), chatID, "")
		if err != nil {
			t.Fatalf("Setup: openBridge(%s): %v", chatID, err)
		}
		sessions[chatID] = string(sb.session().SessionID())
	}
	if sessions["c1"] == sessions["c2"] {
		t.Fatalf("Setup: both chats share session %q", sessions["c1"])
	}

	for chatID, sess := range sessions {
		if got, ok := h.coord.ChatForACPSession(sess); !ok || got != chatID {
			t.Errorf("ChatForACPSession(%q) = %q ok=%v, want %q", sess, got, ok, chatID)
		}
	}
	for _, sess := range []string{"", "sess-unknown"} {
		if got, ok := h.coord.ChatForACPSession(sess); ok {
			t.Errorf("ChatForACPSession(%q) = %q, want no chat", sess, got)
		}
	}
}

// A record no session has served is judged against the workspace's model list: an id the list lacks is withheld,
// so the chat opens on KAS's default instead of a model every prompt would fail on.
func TestSessionChoices_WithholdsAnUnservedModelOnAFreshChat(t *testing.T) {
	t.Parallel()
	cases := map[string]struct {
		rec                 marotte.Chat
		wantSent, wantWithh string
	}{
		"absent from the workspace list: withheld": {
			rec: marotte.Chat{Model: "m-gone"}, wantWithh: "m-gone",
		},
		"listed: sent": {
			rec: marotte.Chat{Model: "m-served"}, wantSent: "m-served",
		},
		"a record with its own served set keeps it": {
			rec: marotte.Chat{Model: "m-gone", ServedModelIDs: []string{"m-gone"}}, wantSent: "m-gone",
		},
		"advertised but hidden from the picker: sent": {
			rec: marotte.Chat{Model: "m-legacy"}, wantSent: "m-legacy",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			h, _, _ := newTestHub(t)
			advertised := []marotte.SessionModel{{ID: "m-served"}, {ID: "m-legacy", Description: "[Legacy]"}}
			h.catalog.SetModels(advertised)

			ask := h.coord.sessionChoices(t.Context(), "c1", &tc.rec, "")

			if ask.model != tc.wantSent || ask.withheld != tc.wantWithh {
				t.Errorf("sessionChoices = {model %q, withheld %q}, want {%q, %q}",
					ask.model, ask.withheld, tc.wantSent, tc.wantWithh)
			}
		})
	}
}

// A session opened before the first prompt (a /context show) keeps the fallback's row for the first turn, which
// would otherwise reuse the session and never say the default was not served.
func TestCommitUnservedModel_ParksTheRowUntilTheFirstTurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	h.catalog.SetModels([]marotte.SessionModel{{ID: "fake-model"}})
	h.coord.defaultModel = func() string { return "m-default" }
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "m-default"
		return true
	})

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}
	if got := switchesOf(t, logOf(t, cs, "c1")); len(got) != 0 {
		t.Fatalf("model_switched entries before any turn = %+v, want none", got)
	}
	if _, err := h.coord.openTurnNow(ctx, "c1", command.TurnOpen{Source: marotte.TurnSourcePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hi"}}); err != nil {
		t.Fatalf("openTurn: %v", err)
	}

	want := []marotte.EntryModelSwitched{{From: "m-default", To: "fake-model", Reason: marotte.ModelSwitchReasonDefaultUnavailable}}
	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, want) {
		t.Errorf("model_switched entries after the first turn opened = %+v, want %+v", got, want)
	}
}

// An effort pick made after the fallback and before the first prompt is written beside the fallback's row, and
// neither stays parked once the first turn has them.
func TestCommitUnservedModel_AnInterveningPickKeepsTheFallbackRow(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	h.catalog.SetModels([]marotte.SessionModel{{ID: "fake-model"}})
	h.coord.defaultModel = func() string { return "m-default" }
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "m-default"
		return true
	})
	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	h.coord.PersistEffortChange(ctx, "c1", "fake-model", "high")
	h.coord.PersistEffortChange(ctx, "c1", "fake-model", "max")
	if _, err := h.coord.openTurnNow(ctx, "c1", command.TurnOpen{Source: marotte.TurnSourcePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hi"}}); err != nil {
		t.Fatalf("openTurn: %v", err)
	}

	want := []marotte.EntryModelSwitched{
		{From: "m-default", To: "fake-model", Reason: marotte.ModelSwitchReasonDefaultUnavailable},
		{From: "fake-model", To: "fake-model", Effort: "max"},
	}
	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, want) {
		t.Errorf("model_switched entries = %+v, want %+v", got, want)
	}
	if c, _, _ := cs.Lookup(ctx, "c1"); len(c.ParkedSwitches) != 0 {
		t.Errorf("ParkedSwitches after the first turn = %+v, want none", c.ParkedSwitches)
	}
}

// A row parked by an earlier process is on the record, so the first turn after a restart writes it.
func TestFlushParkedSwitch_WritesARowAnEarlierProcessParked(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	ctx := t.Context()
	parked := marotte.EntryModelSwitched{From: "m-default", To: "fake-model", Reason: marotte.ModelSwitchReasonDefaultUnavailable}
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "fake-model"
		c.ParkSwitch(&parked)
		return true
	})

	if _, err := h.coord.openTurnNow(ctx, "c1", command.TurnOpen{Source: marotte.TurnSourcePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hi"}}); err != nil {
		t.Fatalf("openTurn: %v", err)
	}

	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, []marotte.EntryModelSwitched{parked}) {
		t.Errorf("model_switched entries = %+v, want %+v", got, parked)
	}
}

// A row whose entry an earlier flush wrote before a crash lost its take-off is taken off without a second entry.
func TestFlushParkedSwitch_ARowAlreadyWrittenIsNotWrittenAgain(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	ctx := t.Context()
	parked := marotte.EntryModelSwitched{From: "m-default", To: "fake-model", Reason: marotte.ModelSwitchReasonDefaultUnavailable}
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "fake-model"
		c.ParkSwitch(&parked)
		return true
	})
	if _, err := h.coord.openTurnNow(ctx, "c1", command.TurnOpen{Source: marotte.TurnSourcePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hi"}}); err != nil {
		t.Fatalf("openTurn: %v", err)
	}
	// The crash: the entry is in the log, and the record still holds the row.
	c, _, _ := cs.Lookup(ctx, "c1")
	if len(c.ParkedSwitches) != 0 {
		t.Fatalf("ParkedSwitches after the flush = %+v, want none", c.ParkedSwitches)
	}
	id := parkedIDOf(t, cs)
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.ParkedSwitches = append(c.ParkedSwitches, marotte.ParkedSwitch{ID: id, EntryModelSwitched: parked})
		return true
	})
	_ = h.coord.turns.withLifecycle(ctx, "c1", func(lc *chatLifecycle) error {
		p := h.coord.parkedBeforeOpenLocked(ctx, "c1")
		h.coord.writeParkedLocked(ctx, "c1", lc.own, &p)
		return nil
	})

	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, []marotte.EntryModelSwitched{parked}) {
		t.Errorf("model_switched entries = %+v, want one %+v", got, parked)
	}
	if c, _, _ := cs.Lookup(ctx, "c1"); len(c.ParkedSwitches) != 0 {
		t.Errorf("ParkedSwitches after the repeat = %+v, want none", c.ParkedSwitches)
	}
}

// A process that exited after the first turn's turn_open and before its parked rows were written leaves them on the
// record: the next open files them after that first turn's close, never into the turn it opens.
func TestOpenTurn_ARowParkedForAnEarlierFirstTurnStaysOutOfTheNextTurn(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	ctx := t.Context()
	parked := marotte.EntryModelSwitched{From: "m-default", To: "fake-model", Reason: marotte.ModelSwitchReasonDefaultUnavailable}
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "fake-model"
		c.ParkSwitch(&parked)
		return true
	})
	first, err := cs.OpenTurn(ctx, "c1", &chat.TurnSpec{Source: marotte.TurnOpenNamePrompt}, nil)
	if err != nil {
		t.Fatalf("the earlier process's turn_open: %v", err)
	}
	closed, _ := json.Marshal(marotte.EntryTurnClose{Outcome: marotte.TurnOutcomeCompleted})
	if err := cs.Append(ctx, "c1", &marotte.Entry{ID: first.ID + ":close", Turn: first.ID, Kind: marotte.EntryKindTurnClose, Payload: closed}); err != nil {
		t.Fatalf("the store-open closer's turn_close: %v", err)
	}

	second, err := h.coord.openTurnNow(ctx, "c1", command.TurnOpen{Source: marotte.TurnSourcePrompt, Prompt: &marotte.EntryPrompt{ID: "m-2", Text: "hi"}})
	if err != nil {
		t.Fatalf("openTurn: %v", err)
	}

	var turns []string
	for _, e := range logOf(t, cs, "c1") {
		if e.Kind == marotte.EntryKindModelSwitched {
			turns = append(turns, e.Turn)
		}
	}
	if !slices.Equal(turns, []string{first.ID}) {
		t.Errorf("model_switched entries in turns %v, want one in the first turn %s (second %s)", turns, first.ID, second)
	}
	if c, _, _ := cs.Lookup(ctx, "c1"); len(c.ParkedSwitches) != 0 {
		t.Errorf("ParkedSwitches after the open = %+v, want none", c.ParkedSwitches)
	}
}

// A prompt open and a wire open racing on a chat with a parked row write it once, and the next process's log holds
// that one entry.
func TestOpenTurn_OverlappingOpensWriteAParkedRowOnce(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	ctx := t.Context()
	parked := marotte.EntryModelSwitched{From: "m-default", To: "fake-model", Reason: marotte.ModelSwitchReasonDefaultUnavailable}
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "fake-model"
		c.ParkSwitch(&parked)
		return true
	})
	h.coord.turns.testLifecycle("c1")

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		_, _ = h.coord.openTurn(ctx, "c1", command.TurnOpen{Source: marotte.TurnSourcePrompt, Prompt: &marotte.EntryPrompt{ID: "m-1", Text: "hi"}})
	}()
	go func() {
		defer wg.Done()
		_ = h.coord.openWireTurn(ctx, "c1", "k-1", false)
	}()
	wg.Wait()

	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, []marotte.EntryModelSwitched{parked}) {
		t.Errorf("model_switched entries = %+v, want one %+v", got, parked)
	}
	next, err := chattest.Open(t, cs.Dir())
	if err != nil {
		t.Fatalf("the next process's store: %v", err)
	}
	entries, err := next.All(ctx, "c1")
	if err != nil {
		t.Fatalf("the next process's read: %v", err)
	}
	if got := switchesOf(t, entries); len(got) != 1 {
		t.Errorf("model_switched entries after a reopen = %+v, want one", got)
	}
}

// parkedIDOf answers the parked id the log's one parked-switch entry was written under.
func parkedIDOf(t *testing.T, cs *testChatStore) string {
	t.Helper()
	for _, e := range logOf(t, cs, "c1") {
		if id, ok := strings.CutPrefix(e.ID, marotte.ParkedSwitchEntryID("")); ok {
			return id
		}
	}
	t.Fatal("no parked-switch entry in the log")
	return ""
}

// A withheld model's level and thinking are its own, so the replacement KAS picks is sent neither.
func TestSessionChoices_AWithheldModelSendsNoLevel(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	h.catalog.SetModels([]marotte.SessionModel{{ID: "m-served"}})
	rec := marotte.Chat{Model: "m-gone", Effort: "max", Thinking: marotte.ThinkingOn}

	ask := h.coord.sessionChoices(t.Context(), "c1", &rec, "")

	if ask.withheld != "m-gone" || ask.model != "" || ask.effort != "" || ask.thinking != "" || ask.first != (firstLevel{}) {
		t.Errorf("sessionChoices = %+v, want m-gone withheld with no model, level or thinking sent", ask)
	}
}

// A withheld model's thinking choice reaches neither the replacement's first open nor its reload: the commit
// clears it from the record.
func TestOpenBridge_AWithheldModelsThinkingChoiceStaysOffTheReplacement(t *testing.T) {
	t.Parallel()
	h, cs, rb := newRecordingStartHub(t)
	h.catalog.SetModels([]marotte.SessionModel{{ID: "fake-model", ThinkingToggleable: true}})
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model, c.Thinking, c.ServedModelIDs = "A", "m-gone", marotte.ThinkingOff, []string{"fake-model"}
		c.TurnCount = 1
		return true
	})

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	if got := rb.startOpts().Thinking; got != "" {
		t.Errorf("first open SessionOpts.Thinking = %q, want none sent", got)
	}
	c, _, _ := cs.Lookup(ctx, "c1")
	if c.Model != "fake-model" || c.Thinking != "" {
		t.Errorf("header = {Model %q, Thinking %q}, want {fake-model, \"\"}", c.Model, c.Thinking)
	}
	if ask := h.coord.sessionChoices(ctx, "c1", c, ""); ask.thinking != "" {
		t.Errorf("reload sessionChoices thinking = %q, want none sent", ask.thinking)
	}
}

// A thinking pick that lands while the withheld model's session opens is the user's, so the commit keeps it.
func TestCommitUnservedModel_KeepsAThinkingPickMadeDuringTheOpen(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model, c.Thinking = "A", "m-gone", marotte.ThinkingOff
		return true
	})
	held := h.coord.holdUnservedModel(ctx, "c1", "m-gone", marotte.ModelSwitchReasonUnavailable)
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.PickThinking(marotte.ThinkingOn); return true })

	h.coord.commitUnservedModel(ctx, "c1", held, "fake-model")

	if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "fake-model" || c.Thinking != marotte.ThinkingOn {
		t.Errorf("header = {Model %q, Thinking %q}, want {fake-model, on}", c.Model, c.Thinking)
	}
}

// Picks of on then off during the open end on off, equal to the choice the hold found: the pick count tells the
// final off from no pick. With no pick the same-model commit and a failed open's restore keep the old choice.
func TestCommitUnservedModel_TellsAPickEqualToTheHeldChoiceFromNoPick(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	ctx := t.Context()
	seed := func() {
		_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
			c.Name, c.Model, c.Thinking = "A", "m-a", marotte.ThinkingOff
			return true
		})
	}
	pick := func(choice string) {
		_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { c.PickThinking(choice); return true })
	}

	seed()
	held := h.coord.holdUnservedModel(ctx, "c1", "m-a", marotte.ModelSwitchReasonUnavailable)
	pick(marotte.ThinkingOn)
	pick(marotte.ThinkingOff)
	h.coord.commitUnservedModel(ctx, "c1", held, "m-b")
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "m-b" || c.Thinking != marotte.ThinkingOff {
		t.Errorf("after on, off: header = {Model %q, Thinking %q}, want {m-b, off}", c.Model, c.Thinking)
	}

	seed()
	held = h.coord.holdUnservedModel(ctx, "c1", "m-a", marotte.ModelSwitchReasonUnavailable)
	h.coord.commitUnservedModel(ctx, "c1", held, "m-b")
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Thinking != "" {
		t.Errorf("no pick, another model: Thinking = %q, want cleared", c.Thinking)
	}

	seed()
	held = h.coord.holdUnservedModel(ctx, "c1", "m-a", marotte.ModelSwitchReasonUnavailable)
	h.coord.commitUnservedModel(ctx, "c1", held, "m-a")
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "m-a" || c.Thinking != marotte.ThinkingOff {
		t.Errorf("no pick, same model: header = {Model %q, Thinking %q}, want {m-a, off}", c.Model, c.Thinking)
	}

	seed()
	held = h.coord.holdUnservedModel(ctx, "c1", "m-a", marotte.ModelSwitchReasonUnavailable)
	h.coord.restoreUnservedModel(ctx, "c1", held)
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "m-a" || c.Thinking != marotte.ThinkingOff {
		t.Errorf("failed open: header = {Model %q, Thinking %q}, want {m-a, off}", c.Model, c.Thinking)
	}
}

// The thinking choice stays on disk while the open holds the model: the next process's record still carries it.
func TestHoldUnservedModel_KeepsTheThinkingChoiceOnDisk(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model, c.Thinking = "A", "m-a", marotte.ThinkingOff
		return true
	})
	_ = h.coord.holdUnservedModel(ctx, "c1", "m-a", marotte.ModelSwitchReasonUnavailable)

	next, err := chattest.Open(t, cs.Dir())
	if err != nil {
		t.Fatalf("the next process's store: %v", err)
	}
	if c, ok, _ := next.Lookup(ctx, "c1"); !ok || c.Thinking != marotte.ThinkingOff {
		t.Errorf("reopened record = %+v (found %v), want Thinking off", c, ok)
	}
}

// A drop found only after session/load answers counts picks from the record read before the load: on then off picked
// during the load stays off on the replacement, and the next door sends it.
func TestTryLoadSession_KeepsAThinkingPickMadeDuringTheLoad(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	h.catalog.SetModels([]marotte.SessionModel{{ID: "fake-model", ThinkingToggleable: true}})
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model, c.Thinking = "A", "m-a", marotte.ThinkingOff
		return true
	})
	rec, _, _ := cs.Lookup(ctx, "c1")
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.PickThinking(marotte.ThinkingOn)
		c.PickThinking(marotte.ThinkingOff)
		c.ServedModelIDs = []string{"fake-model"}
		return true
	})
	var dropped unservedSelection
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool { dropped = dropUnservedModel(c); return true })
	dropped.thinkingPicks = rec.ThinkingPicks

	h.coord.commitUnservedModel(ctx, "c1", dropped, "fake-model")

	c, _, _ := cs.Lookup(ctx, "c1")
	if c.Model != "fake-model" || c.Thinking != marotte.ThinkingOff {
		t.Fatalf("header = {Model %q, Thinking %q}, want {fake-model, off}", c.Model, c.Thinking)
	}
	if ask := h.coord.sessionChoices(ctx, "c1", c, ""); ask.thinking != marotte.ThinkingOff {
		t.Errorf("next door sessionChoices thinking = %q, want off", ask.thinking)
	}
}

// A new chat whose saved default the account does not serve opens on the running model, and its switch row says
// it was the default, which Settings changes.
func TestCommitUnservedModel_NamesAnUnservedDefault(t *testing.T) {
	t.Parallel()
	h, cs, _ := newRecordingStartHub(t)
	h.catalog.SetModels([]marotte.SessionModel{{ID: "fake-model"}})
	h.coord.defaultModel = func() string { return "m-default" }
	ctx := t.Context()
	_, _ = cs.Mutate(ctx, "c1", func(c *marotte.Chat, _ bool) bool {
		c.Name, c.Model = "A", "m-default"
		c.TurnCount = 1 // the first prompt's turn_open, which opens the door
		return true
	})

	if _, err := h.coord.openReleased(ctx, "c1", ""); err != nil {
		t.Fatalf("OpenBridge: %v", err)
	}

	want := []marotte.EntryModelSwitched{{From: "m-default", To: "fake-model", Reason: marotte.ModelSwitchReasonDefaultUnavailable}}
	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, want) {
		t.Errorf("model_switched entries = %+v, want %+v", got, want)
	}
	if c, _, _ := cs.Lookup(ctx, "c1"); c.Model != "fake-model" {
		t.Errorf("header Model = %q, want the running model", c.Model)
	}
}

// withdrawnModelFrame is a config_option_update of the chat's own session, which still runs fake-model and no longer
// lists it.
func withdrawnModelFrame(t *testing.T) *marotte.RPCResponse {
	t.Helper()
	update := map[string]any{
		"sessionUpdate": string(marotte.ACPUpdateConfigOption),
		"configOptions": []any{map[string]any{
			"id": marotte.ConfigOptionModel, "currentValue": "fake-model",
			"options": []any{map[string]any{"value": "m-other", "name": "m-other"}, map[string]any{"value": "auto", "name": "auto"}},
		}},
	}
	return &marotte.RPCResponse{
		Method: marotte.MethodSessionUpdate, Params: mustJSON(t, map[string]any{"sessionId": "", "update": mustJSON(t, update)}),
	}
}

// openOnFakeModel is c1 with one finished turn and a session open on fake-model, which the account lists.
func openOnFakeModel(t *testing.T) (*Runtime, *testChatStore, *sharedBridge) {
	t.Helper()
	h, _ := reopenFixture(t)
	cs, _ := h.chatStore.(*testChatStore)
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, _ bool) bool {
		c.Model, c.Effort, c.TurnCount, c.ServedModelIDs = "fake-model", "high", 1, []string{"fake-model", "m-other", "auto"}
		return true
	}); err != nil {
		t.Fatalf("Setup: %v", err)
	}
	sb, err := h.coord.openReleased(t.Context(), "c1", "")
	if err != nil {
		t.Fatalf("Setup: open: %v", err)
	}
	return h, cs, sb
}

// An open chat whose model the account stopped listing moves off it at its next message, in the session it has: a
// background job, which would hold a new one back for as long as it runs, does not matter.
func TestOpenBridge_MovesAnOpenChatOffAModelNoLongerListed(t *testing.T) {
	t.Parallel()
	h, cs, sb := openOnFakeModel(t)
	h.handleSessionUpdate(t.Context(), "c1", withdrawnModelFrame(t))
	before := fakeOf(sb).callCount(marotte.MethodSetConfigOption)

	runPrompt(t, h, cs, "c1", "m-2")
	if again, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil || again != sb {
		t.Fatalf("the door after the message = %p, %v; want the open session", again, err)
	}

	if got := fakeOf(sb).ModelID(); got != marotte.ModelAuto {
		t.Errorf("the session runs %q, want auto", got)
	}
	if n := fakeOf(sb).callCount(marotte.MethodSetConfigOption) - before; n != 1 {
		t.Errorf("%d calls set the model over a message and another door, want 1", n)
	}
	want := []marotte.EntryModelSwitched{{From: "fake-model", To: marotte.ModelAuto, Reason: marotte.ModelSwitchReasonUnavailable}}
	if got := switchesOf(t, logOf(t, cs, "c1")); !slices.Equal(got, want) {
		t.Errorf("model_switched entries = %+v, want %+v", got, want)
	}
	if c, _, _ := cs.Lookup(t.Context(), "c1"); c.Model != marotte.ModelAuto || c.Effort != "" {
		t.Errorf("header = {Model %q, Effort %q}, want auto with no level of the old model", c.Model, c.Effort)
	}
}

func TestOpenBridge_TriesARefusedMoveAgainAtTheNextDoor(t *testing.T) {
	t.Parallel()
	h, cs, sb := openOnFakeModel(t)
	h.handleSessionUpdate(t.Context(), "c1", withdrawnModelFrame(t))
	br := fakeOf(sb)
	br.mu.Lock()
	br.setModelFailures = 1
	br.mu.Unlock()

	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("the door with a refused move: %v", err)
	}
	if c, _, _ := cs.Lookup(t.Context(), "c1"); c.Model != "fake-model" || c.Effort != "high" {
		t.Errorf("header after a refusal = {Model %q, Effort %q}, want what the session still runs", c.Model, c.Effort)
	}
	if _, err := h.coord.openReleased(t.Context(), "c1", ""); err != nil {
		t.Fatalf("the next door: %v", err)
	}
	if c, _, _ := cs.Lookup(t.Context(), "c1"); c.Model != marotte.ModelAuto {
		t.Errorf("header Model = %q, want auto: the move is tried again", c.Model)
	}
}
