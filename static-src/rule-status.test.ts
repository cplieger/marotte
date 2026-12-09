// A rule's status (triggers/design.md §14.1): folded, the first two that apply in the design's
// order; open, every one on its own line. Times read "14:02" today, "Mon 14:02" within the week and
// a date beyond, on the Clock setting's clock.
import { describe, it, expect, beforeEach, afterEach } from "vitest";
import { ruleStatus, type StatusContext } from "./rule-status.js";
import {
  restoreBrowserLanguages,
  setBrowserLanguages,
} from "./__test-helpers__/browser-languages.js";
import type { RuleMark, RuleQueuedEvent, RuleSpec, RuleStatus } from "./wire/types.gen.js";

const plain = (s: string): string => s.replace(/\s/g, " ");

// Wednesday 18 November 2026, noon, local.
const NOW = new Date(2026, 10, 18, 12, 0).getTime();
const at = (day: number, h: number, m: number): number => new Date(2026, 10, day, h, m).getTime();

const SPEC: RuleSpec = {
  name: "Check in on the goal",
  prompt: "p",
  triggers: [{ every: { anchor: "idle", minutes: 120 }, id: "T1", kind: "every" }],
  enabled: true,
};

const mark = (when: number, over: Partial<RuleMark> = {}): RuleMark => ({
  trigger: "T1",
  event_id: `every:T1:${when}`,
  summary: "2 h after the Bot's last turn",
  at: when,
  ...over,
});

const queued = (stage: string, id: string): RuleQueuedEvent => ({
  stage,
  trigger: "T1",
  event_id: id,
  data: {},
  seen_at: NOW,
  depth: 0,
  tries: 0,
});

const fired = (n: number): RuleQueuedEvent[] =>
  Array.from({ length: n }, (_, i) => queued("fired", `e${i}`));

const CTX: StatusContext = { draft: false, next: null, working: false, now: NOW };

function texts(status: RuleStatus, ctx: Partial<StatusContext> = {}, spec: RuleSpec = SPEC) {
  const s = ruleStatus({ spec, status }, { ...CTX, ...ctx });
  return {
    folded: s.folded.map((l) => plain(l.text)),
    open: s.open.map((l) => plain(l.text)),
    warn: s.folded.map((l) => l.warn),
  };
}

beforeEach(() => {
  setBrowserLanguages(["en-GB"]);
});
afterEach(restoreBrowserLanguages);

describe("folded", () => {
  it("shows a delivery failure first, amber, then what waits", () => {
    const failure = mark(at(18, 11, 0), {
      reason: "Could not deliver after 10 tries: the Bot's queue is full",
    });
    const s = texts(
      { last_failure: failure, queue: fired(2), last_fire: mark(at(18, 9, 41)) },
      { working: true, next: at(18, 14, 0) },
    );
    expect(s.folded).toEqual([
      "Could not deliver after 10 tries: the Bot's queue is full",
      "2 waiting: the Bot is working",
    ]);
    expect(s.warn).toEqual([true, false]);
  });

  it("shows the next time, then the newer of the last fire and the last skip", () => {
    const s = texts(
      {
        last_fire: mark(at(18, 9, 41)),
        last_skip: mark(at(18, 11, 2), { reason: "Skipped: this Bot is working" }),
      },
      { next: at(18, 14, 0) },
    );
    expect(s.folded).toEqual(["Next 14:00", "Skipped 11:02: this Bot is working"]);
    expect(s.warn).toEqual([false, false]);
  });

  it("shows a fire newer than the last skip", () => {
    const s = texts(
      {
        last_fire: mark(at(18, 9, 41)),
        last_skip: mark(at(17, 22, 0), { reason: "Skipped: this Bot is working" }),
      },
      { next: at(23, 14, 0) },
    );
    expect(s.folded).toEqual(["Next Mon 14:00", "Fired 09:41: 2 h after the Bot's last turn"]);
  });

  it("keeps a skip's own wording after waiting", () => {
    const s = texts({
      last_skip: mark(at(18, 11, 2), { reason: "Skipped after waiting: this Bot is working" }),
    });
    expect(s.folded).toEqual(["Skipped 11:02 after waiting: this Bot is working"]);
  });

  it("reads a time this week by its weekday and one past it by its date", () => {
    expect(texts({ last_fire: mark(at(16, 9, 41)) }).folded).toEqual([
      "Fired Mon 09:41: 2 h after the Bot's last turn",
    ]);
    expect(texts({}, { next: at(30, 14, 0) }).folded).toEqual(["Next 30 Nov, 14:00"]);
  });

  it("says the next idle check-in comes after the Bot's turn", () => {
    expect(texts({}, { next: "after-turn", working: true }).folded).toEqual([
      "Next after this Bot's turn",
    ]);
  });

  it("counts only fired events as waiting, and names no reason while the Bot is free", () => {
    const queue = [...fired(1), queued("new", "n")];
    expect(texts({ queue }).folded).toEqual(["1 waiting"]);
  });

  it("says Never fired on a started rule with nothing else", () => {
    expect(texts({}).folded).toEqual(["Never fired"]);
  });

  it("says Starts with the Bot on a draft", () => {
    expect(texts({}, { draft: true }).folded).toEqual(["Starts with the Bot"]);
  });

  it("says Off first on a disabled rule, which has no next time", () => {
    const off = { ...SPEC, enabled: false };
    expect(texts({ last_fire: mark(at(18, 9, 41)) }, { next: at(18, 14, 0) }, off).folded).toEqual([
      "Off",
      "Fired 09:41: 2 h after the Bot's last turn",
    ]);
  });
});

describe("open", () => {
  it("lists last fired, last skipped, last failure, next, waiting and dropped, each on its own line", () => {
    const s = texts(
      {
        last_fire: mark(at(18, 9, 41)),
        last_skip: mark(at(18, 11, 2), { reason: "Skipped: this Bot is working" }),
        last_failure: mark(at(18, 11, 30), { reason: "Could not deliver: the Bot is closed" }),
        queue: fired(2),
        dropped: 3,
      },
      { working: true, next: at(18, 14, 0) },
    );
    expect(s.open).toEqual([
      "Fired 09:41: 2 h after the Bot's last turn",
      "Skipped 11:02: this Bot is working",
      "Could not deliver: the Bot is closed",
      "Next 14:00",
      "2 waiting: the Bot is working",
      "3 events dropped",
    ]);
  });

  it("says one dropped event in the singular", () => {
    expect(texts({ dropped: 1 }).open).toEqual(["Never fired", "1 event dropped"]);
  });
});

describe("the Clock setting", () => {
  it("reads the next time on a 12-hour clock under en-US", () => {
    setBrowserLanguages(["en-US"]);
    expect(texts({}, { next: at(23, 14, 0) }).folded).toEqual(["Next Mon 2:00 PM"]);
  });
});
