import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { botRowMeta, botRowTooltip } from "./bot-row-meta.js";
import type { BotSummary } from "./wire/types.gen.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";

const MIN = 60_000;
// Monday 16 November 2026, 14:00:30 local.
const NOW = new Date(2026, 10, 16, 14, 0, 30).getTime();

const bot = (over: Partial<BotSummary> = {}): BotSummary => ({
  state: "active",
  idle_minutes: 0,
  rules: 1,
  rules_version: 1,
  spec_version: 0,
  ...over,
});

const text = (b: BotSummary, working = false, now = NOW): string =>
  botRowMeta(b, working, now).text;

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
});

afterEach(restoreBrowserLanguages);

describe("the Bot row's meta", () => {
  it("reads Draft for a draft, before every other fact", () => {
    expect(
      botRowMeta(
        bot({ state: "draft", attention: "rule_failed", next_at: NOW + 5 * MIN }),
        false,
        NOW,
      ),
    ).toEqual({ text: "Draft", warn: false });
  });

  it("reads Paused for a paused Bot, before a failed rule", () => {
    expect(botRowMeta(bot({ state: "paused", attention: "rule_failed" }), false, NOW)).toEqual({
      text: "Paused",
      warn: false,
    });
  });

  it("reads an amber Rule failed while a rule could not deliver, before the time", () => {
    expect(
      botRowMeta(bot({ attention: "rule_failed", next_at: NOW + 5 * MIN }), false, NOW),
    ).toEqual({ text: "Rule failed", warn: true });
  });

  it("reads no warning for any other attention word", () => {
    expect(botRowMeta(bot({ attention: "", next_at: NOW + 5 * MIN }), false, NOW)).toEqual({
      text: "in 5 min",
      warn: false,
    });
  });

  it("counts whole minutes rounded up inside the hour", () => {
    expect(text(bot({ next_at: NOW + 1 }))).toBe("in 1 min");
    expect(text(bot({ next_at: NOW + 4 * MIN + 1_000 }))).toBe("in 5 min");
    expect(text(bot({ next_at: NOW + 5 * MIN }))).toBe("in 5 min");
    expect(text(bot({ next_at: NOW + 59 * MIN }))).toBe("in 59 min");
    // 15:00:00 from 14:00:30 is 59 min 30 s away: inside the hour, rounded up.
    expect(text(bot({ next_at: new Date(2026, 10, 16, 15, 0).getTime() }))).toBe("in 60 min");
    expect(text(bot({ next_at: NOW + 60 * MIN - 1 }))).toBe("in 60 min");
  });

  it("reads the clock from the hour on, the same day", () => {
    // 15:00:30, exactly an hour on: the clock reads the due minute, as formatClock does everywhere.
    expect(text(bot({ next_at: NOW + 60 * MIN }))).toBe("15:00");
    expect(text(bot({ next_at: new Date(2026, 10, 16, 16, 30).getTime() }))).toBe("16:30");
    expect(text(bot({ next_at: new Date(2026, 10, 16, 23, 59).getTime() }))).toBe("23:59");
  });

  it("reads the weekday and the clock on another day of the coming week", () => {
    expect(text(bot({ next_at: new Date(2026, 10, 17, 9, 0).getTime() }))).toBe("Tue 09:00");
    expect(text(bot({ next_at: new Date(2026, 10, 22, 9, 0).getTime() }))).toBe("Sun 09:00");
    expect(text(bot({ next_at: new Date(2026, 10, 22, 23, 59).getTime() }))).toBe("Sun 23:59");
  });

  it("reads the date and the clock from the same weekday a week on", () => {
    expect(text(bot({ next_at: new Date(2026, 10, 23, 0, 0).getTime() }))).toBe("23 Nov, 00:00");
    expect(text(bot({ next_at: new Date(2026, 10, 23, 14, 0).getTime() }))).toBe("23 Nov, 14:00");
    expect(text(bot({ next_at: new Date(2026, 11, 11, 18, 0).getTime() }))).toBe("11 Dec, 18:00");
  });

  it("reads Due once next_at is at or before now", () => {
    expect(text(bot({ next_at: NOW }))).toBe("Due");
    expect(text(bot({ next_at: NOW - 3 * MIN }))).toBe("Due");
  });

  it("reads nothing with no time trigger", () => {
    expect(botRowMeta(bot({ rules: 3 }), false, NOW)).toEqual({ text: "", warn: false });
    expect(text(bot({ rules: 0 }))).toBe("");
  });

  describe("while the Bot works", () => {
    it("shows no time and no Due when its only time trigger is idle and next_at is past", () => {
      const idleOnly = bot({ next_at: NOW - 10 * MIN, idle_minutes: 30, idle_rule: "Check in" });
      expect(text(idleOnly, true)).toBe("");
    });

    it("shows Due for the same Bot once the turn has ended and the interval passed", () => {
      const idleOnly = bot({ next_at: NOW - 1, idle_minutes: 30, idle_rule: "Check in" });
      expect(text(idleOnly, false)).toBe("Due");
    });

    it("shows an at trigger due in 1 hour before an idle trigger of 120 minutes", () => {
      const both = bot({
        next_at: NOW - 5 * MIN,
        next_timed_at: NOW + 60 * MIN,
        next_timed_rule: "Weekly fallback",
        idle_minutes: 120,
        idle_rule: "Check in",
      });
      expect(text(both, true)).toBe("15:00");
    });

    it("shows no time when that at trigger is due in 3 hours", () => {
      const both = bot({
        next_at: NOW - 5 * MIN,
        next_timed_at: NOW + 180 * MIN,
        idle_minutes: 120,
        idle_rule: "Check in",
      });
      expect(text(both, true)).toBe("");
    });

    it("shows the timed trigger at exactly now plus the idle interval", () => {
      const edge = bot({ next_timed_at: NOW + 120 * MIN, idle_minutes: 120 });
      expect(text(edge, true)).toBe("16:00");
      expect(text({ ...edge, next_timed_at: NOW + 120 * MIN + 1 }, true)).toBe("");
    });

    it("shows the timed trigger however far off with no idle trigger", () => {
      const timedOnly = bot({ next_at: NOW + 180 * MIN, next_timed_at: NOW + 180 * MIN });
      expect(text(timedOnly, true)).toBe("17:00");
    });

    it("reads next_timed_at, never next_at", () => {
      const both = bot({ next_at: NOW + 2 * MIN, next_timed_at: NOW + 7 * MIN, idle_minutes: 0 });
      expect(text(both, true)).toBe("in 7 min");
    });

    it("shows Due once the timed trigger is at or before now", () => {
      expect(text(bot({ next_timed_at: NOW, idle_minutes: 30 }), true)).toBe("Due");
    });

    it("shows nothing with no timed trigger and no idle trigger", () => {
      expect(text(bot({ next_at: NOW + 5 * MIN }), true)).toBe("");
    });

    it("keeps Paused and Rule failed first", () => {
      expect(text(bot({ state: "paused", next_timed_at: NOW + MIN }), true)).toBe("Paused");
      expect(text(bot({ attention: "rule_failed", next_timed_at: NOW + MIN }), true)).toBe(
        "Rule failed",
      );
    });
  });
});

describe("the Bot row's tooltip", () => {
  it("names the row, the goal's first line, the next rule and its time, and how many rules are on", () => {
    const b = bot({
      goal: "Sort the inbox every morning.",
      next_at: new Date(2026, 10, 23, 14, 0).getTime(),
      next_rule: "Weekly fallback",
      rules: 3,
    });
    expect(botRowTooltip("Inbox triage", b, false, NOW)).toBe(
      "Inbox triage · Sort the inbox every morning. · Next: Weekly fallback, 23 Nov, 14:00 · 3 rules on",
    );
  });

  it("puts the goal after the name and before the failure", () => {
    const b = bot({ goal: "Watch releases.", attention: "rule_failed", next_at: NOW + 4 * MIN });
    expect(botRowTooltip("G", b, false, NOW)).toBe(
      "G · Watch releases. · A rule could not deliver its prompt · Next: in 4 min · 1 rule on",
    );
  });

  it("counts inside the hour and says Due as the meta does", () => {
    const soon = bot({ next_at: NOW + 4 * MIN, next_rule: "Check in" });
    expect(botRowTooltip("Gardener", soon, false, NOW)).toBe(
      "Gardener · Next: Check in, in 4 min · 1 rule on",
    );
    expect(botRowTooltip("Gardener", { ...soon, next_at: NOW }, false, NOW)).toBe(
      "Gardener · Next: Check in, due now · 1 rule on",
    );
  });

  it("names the timed rule while the Bot works", () => {
    const b = bot({
      next_at: NOW - MIN,
      next_rule: "Check in",
      next_timed_at: NOW + 30 * MIN,
      next_timed_rule: "Nightly",
      idle_minutes: 60,
      idle_rule: "Check in",
      rules: 2,
    });
    expect(botRowTooltip("G", b, true, NOW)).toBe("G · Next: Nightly, in 30 min · 2 rules on");
  });

  it("says the idle rule counts from the end of the turn while that is what comes next", () => {
    const b = bot({ next_at: NOW - MIN, idle_minutes: 30, idle_rule: "Check in" });
    expect(botRowTooltip("G", b, true, NOW)).toBe(
      "G · Next: Check in, counted from the end of this turn · 1 rule on",
    );
  });

  it("leaves the rule name out when the header has none", () => {
    expect(botRowTooltip("G", bot({ next_at: NOW + 4 * MIN }), false, NOW)).toBe(
      "G · Next: in 4 min · 1 rule on",
    );
  });

  it("states the draft, the pause and the failure in words", () => {
    expect(botRowTooltip("G", bot({ state: "draft", rules: 0 }), false, NOW)).toBe(
      "G · Draft, not started yet",
    );
    expect(botRowTooltip("G", bot({ state: "paused", rules: 2 }), false, NOW)).toBe("G · Paused");
    expect(botRowTooltip("G", bot({ attention: "rule_failed" }), false, NOW)).toBe(
      "G · A rule could not deliver its prompt · 1 rule on",
    );
  });

  it("says a paused or draft Bot's goal and state, and no rule count", () => {
    const goal = "Watch releases.";
    expect(botRowTooltip("G", bot({ goal, state: "paused", rules: 2 }), false, NOW)).toBe(
      "G · Watch releases. · Paused",
    );
    expect(botRowTooltip("G", bot({ goal, state: "draft", rules: 1 }), false, NOW)).toBe(
      "G · Watch releases. · Draft, not started yet",
    );
  });

  it("says when no rule is on, and no Next line with no time", () => {
    expect(botRowTooltip("G", bot({ rules: 0 }), false, NOW)).toBe("G · No rule is on");
    expect(botRowTooltip("G", bot({ rules: 3 }), false, NOW)).toBe("G · 3 rules on");
  });
});
