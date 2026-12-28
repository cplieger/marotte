package agent

// A manual compaction on the chat's run list: a press mid-turn waits there for the turn's end, and every send that
// arrives while one waits or runs, the notify door's included, waits behind it and goes in order once it ended.

import (
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
)

// compactionKind is the run-list kind of a queued manual compaction.
const compactionKind = marotte.RunEntryKind("compaction")

// compactionEntry is c1's compaction entry on its live list, ok false when it has none.
func compactionEntry(h *Runtime) (marotte.RunEntry, bool) { return compactionEntryOf(h, "c1") }

// compactionEntryOf is chatID's compaction entry on its live list, ok false when it has none.
func compactionEntryOf(h *Runtime, chatID marotte.ChatID) (e marotte.RunEntry, ok bool) {
	for _, e := range listOf(h, chatID) {
		if e.Kind == compactionKind {
			return e, true
		}
	}
	return marotte.RunEntry{}, false
}

// promptsCarrying is how many turn opens in c1's log carry text in their prompt.
func promptsCarrying(t *testing.T, cs *testChatStore, text string) int {
	t.Helper()
	n := 0
	for _, p := range promptTexts(t, cs) {
		if strings.Contains(p, text) {
			n++
		}
	}
	return n
}

// promptOrder is the index in c1's turn opens of the first prompt carrying each text, -1 for one never sent.
func promptOrder(t *testing.T, cs *testChatStore, texts ...string) []int {
	t.Helper()
	sent := promptTexts(t, cs)
	out := make([]int, len(texts))
	for i, text := range texts {
		out[i] = slices.IndexFunc(sent, func(p string) bool { return strings.Contains(p, text) })
	}
	return out
}

// failCallOnRelease parks method's call, once recorded, until release, then fails it with err.
func failCallOnRelease(t *testing.T, br *fakeBridge, method string, err error) (release func()) {
	t.Helper()
	gate := make(chan struct{})
	br.mu.Lock()
	br.onCallFails = func(m string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
		if m != method {
			return nil, nil, false, nil
		}
		<-gate
		return nil, nil, false, err
	}
	br.mu.Unlock()
	release = sync.OnceFunc(func() { close(gate) })
	t.Cleanup(release)
	return release
}

// pressQueued presses Compact and fails the test unless the press answered 200 and left a pending compaction entry.
func pressQueued(t *testing.T, h *Runtime) marotte.RunEntry {
	t.Helper()
	if rec := answeredWithin2s(t, pressCompact(t, h)); rec.Code != http.StatusOK {
		t.Fatalf("press = %d %s, want 200: a press mid-turn queues the compaction", rec.Code, rec.Body.String())
	}
	e, ok := compactionEntry(h)
	if !ok || e.State != marotte.RunPending {
		t.Fatalf("list = %+v, want a pending compaction entry", listOf(h, "c1"))
	}
	return e
}

// A grelot wake posted through the notify door while the reader's compaction runs waits for it: a session/prompt
// written beside the running _kiro/session/compact makes kiro-cli throw the summary away (kirodotdev/Kiro#12483).
// Once the compaction ended the wake goes, once, as its own turn.
func TestCompactPress_ANotifySendWaitsForTheCompaction(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		route := notifyRoute(t, h, cs)
		release := holdCall(t, br, marotte.MethodSessionCompact)
		answeredWithin2s(t, pressCompact(t, h))
		waitForCall(t, br, marotte.MethodSessionCompact)
		br.forgetCalls()

		requireAccepted(t, <-postWake(route, "grelot", "k1", grelotWake), "the wake")

		staysFalse(t, 200*time.Millisecond, func() bool {
			return slices.Contains(br.callLog(), marotte.MethodPrompt) || slices.Contains(br.callLog(), marotte.MethodSessionSteer)
		}, "the wake reached kiro-cli while the compaction ran, which ends the compaction")
		release()

		waitFor(t, func() bool { return promptsCarrying(t, cs, grelotWake) == 1 })
		staysFalse(t, 200*time.Millisecond, func() bool { return promptsCarrying(t, cs, grelotWake) != 1 },
			"the wake was sent more than once")
		if got := compactionToasts(t, h); len(got) != 0 {
			t.Errorf("toasts = %q, want none: the compaction ran undisturbed", got)
		}
	})
}

// A compaction pressed during a turn kiro-cli opened by itself waits for that turn, which KAS would answer with a
// refusal, and runs once it ended.
func TestCompactPress_InKiroCLIsOwnTurnWaitsForItsEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		send(t, h, newTurnStartMsg())
		waitFor(t, func() bool { return slices.Contains(runStates(t, cs, "c1"), "wire running") })

		pressQueued(t, h)
		staysFalse(t, 200*time.Millisecond, func() bool { return br.callCount(marotte.MethodSessionCompact) != 0 },
			"the compaction was sent while kiro-cli's own turn ran")

		send(t, h, newTurnEndMsg("end_turn"), newActivityMsg(false))
		waitForCall(t, br, marotte.MethodSessionCompact)
	})
}

// A wake posted during a steerable turn a queued compaction waits for is not steered into it, which would lengthen
// the turn the compaction waits on; it goes once, as its own turn, after the compaction.
func TestCompactPress_AWakeIsNotSteeredIntoTheTurnAQueuedCompactionWaitsFor(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		route := notifyRoute(t, h, cs)
		wireOpen(t, cs, br)
		pressQueued(t, h)
		br.forgetCalls()

		requireAccepted(t, <-postWake(route, "grelot", "k1", grelotWake), "the wake")
		staysFalse(t, 200*time.Millisecond, func() bool {
			return slices.Contains(br.callLog(), marotte.MethodSessionSteer) || slices.Contains(br.callLog(), marotte.MethodPrompt)
		}, "the wake reached kiro-cli while the compaction waited for the turn")

		send(t, h, newTurnEndMsg("end_turn"), newActivityMsg(false))
		waitFor(t, func() bool {
			return promptsCarrying(t, cs, grelotWake) == 1 && slices.Contains(br.callLog(), marotte.MethodPrompt)
		})
		if log := br.callLog(); !slices.Contains(log[:slices.Index(log, marotte.MethodPrompt)], marotte.MethodSessionCompact) {
			t.Errorf("calls = %v, want the compaction before the wake's prompt", log)
		}
		staysFalse(t, 200*time.Millisecond, func() bool { return promptsCarrying(t, cs, grelotWake) != 1 },
			"the wake was sent more than once")
	})
}

// A press beside a turn kiro-cli opened with no turn_start leaves the user's send as it is with nothing queued: the
// send closes that turn and takes its place, and the compaction runs at that send's end, before the wake that waited.
func TestCompactPress_BesideAFoldOpenedTurnTheUsersSendStillGoes(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		route := notifyRoute(t, h, cs)
		foldOpen(t, cs, br)
		pressQueued(t, h)
		br.forgetCalls()
		requireAccepted(t, <-postWake(route, "grelot", "k1", grelotWake), "the wake")
		staysFalse(t, 200*time.Millisecond, func() bool { return slices.Contains(br.callLog(), marotte.MethodPrompt) },
			"the wake went beside kiro-cli's turn ahead of the queued compaction")

		if got := ackAs(t, postCmd(t, h, promptCmd("m-p", "beside the fold"))); got != "started" {
			t.Errorf("prompt answered %s, want started: a queued compaction does not hold the user's send", got)
		}
		waitFor(t, func() bool {
			return promptsCarrying(t, cs, grelotWake) == 1 && countOf(br.callLog(), marotte.MethodPrompt) == 2
		})
		if got := promptOrder(t, cs, "beside the fold", grelotWake); !slices.IsSorted(got) || got[0] < 0 {
			t.Errorf("turn opens at %v for the user's send and the wake, want them in that order", got)
		}
		log := br.callLog()
		if c := slices.Index(log, marotte.MethodSessionCompact); c < 0 || slices.Index(log, marotte.MethodPrompt) > c ||
			!slices.Contains(log[c:], marotte.MethodPrompt) {
			t.Errorf("calls = %v, want the user's prompt, then the compaction, then the wake's prompt", log)
		}
	})
}

// The chat menu's Compact during a turn queues the compaction: no call while the turn runs, and at the turn's end
// it runs before the messages that waited, the user's own included.
func TestCompactPress_MidTurnQueuesAndRunsAtTurnEnd(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		open := promptGates(t, br)
		before := br.callCount(marotte.MethodPrompt)
		if code := postPrompt(t, h, "a"); code != http.StatusOK {
			t.Fatalf("prompt = %d, want 200", code)
		}
		awaitCalls(t, br, marotte.MethodPrompt, before+1, "the prompt never went out")
		queueTextDuring(t, h, "m-u", "then run the tests")

		pressQueued(t, h)
		if got := br.callCount(marotte.MethodSessionCompact); got != 0 {
			t.Errorf("compact calls = %d while the turn runs, want none: kiro-cli refuses a compaction mid-turn", got)
		}
		if view := runView(t, cs, "c1"); !slices.ContainsFunc(view.Entries, func(e marotte.RunEntryView) bool {
			return e.Kind == compactionKind
		}) {
			t.Errorf("run view = %+v, want the queued compaction drawn", view.Entries)
		}

		open(0)
		waitForCall(t, br, marotte.MethodSessionCompact)
		open(1)
		waitFor(t, func() bool { return promptsCarrying(t, cs, "then run the tests") == 1 })
		awaitBridge(t, br, "no prompt went out after the compaction", func(r callRecord) bool {
			log := r.methods()
			return slices.Contains(log[slices.Index(log, marotte.MethodSessionCompact)+1:], marotte.MethodPrompt)
		})
	})
}

// A press with nothing running compacts at once and leaves nothing waiting on the list.
func TestCompactPress_AtRestRunsAtOnce(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, _ := idleAfterFirstTurn(t, "/tmp/work")

		pressed := time.Now()
		if rec := answeredWithin2s(t, pressCompact(t, h)); rec.Code != http.StatusOK {
			t.Fatalf("press = %d %s, want 200", rec.Code, rec.Body.String())
		}
		synctest.Wait()
		if n, waited := br.callCount(marotte.MethodSessionCompact), time.Since(pressed); n != 1 || waited != 0 {
			t.Errorf("%d compaction calls %v after the press, want one at once", n, waited)
		}
		waitFor(t, func() bool { _, ok := compactionEntry(h); return !ok })
	})
}

// Discard on a queued compaction removes it: the turn's end sends no compaction call.
func TestCompactPress_DiscardRemovesAQueuedCompaction(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, release := busyHubIn(t, "/tmp/work")
		e := pressQueued(t, h)

		payload, _ := json.Marshal(marotte.UnqueuePromptCommand{MessageID: e.ID})
		if rec := postCmd(t, h, marotte.ClientCommand{Type: marotte.CmdUnqueuePrompt, ChatID: "c1", Payload: payload}); rec.Code != http.StatusOK {
			t.Fatalf("unqueue = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if _, ok := compactionEntry(h); ok {
			t.Errorf("list = %+v, want the compaction gone", listOf(h, "c1"))
		}
		release()

		waitFor(t, func() bool { return !listLive(h, "c1") })
		staysFalse(t, 200*time.Millisecond, func() bool { return br.callCount(marotte.MethodSessionCompact) != 0 },
			"a discarded compaction ran")
	})
}

// A second press while one compaction waits adds none and is refused in words the page shows.
func TestCompactPress_ASecondPressWhileQueuedIs409(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, release := busyHubIn(t, "/tmp/work")
		pressQueued(t, h)

		rec := answeredWithin2s(t, pressCompact(t, h))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "a compaction is already queued") {
			t.Errorf("second press = %d %s, want 409 saying a compaction is already queued", rec.Code, rec.Body.String())
		}
		n := 0
		for _, e := range listOf(h, "c1") {
			if e.Kind == compactionKind {
				n++
			}
		}
		if n != 1 {
			t.Errorf("compaction entries = %d, want 1", n)
		}
		release()
		waitForCall(t, br, marotte.MethodSessionCompact)
		staysFalse(t, 200*time.Millisecond, func() bool { return br.callCount(marotte.MethodSessionCompact) != 1 },
			"two presses sent more than one compact call")
	})
}

// Whatever the compaction's outcome, every send that waited behind it reaches kiro-cli exactly once, each as its own
// turn, in the list's order: the user's queued message, then each caller's wake as it arrived. A send is never lost
// to the compaction.
func TestCompactPress_AWakeDuringACompactionIsDeliveredWhateverItsOutcome(t *testing.T) {
	t.Parallel()
	const userText, ciText = "then run the tests", "ci: the build is red"
	for _, tc := range []struct {
		name string
		// hold parks the compaction call until release, which lets it answer with the case's outcome.
		hold func(t *testing.T, br *fakeBridge) (release func())
	}{
		{"accepted", func(t *testing.T, br *fakeBridge) func() {
			return holdCall(t, br, marotte.MethodSessionCompact)
		}},
		{"refused", func(t *testing.T, br *fakeBridge) func() {
			br.setCallResult(marotte.MethodSessionCompact, json.RawMessage(`{"success":false}`))
			return holdCall(t, br, marotte.MethodSessionCompact)
		}},
		{"the call failed", func(t *testing.T, br *fakeBridge) func() {
			return failCallOnRelease(t, br, marotte.MethodSessionCompact, errors.New("bridge: write failed"))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
				route := notifyRoute(t, h, cs)
				release := tc.hold(t, br)
				answeredWithin2s(t, pressCompact(t, h))
				waitForCall(t, br, marotte.MethodSessionCompact)
				br.forgetCalls()

				// The user's send during the compaction, as the page sends it; its answer comes once its turn opened.
				go postCmd(t, h, marotte.ClientCommand{
					Type: marotte.CmdPrompt, ChatID: "c1", Payload: json.RawMessage(`{"text":"` + userText + `","message_id":"m-u"}`),
				})
				waitFor(t, func() bool { return stateOf(h, "c1", "m-u") != "" || promptsCarrying(t, cs, userText) != 0 })
				requireAccepted(t, <-postWake(route, "grelot", "k1", grelotWake), "grelot's wake")
				requireAccepted(t, <-postWake(route, "ci", "k2", ciText), "ci's wake")
				staysFalse(t, 200*time.Millisecond, func() bool { return slices.Contains(br.callLog(), marotte.MethodPrompt) },
					"a send reached kiro-cli while the compaction ran")
				release()

				waitFor(t, func() bool { return !slices.Contains(promptOrder(t, cs, userText, grelotWake, ciText), -1) })
				if got := promptOrder(t, cs, userText, grelotWake, ciText); !slices.IsSorted(got) {
					t.Errorf("turn opens at %v for the user's, grelot's and ci's sends, want them in that order", got)
				}
				staysFalse(t, 200*time.Millisecond, func() bool {
					return promptsCarrying(t, cs, userText) != 1 || promptsCarrying(t, cs, grelotWake) != 1 ||
						promptsCarrying(t, cs, ciText) != 1
				}, "a send was sent more than once")
			})
		})
	}
	t.Run("discarded while queued", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, cs, br, releaseTurn := busyHubIn(t, "/tmp/work")
			route := notifyRoute(t, h, cs)
			e := pressQueued(t, h)
			requireAccepted(t, <-postWake(route, "grelot", "k1", grelotWake), "grelot's wake")

			payload, _ := json.Marshal(marotte.UnqueuePromptCommand{MessageID: e.ID})
			postCmd(t, h, marotte.ClientCommand{Type: marotte.CmdUnqueuePrompt, ChatID: "c1", Payload: payload})
			releaseTurn()

			waitFor(t, func() bool { return promptsCarrying(t, cs, grelotWake) == 1 })
			staysFalse(t, 200*time.Millisecond, func() bool { return promptsCarrying(t, cs, grelotWake) != 1 },
				"the wake was sent more than once")
			if got := br.callCount(marotte.MethodSessionCompact); got != 0 {
				t.Errorf("compact calls = %d, want none after the discard", got)
			}
		})
	})
}

// Stop pauses a queued compaction with the rest of the queue: the stopped turn's end runs nothing, and the reader's
// next act lets it go: Resume runs it at once, and a send runs that send first and the compaction at its end.
func TestCompactPress_StopPausesAQueuedCompaction(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		act  func(t *testing.T, h *Runtime)
		// first is the call the reader's act sends before the compaction, "" for none.
		first string
	}{
		{"Resume runs it", resumeQueue, ""},
		{"a send runs first", func(t *testing.T, h *Runtime) {
			if code := postPrompt(t, h, "afterstop"); code != http.StatusOK {
				t.Fatalf("prompt = %d, want 200", code)
			}
		}, marotte.MethodPrompt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			synctest.Test(t, func(t *testing.T) {
				h, _, br, release := busyHubIn(t, "/tmp/work")
				pressQueued(t, h)
				plainStop(t, h)
				release()
				waitFor(t, func() bool { return !listLive(h, "c1") })
				staysFalse(t, 200*time.Millisecond, func() bool { return br.callCount(marotte.MethodSessionCompact) != 0 },
					"the compaction ran at the stopped turn's end")
				if e, ok := compactionEntry(h); !ok || e.State != marotte.RunPaused || !e.StopPaused {
					t.Fatalf("list = %+v, want the compaction paused by the stop", listOf(h, "c1"))
				}
				br.forgetCalls()

				tc.act(t, h)
				waitForCall(t, br, marotte.MethodSessionCompact)
				if tc.first != "" {
					if log := br.callLog(); !slices.Contains(log[:slices.Index(log, marotte.MethodSessionCompact)], tc.first) {
						t.Errorf("calls = %v, want %s before the compaction", log, tc.first)
					}
				}
			})
		})
	}
}

// A Cancel that lands once the compaction was taken is refused in words that name the compaction, which runs to its
// end.
func TestCompactPress_CancelOfARunningCompactionSaysItStarted(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		holdCall(t, br, marotte.MethodSessionCompact)
		answeredWithin2s(t, pressCompact(t, h))
		waitForCall(t, br, marotte.MethodSessionCompact)
		e, ok := compactionEntry(h)
		if !ok {
			t.Fatalf("list = %+v, want the running compaction", listOf(h, "c1"))
		}

		payload, _ := json.Marshal(marotte.UnqueuePromptCommand{MessageID: e.ID})
		rec := postCmd(t, h, marotte.ClientCommand{Type: marotte.CmdUnqueuePrompt, ChatID: "c1", Payload: payload})
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "the compaction already started") {
			t.Errorf("unqueue = %d %s, want 409 saying the compaction already started", rec.Code, rec.Body.String())
		}
	})
}
