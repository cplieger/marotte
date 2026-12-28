// The oracle is equality with the count it replaced, which holds by construction while the
// predicate consults `entryRenders` and breaks the moment it hardcodes a kind list of its own.
import fc from "fast-check";
import { describe, expect, it } from "vitest";

import { entryRenders, rendersNothing, turnFolds } from "./block-window.js";
import { makeTurn } from "./__test-helpers__/model.js";
import type { Turn } from "./turns.js";
import type { Entry, EntryKind } from "./wire/types.gen.js";

const KIND_SET: Record<EntryKind, true> = {
  turn_open: true,
  turn_bind: true,
  turn_wake: true,
  run_named: true,
  text: true,
  thinking: true,
  tool_call: true,
  tool_result: true,
  tool_ran: true,
  steer: true,
  steer_ack: true,
  steer_delivered: true,
  steer_cleared: true,
  plan: true,
  compaction: true,
  compaction_failed: true,
  compact_asked: true,
  context_reset: true,
  safety_blocked: true,
  model_switched: true,
  model_routed: true,
  model_fallback: true,
  mode_switched: true,
  profile_switched: true,
  turn_revert: true,
  reconciled: true,
  turn_close: true,
  step_graded: true,
  job_ended: true,
  code_review_notice: true,
  app_call: true,
};

const KINDS = Object.keys(KIND_SET) as readonly EntryKind[];
const LANES = ["", "sub-a"] as const;

const bodyArb = fc.array(
  fc.record({ kind: fc.constantFrom(...KINDS), lane: fc.constantFrom(...LANES) }),
  { maxLength: 8 },
);

/** The count `rendersNothing` replaced: every entry the body draws in `lane`, read over the whole body. */
function drawnCount(t: Turn, lane = ""): number {
  const folds = turnFolds(t, lane);
  return t.body.filter((e) => entryRenders(e, lane, folds)).length;
}

/** `body` whose entries past the first THROW when read, so a scan that does not stop at the
 *  first rendering entry fails rather than merely costing more. */
function poisonedAfterFirst(entries: readonly Entry[]): Entry[] {
  return new Proxy([...entries], {
    get(target, prop, recv): unknown {
      if (typeof prop === "string" && /^[0-9]+$/.test(prop) && Number(prop) > 0) {
        throw new Error(`read body[${prop}] past a rendering entry`);
      }
      return Reflect.get(target, prop, recv);
    },
  });
}

describe("rendersNothing", () => {
  it("agrees with the count it replaced, over every kind and both lanes", () => {
    fc.assert(
      fc.property(bodyArb, fc.constantFrom(...LANES), (body, lane) => {
        const t = makeTurn({ body });
        expect(rendersNothing(t, lane)).toBe(drawnCount(t, lane) === 0);
      }),
    );
  });

  it("answers TRUE for a turn whose only body entry is a reconciled", () => {
    // Pinned independently of the equality: a `reconciled` is a fact about the RECORD and draws
    // nowhere. A failure here means `entryRenders` draws it, which the equality property would pass
    // over.
    expect(rendersNothing(makeTurn({ body: [{ kind: "reconciled" }] }))).toBe(true);
  });

  it("answers FALSE for a turn whose only body entry is a turn_revert", () => {
    // A revert is a visible boundary row.
    expect(rendersNothing(makeTurn({ body: [{ kind: "turn_revert" }] }))).toBe(false);
  });

  it("stops at the first rendering entry", () => {
    const t = makeTurn({ body: [{ kind: "text" }, { kind: "text" }] });
    const guarded: Turn = { ...t, body: poisonedAfterFirst(t.body) };
    expect(rendersNothing(guarded)).toBe(false);
    // The fixture can fail: the count this predicate replaced reads the whole body.
    expect(() => drawnCount(guarded)).toThrow("read body[1]");
  });
});
