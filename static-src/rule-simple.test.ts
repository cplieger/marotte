// The simple setup's starting points (design.md §9.3 "The four starting points" and "Simple"): the
// rule each writes, and `simpleShapeOf`, which accepts a rule only when the simple setup can edit
// it without dropping anything.
import { describe, it, expect, beforeEach, afterEach } from "vitest";
import {
  CHECK_IN,
  applyStart,
  simpleShapeOf,
  starterSpec,
  startingPointsFor,
} from "./rule-simple.js";
import { CATALOG } from "./__test-helpers__/rule-phrases.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import type { RuleCatalog, RuleSpec, RuleTrigger } from "./wire/types.gen.js";

const PROMPT =
  "Re-read your goal and your memory file, check the workflows you launched, then take the next step toward the goal. If nothing is due, answer in one line and stop.";

const every = (minutes: number, id = "T1"): RuleTrigger => ({
  every: { anchor: "idle", minutes },
  id,
  kind: "every",
});

function checkIn(trigger: RuleTrigger, over: Partial<RuleSpec> = {}): RuleSpec {
  return {
    name: "Check in on the goal",
    prompt: PROMPT,
    triggers: [trigger],
    enabled: true,
    ...over,
  };
}

const RHYTHMS: readonly { choice: string; label: string; trigger: RuleTrigger }[] = [
  { choice: "every-60", label: "Every hour", trigger: every(60) },
  { choice: "every-120", label: "Every 2 hours", trigger: every(120) },
  { choice: "every-360", label: "Every 6 hours", trigger: every(360) },
  {
    choice: "daily-0900",
    label: "Every morning at 09:00",
    trigger: { at: { days: "daily", time: "09:00" }, id: "T1", kind: "at" },
  },
  {
    choice: "monday-0900",
    label: "Every Monday at 09:00",
    trigger: { at: { days: "weekdays", time: "09:00", weekdays: [1] }, id: "T1", kind: "at" },
  },
];

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
});
afterEach(restoreBrowserLanguages);

describe("Check in regularly", () => {
  it("reads as the design's option, with its one choice and its default", () => {
    expect(CHECK_IN.name).toBe("Check in regularly");
    expect(CHECK_IN.help).toBe("Picks up where it left off, on a rhythm");
    expect(CHECK_IN.choiceLabel).toBe("Check in");
    expect(CHECK_IN.defaultChoice).toBe("every-120");
    expect(CHECK_IN.choices()).toEqual(RHYTHMS.map((r) => ({ value: r.choice, label: r.label })));
  });

  it("labels the calendar rhythms on the Clock setting's clock", () => {
    setBrowserLanguages(["en-US"]);
    const labels = CHECK_IN.choices().map((c) => c.label.replace(/\s/g, " "));
    expect(labels).toContain("Every morning at 9:00 AM");
    expect(labels).toContain("Every Monday at 9:00 AM");
  });

  it("is the starter rule: every 2 hours after the Bot's last reply, enabled, with no limits", () => {
    expect(starterSpec()).toEqual({
      name: "Check in on the goal",
      prompt: PROMPT,
      triggers: [{ every: { anchor: "idle", minutes: 120 }, id: "", kind: "every" }],
      enabled: true,
    });
  });

  it.each(RHYTHMS)("writes $label as its trigger on a new rule", ({ choice, trigger }) => {
    const spec = applyStart(null, { start: "check_in", choice });
    expect(spec).toEqual(checkIn({ ...trigger, id: "" }));
    expect("condition" in spec).toBe(false);
  });
});

describe("which starting points are drawn", () => {
  it("draws Check in regularly when the catalogue lists both time kinds", () => {
    expect(startingPointsFor(CATALOG).map((p) => p.id)).toEqual(["check_in"]);
  });

  it("draws no option whose trigger kind the catalogue does not list", () => {
    const noAt: RuleCatalog = { ...CATALOG, kinds: CATALOG.kinds.filter((k) => k.kind !== "at") };
    expect(startingPointsFor(noAt)).toEqual([]);
  });
});

describe("simpleShapeOf", () => {
  it.each(RHYTHMS)("accepts the check-in at $label", ({ choice, trigger }) => {
    expect(simpleShapeOf(checkIn(trigger))).toEqual({ start: "check_in", choice });
  });

  it("does not count the name or enabled", () => {
    expect(simpleShapeOf(checkIn(every(120), { name: "Morning nudge", enabled: false }))).toEqual({
      start: "check_in",
      choice: "every-120",
    });
  });

  const refused: readonly { name: string; spec: RuleSpec }[] = [
    { name: "an interval outside the choice", spec: checkIn(every(90)) },
    {
      name: "the interval counted from its last check",
      spec: checkIn({ every: { anchor: "last", minutes: 120 }, id: "T1", kind: "every" }),
    },
    {
      name: "the interval with no anchor, which reads as its last check",
      spec: checkIn({ every: { minutes: 120 }, id: "T1", kind: "every" }),
    },
    {
      name: "a morning at another time",
      spec: checkIn({ at: { days: "daily", time: "10:00" }, id: "T1", kind: "at" }),
    },
    {
      name: "the Monday rhythm on two days",
      spec: checkIn({
        at: { days: "weekdays", time: "09:00", weekdays: [1, 2] },
        id: "T1",
        kind: "at",
      }),
    },
    {
      name: "a day of the month",
      spec: checkIn({ at: { days: "monthly", time: "09:00", month_day: 1 }, id: "T1", kind: "at" }),
    },
    {
      name: "a daily time carrying a weekday set",
      spec: checkIn({ at: { days: "daily", time: "09:00", weekdays: [1] }, id: "T1", kind: "at" }),
    },
    {
      name: "a trigger with limits",
      spec: checkIn({
        ...every(120),
        limits: { hold: "fifo", max_per_hour: 12, hold_cap: 10 },
      }),
    },
    {
      name: "a second trigger",
      spec: { ...checkIn(every(120)), triggers: [every(120), every(60, "T2")] },
    },
    {
      name: "a condition",
      spec: { condition: { leaf: { kind: "bot_busy", not: true } }, ...checkIn(every(120)) },
    },
    { name: "a changed prompt", spec: checkIn(every(120), { prompt: `${PROMPT} Then stop.` }) },
    { name: "no trigger", spec: { ...checkIn(every(120)), triggers: [] } },
  ];

  it.each(refused)("refuses $name", ({ spec }) => {
    expect(simpleShapeOf(spec)).toBeNull();
  });
});

describe("applyStart on a stored rule", () => {
  it("replaces the trigger in place, keeping its id, the name the user gave and enabled", () => {
    const stored = checkIn(every(120), { name: "Morning nudge", enabled: false });
    expect(applyStart(stored, { start: "check_in", choice: "monday-0900" })).toEqual(
      checkIn(
        { at: { days: "weekdays", time: "09:00", weekdays: [1] }, id: "T1", kind: "at" },
        { name: "Morning nudge", enabled: false },
      ),
    );
  });

  it("drops a stored condition, which the template does not write", () => {
    const stored = checkIn(every(120), { condition: { leaf: { kind: "bot_waiting" } } });
    expect(applyStart(stored, { start: "check_in", choice: "every-60" })).toEqual(
      checkIn(every(60)),
    );
  });

  it("leaves the rule it was given unchanged", () => {
    const stored = checkIn(every(120));
    const before = JSON.stringify(stored);
    applyStart(stored, { start: "check_in", choice: "every-60" });
    expect(JSON.stringify(stored)).toBe(before);
  });

  it("writes every field back in the order it was read", () => {
    const stored = checkIn(every(120), { name: "Morning nudge" });
    const back = applyStart(stored, { start: "check_in", choice: "every-120" });
    expect(JSON.stringify(back)).toBe(JSON.stringify(stored));
  });
});
