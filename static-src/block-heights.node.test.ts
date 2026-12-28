// What a range of a turn's ENTRIES is worth in pixels. In the NODE project because the
// arithmetic is pure, and a DOM import in this graph would throw at load. Every case
// states the whole cache and turn.
import { afterEach, describe, it, expect } from "vitest";

import {
  CARD_ESTIMATE_PX,
  ENTRY_ESTIMATE_PX,
  ROW_GAP_PX,
  cardHeight,
  forgetHeights,
  heightsRevision,
  intrinsicHeight,
  recordCardHeight,
  recordEntryHeight,
  recordGroupHeight,
  recordIntrinsicHeight,
  recordRowHeight,
  spacerHeight,
} from "./block-heights.js";
import { runCardOwners, setRunCardOwners, type EntryRange } from "./block-window.js";
import { setHookStatusShown } from "./hook-fold.js";
import type { Turn } from "./turns.js";
import type { Entry } from "./types.js";

/**
 * THE PREMISE for every number below: the table is TIER-KEYED and this project has no
 * `document` or `matchMedia`, so `tierNow` resolves to FINE. Read off the table.
 */
const FINE = ENTRY_ESTIMATE_PX.fine;

/** The flex `gap` (`--sp-3`) `.turn-body` puts between the entries it holds, which no child's
 *  own height carries. A literal, because that CSS rule is what the token shadows. */
const GAP_PX = 12;

// A `Turn` is built directly (this module reads `id` and `body` alone); `body` is the
// entries past the `turn_open`, with `body[i].seq === i + 1`.

function entry(
  seq: number,
  kind: Entry["kind"],
  payload: unknown = {},
  opts: { readonly id?: string; readonly lane?: string } = {},
): Entry {
  const base: Entry = {
    id: opts.id ?? `e${String(seq)}`,
    turn: "t1",
    kind,
    seq,
    ts: seq,
    payload,
  };
  return opts.lane === undefined ? base : Object.assign(base, { lane: opts.lane });
}

/** A text entry as a `#k` segment of ONE say, so adjacent ones are one message (`MessageRun`). */
function text(seq: number, opts: { readonly body?: string; readonly lane?: string } = {}): Entry {
  const id = `say#${String(seq)}`;
  return entry(
    seq,
    "text",
    { text: opts.body ?? `p${String(seq)}` },
    opts.lane === undefined ? { id } : { id, lane: opts.lane },
  );
}

function call(
  seq: number,
  opts: {
    readonly id?: string;
    readonly title?: string;
    readonly run?: string;
    readonly subtask?: string;
    readonly lane?: string;
  } = {},
): Entry {
  const id = opts.id ?? `c${String(seq)}`;
  const payload = {
    id,
    title: opts.title ?? "Run Command",
    kind: "execute",
    status: "completed",
    ts: 1,
    ...(opts.run !== undefined && { workflow_id: opts.run }),
    ...(opts.subtask !== undefined && { agent_subtask_id: opts.subtask }),
  };
  return entry(seq, "tool_call", payload, {
    id,
    ...(opts.lane !== undefined && { lane: opts.lane }),
  });
}

/** The settled value of `callID`, keyed `<call>:result` — the join `effectiveRunID` makes
 *  with no table behind it. */
function result(
  seq: number,
  callID: string,
  opts: { readonly run?: string; readonly refused?: boolean } = {},
): Entry {
  return entry(
    seq,
    "tool_result",
    {
      status: opts.refused === true ? "failed" : "completed",
      ...(opts.run !== undefined && { workflow_id: opts.run }),
      ...(opts.refused === true && { hook_refusal: { hook: "guard" } }),
    },
    { id: `${callID}:result` },
  );
}

/** A turn whose body is `body`, seqs re-stamped so a case may list kinds without counting. */
function turn(id: string, body: readonly Entry[]): Turn {
  return {
    id,
    n: 1,
    trigger: undefined,
    body: body.map((e, i) => Object.assign({ ...e }, { seq: i + 1, turn: id })),
    openEntries: new Map(),
    ts: 1,
    outcome: "completed",
    rewindTo: undefined,
    branchFrom: undefined,
  };
}

/**
 * Everything the turn holds, priced as a TAIL spacer: nothing is mounted. It carries the
 * boundary gap whenever it prices at least one box.
 */
function stood(t: Turn, lane = ""): number {
  return spacerHeight(t, { from: 0, to: 0 }, "tail", lane);
}

/** What an older engine's pipeline left: its driver's entry, then one stage-shaped INVOCATION
 *  per stage (`invoke_subagent_<driverId>_stage_<name>`). */
function oldPipeline(stages: number): Entry[] {
  const out: Entry[] = [call(1, { id: "orc-1", title: "Orchestrate Sub-agent" })];
  for (const name of ["plan", "build", "review"].slice(0, stages)) {
    out.push(
      call(2, {
        id: `invoke_subagent_orc-1_stage_${name}`,
        title: `Sub-agent: ${name}`,
        subtask: `sub-${name}`,
      }),
    );
  }
  return out;
}

describe("the premise this file's numbers rest on", () => {
  it("resolves the FINE tier, with no document and no matchMedia to read", () => {
    // The ABSENCE is what `tierNow`'s fallback keys on, asserted because Node already grew a
    // `navigator`. The price proves the arm landed on fine, through `thinking`.
    const g = globalThis as { readonly document?: unknown; readonly matchMedia?: unknown };
    expect({ document: g.document, matchMedia: g.matchMedia }).toEqual({
      document: undefined,
      matchMedia: undefined,
    });
    expect(FINE.thinking, "the two tiers disagree, so this price is a tier witness").not.toBe(
      ENTRY_ESTIMATE_PX.coarse.thinking,
    );
    expect(stood(turn("t", [entry(1, "thinking", { thinking: "considering" })]))).toBe(
      FINE.thinking + GAP_PX,
    );
  });

  it("shadows the gap `.turn-body` declares", () => {
    expect(ROW_GAP_PX).toBe(GAP_PX);
  });
});

describe("what one entry is worth", () => {
  it("prices an unmeasured text entry at the row height CSS declares", () => {
    expect(stood(turn("t", [text(1)]))).toBe(48 + GAP_PX);
  });

  it("prices an EMPTY text entry at nothing, its gap included", () => {
    // A released steer's carry mounts a `display: none` row and costs no gap (`gap` counts items).
    expect(stood(turn("t", [text(1, { body: "" })]))).toBe(0);
  });

  it("prices a sealed thinking trace at its measured collapsed height", () => {
    // NOT a reserve: a sealed trace declares no `content-visibility`, so there is nothing to
    // shadow, and 25 is the real height of its own `<summary>` row on this tier.
    expect(stood(turn("t", [entry(1, "thinking", { thinking: "considering" })]))).toBe(25 + GAP_PX);
  });

  it("prices a tool_call at the tool card's claim line PLUS its border", () => {
    // `.tool-call` reserves `auto var(--btn-h)` — 36px of CONTENT — and the box model adds the
    // card's 2px border to a skipped card and a rendered one alike.
    expect(stood(turn("t", [call(1)]))).toBe(38 + GAP_PX);
  });

  it("prices a steer at its note, and a steer_ack as agent prose", () => {
    // The note is a dock-shaped box; the acknowledgement mounts a prose row at its own position.
    expect(stood(turn("t", [entry(1, "steer", { text: "wait", origin: "user" })]))).toBe(
      62 + GAP_PX,
    );
    expect(stood(turn("t", [entry(1, "steer_ack", {})]))).toBe(48 + GAP_PX);
  });

  it.each([
    "compaction",
    "compaction_failed",
    "compact_asked",
    "safety_blocked",
    "model_switched",
    "model_routed",
    "model_fallback",
    "mode_switched",
    "profile_switched",
  ] as const)("prices the %s event at one row", (kind) => {
    expect(stood(turn("t", [entry(1, kind, {})]))).toBe(48 + GAP_PX);
  });

  it("prices the turn's FIRST plan at its card and every later one at nothing", () => {
    // Only the first `plan` entry renders; a later one replaces that card's rows, so charging
    // it again would reserve a box the body never mounts.
    expect(stood(turn("t", [entry(1, "plan", { entries: [] })]))).toBe(70 + GAP_PX);
    expect(
      stood(turn("t", [entry(1, "plan", { entries: [] }), entry(2, "plan", { entries: [] })])),
    ).toBe(70 + GAP_PX);
  });

  it("prices the kinds that render ELSEWHERE at nothing", () => {
    // A `tool_result` was charged at its call, a `turn_bind` renders nowhere and a `turn_close`
    // is the footer, a card-level sibling of the body this spacer stands inside.
    const t = turn("t", [
      call(1, { id: "c1" }),
      result(2, "c1"),
      entry(3, "turn_bind", {}),
      entry(4, "turn_close", { outcome: "completed" }),
    ]);
    expect(stood(t)).toBe(38 + GAP_PX);
  });
});

describe("what a tool call MOUNTS AS", () => {
  it("prices a WORKFLOW LAUNCH at the run card its own payload names", () => {
    expect(stood(turn("t", [call(1, { run: "wf-1" })]))).toBe(71 + GAP_PX);
  });

  it("prices a call whose RESULT carries the run id at the run card too", () => {
    // The wire carries no `workflow_id` on the call, so the result's id is the join; otherwise
    // a run is reserved a tool row and mounts a card.
    const t = turn("t", [call(1, { id: "c1" }), result(2, "c1", { run: "wf-1" })]);
    expect(stood(t)).toBe(71 + GAP_PX);
  });

  it("prices a DELEGATE INVOCATION at the subagent card, not at the tool row", () => {
    // Its element is a `.subagent-block`, and the transcript draws exactly one thing per
    // delegate — this entry — so the card's height is reserved here or nowhere.
    expect(stood(turn("t", [call(1, { subtask: "sub-1", title: "invokeSubAgent" })]))).toBe(
      71 + GAP_PX,
    );
  });

  it("prices a delegate invocation a hook refused as the tool row it mounts as", () => {
    const refused = turn("t", [
      call(1, { id: "c1", subtask: "sub-1", title: "invokeSubAgent" }),
      result(2, "c1", { refused: true }),
    ]);
    expect(stood(refused)).toBe(stood(turn("t", [call(1, { id: "c1" }), result(2, "c1")])));
  });

  describe("with the transcript's run-card owners named", () => {
    afterEach(() => {
      setRunCardOwners(new Map());
    });

    it("prices a LATER MENTION of a run as the tool row it mounts as", () => {
      const t = turn("t", [
        call(1, { id: "launch", run: "wf-1" }),
        call(2, { id: "inspect", run: "wf-1" }),
        call(3),
      ]);
      setRunCardOwners(runCardOwners([t]));
      const plain = turn("t", [call(1, { id: "launch", run: "wf-1" }), call(2), call(3)]);
      expect(stood(t)).toBe(stood(plain));
    });

    it("gives a run's card to its first mention no hook refused", () => {
      const t = turn("t", [
        call(1, { id: "refused", run: "wf-1" }),
        result(2, "refused", { refused: true }),
        call(3, { id: "launch", run: "wf-1" }),
      ]);
      const owners = runCardOwners([t]);
      expect(owners.get("wf-1")?.entry).toBe("launch");
      setRunCardOwners(owners);
      const plain = turn("t", [
        call(1, { id: "refused" }),
        result(2, "refused"),
        call(3, { id: "launch", run: "wf-1" }),
      ]);
      expect(stood(t)).toBe(stood(plain));
    });

    it("prices a mention whose run's card another turn hosts as a tool row", () => {
      setRunCardOwners(new Map([["wf-1", { turn: "earlier", entry: "launch" }]]));
      const t = turn("t", [call(1, { id: "inspect", run: "wf-1" }), call(2)]);
      expect(stood(t)).toBe(stood(turn("t", [call(1), call(2)])));
    });
  });

  // Replay of an older engine's pipeline: the driver is an ordinary tool row and each stage an
  // ordinary delegate card, as the renderer draws them.
  it("prices an old pipeline's driver as a tool row and each stage as a card", () => {
    expect(stood(turn("t", oldPipeline(0)))).toBe(38 + GAP_PX);
    expect(stood(turn("t", oldPipeline(3)))).toBe(38 + GAP_PX + 3 * (71 + GAP_PX));
  });
});

describe("a PROSE RUN is one row, priced once", () => {
  it("charges consecutive text entries of one lane as a single row", () => {
    // They mount ONE `.msg-row` holding one markdown stream, so charging each would reserve
    // rows the body never builds. The run's first entry carries the price.
    expect(stood(turn("t", [text(1), text(2), text(3)]))).toBe(48 + GAP_PX);
  });

  it("charges TWO rows once an entry that renders breaks the run", () => {
    const t = turn("t", [text(1), call(2), text(3)]);
    expect(stood(t)).toBe(48 + 38 + 48 + 2 * GAP_PX + GAP_PX);
  });

  it("does not let an entry that renders NOTHING break a run", () => {
    // A `tool_result` mounts nothing at its own position, so the two text entries around it are
    // still one row — the same rule the window's own snap walks over.
    const t = turn("t", [call(1, { id: "c1" }), text(2), result(3, "c1"), text(4)]);
    expect(stood(t)).toBe(38 + GAP_PX + 48 + GAP_PX);
  });

  it("charges each MESSAGE its own row, a minted segment riding the one before it", () => {
    // Two says mount two rows; a minted segment between them bridges neither.
    const t = turn("t", [
      entry(1, "text", { text: "first reply." }, { id: "a-say" }),
      entry(2, "text", { text: " more" }, { id: "t:e2" }),
      entry(3, "text", { text: "second reply." }, { id: "b-say" }),
    ]);
    expect(stood(t)).toBe(48 + GAP_PX + 48 + GAP_PX);
  });
});

describe("the LANE the view is rooted in", () => {
  it("prices nothing for an entry of another lane", () => {
    // Delegate content this view does not draw. The lane parameter carries no default for
    // exactly this reason: the price and the budget have to answer `entryRenders` identically.
    expect(stood(turn("t", [text(1, { lane: "sub-1" })]))).toBe(0);
  });

  it("prices the delegate's own lane when that lane IS the view's root", () => {
    const t = turn("t", [text(1), text(2, { lane: "sub-1" })]);
    expect(stood(t, "sub-1")).toBe(48 + GAP_PX);
  });
});

describe("which ordinals a spacer stands in for", () => {
  // Four separate boxes: consecutive calls would mount as one group.
  const four = (): Turn =>
    turn(
      "t",
      [1, 2, 3, 4].map((i) => entry(i, "compaction", {})),
    );
  const box = FINE.row;

  it("prices the ordinals BEFORE the mounted range for the head spacer", () => {
    expect(spacerHeight(four(), { from: 3, to: 5 }, "head", "")).toBe(2 * box + GAP_PX);
  });

  it("prices the ordinals AFTER the mounted range for the tail spacer", () => {
    expect(spacerHeight(four(), { from: 0, to: 3 }, "tail", "")).toBe(2 * box + GAP_PX + GAP_PX);
  });

  it("stands in for nothing once the mounted range reaches the turn's own edge", () => {
    expect(spacerHeight(four(), { from: 0, to: 5 }, "head", "")).toBe(0);
    expect(spacerHeight(four(), { from: 0, to: 5 }, "tail", "")).toBe(0);
  });

  it("clamps a range that overruns the turn instead of walking past it", () => {
    // The head spacer of a range starting past the span stands for the whole turn; the tail
    // spacer of the same range stands for nothing, because there is nothing above the span.
    expect(spacerHeight(four(), { from: 99, to: 99 }, "head", "")).toBe(4 * box + 3 * GAP_PX);
    expect(spacerHeight(four(), { from: 99, to: 99 }, "tail", "")).toBe(0);
  });

  it("charges K−1 gaps between the boxes it replaces PLUS the boundary one", () => {
    // The boundary gap: the tail spacer sits under the gapless `.turn`.
    expect(spacerHeight(four(), { from: 0, to: 1 }, "tail", "")).toBe(
      4 * box + 3 * GAP_PX + GAP_PX,
    );
  });

  it("charges the head spacer no boundary gap, since it is the body's first item", () => {
    expect(spacerHeight(four(), { from: 4, to: 5 }, "head", "")).toBe(3 * box + 2 * GAP_PX);
  });
});

describe("what a drop measured", () => {
  it("prefers a measured entry height over that entry's estimate", () => {
    recordEntryHeight("m-entry", 1, 300);
    expect(stood(turn("m-entry", [call(1), text(2)]))).toBe(300 + GAP_PX + 48 + GAP_PX);
  });

  it("prefers the ROW measurement for a prose run the window held whole", () => {
    // A row's measurement already includes its inner gaps. Keyed on the run's FIRST seq;
    // ordinal 0 is the `turn_open`.
    const run: EntryRange = { from: 1, to: 3 };
    recordRowHeight("m-row", run, 500);
    expect(stood(turn("m-row", [text(1), text(2)]))).toBe(500 + GAP_PX);
  });

  it("prices prose from its ROW rather than from an entry measurement", () => {
    // A run is one box, so its height is the row's; an entry height recorded against a member
    // answers for an element the body does not mount on its own.
    recordEntryHeight("m-prose", 1, 300);
    expect(stood(turn("m-prose", [text(1), text(2)]))).toBe(48 + GAP_PX);
  });

  it("refuses a row measurement taken over a DIFFERENT range than the run", () => {
    // A row dropped under a PARTIAL window measured one slice, so the RANGE refuses it.
    recordRowHeight("m-part", { from: 1, to: 2 }, 500);
    expect(stood(turn("m-part", [text(1), text(2)]))).toBe(48 + GAP_PX);
  });

  it("consults no row measurement recorded against another ordinal", () => {
    // Keyed by the run's own first `seq`, so a measurement filed elsewhere in the turn cannot
    // answer for this run at all.
    recordRowHeight("m-elsewhere", { from: 2, to: 3 }, 500);
    expect(stood(turn("m-elsewhere", [text(1), text(2)]))).toBe(48 + GAP_PX);
  });

  it("forgets a turn's measurements, so the estimates answer again", () => {
    recordRowHeight("m-forget", { from: 1, to: 2 }, 500);
    recordEntryHeight("m-forget", 2, 300);
    const t = turn("m-forget", [text(1), call(2)]);
    expect(stood(t)).toBe(500 + GAP_PX + 300 + GAP_PX);
    forgetHeights(["m-forget"]);
    expect(stood(t)).toBe(48 + GAP_PX + 38 + GAP_PX);
  });
});

describe("a dropped box's content size", () => {
  it("answers what was recorded for the entry, and nothing for another", () => {
    recordIntrinsicHeight("i-kept", 3, 212.5);
    expect([intrinsicHeight("i-kept", 3), intrinsicHeight("i-kept", 4)]).toEqual([
      212.5,
      undefined,
    ]);
  });

  it("leaves the spacer prices current", () => {
    const before = heightsRevision("i-price");
    recordIntrinsicHeight("i-price", 1, 90);
    expect(heightsRevision("i-price")).toBe(before);
  });

  it("is forgotten with the turn's other measurements", () => {
    recordIntrinsicHeight("i-forget", 2, 90);
    forgetHeights(["i-forget"]);
    expect(intrinsicHeight("i-forget", 2)).toBeUndefined();
  });
});

describe("a run of tool calls, priced as the group it mounts as", () => {
  it("prices a run followed by another entry at the collapsed group's height", () => {
    const t = turn("g-collapsed", [call(1), call(2), call(3), text(4)]);
    expect(stood(t)).toBe(FINE.toolGroup + GAP_PX + 48 + GAP_PX);
  });

  it("prices the last run, which nothing follows, as an open group of its members", () => {
    const t = turn("g-open", [text(1), call(2), call(3)]);
    expect(stood(t)).toBe(48 + GAP_PX + FINE.toolGroup + 2 * FINE.toolCard + GAP_PX);
  });

  it("prices a lone call as a plain card", () => {
    expect(stood(turn("g-lone", [call(1), text(2)]))).toBe(FINE.toolCard + GAP_PX + 48 + GAP_PX);
  });

  it("prefers the group's recorded height for the same run", () => {
    recordGroupHeight("g-measured", { from: 1, to: 3 }, 120);
    const t = turn("g-measured", [call(1), call(2), text(3)]);
    expect(stood(t)).toBe(120 + GAP_PX + 48 + GAP_PX);
    forgetHeights(["g-measured"]);
  });

  it("ignores a recorded height for a different run range", () => {
    recordGroupHeight("g-stale", { from: 1, to: 2 }, 120);
    const t = turn("g-stale", [call(1), call(2), text(3)]);
    expect(stood(t)).toBe(FINE.toolGroup + GAP_PX + 48 + GAP_PX);
    forgetHeights(["g-stale"]);
  });

  it("charges an internal call nothing and lets it neither break nor join the run", () => {
    const t = turn("g-internal", [
      call(1),
      call(2, { title: "Fetching your cloud config" }),
      call(3),
      text(4),
    ]);
    expect(stood(t)).toBe(FINE.toolGroup + GAP_PX + 48 + GAP_PX);
  });

  it("charges the spacer nothing for members of a collapsed group that is mounted", () => {
    const t = turn("g-joined", [call(1), call(2), call(3), call(4), text(5)]);
    // Ordinals 1 and 2 mounted: the head-side group holds 3 and 4 under its fold.
    expect(spacerHeight(t, { from: 1, to: 3 }, "tail", "")).toBe(48 + GAP_PX);
  });

  it("charges the spacer the members of an open group that is mounted, with no gap of their own", () => {
    const t = turn("g-joined-open", [text(1), call(2), call(3), call(4)]);
    expect(spacerHeight(t, { from: 1, to: 3 }, "tail", "")).toBe(2 * FINE.toolCard);
  });
});

describe("a hook seated after its call's card", () => {
  afterEach(() => {
    setHookStatusShown(true);
  });

  const delegate = (seq: number, status: "completed" | "failed"): Entry =>
    entry(
      seq,
      "tool_call",
      {
        id: "inv",
        title: "invokeSubAgent",
        kind: "other",
        status,
        ts: 1,
        agent_subtask_id: "sub-1",
      },
      { id: "inv" },
    );
  const permissionHook = (seq: number, status: "completed" | "failed"): Entry =>
    entry(
      seq,
      "tool_call",
      {
        id: "ph",
        title: "Hook fired: gate",
        kind: "hook",
        status,
        ts: 1,
        hook_trigger: "PermissionRequest",
      },
      { id: "ph" },
    );

  // kiro-cli runs a PermissionRequest hook inside the call's permission check, after the call's card exists, so a
  // refused delegate's card owns it; a quiet one hides with hook status off, and only a hook that failed stays a row.
  it("prices a refused delegate's quiet PermissionRequest hook at nothing with hook status off", () => {
    setHookStatusShown(false);
    const quiet = stood(
      turn("seat-quiet", [text(1), delegate(2, "failed"), permissionHook(3, "completed"), text(4)]),
    );
    const loud = stood(
      turn("seat-loud", [text(1), delegate(2, "failed"), permissionHook(3, "failed"), text(4)]),
    );
    expect(quiet).toBeLessThan(loud);
  });
});

describe("what a released turn card is worth", () => {
  it("answers the height the card measured as it left", () => {
    recordCardHeight("c-measured", 431);
    expect(cardHeight("c-measured")).toBe(431);
  });

  it("answers the tier's estimate for a card never measured, and for another turn's", () => {
    recordCardHeight("c-other", 431);
    expect(cardHeight("c-never")).toBe(CARD_ESTIMATE_PX.fine);
  });

  it("forgets a card's measurement with the turn's", () => {
    recordCardHeight("c-forget", 431);
    forgetHeights(["c-forget"]);
    expect(cardHeight("c-forget")).toBe(CARD_ESTIMATE_PX.fine);
  });
});
