// A reconnect onto a running turn, in the order the field capture of 2026-11-19 recorded: the
// boot window holds the turn short, drained live frames reach the store before the page and the
// range read answer, and tool_progress names calls the window does not hold yet. The store,
// the loader and the entry handlers are real; only the two reads are scripted.
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";

import type * as ApiClient from "./api-client.js";
import type { Entry, ToolProgressPayload } from "./wire/types.gen.js";
import type { ChatHeader, Session, TurnState } from "./types.js";

const api = vi.hoisted(() => ({ getTyped: vi.fn() }));

vi.mock("./api-client.js", async (importOriginal) => {
  const orig = await importOriginal<typeof ApiClient>();
  const { orErrorOver } = await import("./__test-helpers__/api-result.js");
  return { ...orig, apiGetTyped: api.getTyped, apiGetTypedOrError: orErrorOver(api.getTyped) };
});

import "./handlers/entries.js";
import { dispatch } from "./bus.js";
import { setSessions, setActive, get, defaultUsage, registerTurnRepair } from "./store.js";
import { loadMessages, requestTurnRange } from "./store-load.js";
import {
  ensureToolCallSig,
  peekToolCallSig,
  clearAllEntrySigs,
  toolCallSigs,
  toolCallSigKey,
} from "./store-signals.js";
import { payloadOf } from "./turns.js";
import { toolResultID } from "./entry-ids.js";
import { _resetForTest as resetVersions } from "./subject-versions.js";
import { IDLE_RUN } from "./run-order.js";
import { nextRev } from "./__test-helpers__/liveness.js";

const CHAT = "c";
const TURN = "t1";
const CALL = "run_command_1";

function entry(seq: number, kind: Entry["kind"], payload: unknown, id?: string): Entry {
  return { id: id ?? `${TURN}-e${String(seq)}`, turn: TURN, kind, seq, ts: seq + 1, payload };
}

function text(seq: number): Entry {
  return entry(seq, "text", { text: `t${String(seq)}` });
}

const OPEN = entry(0, "turn_open", { source: "prompt", n: 1 });

function header(): ChatHeader {
  return {
    id: CHAT,
    name: CHAT,
    run: IDLE_RUN,
    usage: defaultUsage(),
    created_at: 1,
    updated_at: 2,
    turn_count: 1,
  };
}

function session(held: readonly Entry[]): Session {
  const turn: TurnState = { entries: [...held], openEntries: new Map() };
  return {
    id: CHAT,
    name: CHAT,
    model: "",
    acp_session_id: "",
    current_mode_id: "",
    supervised_mode: false,
    usage: defaultUsage(),
    turns: new Map([[TURN, turn]]),
    turn_order: [TURN],
    turn_count: 1,
    has_more: false,
    working_label: "Thinking",
    residency: "loaded",
  };
}

/** One scripted read: the test decides when, and with what, it answers. */
interface Read {
  readonly path: string;
  answer(body: unknown): void;
}

let reads: Read[] = [];

function rangeReads(): string[] {
  return reads.map((r) => r.path).filter((p) => p.includes("/turns/"));
}

function pageBody(entries: readonly Entry[]): unknown {
  return {
    chat: header(),
    entries,
    open_entries: [],
    has_more: false,
    live: true,
    live_rev: nextRev(),
    subject: [],
    draft: "",
  };
}

function rangeBody(entries: readonly Entry[]): unknown {
  return { entries, open_entries: [], subject: [] };
}

/** The oldest read of that kind still out: the page is the chat's own path, the range read its turn's. */
function take(kind: "page" | "range"): Read {
  const at = reads.findIndex((r) => r.path.includes("/turns/") === (kind === "range"));
  const read = reads[at];
  if (read === undefined) {
    throw new Error(`no ${kind} read: ${reads.map((r) => r.path).join(", ")}`);
  }
  reads.splice(at, 1);
  return read;
}

/** The output a card mounting now paints: a card seeds its signal from the call's entry, and an
 *  existing signal wins (`ensureToolCallSig`). */
function mountedOutput(): string | undefined {
  const held = get(CHAT)
    ?.turns.get(TURN)
    ?.entries.find((e) => e.id === CALL);
  const call = held === undefined ? undefined : payloadOf(held, "tool_call");
  if (call === undefined) {
    throw new Error("the window holds no tool_call");
  }
  return ensureToolCallSig(CHAT, TURN, CALL, call).peek().output;
}

/** The call as the server's reads answer it while it runs: the create, with no live progress. */
function runningCall(): Entry {
  return entry(
    3,
    "tool_call",
    { id: CALL, title: "ls", kind: "execute", status: "in_progress" },
    CALL,
  );
}

function send(type: "entry_appended" | "tool_progress", payload: unknown): void {
  dispatch({ type, chat_id: CHAT, payload });
}

function progress(delta: string): ToolProgressPayload {
  return { turn: TURN, tool_call_id: CALL, output_delta: delta };
}

function heldSeqs(): number[] {
  return (
    get(CHAT)
      ?.turns.get(TURN)
      ?.entries.map((e) => e.seq) ?? []
  );
}

let warn: ReturnType<typeof vi.spyOn>;

beforeEach(() => {
  reads = [];
  resetVersions();
  clearAllEntrySigs();
  // Not among the entry signals above, and `applyToolProgress` folds onto one left by a case before.
  toolCallSigs.clear(toolCallSigKey(CHAT, TURN, CALL));
  api.getTyped.mockReset();
  api.getTyped.mockImplementation(
    (path: string) =>
      new Promise((resolve) => {
        reads.push({ path, answer: resolve });
      }),
  );
  registerTurnRepair(requestTurnRange);
  warn = vi.spyOn(console, "warn");
});

afterEach(async () => {
  // A read left out would hold its (chat, turn) key and swallow the next case's ask.
  for (const r of reads.splice(0)) {
    r.answer(null);
  }
  await vi.waitFor(() => {
    expect(api.getTyped.mock.results.every((r) => r.type === "return")).toBe(true);
  });
  await new Promise((resolve) => setTimeout(resolve, 0));
  warn.mockRestore();
  registerTurnRepair(() => undefined);
  setSessions([]);
});

describe("a range answer that races the page and the live appends", () => {
  it("seats the whole turn and marks no gap when the page filled the answer's head", async () => {
    // The boot window holds 0..2; the log holds 0..8, and 6 is the first live append.
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    const log = [OPEN, ...[1, 2, 3, 4, 5, 6, 7, 8].map(text)];

    send("entry_appended", { entry: log[6] });
    expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${TURN}?after=2`]);

    // The page was read before 6 sealed, and lands while the range read is out.
    const page = loadMessages(CHAT);
    take("page").answer(pageBody(log.slice(0, 6)));
    await page;
    expect(heldSeqs()).toEqual([0, 1, 2, 3, 4, 5]);

    take("range").answer(rangeBody(log.slice(3)));

    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3, 4, 5, 6, 7, 8]);
    });
    expect(warn).not.toHaveBeenCalledWith(expect.stringContaining("left a gap"));
    expect(get(CHAT)?.residency).toBe("loaded");
    expect(rangeReads()).toEqual([]);
  });
});

describe("tool_progress for a call the window does not hold yet", () => {
  it("keeps the frames and folds them once the call's tool_call seats", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);

    send("tool_progress", progress("one\n"));
    send("tool_progress", progress("two\n"));
    expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${TURN}`]);

    take("range").answer(rangeBody([OPEN, text(1), text(2), runningCall()]));

    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3]);
    });
    expect(mountedOutput()).toBe("one\ntwo\n");

    send("tool_progress", progress("three\n"));
    expect(peekToolCallSig(CHAT, TURN, CALL)?.output).toBe("one\ntwo\nthree\n");
    expect(warn).not.toHaveBeenCalledWith(expect.stringContaining("holds no call"));
  });

  it("folds them when the tool_call arrives as a live append", () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);

    send("tool_progress", progress("one\n"));
    send("entry_appended", { entry: runningCall() });

    expect(mountedOutput()).toBe("one\n");
  });

  it("folds them when the page seats the call", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);

    send("tool_progress", progress("one\n"));
    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(2), runningCall()]));
    await page;
    take("range").answer(null);

    expect(mountedOutput()).toBe("one\n");
  });

  it("keeps the folded output when the page answers after the range read seated the call", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);

    send("tool_progress", progress("one\n"));
    send("tool_progress", progress("two\n"));
    take("range").answer(rangeBody([OPEN, text(1), text(2), runningCall()]));
    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3]);
    });
    expect(mountedOutput()).toBe("one\ntwo\n");

    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(2), runningCall()]));
    await page;

    expect(mountedOutput()).toBe("one\ntwo\n");
  });

  it("keeps the folded output when the page answers after a live append seated the call", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);

    send("tool_progress", progress("one\n"));
    send("entry_appended", { entry: runningCall() });
    send("tool_progress", progress("two\n"));
    expect(mountedOutput()).toBe("one\ntwo\n");

    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(2), runningCall()]));
    await page;

    expect(mountedOutput()).toBe("one\ntwo\n");
  });

  it("drops the frames once the call's result is held, so a settled card is not repainted", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    const result = entry(
      4,
      "tool_result",
      { status: "completed", output: "done\n" },
      toolResultID(CALL),
    );

    send("tool_progress", progress("one\n"));
    take("range").answer(rangeBody([OPEN, text(1), text(2), runningCall(), result]));

    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3, 4]);
    });
    expect(mountedOutput() ?? "").not.toContain("one");

    send("tool_progress", progress("late\n"));
    expect(mountedOutput() ?? "").not.toContain("late");
  });
});

describe("a running call's card painted from the boot snapshot", () => {
  const command = `echo ${"x".repeat(600)}`;

  /** The running create as `boot-snapshot.ts` stores it: top-level input strings cut to 256
   *  characters, with the cut marked. */
  function snapshotCall(truncated: { input_bytes: number }): Entry {
    return entry(
      3,
      "tool_call",
      {
        id: CALL,
        title: "shell",
        kind: "execute",
        status: "in_progress",
        input: { command: `${command.slice(0, 256)}…` },
        truncated,
      },
      CALL,
    );
  }

  function pageCall(input: unknown, truncated?: { input_bytes: number }): Entry {
    return entry(
      3,
      "tool_call",
      {
        id: CALL,
        title: "shell",
        kind: "execute",
        status: "in_progress",
        input,
        ...(truncated !== undefined && { truncated }),
      },
      CALL,
    );
  }

  function mountFromSnapshot(truncated: { input_bytes: number }): void {
    const call = snapshotCall(truncated);
    setSessions([session([OPEN, text(1), text(2), call])]);
    setActive(CHAT);
    const payload = payloadOf(call, "tool_call");
    if (payload === undefined) {
      throw new Error("no tool_call payload");
    }
    ensureToolCallSig(CHAT, TURN, CALL, payload);
  }

  async function landPage(call: Entry): Promise<void> {
    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(2), call]));
    await page;
  }

  it("shows the page's whole input and keeps the output folded before the page", async () => {
    mountFromSnapshot({ input_bytes: command.length + 15 });
    send("tool_progress", progress("one\n"));

    await landPage(pageCall({ command }));

    const shown = peekToolCallSig(CHAT, TURN, CALL);
    expect(shown?.input).toEqual({ command });
    expect(shown?.truncated).toBeUndefined();
    expect(shown?.output).toBe("one\n");
  });

  it("shows the page's input when the server had already cut the create", async () => {
    const stored = { command: command.slice(0, 400) };
    mountFromSnapshot({ input_bytes: 9000 });

    await landPage(pageCall(stored, { input_bytes: 9000 }));

    const shown = peekToolCallSig(CHAT, TURN, CALL);
    expect(shown?.input).toEqual(stored);
    expect(shown?.truncated).toEqual({ input_bytes: 9000 });
  });

  it("keeps an input a frame revised over the page's create", async () => {
    mountFromSnapshot({ input_bytes: command.length + 15 });
    const revised = { command: "echo revised" };
    send("tool_progress", { ...progress("one\n"), input: revised });

    await landPage(pageCall({ command }));

    const shown = peekToolCallSig(CHAT, TURN, CALL);
    expect(shown?.input).toEqual(revised);
    expect(shown?.truncated).toBeUndefined();
    expect(shown?.output).toBe("one\n");
  });
});
