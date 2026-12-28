package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/command"
	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/translate"
)

// pressCompact posts the reader's Compact on its own goroutine; the channel carries the answer once it came.
func pressCompact(t *testing.T, h *Runtime) <-chan *httptest.ResponseRecorder {
	t.Helper()
	return pressCompactWith(t, h, "")
}

// pressCompactWith is pressCompact for "/compact <instructions>", a bare press when instructions is empty.
func pressCompactWith(t *testing.T, h *Runtime, instructions string) <-chan *httptest.ResponseRecorder {
	t.Helper()
	cmd := marotte.ClientCommand{Type: marotte.CmdCompact, ChatID: "c1"}
	if instructions != "" {
		cmd.Payload, _ = json.Marshal(marotte.CompactCommand{Instructions: instructions})
	}
	out := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		out <- postCmd(t, h, cmd)
	}()
	return out
}

// answeredWithin2s is the press's answer, failing the test when none came within 2 s, far under a summary's minutes.
func answeredWithin2s(t *testing.T, answer <-chan *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	select {
	case rec := <-answer:
		return rec
	case <-time.After(2 * time.Second):
		t.Fatal("the press was not answered while its compaction call ran")
		return nil
	}
}

// storeReading sets the chat's stored context reading, as KAS's last report left it.
func storeReading(t *testing.T, cs *testChatStore, pct float64) {
	t.Helper()
	if _, err := cs.Mutate(t.Context(), "c1", func(c *marotte.Chat, ok bool) bool {
		c.Usage.ContextPct = &pct
		return ok
	}); err != nil {
		t.Fatalf("Setup: store the reading: %v", err)
	}
}

// failedRows is the reasons of the chat's compaction_failed rows, in log order.
func failedRows(t *testing.T, cs *testChatStore, chatID marotte.ChatID) []string {
	t.Helper()
	log, err := cs.All(t.Context(), chatID)
	if err != nil {
		t.Fatalf("All(%q): %v", chatID, err)
	}
	var out []string
	for _, e := range entriesOfKind(t, log, marotte.EntryKindCompactionFailed) {
		var p marotte.EntryCompactionFailed
		decodePayload(t, e, &p)
		out = append(out, p.Reason)
	}
	return out
}

// compactionToasts is the compaction_failed error events broadcast so far.
func compactionToasts(t *testing.T, h *Runtime) []string {
	t.Helper()
	var out []string
	for _, p := range errorPayloadsSince(t, h, 0) {
		if p.Code == marotte.ErrCodeCompactionFailed {
			out = append(out, p.Message)
		}
	}
	return out
}

// compactingShown is the chat header's Compacting, which every header a page takes carries.
func compactingShown(t *testing.T, cs *testChatStore) bool {
	t.Helper()
	c, ok, _ := cs.Lookup(t.Context(), "c1")
	return ok && c.Header().Compacting
}

var pressToolCalls atomic.Int64

// agentToolCallMsg is a tool call the chat's own agent opens, which KAS sends before its response's reading.
func agentToolCallMsg() *marotte.RPCResponse {
	update, _ := json.Marshal(map[string]any{
		"sessionUpdate": "tool_call", "toolCallId": fmt.Sprintf("press-tc-%d", pressToolCalls.Add(1)),
		"title": "readFile", "kind": "read", "status": "pending",
	})
	params, _ := json.Marshal(map[string]any{"update": json.RawMessage(update)})
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: params}
}

// modelReadingMsg is a model response's own context reading, KAS's context_usage.
func modelReadingMsg(pct float64) *marotte.RPCResponse {
	return newSessionInfoMsg(map[string]any{
		"kind": "context_usage", "usagePercentage": pct, "contextUsage": map[string]any{"usagePercentage": pct},
	})
}

// compactionMsg is KAS's compaction_update for compaction id on the chat's own session.
func compactionMsg(id, status, summary string) *marotte.RPCResponse {
	update := map[string]any{"sessionUpdate": "compaction_update", "compactionId": id, "status": status}
	if summary != "" {
		update["summary"] = []map[string]any{{"type": "text", "text": summary}}
	}
	raw, _ := json.Marshal(update)
	params, _ := json.Marshal(map[string]any{"update": json.RawMessage(raw)})
	return &marotte.RPCResponse{Method: marotte.MethodSessionUpdate, Params: params}
}

// startRefusedText is the toast for a press kiro-cli refused before its summary started.
const startRefusedText = "The compaction did not start: the agent was busy, a message was still being saved, or a " +
	"compaction was already running."

// The press is answered while its summary runs: KAS takes minutes to answer _kiro/session/compact, and a press held
// that long reaches the command budget and answers the page an error for a compaction still running.
func TestCompactPress_AnswersWhileTheCallRuns(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		release := holdCall(t, br, marotte.MethodSessionCompact)

		answer := pressCompact(t, h)
		waitForCall(t, br, marotte.MethodSessionCompact)

		if rec := answeredWithin2s(t, answer); rec.Code != http.StatusOK {
			t.Errorf("press = %d %s, want 200 while the call runs", rec.Code, rec.Body.String())
		}
		release()
	})
}

func TestCompactPress_TheInstructionsRideTheCall(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, _ := idleAfterFirstTurn(t, "/tmp/work")

		if rec := answeredWithin2s(t, pressCompactWith(t, h, "keep the API notes")); rec.Code != http.StatusOK {
			t.Fatalf("press = %d %s, want 200", rec.Code, rec.Body.String())
		}
		waitForCall(t, br, marotte.MethodSessionCompact)
		if got := br.paramsFor(marotte.MethodSessionCompact)["value"]; got != "keep the API notes" {
			t.Errorf("compact value = %v, want the press's text", got)
		}
	})
}

func TestCompactPress_AQueuedPressKeepsItsInstructions(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		open := promptGates(t, br)
		before := br.callCount(marotte.MethodPrompt)
		if code := postPrompt(t, h, "a"); code != http.StatusOK {
			t.Fatalf("prompt = %d, want 200", code)
		}
		awaitCalls(t, br, marotte.MethodPrompt, before+1, "the prompt never went out")

		if rec := answeredWithin2s(t, pressCompactWith(t, h, "keep the API notes")); rec.Code != http.StatusOK {
			t.Fatalf("press = %d %s, want 200", rec.Code, rec.Body.String())
		}
		if e, ok := compactionEntry(h); !ok || e.State != marotte.RunPending {
			t.Fatalf("list = %+v, want a pending compaction entry", listOf(h, "c1"))
		}

		open(0)
		waitForCall(t, br, marotte.MethodSessionCompact)
		if got := br.paramsFor(marotte.MethodSessionCompact)["value"]; got != "keep the API notes" {
			t.Errorf("compact value = %v, want the queued press's text", got)
		}
	})
}

// One press is one call and one outcome: a press kiro-cli refused before its summary started (no compaction_update)
// is one toast naming the start refusals, no compaction_failed row, and no later turn end calls again, however full
// the context reads.
func TestCompactPress_ARefusalBeforeItStartedToastsTheRefusal(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		br.setCallResult(marotte.MethodSessionCompact, json.RawMessage(`{"success":false}`))
		storeReading(t, cs, 95)

		if rec := answeredWithin2s(t, pressCompact(t, h)); rec.Code != http.StatusOK {
			t.Fatalf("press = %d %s, want 200", rec.Code, rec.Body.String())
		}
		waitFor(t, func() bool { return len(compactionToasts(t, h)) == 1 })
		runPrompt(t, h, cs, "c1", "m-2")
		runPrompt(t, h, cs, "c1", "m-3")

		if got := br.callCount(marotte.MethodSessionCompact); got != 1 {
			t.Errorf("compact calls = %d, want the press's one", got)
		}
		if got := failedRows(t, cs, "c1"); len(got) != 0 {
			t.Errorf("compaction_failed rows = %q, want none: the refusal is the press's toast", got)
		}
		if got := compactionToasts(t, h); !slices.Equal(got, []string{startRefusedText}) {
			t.Errorf("toasts = %q, want the one start refusal %q", got, startRefusedText)
		}
	})
}

// A second press while the first one's call runs sends no second call and is refused at once, in words the page
// shows.
func TestCompactPress_ASecondPressWhileOneRunsSendsNoSecondCall(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, _, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		release := holdCall(t, br, marotte.MethodSessionCompact)
		first := pressCompact(t, h)
		waitForCall(t, br, marotte.MethodSessionCompact)

		rec := answeredWithin2s(t, pressCompact(t, h))
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), "the context is already being compacted") {
			t.Errorf("second press = %d %s, want 409 saying the context is already being compacted", rec.Code, rec.Body.String())
		}
		release()
		answeredWithin2s(t, first)

		staysFalse(t, 200*time.Millisecond, func() bool { return br.callCount(marotte.MethodSessionCompact) != 1 },
			"two presses sent more than one compact call")
	})
}

// A prompt sent while the press's call runs waits for it, which kiro-cli would abort by dropping the summary
// (kirodotdev/Kiro#12483), and goes once the call answered.
func TestCompactPress_APromptSentWhileTheCallRunsWaitsForTheCall(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		release := holdCall(t, br, marotte.MethodSessionCompact)
		pressCompact(t, h)
		waitForCall(t, br, marotte.MethodSessionCompact)
		br.forgetCalls()

		if code := postPrompt(t, h, "later"); code != http.StatusOK {
			t.Fatalf("prompt = %d, want 200", code)
		}
		staysFalse(t, 200*time.Millisecond, func() bool { return slices.Contains(br.callLog(), marotte.MethodPrompt) },
			"the prompt reached kiro-cli while the compaction ran")
		release()

		waitFor(t, func() bool { return promptsCarrying(t, cs, "later") == 1 })
	})
}

// The chat's header says a compaction runs for exactly as long as the press's call does, whatever it answers, so a
// reload keeps the dock's row and no row outlives the call.
func TestCompactPress_TheHeaderShowsTheCallWhileItRuns(t *testing.T) {
	t.Parallel()
	for _, answer := range []string{`{"success":true}`, `{"success":false}`} {
		t.Run(answer, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
				br.setCallResult(marotte.MethodSessionCompact, json.RawMessage(answer))
				release := holdCall(t, br, marotte.MethodSessionCompact)
				if compactingShown(t, cs) {
					t.Fatal("Setup: the header shows a compaction before any press")
				}

				answeredWithin2s(t, pressCompact(t, h))
				waitForCall(t, br, marotte.MethodSessionCompact)
				if !compactingShown(t, cs) {
					t.Error("the header does not show the running compaction")
				}
				release()

				waitFor(t, func() bool { return !compactingShown(t, cs) })
			})
		})
	}
}

// pressHearing runs one press whose held call hears frames before it answers answer, and waits for the press's end,
// which comes after every toast it gives.
func pressHearing(t *testing.T, h *Runtime, cs *testChatStore, br *fakeBridge, answer string, frames ...*marotte.RPCResponse) {
	t.Helper()
	br.setCallResult(marotte.MethodSessionCompact, json.RawMessage(answer))
	release := holdCall(t, br, marotte.MethodSessionCompact)
	answeredWithin2s(t, pressCompact(t, h))
	waitForCall(t, br, marotte.MethodSessionCompact)
	send(t, h, frames...)
	release()
	waitFor(t, func() bool { _, ok := compactionEntryOf(h, "c1"); return !ok })
	waitFor(t, func() bool { return !compactingShown(t, cs) })
}

// A press kiro-cli started and then failed shows the one compaction failed row and toast an in-turn failure shows,
// and no refusal toast beside it.
func TestCompactPress_AFailedCompactionShowsOneFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")

		pressHearing(t, h, cs, br, `{"success":false}`, compactionMsg("cmp-p", "in_progress", ""), compactionMsg("cmp-p", "failed", ""))

		if got := compactionToasts(t, h); !slices.Equal(got, []string{"compaction failed"}) {
			t.Errorf("toasts = %q, want the one failure toast and no refusal", got)
		}
		if got := failedRows(t, cs, "c1"); !slices.Equal(got, []string{"compaction failed"}) {
			t.Errorf("compaction_failed rows = %q, want one", got)
		}
	})
}

// A press whose summary came back empty is answered success, and still shows its failure row and toast.
func TestCompactPress_AnEmptySummaryShowsTheFailure(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")

		pressHearing(t, h, cs, br, `{"success":true}`, compactionMsg("cmp-p", "in_progress", ""), compactionMsg("cmp-p", "failed", ""))

		if got := compactionToasts(t, h); !slices.Equal(got, []string{"compaction failed"}) {
			t.Errorf("toasts = %q, want the one failure toast", got)
		}
		if got := failedRows(t, cs, "c1"); len(got) != 1 {
			t.Errorf("compaction_failed rows = %q, want one", got)
		}
	})
}

// A press whose compaction's start never reached marotte still settles from the terminal update that ended while it
// ran: a failure shows only its own row and toast, a cancel nothing, and neither reads as a start refusal.
func TestCompactPress_ATerminalWithNoStartSettlesThePress(t *testing.T) {
	t.Parallel()
	for status, want := range map[string][]string{"failed": {"compaction failed"}, "cancelled": nil} {
		t.Run(status, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")

				pressHearing(t, h, cs, br, `{"success":false}`, compactionMsg("cmp-p", status, ""))

				if got := compactionToasts(t, h); !slices.Equal(got, want) {
					t.Errorf("toasts = %q, want %q", got, want)
				}
			})
		})
	}
}

// A compaction that started after the press's own ended keeps the header's mark when the press then ends: only the
// press's own compaction is over with its call.
func TestCompactPress_ALaterCompactionKeepsItsMarkPastThePress(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		br.setCallResult(marotte.MethodSessionCompact, json.RawMessage(`{"success":true}`))
		release := holdCall(t, br, marotte.MethodSessionCompact)
		answeredWithin2s(t, pressCompact(t, h))
		waitForCall(t, br, marotte.MethodSessionCompact)
		send(t, h, compactionMsg("cmp-p", "in_progress", ""), compactionMsg("cmp-p", "completed", "the summary"),
			newTurnStartMsg(), compactionMsg("cmp-w", "in_progress", ""))
		release()
		lc, _ := h.coord.turns.lookup("c1")
		// end() detaches the press and keeps or clears the mark in one hold of mu.
		waitFor(t, func() bool { lc.mu.Lock(); defer lc.mu.Unlock(); return lc.compactPress == nil })
		lc.mu.Lock()
		marked := lc.summaryID
		lc.mu.Unlock()
		if marked != "cmp-w" {
			t.Errorf("marked compaction after the press = %q, want cmp-w: the press's end cleared a later one", marked)
		}
		send(t, h, compactionMsg("cmp-w", "completed", "the wake's summary"), newTurnEndMsg("end_turn"))
		waitFor(t, func() bool { return !compactingShown(t, cs) })
	})
}

// A compaction kiro-cli cancelled is silent, though the call answered success false.
func TestCompactPress_ACancelledCompactionIsSilent(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")

		pressHearing(t, h, cs, br, `{"success":false}`, compactionMsg("cmp-p", "in_progress", ""), compactionMsg("cmp-p", "cancelled", ""))

		if got := compactionToasts(t, h); len(got) != 0 {
			t.Errorf("toasts = %q, want none for a cancelled compaction", got)
		}
		if got := failedRows(t, cs, "c1"); len(got) != 0 {
			t.Errorf("compaction_failed rows = %q, want none", got)
		}
	})
}

// A press that fails while an in-turn failure's streak is open still shows its own row and toast: the press is the
// reader's own request, never folded into kiro-cli's retries.
func TestCompactPress_AFailureDuringAStreakStillAnswers(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		send(t, h, newTurnStartMsg(), compactionMsg("cmp-y", "in_progress", ""), compactionMsg("cmp-y", "failed", ""), newTurnEndMsg("end_turn"))
		waitFor(t, func() bool { return len(compactionToasts(t, h)) == 1 })

		pressHearing(t, h, cs, br, `{"success":false}`, compactionMsg("cmp-p", "in_progress", ""), compactionMsg("cmp-p", "failed", ""))

		if got := compactionToasts(t, h); !slices.Equal(got, []string{"compaction failed", "compaction failed"}) {
			t.Errorf("toasts = %q, want the streak's and the press's failure", got)
		}
		if got := failedRows(t, cs, "c1"); len(got) != 2 {
			t.Errorf("compaction_failed rows = %q, want the streak's and the press's", got)
		}
	})
}

// A press whose compaction was heard starting says its outcome is unknown when the call then fails, not that it did
// not run.
func TestCompactPress_AStartedCompactionWhoseCallFailsIsUnknown(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		// The start is heard during the call, which then fails, as a call past its budget does. The hook runs the start
		// through the translator on the call's own goroutine, so it is attributed before the call returns.
		var heard atomic.Bool
		br.mu.Lock()
		br.onCallFails = func(method string, _ map[string]any) (json.RawMessage, []*marotte.RPCResponse, bool, error) {
			if method != marotte.MethodSessionCompact {
				return nil, nil, false, nil
			}
			h.translateACPEvent("c1", h.originOf("c1"), compactionMsg("cmp-p", "in_progress", ""))
			if lc, ok := h.coord.turns.lookup("c1"); ok {
				lc.mu.Lock()
				heard.Store(lc.compactPress != nil && lc.compactPress.id == "cmp-p")
				lc.mu.Unlock()
			}
			return nil, nil, false, errors.New("the call outlived its budget")
		}
		br.mu.Unlock()

		answeredWithin2s(t, pressCompact(t, h))
		waitFor(t, func() bool { _, ok := compactionEntryOf(h, "c1"); return !ok })
		if !heard.Load() {
			t.Fatal("the press did not name the compaction its own before its call failed")
		}
		waitFor(t, func() bool { return !compactingShown(t, cs) })

		want := "The compaction's outcome is unknown: kiro-cli did not say how it ended."
		if got := compactionToasts(t, h); !slices.Equal(got, []string{want}) {
			t.Errorf("toasts = %q, want only the unknown-outcome notice", got)
		}
	})
}

// A press whose terminal update never came says its outcome is unknown, not that it did not start, leaves no
// Compacting mark once its call ended, and the next press runs.
func TestCompactPress_ALostTerminalClearsTheMark(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")

		pressHearing(t, h, cs, br, `{"success":false}`, compactionMsg("cmp-p", "in_progress", ""))

		want := "The compaction's outcome is unknown: kiro-cli did not say how it ended."
		if got := compactionToasts(t, h); !slices.Equal(got, []string{want}) {
			t.Errorf("toasts = %q, want only the unknown-outcome notice", got)
		}
		if rec := answeredWithin2s(t, pressCompact(t, h)); rec.Code != http.StatusOK {
			t.Errorf("second press = %d %s, want 200: the lost terminal left the chat compacting", rec.Code, rec.Body.String())
		}
		waitForCalls(t, br, marotte.MethodSessionCompact, 2)
	})
}

// kiro-cli's own in-turn summary shows in the header between its in_progress update and its outcome, and a turn
// that closes with no outcome leaves no mark behind.
func TestCompaction_KiroCLIsInTurnSummaryShowsWhileItRuns(t *testing.T) {
	t.Parallel()
	t.Run("running then landed", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
			send(t, h, newTurnStartMsg(), compactionMsg("cmp-y", "in_progress", ""))
			waitFor(t, func() bool { return compactingShown(t, cs) })

			send(t, h, compactionMsg("cmp-y", "completed", "the summary"))
			waitFor(t, func() bool { return !compactingShown(t, cs) })
			send(t, h, newTurnEndMsg("end_turn"))
		})
	})
	t.Run("running then the turn closes", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
			send(t, h, newTurnStartMsg(), compactionMsg("cmp-y", "in_progress", ""))
			waitFor(t, func() bool { return compactingShown(t, cs) })

			send(t, h, newTurnEndMsg("end_turn"))
			waitFor(t, func() bool { return !compactingShown(t, cs) })
		})
	})
}

// A press while kiro-cli's own in-turn summary runs waits for that turn on the list, since KAS answers one with
// {success: false} before its summary lands, and runs once the turn ended. The header keeps the summary's mark until
// its outcome.
func TestCompactPress_DuringKiroCLIsSummaryQueuesBehindTheTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		send(t, h, newTurnStartMsg(), compactionMsg("cmp-y", "in_progress", ""))
		waitFor(t, func() bool { return compactingShown(t, cs) })

		pressQueued(t, h)
		staysFalse(t, 200*time.Millisecond, func() bool { return br.callCount(marotte.MethodSessionCompact) != 0 || !compactingShown(t, cs) },
			"the press sent a call during the turn or cleared the summary's mark")

		send(t, h, compactionMsg("cmp-y", "completed", "the summary"))
		waitFor(t, func() bool { return !compactingShown(t, cs) })
		send(t, h, newTurnEndMsg("end_turn"), newActivityMsg(false))
		waitForCall(t, br, marotte.MethodSessionCompact)
	})
}

// A summary that keeps failing across wake turns is shown once, and a press refused after that streak still tells
// the reader its own outcome.
func TestCompaction_AFailingStreakShowsOnceAndAPressStillToasts(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		failedTurn := func(id string) []*marotte.RPCResponse {
			return []*marotte.RPCResponse{
				newTurnStartMsg(), compactionMsg(id, "in_progress", ""), compactionMsg(id, "failed", ""), newTurnEndMsg("end_turn"),
			}
		}
		send(t, h, failedTurn("cmp-1")...)
		waitFor(t, func() bool { return len(compactionToasts(t, h)) == 1 })
		send(t, h, failedTurn("cmp-2")...)

		pressHearing(t, h, cs, br, `{"success":false}`)

		want := []string{"compaction failed", startRefusedText}
		if got := compactionToasts(t, h); !slices.Equal(got, want) {
			t.Errorf("toasts = %q, want %q", got, want)
		}
		if got := failedRows(t, cs, "c1"); len(got) != 1 {
			t.Errorf("compaction_failed rows = %q, want the streak's one", got)
		}
	})
}

// Deleting a chat ends its summary-failure streak, so the process keeps no state for a chat that is gone. The test
// store keeps the record the delete's membership step would have erased, so a later failure shows what was kept.
func TestCompaction_DeletingAChatEndsItsFailingStreak(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
		send(t, h, newTurnStartMsg(), compactionMsg("cmp-1", "failed", ""), newTurnEndMsg("end_turn"))
		waitFor(t, func() bool { return len(failedRows(t, cs, "c1")) == 1 })

		h.DeleteChatStateByChain(t.Context(), "c1", nil, command.RunStopChatDeleted)
		failure := json.RawMessage(`{"sessionUpdate":"compaction_update","compactionId":"cmp-2","status":"failed"}`)
		h.translator.HandleCompactionUpdate(t.Context(), "c1", failure, translate.FrameAttribution{})

		if got := failedRows(t, cs, "c1"); len(got) != 2 {
			t.Errorf("compaction_failed rows = %q, want 2: the deleted chat's streak was kept", got)
		}
	})
}

// A summary mark whose header write was lost still ends with its turn: the press after it is accepted, not refused
// for a compaction nothing on screen shows.
func TestCompaction_ALostRunningMarkStillEndsWithItsTurn(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, tails := idleAfterFirstTurn(t, "/tmp/work")
		send(t, h, newTurnStartMsg())
		fault := errors.New("disk full")
		cs.mutateFault.Store(&fault)
		send(t, h, compactionMsg("cmp-y", "in_progress", ""))
		cs.mutateFault.Store(nil)
		if compactingShown(t, cs) {
			t.Fatal("Setup: the running mark was written despite the fault")
		}

		send(t, h, newTurnEndMsg("end_turn"))
		waitFor(t, func() bool { return tails.Load() == 2 })
		if rec := answeredWithin2s(t, pressCompact(t, h)); rec.Code != http.StatusOK {
			t.Errorf("press = %d %s, want 200 once the summary's turn closed", rec.Code, rec.Body.String())
		}
		waitForCall(t, br, marotte.MethodSessionCompact)
	})
}

// The press's own compaction landing before its call answered keeps the header's mark until the call ended, since
// KAS sends its terminal update before the reply.
func TestCompactPress_TheMarkHoldsUntilTheCallEnds(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
		release := holdCall(t, br, marotte.MethodSessionCompact)
		answeredWithin2s(t, pressCompact(t, h))
		waitForCall(t, br, marotte.MethodSessionCompact)
		// send translates each frame on this goroutine, so the outcome's mark write is done when it returns.
		send(t, h, compactionMsg("cmp-p", "in_progress", ""), compactionMsg("cmp-p", "completed", "the summary"))

		if !compactingShown(t, cs) {
			t.Error("the compaction's outcome cleared the mark of the press still running")
		}
		release()
		waitFor(t, func() bool { return !compactingShown(t, cs) })
	})
}

// A forwarded sub-agent start (kirodotdev/Kiro#11899), an in_progress nothing ends, arriving while the chat's own
// compaction runs, does not keep the header on Compacting past that compaction's outcome.
func TestCompaction_AStrayStartDoesNotHoldTheMarkPastItsCompaction(t *testing.T) {
	t.Parallel()
	synctest.Test(t, func(t *testing.T) {
		h, cs, _, _ := idleAfterFirstTurn(t, "/tmp/work")
		send(t, h, newTurnStartMsg(), compactionMsg("cmp-y", "in_progress", ""))
		waitFor(t, func() bool { return compactingShown(t, cs) })

		send(t, h, compactionMsg("cmp-x", "in_progress", ""), compactionMsg("cmp-y", "completed", "the summary"))

		waitFor(t, func() bool { return !compactingShown(t, cs) })
		send(t, h, newTurnEndMsg("end_turn"))
	})
}

// A sub-agent session's compaction is the child's: it lands nothing in the chat and leaves its header alone.
func TestCompaction_ASubagentsCompactionIsNotTheChats(t *testing.T) {
	t.Parallel()
	h, cs, _, _ := childRunning(t)
	for _, status := range []string{"in_progress", "completed"} {
		update := map[string]any{"sessionUpdate": "compaction_update", "compactionId": "cmp-c", "status": status}
		if status == "completed" {
			update["summary"] = []map[string]any{{"type": "text", "text": "the child's summary"}}
		}
		h.translateACPEvent("c1", h.originOf("c1"), childUpdateOf(t, recChildB, update))
	}

	if got := entriesOfKind(t, logOf(t, cs, "c1"), marotte.EntryKindCompaction); len(got) != 0 {
		t.Errorf("the chat holds %d compaction entries, want none from a sub-agent", len(got))
	}
	if compactingShown(t, cs) {
		t.Error("a sub-agent's compaction marked the chat compacting")
	}
}

// marotte starts no compaction of its own: neither a turn end over the stored reading nor an in-turn reading at
// 96%, from a response that called a tool, calls _kiro/session/compact or stops the turn. kiro-cli compacts inside
// the turn at its own threshold.
func TestCompaction_MarotteStartsNone(t *testing.T) {
	t.Parallel()
	t.Run("turn ends over a full stored reading", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
			storeReading(t, cs, 99)

			runPrompt(t, h, cs, "c1", "m-2")
			runPrompt(t, h, cs, "c1", "m-3")

			staysFalse(t, 200*time.Millisecond, func() bool { return br.callCount(marotte.MethodSessionCompact) != 0 },
				"a turn end started a compaction")
		})
	})
	t.Run("in-turn readings past the point", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, cs, br, _ := idleAfterFirstTurn(t, "/tmp/work")
			open := promptGates(t, br)
			before := br.callCount(marotte.MethodPrompt)
			if code := postPrompt(t, h, "a"); code != http.StatusOK {
				t.Fatalf("prompt = %d, want 200", code)
			}
			awaitCalls(t, br, marotte.MethodPrompt, before+1, "the prompt never went out")

			br.deliver(agentToolCallMsg())
			br.deliver(modelReadingMsg(91))
			br.deliver(agentToolCallMsg())
			br.deliver(modelReadingMsg(96))
			waitFor(t, func() bool {
				c, _, _ := cs.Lookup(context.Background(), "c1")
				return c != nil && c.Usage.ContextPct != nil && *c.Usage.ContextPct == 96
			})
			open(0)
			waitFor(t, func() bool { return !h.coord.turns.live("c1") && !listLive(h, "c1") })

			if got := br.callCount(marotte.MethodSessionCompact); got != 0 {
				t.Errorf("compact calls = %d, want none", got)
			}
			if slices.Contains(br.callLog(), marotte.MethodCancel) {
				t.Error("marotte cancelled the turn to compact it")
			}
			closes := closesOf(t, logOf(t, cs, "c1"))
			if last := closes[len(closes)-1]; last.Outcome != marotte.TurnOutcomeCompleted {
				t.Errorf("the turn closed %q, want completed", last.Outcome)
			}
		})
	})
}

// A press on a chat with no live session compacts nothing.
func TestCompactRequest_NoSessionCompactsNothing(t *testing.T) {
	t.Parallel()
	h, _, _ := newTestHub(t)
	if out, err := h.RequestCompact(t.Context(), "c-none", ""); err != nil || out != command.CompactNoSession {
		t.Errorf("press with no session = (%v, %v), want no session", out, err)
	}
}
