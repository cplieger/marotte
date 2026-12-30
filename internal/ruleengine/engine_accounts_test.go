package ruleengine

import (
	"slices"
	"strconv"
	"testing"
	"testing/synctest"
	"time"

	"github.com/cplieger/marotte/internal/marotte"
	"github.com/cplieger/marotte/internal/rule"
)

const (
	hubID = "github:github.com"
	teaID = "gitea:git.example.com:3000"
)

// accountsWith are the two accounts, with those named having to sign in again.
func accountsWith(again ...string) []rule.Account {
	return []rule.Account{
		{ID: teaID, Forge: "gitea", Login: "ada", SignInAgain: slices.Contains(again, teaID)},
		{ID: hubID, Forge: "github", Login: "octocat", SignInAgain: slices.Contains(again, hubID)},
	}
}

func (h *harness) signIns(again ...string) {
	a := accountsWith(again...)
	h.accounts.Store(&a)
}

func reconnectT(id, connection string, holdCap int) rule.Trigger {
	return rule.Trigger{
		ID: id, Kind: rule.KindForgeReconnect, Git: &rule.GitTrigger{Connection: connection},
		Limits: &rule.TriggerLimits{MaxPerHour: 60, HoldCap: holdCap},
	}
}

func (h *harness) reconnectID(connection string, at time.Duration) string {
	return "reconnect:t1:" + connection + ":" + strconv.FormatInt(h.at(at), 10)
}

// newSignInHarness runs one Bot whose rule r1 watches connection, both accounts signed in, past its first look.
func newSignInHarness(t *testing.T, connection string) *harness {
	t.Helper()
	h := newHarness(t)
	h.signIns()
	h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, reconnectT("t1", connection, 10)), h.at(0)))
	h.start()
	h.wantSent("the first look", 0)
	return h
}

func TestEngine_AnAccountThatHasToSignInAgainWakesTheBotOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		h.advance(30 * time.Second)
		h.signIns(hubID)
		h.advance(time.Minute)
		got := h.wantSent("within a minute", 1)
		if id := eventIDOf(got[0]); id != h.reconnectID(hubID, time.Minute) {
			t.Errorf("event %q, want %q", id, h.reconnectID(hubID, time.Minute))
		}
		block := eventBlock(t, got[0].text)
		for field, want := range map[string]any{
			"trigger": "forge_reconnect", "trigger_name": "a git account has to sign in again",
			"forge": "github", "connection": hubID, "account": "octocat",
		} {
			if block[field] != want {
				t.Errorf("%s = %v, want %v", field, block[field], want)
			}
		}

		h.endTurn("b1")
		h.advance(10 * time.Minute)
		h.wantSent("on the next passes", 1)
		h.restart()
		h.advance(10 * time.Minute)
		h.wantSent("after a restart", 0)
	})
}

func TestEngine_TheFirstLookFiresNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.signIns(hubID)
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, reconnectT("t1", "", 10)), h.at(0)))
		h.start()
		h.advance(5 * time.Minute)
		h.wantSent("an account signed out before the rule was armed", 0)

		h.signIns(hubID, teaID)
		h.advance(time.Minute)
		if got := h.wantSent("the other account", 1); eventBlock(t, got[0].text)["connection"] != teaID {
			t.Errorf("sent %q, want the event of %s", got[0].text, teaID)
		}
		h.endTurn("b1")
		h.advance(2 * time.Minute)
		h.wantSent("the first account, out all the while", 1)
	})
}

func TestEngine_AnAccountSignedInAndOutAgainFiresAgain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		for n := 1; n <= 2; n++ {
			h.signIns(hubID)
			h.advance(time.Minute)
			h.wantSent("signed out", n)
			h.endTurn("b1")
			h.signIns()
			h.advance(2 * time.Minute)
			h.wantSent("signed in", n)
		}
	})
}

func TestEngine_AStopBetweenTheSignOutAndThePassLosesNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		h.stop()
		h.signIns(hubID)
		h.advance(time.Hour)
		h.restart()
		h.wantSent("on the next process's first pass", 1)
	})
}

// A write the disk refuses keeps the note it had, so the event comes with the write that lands, once.
func TestEngine_AFailedWriteRepeatsTheLookNotTheEvent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		h.fs.failsAfterApply.Store(true)
		h.signIns(hubID)
		h.advance(3 * time.Minute)
		h.wantSent("while writes fail", 0)
		h.fs.failsAfterApply.Store(false)
		h.advance(5 * time.Minute)
		h.wantSent("once they land", 1)
	})
}

// A resume arms every trigger afresh, as command's armBot does, so what happened during the pause is the new first look.
func TestEngine_ASignOutDuringAPauseFiresNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		h.mutate("b1", func(c *marotte.Chat) { c.Bot.Paused = true })
		h.eng.Reindex("b1")
		h.signIns(hubID)
		h.advance(5 * time.Minute)
		h.mutate("b1", func(c *marotte.Chat) {
			c.Bot.Paused = false
			c.Bot.Rules = []rule.Rule{armedRule("r1", c.Bot.Rules[0].Spec, time.Now().UnixMilli())}
		})
		h.eng.Reindex("b1")
		h.advance(5 * time.Minute)
		h.wantSent("after the resume", 0)
	})
}

func TestEngine_ARuleOnOneAccountIgnoresAnother(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, teaID)
		h.signIns(hubID)
		h.advance(5 * time.Minute)
		h.wantSent("the other account", 0)
		h.signIns(hubID, teaID)
		h.advance(time.Minute)
		got := h.wantSent("the watched account", 1)
		block := eventBlock(t, got[0].text)
		if block["connection"] != teaID || block["trigger_name"] != "the account at git.example.com:3000 has to sign in again" {
			t.Errorf("block %v, want the event of %s", block, teaID)
		}
	})
}

func TestEngine_UnreadAccountsChangeNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		h.signIns(hubID)
		h.advance(time.Minute)
		h.wantSent("signed out", 1)
		h.endTurn("b1")

		h.accounts.Store(nil)
		h.eng.Reindex("b1")
		h.advance(5 * time.Minute)
		if got := string(h.rule("b1", "r1").Status.Triggers["t1"].Cursor); got != `["`+hubID+`"]` {
			t.Errorf("note %s while the accounts cannot be read, want it kept", got)
		}
		h.signIns(hubID)
		h.advance(5 * time.Minute)
		h.wantSent("once they are read again", 1)
	})
}

// A rule armed while the accounts cannot be read has its first look as soon as they can, though none of them changed.
func TestEngine_ARuleArmedWhileTheAccountsCannotBeReadLooksOnceTheyCan(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		h.accounts.Store(nil)
		h.advance(time.Minute)
		h.seedBot("b2", armedRule("r2", specOf("Tidy", nil, reconnectT("t2", "", 10)), time.Now().UnixMilli()))
		h.eng.Reindex("b2")
		h.advance(time.Minute)
		h.signIns()
		h.advance(time.Minute)
		h.signIns(hubID)
		h.advance(time.Minute)
		var chats []marotte.ChatID
		for _, s := range h.wantSent("both Bots", 2) {
			chats = append(chats, s.chat)
		}
		if !slices.Equal(chats, []marotte.ChatID{"b1", "b2"}) {
			t.Errorf("woke %v, want b1 and b2", chats)
		}
	})
}

func TestEngine_SignOutsKeepTheTriggersHoldCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.signIns()
		h.seedBot("b1", armedRule("r1", specOf("Tidy", nil, reconnectT("t1", "", 1)), h.at(0)))
		h.turns.setLive("b1", true)
		h.start()
		h.signIns(teaID, hubID)
		h.advance(time.Minute)
		st := h.rule("b1", "r1").Status
		if got := eventIDs(st.Queue); !slices.Equal(got, []string{h.reconnectID(hubID, time.Minute)}) || st.Dropped != 1 {
			t.Errorf("queue %v dropped %d, want only the newer event and the older one counted", got, st.Dropped)
		}
	})
}

// While every prompt would fail, as at the usage limit, an account that has to sign in again is not skipped as a time is:
// the Bot wakes for it once a prompt can go.
func TestEngine_AnAccountIsToldAfterTheUsageLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newSignInHarness(t, "")
		h.blocked.Store(true)
		h.advance(time.Minute)
		h.signIns(hubID)
		h.advance(10 * time.Minute)
		h.wantSent("at the usage limit", 0)
		h.blocked.Store(false)
		h.advance(time.Minute + time.Second)
		h.wantSent("after it", 1)
	})
}

// Two triggers of one rule each judge the event with the part of the flow that is theirs: that one of them skips it says
// nothing about the other.
func TestEngine_TwoTriggersOfARuleJudgeAnAccountApart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		h := newHarness(t)
		h.signIns()
		by := func(id string, then rule.Cond) rule.Cond {
			return rule.Cond{Op: rule.OpAll, Children: []rule.Cond{
				{Leaf: &rule.Leaf{Kind: rule.LeafTriggeredBy, By: &rule.ByLeaf{Triggers: []string{id}}}}, then,
			}}
		}
		working := rule.Leaf{Kind: rule.LeafBotBusy}
		resting := rule.Leaf{Kind: rule.LeafBotBusy, Not: true}
		cond := &rule.Cond{Op: rule.OpAny, Children: []rule.Cond{by("t1", rule.Cond{Leaf: &working}), by("t2", rule.Cond{Leaf: &resting})}}
		h.seedBot("b1", armedRule("r1", specOf("Tidy", cond, reconnectT("t1", "", 10), reconnectT("t2", hubID, 10)), h.at(0)))
		h.start()
		h.signIns(hubID)
		h.advance(time.Minute + time.Second)
		h.wantSent("by the second trigger", 1)
	})
}

// The limit can begin while the event already waits for a turn to end, and a rule can be made while it holds. Neither
// loses the event, and a time that comes meanwhile is skipped as before.
func TestEngine_AnAccountOutlivesAUsageLimitThatBeginsLater(t *testing.T) {
	t.Run("behind a turn", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newSignInHarness(t, "")
			h.turns.setLive("b1", true)
			h.signIns(hubID)
			h.advance(2 * time.Minute)
			h.blocked.Store(true)
			h.endTurn("b1")
			h.advance(20 * time.Minute)
			h.wantSent("at the usage limit", 0)
			h.blocked.Store(false)
			h.advance(time.Minute + time.Second)
			h.wantSent("after it", 1)
		})
	})
	t.Run("a rule made at the limit", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h := newHarness(t)
			h.signIns()
			h.blocked.Store(true)
			h.seedBot("b1",
				armedRule("r1", specOf("Tidy", nil, reconnectT("t1", "", 10)), h.at(0)),
				armedRule("r2", specOf("Clock", nil, everyT("t2", 15, "")), h.at(0)))
			h.start()
			h.advance(time.Minute)
			h.signIns(hubID)
			h.advance(20 * time.Minute)
			h.wantSent("at the usage limit", 0)
			h.blocked.Store(false)
			h.advance(time.Minute + time.Second)
			if got := h.wantSent("after it", 1); eventIDOf(got[0]) == "" {
				t.Errorf("sent %+v, want the account's event", got)
			}
		})
	})
}
