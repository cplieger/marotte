// The store's record of a tool call's input and what it lacks, over every pair of the sources
// that note one, in both orders. An approval and a card's details read only this record.
import { describe, it, expect, afterEach } from "vitest";

import {
  noteToolInput,
  toolInputRecord,
  forgetToolInput,
  forgetToolInputs,
  type ToolInputNote,
  type ToolInputRecord,
} from "./store-signals.js";

const CHAT = "c";
const TURN = "t1";

const WHOLE = { path: "a.md", text: "z".repeat(600) };
const CUT = { path: "a.md", text: `${"z".repeat(256)}…` };
const PREVIEW = { path: "a.md" };
const REVISED = { path: "a.md", text: "revised" };

const SOURCES = {
  live: { from: "create", input: WHOLE, preview: false, cut: false },
  snapshot: { from: "create", input: CUT, preview: false, cut: true },
  page: { from: "create", input: PREVIEW, preview: true, cut: false },
  frame: { from: "frame", input: REVISED },
  bulk: { from: "bulk", input: WHOLE },
} satisfies Record<string, ToolInputNote>;

type Source = keyof typeof SOURCES;

const whole = (input: unknown, revised = false): ToolInputRecord => ({
  input,
  preview: false,
  cut: false,
  revised,
});

const AS_CUT: ToolInputRecord = { input: CUT, preview: false, cut: true, revised: false };
const AS_PREVIEW: ToolInputRecord = { input: PREVIEW, preview: true, cut: false, revised: false };

/** What the record holds after `first` then `second`. A bulk read fills only a preview, a create
 *  never replaces a held whole or a revision, a frame always wins. */
const TABLE: readonly (readonly [Source, Source, ToolInputRecord | undefined])[] = [
  ["live", "live", whole(WHOLE)],
  ["live", "snapshot", whole(WHOLE)],
  ["live", "page", whole(WHOLE)],
  ["live", "frame", whole(REVISED, true)],
  ["live", "bulk", whole(WHOLE)],
  ["snapshot", "live", whole(WHOLE)],
  ["snapshot", "snapshot", AS_CUT],
  ["snapshot", "page", AS_PREVIEW],
  ["snapshot", "frame", whole(REVISED, true)],
  ["snapshot", "bulk", AS_CUT],
  ["page", "live", whole(WHOLE)],
  ["page", "snapshot", AS_CUT],
  ["page", "page", AS_PREVIEW],
  ["page", "frame", whole(REVISED, true)],
  ["page", "bulk", whole(WHOLE)],
  ["frame", "live", whole(REVISED, true)],
  ["frame", "snapshot", whole(REVISED, true)],
  ["frame", "page", whole(REVISED, true)],
  ["frame", "frame", whole(REVISED, true)],
  ["frame", "bulk", whole(REVISED, true)],
  ["bulk", "live", whole(WHOLE)],
  ["bulk", "snapshot", AS_CUT],
  ["bulk", "page", AS_PREVIEW],
  ["bulk", "frame", whole(REVISED, true)],
  ["bulk", "bulk", undefined],
];

const WHOLE_SOURCES: ReadonlySet<Source> = new Set(["live", "frame", "bulk"]);

afterEach(() => {
  forgetToolInputs(CHAT);
});

describe("a tool call's input noted by two sources", () => {
  it("covers every ordered pair of sources", () => {
    const names = Object.keys(SOURCES) as Source[];
    const pairs = new Set(TABLE.map(([a, b]) => `${a}>${b}`));
    expect(pairs.size).toBe(names.length * names.length);
  });

  it.each(TABLE)("%s then %s", (first, second, want) => {
    const call = `${first}-${second}`;
    noteToolInput(CHAT, TURN, call, SOURCES[first]);
    noteToolInput(CHAT, TURN, call, SOURCES[second]);

    const got = toolInputRecord(CHAT, TURN, call);
    expect(got).toEqual(want);
    if (got !== undefined && !got.preview && !got.cut) {
      expect(WHOLE_SOURCES.has(first) || WHOLE_SOURCES.has(second)).toBe(true);
    }
  });
});

describe("a tool call's input the disk cut", () => {
  it("keeps the cut once the bulk read fills a page preview of it", () => {
    noteToolInput(CHAT, TURN, "x", { from: "create", input: PREVIEW, preview: true, cut: true });
    noteToolInput(CHAT, TURN, "x", SOURCES.bulk);

    expect(toolInputRecord(CHAT, TURN, "x")).toEqual({
      input: WHOLE,
      preview: false,
      cut: true,
      revised: false,
    });
  });
});

describe("a tool call's input its result revised", () => {
  it("keeps the result's input, partial, over a later read of the create", () => {
    noteToolInput(CHAT, TURN, "x", SOURCES.live);
    noteToolInput(CHAT, TURN, "x", { from: "result", input: PREVIEW, preview: true, cut: false });
    noteToolInput(CHAT, TURN, "x", SOURCES.live);

    expect(toolInputRecord(CHAT, TURN, "x")).toEqual({
      input: PREVIEW,
      preview: true,
      cut: false,
      revised: true,
    });
  });

  it("lets the bulk read fill the result's preview", () => {
    noteToolInput(CHAT, TURN, "x", { from: "result", input: PREVIEW, preview: true, cut: false });
    noteToolInput(CHAT, TURN, "x", SOURCES.bulk);

    expect(toolInputRecord(CHAT, TURN, "x")).toEqual(whole(WHOLE, true));
  });

  it("keeps the whole revision once a page reads the result's preview again", () => {
    const preview = { from: "result", input: PREVIEW, preview: true, cut: false } as const;
    noteToolInput(CHAT, TURN, "x", preview);
    noteToolInput(CHAT, TURN, "x", SOURCES.bulk);
    noteToolInput(CHAT, TURN, "x", preview);

    expect(toolInputRecord(CHAT, TURN, "x")).toEqual(whole(WHOLE, true));
  });
});

describe("forgetting a tool call's input", () => {
  it("drops one call's record, or every record of a chat", () => {
    noteToolInput(CHAT, TURN, "x", SOURCES.live);
    noteToolInput(CHAT, TURN, "y", SOURCES.live);
    forgetToolInput(CHAT, TURN, "x");
    expect(toolInputRecord(CHAT, TURN, "x")).toBeUndefined();
    expect(toolInputRecord(CHAT, TURN, "y")).toEqual(whole(WHOLE));

    forgetToolInputs(CHAT);
    expect(toolInputRecord(CHAT, TURN, "y")).toBeUndefined();
  });
});
