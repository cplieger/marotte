// The boot snapshot, against REAL IndexedDB and the REAL store: an undecodable record is
// rejected without throwing, and what it paints is superseded by the server's answer.
// `tabs.js` alone is mocked: its graph reaches the DOM strip.

import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type { Session, TabSubject } from "./types.js";
import type { Entry, EntryToolCall, EntryToolResult, TextSpan } from "./wire/types.gen.js";

const m = vi.hoisted(() => ({
  openTabSubjects: vi.fn(),
  paintProvisionalTabs: vi.fn(),
  tabSetVersion: vi.fn(() => 0),
}));

vi.mock("./tabs.js", () => ({
  openTabSubjects: m.openTabSubjects,
  paintProvisionalTabs: m.paintProvisionalTabs,
  tabSetVersion: m.tabSetVersion,
}));

import {
  _resetForTest,
  captureBootSnapshot,
  clearBootSnapshot,
  paintBootSnapshot,
  readBootSnapshot,
  startBootSnapshot,
  type BootSnapshot,
} from "./boot-snapshot.js";
import {
  appendEntry,
  defaultUsage,
  get,
  openTurn,
  setActive,
  setSessions,
  tabStatusFor,
  transcriptStale,
} from "./store.js";
import { isWakingRow } from "./waking-rows.js";

const DB_NAME = "marotte-boot";
const STORE_NAME = "snapshot";
const DB_VERSION = 2;
const RECORD_KEY = "current";

/** The record's own bounds, restated so a fixture can be sized to fall on a known side
 *  of one and so a case can say which bound refused a turn. */
const MAX_BYTES = 96 * 1024;
const MAX_ENTRIES = 80;
const MAX_TOOL_OUTPUT = 256;

function chatTab(id: string, ref: string): TabSubject {
  return { id, kind: "chat", ref, parent: "", pinned: false, owns: true };
}

/** A store row with an EMPTY window: the shape `loadList` builds from a header, before any
 *  page lands. Every fixture below fills the window through the store's own operations. */
function session(id: string, name: string): Session {
  return {
    id,
    name,
    model: "model-x",
    acp_session_id: "acp-1",
    current_mode_id: "default",
    usage: defaultUsage(),
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
  };
}

/** The `turn_open` that opens `turnID` at session-absolute ordinal `n`. `n` is the card's
 *  ordinal, so it rides on the entry rather than on any base the record carries. */
function turnOpen(turnID: string, n: number): Entry {
  return {
    id: `${turnID}-open`,
    turn: turnID,
    kind: "turn_open",
    seq: 0,
    ts: 1,
    payload: { source: "prompt", n, prompt: { id: `p-${turnID}`, text: "ask" } },
  };
}

function sealed(turnID: string, seq: number, kind: Entry["kind"], payload: unknown): Entry {
  return { id: `${turnID}-e${String(seq)}`, turn: turnID, kind, seq, ts: seq + 1, payload };
}

function textEntry(turnID: string, seq: number, text = "answer"): Entry {
  return sealed(turnID, seq, "text", { text });
}

function closeEntry(turnID: string, seq: number): Entry {
  return sealed(turnID, seq, "turn_close", { outcome: "completed" });
}

// `Object.assign` rather than a spread: under `exactOptionalPropertyTypes` a spread of a
// `Partial` widens every required field to include `undefined`, which the target refuses.
function toolCallEntry(turnID: string, seq: number, over: Partial<EntryToolCall> = {}): Entry {
  const base: EntryToolCall = {
    id: `tc-${turnID}-${String(seq)}`,
    title: "Run Command",
    kind: "execute",
    status: "completed",
    ts: 100 + seq,
  };
  return sealed(turnID, seq, "tool_call", Object.assign(base, over));
}

function toolResultEntry(turnID: string, seq: number, over: Partial<EntryToolResult> = {}): Entry {
  const base: EntryToolResult = { status: "completed" };
  return sealed(turnID, seq, "tool_result", Object.assign(base, over));
}

function toolPayload(e: Entry | undefined): EntryToolCall {
  if (e === undefined) {
    throw new Error("the record carried no entry there");
  }
  return e.payload as EntryToolCall;
}

/** Ingest one turn through the store's own operations, so a fixture is the shape the SSE
 *  path produces rather than a hand-built turn map. */
function seedTurn(chatID: string, turnID: string, n: number, body: readonly Entry[]): void {
  openTurn(chatID, turnOpen(turnID, n));
  for (const e of body) {
    appendEntry(chatID, e);
  }
}

/** One settled turn: its header, one reply and its close. Three entries, which is the unit
 *  the record's turn bound is expressed in. */
function settledTurn(chatID: string, turnID: string, n: number): void {
  seedTurn(chatID, turnID, n, [textEntry(turnID, 1), closeEntry(turnID, 2)]);
}

function textBody(turnID: string, count: number, text = "answer"): Entry[] {
  return Array.from({ length: count }, (_unused, i) => textEntry(turnID, i + 1, text));
}

function oneOpenChat(chatID = "c1"): void {
  m.openTabSubjects.mockReturnValue([chatTab("t1", chatID)]);
  setSessions([session(chatID, "One")]);
  setActive(chatID);
}

/** The captured window, asserted PRESENT. A `?? []` fallback would let a null window
 *  satisfy an "these ids are gone" assertion for the wrong reason. */
function capturedWindow(): NonNullable<BootSnapshot["window"]> {
  const win = captureBootSnapshot().window;
  if (win === null) {
    throw new Error("captureBootSnapshot carried no window");
  }
  return win;
}

function row(id: string): Session {
  const s = get(id);
  if (s === undefined) {
    throw new Error(`no store row for ${id}`);
  }
  return s;
}

function snapWindow(chatID: string, entries: readonly Entry[]): BootSnapshot["window"] {
  return { chat_id: chatID, entries };
}

function snapChat(
  id: string,
  over: Partial<BootSnapshot["chats"][number]> = {},
): BootSnapshot["chats"][number] {
  const base: BootSnapshot["chats"][number] = {
    id,
    name: id,
    model: "",
    current_mode_id: "",
    turn_count: 1,
    usage: defaultUsage(),
  };
  return Object.assign(base, over);
}

/**
 * A chat row for a PLANTED record, typed `unknown` as the decoder sees it: a fixture typed
 * into the shape under test would make the boundary test vacuous.
 */
function rawChat(id: string, over: Record<string, unknown> = {}): Record<string, unknown> {
  return {
    id,
    name: id,
    model: "",
    current_mode_id: "",
    turn_count: 1,
    usage: defaultUsage(),
    ...over,
  };
}

/** One styled span over a tool call's output, in the shape the wire carries. */
function span(i: number): TextSpan {
  return { start: i, end: i + 1, fg: 1, bg: -1, attrs: 0 };
}

/**
 * The module's object store, opened separately to plant records; the version never
 * changes, so two connections never block.
 */
async function withStore(
  mode: IDBTransactionMode,
  fn: (store: IDBObjectStore) => IDBRequest,
): Promise<void> {
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    const req = indexedDB.open(DB_NAME, DB_VERSION);
    req.onupgradeneeded = () => {
      if (!req.result.objectStoreNames.contains(STORE_NAME)) {
        req.result.createObjectStore(STORE_NAME);
      }
    };
    req.onsuccess = () => {
      resolve(req.result);
    };
    req.onerror = () => {
      reject(new Error("open failed"));
    };
  });
  try {
    await new Promise<void>((resolve, reject) => {
      const req = fn(db.transaction(STORE_NAME, mode).objectStore(STORE_NAME));
      req.onsuccess = () => {
        resolve();
      };
      req.onerror = () => {
        reject(new Error("request failed"));
      };
    });
  } finally {
    db.close();
  }
}

async function plantRecord(value: unknown): Promise<void> {
  await withStore("readwrite", (s) => s.put(value, RECORD_KEY));
}

beforeEach(async () => {
  vi.useFakeTimers();
  _resetForTest();
  setSessions([]);
  setActive("");
  m.openTabSubjects.mockReturnValue([]);
  await withStore("readwrite", (s) => s.clear());
});

afterEach(() => {
  vi.useRealTimers();
  _resetForTest();
});

describe("readBootSnapshot", () => {
  // A record written before `context_pct` became optional holds an unmeasured zero, so the version upgrade drops it
  // rather than decode it.
  it("drops a record an older store version wrote", async () => {
    _resetForTest();
    await new Promise<void>((resolve, reject) => {
      const del = indexedDB.deleteDatabase(DB_NAME);
      del.onsuccess = () => {
        resolve();
      };
      del.onerror = () => {
        reject(new Error("delete failed"));
      };
    });
    await new Promise<void>((resolve, reject) => {
      const req = indexedDB.open(DB_NAME, 1);
      req.onupgradeneeded = () => {
        req.result
          .createObjectStore(STORE_NAME)
          .put({ tabs: [], chats: [], window: null }, RECORD_KEY);
      };
      req.onsuccess = () => {
        req.result.close();
        resolve();
      };
      req.onerror = () => {
        reject(new Error("open failed"));
      };
    });

    expect(await readBootSnapshot()).toBeNull();
  });

  // An older tab holding version 1 open blocks the upgrade: the boot read skips the hint, and once that tab lets go
  // the same page's connection opens, so a later read sees what was written.
  it("skips the hint while an older tab blocks the upgrade, then uses the connection once it lets go", async () => {
    _resetForTest();
    await new Promise<void>((resolve, reject) => {
      const del = indexedDB.deleteDatabase(DB_NAME);
      del.onsuccess = () => {
        resolve();
      };
      del.onerror = () => {
        reject(new Error("delete failed"));
      };
    });
    const v1 = await new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open(DB_NAME, 1);
      req.onupgradeneeded = () => {
        req.result.createObjectStore(STORE_NAME);
      };
      req.onsuccess = () => {
        resolve(req.result);
      };
      req.onerror = () => {
        reject(new Error("open failed"));
      };
    });

    expect(await readBootSnapshot()).toBeNull();

    v1.close();
    await plantRecord({ tabs: [chatTab("t1", "c1")], chats: [snapChat("c1")], window: null });
    expect((await readBootSnapshot())?.chats).toHaveLength(1);
  });

  it("resolves null when this screen has never been captured", async () => {
    expect(await readBootSnapshot()).toBeNull();
  });

  it("rejects a corrupt record without throwing", async () => {
    await plantRecord("not an object at all");

    expect(await readBootSnapshot()).toBeNull();
  });

  it("rejects a record whose tab set holds a malformed subject", async () => {
    // The container is the right shape and the array is an array; the one subject is
    // missing `pinned`. A container-only check would hand it to the paint.
    await plantRecord({
      tabs: [{ id: "t1", kind: "chat", ref: "c1", parent: "", owns: true }],
      chats: [snapChat("c1")],
      window: null,
    });

    expect(await readBootSnapshot()).toBeNull();
  });

  it("rejects the WHOLE record for one undecodable entry", async () => {
    // STRICT: a dropped entry would leave a `seq` hole in a hint nothing repairs.
    await plantRecord({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1")],
      window: {
        chat_id: "c1",
        entries: [
          turnOpen("turn-1", 1),
          { id: "e1", turn: "turn-1", kind: "narrator", seq: 1, ts: 2, payload: {} },
        ],
      },
    });

    expect(await readBootSnapshot()).toBeNull();
  });

  it("refuses a record carrying no window field at all", async () => {
    // `null` means no chat was active; ABSENT is a foreign record and rejects, painting nothing.
    await plantRecord({ tabs: [chatTab("t1", "c1")], chats: [snapChat("c1")] });

    expect(await readBootSnapshot()).toBeNull();
  });

  it("reads an outcome the vocabulary does not name as ABSENT, not as a rejection", async () => {
    // A union member added later costs nothing: refusing would leave an older build with no
    // first frame.
    await plantRecord({
      tabs: [chatTab("t1", "c1")],
      chats: [rawChat("c1", { last_turn_outcome: "reticulated", updated_at: 5 })],
      window: null,
    });

    const snap = await readBootSnapshot();

    expect(snap?.chats).toHaveLength(1);
    expect(snap?.chats[0]?.last_turn_outcome).toBeUndefined();
    expect(snap?.chats[0]?.updated_at).toBe(5);
  });

  it("reads a non-numeric updated_at as ABSENT rather than carrying it", async () => {
    // One rule covers a wrong TYPE too; `relativeTime` would render NaN from a string.
    await plantRecord({
      tabs: [chatTab("t1", "c1")],
      chats: [rawChat("c1", { last_turn_outcome: "completed", updated_at: "yesterday" })],
      window: null,
    });

    const snap = await readBootSnapshot();

    expect(snap?.chats).toHaveLength(1);
    expect(snap?.chats[0]?.updated_at, "the wrong type reads as absent").toBeUndefined();
    // The sibling field survives, which is what makes this a per-field tolerance rather
    // than a rejection of the record.
    expect(snap?.chats[0]?.last_turn_outcome, "the sibling field").toBe("completed");
  });
});

describe("the capture", () => {
  it("persists the tab set, the open chats and the active transcript", async () => {
    m.openTabSubjects.mockReturnValue([chatTab("t1", "c1")]);
    setSessions([session("c1", "Refactor the boot")]);
    setActive("c1");
    settledTurn("c1", "turn-1", 1);

    startBootSnapshot();
    await vi.advanceTimersByTimeAsync(1_000);

    const snap = await readBootSnapshot();
    expect(snap?.tabs).toEqual([chatTab("t1", "c1")]);
    expect(snap?.chats.map((c) => c.name)).toEqual(["Refactor the boot"]);
    // The count the strip and `has_more` are read against, from the row rather than from
    // the entries the record happened to carry.
    expect(snap?.chats[0]?.turn_count).toBe(1);
    expect(snap?.window?.chat_id).toBe("c1");
    expect(snap?.window?.entries.map((e) => e.kind)).toEqual(["turn_open", "text", "turn_close"]);
  });

  it("writes nothing until the projection has stood still", async () => {
    oneOpenChat();

    startBootSnapshot();
    await vi.advanceTimersByTimeAsync(999);

    // A streaming turn moves the transcript version every frame; a write per frame is a
    // whole-record replace per frame.
    expect(await readBootSnapshot()).toBeNull();
  });

  it("carries the newest three turns and no more", () => {
    oneOpenChat();
    for (const n of [1, 2, 3, 4, 5]) {
      settledTurn("c1", `turn-${String(n)}`, n);
    }

    // FILE order, newest three turns: the walk is newest-first and unshifts, so what the
    // record holds reads the way the transcript renders.
    expect(capturedWindow().entries.map((e) => e.turn)).toEqual([
      "turn-3",
      "turn-3",
      "turn-3",
      "turn-4",
      "turn-4",
      "turn-4",
      "turn-5",
      "turn-5",
      "turn-5",
    ]);
  });

  it("carries no window when the newest turn alone is over the entry cap", () => {
    oneOpenChat();
    // One turn of 100 entries against the 80-entry cap, under the byte budget. The reader lands
    // on its end, which no part of it inside the cap holds.
    const body = textBody("turn-1", 99);
    seedTurn("c1", "turn-1", 1, body);
    expect(JSON.stringify(body).length, "the premise: under the byte budget").toBeLessThan(
      MAX_BYTES,
    );

    const snap = captureBootSnapshot();

    expect(snap.window).toBeNull();
    // The rows and the tab set still paint.
    expect(snap.chats.map((c) => c.id)).toEqual(["c1"]);
  });

  it("carries no window when the newest turn alone is over the byte budget", () => {
    oneOpenChat();
    // 71 entries of ordinary prose: inside the entry cap and past the byte budget, so the
    // refusal is the BYTE bound's rather than the count's.
    const body = textBody("turn-1", 70, "x".repeat(1_500));
    seedTurn("c1", "turn-1", 1, body);
    expect(body.length + 1, "the premise: inside the entry cap").toBeLessThan(MAX_ENTRIES);

    expect(captureBootSnapshot().window).toBeNull();
  });

  it("drops an older turn whole behind a newest turn that fits", () => {
    oneOpenChat();
    seedTurn("c1", "turn-1", 1, textBody("turn-1", 99));
    settledTurn("c1", "turn-2", 2);

    const win = capturedWindow();

    expect(new Set(win.entries.map((e) => e.turn))).toEqual(new Set(["turn-2"]));
    expect(win.entries.map((e) => e.seq)).toEqual([0, 1, 2]);
  });

  it("drops WHOLE turns when the newest three do not fit", () => {
    oneOpenChat();
    // 50 + 20 + 15 against the 80-entry cap: the two newest fit, the oldest goes whole. Uneven
    // so a flat tail slice would disagree.
    for (const [n, size] of [
      [1, 50],
      [2, 20],
      [3, 15],
    ] as const) {
      seedTurn("c1", `turn-${String(n)}`, n, textBody(`turn-${String(n)}`, size - 1));
    }

    const win = capturedWindow();

    // Two whole turns, not an 80-entry tail: a tail would have kept 80, the oldest 45 of
    // them a headerless fragment of turn 1.
    expect(win.entries).toHaveLength(35);
    expect(win.entries[0]?.turn).toBe("turn-2");
    expect(win.entries.map((e) => e.turn)).not.toContain("turn-1");
  });

  it("carries only the chats a tab names", () => {
    m.openTabSubjects.mockReturnValue([chatTab("t1", "c1")]);
    // c2 is a closed chat whose row the store still holds. It is not what this screen was
    // showing.
    setSessions([session("c1", "Open"), session("c2", "Closed")]);

    expect(captureBootSnapshot().chats.map((c) => c.id)).toEqual(["c1"]);
  });

  it("carries the chat's last outcome and the age of it", async () => {
    m.openTabSubjects.mockReturnValue([chatTab("t1", "c1")]);
    setSessions([{ ...session("c1", "One"), last_turn_outcome: "failed", updated_at: 1_700_000 }]);
    setActive("c1");
    settledTurn("c1", "turn-1", 1);

    startBootSnapshot();
    await vi.advanceTimersByTimeAsync(1_000);

    const snap = await readBootSnapshot();
    expect(snap?.chats[0]?.last_turn_outcome).toBe("failed");
    expect(snap?.chats[0]?.updated_at).toBe(1_700_000);
  });

  it("drops the record and stops capturing on a sign-out", async () => {
    oneOpenChat();
    startBootSnapshot();
    await vi.advanceTimersByTimeAsync(1_000);
    expect(await readBootSnapshot()).not.toBeNull();

    await clearBootSnapshot();
    expect(await readBootSnapshot()).toBeNull();

    // Nothing writes it back: a login screen must not re-capture what it covers.
    setActive("c1");
    await vi.advanceTimersByTimeAsync(1_000);
    expect(await readBootSnapshot()).toBeNull();
  });

  /** Holds version 1 open from an older tab, so this page's upgrade blocks until the returned connection closes. */
  async function olderTabHoldsTheStore(): Promise<IDBDatabase> {
    _resetForTest();
    await new Promise<void>((resolve, reject) => {
      const del = indexedDB.deleteDatabase(DB_NAME);
      del.onsuccess = () => {
        resolve();
      };
      del.onerror = () => {
        reject(new Error("delete failed"));
      };
    });
    return new Promise<IDBDatabase>((resolve, reject) => {
      const req = indexedDB.open(DB_NAME, 1);
      req.onupgradeneeded = () => {
        req.result.createObjectStore(STORE_NAME);
      };
      req.onsuccess = () => {
        resolve(req.result);
      };
      req.onerror = () => {
        reject(new Error("open failed"));
      };
    });
  }

  // Flushes while an older tab blocks the upgrade keep no projection each: one write lands once it lets go, the
  // newest state's.
  it("writes once, the newest projection, after a blocked upgrade clears", async () => {
    const v1 = await olderTabHoldsTheStore();
    m.openTabSubjects.mockReturnValue([chatTab("t1", "c1"), chatTab("t2", "c2")]);
    setSessions([session("c1", "One"), session("c2", "Two")]);
    settledTurn("c1", "turn-1", 1);
    settledTurn("c2", "turn-1", 1);
    const put = vi.spyOn(IDBObjectStore.prototype, "put");
    startBootSnapshot();
    for (const id of ["c1", "c2", "c1", "c2"]) {
      setActive(id);
      await vi.advanceTimersByTimeAsync(1_000);
    }

    v1.close();
    await vi.waitFor(() => expect(put).toHaveBeenCalled());
    await vi.advanceTimersByTimeAsync(0);

    expect(put).toHaveBeenCalledTimes(1);
    expect((put.mock.calls[0]?.[0] as BootSnapshot).window?.chat_id).toBe("c2");
    put.mockRestore();
  });

  // A sign-out while the write waits on a blocked upgrade drops it: nothing is written once the older tab lets go.
  it("drops a write waiting on a blocked upgrade at a sign-out", async () => {
    const v1 = await olderTabHoldsTheStore();
    oneOpenChat();
    const put = vi.spyOn(IDBObjectStore.prototype, "put");
    startBootSnapshot();
    await vi.advanceTimersByTimeAsync(1_000);

    const cleared = clearBootSnapshot();
    v1.close();
    await cleared;
    await vi.advanceTimersByTimeAsync(0);

    expect(put).not.toHaveBeenCalled();
    expect(await readBootSnapshot()).toBeNull();
    put.mockRestore();
  });

  it("does not resurrect the record when the page hides after a sign-out", async () => {
    oneOpenChat();
    startBootSnapshot();
    await vi.advanceTimersByTimeAsync(1_000);

    await clearBootSnapshot();
    // The last event a backgrounded PWA gets; after sign-out it must not flush the record back.
    dispatchEvent(new Event("pagehide"));
    await vi.advanceTimersByTimeAsync(0);

    expect(await readBootSnapshot()).toBeNull();
  });

  it("round-trips a snapshot with no active chat, and paints rows with no transcript", async () => {
    m.openTabSubjects.mockReturnValue([chatTab("t1", "c1")]);
    setSessions([session("c1", "One")]);
    setActive("c1");
    settledTurn("c1", "turn-1", 1);
    setActive("");

    startBootSnapshot();
    await vi.advanceTimersByTimeAsync(1_000);

    const snap = await readBootSnapshot();
    // `null` decodes as the VALUE it is, so the rows and the strip still paint.
    expect(snap?.window).toBeNull();
    setSessions([]);
    expect(paintBootSnapshot(snap)).toBe(true);
    expect(row("c1").turns.size).toBe(0);
    expect(row("c1").turn_order).toEqual([]);
  });
});

// A frame can build a chat's row from the server before the snapshot paints; the hint never replaces it.
describe("painting over rows a frame already built", () => {
  it("keeps a held row and adds a hint only for a chat the store lacks", () => {
    const held = {
      ...session("c1", "Held"),
      bot: { state: "active", idle_minutes: 0, rules: 1, rules_version: 1, spec_version: 0 },
    };
    setSessions([held as Session]);
    expect(
      paintBootSnapshot({
        tabs: [chatTab("t1", "c1"), chatTab("t2", "c2")],
        chats: [
          {
            id: "c1",
            name: "Old",
            model: "",
            current_mode_id: "",
            turn_count: 0,
            usage: defaultUsage(),
          },
          {
            id: "c2",
            name: "Two",
            model: "",
            current_mode_id: "",
            turn_count: 0,
            usage: defaultUsage(),
          },
        ],
        window: null,
      }),
    ).toBe(true);
    expect(get("c1"), "the header's row, untouched").toBe(held);
    expect(row("c2").provisional, "a hint for the chat the store lacked").toBe(true);
  });

  it("keeps a held row the snapshot does not name", () => {
    const held = session("c9", "Elsewhere");
    setSessions([held]);
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [
        {
          id: "c1",
          name: "One",
          model: "",
          current_mode_id: "",
          turn_count: 0,
          usage: defaultUsage(),
        },
      ],
      window: null,
    });
    expect(get("c9")).toBe(held);
  });
});

// The BYTE bound, which a count bound cannot stand in for (see SNAPSHOT_MAX_BYTES).
describe("the record's byte budget", () => {
  it("keeps a megabyte turn's record inside the budget", () => {
    oneOpenChat();
    const body = Array.from({ length: 60 }, (_unused, i) =>
      toolCallEntry("turn-1", i + 1, { output: "x".repeat(40_000) }),
    );
    seedTurn("c1", "turn-1", 1, body);

    const snap = captureBootSnapshot();

    // The unbounded projection of this fixture is over a megabyte, so a passing assertion
    // below cannot be an accident of a small fixture.
    expect(JSON.stringify(body).length).toBeGreaterThan(1_000_000);
    expect(JSON.stringify(snap).length).toBeLessThanOrEqual(MAX_BYTES);
    expect(snap.window?.entries.length).toBeGreaterThan(0);
  });

  it("refuses an older turn the running total cannot afford", () => {
    oneOpenChat();
    // Two prose turns totalling exactly the entry cap, so only the cross-turn byte budget
    // refuses the older.
    for (const [n, id] of [
      [1, "turn-1"],
      [2, "turn-2"],
    ] as const) {
      seedTurn("c1", id, n, textBody(id, 39, "x".repeat(1_500)));
    }

    const win = capturedWindow();

    expect(JSON.stringify(win).length).toBeLessThanOrEqual(MAX_BYTES);
    // The NEWEST turn survives whole, which is the half a plain "it is small" assertion
    // would let a record of nothing satisfy.
    expect(win.entries).toHaveLength(40);
    expect(new Set(win.entries.map((e) => e.turn))).toEqual(new Set(["turn-2"]));
  });

  it("truncates a tool call's output and drops the spans that style it", () => {
    oneOpenChat();
    seedTurn("c1", "turn-1", 1, [
      toolCallEntry("turn-1", 1, {
        output: "x".repeat(40_000),
        output_spans: Array.from({ length: 200 }, (_unused, j) => span(j)),
      }),
    ]);

    const call = toolPayload(capturedWindow().entries.at(-1));

    // Truncated, not dropped: an empty output withdraws the disclosure until the server answers.
    expect(call.output).not.toBe("");
    expect((call.output ?? "").length).toBeLessThanOrEqual(MAX_TOOL_OUTPUT);
    expect(call.output_spans).toBeUndefined();
  });

  it("cuts a tool output before an emoji astride the cap, never leaving half of it", () => {
    oneOpenChat();
    seedTurn("c1", "turn-1", 1, [
      toolCallEntry("turn-1", 1, { output: "x".repeat(MAX_TOOL_OUTPUT - 1) + "\u{1F600}tail" }),
    ]);

    const call = toolPayload(capturedWindow().entries.at(-1));

    expect(call.output).toBe("x".repeat(MAX_TOOL_OUTPUT - 1));
  });

  it("cuts a tool input value before an emoji astride the cap", () => {
    oneOpenChat();
    seedTurn("c1", "turn-1", 1, [
      toolCallEntry("turn-1", 1, {
        input: { command: "y".repeat(MAX_TOOL_OUTPUT - 1) + "\u{1F600}tail" },
      }),
    ]);

    const input = toolPayload(capturedWindow().entries.at(-1)).input as
      { command?: string } | undefined;

    expect(input?.command).toBe("y".repeat(MAX_TOOL_OUTPUT - 1));
  });

  it("trims a tool RESULT the same way it trims the call", () => {
    oneOpenChat();
    seedTurn("c1", "turn-1", 1, [
      toolCallEntry("turn-1", 1),
      toolResultEntry("turn-1", 2, {
        output: "x".repeat(40_000),
        output_spans: [span(0)],
      }),
    ]);

    const result = toolPayload(capturedWindow().entries.at(-1));

    // ONE trim for both payloads, because the three fields it touches are the same three
    // on each — a `tool_result` carrying no `input` simply has nothing there to trim.
    expect((result.output ?? "").length).toBeLessThanOrEqual(MAX_TOOL_OUTPUT);
    expect(result.output_spans).toBeUndefined();
  });

  it("keeps the input key the visible claim line renders", () => {
    oneOpenChat();
    seedTurn("c1", "turn-1", 1, [
      toolCallEntry("turn-1", 1, { input: { command: "go test ".repeat(200) } }),
    ]);

    const input = toolPayload(capturedWindow().entries.at(-1)).input as
      { command?: string } | undefined;

    // `.tool-subtitle` renders `input.command` on the visible claim line, so the KEY
    // survives the trim and only its value is cut.
    expect(typeof input?.command).toBe("string");
    expect((input?.command ?? "").length).toBeLessThanOrEqual(MAX_TOOL_OUTPUT);
  });

  it("marks a trimmed input as cut, so an approval card reading the copy says so", () => {
    oneOpenChat();
    seedTurn("c1", "turn-1", 1, [
      toolCallEntry("turn-1", 1, { input: { path: "a.md", content: "y".repeat(1_000) } }),
      toolCallEntry("turn-1", 2, { input: { path: "b.md" } }),
    ]);

    const [cut, whole] = capturedWindow().entries.slice(-2).map(toolPayload);

    expect(cut?.truncated?.input_bytes).toBeGreaterThan(1_000);
    expect(whole?.truncated).toBeUndefined();
  });

  it("carries an entry that holds no tool payload exactly as it arrived", () => {
    oneOpenChat();
    const reply = textEntry("turn-1", 1);
    seedTurn("c1", "turn-1", 1, [reply, closeEntry("turn-1", 2)]);

    // Untrimmed entries ride through by identity, keeping ordinal, lane and `seq` the record's.
    expect(capturedWindow().entries[1]).toBe(reply);
  });
});

describe("paintBootSnapshot", () => {
  it("paints nothing when there is no snapshot", () => {
    expect(paintBootSnapshot(null)).toBe(false);
    expect(m.paintProvisionalTabs).not.toHaveBeenCalled();
  });

  it("paints nothing when the snapshot holds no tabs", () => {
    expect(paintBootSnapshot({ tabs: [], chats: [], window: null })).toBe(false);
    expect(m.paintProvisionalTabs).not.toHaveBeenCalled();
  });

  it("paints the chat rows, then the strip, then the transcript", () => {
    // The ORDER is observed from inside the strip's call; both writes happen either way.
    let nameWhenStripPainted = "";
    m.paintProvisionalTabs.mockImplementation(() => {
      nameWhenStripPainted = get("c1")?.name ?? "";
    });

    const painted = paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1", { name: "Refactor the boot", model: "model-x" })],
      window: snapWindow("c1", [turnOpen("turn-1", 1), textEntry("turn-1", 1)]),
    });

    expect(painted).toBe(true);
    // The rows go in BEFORE the strip: a chat tab's label is read from the store while its
    // row is built.
    expect(nameWhenStripPainted).toBe("Refactor the boot");
    expect(m.paintProvisionalTabs).toHaveBeenCalledWith([chatTab("t1", "c1")]);
    expect(row("c1").turn_order).toEqual(["turn-1"]);
    expect(row("c1").turns.get("turn-1")?.entries).toHaveLength(2);
  });

  it("claims no transcript residency, so the activation refetches the window", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1")],
      window: snapWindow("c1", [turnOpen("turn-1", 1)]),
    });

    // `refreshChatView` fetches on `transcriptStale`, so a painted window must not pass for an
    // answered one.
    expect(transcriptStale(row("c1"))).toBe(true);
  });

  it("records where each carried turn closed, so liveness stays the log's", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1")],
      window: snapWindow("c1", [
        turnOpen("turn-1", 1),
        textEntry("turn-1", 1),
        closeEntry("turn-1", 2),
      ]),
    });

    // `closeAt` is what `hasOpenTurn` reads, so a carried `turn_close` has to seat itself
    // at the paint rather than being re-derived by a scan.
    expect(row("c1").turns.get("turn-1")?.closeAt).toBe(2);
  });

  it("drops a turn whose window does not start at its turn_open", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1")],
      window: snapWindow("c1", [textEntry("turn-1", 1)]),
    });

    // `TurnState`'s invariant is `entries[i].seq === i`, and this record is a hint nothing
    // repairs — the store's own hole path is for a page that has a turn to re-read.
    expect(row("c1").turn_order).toEqual([]);
    expect(row("c1").turns.size).toBe(0);
  });

  it("skips an entry that would leave a seq hole", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1")],
      window: snapWindow("c1", [turnOpen("turn-1", 1), textEntry("turn-1", 2)]),
    });

    // The turn is seated on its header alone: a card with a short body is a card, where a
    // body seated at the wrong index is a transcript claiming something that never happened.
    expect(
      row("c1")
        .turns.get("turn-1")
        ?.entries.map((e) => e.seq),
    ).toEqual([0]);
  });

  it("marks the row a carried wake draws, so the first frame draws its message once", () => {
    const waker: Entry = {
      ...sealed("turn-1", 2, "steer", { text: "Which branch?", origin: "step", step: "ask" }),
      id: "wfmsg-q",
    };
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1", { turn_count: 2 })],
      window: snapWindow("c1", [
        turnOpen("turn-1", 1),
        closeEntry("turn-1", 1),
        waker,
        { ...turnOpen("turn-2", 2), payload: { source: "wire_turn_start", n: 2 } },
        sealed("turn-2", 1, "turn_wake", {
          reason: "step_message",
          steers: [{ id: "wfmsg-q", step: "ask", severity: "warning", text: "Which branch?" }],
        }),
      ]),
    });

    const held = row("c1").turns.get("turn-1")?.entries[2];
    expect(held?.id).toBe("wfmsg-q");
    expect(held !== undefined && isWakingRow(held)).toBe(true);
  });

  it("claims no more turns for a chat carried WHOLE", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1", { turn_count: 1 })],
      window: snapWindow("c1", [turnOpen("turn-1", 1), closeEntry("turn-1", 1)]),
    });

    // `has_more` is the record's own count against what it carried, so a chat holding
    // every turn it has must not claim older ones exist.
    expect(row("c1").has_more).toBe(false);
  });

  it("claims older turns for a window that is a PAGED tail", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1", { turn_count: 40 })],
      window: snapWindow("c1", [turnOpen("turn-40", 40), closeEntry("turn-40", 1)]),
    });

    const painted = row("c1");
    expect(painted.turn_count).toBe(40);
    expect(painted.has_more).toBe(true);
  });

  it("gives the window to the transcript chat and to no other row", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1"), chatTab("t2", "c2")],
      chats: [
        snapChat("c1", { name: "Active", turn_count: 40 }),
        snapChat("c2", { name: "Open, not showing", turn_count: 12 }),
      ],
      window: snapWindow("c1", [turnOpen("turn-40", 40)]),
    });

    expect(row("c1").turn_order).toEqual(["turn-40"]);
    // Every other row is built with no window at all, and `has_more` is derived against
    // that emptiness rather than guessed.
    expect(row("c2").turns.size).toBe(0);
    expect(row("c2").has_more).toBe(true);
  });

  it("carries the last outcome onto the row it paints", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1", { last_turn_outcome: "failed", updated_at: 1_700_000 })],
      window: snapWindow("c1", [turnOpen("turn-1", 1), closeEntry("turn-1", 1)]),
    });

    const painted = row("c1");
    // The header's own statement, verbatim: it is what the strip grades once the chat list
    // lands and drops the provisional mark.
    expect(painted.last_turn_outcome).toBe("failed");
    expect(painted.updated_at).toBe(1_700_000);
  });

  it("paints a hinted row's recorded outcome: a hint states no liveness, so it reads idle", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1", { last_turn_outcome: "failed" })],
      window: snapWindow("c1", [turnOpen("turn-1", 1), closeEntry("turn-1", 1)]),
    });

    const painted = row("c1");
    expect(painted.name, "the row was painted").toBe("c1");
    expect(tabStatusFor(painted), "the dot").toBe("failed");
  });

  it("is replaced whole by the server's own chat list", () => {
    paintBootSnapshot({
      tabs: [chatTab("t1", "c1")],
      chats: [snapChat("c1", { name: "Stale name" })],
      window: snapWindow("c1", [turnOpen("turn-1", 1)]),
    });

    // What `loadList` does when it lands.
    setSessions([session("c1", "The name the server holds")]);

    expect(get("c1")?.name).toBe("The name the server holds");
  });
});
