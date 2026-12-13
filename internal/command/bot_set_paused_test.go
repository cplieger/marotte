package command

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"

	"github.com/cplieger/go/keylock"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/testsupport"
)

func setPausedReq(t *testing.T, id marotte.ChatID, paused bool) *marotte.ClientCommand {
	t.Helper()
	payload, err := json.Marshal(marotte.BotSetPausedCommand{Paused: paused})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return &marotte.ClientCommand{Type: marotte.CmdBotSetPaused, ChatID: id, Payload: payload}
}

// botUpdates is every chat_updated header the bus carried for id, in order.
func botUpdates(t *testing.T, bus *tabBus, id marotte.ChatID) []marotte.ChatHeader {
	t.Helper()
	bus.mu.Lock()
	defer bus.mu.Unlock()
	var out []marotte.ChatHeader
	for _, evt := range bus.events {
		if evt.Type != marotte.EventChatUpdated || evt.ChatID != id {
			continue
		}
		h, ok := evt.Payload.(marotte.ChatHeader)
		if !ok {
			t.Fatalf("chat_updated payload = %T, want marotte.ChatHeader", evt.Payload)
		}
		out = append(out, h)
	}
	return out
}

func TestCmdBotSetPaused_PausesAndResumesAStartedBot(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	bus := &tabBus{}
	store.Bus = bus
	roles, _ := newBotRoles(t, store)

	if _, err := cmdBotSetPaused(t.Context(), roles, setPausedReq(t, "c-bot", true)); err != nil {
		t.Fatalf("bot_set_paused {paused: true} = %d %v, want 200", statusOf(err), err)
	}
	if c := botOf(t, store, "c-bot"); !c.Bot.Paused {
		t.Error("the Bot is not paused")
	}
	if _, err := cmdBotSetPaused(t.Context(), roles, setPausedReq(t, "c-bot", false)); err != nil {
		t.Fatalf("bot_set_paused {paused: false} = %d %v, want 200", statusOf(err), err)
	}
	if c := botOf(t, store, "c-bot"); c.Bot.Paused {
		t.Error("the Bot is still paused after the resume")
	}

	updates := botUpdates(t, bus, "c-bot")
	if len(updates) != 2 {
		t.Fatalf("chat_updated sent %d times, want once per change", len(updates))
	}
	if got := updates[0].Bot; got == nil || got.State != "paused" {
		t.Errorf("the pause's header summary = %+v, want state paused", got)
	}
	if got := updates[1].Bot; got == nil || got.State != "active" {
		t.Errorf("the resume's header summary = %+v, want state active", got)
	}
}

func TestCmdBotSetPaused_TheStateItHoldsWritesNothing(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1, Paused: true})
	bus := &tabBus{}
	store.Bus = bus
	roles, _ := newBotRoles(t, store)

	if _, err := cmdBotSetPaused(t.Context(), roles, setPausedReq(t, "c-bot", true)); err != nil {
		t.Fatalf("bot_set_paused = %d %v, want 200", statusOf(err), err)
	}

	if n := len(botUpdates(t, bus, "c-bot")); n != 0 {
		t.Errorf("a pause of a paused Bot sent %d chat_updated, want none", n)
	}
}

func TestCmdBotSetPaused_AClosedBotStaysClosed(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1, ClosedAt: 5})
	roles, _ := newBotRoles(t, store)

	if _, err := cmdBotSetPaused(t.Context(), roles, setPausedReq(t, "c-bot", true)); err != nil {
		t.Fatalf("bot_set_paused = %d %v, want 200", statusOf(err), err)
	}

	if c := botOf(t, store, "c-bot"); !c.Bot.Paused || c.Bot.ClosedAt != 5 {
		t.Errorf("paused %v closed_at %d, want paused with closed_at 5 kept", c.Bot.Paused, c.Bot.ClosedAt)
	}
}

func TestCmdBotSetPaused_RefusesWhatIsNoStartedBot(t *testing.T) {
	cases := []struct {
		seed   func(t *testing.T, store *testsupport.InMemoryChatStore)
		name   string
		reason string
	}{
		{name: "a draft", reason: "bot_draft", seed: func(t *testing.T, store *testsupport.InMemoryChatStore) {
			seedBot(t, store, "c-x", "New Bot", &marotte.Bot{})
		}},
		{name: "a regular chat", reason: "bot_not_found", seed: func(t *testing.T, store *testsupport.InMemoryChatStore) {
			seedNamed(t, store, "c-x", "Plain")
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			tc.seed(t, store)
			roles, _ := newBotRoles(t, store)

			_, err := cmdBotSetPaused(t.Context(), roles, setPausedReq(t, "c-x", true))

			if statusOf(err) != http.StatusConflict || reasonOf(err) != tc.reason {
				t.Errorf("status %d reason %q, want 409 %s", statusOf(err), reasonOf(err), tc.reason)
			}
			if c, _, _ := store.Lookup(t.Context(), "c-x"); c.Bot != nil && c.Bot.Paused {
				t.Error("a refused pause paused the record")
			}
		})
	}
}

// pauseFakes is Pause Bot's reach past the record (the injected hold, the turn's stop, the pending asks, the runs and
// the carry-on prompt) as fakes writing one call log, so a test reads what was called and in what order.
type pauseFakes struct {
	// notHeld are the runs HoldRun answers false for; every other run it pauses.
	notHeld map[string]bool
	// resumeErr is ResumeHeldRun's error per run; every other run it resumes.
	resumeErr map[string]error
	// onStop runs as the turn's stop is asked for.
	onStop  func()
	bot     *botFakes
	stopErr error
	// launched is each LaunchedRuns read's answer in turn, the last one repeating.
	launched [][]string
	log      []string
	reads    int
	mu       sync.Mutex
	asking   bool
	stops    bool
}

func (f *pauseFakes) note(entry string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.log = append(f.log, entry)
}

func (f *pauseFakes) calls() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

func (f *pauseFakes) HasPendingAsk(_ marotte.ChatID, scope CancelScope) bool {
	f.note("asks")
	return f.asking && scope == ScopeChatSession
}

func (f *pauseFakes) LaunchedRuns(marotte.ChatID) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.launched) == 0 {
		return nil
	}
	i := min(f.reads, len(f.launched)-1)
	f.reads++
	return slices.Clone(f.launched[i])
}

func (f *pauseFakes) HoldRun(_ context.Context, id string) (bool, error) {
	f.note("hold-run " + id)
	return !f.notHeld[id], nil
}

func (f *pauseFakes) ResumeHeldRun(_ context.Context, id string) (bool, error) {
	f.note("resume-run " + id)
	if err := f.resumeErr[id]; err != nil {
		return false, err
	}
	return true, nil
}

func (f *pauseFakes) stopTurn(context.Context, marotte.ChatID) (bool, error) {
	f.note("stop")
	if f.onStop != nil {
		f.onStop()
	}
	return f.stops, f.stopErr
}

// newPauseRoles is bot_set_paused's roles over store with every collaborator a pauseFakes, the turn live and
// stoppable and each run in launched launched by the Bot.
func newPauseRoles(t *testing.T, store chatStore, launched ...[]string) (*botRoles, *pauseFakes) {
	t.Helper()
	roles, bf := newBotRoles(t, store)
	f := &pauseFakes{bot: bf, stops: true, launched: launched}
	roles.runq = &launchingRun{hold: func(on bool) {
		if on {
			f.note("hold injected")
		} else {
			f.note("release injected")
		}
	}}
	roles.asks, roles.runs, roles.stopTurn = f, f, f.stopTurn
	roles.pauses = keylock.New(cmp.Compare[marotte.ChatID])
	roles.kickoff = func(ctx context.Context, chatID marotte.ChatID, p *marotte.PromptCommand) error {
		f.note("carry-on")
		return bf.kickoff(ctx, chatID, p)
	}
	return roles, f
}

// press answers bot_set_paused {paused} on c-bot, failing the test on a refusal.
func press(t *testing.T, roles *botRoles, paused bool) map[string]any {
	t.Helper()
	out, err := cmdBotSetPaused(t.Context(), roles, setPausedReq(t, "c-bot", paused))
	if err != nil {
		t.Fatalf("bot_set_paused {paused: %v} = %d %v, want 200", paused, statusOf(err), err)
	}
	body, ok := out.(map[string]any)
	if !ok {
		t.Fatalf("bot_set_paused answered %T, want a JSON object", out)
	}
	return body
}

// pauseHoldOf is c-bot's pause_hold, nil when it has none.
func pauseHoldOf(t *testing.T, store chatStore) *marotte.BotPauseHold {
	t.Helper()
	return botOf(t, store, "c-bot").Bot.PauseHold
}

// countOf is the calls of the log naming entry.
func countOf(log []string, entry string) int {
	n := 0
	for _, e := range log {
		if e == entry {
			n++
		}
	}
	return n
}

func TestCmdBotSetPaused_StopsTheLiveTurnAndPausesLaunchedRuns(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	roles, f := newPauseRoles(t, store, []string{"wf-1", "wf-2"})

	body := press(t, roles, true)

	if body["turn_stopped"] != true || body["runs_stopped"] != 2 {
		t.Errorf("answer turn_stopped %v runs_stopped %v, want true and 2", body["turn_stopped"], body["runs_stopped"])
	}
	log := f.calls()
	if countOf(log, "stop") != 1 || countOf(log, "hold-run wf-1") != 1 || countOf(log, "hold-run wf-2") != 1 {
		t.Errorf("calls %v, want the turn stopped once and each launched run paused once", log)
	}
	h := pauseHoldOf(t, store)
	if h == nil || h.CarryOn == "" || !slices.Equal(h.Runs, []string{"wf-1", "wf-2"}) {
		t.Errorf("pause_hold = %+v, want the turn and both runs, so Resume continues them", h)
	}
}

func TestCmdBotSetPaused_LeavesATurnWaitingOnTheUser(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	roles, f := newPauseRoles(t, store)
	f.asking = true

	body := press(t, roles, true)

	if n := countOf(f.calls(), "stop"); n != 0 {
		t.Errorf("the turn was stopped %d times, want none: it waits on the user's answer", n)
	}
	if body["turn_stopped"] != false {
		t.Errorf("answer turn_stopped %v, want false", body["turn_stopped"])
	}
	if h := pauseHoldOf(t, store); h == nil || h.CarryOn != "" {
		t.Errorf("pause_hold = %+v, want one with no turn, so Resume sends no carry-on", h)
	}
}

func TestCmdBotSetPaused_ATurnStopNotDeliveredCountsAsNotStopped(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	roles, f := newPauseRoles(t, store)
	f.stopErr = StatusError(http.StatusBadGateway, errCancelNotDelivered)

	body := press(t, roles, true)

	if body["turn_stopped"] != false {
		t.Errorf("answer turn_stopped %v, want false: the cancel never reached kiro-cli", body["turn_stopped"])
	}
	if h := pauseHoldOf(t, store); h == nil || h.CarryOn != "" {
		t.Errorf("pause_hold = %+v, want one with no turn", h)
	}
	if c := botOf(t, store, "c-bot"); !c.Bot.Paused {
		t.Error("the Bot is not paused")
	}
}

func TestCmdBotSetPaused_SkipsARunThatIsNotHeld(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	roles, f := newPauseRoles(t, store, []string{"wf-asks", "wf-2"})
	f.notHeld = map[string]bool{"wf-asks": true}

	body := press(t, roles, true)

	if body["runs_stopped"] != 1 {
		t.Errorf("answer runs_stopped %v, want 1: the run that waits on someone was left alone", body["runs_stopped"])
	}
	if h := pauseHoldOf(t, store); h == nil || !slices.Equal(h.Runs, []string{"wf-2"}) {
		t.Errorf("pause_hold = %+v, want only wf-2, so Resume resumes no run the pause did not pause", h)
	}
}

// writesAfter is a chat store whose record writes fail once its first ok have landed.
type writesAfter struct {
	chatStore
	n  atomic.Int32
	ok int32
}

func (w *writesAfter) Mutate(ctx context.Context, id marotte.ChatID, fn func(*marotte.Chat, bool) bool) (string, error) {
	if w.n.Add(1) > w.ok {
		return "", errors.New("disk full")
	}
	return w.chatStore.Mutate(ctx, id, fn)
}

// A run the pause could not record would stay paused past Resume Bot, which resumes only what pause_hold names, so it
// is resumed back and not counted.
func TestCmdBotSetPaused_ARunWhosePauseIsNotRecordedIsResumedBack(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	roles, f := newPauseRoles(t, &writesAfter{chatStore: store, ok: 1}, []string{"wf-1"})
	f.stops = false

	body := press(t, roles, true)

	if body["runs_stopped"] != 0 {
		t.Errorf("answer runs_stopped %v, want 0: the pause of wf-1 was not recorded", body["runs_stopped"])
	}
	log := f.calls()
	if i, j := slices.Index(log, "hold-run wf-1"), slices.Index(log, "resume-run wf-1"); i < 0 || j < i {
		t.Errorf("calls %v, want wf-1 paused and then resumed back", log)
	}
}

func TestCmdBotSetPaused_ARunLaunchedDuringThePressIsPausedToo(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	roles, f := newPauseRoles(t, store, []string{"wf-1"}, []string{"wf-1", "wf-late"})

	body := press(t, roles, true)

	if body["runs_stopped"] != 2 {
		t.Errorf("answer runs_stopped %v, want 2", body["runs_stopped"])
	}
	log := f.calls()
	if countOf(log, "hold-run wf-1") != 1 || countOf(log, "hold-run wf-late") != 1 {
		t.Errorf("calls %v, want wf-1 and the late run each paused once", log)
	}
	if h := pauseHoldOf(t, store); h == nil || !slices.Equal(h.Runs, []string{"wf-1", "wf-late"}) {
		t.Errorf("pause_hold = %+v, want wf-1 then wf-late", h)
	}
}

func TestCmdBotSetPaused_HoldsInjectedMessagesBeforeItStopsAnything(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
	roles, f := newPauseRoles(t, store, []string{"wf-1"})

	press(t, roles, true)

	log := f.calls()
	hold := slices.Index(log, "hold injected")
	if hold < 0 || hold > slices.Index(log, "stop") || hold > slices.Index(log, "hold-run wf-1") {
		t.Errorf("calls %v, want the injected hold before the turn's stop and the run's pause", log)
	}
	if n := countOf(log, "release injected"); n != 0 {
		t.Errorf("a pause released the held messages %d times, want none", n)
	}
}

func TestCmdBotSetPaused_ResumeContinuesExactlyWhatItStopped(t *testing.T) {
	cases := []struct {
		name      string
		turn      bool
		carryOns  int
		wantRuns  int
		heldRuns  []string
		launched  []string
		notCalled string
	}{
		{
			name: "a stopped turn and a paused run", turn: true, carryOns: 1, heldRuns: []string{"wf-1"},
			launched: []string{"wf-1", "wf-mine"}, wantRuns: 1, notCalled: "resume-run wf-mine",
		},
		{name: "no stopped turn", carryOns: 0, heldRuns: []string{"wf-1"}, launched: []string{"wf-1"}, wantRuns: 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := testsupport.NewInMemoryChatStore()
			seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{
				Goal: "Watch CI.", StartedAt: 1, Paused: true,
				PauseHold: &marotte.BotPauseHold{CarryOn: map[bool]string{true: "m-carry"}[tc.turn], Runs: tc.heldRuns},
			})
			roles, f := newPauseRoles(t, store, tc.launched)

			body := press(t, roles, false)

			log := f.calls()
			if body["runs_resumed"] != tc.wantRuns || body["runs_not_resumed"] != 0 {
				t.Errorf("answer runs_resumed %v runs_not_resumed %v, want %d and 0",
					body["runs_resumed"], body["runs_not_resumed"], tc.wantRuns)
			}
			if tc.notCalled != "" && countOf(log, tc.notCalled) != 0 {
				t.Errorf("calls %v: Resume resumed a run the pause did not pause", log)
			}
			if n := countOf(log, "carry-on"); n != tc.carryOns {
				t.Fatalf("carry-on sent %d times, want %d", n, tc.carryOns)
			}
			if tc.carryOns > 0 {
				p := f.bot.kickoffs[0]
				if p.DisplayText != "Resumed Watcher" || !strings.Contains(p.Text, "inspect_workflow") {
					t.Errorf("carry-on = %q labelled %q, want one pointing at inspect_workflow labelled Resumed Watcher",
						p.Text, p.DisplayText)
				}
			}
			if h := pauseHoldOf(t, store); h != nil {
				t.Errorf("pause_hold = %+v after the resume, want none", h)
			}
		})
	}
}

func TestCmdBotSetPaused_ResumeSendsTheCarryOnBeforeReleasingHeldMessages(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{
		Goal: "Watch CI.", StartedAt: 1, Paused: true, PauseHold: &marotte.BotPauseHold{CarryOn: "m-carry"},
	})
	roles, f := newPauseRoles(t, store)

	press(t, roles, false)

	log := f.calls()
	carry, release := slices.Index(log, "carry-on"), slices.Index(log, "release injected")
	if carry < 0 || release < carry {
		t.Errorf("calls %v, want the carry-on sent, then the held messages released behind it", log)
	}
}

func TestCmdBotSetPaused_AResumeThatCannotReadARunSaysSo(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{
		Goal: "Watch CI.", StartedAt: 1, Paused: true, PauseHold: &marotte.BotPauseHold{Runs: []string{"wf-1", "wf-2"}},
	})
	roles, f := newPauseRoles(t, store)
	f.resumeErr = map[string]error{"wf-1": errors.New("the run's state could not be read")}

	body := press(t, roles, false)

	if body["runs_resumed"] != 1 || body["runs_not_resumed"] != 1 {
		t.Errorf("answer runs_resumed %v runs_not_resumed %v, want 1 and 1",
			body["runs_resumed"], body["runs_not_resumed"])
	}
}

func TestCmdBotSetPaused_ARefusedCarryOnIsReportedAndStillReleases(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{
		Goal: "Watch CI.", StartedAt: 1, Paused: true, PauseHold: &marotte.BotPauseHold{CarryOn: "m-carry"},
	})
	roles, f := newPauseRoles(t, store)
	f.bot.kickoffErr = StatusError(http.StatusConflict, errors.New("the chat is closing"))

	body := press(t, roles, false)

	if got, _ := body["continue_error"].(string); !strings.Contains(got, "the chat is closing") {
		t.Errorf("answer continue_error %q, want the carry-on's refusal", got)
	}
	if n := countOf(f.calls(), "release injected"); n != 1 {
		t.Errorf("held messages released %d times, want once", n)
	}
	if c := botOf(t, store, "c-bot"); c.Bot.Paused {
		t.Error("the Bot is still paused after the resume")
	}
}

// openedPrompts is a chat store whose log holds the prompts named in opened.
type openedPrompts struct {
	chatStore
	opened map[string]bool
}

func (o *openedPrompts) PromptReceipt(_ context.Context, _ marotte.ChatID, id string) (marotte.PromptReceipt, error) {
	return marotte.PromptReceipt{Opened: o.opened[id]}, nil
}

// A resume whose record write fails leaves the Bot paused with its pause_hold, so the next press finishes it: the
// carry-on goes under pause_hold's id, once, and the held messages are released only once the Bot is resumed.
func TestCmdBotSetPaused_AResumeThatDidNotLandIsFinishedByTheNextPress(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{
		Goal: "Watch CI.", StartedAt: 1, Paused: true, PauseHold: &marotte.BotPauseHold{CarryOn: "m-carry"},
	})
	opened := &openedPrompts{chatStore: store, opened: map[string]bool{}}
	failing := &writesAfter{chatStore: opened, ok: 0}
	roles, f := newPauseRoles(t, failing)

	if _, err := cmdBotSetPaused(t.Context(), roles, setPausedReq(t, "c-bot", false)); statusOf(err) != http.StatusInternalServerError {
		t.Fatalf("a resume whose write fails = %d %v, want 500", statusOf(err), err)
	}
	if c := botOf(t, store, "c-bot"); !c.Bot.Paused || c.Bot.PauseHold == nil || c.Bot.PauseHold.CarryOn != "m-carry" {
		t.Fatalf("Bot after the failed resume = %+v, want it still paused with its carry-on id", c.Bot)
	}
	if n := countOf(f.calls(), "release injected"); n != 0 {
		t.Errorf("held messages released %d times by a resume that did not land, want none", n)
	}
	if len(f.bot.kickoffs) != 1 || f.bot.kickoffs[0].MessageID != "m-carry" {
		t.Fatalf("carry-ons = %+v, want one under m-carry", f.bot.kickoffs)
	}
	opened.opened["m-carry"] = true
	roles.chats = opened

	press(t, roles, false)

	if len(f.bot.kickoffs) != 1 {
		t.Errorf("carry-ons = %d, want the logged one not sent again", len(f.bot.kickoffs))
	}
	if n := countOf(f.calls(), "release injected"); n != 1 {
		t.Errorf("held messages released %d times, want once", n)
	}
	if c := botOf(t, store, "c-bot"); c.Bot.Paused || c.Bot.PauseHold != nil {
		t.Errorf("Bot = %+v, want resumed with no pause_hold", c.Bot)
	}
}

func TestCmdBotSetPaused_ResumingAClosedBotSendsNoCarryOn(t *testing.T) {
	store := testsupport.NewInMemoryChatStore()
	seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{
		Goal: "Watch CI.", StartedAt: 1, ClosedAt: 5, Paused: true, PauseHold: &marotte.BotPauseHold{CarryOn: "m-carry"},
	})
	roles, f := newPauseRoles(t, store)

	press(t, roles, false)

	log := f.calls()
	if n := countOf(log, "carry-on"); n != 0 {
		t.Errorf("a closed Bot's resume sent %d carry-ons, want none", n)
	}
	if n := countOf(log, "release injected"); n != 1 {
		t.Errorf("held messages released %d times, want once", n)
	}
}

func TestCmdBotSetPaused_AResumePressedDuringAPauseWaitsForIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		store := testsupport.NewInMemoryChatStore()
		seedBot(t, store, "c-bot", "Watcher", &marotte.Bot{Goal: "Watch CI.", StartedAt: 1})
		roles, f := newPauseRoles(t, store, []string{"wf-1"})
		var resumed any
		var resumeErr error
		done := make(chan struct{})
		resume := setPausedReq(t, "c-bot", false)
		f.onStop = func() {
			go func() {
				defer close(done)
				resumed, resumeErr = cmdBotSetPaused(t.Context(), roles, resume)
			}()
			synctest.Wait()
		}

		press(t, roles, true)
		<-done

		body, _ := resumed.(map[string]any)
		if resumeErr != nil || body["runs_resumed"] != 1 {
			t.Errorf("the resume answered %v %v, want runs_resumed 1: the run the pause paused", body, resumeErr)
		}

		log := f.calls()
		if paused, resume := slices.Index(log, "hold-run wf-1"), slices.Index(log, "resume-run wf-1"); paused < 0 ||
			resume < paused {
			t.Errorf("calls %v, want the pause to finish pausing wf-1 before the resume resumes it", log)
		}
		if c := botOf(t, store, "c-bot"); c.Bot.Paused || c.Bot.PauseHold != nil {
			t.Errorf("paused %v pause_hold %+v, want resumed with none", c.Bot.Paused, c.Bot.PauseHold)
		}
	})
}
