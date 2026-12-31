// A rule's summary line: prompt first, then the flow in the catalogue's
// phrases, which internal/rule's TestClientPhraseFixture pins to the server's own words; and the
// simple setup's wording of each starting point.
import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { ruleSummary, ruleSummaryParts, simpleSummary } from "./rule-summary.js";
import { leafPhrase, triggerPhrase } from "./rule-phrase.js";
import { CATALOG, LEAF_PHRASES, TRIGGER_PHRASES } from "./__test-helpers__/rule-phrases.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import { setClock } from "./locale-time.js";
import type { RuleCond, RuleLeaf, RuleSpec, RuleTrigger } from "./wire/types.gen.js";

const plain = (s: string): string => s.replace(/\s/g, " ");

const every2h: RuleTrigger = { every: { anchor: "last", minutes: 120 }, id: "T1", kind: "every" };
const weekdays9: RuleTrigger = {
  at: { days: "weekdays", time: "09:00", weekdays: [1, 2, 3, 4, 5] },
  id: "T2",
  kind: "at",
};
const notWorking: RuleCond = { leaf: { kind: "bot_busy", not: true } };
const waiting: RuleCond = { leaf: { kind: "bot_waiting" } };
const by = (...triggers: string[]): RuleCond => ({
  leaf: { by: { triggers }, kind: "triggered_by" },
});

function spec(prompt: string, triggers: RuleTrigger[], condition?: RuleCond): RuleSpec {
  return {
    ...(condition === undefined ? {} : { condition }),
    name: "r",
    prompt,
    triggers,
    enabled: true,
  };
}

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
});
afterEach(() => {
  setClock("auto");
  restoreBrowserLanguages();
});

describe("the server's phrases", () => {
  it.each(TRIGGER_PHRASES)("reads the trigger $name as the server does", ({ trigger, phrase }) => {
    expect(triggerPhrase(trigger, CATALOG)).toBe(phrase);
  });

  it.each(LEAF_PHRASES)("reads the state $name as the server does", ({ leaf, phrase }) => {
    expect(leafPhrase(leaf, CATALOG)).toBe(phrase);
  });
});

describe("a git trigger that is not filled in yet", () => {
  it("says … for what is missing", () => {
    const half = (kind: RuleTrigger["kind"]): RuleTrigger => ({
      git: { minutes: 5 },
      id: "t",
      kind,
    });
    expect(triggerPhrase(half("run_concluded"), CATALOG)).toBe("a workflow … in …");
    expect(triggerPhrase(half("pr_opened"), CATALOG)).toBe("a pull request opens in …");
    expect(triggerPhrase(half("pr_labeled"), CATALOG)).toBe("a pull request gets the label … in …");
    expect(triggerPhrase(half("release_published"), CATALOG)).toBe("a release comes out in …");
  });
});

describe("the Clock setting", () => {
  it("reads a time of day on a 24-hour clock under en-GB", () => {
    expect(triggerPhrase(weekdays9, CATALOG)).toBe("weekdays at 09:00");
  });

  it("reads it on a 12-hour clock under en-US", () => {
    setBrowserLanguages(["en-US"]);
    expect(plain(triggerPhrase(weekdays9, CATALOG))).toBe("weekdays at 9:00 AM");
  });

  it("follows a 24-hour Clock choice over a 12-hour language", () => {
    setBrowserLanguages(["en-US"]);
    setClock("h23");
    expect(triggerPhrase(weekdays9, CATALOG)).toBe("weekdays at 09:00");
  });

  it("follows a 12-hour Clock choice over a 24-hour language, in a state's window too", () => {
    setClock("h12");
    const window: RuleLeaf = {
      kind: "time_window",
      time: { from: "08:00", to: "20:00", weekdays: [1, 2, 3, 4, 5] },
    };
    // ICU keeps a 24-hour language's leading zero under a forced 12-hour cycle, as formatClock does.
    expect(plain(leafPhrase(window, CATALOG))).toMatch(
      /^the time is between 0?8:00 am and 0?8:00 pm on Mon to Fri$/,
    );
  });
});

describe("the summary line", () => {
  it("puts the prompt first, then the flow", () => {
    expect(ruleSummary(spec("Check the queue", [every2h]), CATALOG)).toBe(
      "Prompt: “Check the queue” · when every 2 h",
    );
  });

  it("reads the user's example shape: one event AND a state's negative", () => {
    expect(ruleSummary(spec("xyz", [weekdays9], notWorking), CATALOG)).toBe(
      "Prompt: “xyz” · when weekdays at 09:00 and this Bot is not working",
    );
  });

  it("joins an OR of events with or", () => {
    expect(ruleSummaryParts(spec("p", [every2h, weekdays9]), CATALOG).flow).toBe(
      "every 2 h or weekdays at 09:00",
    );
  });

  it("puts a nested group in parentheses", () => {
    const cond: RuleCond = {
      op: "all",
      children: [notWorking, { op: "any", children: [notWorking, waiting] }],
    };
    expect(ruleSummaryParts(spec("p", [every2h], cond), CATALOG).flow).toBe(
      "every 2 h and this Bot is not working and (this Bot is not working or this Bot is waiting on you)",
    );
  });

  it("puts an OR of events beside a state in parentheses", () => {
    expect(ruleSummaryParts(spec("p", [every2h, weekdays9], notWorking), CATALOG).flow).toBe(
      "(every 2 h or weekdays at 09:00) and this Bot is not working",
    );
  });

  it("joins branches with “; or when”, naming no branch lead", () => {
    const cond: RuleCond = {
      op: "any",
      children: [
        { op: "all", children: [by("T1"), notWorking] },
        { op: "all", children: [by("T2")] },
      ],
    };
    expect(ruleSummary(spec("p", [every2h, weekdays9], cond), CATALOG)).toBe(
      "Prompt: “p” · when every 2 h and this Bot is not working; or when weekdays at 09:00",
    );
  });

  it("keeps the prompt to one line", () => {
    expect(
      ruleSummaryParts(spec("Check the queue.\n\nThen  stop.", [every2h]), CATALOG).prompt,
    ).toBe("Check the queue. Then stop.");
  });

  it("keeps a prompt of 60 characters whole", () => {
    const sixty = "a".repeat(29) + " " + "b".repeat(30);
    expect(ruleSummaryParts(spec(sixty, [every2h]), CATALOG).prompt).toBe(sixty);
  });

  it("cuts a longer prompt on a word with an ellipsis", () => {
    const long = "Re-read your goal and your memory file, check the workflows you launched";
    expect(ruleSummaryParts(spec(long, [every2h]), CATALOG).prompt).toBe(
      "Re-read your goal and your memory file, check the workflows…",
    );
  });

  it("cuts a prompt with no space inside the first 60 characters at 60", () => {
    expect(ruleSummaryParts(spec("x".repeat(70), [every2h]), CATALOG).prompt).toBe(
      `${"x".repeat(60)}…`,
    );
  });
});

describe("the simple wording", () => {
  it.each([
    ["every-60", "Checks in every hour, after its last reply."],
    ["every-120", "Checks in every 2 hours, after its last reply."],
    ["every-360", "Checks in every 6 hours, after its last reply."],
    ["daily-0900", "Checks in every morning at 09:00."],
    ["monday-0900", "Checks in every Monday at 09:00."],
  ])("reads %s as “%s”", (choice, sentence) => {
    expect(simpleSummary({ start: "check_in", choice })).toBe(sentence);
  });

  it("says a calendar rhythm on the Clock setting's clock", () => {
    setBrowserLanguages(["en-US"]);
    expect(plain(simpleSummary({ start: "check_in", choice: "daily-0900" }))).toBe(
      "Checks in every morning at 9:00 AM.",
    );
  });
});
