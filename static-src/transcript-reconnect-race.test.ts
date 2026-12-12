// A reconnect onto a running turn, in the order the field capture of 2026-11-19 recorded: the
// boot window holds the turn short, drained live frames reach the store before the page and the
// range read answer, and tool_progress names calls the window does not hold yet. The store,
// the loader and the entry handlers are real; only the two reads are scripted.
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";

import type * as ApiClient from "./api-client.js";
import type { Entry, ToolProgressPayload } from "./wire/types.gen.js";
import type { ChatHeader, PermissionNeededPayload, Session, TurnState } from "./types.js";

const api = vi.hoisted(() => ({ getTyped: vi.fn() }));

vi.mock("./api-client.js", async (importOriginal) => {
  const orig = await importOriginal<typeof ApiClient>();
  const { orErrorOver } = await import("./__test-helpers__/api-result.js");
  return { ...orig, apiGetTyped: api.getTyped, apiGetTypedOrError: orErrorOver(api.getTyped) };
});

import "./handlers/entries.js";
import { dispatch } from "./bus.js";
import {
  setSessions,
  setActive,
  get,
  defaultUsage,
  registerTurnRepair,
  removeChat,
  evictChatMessages,
} from "./store.js";
import { loadMessages, loadOlderTurns, requestTurnRange } from "./store-load.js";
import { buildPermissionCard, refreshPermissionCard } from "./permission.js";
import {
  ensureToolCallSig,
  peekToolCallSig,
  clearAllEntrySigs,
  toolCallSigs,
  toolCallSigKey,
  forgetRunningToolCall,
  noteToolInput,
  toolInputRecord,
} from "./store-signals.js";
import { payloadOf } from "./turns.js";
import { toolResultID } from "./entry-ids.js";
import { _resetForTest as resetVersions } from "./subject-versions.js";
import { IDLE_RUN } from "./run-order.js";
import { nextRev } from "./__test-helpers__/liveness.js";
import { clearSilence, silenceMsFor } from "./silence.js";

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
  clearSilence();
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

  it("asks again for an entry that arrived while the repair was out and its answer did not cover", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    const log = [OPEN, ...[1, 2, 3, 4, 5, 6].map(text)];

    send("entry_appended", { entry: log[5] });
    expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${TURN}?after=2`]);
    // The server sampled the answer at 5; 6 lands before that answer does.
    send("entry_appended", { entry: log[6] });
    take("range").answer(rangeBody(log.slice(3, 6)));

    await vi.waitFor(() => {
      expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${TURN}?after=5`]);
    });
    expect(heldSeqs()).toEqual([0, 1, 2, 3, 4, 5]);
    expect(get(CHAT)?.residency).toBe("partial");

    take("range").answer(rangeBody(log.slice(6)));
    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3, 4, 5, 6]);
    });
    expect(get(CHAT)?.residency).toBe("loaded");
  });

  it("settles a running card whose result the range read recovered", async () => {
    setSessions([session([OPEN, text(1), text(2), runningCall()])]);
    setActive(CHAT);
    expect(mountedOutput()).toBeUndefined();
    send("tool_progress", progress("one\n"));
    expect(peekToolCallSig(CHAT, TURN, CALL)?.output).toBe("one\n");
    const result = entry(
      4,
      "tool_result",
      { status: "completed", output: "one\ndone\n" },
      toolResultID(CALL),
    );

    send("entry_appended", { entry: text(6) });
    take("range").answer(rangeBody([result, text(5), text(6)]));

    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3, 4, 5, 6]);
    });
    const shown = peekToolCallSig(CHAT, TURN, CALL);
    expect(shown?.status).toBe("completed");
    expect(shown?.output).toBe("one\ndone\n");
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

describe("an approval asked about a call painted from the boot snapshot", () => {
  const GAP =
    "Part of this tool's input is too large to show. Deny it unless you can vouch for all of it.";
  const whole = { path: "a.md", text: "z".repeat(6 * 1024) };
  const bulkPath = `/api/chats/${CHAT}/turns/${TURN}/tools/${CALL}`;

  function writeCall(input: unknown, marks: object): Entry {
    return entry(
      3,
      "tool_call",
      { id: CALL, title: "Write a.md", kind: "edit", status: "pending", input, ...marks },
      CALL,
    );
  }

  const writeAsk: PermissionNeededPayload = {
    request_id: 1,
    title: "Write a.md",
    kind: "edit",
    tool_call_id: CALL,
    options: [{ option_id: "a", name: "Allow", kind: "allow_once" }],
  };

  /** The live create cut to 256 characters by the boot snapshot, an approval card on it, then the
   *  page's create with `text` dropped at its member limit. */
  async function cardAfterPage(): Promise<HTMLElement> {
    const cut = { path: "a.md", text: `${whole.text.slice(0, 256)}…` };
    setSessions([
      session([
        OPEN,
        text(1),
        text(2),
        writeCall(cut, { truncated: { input_bytes: JSON.stringify(whole).length } }),
      ]),
    ]);
    setActive(CHAT);
    const card = buildPermissionCard(CHAT, writeAsk, vi.fn());
    expect(card.querySelector(".approval-input-gap")?.textContent).toBe(GAP);

    const page = loadMessages(CHAT);
    take("page").answer(
      pageBody([OPEN, text(1), text(2), writeCall({ path: "a.md" }, { has_full: true })]),
    );
    await page;
    refreshPermissionCard(card);
    return card;
  }

  function bulkRead(): Read {
    const read = reads.find((r) => r.path === bulkPath);
    if (read === undefined) {
      throw new Error(`no bulk read: ${reads.map((r) => r.path).join(", ")}`);
    }
    reads.splice(reads.indexOf(read), 1);
    return read;
  }

  it("keeps saying part of the input is missing until the whole input lands", async () => {
    const card = await cardAfterPage();

    expect(card.querySelector(".approval-input")?.textContent).toBe('{\n  "path": "a.md"\n}');
    expect(card.querySelector(".approval-input-gap")?.textContent).toBe(GAP);

    bulkRead().answer({ id: CALL, input: whole });
    await vi.waitFor(() => {
      expect(card.querySelector(".approval-input")?.textContent).toBe(
        JSON.stringify(whole, null, 2),
      );
    });
    expect(card.querySelector(".approval-input-gap")).toBeNull();
  });

  it("shows a frame's input revised while the whole input was being read", async () => {
    const card = await cardAfterPage();
    const read = bulkRead();
    const revised = { path: "a.md", text: "revised" };

    send("tool_progress", { turn: TURN, tool_call_id: CALL, input: revised });
    refreshPermissionCard(card);
    read.answer({ id: CALL, input: whole });
    await new Promise((resolve) => setTimeout(resolve, 0));
    refreshPermissionCard(card);

    expect(card.querySelector(".approval-input")?.textContent).toBe(
      JSON.stringify(revised, null, 2),
    );
    expect(card.querySelector(".approval-input-gap")).toBeNull();
  });

  function allowLabel(card: HTMLElement): string | null | undefined {
    return card.querySelector(".approval-actions .confirm-allow")?.textContent;
  }

  function expectWhole(card: HTMLElement): void {
    expect(card.querySelector(".approval-input")?.textContent).toBe(JSON.stringify(whole, null, 2));
    expect(card.querySelector(".approval-input-gap")).toBeNull();
    expect(allowLabel(card)).toBe("Allow");
  }

  /** The whole input lands, then the call's last view disposes (its signal and running value
   *  go) and a page reads the call's preview again. */
  async function rereadAfterWhole(card: HTMLElement): Promise<void> {
    bulkRead().answer({ id: CALL, input: whole });
    await vi.waitFor(() => {
      expectWhole(card);
    });
    toolCallSigs.clear(toolCallSigKey(CHAT, TURN, CALL));
    forgetRunningToolCall(CHAT, TURN, CALL);
    const page = loadMessages(CHAT);
    take("page").answer(
      pageBody([OPEN, text(1), text(2), writeCall({ path: "a.md" }, { has_full: true })]),
    );
    await page;
    refreshPermissionCard(card);
  }

  it("says its allow lacks the whole input until the whole input lands", async () => {
    const card = await cardAfterPage();
    expect(allowLabel(card)).toBe("Allow anyway");

    bulkRead().answer({ id: CALL, input: whole });
    await vi.waitFor(() => {
      expectWhole(card);
    });
  });

  it("keeps the whole input once a page reads the call's preview again", async () => {
    const card = await cardAfterPage();

    await rereadAfterWhole(card);

    expectWhole(card);
    expect(reads.map((r) => r.path)).not.toContain(bulkPath);
  });

  it("keeps the whole input of a page-loaded call once a page reads its preview again", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    const first = loadMessages(CHAT);
    take("page").answer(
      pageBody([OPEN, text(1), text(2), writeCall({ path: "a.md" }, { has_full: true })]),
    );
    await first;
    const card = buildPermissionCard(CHAT, writeAsk, vi.fn());
    expect(card.querySelector(".approval-input-gap")?.textContent).toBe(GAP);

    await rereadAfterWhole(card);

    expectWhole(card);
    expect(reads.map((r) => r.path)).not.toContain(bulkPath);
  });

  it("states the gap and asks for the whole input again once the window is evicted and read again", async () => {
    const card = await cardAfterPage();
    bulkRead().answer({ id: CALL, input: whole });
    await vi.waitFor(() => {
      expectWhole(card);
    });

    evictChatMessages(CHAT);
    const page = loadMessages(CHAT);
    take("page").answer(
      pageBody([OPEN, text(1), text(2), writeCall({ path: "a.md" }, { has_full: true })]),
    );
    await page;
    refreshPermissionCard(card);

    expect(card.querySelector(".approval-input")?.textContent).toBe('{\n  "path": "a.md"\n}');
    expect(card.querySelector(".approval-input-gap")?.textContent).toBe(GAP);
    expect(allowLabel(card)).toBe("Allow anyway");
    bulkRead().answer({ id: CALL, input: whole });
    await vi.waitFor(() => {
      expectWhole(card);
    });
  });

  const ABSENT = "This tool's input has not loaded. Deny it unless you can vouch for it.";

  it("says the input has not loaded while the chat holds no record of the call", () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    const card = buildPermissionCard(CHAT, writeAsk, vi.fn());

    expect(card.querySelector(".approval-input")).toBeNull();
    expect(card.querySelector(".approval-input-gap")?.textContent).toBe(ABSENT);
    expect(allowLabel(card)).toBe("Allow anyway");

    send("entry_appended", { entry: writeCall(whole, {}) });
    refreshPermissionCard(card);

    expectWhole(card);
  });

  it("says the input has not loaded for a chat whose row is not held", () => {
    const card = buildPermissionCard(CHAT, writeAsk, vi.fn());

    expect(card.querySelector(".approval-input-gap")?.textContent).toBe(ABSENT);
    expect(allowLabel(card)).toBe("Allow anyway");
  });

  it("keeps a plain allow for an ask that names no tool call", () => {
    const { tool_call_id: _id, ...unnamed } = writeAsk;
    const card = buildPermissionCard(CHAT, unnamed, vi.fn());

    expect(card.querySelector(".approval-input-gap")).toBeNull();
    expect(allowLabel(card)).toBe("Allow");
  });

  it("asks for the whole input again on the refill after a failed read", async () => {
    const card = await cardAfterPage();
    bulkRead().answer(null);
    await new Promise((resolve) => setTimeout(resolve, 0));
    expect(reads.map((r) => r.path)).not.toContain(bulkPath);

    refreshPermissionCard(card);

    bulkRead().answer({ id: CALL, input: whole });
    await vi.waitFor(() => {
      expectWhole(card);
    });
  });
});

describe("tool_progress for a held call no card has mounted yet", () => {
  it("shows every frame on the card that mounts after them", () => {
    setSessions([session([OPEN, text(1), text(2), runningCall()])]);
    setActive(CHAT);

    send("tool_progress", progress("one\n"));
    send("tool_progress", progress("two\n"));

    expect(mountedOutput()).toBe("one\ntwo\n");
  });

  it("keeps the folded output when the last card showing it is disposed and mounts again", () => {
    setSessions([session([OPEN, text(1), text(2), runningCall()])]);
    setActive(CHAT);
    expect(mountedOutput()).toBeUndefined();
    send("tool_progress", progress("one\n"));
    // The parked view's eviction disposes the call's last card, which clears its signal.
    toolCallSigs.clear(toolCallSigKey(CHAT, TURN, CALL));

    expect(mountedOutput()).toBe("one\n");
    send("tool_progress", progress("two\n"));
    expect(peekToolCallSig(CHAT, TURN, CALL)?.output).toBe("one\ntwo\n");
  });

  it("settles to the result alone once the result is held", () => {
    setSessions([session([OPEN, text(1), text(2), runningCall()])]);
    setActive(CHAT);
    send("tool_progress", progress("one\n"));
    send("entry_appended", {
      entry: entry(4, "tool_result", { status: "completed", output: "done\n" }, toolResultID(CALL)),
    });
    toolCallSigs.clear(toolCallSigKey(CHAT, TURN, CALL));

    expect(mountedOutput()).toBeUndefined();
  });
});

describe("tool_progress that arrives before its chat's row", () => {
  it("folds the frames once the row arrives holding the call", () => {
    setSessions([]);
    send("tool_progress", progress("one\n"));

    setSessions([session([OPEN, text(1), text(2), runningCall()])]);
    setActive(CHAT);
    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(2), runningCall()]));

    return page.then(() => {
      expect(mountedOutput()).toBe("one\n");
    });
  });

  it("folds the frames once the range read seats the call after the row arrives", async () => {
    setSessions([]);
    send("tool_progress", progress("one\n"));
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);

    take("range").answer(rangeBody([OPEN, text(1), text(2), runningCall()]));

    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3]);
    });
    expect(mountedOutput()).toBe("one\n");
  });
});

describe("held tool_progress when its chat leaves", () => {
  async function seatCallByPage(): Promise<void> {
    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(2), runningCall()]));
    await page;
  }

  it("drops the frames when the list no longer names the chat", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    send("tool_progress", progress("one\n"));

    setSessions([]);
    setSessions([session([OPEN, text(1), text(2)])]);
    await seatCallByPage();

    expect(mountedOutput()).toBeUndefined();
  });

  it("drops the frames of a chat removed before its row arrived", async () => {
    setSessions([]);
    send("tool_progress", progress("one\n"));

    removeChat(CHAT);
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    await seatCallByPage();

    expect(mountedOutput()).toBeUndefined();
  });
});

describe("a call's silence stamp when no card ever mounted it", () => {
  it("is forgotten when a live append settles the call", () => {
    setSessions([session([OPEN, text(1), text(2), runningCall()])]);
    setActive(CHAT);
    send("tool_progress", progress("one\n"));
    expect(silenceMsFor(CHAT, CALL)).toBeDefined();

    send("entry_appended", {
      entry: entry(4, "tool_result", { status: "completed" }, toolResultID(CALL)),
    });

    expect(silenceMsFor(CHAT, CALL)).toBeUndefined();
  });

  it("is forgotten when a range read settles the call", async () => {
    setSessions([session([OPEN, text(1), text(2), runningCall()])]);
    setActive(CHAT);
    send("tool_progress", progress("one\n"));
    send("entry_appended", { entry: text(6) });

    take("range").answer(
      rangeBody([
        entry(4, "tool_result", { status: "completed" }, toolResultID(CALL)),
        text(5),
        text(6),
      ]),
    );

    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3, 4, 5, 6]);
    });
    expect(silenceMsFor(CHAT, CALL)).toBeUndefined();
  });
});

describe("tool_progress for a call an older page seats", () => {
  const OLD = "t0";

  function old(seq: number, kind: Entry["kind"], payload: unknown, id?: string): Entry {
    return { id: id ?? `${OLD}-e${String(seq)}`, turn: OLD, kind, seq, ts: seq + 1, payload };
  }

  it("folds the frames before a later one, so the delayed range read appends nothing", async () => {
    const oldTurn = [
      old(0, "turn_open", { source: "prompt", n: 1 }),
      old(1, "tool_call", { id: CALL, title: "ls", kind: "execute", status: "in_progress" }, CALL),
    ];
    const newest = session([{ ...OPEN, payload: { source: "prompt", n: 2 } }]);
    setSessions([{ ...newest, turn_count: 2, has_more: true }]);
    setActive(CHAT);
    const frame = (delta: string): ToolProgressPayload => ({
      turn: OLD,
      tool_call_id: CALL,
      output_delta: delta,
    });

    send("tool_progress", frame("one\n"));
    expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${OLD}`]);
    const older = loadOlderTurns(CHAT);
    take("page").answer(pageBody(oldTurn));
    await older;
    send("tool_progress", frame("two\n"));
    take("range").answer(rangeBody(oldTurn));
    await new Promise((resolve) => setTimeout(resolve, 0));

    const call = payloadOf(oldTurn[1] as Entry, "tool_call");
    if (call === undefined) {
      throw new Error("no tool_call");
    }
    expect(ensureToolCallSig(CHAT, OLD, CALL, call).peek().output).toBe("one\ntwo\n");
  });
});

describe("a page hole the live appends already filled", () => {
  it("asks no range read and keeps the window trusted when the merged turn holds every refused entry", async () => {
    setSessions([session([OPEN, text(1), text(2), text(3)])]);
    setActive(CHAT);

    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(3)]));
    await page;

    expect(heldSeqs()).toEqual([0, 1, 2, 3]);
    expect(rangeReads()).toEqual([]);
    expect(get(CHAT)?.residency).toBe("loaded");
  });

  it("asks only for the suffix the merged turn still lacks", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);

    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(3), text(4)]));
    await page;

    expect(heldSeqs()).toEqual([0, 1, 2]);
    expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${TURN}?after=2`]);
    expect(get(CHAT)?.residency).toBe("partial");
  });
});

describe("a page hole on a turn whose repair is out", () => {
  it("asks again for the refused entry the out repair's answer did not reach", async () => {
    setSessions([session([OPEN, text(1), text(2)])]);
    setActive(CHAT);
    send("entry_appended", { entry: text(5) });
    expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${TURN}?after=2`]);

    // The page holds 6; the repair's answer was sampled before 6 sealed.
    const page = loadMessages(CHAT);
    take("page").answer(pageBody([OPEN, text(1), text(2), text(4), text(5), text(6)]));
    await page;
    take("range").answer(rangeBody([3, 4, 5].map(text)));

    await vi.waitFor(() => {
      expect(rangeReads()).toEqual([`/api/chats/${CHAT}/turns/${TURN}?after=5`]);
    });
    take("range").answer(rangeBody([text(6)]));
    await vi.waitFor(() => {
      expect(heldSeqs()).toEqual([0, 1, 2, 3, 4, 5, 6]);
    });
    expect(get(CHAT)?.residency).toBe("loaded");
  });
});

describe("a newest page that does not reach the held turns", () => {
  const OLD = "t0";
  const NEW = "t2";

  it("forgets the input records of the held turns it drops", async () => {
    const oldOpen: Entry = { ...OPEN, id: `${OLD}-e0`, turn: OLD };
    const oldCall: Entry = { ...runningCall(), turn: OLD, seq: 1 };
    const held = session([OPEN, text(1)]);
    held.turns.set(OLD, { entries: [oldOpen, oldCall], openEntries: new Map() });
    setSessions([{ ...held, turn_order: [OLD, TURN], turn_count: 2 }]);
    setActive(CHAT);
    noteToolInput(CHAT, OLD, CALL, { from: "frame", input: { command: "ls" } });

    const page = loadMessages(CHAT);
    const newOpen: Entry = {
      ...OPEN,
      id: `${NEW}-e0`,
      turn: NEW,
      payload: { source: "prompt", n: 3 },
    };
    take("page").answer({ ...(pageBody([newOpen]) as object), has_more: true });
    await page;

    expect(get(CHAT)?.turn_order).toEqual([NEW]);
    expect(toolInputRecord(CHAT, OLD, CALL)).toBeUndefined();
  });
});
