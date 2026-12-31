package ruleengine

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
	"github.com/cplieger/marotte/internal/testsupport"
)

// fakeSites stands in for the looks at git sites. Each look answers the next of prs as opened since the last one, and
// its note is the number of the look.
type fakeSites struct {
	// fail answers a look, "" none.
	fail string
	// anew makes the next look one that starts anew.
	anew string
	// held keeps a look waiting until it is closed, nil keeps none.
	held chan struct{}
	at   []time.Time
	last []string
	prs  []int
	mu   sync.Mutex
	// under and most are the looks under way, now and at most.
	under, most int
}

func (s *fakeSites) look(ctx context.Context, spec *rule.Spec, t *rule.Trigger, last json.RawMessage, now time.Time) (rule.Found, error) {
	s.mu.Lock()
	s.at, s.last = append(s.at, now), append(s.last, string(last))
	s.under++
	s.most = max(s.most, s.under)
	held := s.held
	s.mu.Unlock()
	if held != nil {
		select {
		case <-held:
		case <-ctx.Done():
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.under--
	if err := ctx.Err(); err != nil {
		return rule.Found{}, err
	}
	if s.fail != "" {
		return rule.Found{}, errors.New(s.fail)
	}
	f := rule.Found{Note: json.RawMessage(strconv.Itoa(len(s.at))), Anew: s.anew}
	s.anew = ""
	if last == nil {
		return f, nil
	}
	for _, n := range s.prs {
		f.Events = append(f.Events, rule.ItemEvent(*spec, *t, "github", &rule.GitItem{RepoID: 1, Repo: "octocat/hello", Number: n}, now))
	}
	s.prs = nil
	return f, nil
}

func (s *fakeSites) set(f func(s *fakeSites)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *fakeSites) opened(n ...int) { s.set(func(s *fakeSites) { s.prs = append(s.prs, n...) }) }

// since is each look's time after t0, in seconds.
func (s *fakeSites) since(t0 time.Time) []int {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]int, len(s.at))
	for i, at := range s.at {
		out[i] = int(at.Sub(t0).Seconds())
	}
	return out
}

func prT(id string) rule.Trigger {
	return rule.Trigger{
		ID: id, Kind: rule.KindPROpened, Limits: &rule.TriggerLimits{MaxPerHour: 60, HoldCap: 10},
		Git: &rule.GitTrigger{Connection: hubID, Repo: "octocat/hello", Authors: []string{"octocat"}, Minutes: 5},
	}
}

// newLookHarness runs one Bot whose rule r1 looks for pull requests every five minutes, past its first look.
func newLookHarness(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	h.signIns()
	h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, prT("t1")), h.at(0)))
	h.start()
	h.wantSent("the first look", 0)
	return h
}

// version is the version of chatID's rules, which an open page reads its setup again for.
func (h *harness) version(chatID marotte.ChatID) int {
	h.t.Helper()
	c, _, err := h.store.Lookup(h.t.Context(), chatID)
	if err != nil {
		h.t.Fatal(err)
	}
	return c.Bot.RulesVersion
}

func prNumbers(t *testing.T, got []sent) []float64 {
	t.Helper()
	out := make([]float64, len(got))
	for i := range got {
		out[i], _ = eventBlock(t, got[i].text)["pr_number"].(float64)
	}
	return out
}

func TestEngine_ALookWakesTheBotOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLookHarness(t)
		h.sites.opened(7)
		h.advance(4 * time.Minute)
		h.wantSent("before the next look", 0)
		h.advance(time.Minute)
		got := h.wantSent("at the look", 1)
		if n := prNumbers(t, got); n[0] != 7 {
			t.Errorf("pull request %v, want 7", n[0])
		}
		h.endTurn("b1")
		h.advance(5 * time.Minute)
		h.wantSent("after the look that follows", 1)
		if want := []int{0, 300, 600}; !slices.Equal(h.sites.since(h.t0), want) {
			t.Errorf("looks after %v seconds, want %v", h.sites.since(h.t0), want)
		}
		if note := string(h.rule("b1", "r1").Status.Triggers["t1"].Cursor); note != "3" {
			t.Errorf("note %q, want the last look's", note)
		}

		h.sites.opened(8)
		h.restart()
		got = h.wantSent("after a restart", 1)
		if n := prNumbers(t, got); n[0] != 8 || h.sites.last[3] != "3" {
			t.Errorf("pull request %v by a look with note %q, want 8 and the stored note", n[0], h.sites.last[3])
		}
	})
}

func TestEngine_ALookOfAnEarlierLifeIsDropped(t *testing.T) {
	edits := map[string]func(c *marotte.Chat, now time.Time){
		"armed again": func(c *marotte.Chat, now time.Time) {
			c.Bot.Rules[0].Status.Triggers["t1"] = rule.TriggerState{ArmedAt: now.UnixMilli()}
		},
		"paused": func(c *marotte.Chat, _ time.Time) {
			c.Bot.Paused = true
			c.Bot.Rules[0].Status.Triggers["t1"] = rule.TriggerState{}
		},
		"the rule is gone": func(c *marotte.Chat, _ time.Time) {
			c.Bot.Rules = []rule.Rule{armedRule("r2", specOf("Other", nil, everyT("t1", 600, rule.AnchorLast)), c.Bot.StartedAt)}
		},
	}
	for name, edit := range edits {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				h := newLookHarness(t)
				held := make(chan struct{})
				h.sites.set(func(s *fakeSites) { s.held, s.prs = held, []int{7} })
				h.advance(5 * time.Minute)
				h.mutate("b1", func(c *marotte.Chat) { edit(c, time.Now()) })
				h.eng.Reindex("b1")
				synctest.Wait()
				h.sites.set(func(s *fakeSites) { s.held = nil })
				close(held)
				h.advance(20 * time.Minute)
				h.wantSent("what the look under way brought", 0)
			})
		})
	}
}

func TestEngine_ATriggerArmedAgainWhileItsLookIsWritten(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		var again atomic.Bool
		h.fs.beforeMutate = func() {
			if again.CompareAndSwap(true, false) {
				h.mutate("b1", func(c *marotte.Chat) {
					c.Bot.Rules[0].Status.Triggers["t1"] = rule.TriggerState{ArmedAt: time.Now().UnixMilli()}
				})
			}
		}
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, prT("t1")), h.at(0)))
		h.start()
		h.sites.opened(7)
		again.Store(true)
		h.advance(5 * time.Minute)
		h.wantSent("what the look for its last life brought", 0)
		if note := string(h.rule("b1", "r1").Status.Triggers["t1"].Cursor); note != "3" {
			t.Errorf("note %q, want the one of a new first look", note)
		}
	})
}

const looksFailingSeries = "marotte_rule_looks_failing"

func TestEngine_ALookThatFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLookHarness(t)
		h.sites.set(func(s *fakeSites) { s.fail, s.prs = "the site is away", []int{7} })
		version := func() int { return h.version("b1") }
		quiet := version()
		h.advance(5 * time.Minute)
		if got, n := h.eng.Status("b1").Looks, h.logs.lines(slog.LevelWarn, looksFail); len(got) != 0 || n != 0 || version() != quiet {
			t.Errorf("problems %+v and %d warnings after one failure, want none: it is tried again soon", got, n)
		}
		h.advance(time.Minute)
		since := h.t0.Add(5 * time.Minute)
		if got := h.eng.Status("b1").Looks; len(got) != 1 || got[0].Rule != "r1" || got[0].Trigger != "t1" ||
			got[0].Reason != "the site is away" || !got[0].Since.Equal(since) {
			t.Errorf("problems %+v, want r1's t1 since %v", got, since)
		}
		if version() != quiet+1 {
			t.Errorf("the rules' version moved from %d to %d, want by one: an open page reads the setup again", quiet, version())
		}
		h.advance(10 * time.Minute)
		if version() != quiet+1 {
			t.Errorf("the rules' version moved again while the looks go on failing")
		}
		if want := []int{0, 300, 360, 660, 960}; !slices.Equal(h.sites.since(h.t0), want) {
			t.Errorf("looks after %v seconds, want %v", h.sites.since(h.t0), want)
		}
		if n := h.logs.lines(slog.LevelWarn, looksFail); n != 1 {
			t.Errorf("%d warnings after four failures, want 1", n)
		}
		if got := testsupport.MetricValue(t, looksFailingSeries); got != 1 {
			t.Errorf("%s = %v while the site is away, want 1", looksFailingSeries, got)
		}
		if got := h.eng.Status("b1").Looks; len(got) != 1 || !got[0].Since.Equal(since) {
			t.Errorf("problems %+v, want one since the first failure", got)
		}
		h.sites.set(func(s *fakeSites) { s.fail = "" })
		h.advance(5 * time.Minute)
		if n := prNumbers(t, h.wantSent("once it works again", 1)); n[0] != 7 {
			t.Errorf("pull request %v, want 7", n[0])
		}
		if got := h.eng.Status("b1").Looks; len(got) != 0 {
			t.Errorf("problems %+v, want none", got)
		}
		if n := h.logs.lines(slog.LevelInfo, looksWork); n != 1 {
			t.Errorf("%d lines that they work again, want 1", n)
		}
		if got := testsupport.MetricValue(t, looksFailingSeries); got != 0 {
			t.Errorf("%s = %v once the site is back, want 0", looksFailingSeries, got)
		}
	})
}

func TestEngine_ALookThatStartsAnewSaysSoOnTheCard(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLookHarness(t)
		h.sites.set(func(s *fakeSites) { s.anew = "too much happened" })
		h.advance(5 * time.Minute)
		f := h.rule("b1", "r1").Status.LastFailure
		if f == nil || f.Reason != "too much happened" || f.Summary != "a pull request opens in octocat/hello" {
			t.Fatalf("last failure %+v, want the look's reason under the trigger's sentence", f)
		}
		h.sites.opened(7)
		h.advance(5 * time.Minute)
		h.wantSent("the look after it", 1)
	})
}

func TestEngine_ASlowSiteHoldsUpNoOtherRule(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.sites.held = make(chan struct{})
		h.seedBot("b1",
			armedRule("r1", specOf("Tidy", nil, prT("t1")), h.at(0)),
			armedRule("r2", specOf("Hourly", nil, everyT("t2", 60, rule.AnchorLast)), h.at(0)))
		var many []rule.Rule
		for i := range 8 {
			many = append(many, armedRule("r"+strconv.Itoa(i), specOf("R", nil, prT("t1")), h.at(0)))
		}
		h.seedBot("b2", many...)
		h.start()
		h.advance(time.Hour)
		h.wantSent("the rule beside it", 1)
		if h.sites.most != looksAtOnce {
			t.Errorf("%d looks at once, want %d", h.sites.most, looksAtOnce)
		}
		if got := h.eng.Status("b1").Looks; len(got) != 1 || got[0].Reason != context.DeadlineExceeded.Error() {
			t.Errorf("problems %+v, want the look the site never answered", got)
		}
		// stop, at the end of the test, returns although looks are under way.
	})
}

func TestEngine_ACardThatCouldNotBeToldIsToldLater(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLookHarness(t)
		h.sites.set(func(s *fakeSites) { s.fail = "the site is away" })
		h.advance(5 * time.Minute)
		was := h.version("b1")
		h.fs.failing.Store(true)
		h.advance(2 * time.Minute)
		h.fs.failing.Store(false)
		h.advance(2 * time.Minute)
		if got := h.version("b1"); got != was+1 {
			t.Errorf("the rules' version moved from %d to %d, want by one once the record can be written", was, got)
		}
	})
}

// The next look was reckoned on the old clock, which is three hours ahead.
func TestEngine_AClockSetBackMakesEachLookDue(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLookHarness(t)
		h.stop()
		// The bubble's clock only goes forward, so the passes take their now from the test.
		h.eng.looks["b1"][lookKey{"r1", "t1"}].next = h.t0.Add(3*time.Hour + 5*time.Minute)
		h.eng.pass(t.Context(), h.t0.Add(3*time.Hour))
		h.eng.pass(t.Context(), h.t0.Add(time.Second))
		synctest.Wait()
		if got := h.sites.since(h.t0); len(got) != 2 {
			t.Errorf("looks after %v seconds, want a second one on the clock that was set back", got)
		}
	})
}

func TestEngine_AFoundEventOutlivesAWriteFault(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLookHarness(t)
		h.sites.opened(7)
		h.fs.failsAfterApply.Store(true)
		h.advance(7 * time.Minute)
		h.wantSent("while the record cannot be written", 0)
		h.fs.failsAfterApply.Store(false)
		h.advance(2 * time.Minute)
		h.wantSent("once it can", 1)
		h.endTurn("b1")
		h.advance(10 * time.Minute)
		h.wantSent("and not again", 1)
	})
}

func TestEngine_APullRequestWaitsWhileEveryTurnFails(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newLookHarness(t)
		h.blocked.Store(true)
		h.sites.opened(7)
		h.advance(30 * time.Minute)
		h.wantSent("while every turn fails", 0)
		h.blocked.Store(false)
		h.advance(2 * time.Minute)
		h.wantSent("afterwards", 1)
	})
}
