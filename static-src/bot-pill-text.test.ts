// The Bot pill's words: the state in precedence, the next rule and its
// countdown, and an accessible name that says what a press opens.
import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { botPillText } from "./bot-pill-text.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import type { BotSummary } from "./wire/types.gen.js";

const MIN = 60_000;
// Wednesday 18 November 2026, noon, local.
const NOW = new Date(2026, 10, 18, 12, 0).getTime();

const bot = (over: Partial<BotSummary> = {}): BotSummary => ({
  state: "active",
  idle_minutes: 0,
  rules: 1,
  rules_version: 1,
  spec_version: 0,
  ...over,
});

const pill = (b: BotSummary, working = false, now = NOW) => {
  const p = botPillText(b, working, now);
  return p === null ? null : { ...p, text: p.text.replace(/\s/g, " ") };
};

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
});
afterEach(restoreBrowserLanguages);

describe("the state, in precedence", () => {
  it("draws nothing on a draft, whose setup is the view", () => {
    expect(botPillText(bot({ state: "draft" }), false, NOW)).toBeNull();
  });

  it("reads Paused over everything else", () => {
    expect(
      pill(bot({ state: "paused", attention: "rule_failed", next_at: NOW + 30 * MIN })),
    ).toEqual({
      text: "Paused",
      phoneText: "Paused",
      name: "Bot setup. Bot paused",
      tooltip: "Bot paused",
      warn: false,
    });
  });

  it("reads an amber Rule failed over the next time", () => {
    expect(
      pill(bot({ attention: "rule_failed", next_at: NOW + 30 * MIN, next_rule: "R" })),
    ).toEqual({
      text: "Rule failed",
      phoneText: "Rule failed",
      name: "Bot setup. A rule could not deliver its prompt. Open to see which.",
      tooltip: "A rule could not deliver its prompt. Open to see which.",
      warn: true,
    });
  });

  it("reads No rules when no rule is on", () => {
    expect(pill(bot({ rules: 0 }))).toEqual({
      text: "No rules",
      phoneText: "No rules",
      name: "Bot setup. No rule is on",
      tooltip: "No rule is on",
      warn: false,
    });
  });

  it("reads Due once the time it reads has come", () => {
    expect(pill(bot({ next_at: NOW - MIN, next_rule: "Check in on the goal" }))).toMatchObject({
      text: "Due",
      phoneText: "Due",
      name: "Bot setup. A rule is due now",
    });
  });

  it("reads Due at the very minute the time comes", () => {
    expect(pill(bot({ next_at: NOW, next_rule: "Check in on the goal" }))?.text).toBe("Due");
  });

  it("counts the rules when none is on a schedule", () => {
    expect(pill(bot({ rules: 3 }))).toMatchObject({
      text: "3 rules",
      name: "Bot setup. 3 rules on, none on a schedule",
    });
    expect(pill(bot({ rules: 1 }))).toMatchObject({
      text: "1 rule",
      name: "Bot setup. 1 rule on, none on a schedule",
    });
  });
});

describe("the next time", () => {
  it("reads the rule and its countdown, the rule dropped on a phone", () => {
    expect(pill(bot({ next_at: NOW + 120 * MIN, next_rule: "Weekly fallback" }))).toEqual({
      text: "Weekly fallback in 2 h",
      phoneText: "in 2 h",
      name: "Bot setup. Next: Weekly fallback, in 2 hours",
      tooltip: "Next: Weekly fallback, in 2 hours",
      warn: false,
    });
  });

  it("rounds whole minutes up, in hours and minutes under a day", () => {
    expect(pill(bot({ next_at: NOW + 124 * MIN + 1, next_rule: "R" }))).toMatchObject({
      text: "R in 2 h 5 min",
      name: "Bot setup. Next: R, in 2 hours 5 minutes",
    });
    expect(pill(bot({ next_at: NOW + 44 * MIN + 1, next_rule: "R" }))).toMatchObject({
      text: "R in 45 min",
      name: "Bot setup. Next: R, in 45 minutes",
    });
    expect(pill(bot({ next_at: NOW + 61 * MIN, next_rule: "R" }))).toMatchObject({
      name: "Bot setup. Next: R, in 1 hour 1 minute",
    });
  });

  it("reads the weekday and time past a day", () => {
    expect(
      pill(bot({ next_at: new Date(2026, 10, 23, 14, 0).getTime(), next_rule: "R" })),
    ).toMatchObject({
      text: "R Mon 14:00",
      phoneText: "Mon 14:00",
      name: "Bot setup. Next: R, Mon 14:00",
    });
  });

  it("cuts a long rule name at 16 characters on a desktop", () => {
    expect(pill(bot({ next_at: NOW + 120 * MIN, next_rule: "Check in on the goal" }))?.text).toBe(
      "Check in on the… in 2 h",
    );
  });

  it("never cuts a rule name inside a flag", () => {
    const flag = "\u{1F1EB}\u{1F1F7}";
    expect(
      pill(bot({ next_at: NOW + 120 * MIN, next_rule: `Check in on the${flag} goal` }))?.text,
    ).toBe(`Check in on the${flag}… in 2 h`);
  });
});

describe("while the Bot works", () => {
  it("reads After this turn for an idle trigger whose time has already passed, never Due", () => {
    const b = bot({
      next_at: NOW - 10 * MIN,
      idle_minutes: 120,
      idle_rule: "Check in on the goal",
    });
    expect(pill(b, true)).toEqual({
      text: "After this turn",
      phoneText: "After this turn",
      name: "Bot setup. Next: Check in on the goal, counted from the end of this turn",
      tooltip: "Next: Check in on the goal, counted from the end of this turn",
      warn: false,
    });
  });

  it("reads Due once the turn has ended and the interval has passed", () => {
    const b = bot({
      next_at: NOW - 10 * MIN,
      idle_minutes: 120,
      idle_rule: "Check in on the goal",
    });
    expect(pill(b, false)?.text).toBe("Due");
  });

  it("reads a timed rule due before the idle one could come up", () => {
    const b = bot({
      next_at: NOW - 10 * MIN,
      idle_minutes: 120,
      idle_rule: "Check in on the goal",
      next_timed_at: NOW + 60 * MIN,
      next_timed_rule: "Morning",
    });
    expect(pill(b, true)).toMatchObject({ text: "Morning in 1 h", phoneText: "in 1 h" });
  });

  it("reads After this turn when the timed rule is due after the idle interval", () => {
    const b = bot({
      next_at: NOW - 10 * MIN,
      idle_minutes: 120,
      idle_rule: "Check in on the goal",
      next_timed_at: NOW + 180 * MIN,
      next_timed_rule: "Morning",
    });
    expect(pill(b, true)?.text).toBe("After this turn");
  });
});
