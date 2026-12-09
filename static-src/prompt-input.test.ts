// Prompt-input history cycling: the draft round trip. The defect these pin (issue #956): ArrowDown
// read the saved draft AFTER exitCycling() had zeroed it, so returning to the draft emptied the box
// while Escape, which saved to a local first, worked.

import { describe, it, expect, beforeAll, beforeEach, afterEach, vi } from "vitest";
import { signal } from "@cplieger/reactive";
import { createPopup } from "./legacy-ui/popup.js";
import { initPromptInput, sendComposer, setSendState } from "./prompt-input.js";
import { refreshContextUI } from "./context-ui.js";
import { setSessions, setActive, upsertHeader, openTurn, appendEntry } from "./store.js";
import type { ChatHeader, RunView, Session } from "./types.js";
import type { Caller, Entry, SteerOrigin } from "./wire/types.gen.js";
import { runAt, turnEntry } from "./__test-helpers__/run-order.js";
import { getActive } from "./store.js";
import type * as StoreLoad from "./store-load.js";

/** The older page a test's `loadOlderTurns` brings in: true when it moved the window's edge. */
const older = vi.hoisted(() => ({ page: undefined as (() => boolean) | undefined }));
const { noticeMock } = vi.hoisted(() => ({ noticeMock: vi.fn() }));
vi.mock("./notice-subject.js", async (importOriginal) => ({
  ...(await importOriginal<object>()),
  chatNotice: noticeMock,
}));
vi.mock("./store-load.js", async (importOriginal) => ({
  ...(await importOriginal<typeof StoreLoad>()),
  loadOlderTurns: vi.fn(() => Promise.resolve(older.page?.() ?? false)),
}));

const CHAT = "c1";

const submitted: string[] = [];
/** What the next send answers with: undefined clears the box at once, a promise holds it until it settles. */
let answer: Promise<unknown> | undefined;
const cancelled = vi.fn();
const editLast = vi.fn();

function makeSession(prompts: string[]): Session {
  return {
    id: CHAT,
    name: "test",
    model: "",
    acp_session_id: "",
    current_mode_id: "",
    supervised_mode: false,
    usage: {
      context_pct: 0,
      context_size: 0,
      credits: 0,
      last_turn_ms: 0,
    },
    // One turn per prompt, oldest first, each carrying the reader's own text on its `turn_open`.
    // `userPrompts` walks `turn_order` backwards, so this is what puts "newest" at the top of the
    // history.
    turns: new Map(
      prompts.map((text, i) => [
        `t${String(i)}`,
        {
          entries: [
            {
              id: `t${String(i)}-open`,
              turn: `t${String(i)}`,
              lane: "",
              kind: "turn_open" as const,
              payload: {
                source: "prompt" as const,
                n: i + 1,
                prompt: { id: `p${String(i)}`, text, typed: true },
              },
              seq: 0,
              ts: i,
            },
          ],
          openEntries: new Map(),
        },
      ]),
    ),
    turn_order: prompts.map((_text, i) => `t${String(i)}`),
    turn_count: prompts.length,
    has_more: false,
    working_label: "Thinking",
  };
}

/** Whether the composer reports staged attachments; reset per test. */
const staged = signal(false);

/** The prompt bar is a module singleton bound to these three elements at init, so the DOM is
 *  staged once and every test reuses it. Replacing the nodes between tests would leave the
 *  keydown listener on the departed textarea. */
beforeAll(() => {
  // The action attribute is the real markup's backstop against a native form submission, and it is
  // staged here so a regression shows up as a navigation attempt in this suite rather than only as
  // a browser console violation.
  document.body.innerHTML = `
    <form id="prompt-form" action="javascript:void 0">
      <textarea id="prompt-input"></textarea>
      <div id="midturn-send" class="send-split" role="group" aria-label="Send mid-turn" hidden>
        <button id="midturn-send-btn" type="button" hidden></button>
        <button id="midturn-alt-btn" type="button" class="send-btn" hidden></button>
      </div>
      <button id="send-btn" type="submit"></button>
    </form>
    <button id="switch-model-btn">
      <span id="ctx-model-pill"></span><span id="ctx-effort-pill" class="hidden"></span>
    </button>
    <span id="context-indicator"></span>
    <span id="context-label"></span>
    <span id="ctx-tokens"></span>
    <span id="ctx-credits"></span>
    <span id="ctx-turns"></span>
    <span id="ctx-last-turn"></span>
    <span id="ctx-entries"></span>
    <span id="ctx-tools"></span>
    <span id="ctx-compact-row"></span>
    <span id="ctx-compact-at"></span>
    <span id="ctx-metering"></span>`;
  initPromptInput(
    (text: string) => {
      submitted.push(text);
      return answer;
    },
    cancelled,
    staged,
    editLast,
  );
});

function input(): HTMLTextAreaElement {
  return document.getElementById("prompt-input") as HTMLTextAreaElement;
}

/** Type into the box the way a user does: text, a caret at its end, and the `input` event a
 *  keystroke fires. That event is what ends cycling, so a helper that skips it leaves the
 *  controller's index pointing into history and the next test starts mid-cycle. */
function type(text: string): void {
  const el = input();
  el.value = text;
  el.setSelectionRange(text.length, text.length);
  el.dispatchEvent(new Event("input", { bubbles: true }));
}

function press(key: string, mods: KeyboardEventInit = {}): KeyboardEvent {
  const e = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...mods });
  input().dispatchEvent(e);
  return e;
}

beforeEach(() => {
  setSendState({ kind: "idle" });
  cancelled.mockClear();
  editLast.mockClear();
  // Newest prompt first is what userPrompts() produces, so ArrowUp reaches "newest" on the first
  // press and "oldest" on the second.
  setSessions([makeSession(["oldest", "newest"])]);
  setActive(CHAT);
  type("");
  staged.value = false;
  submitted.length = 0;
  answer = undefined;
});

function sendButton(): HTMLButtonElement {
  return document.getElementById("send-btn") as HTMLButtonElement;
}

/** The active chat with the server's run order `run`. */
function withRun(run: RunView): void {
  setSessions([{ ...makeSession([]), run }]);
  setActive(CHAT);
}

const STEERING = runAt(1, [turnEntry("t1")], {
  send: "steer",
  cancel: "t1",
  next_wait: { after: "turns", turns: 1, this: true },
});

const QUEUEING = runAt(1, [turnEntry("t1", { steerable: false })], {
  send: "queue",
  cancel: "t1",
  next_wait: { after: "turns", turns: 1, this: true },
});

describe("prompt history cycling", () => {
  it("gives the draft back on ArrowDown off the newest prompt", () => {
    type("half-written thought");
    press("ArrowUp");
    expect(input().value).toBe("newest");

    press("ArrowDown");
    expect(input().value).toBe("half-written thought");
  });

  it("gives the draft back on Escape", () => {
    type("half-written thought");
    press("ArrowUp");
    press("ArrowUp");
    expect(input().value).toBe("oldest");

    press("Escape");
    expect(input().value).toBe("half-written thought");
  });

  it("steps to the newer prompt when ArrowDown is not at the newest", () => {
    type("half-written thought");
    press("ArrowUp");
    press("ArrowUp");
    press("ArrowDown");
    expect(input().value).toBe("newest");
  });

  it("restores an empty draft without falling back to a prompt", () => {
    press("ArrowUp");
    expect(input().value).toBe("newest");

    press("ArrowDown");
    expect(input().value).toBe("");
  });

  it("re-captures the draft on a second cycle", () => {
    type("first draft");
    press("ArrowUp");
    press("ArrowDown");
    expect(input().value).toBe("first draft");

    type("second draft");
    press("ArrowUp");
    press("ArrowDown");
    expect(input().value).toBe("second draft");
  });
});

// Machine words reach the chat as prompts and steers too; the server marks each with a `caller`, a
// non-user steer `origin`, the step `instruction` flag or a labelled send's `label`, and history keeps
// only the reader's own.
describe("prompt history holds only what the reader typed", () => {
  const GRELOT: Caller = { label: "grelot" };
  const MAROTTE: Caller = { kind: "marotte", label: "marotte" };
  const NUDGE = "[grelot:183] grelot (automated, not the user): 1 new; run grelot inbox";
  const REMINDER =
    "[marotte] marotte (automated, not the user): 1 of your workflow runs needs attention.";

  function opened(
    n: number,
    text: string,
    extra: { caller?: Caller; instruction?: boolean; label?: string; typed?: boolean } = {},
  ): Entry {
    // The server records `typed` only on a prompt sent from the composer, never beside a sender mark.
    const typed =
      extra.typed ??
      (extra.caller === undefined && extra.instruction !== true && extra.label === undefined);
    return {
      id: `m${String(n)}-open`,
      turn: `m${String(n)}`,
      lane: "",
      kind: "turn_open",
      payload: {
        source: "prompt",
        n,
        prompt: { id: `mp${String(n)}`, text, ...extra, ...(typed ? { typed } : {}) },
      },
      seq: 0,
      ts: n,
    } as Entry;
  }

  function steered(
    n: number,
    seq: number,
    text: string,
    origin: SteerOrigin,
    caller?: Caller,
    typed = origin === "user" && caller === undefined,
  ): Entry {
    return {
      id: `m${String(n)}-s${String(seq)}`,
      turn: `m${String(n)}`,
      lane: "",
      kind: "steer",
      payload: {
        text,
        origin,
        state: "read",
        ...(caller !== undefined && { caller }),
        ...(typed && { typed }),
      },
      seq,
      ts: n,
    } as Entry;
  }

  /** Oldest first: what a chat log holds when the reader's words sit among machine ones. */
  const LOG: readonly Entry[][] = [
    [opened(1, "step instruction", { instruction: true })],
    [
      opened(2, "typed first"),
      steered(2, 1, "typed steer", "user"),
      steered(2, 2, "step report", "step"),
    ],
    [opened(3, NUDGE, { caller: GRELOT }), steered(3, 1, NUDGE, "user", GRELOT)],
    [opened(4, REMINDER, { caller: MAROTTE }), steered(4, 1, REMINDER, "user", MAROTTE)],
    [opened(5, "Run task 2.1 of the spec", { label: "Spec task 2.1" })],
    [opened(6, "kickoff", { label: "Started review-bot" })],
    [
      opened(7, "typed last"),
      steered(7, 1, "agent words", "agent"),
      steered(7, 2, "parent words", "parent"),
    ],
  ];
  const TYPED = ["typed last", "typed steer", "typed first"];

  /** Every value ArrowUp walks through from an empty box, newest first: a step it takes is one it claims, so two
   *  equal adjacent entries are two steps. */
  function walk(): string[] {
    const seen: string[] = [];
    // Bounded: a walk that sticks on one entry would never end.
    while (seen.length < 50) {
      if (!press("ArrowUp").defaultPrevented) {
        return seen;
      }
      seen.push(input().value);
    }
    return seen;
  }

  it("skips machine prompts and steers rebuilt from the chat log", () => {
    const session = makeSession([]);
    for (const entries of LOG) {
      const turn = entries[0]?.turn ?? "";
      session.turns.set(turn, { entries, openEntries: new Map() });
      session.turn_order.push(turn);
    }
    setSessions([session]);
    setActive(CHAT);

    expect(walk()).toEqual(TYPED);
  });

  // A prompt that carried unread steers recalls each steer the reader typed, newest first, never the joined text; a
  // carrier with a machine part is untyped, and only its typed parts come back.
  it("recalls a carrier prompt's typed parts one by one", () => {
    const session = makeSession([]);
    const carried = (n: number, parts: { id: string; text: string; typed?: boolean }[]): Entry => {
      const e = opened(n, parts.map((p) => p.text).join("\n\n"), {
        typed: parts.every((p) => p.typed === true),
      });
      (e.payload as { prompt: Record<string, unknown> }).prompt["parts"] = parts;
      return e;
    };
    const log = [
      [
        carried(1, [
          { id: "a", text: "alpha", typed: true },
          { id: "b", text: "beta", typed: true },
        ]),
      ],
      [
        carried(2, [
          { id: "c", text: "gamma", typed: true },
          { id: "d", text: NUDGE },
        ]),
      ],
    ];
    for (const entries of log) {
      const turn = entries[0]?.turn ?? "";
      session.turns.set(turn, { entries, openEntries: new Map() });
      session.turn_order.push(turn);
    }
    setSessions([session]);
    setActive(CHAT);

    expect(walk()).toEqual(["gamma", "beta", "alpha"]);
  });

  // A steer read as one batch recalls each steer the reader typed, newest first, never the joined text.
  it("recalls a batch steer's typed parts one by one", () => {
    const session = makeSession([]);
    const batch = steered(1, 1, "alpha\n\nbeta", "user");
    (batch.payload as Record<string, unknown>)["parts"] = [
      { id: "a", text: "alpha", typed: true },
      { id: "b", text: "beta", typed: true },
    ];
    const entries = [opened(1, "typed first"), batch];
    session.turns.set("m1", { entries, openEntries: new Map() });
    session.turn_order.push("m1");
    setSessions([session]);
    setActive(CHAT);

    expect(walk()).toEqual(["beta", "alpha", "typed first"]);
  });

  // Only the composer's record makes a row the reader's: a legacy row, or a machine row recorded with no sender
  // (a grelot nudge before senders were stamped), carries no mark and is never recalled.
  it("skips rows the server recorded no reader origin for", () => {
    const session = makeSession([]);
    const unmarked = [
      [opened(1, "typed before")],
      [
        opened(2, "legacy prompt", { typed: false }),
        steered(2, 1, NUDGE, "user", undefined, false),
      ],
      [opened(3, "typed after")],
    ];
    for (const entries of unmarked) {
      const turn = entries[0]?.turn ?? "";
      session.turns.set(turn, { entries, openEntries: new Map() });
      session.turn_order.push(turn);
    }
    setSessions([session]);
    setActive(CHAT);

    expect(walk()).toEqual(["typed after", "typed before"]);
  });

  // The newest page can hold only machine turns while the reader's words sit on an older one.
  it("pages back past a window of machine turns to the reader's own words", async () => {
    const session = makeSession([]);
    for (const entries of LOG.slice(2, 6)) {
      const turn = entries[0]?.turn ?? "";
      session.turns.set(turn, { entries, openEntries: new Map() });
      session.turn_order.push(turn);
    }
    session.has_more = true;
    setSessions([session]);
    setActive(CHAT);
    older.page = () => {
      const s = getActive();
      if (s === undefined) {
        return false;
      }
      for (const entries of LOG.slice(0, 2).reverse()) {
        const turn = entries[0]?.turn ?? "";
        s.turns.set(turn, { entries, openEntries: new Map() });
        s.turn_order.unshift(turn);
      }
      s.has_more = false;
      return true;
    };
    try {
      press("ArrowUp");
      await vi.waitFor(() => {
        expect(input().value).toBe("typed steer");
      });
      expect(walk()).toEqual(["typed first"]);
    } finally {
      older.page = undefined;
    }
  });

  it("steps through two equal adjacent prompts one at a time", () => {
    const session = makeSession([]);
    for (const entries of [[opened(1, "same")], [opened(2, "same")], [opened(3, "last")]]) {
      const turn = entries[0]?.turn ?? "";
      session.turns.set(turn, { entries, openEntries: new Map() });
      session.turn_order.push(turn);
    }
    setSessions([session]);
    setActive(CHAT);

    expect(walk()).toEqual(["last", "same", "same"]);
  });

  // The cursor names the entry it recalled, so a prompt arriving while an older page loads moves nothing.
  it("keeps its place when a new prompt arrives during an older-page fetch", async () => {
    const session = makeSession([]);
    session.turns.set("m2", { entries: [opened(2, "B")], openEntries: new Map() });
    session.turn_order.push("m2");
    session.has_more = true;
    setSessions([session]);
    setActive(CHAT);
    older.page = () => {
      const s = getActive();
      if (s === undefined) {
        return false;
      }
      openTurn(CHAT, opened(3, "C"));
      s.turns.set("m1", { entries: [opened(1, "A")], openEntries: new Map() });
      s.turn_order.unshift("m1");
      s.has_more = false;
      return true;
    };
    try {
      press("ArrowUp");
      expect(input().value).toBe("B");
      press("ArrowUp");
      await vi.waitFor(() => {
        expect(input().value).toBe("A");
      });
      press("ArrowDown");
      expect(input().value).toBe("B");
    } finally {
      older.page = undefined;
    }
  });

  // A legacy log can hold one steer id twice in a turn; each row is its own step, so ArrowUp never sticks.
  it("steps past two legacy steers sharing one id", () => {
    const session = makeSession([]);
    const dup = (seq: number, text: string): Entry =>
      ({ ...steered(1, seq, text, "user"), id: "steer-dup" }) as Entry;
    session.turns.set("m1", {
      entries: [opened(1, "first"), dup(1, "one"), dup(2, "two")],
      openEntries: new Map(),
    });
    session.turn_order.push("m1");
    setSessions([session]);
    setActive(CHAT);

    expect(walk()).toEqual(["two", "one", "first"]);
  });

  // An edit during an older-page fetch ends that walk, even one that brings the box back to the text it started at.
  it("drops an older-page walk the reader edited away from, even back to the same text", async () => {
    const session = makeSession([]);
    session.turns.set("m2", {
      entries: [opened(2, NUDGE, { caller: GRELOT })],
      openEntries: new Map(),
    });
    session.turn_order.push("m2");
    session.has_more = true;
    setSessions([session]);
    setActive(CHAT);
    older.page = () => {
      input().value = "x";
      input().dispatchEvent(new Event("input"));
      input().value = "";
      input().dispatchEvent(new Event("input"));
      const s = getActive();
      s?.turns.set("m1", { entries: [opened(1, "A")], openEntries: new Map() });
      s?.turn_order.unshift("m1");
      if (s !== undefined) {
        s.has_more = false;
      }
      return true;
    };
    try {
      press("ArrowUp");
      await new Promise((r) => setTimeout(r, 20));
      expect(input().value).toBe("");
    } finally {
      older.page = undefined;
    }
  });

  // Escape, or a reset of the walk, while an older page is still loading cancels it: the page's row never fills the box.
  it("leaves the box empty when Escape is pressed while an older page loads", async () => {
    const session = makeSession([]);
    session.turns.set("m2", {
      entries: [opened(2, NUDGE, { caller: GRELOT })],
      openEntries: new Map(),
    });
    session.turn_order.push("m2");
    session.has_more = true;
    setSessions([session]);
    setActive(CHAT);
    older.page = () => {
      press("Escape");
      const s = getActive();
      s?.turns.set("m1", { entries: [opened(1, "A")], openEntries: new Map() });
      s?.turn_order.unshift("m1");
      if (s !== undefined) {
        s.has_more = false;
      }
      return true;
    };
    try {
      press("ArrowUp");
      await new Promise((r) => setTimeout(r, 20));
      expect(input().value).toBe("");
    } finally {
      older.page = undefined;
    }
  });

  // Clicking another chat and back while an older page loads abandons the walk, with no key pressed in between.
  it("leaves the box empty when the reader switches away and back while an older page loads", async () => {
    const session = makeSession([]);
    session.turns.set("m2", {
      entries: [opened(2, NUDGE, { caller: GRELOT })],
      openEntries: new Map(),
    });
    session.turn_order.push("m2");
    session.has_more = true;
    setSessions([session, { ...makeSession([]), id: "c-away" }]);
    setActive(CHAT);
    older.page = () => {
      setActive("c-away");
      setActive(CHAT);
      const s = getActive();
      s?.turns.set("m1", { entries: [opened(1, "A")], openEntries: new Map() });
      s?.turn_order.unshift("m1");
      if (s !== undefined) {
        s.has_more = false;
      }
      return true;
    };
    try {
      press("ArrowUp");
      await new Promise((r) => setTimeout(r, 20));
      expect(input().value).toBe("");
    } finally {
      older.page = undefined;
    }
  });

  // A failed older-page read is said, never left looking like the start of history.
  it("says so when an older page cannot be read", async () => {
    const session = makeSession([]);
    session.turns.set("m2", {
      entries: [opened(2, NUDGE, { caller: GRELOT })],
      openEntries: new Map(),
    });
    session.turn_order.push("m2");
    session.has_more = true;
    setSessions([session]);
    setActive(CHAT);
    older.page = () => false;
    try {
      press("ArrowUp");
      await vi.waitFor(() => {
        expect(noticeMock).toHaveBeenCalledWith(
          CHAT,
          "Older messages could not be loaded",
          "error",
        );
      });
    } finally {
      older.page = undefined;
    }
  });

  it("pages past any number of machine pages to the reader's words", async () => {
    const session = makeSession([]);
    session.turns.set("m0", {
      entries: [opened(0, NUDGE, { caller: GRELOT })],
      openEntries: new Map(),
    });
    session.turn_order.push("m0");
    session.has_more = true;
    setSessions([session]);
    setActive(CHAT);
    let pages = 0;
    older.page = () => {
      const s = getActive();
      if (s === undefined) {
        return false;
      }
      pages += 1;
      const n = -pages;
      const entry =
        pages < 205 ? opened(n, NUDGE, { caller: GRELOT }) : opened(n, "typed long ago");
      s.turns.set(entry.turn, { entries: [entry], openEntries: new Map() });
      s.turn_order.unshift(entry.turn);
      s.has_more = pages < 205;
      return true;
    };
    try {
      press("ArrowUp");
      await vi.waitFor(() => {
        expect(input().value).toBe("typed long ago");
      });
    } finally {
      older.page = undefined;
    }
  });

  it("skips machine prompts and steers that arrive live", () => {
    setSessions([makeSession([])]);
    setActive(CHAT);
    for (const [open, ...rest] of LOG) {
      if (open !== undefined) {
        openTurn(CHAT, open);
      }
      for (const e of rest) {
        appendEntry(CHAT, e);
      }
    }

    expect(walk()).toEqual(TYPED);
  });
});

// A modified arrow is the browser's caret or selection move, so only a bare arrow walks history.
describe("a modified arrow", () => {
  const MODS: readonly KeyboardEventInit[] = [
    { shiftKey: true },
    { altKey: true },
    { ctrlKey: true },
    { metaKey: true },
  ];

  it("keeps a one-line draft on Shift+ArrowUp", () => {
    type("half-written thought");
    const e = press("ArrowUp", { shiftKey: true });
    expect(e.defaultPrevented).toBe(false);
    expect(input().value).toBe("half-written thought");
  });

  // Ctrl and Cmd in an empty composer are the rewind chord, below.
  it("recalls nothing in an empty composer, and a bare ArrowUp still recalls the newest", () => {
    for (const mods of [{ shiftKey: true }, { altKey: true }]) {
      const e = press("ArrowUp", mods);
      expect(e.defaultPrevented, JSON.stringify(mods)).toBe(false);
      expect(input().value, JSON.stringify(mods)).toBe("");
    }
    press("ArrowUp");
    expect(input().value).toBe("newest");
  });

  it("does not step back toward the draft while cycling", () => {
    type("half-written thought");
    press("ArrowUp");
    press("ArrowUp");
    for (const mods of MODS) {
      const e = press("ArrowDown", mods);
      expect(e.defaultPrevented, JSON.stringify(mods)).toBe(false);
      expect(input().value, JSON.stringify(mods)).toBe("oldest");
    }
    press("ArrowDown");
    expect(input().value).toBe("newest");
  });
});

// Ctrl/Cmd+Up in an empty composer opens the rewind of the last prompt; with text it stays the caret move.
describe("Ctrl/Cmd+Up", () => {
  it("in an empty composer asks for the rewind instead of recalling history", () => {
    for (const mods of [{ ctrlKey: true }, { metaKey: true }]) {
      editLast.mockClear();
      const e = press("ArrowUp", mods);
      expect(e.defaultPrevented, JSON.stringify(mods)).toBe(true);
      expect(editLast, JSON.stringify(mods)).toHaveBeenCalledTimes(1);
      expect(input().value, JSON.stringify(mods)).toBe("");
    }
  });

  it("with text in the composer keeps the text and asks for nothing", () => {
    type("half-written thought");
    const e = press("ArrowUp", { ctrlKey: true });
    expect(e.defaultPrevented).toBe(false);
    expect(editLast).not.toHaveBeenCalled();
    expect(input().value).toBe("half-written thought");
  });

  it("with Shift or Alt added is not the chord", () => {
    for (const mods of [
      { ctrlKey: true, shiftKey: true },
      { metaKey: true, altKey: true },
    ]) {
      press("ArrowUp", mods);
      expect(editLast, JSON.stringify(mods)).not.toHaveBeenCalled();
    }
  });

  it("leaves the key to an open slash menu", () => {
    const menu = document.createElement("div");
    menu.id = "chord-menu";
    document.body.appendChild(menu);
    input().setAttribute("aria-controls", "chord-menu");
    try {
      press("ArrowUp", { ctrlKey: true });
      expect(editLast).not.toHaveBeenCalled();
    } finally {
      input().removeAttribute("aria-controls");
      menu.remove();
    }
  });

  it("leaves a bare ArrowUp recalling the newest prompt", () => {
    press("ArrowUp");
    expect(editLast).not.toHaveBeenCalled();
    expect(input().value).toBe("newest");
  });
});

// The send path. Three gestures (the form's submit, Enter, the keyboard shortcut) reach ONE
// function, and nothing fakes a DOM event to get there.
describe("send", () => {
  it("sends the trimmed text on Enter", () => {
    expect.assertions(1);
    type("  hello  ");
    press("Enter");
    expect(submitted).toEqual(["hello"]);
  });

  it("clears the box after sending", () => {
    expect.assertions(1);
    type("hello");
    press("Enter");
    expect(input().value).toBe("");
  });

  it("holds the text read-only while the send is in flight, and clears it when the answer lands", async () => {
    let settle: (v: string) => void = () => undefined;
    const sending = new Promise<string>((resolve) => {
      settle = resolve;
    });
    answer = sending;
    type("hello");
    press("Enter");
    expect(input().value).toBe("hello");
    expect(input().readOnly).toBe(true);
    expect(sendButton().getAttribute("aria-busy")).toBe("true");

    press("Enter");
    expect(submitted, "no second send while one is in flight").toEqual(["hello"]);

    settle("queued");
    await sending;
    await Promise.resolve();
    expect(input().value).toBe("");
    expect(input().readOnly).toBe(false);
    expect(sendButton().hasAttribute("aria-busy")).toBe(false);
  });

  it("holds only the chat whose send is in flight", async () => {
    let settle: (v: string) => void = () => undefined;
    const sending = new Promise<string>((resolve) => {
      settle = resolve;
    });
    answer = sending;
    type("first");
    press("Enter");
    expect(input().readOnly).toBe(true);

    setSessions([makeSession([]), { ...makeSession([]), id: "c2" }]);
    setActive("c2");
    type("second");
    answer = undefined;
    press("Enter");
    expect(submitted).toEqual(["first", "second"]);
    expect(input().readOnly).toBe(false);

    settle("queued");
    await sending;
    await Promise.resolve();
  });

  it("keeps the text when the send is refused", async () => {
    const sending = Promise.resolve("failed");
    answer = sending;
    type("hello");
    press("Enter");
    await sending;
    await Promise.resolve();
    expect(input().value).toBe("hello");
    expect(input().readOnly).toBe(false);
  });

  it("sends once per Enter, not once per gesture-plus-event", () => {
    // A synthetic submit event dispatched from the keydown handler ran the send AND then let the
    // native submission proceed; one keystroke has to mean one send and nothing else.
    expect.assertions(1);
    type("hello");
    press("Enter");
    expect(submitted).toHaveLength(1);
  });

  it("refuses an empty or whitespace-only box", () => {
    expect.assertions(1);
    type("   ");
    press("Enter");
    expect(submitted).toEqual([]);
  });

  it("does not dispatch a non-cancelable submit event at the form", () => {
    // The cause, asserted directly: a `cancelable: false` submit event is one whose preventDefault
    // cannot work, so the native submission follows it.
    expect.assertions(1);
    const uncancelable = vi.fn();
    const form = document.getElementById("prompt-form") as HTMLFormElement;
    const listener = (e: Event): void => {
      if (!e.cancelable) {
        uncancelable();
      }
    };
    form.addEventListener("submit", listener);
    type("hello");
    press("Enter");
    form.removeEventListener("submit", listener);
    expect(uncancelable).not.toHaveBeenCalled();
  });

  it("attempts no native form submission on Enter", () => {
    // The consequence, asserted through the DOM's own submit machinery: requestSubmit/submit is
    // what a native submission would reach.
    expect.assertions(1);
    const form = document.getElementById("prompt-form") as HTMLFormElement;
    const native = vi.fn();
    const realSubmit = form.submit.bind(form);
    form.submit = native;
    try {
      type("hello");
      press("Enter");
    } finally {
      form.submit = realSubmit;
    }
    expect(native).not.toHaveBeenCalled();
  });

  it("sends through the form's own submit event too", () => {
    // The send button is type=submit, so a click arrives this way.
    expect.assertions(1);
    type("hello");
    const form = document.getElementById("prompt-form") as HTMLFormElement;
    form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    expect(submitted).toEqual(["hello"]);
  });

  it("sends through the exported shortcut entry point", () => {
    expect.assertions(1);
    type("hello");
    sendComposer();
    expect(submitted).toEqual(["hello"]);
  });

  it("sends an empty box when an attachment is staged, and not otherwise", () => {
    expect.assertions(2);
    type("");
    sendComposer();
    expect(submitted).toEqual([]);
    staged.value = true;
    sendComposer();
    expect(submitted).toEqual([""]);
  });

  it("ends history cycling when it sends", () => {
    expect.assertions(3);
    type("draft");
    press("ArrowUp");
    expect(input().value).toBe("newest");
    press("Enter");
    expect(submitted).toEqual(["newest"]);
    // Cycling ended, so ArrowUp is a fresh walk from the top rather than a step deeper into the
    // previous cycle.
    press("ArrowUp");
    expect(input().value).toBe("newest");
  });
});

// The ring is the only context surface: a context past every threshold, on the active chat, leaves
// the composer's placeholder and Send's name as they are.
describe("a full context", () => {
  it("changes nothing on the composer", async () => {
    const s = makeSession([]);
    s.usage = { ...s.usage, context_pct: 99, context_size: 200_000 };
    setSessions([s]);
    setActive(CHAT);
    refreshContextUI(s);
    // The context bar paints in a frame; awaiting it keeps that paint, and any throw, in this test.
    await new Promise((resolve) => {
      requestAnimationFrame(resolve);
    });
    expect(document.getElementById("context-label")?.textContent).toBe("99%");
    expect(input().placeholder).toBe("Message Kiro…");
    const send = document.getElementById("send-btn");
    expect(send?.getAttribute("data-tooltip")).toBe("Send");
    expect(send?.getAttribute("aria-label")).toBe("Send");
  });
});

// While a turn runs the placeholder names what Send will do with the text, and it follows the
// active chat's mode without a send-state change.
describe("the busy placeholder", () => {
  it("names what the server's run order does with a send, and drops it once idle", () => {
    const box = input();
    withRun(STEERING);
    expect(box.placeholder).toBe("Steer the agent mid-turn…");

    withRun(QUEUEING);
    expect(box.placeholder).toBe("Queue a follow-up for after this turn…");

    withRun(runAt(2, []));
    expect(box.placeholder).toBe("Message Kiro…");
  });

  // The server republishes the run order under the next version when Queue messages is switched
  // mid-turn; the same version is the list the composer already holds.
  it("takes the verb of a header whose run order is newer, after a mode switch mid-turn", () => {
    const box = input();
    withRun(STEERING);
    const header = (run: RunView): ChatHeader => ({
      id: CHAT,
      name: "test",
      run,
      usage: makeSession([]).usage,
      turn_count: 0,
      created_at: 0,
      updated_at: 0,
    });

    upsertHeader(header({ ...QUEUEING, version: STEERING.version }));
    expect(box.placeholder).toBe("Steer the agent mid-turn…");

    upsertHeader(header({ ...QUEUEING, version: STEERING.version + 1 }));
    expect(box.placeholder).toBe("Queue a follow-up for after this turn…");
  });
});

// A Bot draft's setup is its whole view (design.md §9.4): its composer is off until Create bot starts the Bot.
describe("a Bot draft's composer", () => {
  const withBot = (state: "draft" | "active"): void => {
    setSessions([
      {
        ...makeSession([]),
        bot: { state, idle_minutes: 0, rules: 1, rules_version: 1, spec_version: 0 },
      },
    ]);
    setActive(CHAT);
  };

  it("is disabled and says what turns it on", () => {
    withBot("draft");
    expect(input().disabled).toBe(true);
    expect(input().placeholder).toBe("Create the Bot to send it a message");
    expect(sendButton().disabled).toBe(true);
  });

  it("sends nothing from a draft, whatever the box holds", () => {
    type("hello");
    withBot("draft");
    sendComposer();
    const form = document.getElementById("prompt-form") as HTMLFormElement;
    form.dispatchEvent(new Event("submit", { bubbles: true, cancelable: true }));
    expect(submitted).toEqual([]);
  });

  it("turns on once the Bot is created, and is on in any other chat", () => {
    withBot("draft");
    withBot("active");
    expect(input().disabled).toBe(false);
    expect(input().placeholder).toBe("Message Kiro…");
    expect(sendButton().disabled).toBe(false);
    withBot("draft");
    setSessions([makeSession([])]);
    setActive(CHAT);
    expect(input().disabled).toBe(false);
  });
});

// Send never disables and nothing disables the composer: mid-turn the button becomes
// Cancel (a `type="button"` click, so it cannot submit the form) and a failure keeps
// both controls live so the reader can retry at once.
describe("Escape mid-turn", () => {
  /** Whether an Escape pressed in the composer went on to reach a document listener, where every
   *  surface that closes on Escape listens. */
  function reachesDocument(e: KeyboardEvent): boolean {
    let reached = false;
    const seen = (ev: Event): void => {
      if (ev === e) {
        reached = true;
      }
    };
    document.addEventListener("keydown", seen);
    input().dispatchEvent(e);
    document.removeEventListener("keydown", seen);
    return reached;
  }

  function escape(init: KeyboardEventInit = {}): KeyboardEvent {
    return new KeyboardEvent("keydown", {
      key: "Escape",
      bubbles: true,
      cancelable: true,
      ...init,
    });
  }

  afterEach(() => {
    for (const n of document.querySelectorAll("[data-escape-probe]")) {
      n.remove();
    }
  });

  it("cancels the running turn and spends the key", () => {
    setSendState({ kind: "streaming" });
    const e = escape();
    expect(reachesDocument(e)).toBe(false);
    expect(cancelled).toHaveBeenCalledOnce();
    expect(e.defaultPrevented).toBe(true);
  });

  it("does nothing and lets the key through when no turn runs", () => {
    const e = escape();
    expect(reachesDocument(e)).toBe(true);
    expect(cancelled).not.toHaveBeenCalled();
    expect(e.defaultPrevented).toBe(false);
  });

  it("follows the button, so the Retry face does not cancel", () => {
    setSendState({ kind: "error", reason: "The bridge exited.", retry: true });
    expect(reachesDocument(escape())).toBe(true);
    expect(cancelled).not.toHaveBeenCalled();
  });

  it.each(["shiftKey", "ctrlKey", "altKey", "metaKey"] as const)(
    "ignores a modified Escape (%s)",
    (mod) => {
      setSendState({ kind: "streaming" });
      expect(reachesDocument(escape({ [mod]: true }))).toBe(true);
      expect(cancelled).not.toHaveBeenCalled();
    },
  );

  it("claims an auto-repeat without cancelling", () => {
    setSendState({ kind: "streaming" });
    const e = escape({ repeat: true });
    expect(reachesDocument(e)).toBe(false);
    expect(e.defaultPrevented).toBe(true);
    expect(cancelled).not.toHaveBeenCalled();
  });

  it("leaves history recall first and cancels on the next press", () => {
    type("half-written thought");
    setSendState({ kind: "streaming" });
    press("ArrowUp");
    press("Escape");
    expect(input().value).toBe("half-written thought");
    expect(cancelled).not.toHaveBeenCalled();
    press("Escape");
    expect(cancelled).toHaveBeenCalledOnce();
  });

  it.each([
    '<div class="uip-popup is-open"></div>',
    '<div class="uip-popover is-open"></div>',
    '<details class="turn-actions-more" open><summary>More</summary></details>',
  ])("yields to an open surface (%s)", (markup) => {
    document.body.insertAdjacentHTML("beforeend", markup);
    document.body.lastElementChild?.setAttribute("data-escape-probe", "");
    setSendState({ kind: "streaming" });
    const e = escape();
    expect(reachesDocument(e)).toBe(true);
    expect(e.defaultPrevented).toBe(false);
    expect(cancelled).not.toHaveBeenCalled();
  });

  it("yields to a real legacy-ui popup, which closes, then cancels on the next press", () => {
    const panel = document.createElement("div");
    panel.setAttribute("data-escape-probe", "");
    panel.hidden = true;
    document.body.append(panel);
    const popup = createPopup(panel);
    setSendState({ kind: "streaming" });
    popup.show();
    press("Escape");
    expect(popup.isOpen).toBe(false);
    expect(cancelled).not.toHaveBeenCalled();
    press("Escape");
    expect(cancelled).toHaveBeenCalledOnce();
    popup.dispose();
  });
});

describe("the send button's state", () => {
  function sendBtn(): HTMLButtonElement {
    return document.getElementById("send-btn") as HTMLButtonElement;
  }

  it("is an enabled Cancel button mid-turn, with the textarea still enabled", () => {
    expect.assertions(5);
    setSendState({ kind: "streaming" });
    expect(sendBtn().disabled).toBe(false);
    expect(sendBtn().getAttribute("aria-label")).toBe("Cancel this turn");
    expect(sendBtn().getAttribute("data-tooltip")).toBe("Cancel this turn (Esc)");
    expect(sendBtn().type).toBe("button");
    expect(input().disabled).toBe(false);
  });

  it("stays enabled after a failure, with the textarea still enabled", () => {
    expect.assertions(2);
    setSendState({ kind: "error", reason: "The bridge exited.", retry: true });
    expect(sendBtn().disabled).toBe(false);
    expect(input().disabled).toBe(false);
  });

  it("is an enabled submit button again once the turn is over", () => {
    expect.assertions(3);
    setSendState({ kind: "streaming" });
    setSendState({ kind: "idle" });
    expect(sendBtn().disabled).toBe(false);
    expect(sendBtn().type).toBe("submit");
    expect(sendBtn().getAttribute("aria-label")).toBe("Send");
  });

  // The visible word sits left of the glyph and is a word of the accessible name (matched
  // case-insensitively, as WCAG 2.5.3 does), so speech input can say what the reader sees.
  it.each([
    [{ kind: "idle" } as const, "Send"],
    [{ kind: "streaming" } as const, "Cancel"],
    [{ kind: "error", reason: "The bridge exited.", retry: true } as const, "Retry"],
  ])("labels the %o face with its word before the glyph", (state, word) => {
    setSendState(state);
    const [first, second] = sendBtn().children;
    expect(first?.classList.contains("send-btn-label")).toBe(true);
    expect(first?.textContent).toBe(word);
    expect(second?.tagName.toLowerCase()).toBe("svg");
    expect(sendBtn().getAttribute("aria-label")?.toLowerCase()).toContain(word.toLowerCase());
  });

  it("offers a retry for a refusal the next send can clear", () => {
    setSendState({ kind: "error", reason: "The chat is busy right now.", retry: true });
    expect(sendBtn().querySelector(".send-btn-label")?.textContent).toBe("Retry");
    expect(sendBtn().getAttribute("data-tooltip")).toBe(
      "The chat is busy right now. Send again to retry.",
    );
    expect(sendBtn().getAttribute("aria-label")).toBe(
      "The chat is busy right now. Send again to retry.",
    );
  });

  it("promises no retry for a refusal that no send can clear", () => {
    const reason = "This chat was closed, so the message was not sent.";
    setSendState({ kind: "error", reason, retry: false });
    expect(sendBtn().querySelector(".send-btn-label")?.textContent).toBe("Not sent");
    expect(sendBtn().getAttribute("data-tooltip")).toBe(reason);
    expect(sendBtn().getAttribute("aria-label")).toBe(reason);
    expect(sendBtn().getAttribute("aria-label")).not.toMatch(/retry/i);
  });

  it("names the Not sent word when the reason leaves it out", () => {
    setSendState({ kind: "error", reason: "This Bot has not been created yet.", retry: false });
    expect(sendBtn().getAttribute("aria-label")).toBe(
      "Not sent. This Bot has not been created yet.",
    );
  });

  it.each([
    [true, "This Bot has not been created yet. Send again to retry."],
    [false, "This Bot has not been created yet."],
  ])("ends a reason with a full stop before anything joins it (retry %s)", (retry, tooltip) => {
    setSendState({ kind: "error", reason: "This Bot has not been created yet", retry });
    expect(sendBtn().getAttribute("data-tooltip")).toBe(tooltip);
  });

  it("repaints when only the retry verdict changes", () => {
    setSendState({ kind: "error", reason: "The bridge exited.", retry: true });
    setSendState({ kind: "error", reason: "The bridge exited.", retry: false });
    expect(sendBtn().querySelector(".send-btn-label")?.textContent).toBe("Not sent");
  });
});

// Under a finger Return is a new line, so while a turn runs this button is the only way to send
// what the box holds. Cancel keeps its own button beside it.
describe("the mid-turn Send", () => {
  function midTurn(): HTMLButtonElement {
    return document.getElementById("midturn-send-btn") as HTMLButtonElement;
  }

  function sendBtn(): HTMLButtonElement {
    return document.getElementById("send-btn") as HTMLButtonElement;
  }

  it("stays hidden mid-turn while the box is empty or blank", () => {
    setSendState({ kind: "streaming" });
    expect(midTurn().hidden).toBe(true);
    type("   \n ");
    expect(midTurn().hidden).toBe(true);
  });

  it("appears mid-turn for a staged attachment in a blank box, and leaves when it is unstaged", () => {
    setSendState({ kind: "streaming" });
    staged.value = true;
    expect(midTurn().hidden).toBe(false);
    staged.value = false;
    expect(midTurn().hidden).toBe(true);
  });

  it("stays hidden when idle whatever is staged", () => {
    staged.value = true;
    expect(midTurn().hidden).toBe(true);
    type("hello");
    expect(midTurn().hidden).toBe(true);
  });

  it("appears mid-turn once the box holds text, and leaves when it is cleared", () => {
    setSendState({ kind: "streaming" });
    type("look at the tests first");
    expect(midTurn().hidden).toBe(false);
    type("");
    expect(midTurn().hidden).toBe(true);
  });

  it("appears for text that was already in the box when the turn started", () => {
    type("queued thought");
    expect(midTurn().hidden).toBe(true);
    setSendState({ kind: "streaming" });
    expect(midTurn().hidden).toBe(false);
  });

  it("follows a recalled prompt, which fires no input event", () => {
    setSendState({ kind: "streaming" });
    press("ArrowUp");
    expect(input().value).toBe("newest");
    expect(midTurn().hidden).toBe(false);
    press("Escape");
    expect(midTurn().hidden).toBe(true);
    expect(cancelled).not.toHaveBeenCalled();
  });

  it("is hidden when idle and leaves when the turn ends, giving Send back to the one button", () => {
    type("hello");
    expect(midTurn().hidden).toBe(true);
    setSendState({ kind: "streaming" });
    expect(midTurn().hidden).toBe(false);
    setSendState({ kind: "idle" });
    expect(midTurn().hidden).toBe(true);
    expect(sendBtn().getAttribute("aria-label")).toBe("Send");
  });

  it("is hidden on the error face", () => {
    type("hello");
    setSendState({ kind: "error", reason: "The bridge exited.", retry: true });
    expect(midTurn().hidden).toBe(true);
  });

  it("names a steer when the server steers a send, apart from Cancel", () => {
    withRun(STEERING);
    setSendState({ kind: "streaming" });
    type("hello");
    expect(midTurn().getAttribute("aria-label")).toBe("Steer the running turn");
    expect(midTurn().getAttribute("data-tooltip")).toBe("Steer the running turn");
    expect(midTurn().querySelector(".send-btn-label")?.textContent).toBe("Steer");
    expect(sendBtn().getAttribute("aria-label")).toBe("Cancel this turn");
  });

  it("names a queued follow-up when the server queues a send, and repaints when that changes", () => {
    withRun(QUEUEING);
    setSendState({ kind: "streaming" });
    type("hello");
    expect(midTurn().getAttribute("aria-label")).toBe("Queue for after this turn");
    expect(midTurn().getAttribute("data-tooltip")).toBe("Queue for after this turn");
    expect(midTurn().querySelector(".send-btn-label")?.textContent).toBe("Queue");

    withRun(STEERING);
    type("hello");
    expect(midTurn().getAttribute("aria-label")).toBe("Steer the running turn");
  });

  it("names the wait the server gives a message queued now", () => {
    withRun({ ...QUEUEING, next_wait: { after: "turns", turns: 3 } });
    setSendState({ kind: "streaming" });
    type("hello");
    expect(midTurn().getAttribute("aria-label")).toBe("Queue for after 3 turns");
    expect(midTurn().getAttribute("data-tooltip")).toBe("Queue for after 3 turns");
    expect(input().placeholder).toBe("Queue a follow-up for after 3 turns…");
  });

  it("sends the box through the composer's send path, then empties it and hides", () => {
    setSendState({ kind: "streaming" });
    type("  steer this  ");
    midTurn().click();
    expect(submitted).toEqual(["steer this"]);
    expect(cancelled).not.toHaveBeenCalled();
    expect(input().value).toBe("");
    expect(midTurn().hidden).toBe(true);
  });

  it("leaves Cancel cancelling while it is shown", () => {
    setSendState({ kind: "streaming" });
    type("not yet");
    expect(midTurn().hidden).toBe(false);
    sendBtn().click();
    expect(cancelled).toHaveBeenCalledOnce();
    expect(submitted).toEqual([]);
    expect(input().value).toBe("not yet");
  });

  it("hands keyboard focus back to the box when its own send hides it", () => {
    setSendState({ kind: "streaming" });
    type("hello");
    input().focus();
    midTurn().focus();
    expect(midTurn().matches(":focus-visible"), "precondition: keyboard-style focus").toBe(true);
    midTurn().click();
    expect(document.activeElement).toBe(input());
  });
});
