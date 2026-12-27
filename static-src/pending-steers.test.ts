// The steer stack is a pure projection of `session.steers`, so these cases drive the store the way
// the submit path and the SSE handlers do and read the DOM the way a person does. A row leaves on
// its own `steer` entry or its `removed` frame; nothing client-side drops one.
import { describe, it, expect, beforeAll, afterAll, beforeEach, vi } from "vitest";

// vi.hoisted because pending-steers.js is a STATIC import below: the mock factories run during that
// import's resolution, before a plain top-level const is initialized.
const mocks = vi.hoisted(() => {
  const errorToastMock = vi.fn();
  return {
    clearDispatch: vi.fn(() => Promise.resolve(true)),
    cancelDispatch: vi.fn((_args: { chatID: string; lead?: string }) => ({
      outcome: Promise.resolve<{ status: string; value?: boolean }>({ status: "success" }),
    })),
    removeDispatch: vi.fn((_args: { chatID: string; steerID: string; queue?: true }) => ({
      outcome: Promise.resolve<RemoveOutcome>({ status: "success" }),
    })),
    confirmMock: vi.fn((_q: Confirmation) => Promise.resolve(true)),
    setComposerValueMock: vi.fn(),
    composerDraftMock: vi.fn((_chatID: string) => ""),
    restoreRefusedEditMock: vi.fn(),
    errorToastMock,
    chatNoticeMock: vi.fn((_chatID: string, message: string, _level?: string, _name?: string) => {
      errorToastMock(message);
      return () => undefined;
    }),
    unqueueDispatch: vi.fn((_args: { chatID: string; messageID: string }) => ({
      outcome: Promise.resolve<{ status: string }>({ status: "success" }),
    })),
    addAttachmentMock: vi.fn((_chatID: string, _path: string) => true),
    removeAttachmentMock: vi.fn(),
    sendQueuedNowDispatch: vi.fn((_args: { chatID: string; messageID: string }) => ({
      outcome: Promise.resolve<RemoveOutcome>({ status: "success" }),
    })),
    announceMock: vi.fn((_message: string) => undefined),
    resumeQueueDispatch: vi.fn((_args: { chatID: string }) => ({
      outcome: Promise.resolve<RemoveOutcome>({ status: "success" }),
    })),
  };
});

type RemoveOutcome =
  | { status: "success"; value?: boolean }
  | { status: "error"; error: { status?: number; message: string } };

vi.mock("./legacy-ui/announce.js", () => ({ announce: mocks.announceMock }));
vi.mock("./actions/chat.js", () => ({
  clearSteers: { dispatch: mocks.clearDispatch },
  cancelTurn: { dispatch: mocks.cancelDispatch },
  removeSteer: { dispatch: mocks.removeDispatch },
  unqueuePrompt: { dispatch: mocks.unqueueDispatch },
  sendQueuedNow: { dispatch: mocks.sendQueuedNowDispatch },
  resumeQueue: { dispatch: mocks.resumeQueueDispatch },
}));
vi.mock("./submit.js", () => ({
  submitPrompt: vi.fn(),
  submitLabelled: vi.fn(),
  forgetDeletedChat: vi.fn(),
  inFlightMessageIDs: vi.fn(() => []),
}));
// Every export is present so real-ESM linking succeeds; only the restore is observed.
vi.mock("./attachments.js", () => ({
  addAttachmentTo: mocks.addAttachmentMock,
  removeAttachmentFrom: mocks.removeAttachmentMock,
  attachmentGeneration: vi.fn(() => 0),
  addAttachment: vi.fn(),
  takeAttachments: vi.fn(() => []),
  hasAttachments: vi.fn(() => false),
  stashAttachments: vi.fn(),
  flushAttachments: vi.fn(),
  restoreAttachments: vi.fn(),
  dropAttachments: vi.fn(),
  seedAttachments: vi.fn(),
  adoptRemoteAttachments: vi.fn(),
  _resetAttachmentsForTest: vi.fn(),
}));
vi.mock("./confirm.js", () => ({ confirm: mocks.confirmMock }));
vi.mock("./composer-value.js", () => ({ setComposerValue: mocks.setComposerValueMock }));
// The rollback's own rules are pinned against the real composer in
// pending-steers-edit-rollback.test.ts; here only what reaches it is asserted.
vi.mock("./composer-state.js", () => ({
  adoptUnownedComposer: vi.fn(),
  composerDraft: mocks.composerDraftMock,
  restoreRefusedEdit: mocks.restoreRefusedEditMock,
  giveBackComposerText: vi.fn(),
}));
// The refusal is a chat notice; the message is what these cases read.
vi.mock("./notice-subject.js", async () => {
  const store = await import("./store.js");
  return {
    chatNotice: mocks.chatNoticeMock,
    subjectName: (id: string) => store.get(id)?.name ?? "",
  };
});

const {
  clearDispatch,
  cancelDispatch,
  removeDispatch,
  confirmMock,
  setComposerValueMock,
  composerDraftMock,
  restoreRefusedEditMock,
  errorToastMock,
  unqueueDispatch,
  addAttachmentMock,
  removeAttachmentMock,
  sendQueuedNowDispatch,
  resumeQueueDispatch,
} = mocks;

import {
  setSessions,
  setActive,
  recordSteerQueued,
  openTurn,
  appendEntry,
  get,
  upsertHeader,
} from "./store.js";
import { initPendingSteers, mountSteerStack, type SteerStackSource } from "./pending-steers.js";
import { signal } from "@cplieger/reactive";
import { ICON_PAPERCLIP, ICON_QUEUE_UI, ICON_STEER, ICON_ZAP } from "./icons.js";
import { iconEl } from "./icon-el.js";
// `vitest/browser` is the Vitest 5 spelling; `@vitest/browser/context` throws.
import { page } from "vitest/browser";
import type {
  Entry,
  PendingSteer,
  QueuedPrompt,
  RunEntryView,
  RunView,
  RunWait,
  Session,
} from "./types.js";
import { compactionEntry, rowEntry, runAt, turnEntry } from "./__test-helpers__/run-order.js";
import type { Confirmation } from "./confirm.js";
import { loadCSS, mountAppCSS, ruleBody } from "./__test-helpers__/css-rules.js";
import { confirmText } from "./__test-helpers__/confirm-text.js";
import { QUOTE_ATTRIBUTION, appendQuote, quoteSelection } from "./message-quote.js";
import { pendingSteerRow, upsertSteerRow } from "./steer-rows.js";
import { LS_UI_STATE_KEY } from "./ls-keys.js";

function makeSession(chatID: string): Session {
  return {
    id: chatID,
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
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
  };
}

/** The seq the next entry of the fixture turn takes; `appendEntry` refuses any other. */
let seq = 0;

/** A row still sending, as the run step's dock holds one (`run-step-steers.ts`): the stack draws a
 *  chat's and a step's rows through one render. */
function recordSending(chatID: string, messageID: string, text: string): void {
  const s = get(chatID);
  if (s !== undefined) {
    const steers = upsertSteerRow(s.steers ?? [], pendingSteerRow(`steer-${messageID}`, text));
    setSessions([{ ...s, steers: [...steers] }]);
  }
}

/** The version of the next run order a case states, so the store takes each as newer. */
let runVersion = 0;

function landSteerEntry(
  chatID: string,
  steerID: string,
  text: string,
  state: "read" | "dropped" = "read",
): void {
  if (seq === 0) {
    const open: Entry = {
      id: "t1-open",
      turn: "t1",
      kind: "turn_open",
      seq: 0,
      ts: 1,
      payload: { source: "prompt", n: 1, prompt: { id: "m-0", text: "hi" } },
    };
    openTurn(chatID, open);
    seq = 1;
  }
  const entry: Entry = {
    id: steerID,
    turn: "t1",
    kind: "steer",
    seq,
    ts: seq + 1,
    payload: { text, origin: "user", state },
  };
  seq += 1;
  appendEntry(chatID, entry);
}

function rows(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>("#steer-stack .steer-row"));
}

function firstRow(): HTMLElement {
  const el = rows()[0];
  if (el === undefined) {
    throw new Error("no row rendered");
  }
  return el;
}

function rowAt(i: number): HTMLElement {
  const el = rows()[i];
  if (el === undefined) {
    throw new Error(`no row ${String(i)}`);
  }
  return el;
}

/** The row's state glyph against a registry icon, as markup: two different drawings never match. */
function stateGlyph(row: HTMLElement): string {
  return row.querySelector(".steer-state-icon svg")?.outerHTML ?? "no glyph";
}

function glyph(icon: string): string {
  return iconEl(icon).outerHTML;
}

function textOf(row: HTMLElement): string {
  return row.querySelector(".steer-text")?.textContent ?? "";
}

function labelOf(row: HTMLElement): string {
  return row.querySelector(".steer-state-label")?.textContent ?? "";
}

function stackHidden(): boolean {
  return document.getElementById("steer-stack")?.classList.contains("hidden") ?? false;
}

function actions(row: HTMLElement): string[] {
  return Array.from(row.querySelectorAll<HTMLElement>(".steer-act")).map(
    (b) => b.getAttribute("aria-label") ?? "",
  );
}

function actionButton(row: HTMLElement, labelStartsWith: string): HTMLButtonElement {
  const btn = Array.from(row.querySelectorAll<HTMLButtonElement>(".steer-act")).find((b) =>
    (b.getAttribute("aria-label") ?? "").startsWith(labelStartsWith),
  );
  if (btn === undefined) {
    throw new Error(`no action button starting with ${labelStartsWith}: ${String(actions(row))}`);
  }
  return btn;
}

function clickAction(row: HTMLElement, labelStartsWith: string): void {
  actionButton(row, labelStartsWith).click();
}

/** Per element, because `toEqual` over nodes compares markup and passes for a rebuild. */
function expectSameNodes(after: HTMLElement[], before: HTMLElement[]): void {
  expect(after).toHaveLength(before.length);
  before.forEach((el, i) => {
    expect(after[i], `row ${String(i)} is the same element`).toBe(el);
  });
}

function promptInput(): HTMLTextAreaElement {
  const el = document.getElementById("prompt-input");
  if (!(el instanceof HTMLTextAreaElement)) {
    throw new Error("no #prompt-input");
  }
  return el;
}

const PER_ROW = (text: string): string[] => [
  "Send this message now",
  "Queue this message instead",
  "Edit this message",
  `Delete "${text}"`,
];

describe("the steer stack", () => {
  // The module captures the stack once at init, so it has to outlive every case.
  beforeAll(() => {
    document.body.innerHTML = `
      <ul id="steer-stack" class="steer-stack hidden"></ul>
      <textarea id="prompt-input"></textarea>`;
    initPendingSteers();
  });

  beforeEach(() => {
    seq = 0;
    setSessions([makeSession("chat-1")]);
    setActive("chat-1");
    expect(rows()).toHaveLength(0);
    promptInput().value = "";
    clearDispatch.mockClear();
    cancelDispatch.mockClear();
    removeDispatch.mockReset();
    removeDispatch.mockReturnValue({ outcome: Promise.resolve({ status: "success" }) });
    confirmMock.mockClear();
    setComposerValueMock.mockClear();
    composerDraftMock.mockReset();
    composerDraftMock.mockReturnValue("");
    restoreRefusedEditMock.mockClear();
    errorToastMock.mockClear();
    unqueueDispatch.mockReset();
    unqueueDispatch.mockReturnValue({ outcome: Promise.resolve({ status: "success" }) });
    addAttachmentMock.mockClear();
    removeAttachmentMock.mockClear();
    sendQueuedNowDispatch.mockReset();
    sendQueuedNowDispatch.mockReturnValue({ outcome: Promise.resolve({ status: "success" }) });
    resumeQueueDispatch.mockClear();
  });

  it("renders into the bottom-bar stack rather than inside the composer", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "use tabs instead", origin: "user" });
    expect(firstRow().closest("#steer-stack")).not.toBeNull();
    expect(firstRow().closest("#prompt-box")).toBeNull();
  });

  it("marks a steer the agent has not read with the steer glyph, sent or unsent", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "read this", origin: "user" });
    recordSteerQueued("chat-1", {
      id: "steer-2",
      text: "then this",
      origin: "user",
      state: "unsent",
    });

    expect(rows().map(stateGlyph)).toEqual([glyph(ICON_STEER), glyph(ICON_STEER)]);
  });

  it("hides the stack entirely when there is nothing in it", () => {
    const stack = document.getElementById("steer-stack");
    expect(stack?.classList.contains("hidden")).toBe(true);
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    expect(stack?.classList.contains("hidden")).toBe(false);
  });

  it("stacks oldest first, so a new message lands at the bottom", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "first", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "second", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-3", text: "third", origin: "user" });
    expect(rows().map(textOf)).toEqual(["first", "second", "third"]);
  });

  it("says a message has been sent and is waiting", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "use tabs instead", origin: "user" });

    const row = firstRow();
    expect(row.dataset["state"]).toBe("sent");
    expect(labelOf(row)).toBe("Sent");
    expect(row.querySelector(".steer-ack")).toBeNull();
    expect(row.getAttribute("aria-label")).toBe("Sent, waiting for the agent: use tabs instead");
  });

  // A row another program posted through the API is not the user's message, so it says who sent it.
  it("says who sent a row an API caller posted", () => {
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "Agent Mail: 1 new message",
      origin: "user",
      caller: { label: "Agent Mail" },
    });
    recordSteerQueued("chat-1", {
      id: "steer-2",
      text: "nightly report",
      origin: "user",
      caller: {},
      state: "unsent",
    });

    expect(labelOf(rowAt(0))).toBe("Sent by Agent Mail");
    expect(rowAt(0).getAttribute("aria-label")).toBe(
      "Sent by Agent Mail, waiting for the agent: Agent Mail: 1 new message",
    );
    expect(labelOf(rowAt(1))).toBe("Sent by an API caller \u00b7 unread \u00b7 sends next");
  });

  it("names a Bot's rule as the sender of a steer it posted", () => {
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "Run report:fast and post it.",
      origin: "user",
      caller: { kind: "rule", label: "Fast report", rule: "R2", event: "e-2" },
      state: "unsent",
    });

    expect(labelOf(rowAt(0))).toBe("Rule: Fast report \u00b7 unread \u00b7 sends next");
  });

  // A wake kiro-cli holds is the caller's words, not the reader's: it can be deleted, never edited,
  // queued as the reader's follow-up or sent now.
  it("offers a steer an API caller sent only its Delete", () => {
    recordSteerQueued("chat-1", { id: "steer-m-1", text: "use tabs", origin: "user" });
    recordSteerQueued("chat-1", {
      id: "steer-n-1",
      text: "1 new; run grelot inbox",
      origin: "user",
      caller: { label: "grelot" },
    });

    expect(actions(rowAt(0))).toEqual(PER_ROW("use tabs"));
    expect(actions(rowAt(1))).toEqual(['Delete "1 new; run grelot inbox"']);
  });

  // Send-now takes the next turn for the reader's own steers; a wake beside them goes after it.
  it("says send-now sends the pressed message alone when the only other steer is a caller's", async () => {
    recordSteerQueued("chat-1", { id: "steer-m-1", text: "use tabs", origin: "user" });
    recordSteerQueued("chat-1", {
      id: "steer-n-1",
      text: "1 new; run grelot inbox",
      origin: "user",
      caller: { label: "grelot" },
    });

    expect(actionButton(rowAt(0), "Send this message now").dataset["tooltip"]).toBe(
      "Stops the turn and sends this message as a new one",
    );
    mocks.announceMock.mockClear();
    clickAction(rowAt(0), "Send this message now");
    await vi.waitFor(() => {
      expect(cancelDispatch).toHaveBeenCalledWith({ chatID: "chat-1", lead: "steer-m-1" });
    });
    expect(mocks.announceMock).toHaveBeenCalledWith("Stopping the turn and sending this message");
  });

  it("says a message is still sending before the server confirms it", () => {
    recordSending("chat-1", "m-1", "use tabs instead");

    const row = firstRow();
    expect(row.dataset["state"]).toBe("sending");
    expect(labelOf(row)).toBe("Sending");
    expect(row.getAttribute("aria-label")).toBe(
      "Sending, not in the agent's buffer yet: use tabs instead",
    );
  });

  // The server holds the row and no turn can read it (a bridge death, a turn end); it goes out as
  // the next prompt. Send-now has no turn to stop, so the row offers Edit and Delete.
  it("says an undelivered row sends next, and offers no send-now", () => {
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "use tabs instead",
      origin: "user",
      state: "unsent",
    });

    const row = firstRow();
    expect(row.dataset["state"]).toBe("unsent");
    expect(labelOf(row)).toBe("Unread \u00b7 sends next");
    expect(row.getAttribute("aria-label")).toBe("Unread \u00b7 sends next: use tabs instead");
    expect(actions(row)).toEqual(["Edit this message", 'Delete "use tabs instead"']);
  });

  it("turns a sent row into an unsent one in place, keeping its element", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    const before = firstRow();

    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user", state: "unsent" });

    expect(firstRow()).toBe(before);
    expect(labelOf(before)).toBe("Unread \u00b7 sends next");
  });

  it("takes a message the agent has read out of the stack entirely", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "use tabs instead", origin: "user" });
    landSteerEntry("chat-1", "steer-1", "use tabs instead");

    expect(rows()).toHaveLength(0);
    expect(stackHidden()).toBe(true);
  });

  it("leaves a row whose own entry has not landed", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "read one", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "still waiting", origin: "user" });
    landSteerEntry("chat-1", "steer-1", "read one");

    expect(rows().map(textOf)).toEqual(["still waiting"]);
    expect(stackHidden()).toBe(false);
  });

  it("takes a dropped message out of the stack the same way a read one goes", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "never read this", origin: "user" });
    landSteerEntry("chat-1", "steer-1", "never read this", "dropped");

    expect(rows()).toHaveLength(0);
    expect(stackHidden()).toBe(true);
  });

  it("leaves each row on its own entry, in either order", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "first ask", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "second ask", origin: "user" });
    landSteerEntry("chat-1", "steer-2", "second ask");
    expect(rows().map(textOf)).toEqual(["first ask"]);

    landSteerEntry("chat-1", "steer-1", "first ask");
    expect(rows()).toHaveLength(0);
  });

  // The server deletes by clearing KAS's buffer and resending the kept rows as one steer. The kept
  // rows must not be rebuilt by that, or they would fade out and back in.
  it("keeps the kept rows' elements when the deleted row leaves on its removed frame", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "two", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-3", text: "three", origin: "user" });
    const kept = [rowAt(0), rowAt(2)];

    recordSteerQueued("chat-1", { id: "steer-2", text: "two", origin: "user", state: "removed" });

    expectSameNodes(rows(), kept);
    expect(rows().map(textOf)).toEqual(["one", "three"]);
  });

  it("repaints nothing when the kept rows are resubmitted as one batch", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-3", text: "three", origin: "user" });
    const before = rows();
    const deleteBtn = actionButton(rowAt(1), "Delete");
    deleteBtn.focus();

    recordSteerQueued("chat-1", {
      id: "steer-b1",
      text: "one\n\nthree",
      origin: "user",
      replaces: ["steer-1", "steer-3"],
    });

    expectSameNodes(rows(), before);
    expect(rows().map(textOf)).toEqual(["one", "three"]);
    expect(document.activeElement, "the controls were not rebuilt").toBe(deleteBtn);
  });

  it("takes every member of the batch out when the batch is read", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-3", text: "three", origin: "user" });
    recordSteerQueued("chat-1", {
      id: "steer-b1",
      text: "one\n\nthree",
      origin: "user",
      replaces: ["steer-1", "steer-3"],
    });

    landSteerEntry("chat-1", "steer-b1", "one\n\nthree");

    expect(rows()).toHaveLength(0);
  });

  it("repaints when only the sending state changed", () => {
    recordSending("chat-1", "m-1", "one");
    expect(labelOf(firstRow())).toBe("Sending");
    expect(actions(firstRow())).toEqual([]);

    recordSteerQueued("chat-1", { id: "steer-m-1", text: "one", origin: "user" });
    expect(labelOf(firstRow())).toBe("Sent");
    expect(actions(firstRow())).toEqual(PER_ROW("one"));
  });

  // A row is confirmed twice, by the POST reply and by the SSE frame, and the second can change
  // origin alone; both the computed key and the per-row key have to see it.
  it("adds the arrow when only the origin changed", () => {
    recordSteerQueued("chat-1", { id: "steer-m-1", text: "one", origin: "agent" });
    expect(actions(firstRow())).toEqual(["Edit this message", "Discard this message"]);

    recordSteerQueued("chat-1", { id: "steer-m-1", text: "one", origin: "user" });
    expect(actions(firstRow())).toEqual(PER_ROW("one"));
  });

  it("withdraws the arrow when only the origin changed", () => {
    recordSteerQueued("chat-1", { id: "steer-m-1", text: "one", origin: "user" });
    expect(actions(firstRow())).toContain("Send this message now");

    recordSteerQueued("chat-1", { id: "steer-m-1", text: "one", origin: "agent" });
    expect(actions(firstRow())).toEqual(["Edit this message", "Discard this message"]);
  });

  it("puts the whole message in the DOM and leaves the clamping to CSS", () => {
    const long =
      "stop rewriting the parser and instead widen the existing front-matter struct with the missing field";
    recordSteerQueued("chat-1", { id: "steer-1", text: long, origin: "user" });
    expect(textOf(firstRow())).toBe(long);
    expect(textOf(firstRow())).not.toContain("\u2026");
  });

  it("collapses whitespace so a multi-line message is one block", () => {
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "first line\n\n   second line",
      origin: "user",
    });
    expect(textOf(firstRow())).toBe("first line second line");
    expect(firstRow().getAttribute("aria-label")).toBe(
      "Sent, waiting for the agent: first line second line",
    );
  });

  // The turn ended while KAS held the row: KAS's continuation reads it or its boundary drops it,
  // and a delete would empty the buffer under that read, so the row is drawn like a sending one,
  // with no controls.
  it("offers no controls on a message the agent is reading at a turn's end", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "one",
      origin: "user",
      state: "delivering",
    });

    const row = firstRow();
    expect(row.dataset["state"]).toBe("delivering");
    expect(labelOf(row)).toBe("Delivering");
    expect(row.getAttribute("aria-label")).toBe(
      "Delivering, the agent is reading or dropping it: one",
    );
    expect(actions(row)).toEqual([]);
  });

  // Discard all and Edit beside a workflow result are one clear of the whole buffer, which the
  // server refuses while the agent reads a row: offering either would only produce a refusal.
  it("offers no whole-buffer clear beside a message the agent is reading", () => {
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "mine",
      origin: "user",
      state: "delivering",
    });
    recordSteerQueued("chat-1", { id: "steer-2", text: "later", origin: "user" });
    recordSteerQueued("chat-1", { id: "notify-1", text: "workflow done", origin: "agent" });
    expect(actions(rowAt(0))).toEqual([]);
    expect(actions(rowAt(1))).toEqual(["Send this message now"]);
    expect(actions(rowAt(2))).toEqual([]);

    recordSteerQueued("chat-1", { id: "steer-1", text: "mine", origin: "user" });
    expect(actions(rowAt(2))).toEqual(["Discard all 3 unread messages"]);
  });

  // While the agent reads one row, any delete of a row in its buffer would clear that read, so the
  // server refuses it. Only a row the server holds itself (unsent) can still be edited or deleted.
  it("offers no Edit or Delete beside a message the agent is reading, except on an unsent one", () => {
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "mine",
      origin: "user",
      state: "delivering",
    });
    recordSteerQueued("chat-1", { id: "steer-2", text: "later", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-3", text: "held", origin: "user", state: "unsent" });
    expect(actions(rowAt(0))).toEqual([]);
    expect(actions(rowAt(1))).toEqual(["Send this message now"]);
    expect(actions(rowAt(2))).toEqual(["Edit this message", 'Delete "held"']);

    recordSteerQueued("chat-1", { id: "steer-1", text: "mine", origin: "user" });
    expect(actions(rowAt(1))).toEqual(PER_ROW("later"));
  });

  it("offers no controls on a message that is still sending", () => {
    recordSending("chat-1", "m-1", "one");
    expect(actions(firstRow())).toEqual([]);
  });

  it("gives every row its own Edit and Delete, the delete named by its words", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "two", origin: "user" });
    expect(actions(rowAt(0))).toEqual(PER_ROW("one"));
    expect(actions(rowAt(1))).toEqual(PER_ROW("two"));
  });

  it("shortens a long message inside the delete's name", () => {
    const long = "rebase onto main and re-run the census against both bundles first";
    recordSteerQueued("chat-1", { id: "steer-1", text: long, origin: "user" });
    expect(actions(firstRow()).at(-1)).toBe('Delete "rebase onto main and re-run the census …"');
  });

  it("cuts the delete's name before an emoji the cut would split", () => {
    const text = "a".repeat(38) + "\u{1F600} and the rest";
    recordSteerQueued("chat-1", { id: "steer-1", text, origin: "user" });
    const name = actions(firstRow()).find((a) => a.startsWith("Delete"));
    expect(name).toBe(`Delete "${"a".repeat(38)}\u2026"`);
    expect(name).not.toMatch(/[\uD800-\uDBFF](?![\uDC00-\uDFFF])/);
  });

  it("gives a still-sending row no controls beside a confirmed one that has them", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "confirmed", origin: "user" });
    recordSending("chat-1", "m-2", "still sending");
    expect(actions(rowAt(0))).toEqual(PER_ROW("confirmed"));
    expect(actions(rowAt(1))).toEqual([]);
  });

  // The server cannot resend an agent row, so it refuses a one-row delete beside one; the dock
  // offers the only removal that exists then, the whole buffer.
  it("falls back to discard-all while a workflow result waits beside the rows", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "mine", origin: "user" });
    recordSteerQueued("chat-1", { id: "notify-1", text: "workflow done", origin: "agent" });
    expect(actions(rowAt(0))).toEqual(["Send this message now", "Discard all 2 unread messages"]);
    expect(actions(rowAt(1))).toEqual(["Discard all 2 unread messages"]);

    landSteerEntry("chat-1", "notify-1", "workflow done");
    expect(actions(firstRow())).toEqual(PER_ROW("mine"));
  });

  it("stops the turn naming its row as the lead when send-now is pressed", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "actually target main", origin: "user" });
    clickAction(firstRow(), "Send this message now");

    await vi.waitFor(() => {
      expect(cancelDispatch).toHaveBeenCalledWith({ chatID: "chat-1", lead: "steer-1" });
    });
    expect(clearDispatch).not.toHaveBeenCalled();
    expect(removeDispatch).not.toHaveBeenCalled();
    expect(setComposerValueMock).not.toHaveBeenCalled();
  });

  // The server stopped nothing (the resend already carries the row), so "Stopping the turn" is false.
  it("takes back the stop announcement when the server skipped the stop", async () => {
    cancelDispatch.mockReturnValueOnce({
      outcome: Promise.resolve({ status: "success", value: true }),
    });
    recordSteerQueued("chat-1", { id: "steer-1", text: "actually target main", origin: "user" });
    clickAction(firstRow(), "Send this message now");

    await vi.waitFor(() => {
      expect(mocks.announceMock).toHaveBeenLastCalledWith(
        "The turn keeps running: the message already left the queue",
      );
    });
  });

  it("names the pressed row when several are waiting", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "first", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "second", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-3", text: "third", origin: "user" });

    clickAction(rowAt(1), "Send this message now");

    await vi.waitFor(() => {
      expect(cancelDispatch).toHaveBeenCalledWith({ chatID: "chat-1", lead: "steer-2" });
    });
  });

  it("offers no send-now control on the agent's own notice", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "workflow says hi", origin: "agent" });
    expect(actions(firstRow())).not.toContain("Send this message now");
  });

  it("says the turn stops, rather than implying the agent will read it", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    expect(actionButton(firstRow(), "Send this message now").dataset["tooltip"]).toContain(
      "Stops the turn",
    );
  });

  it("takes the row back into the composer and deletes that row alone", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "keep me", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "actually target main", origin: "user" });
    clickAction(rowAt(1), "Edit");

    // A plain delete, which leaves no transcript entry: the edited text is the next steer.
    await vi.waitFor(() => {
      expect(removeDispatch).toHaveBeenCalledWith({ chatID: "chat-1", steerID: "steer-2" });
    });
    expect(setComposerValueMock).toHaveBeenCalledWith("actually target main");
    expect(clearDispatch).not.toHaveBeenCalled();
    expect(confirmMock).not.toHaveBeenCalled();
  });

  // A lost reply must lose no text, so the box is filled before anything goes on the wire.
  it("fills the composer before the delete is dispatched", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "actually target main", origin: "user" });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(removeDispatch).toHaveBeenCalled();
    });
    const filled = setComposerValueMock.mock.invocationCallOrder[0] ?? Infinity;
    const sent = removeDispatch.mock.invocationCallOrder[0] ?? -Infinity;
    expect(filled).toBeLessThan(sent);
  });

  it("hands the chat's replaced draft to the rollback when the server refuses the delete", async () => {
    removeDispatch.mockReturnValue({
      outcome: Promise.resolve({
        status: "error",
        error: { status: 409, message: "The agent already read that message" },
      }),
    });
    composerDraftMock.mockReturnValue("half a draft");
    recordSteerQueued("chat-1", { id: "steer-1", text: "actually target main", origin: "user" });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("The agent already read that message");
    });
    expect(composerDraftMock).toHaveBeenCalledWith("chat-1");
    expect(restoreRefusedEditMock.mock.calls).toEqual([
      ["chat-1", "actually target main", "half a draft"],
    ]);
    expect(setComposerValueMock.mock.calls).toEqual([["actually target main"]]);
  });

  it("keeps the taken-back text when the delete's reply is lost", async () => {
    removeDispatch.mockReturnValue({
      outcome: Promise.resolve({ status: "error", error: { status: 0, message: "network" } }),
    });
    composerDraftMock.mockReturnValue("half a draft");
    recordSteerQueued("chat-1", { id: "steer-1", text: "actually target main", origin: "user" });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("Could not confirm the message was taken back");
    });
    expect(restoreRefusedEditMock).not.toHaveBeenCalled();
    expect(setComposerValueMock.mock.calls).toEqual([["actually target main"]]);
  });

  it("keeps the taken-back text when a proxy answers 502", async () => {
    removeDispatch.mockReturnValue({
      outcome: Promise.resolve({
        status: "error",
        error: { status: 502, message: "Bad gateway", mayHaveRun: true },
      }),
    });
    recordSteerQueued("chat-1", { id: "steer-1", text: "actually target main", origin: "user" });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("Could not confirm the message was taken back");
    });
    expect(restoreRefusedEditMock).not.toHaveBeenCalled();
  });

  it("takes an agent-adjacent row back through the whole-buffer clear", async () => {
    recordSteerQueued("chat-1", { id: "notify-1", text: "workflow done", origin: "agent" });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(clearDispatch).toHaveBeenCalledWith({ chatID: "chat-1" });
    });
    expect(setComposerValueMock).toHaveBeenCalledWith("workflow done");
    expect(removeDispatch).not.toHaveBeenCalled();
  });

  it("deletes only the pressed row, without asking", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "two", origin: "user" });
    clickAction(rowAt(1), 'Delete "two"');

    await vi.waitFor(() => {
      expect(removeDispatch).toHaveBeenCalledWith({ chatID: "chat-1", steerID: "steer-2" });
    });
    expect(removeDispatch).toHaveBeenCalledTimes(1);
    expect(confirmMock).not.toHaveBeenCalled();
    expect(clearDispatch).not.toHaveBeenCalled();
  });

  // The server moves the steer to the queue in one removal, so its words stay with the server
  // whatever becomes of the reply: on the list as a follow-up, or still in the dock.
  it("queues instead in one removal that keeps the words with the server", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "keep me", origin: "user" });
    recordSteerQueued("chat-1", { id: "steer-2", text: "run the census after", origin: "user" });
    clickAction(rowAt(1), "Queue this message instead");

    await vi.waitFor(() => {
      expect(removeDispatch).toHaveBeenCalledTimes(1);
    });
    expect(removeDispatch.mock.calls).toEqual([
      [{ chatID: "chat-1", steerID: "steer-2", queue: true }],
    ]);
    expect(setComposerValueMock).not.toHaveBeenCalled();
    expect(errorToastMock).not.toHaveBeenCalled();
  });

  it("moves nothing when the server refuses, and says why", async () => {
    removeDispatch.mockReturnValue({
      outcome: Promise.resolve({
        status: "error",
        error: { status: 409, message: "The agent already read that message" },
      }),
    });
    recordSteerQueued("chat-1", { id: "steer-1", text: "run it after", origin: "user" });
    clickAction(firstRow(), "Queue this message instead");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("The agent already read that message");
    });
    expect(setComposerValueMock).not.toHaveBeenCalled();
  });

  it("says the move is unconfirmed when the reply is lost, leaving the words with the server", async () => {
    removeDispatch.mockReturnValue({
      outcome: Promise.resolve({ status: "error", error: { status: 0, message: "network" } }),
    });
    recordSteerQueued("chat-1", { id: "steer-1", text: "run it after", origin: "user" });
    clickAction(firstRow(), "Queue this message instead");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("Could not confirm the message was moved");
    });
    expect(removeDispatch).toHaveBeenCalledTimes(1);
    expect(setComposerValueMock).not.toHaveBeenCalled();
  });

  it("reports a refused delete in the server's words", async () => {
    removeDispatch.mockReturnValue({
      outcome: Promise.resolve({
        status: "error",
        error: { status: 409, message: "A turn is starting; try again in a moment" },
      }),
    });
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    clickAction(firstRow(), "Delete");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("A turn is starting; try again in a moment");
    });
  });

  it("names the chat a refused delete was about as it was named when the delete began", async () => {
    removeDispatch.mockImplementation(() => {
      setSessions([{ ...makeSession("chat-1"), name: "renamed meanwhile" }]);
      return {
        outcome: Promise.resolve({ status: "error", error: { status: 404, message: "gone" } }),
      };
    });
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    clickAction(firstRow(), "Delete");

    await vi.waitFor(() => {
      expect(mocks.chatNoticeMock).toHaveBeenCalledWith("chat-1", "gone", "error", "test");
    });
  });

  it("discards a single agent row without asking", async () => {
    recordSteerQueued("chat-1", { id: "notify-1", text: "workflow done", origin: "agent" });
    clickAction(firstRow(), "Discard");
    await vi.waitFor(() => {
      expect(clearDispatch).toHaveBeenCalledWith({ chatID: "chat-1" });
    });
    expect(confirmMock).not.toHaveBeenCalled();
  });

  it("confirms before discarding when more than one would go", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", { id: "notify-1", text: "workflow done", origin: "agent" });
    clickAction(firstRow(), "Discard");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalled();
    });
    expect(confirmText(confirmMock.mock.calls[0]?.[0])).toContain("2");
  });

  it("sends nothing when the multi-message confirm is declined", async () => {
    confirmMock.mockResolvedValueOnce(false);
    recordSteerQueued("chat-1", { id: "steer-1", text: "one", origin: "user" });
    recordSteerQueued("chat-1", { id: "notify-1", text: "workflow done", origin: "agent" });
    clickAction(firstRow(), "Discard");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalled();
    });
    expect(clearDispatch).not.toHaveBeenCalled();
  });

  // THE RUN ORDER. The dock draws the server's list (`ChatHeader.run`) in order, each entry with the
  // server's wait; it infers neither the order nor a wait. A running turn is the transcript's, so it is
  // not drawn.

  const HEAD = turnEntry("t1", { origin: "prompt", kind: "row" });

  /** The chat's run order: `entries` behind a running turn when `turnRuns`, as the server lists them. */
  /** `compacting` is the header's mark beside the run order (`ChatHeader.compacting`). */
  function withRun(
    entries: RunEntryView[],
    { compacting = false, ...over }: Partial<RunView> & { compacting?: boolean } = {},
    turnRuns = true,
  ): void {
    const head = turnRuns ? [HEAD] : [];
    setSessions([
      {
        ...makeSession("chat-1"),
        compacting,
        run: runAt(++runVersion, [...head, ...entries], {
          ...(turnRuns ? { cancel: "t1", send: "steer" as const } : {}),
          ...over,
        }),
      },
    ]);
    setActive("chat-1");
  }

  /** Rows behind a running turn as the server waits them: one turn end per row ahead, the head's
   *  included, each with the arrow that stops the turn. */
  function behindTurn(prompts: readonly QueuedPrompt[]): RunEntryView[] {
    return prompts.map((row, i) =>
      rowEntry(
        row.id,
        i === 0 ? { after: "turns", turns: 1, this: true } : { after: "turns", turns: i + 1 },
        {
          row,
          send_now: "stop",
        },
      ),
    );
  }

  const three: QueuedPrompt[] = [
    { id: "m-q1", text: "first" },
    { id: "m-q2", text: "second" },
    { id: "m-q3", text: "third" },
  ];

  it("draws each follow-up with the wait the server gives it, in its order", () => {
    withRun(behindTurn(three));

    expect(rows().map(textOf)).toEqual(["first", "second", "third"]);
    expect(rows().map(labelOf)).toEqual(["After this turn", "After 2 turns", "After 3 turns"]);
    expect(rowAt(2).getAttribute("aria-label")).toBe("After 3 turns: third");
  });

  it("marks each follow-up with the queue glyph", () => {
    withRun(behindTurn(three));

    expect(rows().map(stateGlyph)).toEqual([
      glyph(ICON_QUEUE_UI),
      glyph(ICON_QUEUE_UI),
      glyph(ICON_QUEUE_UI),
    ]);
  });

  it("draws no row for a running turn, kiro-cli's run or a retry: their messages are the transcript's", () => {
    withRun([
      rowEntry("retry-1", { after: "turns", turns: 1, this: true }, { kind: "retry" }),
      ...behindTurn([{ id: "m-q1", text: "first" }]),
    ]);

    expect(rows().map(textOf)).toEqual(["first"]);
  });

  // A follow-up another program queued through the API is not the user's, so it says who sent it.
  it("says who sent a follow-up an API caller queued", () => {
    withRun(behindTurn([{ id: "m-q1", text: "from grelot", caller: { label: "grelot" } }]));

    expect(labelOf(firstRow())).toBe("Sent by grelot \u00b7 after this turn");
  });

  // A Bot's rule queued its prompt: the row reads as the rule's label, under the zap glyph.
  it("reads a rule's queued prompt as Rule: <name> under the zap glyph", () => {
    const caller = { kind: "rule", label: "Fast report", rule: "R2", event: "e-2" };
    withRun(
      behindTurn([
        { id: "m-q1", text: "Run report:fast and post it.", label: "Rule: Fast report", caller },
      ]),
    );

    expect(labelOf(firstRow())).toBe("After this turn");
    expect(textOf(firstRow())).toBe("Rule: Fast report");
    expect(firstRow().getAttribute("aria-label")).toBe("After this turn: Rule: Fast report");
    expect(stateGlyph(firstRow())).toBe(glyph(ICON_ZAP));
  });

  /** A wake the notify door holds behind the reader's rows, waiting `wait`, as the server lists it. */
  function wake(id: string, text: string, wait: RunWait): RunEntryView {
    return rowEntry(id, wait, {
      origin: "notify",
      want: "either",
      row: { id, text, caller: { label: "grelot" } },
    });
  }

  // A wake waiting behind the reader's own follow-up is grelot's words: drawn with its sender, never
  // edited or sent early, and discarded like any row.
  it("draws a wake waiting behind the reader's follow-up as grelot's row, which can only be discarded", async () => {
    withRun([
      ...behindTurn([{ id: "m-q1", text: "then add tests" }]),
      wake("n-1", "1 new; run grelot inbox", { after: "turns", turns: 2 }),
    ]);
    const row = rowAt(1);

    expect(rows().map(textOf)).toEqual(["then add tests", "1 new; run grelot inbox"]);
    expect(labelOf(row)).toBe("Sent by grelot \u00b7 after 2 turns");
    expect(actions(row)).toEqual(["Discard this message from grelot"]);
    expect(actionButton(row, "Discard").dataset["tooltip"]).toBe(
      "It has not been sent. grelot may send it again while it stays unread",
    );

    clickAction(row, "Discard");
    await vi.waitFor(() => {
      expect(unqueueDispatch).toHaveBeenCalledExactlyOnceWith({
        chatID: "chat-1",
        messageID: "n-1",
      });
    });
  });

  // One waiting row per sender: grelot's next wake replaces the waiting one's words and keeps its place.
  it("replaces a waiting wake's words in place when its sender's next wake arrives", () => {
    withRun([
      ...behindTurn([{ id: "m-q1", text: "then add tests" }]),
      wake("n-1", "1 new; run grelot inbox", { after: "turns", turns: 2 }),
    ]);
    const before = rows();

    withRun([
      ...behindTurn([{ id: "m-q1", text: "then add tests" }]),
      wake("n-1", "2 new; run grelot inbox", { after: "turns", turns: 2 }),
    ]);

    expectSameNodes(rows(), before);
    expect(textOf(rowAt(1))).toBe("2 new; run grelot inbox");
    expect(rowAt(1).getAttribute("aria-label")).toBe(
      "Sent by grelot \u00b7 after 2 turns: 2 new; run grelot inbox",
    );
  });

  /** marotte's continue of a turn that failed on the rate limit, as the server lists it on an idle chat:
   *  attempt `attempt` of 6, due `inMs` from now. */
  function retry(attempt: number, inMs: number): RunEntryView {
    return rowEntry(
      "m-c",
      { after: "next" },
      {
        origin: "throttle",
        want: "prompt",
        row: {
          id: "m-c",
          text: "Continue - your previous turn was interrupted before it finished. Pick up where you left off.",
          caller: { kind: "marotte", label: "marotte" },
        },
        auto_continue: { attempt, attempts: 6, due_at: Date.now() + inMs },
      },
    );
  }

  // The continue is a pending row: it says it retries after the rate limit, which attempt it is and when it
  // goes, and its one control cancels the retry.
  it("draws marotte's retry after the rate limit with its attempt, countdown and Cancel", async () => {
    withRun([retry(2, 45_000)], { send: "prompt" }, false);
    const row = firstRow();

    expect(textOf(row)).toBe("Retrying after the rate limit, attempt 2 of 6, in 45s");
    expect(labelOf(row)).toBe("Sent by marotte \u00b7 retrying");
    expect(row.getAttribute("aria-label")).toBe(
      "Sent by marotte \u00b7 retrying: Retrying after the rate limit, attempt 2 of 6, in 45s",
    );
    expect(actions(row)).toEqual(["Cancel the retry"]);

    mocks.announceMock.mockClear();
    clickAction(row, "Cancel the retry");
    expect(mocks.announceMock).toHaveBeenCalledExactlyOnceWith("Cancelling the retry");
    await vi.waitFor(() => {
      expect(unqueueDispatch).toHaveBeenCalledExactlyOnceWith({
        chatID: "chat-1",
        messageID: "m-c",
      });
    });
  });

  it("counts the retry down every second, in minutes past 90 s, and says shortly once it is due", () => {
    vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
    try {
      withRun([retry(6, 300_000)], { send: "prompt" }, false);
      const row = firstRow();
      expect(textOf(row)).toBe("Retrying after the rate limit, attempt 6 of 6, in 5 min");

      vi.advanceTimersByTime(211_000);
      expect(textOf(row)).toBe("Retrying after the rate limit, attempt 6 of 6, in 89s");
      vi.advanceTimersByTime(1_000);
      expect(textOf(row)).toBe("Retrying after the rate limit, attempt 6 of 6, in 88s");
      expect(row.getAttribute("aria-label")).toBe(
        "Sent by marotte \u00b7 retrying: Retrying after the rate limit, attempt 6 of 6, in 88s",
      );

      vi.advanceTimersByTime(88_000);
      expect(textOf(row)).toBe("Retrying after the rate limit, attempt 6 of 6, shortly");
    } finally {
      vi.useRealTimers();
    }
  });

  // THE PAUSED QUEUE (user ruling 2026-11-13). Stop pauses the whole queue: every sender's rows stay, each with its
  // sender, and nothing goes until the reader sends something or presses Resume on the queue.
  function stoppedQueue(): RunEntryView[] {
    return [
      rowEntry(
        "m-q1",
        { after: "paused" },
        {
          state: "paused",
          stop_paused: true,
          row: { id: "m-q1", text: "then add tests" },
          send_now: "now",
        },
      ),
      {
        ...wake("n-1", "1 new; run grelot inbox", { after: "paused" }),
        state: "paused",
        stop_paused: true,
      },
    ];
  }

  it("draws the rows a stop paused under the paused queue's head, each with its sender", () => {
    withRun(stoppedQueue(), { send: "prompt" }, false);

    expect(rows().map(labelOf)).toEqual(["Paused", "Paused", "Sent by grelot \u00b7 paused"]);
    expect(rows().map(textOf)).toEqual([
      "Stopped. The messages below wait for your next message or Resume",
      "then add tests",
      "1 new; run grelot inbox",
    ]);
    expect(actions(rowAt(0))).toEqual(["Resume the queue"]);
    expect(actions(rowAt(1))).toEqual([
      "Send this follow-up next",
      "Edit this follow-up",
      "Discard this follow-up",
    ]);
    expect(actions(rowAt(2))).toEqual(["Discard this message from grelot"]);
  });

  it("keeps the paused queue's head over a caller's row once the reader discarded their own", () => {
    const callerOnly = stoppedQueue().slice(1);
    withRun(callerOnly, { send: "prompt" }, false);

    expect(rows().map(labelOf)).toEqual(["Paused", "Sent by grelot \u00b7 paused"]);
    expect(actions(rowAt(0))).toEqual(["Resume the queue"]);
  });

  it("resumes the chat's queue from the paused queue's head", async () => {
    withRun(stoppedQueue(), { send: "prompt" }, false);

    clickAction(rowAt(0), "Resume the queue");
    await vi.waitFor(() => {
      expect(resumeQueueDispatch).toHaveBeenCalledExactlyOnceWith({ chatID: "chat-1" });
    });
    expect(unqueueDispatch).not.toHaveBeenCalled();
    expect(sendQueuedNowDispatch).not.toHaveBeenCalled();
  });

  // Rows a broken close paused go by themselves at the next clean turn end: no Resume.
  it("draws no paused queue's head over rows paused until the next turn", () => {
    withRun(
      [
        rowEntry(
          "m-q1",
          { after: "turns", turns: 1 },
          { state: "paused", row: { id: "m-q1", text: "first" }, send_now: "now" },
        ),
      ],
      { send: "prompt" },
      false,
    );

    expect(rows().map(labelOf)).toEqual(["After the next turn"]);
  });

  // Past three messages the stack shows its first two and a fold row naming the rest, as the run bar folds
  // behind its one header line from three runs.
  describe("the stack's fold", () => {
    let styleEl: HTMLStyleElement | null = null;
    const extra: HTMLElement[] = [];

    beforeAll(() => {
      styleEl = mountAppCSS();
    });

    beforeEach(() => {
      localStorage.removeItem(LS_UI_STATE_KEY);
    });

    afterAll(() => {
      styleEl?.remove();
      for (const e of extra) {
        e.remove();
      }
      localStorage.removeItem(LS_UI_STATE_KEY);
    });

    function prompts(n: number): QueuedPrompt[] {
      return Array.from({ length: n }, (_, i) => ({
        id: `m-q${String(i + 1)}`,
        text: `follow-up ${String(i + 1)}`,
      }));
    }

    function texts(n: number): string[] {
      return prompts(n).map((p) => p.text);
    }

    function foldIn(stack: Element): HTMLElement | null {
      return stack.querySelector<HTMLElement>(":scope > .steer-fold");
    }

    function toggleIn(stack: Element): HTMLButtonElement {
      const btn = foldIn(stack)?.querySelector<HTMLButtonElement>("button.steer-fold-toggle");
      if (btn === undefined || btn === null) {
        throw new Error("no fold toggle");
      }
      return btn;
    }

    function chatStack(): HTMLElement {
      return document.getElementById("steer-stack")!;
    }

    function shownIn(stack: Element): string[] {
      return Array.from(stack.querySelectorAll<HTMLElement>(".steer-row"))
        .filter((r) => r.checkVisibility())
        .map(textOf);
    }

    /** A run step's stack over `n` steers, as the run tab mounts one. */
    function stepStack(n: number): HTMLElement {
      const steers = Array.from({ length: n }, (_, i): PendingSteer => ({
        id: `steer-s${String(i + 1)}`,
        text: `follow-up ${String(i + 1)}`,
        origin: "user",
      }));
      const stack = document.createElement("ul");
      stack.className = "steer-stack hidden";
      document.body.appendChild(stack);
      extra.push(stack);
      mountSteerStack(stack, {
        read: () => ({ id: "wf_1|root/review", steers }),
        edit: () => Promise.resolve(),
        editByClear: () => Promise.resolve(),
        remove: () => Promise.resolve(),
        discard: () => Promise.resolve(),
        waitingFor: "the step",
      });
      return stack;
    }

    it("draws no fold row for three rows and shows every row", () => {
      withRun(behindTurn(prompts(3)));

      expect(foldIn(chatStack())).toBeNull();
      expect(shownIn(chatStack())).toEqual(texts(3));
    });

    it("folds four rows behind their first two and a fold row naming the other two", () => {
      withRun(behindTurn(prompts(4)));

      const fold = foldIn(chatStack());
      expect(fold).not.toBeNull();
      expect(Array.from(chatStack().children).indexOf(fold!)).toBe(2);
      const toggle = toggleIn(chatStack());
      expect(toggle.textContent).toBe("+2 more");
      expect(toggle.getAttribute("aria-expanded")).toBe("false");
      expect(toggle.getAttribute("aria-label")).toBe("Show 2 more waiting messages");
      expect(shownIn(chatStack())).toEqual(texts(2));
      expect(rowAt(2).checkVisibility()).toBe(false);
      expect(rowAt(3).checkVisibility()).toBe(false);
    });

    it("opens in place with the same rows, and folds them again", () => {
      withRun(behindTurn(prompts(4)));
      const before = rows();
      const fold = foldIn(chatStack());

      toggleIn(chatStack()).click();

      const after = rows();
      expect(after).toHaveLength(4);
      after.forEach((r, i) => {
        expect(r, `row ${String(i)} kept its node`).toBe(before[i]);
      });
      expect(shownIn(chatStack())).toEqual(texts(4));
      expect(foldIn(chatStack())).toBe(fold);
      expect(Array.from(chatStack().children).indexOf(fold!)).toBe(2);
      const toggle = toggleIn(chatStack());
      expect(toggle.getAttribute("aria-expanded")).toBe("true");
      expect(toggle.textContent).toBe("Show fewer");
      expect(toggle.getAttribute("aria-label")).toBe("Show fewer waiting messages");

      toggle.click();

      expect(shownIn(chatStack())).toEqual(texts(2));
      expect(toggleIn(chatStack()).getAttribute("aria-expanded")).toBe("false");
    });

    it("keeps the reader's choice across a repaint and on a stack mounted after it", () => {
      withRun(behindTurn(prompts(4)));
      toggleIn(chatStack()).click();

      withRun(behindTurn(prompts(5)));

      expect(shownIn(chatStack())).toEqual(texts(5));
      expect(toggleIn(chatStack()).getAttribute("aria-expanded")).toBe("true");
      const step = stepStack(4);
      expect(shownIn(step)).toEqual(texts(4));
    });

    it("removes the fold row when the rows fall back to three", () => {
      withRun(behindTurn(prompts(4)));
      expect(foldIn(chatStack())).not.toBeNull();

      withRun(behindTurn(prompts(3)));

      expect(foldIn(chatStack())).toBeNull();
      expect(shownIn(chatStack())).toEqual(texts(3));
    });

    it("hands focus to the toggle when the focused row folds away", () => {
      withRun(behindTurn(prompts(3)));
      const btn = rowAt(2).querySelector<HTMLButtonElement>(".steer-act")!;
      btn.focus();
      expect(document.activeElement).toBe(btn);

      withRun(behindTurn(prompts(4)));

      expect(document.activeElement).toBe(toggleIn(chatStack()));
    });

    it("hands the toggle's focus to the row in its place when the fold row leaves", () => {
      withRun(behindTurn(prompts(4)));
      toggleIn(chatStack()).focus();

      withRun(behindTurn(prompts(3)));

      expect(document.activeElement).toBe(rowAt(2).querySelector(".steer-act"));
    });

    it("folds a run step's stack by the same rule", () => {
      const step = stepStack(5);

      expect(shownIn(step)).toEqual(texts(2));
      expect(toggleIn(step).textContent).toBe("+3 more");
    });

    it("folds an 18-row chat to its first two rows and +16 more", () => {
      withRun(behindTurn(prompts(18)));

      expect(shownIn(chatStack())).toEqual(texts(2));
      expect(toggleIn(chatStack()).textContent).toBe("+16 more");
    });

    /** `ahead` rows the stop did not pause, then the paused queue's head over `paused` rows it paused. */
    function stoppedBehind(ahead: number, paused: number): RunEntryView[] {
      const entry = (id: string, wait: RunWait, over: Partial<RunEntryView>): RunEntryView =>
        rowEntry(id, wait, { row: { id, text: id }, send_now: "now", ...over });
      return [
        ...Array.from({ length: ahead }, (_, i) =>
          entry(`m-a${String(i + 1)}`, { after: "next" }, {}),
        ),
        ...Array.from({ length: paused }, (_, i) =>
          entry(`m-p${String(i + 1)}`, { after: "paused" }, { state: "paused", stop_paused: true }),
        ),
      ];
    }

    const PAUSED = "Stopped. The messages below wait for your next message or Resume";

    /** The stack's lines top to bottom as a reader sees them, the fold row by its words. */
    function linesIn(stack: Element): string[] {
      return Array.from(stack.children)
        .filter((c): c is HTMLElement => c instanceof HTMLElement && c.checkVisibility())
        .map((c) => (c === foldIn(stack) ? toggleIn(stack).textContent : textOf(c)));
    }

    it("keeps a paused queue's head with its Resume under the fold row, folding the rows after it", () => {
      withRun(stoppedBehind(2, 3), { send: "prompt" }, false);

      expect(linesIn(chatStack())).toEqual(["m-a1", "m-a2", "+3 more", PAUSED]);
      expect(actions(rowAt(2))).toEqual(["Resume the queue"]);
      const toggle = toggleIn(chatStack());
      expect(toggle.getAttribute("aria-label")).toBe("Show 3 more waiting messages");
    });

    it("folds the rows ahead of a paused queue's head behind their first two, the head under the fold row", () => {
      withRun(stoppedBehind(5, 2), { send: "prompt" }, false);

      expect(linesIn(chatStack())).toEqual(["m-a1", "m-a2", "+5 more", PAUSED]);
      expect(actions(rowAt(5))).toEqual(["Resume the queue"]);
    });

    it("opens a fold over a paused queue's head in send order", () => {
      withRun(stoppedBehind(3, 2), { send: "prompt" }, false);

      toggleIn(chatStack()).click();

      expect(linesIn(chatStack())).toEqual([
        "m-a1",
        "m-a2",
        "Show fewer",
        "m-a3",
        PAUSED,
        "m-p1",
        "m-p2",
      ]);
    });

    it("draws no fold over three messages and a paused queue's head", () => {
      withRun(stoppedBehind(2, 1), { send: "prompt" }, false);

      expect(foldIn(chatStack())).toBeNull();
      expect(shownIn(chatStack())).toEqual(["m-a1", "m-a2", PAUSED, "m-p1"]);
    });

    it("hands the toggle's focus to the paused queue's Resume when the fold above it leaves", () => {
      withRun(stoppedBehind(2, 3), { send: "prompt" }, false);
      toggleIn(chatStack()).focus();

      withRun(stoppedBehind(2, 1), { send: "prompt" }, false);

      expect(document.activeElement).toBe(actionButton(rowAt(2), "Resume the queue"));
    });

    it("counts only the messages it hides, never the running compaction", () => {
      withRun(behindTurn(prompts(4)), { compacting: true });

      expect(shownIn(chatStack())).toEqual(["Compacting the context\u2026", ...texts(2)]);
      const toggle = toggleIn(chatStack());
      expect(toggle.textContent).toBe("+2 more");
      expect(toggle.getAttribute("aria-label")).toBe("Show 2 more waiting messages");
    });
  });

  // A follow-up's files lead its row as a paperclip and the first file's name, "+N" counting the rest, so a
  // row whose message is only an attachment never reads as empty.
  describe("a follow-up's attachments", () => {
    let styleEl: HTMLStyleElement | null = null;
    const SHOT = "pasted-2026-11-16T10-00-41.png";

    beforeAll(() => {
      styleEl = mountAppCSS();
    });

    beforeEach(() => {
      localStorage.removeItem(LS_UI_STATE_KEY);
    });

    afterAll(() => {
      styleEl?.remove();
      localStorage.removeItem(LS_UI_STATE_KEY);
    });

    function files(...names: string[]): NonNullable<QueuedPrompt["attachments"]> {
      return names.map((name) => ({ path: `/uploads/${name}`, name }));
    }

    function attachOf(row: HTMLElement): HTMLElement | null {
      return row.querySelector<HTMLElement>(".steer-text > .steer-attach");
    }

    function nameOf(row: HTMLElement): string {
      return attachOf(row)?.querySelector(".steer-attach-name")?.textContent ?? "";
    }

    function moreOf(row: HTMLElement): string | null {
      return attachOf(row)?.querySelector(".steer-attach-more")?.textContent ?? null;
    }

    it("leads an attachment-only follow-up with a paperclip and the file's name", () => {
      withRun(behindTurn([{ id: "m-q1", text: "", attachments: files(SHOT) }]));
      const row = firstRow();

      expect(attachOf(row)?.querySelector(".steer-attach-icon svg")).toBeInstanceOf(SVGElement);
      expect(attachOf(row)?.querySelector(".steer-attach-icon svg")?.outerHTML).toBe(
        glyph(ICON_PAPERCLIP),
      );
      expect(nameOf(row)).toBe(SHOT);
      expect(moreOf(row)).toBeNull();
      expect(attachOf(row)?.checkVisibility()).toBe(true);
      expect(row.getAttribute("aria-label")).toBe(`After this turn: Attached ${SHOT}`);
      expect(row.dataset["tooltip"]).toBe(`Attached: ${SHOT}`);
    });

    it("names the first of two attachments and counts the other", () => {
      withRun(behindTurn([{ id: "m-q1", text: "", attachments: files("a.png", "b.png") }]));
      const row = firstRow();

      expect(nameOf(row)).toBe("a.png");
      expect(moreOf(row)).toBe("+1");
      expect(row.getAttribute("aria-label")).toBe("After this turn: Attached a.png and 1 more");
    });

    it("puts the attachment before the text, on the text's first line", () => {
      withRun(behindTurn([{ id: "m-q1", text: "look at this", attachments: files("a.ts") }]));
      const row = firstRow();
      const text = row.querySelector<HTMLElement>(".steer-text")!;

      expect(text.firstElementChild).toBe(attachOf(row));
      expect(text.lastChild?.textContent).toBe("look at this");
      const words = document.createRange();
      words.selectNodeContents(text.lastChild!);
      const icon = attachOf(row)!.getBoundingClientRect();
      const line = words.getClientRects()[0]!;
      expect(line.top, "the text starts on the label's line").toBeLessThan(icon.bottom);
      expect(line.left, "the text follows the label").toBeGreaterThanOrEqual(icon.right);
      expect(row.getAttribute("aria-label")).toBe("After this turn: Attached a.ts, look at this");
    });

    it("names every file in the tooltip, above the message", () => {
      withRun(
        behindTurn([
          { id: "m-q1", text: "compare these", attachments: files("a.png", "b.png", "c.png") },
        ]),
      );

      expect(firstRow().dataset["tooltip"]).toBe("Attached: a.png, b.png, c.png\ncompare these");
      expect(moreOf(firstRow())).toBe("+2");
    });

    it("draws the label again when a row's files change under the same text", () => {
      withRun(behindTurn([{ id: "m-q1", text: "look", attachments: files("a.png") }]));
      const row = firstRow();

      withRun(behindTurn([{ id: "m-q1", text: "look", attachments: files("b.png") }]));

      expect(firstRow()).toBe(row);
      expect(nameOf(row)).toBe("b.png");
    });

    it("shows the label on an attachment-only row among a folded stack's first two", () => {
      withRun(
        behindTurn([
          { id: "m-q1", text: "first" },
          { id: "m-q2", text: "", attachments: files(SHOT) },
          { id: "m-q3", text: "third" },
          { id: "m-q4", text: "fourth" },
        ]),
      );
      const row = rowAt(1);

      expect(document.querySelector("#steer-stack > .steer-fold")).not.toBeNull();
      expect(row.checkVisibility()).toBe(true);
      expect(attachOf(row)?.checkVisibility()).toBe(true);
      expect(nameOf(row)).toBe(SHOT);
    });
  });

  // A phone row has room for the message and its glyph, not the state word; a row someone else sent still names
  // its sender there, since the reader must see who is waiting in the queue.
  describe("at phone width", () => {
    let styleEl: HTMLStyleElement | null = null;
    let entry: { readonly width: number; readonly height: number } | null = null;

    beforeAll(() => {
      entry = { width: window.innerWidth, height: window.innerHeight };
      styleEl = mountAppCSS();
    });

    afterAll(async () => {
      styleEl?.remove();
      if (entry !== null) {
        await page.viewport(entry.width, entry.height);
      }
    });

    /** The label as drawn: `innerText` leaves out a hidden child and applies the uppercase, but answers the
     *  whole text for an element that is not rendered itself. */
    function shownLabel(row: HTMLElement): string {
      const label = row.querySelector<HTMLElement>(".steer-state-label");
      return label?.checkVisibility() === true ? label.innerText.toLowerCase() : "";
    }

    async function atWidth(width: number): Promise<void> {
      await page.viewport(width, 800);
      expect(window.innerWidth, "viewport actually resized").toBe(width);
    }

    it("names the sender of a caller's row and drops every state word", async () => {
      await atWidth(390);
      withRun(stoppedQueue(), { send: "prompt" }, false);

      expect(rows().map(shownLabel)).toEqual(["", "", "sent by grelot"]);
    });

    it("names the sender of a caller's steer", async () => {
      await atWidth(390);
      recordSteerQueued("chat-1", { id: "steer-m-1", text: "use tabs", origin: "user" });
      recordSteerQueued("chat-1", {
        id: "steer-n-1",
        text: "nightly report",
        origin: "user",
        caller: { label: "Agent Mail" },
        state: "unsent",
      });

      expect(rows().map(shownLabel)).toEqual(["", "sent by agent mail"]);
    });

    it("leaves the message the wider column under the longest caller label", async () => {
      await atWidth(360);
      const label = "a".repeat(64);
      withRun([
        ...behindTurn([{ id: "m-q1", text: "1 new; run grelot inbox", caller: { label } }]),
      ]);
      const row = firstRow();
      const width = (sel: string): number =>
        row.querySelector(sel)?.getBoundingClientRect().width ?? 0;

      expect(width(".steer-text")).toBeGreaterThan(width(".steer-state"));
    });

    it("keeps the whole label at desktop width", async () => {
      await atWidth(1280);
      withRun(stoppedQueue(), { send: "prompt" }, false);

      expect(rows().map(shownLabel)).toEqual(["paused", "paused", "sent by grelot \u00b7 paused"]);
    });
  });

  it("draws a quoted follow-up's passage as a sent prompt's band, and names it without the marks", () => {
    withRun(
      behindTurn([
        {
          id: "m-q",
          text: `${appendQuote("", quoteSelection("quoted", "From Kiro's reply"))}reply`,
        },
      ]),
    );
    const row = firstRow();
    expect(row.querySelector(".steer-text > blockquote.turn-req-quote")?.textContent).toBe(
      "From Kiro's reply: quoted",
    );
    expect(textOf(row)).toBe("From Kiro's reply: quotedreply");
    expect(row.getAttribute("aria-label")).toBe("After this turn: From Kiro's reply: quoted reply");
    expect(row.dataset["tooltip"]).toBe("From Kiro's reply: quoted\n\nreply");
  });

  it("draws every quote in a follow-up as a band, and names each without the marks", () => {
    const quote = (words: string): string => quoteSelection(words, "From Kiro's reply");
    withRun(
      behindTurn([
        {
          id: "m-q2",
          text: `${appendQuote(`${appendQuote("", quote("one"))}reply`, quote("two"))}more`,
        },
      ]),
    );
    const row = firstRow();
    const bands = [...row.querySelectorAll(".steer-text > blockquote.turn-req-quote")];
    expect(bands.map((b) => b.textContent)).toEqual([
      "From Kiro's reply: one",
      "From Kiro's reply: two",
    ]);
    expect(textOf(row)).toBe("From Kiro's reply: onereplyFrom Kiro's reply: twomore");
    expect(row.getAttribute("aria-label")).toBe(
      "After this turn: From Kiro's reply: one reply From Kiro's reply: two more",
    );
    expect(row.dataset["tooltip"]).toBe(
      "From Kiro's reply: one\n\nreply\n\nFrom Kiro's reply: two\n\nmore",
    );
  });

  // A compaction is one kiro-cli call the header marks while it runs (`compacting`); no run-order entry.
  it("draws the running compaction from the header's mark, with no control", () => {
    withRun([], { send: "prompt", compacting: true }, false);

    expect(rows()).toHaveLength(1);
    expect(firstRow().dataset["state"]).toBe("compacting");
    expect(textOf(firstRow())).toBe("Compacting the context\u2026");
    expect(labelOf(firstRow())).toBe("Running");
    expect(firstRow().getAttribute("aria-label")).toBe("Running: Compacting the context\u2026");
    expect(firstRow().querySelector(".steer-state-icon .steer-spinner")).not.toBeNull();
    expect(actions(firstRow())).toEqual([]);
  });

  // kiro-cli's compaction moves no run version, so each header frame is the mark's authority.
  it("draws and clears the row from two headers at the same run version", () => {
    withRun([], { send: "prompt" }, false);
    const header = {
      id: "chat-1",
      name: "chat-1",
      run: get("chat-1")!.run!,
      usage: { context_pct: 0, context_size: 0, credits: 0, last_turn_ms: 0 },
      turn_count: 0,
      created_at: 0,
      updated_at: 0,
    };

    upsertHeader({ ...header, compacting: true });
    expect(rows().map(textOf)).toEqual(["Compacting the context\u2026"]);

    upsertHeader({ ...header, compacting: false });
    expect(rows()).toEqual([]);
  });

  // A press mid-turn waits on the run order ahead of the rows queued before it, until the turn ends.
  it("draws a queued compaction in run order, with Discard alone", async () => {
    withRun([compactionEntry("compact-1"), ...behindTurn([{ id: "m-q1", text: "first" }])]);

    expect(rows().map(textOf)).toEqual(["Compact the context", "first"]);
    const row = firstRow();
    expect(row.dataset["kind"]).toBe("compact_queued");
    expect(labelOf(row)).toBe("After this turn");
    expect(row.getAttribute("aria-label")).toBe("After this turn: Compact the context");
    expect(actions(row)).toEqual(["Cancel this compaction"]);

    clickAction(row, "Cancel this compaction");
    await vi.waitFor(() => {
      expect(unqueueDispatch).toHaveBeenCalledExactlyOnceWith({
        chatID: "chat-1",
        messageID: "compact-1",
      });
    });
  });

  // Stop pauses a queued compaction with the rest of the queue, so the paused queue's head leads it.
  it("draws a compaction a stop paused under the paused queue's head, Cancel kept", () => {
    withRun(
      [
        compactionEntry("compact-1", {
          state: "paused",
          stop_paused: true,
          wait: { after: "paused" },
        }),
        ...stoppedQueue(),
      ],
      { send: "prompt" },
      false,
    );

    expect(rows().map(textOf)).toEqual([
      "Stopped. The messages below wait for your next message or Resume",
      "Compact the context",
      "then add tests",
      "1 new; run grelot inbox",
    ]);
    expect(labelOf(rowAt(1))).toBe("Paused");
    expect(actions(rowAt(1))).toEqual(["Cancel this compaction"]);
  });

  // The live entry is the header's running row: it is never drawn twice.
  it("draws a running compaction entry once, as the header's running row", () => {
    withRun(
      [compactionEntry("compact-1", { state: "running", wait: { after: "running" } })],
      {
        send: "queue",
        compacting: true,
      },
      false,
    );

    expect(rows().map(textOf)).toEqual(["Compacting the context\u2026"]);
  });

  it("draws no compaction row while no call runs", () => {
    withRun([], { send: "prompt", compacting: false }, false);

    expect(rows()).toEqual([]);
  });

  // Nothing waits on the call: a message sent meanwhile goes as any other, under the running row.
  it("draws a message sent while the compaction runs with its own wait, never after the compaction", () => {
    withRun(
      [rowEntry("m-q1", { after: "next" }, { row: { id: "m-q1", text: "first" } })],
      { send: "queue", compacting: true },
      false,
    );

    expect(rows().map(textOf)).toEqual(["Compacting the context\u2026", "first"]);
    expect(rows().map(labelOf)).toEqual(["Running", "Sends next"]);
  });

  it("drops the compaction row when its call ends, keeping the rows under it", () => {
    withRun(behindTurn([{ id: "m-q1", text: "first" }]), { compacting: true });
    const queued = rowAt(1);

    withRun(behindTurn([{ id: "m-q1", text: "first" }]), { compacting: false });

    expectSameNodes(rows(), [queued]);
  });

  it("draws a taken row whose turn has not opened as starting", () => {
    withRun(
      [
        rowEntry(
          "m-q1",
          { after: "starting" },
          { state: "starting", row: { id: "m-q1", text: "first" } },
        ),
      ],
      { send: "queue" },
      false,
    );

    expect(rows().map(labelOf)).toEqual(["Starting"]);
    expect(actions(firstRow())).toEqual(["Edit this follow-up", "Discard this follow-up"]);
  });

  // Edit would put the record text in the composer and unqueue the row with its decisions, so a later send would carry
  // the record with nothing behind it.
  it("offers no Edit on a queued row that carries review decisions, and keeps it on the reader's other rows", () => {
    const decisions = {
      review_id: "rev-0123456789abcdef01234567",
      iteration: 1,
      iteration_budget: 3,
      decisions: [{ finding_id: "f-0123456789abcdef", choice: "fix" as const }],
    };
    withRun(
      [
        rowEntry(
          "m-r",
          { after: "starting" },
          {
            state: "starting",
            row: { id: "m-r", text: "Review decisions", review_decisions: decisions },
          },
        ),
        rowEntry(
          "m-q1",
          { after: "starting" },
          { state: "starting", row: { id: "m-q1", text: "first" } },
        ),
      ],
      { send: "queue" },
      false,
    );

    expect(actions(rowAt(0))).toEqual(["Discard this follow-up"]);
    expect(actions(rowAt(1))).toEqual(["Edit this follow-up", "Discard this follow-up"]);
  });

  it("gives a held row its words and no arrow", () => {
    withRun([
      rowEntry(
        "m-h",
        { after: "held" },
        { state: "held", row: { id: "m-h", text: "from before" } },
      ),
      ...behindTurn([{ id: "m-q1", text: "first" }]),
    ]);

    expect(rows().map(labelOf)).toEqual([
      "Not sent \u00b7 the server restarted",
      "After this turn",
    ]);
    expect(firstRow().dataset["held"]).toBe("");
    expect(actions(firstRow())).toEqual(["Edit this follow-up", "Discard this follow-up"]);
  });

  it("says a row held for a paused Bot waits for Resume Bot", () => {
    withRun([
      rowEntry(
        "n-1",
        { after: "bot_paused" },
        { state: "held", bot_held: true, row: { id: "n-1", text: "1 new" } },
      ),
    ]);

    expect(rows().map(labelOf)).toEqual(["Waits for Resume Bot"]);
  });

  it("keeps a steer the agent has yet to read above every entry, under the running turn", () => {
    withRun(behindTurn([{ id: "m-q1", text: "then add tests" }]));
    recordSteerQueued("chat-1", { id: "steer-1", text: "in this turn", origin: "user" });

    expect(rows().map(textOf)).toEqual(["in this turn", "then add tests"]);
    expect(rows().map(labelOf)).toEqual(["Sent", "After this turn"]);
  });

  it("leads the dock with the running compaction, above a steer of the turn sent meanwhile", () => {
    withRun([], { compacting: true });
    recordSteerQueued("chat-1", { id: "steer-1", text: "in this turn", origin: "user" });

    expect(rows().map(textOf)).toEqual(["Compacting the context\u2026", "in this turn"]);
  });

  // The server lists a steer kiro-cli holds on the run order too; it is one message, drawn as a steer.
  it("draws a steer kiro-cli holds once, as a steer, never also as a follow-up", () => {
    withRun([
      rowEntry(
        "m-1",
        { after: "turns", turns: 1, this: true },
        { state: "in_kas", want: "either", row: { id: "m-1", text: "use tabs" } },
      ),
    ]);
    recordSteerQueued("chat-1", { id: "steer-m-1", text: "use tabs", origin: "user" });

    expect(rows().map(textOf)).toEqual(["use tabs"]);
    expect(labelOf(firstRow())).toBe("Sent");
  });

  // kiro-cli takes one steer at a time, so a second quick steer waits for the first's answer: it is
  // already the running turn's, drawn as a steer still sending, never as a follow-up with an Edit.
  it("draws a steer waiting behind the one being sent as sending, and keeps its row when its frame lands", () => {
    const thisTurn: RunWait = { after: "turns", turns: 1, this: true };
    withRun([
      rowEntry("m-1", thisTurn, {
        state: "offered",
        want: "either",
        row: { id: "m-1", text: "first" },
      }),
      rowEntry("m-2", thisTurn, {
        want: "either",
        steer_in_flight: true,
        row: { id: "m-2", text: "second" },
      }),
    ]);
    recordSteerQueued("chat-1", { id: "steer-m-1", text: "first", origin: "user" });

    expect(rows().map(textOf)).toEqual(["first", "second"]);
    const [first, second] = [rowAt(0), rowAt(1)];
    expect(second.dataset["state"]).toBe("sending");
    expect(labelOf(second)).toBe("Sending");
    expect(actions(second)).toEqual([]);

    recordSteerQueued("chat-1", { id: "steer-m-2", text: "second", origin: "user" });

    expectSameNodes(rows(), [first, second]);
    expect(labelOf(second)).toBe("Sent");
  });

  it("draws a steer waiting for a prompt under the row that carries it, with that row's wait", () => {
    withRun([
      rowEntry(
        "m-q1",
        { after: "turns", turns: 1, this: true },
        { row: { id: "m-q1", text: "first" }, carries_unread: true, send_now: "stop" },
      ),
    ]);
    recordSteerQueued("chat-1", {
      id: "steer-1",
      text: "a",
      origin: "user",
      state: "unsent",
      awaitsPrompt: true,
    });

    expect(rows().map(textOf)).toEqual(["first", "a"]);
    expect(rows().map(labelOf)).toEqual(["After this turn", "Unread \u00b7 after this turn"]);
  });

  // A screen reader hears what a sighted reader's tooltip says the arrow does.
  it("names the send-now arrow by its tooltip, and renames it when the wait changes", () => {
    withRun(
      behindTurn(three).map((e) => ({ ...e, send_now: "now" as const })),
      { send: "queue" },
      false,
    );
    const arrow = (): HTMLElement => rowAt(1).querySelector<HTMLElement>(".steer-actions button")!;
    expect(arrow().getAttribute("aria-label")).toBe(arrow().dataset["tooltip"]);
    expect(arrow().getAttribute("aria-label")).toBe("Send this follow-up next");

    withRun(behindTurn(three));

    expect(textOf(rowAt(1))).toBe("second");
    expect(arrow().getAttribute("aria-label")).toBe(arrow().dataset["tooltip"]);
    expect(arrow().getAttribute("aria-label")).toBe("Stop the turn and send this follow-up next");
  });

  it("draws a queued follow-up below the waiting steers", () => {
    withRun(behindTurn([{ id: "m-q1", text: "then add tests" }]));
    recordSteerQueued("chat-1", { id: "steer-1", text: "use tabs", origin: "user" });

    expect(rows().map(textOf)).toEqual(["use tabs", "then add tests"]);
    expect(labelOf(rows()[1] as HTMLElement)).toBe("After this turn");
  });

  it("shows a labelled follow-up's label, keeping its text in the tooltip", () => {
    withRun(behindTurn([{ id: "m-q1", text: "the whole findings", label: "Merging findings" }]));

    expect(textOf(firstRow())).toBe("Merging findings");
    expect(firstRow().dataset["tooltip"]).toBe("the whole findings");
  });

  it("repaints a follow-up whose label alone changed under the same id", () => {
    withRun(behindTurn([{ id: "m-q1", text: "the whole findings", label: "Merging findings" }]));
    const before = firstRow();
    withRun(behindTurn([{ id: "m-q1", text: "the whole findings", label: "Merged findings" }]));

    expect(firstRow()).toBe(before);
    expect(textOf(firstRow())).toBe("Merged findings");
    expect(firstRow().getAttribute("aria-label")).toBe("After this turn: Merged findings");
  });

  it("says what discarding loses: a user row was never sent, a carried row will not be sent again", () => {
    withRun(
      behindTurn([
        { id: "m-u", text: "follow-up" },
        { id: "m-c", text: "unread one", resends: ["steer-1"] },
      ]),
    );
    const hint = (row: HTMLElement): string =>
      row.querySelector(".steer-act-danger")?.getAttribute("data-tooltip") ?? "";

    expect(hint(rows()[0] as HTMLElement)).toContain("It has not been sent");
    expect(hint(rows()[1] as HTMLElement)).toContain("It will not be sent again");
  });

  it("discards one follow-up by its own id, leaving the steer buffer alone", async () => {
    withRun(behindTurn(three.slice(0, 2)));
    clickAction(rows()[1] as HTMLElement, "Discard");

    await vi.waitFor(() => {
      expect(unqueueDispatch).toHaveBeenCalledWith({ chatID: "chat-1", messageID: "m-q2" });
    });
    expect(clearDispatch).not.toHaveBeenCalled();
    expect(confirmMock).not.toHaveBeenCalled();
  });

  // SEND NOW. The server offers the arrow (`send_now`) and moves the row; a stop names the turn the arrow
  // was drawn against, so a press that crosses that turn's end stops nothing else.
  it("offers a follow-up the server's send-now arrow, first", () => {
    withRun(behindTurn(three));
    recordSteerQueued("chat-1", { id: "steer-1", text: "use tabs", origin: "user" });

    expect(actions(rowAt(1))).toEqual([
      "Stop the turn and send this follow-up next",
      "Edit this follow-up",
      "Discard this follow-up",
    ]);
    const svg = (row: HTMLElement, label: string): string =>
      actionButton(row, label).querySelector("svg")?.outerHTML ?? "";
    expect(svg(rowAt(1), "Stop the turn")).not.toBe("");
    expect(svg(rowAt(1), "Stop the turn")).toBe(svg(rowAt(0), "Send this message now"));
  });

  it("stops the turn the arrow was drawn against and sends the pressed follow-up first", async () => {
    withRun(behindTurn(three));
    clickAction(rowAt(2), "Stop the turn");

    await vi.waitFor(() => {
      expect(sendQueuedNowDispatch).toHaveBeenCalledWith({
        chatID: "chat-1",
        messageID: "m-q3",
        stop: "t1",
      });
    });
    expect(cancelDispatch).not.toHaveBeenCalled();
    expect(unqueueDispatch).not.toHaveBeenCalled();
    expect(setComposerValueMock).not.toHaveBeenCalled();
  });

  it("takes back the stop announcement when the server stopped nothing", async () => {
    sendQueuedNowDispatch.mockReturnValueOnce({
      outcome: Promise.resolve<RemoveOutcome>({ status: "success", value: true }),
    });
    withRun(behindTurn(three));
    clickAction(rowAt(2), "Stop the turn");

    await vi.waitFor(() => {
      expect(mocks.announceMock).toHaveBeenLastCalledWith(
        "The turn keeps running: the message already left the queue",
      );
    });
  });

  it("moves a follow-up up with no stop where nothing runs to stop", async () => {
    withRun(
      [
        rowEntry("m-q1", { after: "next" }, { row: { id: "m-q1", text: "first" } }),
        rowEntry(
          "m-q2",
          { after: "turns", turns: 1 },
          { row: { id: "m-q2", text: "second" }, send_now: "now" },
        ),
      ],
      { send: "queue" },
      false,
    );

    expect(actions(firstRow())).toEqual(["Edit this follow-up", "Discard this follow-up"]);
    clickAction(rowAt(1), "Send this follow-up next");

    await vi.waitFor(() => {
      expect(sendQueuedNowDispatch).toHaveBeenCalledWith({
        chatID: "chat-1",
        messageID: "m-q2",
        stop: "",
      });
    });
    expect(cancelDispatch).not.toHaveBeenCalled();
  });

  it("reports a refused send-now in the server's words", async () => {
    withRun(behindTurn([{ id: "m-q1", text: "first" }]));
    sendQueuedNowDispatch.mockReturnValue({
      outcome: Promise.resolve({
        status: "error",
        error: { status: 409, message: "this follow-up was queued before the server restarted" },
      }),
    });
    clickAction(firstRow(), "Stop the turn");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith(
        "this follow-up was queued before the server restarted",
      );
    });
  });

  it("stops the running turn a steer's send-now names, leading with that steer", async () => {
    withRun([]);
    recordSteerQueued("chat-1", { id: "steer-1", text: "use tabs", origin: "user" });
    clickAction(firstRow(), "Send this message now");

    await vi.waitFor(() => {
      expect(cancelDispatch).toHaveBeenCalledWith({
        chatID: "chat-1",
        lead: "steer-1",
        target: "t1",
      });
    });
  });

  it("offers a steer no send-now while nothing runs that it could stop", () => {
    withRun([], { send: "queue" }, false);
    recordSteerQueued("chat-1", { id: "steer-1", text: "use tabs", origin: "user" });

    expect(actions(firstRow())).not.toContain("Send this message now");
  });

  it("fills the composer with the follow-up and its attachments before the removal is sent", () => {
    withRun(
      behindTurn([
        { id: "m-q1", text: "look at this", attachments: [{ path: "src/a.ts", name: "a.ts" }] },
      ]),
    );
    unqueueDispatch.mockImplementation(() => ({
      outcome: new Promise<{ status: string }>(() => undefined),
    }));
    clickAction(firstRow(), "Edit");

    expect(setComposerValueMock).toHaveBeenCalledWith("look at this");
    expect(addAttachmentMock).toHaveBeenCalledWith("chat-1", "src/a.ts");
    expect(unqueueDispatch).toHaveBeenCalledWith({ chatID: "chat-1", messageID: "m-q1" });
  });

  it("keeps the follow-up in the composer when the removal's reply is lost", async () => {
    withRun(
      behindTurn([
        { id: "m-q1", text: "look at this", attachments: [{ path: "src/a.ts", name: "a.ts" }] },
      ]),
    );
    unqueueDispatch.mockReturnValue({
      outcome: Promise.resolve({ status: "error", error: { message: "network" } }),
    });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("Couldn't confirm the follow-up was taken back");
    });
    expect(setComposerValueMock).toHaveBeenCalledWith("look at this");
    expect(restoreRefusedEditMock).not.toHaveBeenCalled();
    expect(removeAttachmentMock).not.toHaveBeenCalled();
  });

  it("keeps the follow-up in the composer when a proxy answers 502", async () => {
    withRun(behindTurn([{ id: "m-q1", text: "look at this" }]));
    unqueueDispatch.mockReturnValue({
      outcome: Promise.resolve({
        status: "error",
        error: { status: 502, message: "Bad gateway", mayHaveRun: true },
      }),
    });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(errorToastMock).toHaveBeenCalledWith("Couldn't confirm the follow-up was taken back");
    });
    expect(restoreRefusedEditMock).not.toHaveBeenCalled();
  });

  it.each([400, 404, 409])(
    "puts the replaced draft back and drops the staged files on a %i refusal",
    async (status) => {
      withRun(
        behindTurn([
          { id: "m-q1", text: "look at this", attachments: [{ path: "src/a.ts", name: "a.ts" }] },
        ]),
      );
      composerDraftMock.mockReturnValue("half a sentence");
      unqueueDispatch.mockReturnValue({
        outcome: Promise.resolve({
          status: "error",
          error: { status, message: "already sending" },
        }),
      });
      clickAction(firstRow(), "Edit");

      await vi.waitFor(() => {
        expect(restoreRefusedEditMock).toHaveBeenCalledWith(
          "chat-1",
          "look at this",
          "half a sentence",
        );
      });
      expect(removeAttachmentMock).toHaveBeenCalledWith("chat-1", "src/a.ts");
      expect(errorToastMock).toHaveBeenCalledWith("already sending");
    },
  );

  it("leaves a file the composer already held when a refusal undoes the Edit", async () => {
    withRun(
      behindTurn([
        { id: "m-q1", text: "look at this", attachments: [{ path: "src/a.ts", name: "a.ts" }] },
      ]),
    );
    addAttachmentMock.mockReturnValueOnce(false);
    unqueueDispatch.mockReturnValue({
      outcome: Promise.resolve({ status: "error", error: { status: 409, message: "sending" } }),
    });
    clickAction(firstRow(), "Edit");

    await vi.waitFor(() => {
      expect(restoreRefusedEditMock).toHaveBeenCalled();
    });
    expect(removeAttachmentMock).not.toHaveBeenCalled();
  });
});

// THE ROW SURVIVES ITS OWN CONFIRMATION, measured against real layout under the shipped stylesheet,
// because the defect was invisible to every assertion about what a row SAYS.
describe("the row across its own confirmation", () => {
  let styleEl: HTMLStyleElement;
  let host: HTMLElement;

  beforeAll(() => {
    styleEl = mountAppCSS();
    host = document.createElement("div");
    host.style.inlineSize = "600px";
    document.body.appendChild(host);
    const stack = document.getElementById("steer-stack");
    if (stack === null) {
      throw new Error("no #steer-stack");
    }
    host.appendChild(stack);
  });

  beforeEach(() => {
    seq = 0;
    setSessions([makeSession("chat-1")]);
    setActive("chat-1");
  });

  afterAll(() => {
    styleEl.remove();
    // The tier cases below write this, and it changes `--hit-floor` and every control height for
    // the whole document, so it must not reach the clamp block.
    delete document.documentElement.dataset["pointer"];
    // Back to the body rather than removed with the host: the module renders into this element for
    // the rest of the file, and the clamp block below looks it up by id.
    const stack = document.getElementById("steer-stack");
    if (stack !== null) {
      document.body.appendChild(stack);
    }
    host.remove();
  });

  /** Two frames span one full layout-and-resize delivery. */
  async function settles(): Promise<void> {
    await new Promise<void>((resolve) => {
      requestAnimationFrame(() => {
        requestAnimationFrame(() => {
          resolve();
        });
      });
    });
  }

  /** The row's own ENTRY transitions, which are the two `@starting-style` declares. Filtered
   *  rather than the whole list, because a confirmation deliberately animates the row's ink — so
   *  "nothing is running" would forbid the settle as well as the re-entry, and `border-color`
   *  alone reports one per side. */
  function entryAnimations(row: HTMLElement): Animation[] {
    return row
      .getAnimations()
      .filter((a) =>
        ["opacity", "transform"].includes((a as CSSTransition).transitionProperty ?? ""),
      );
  }

  /** The entry transition `@starting-style` starts, once it is running. */
  async function entering(row: HTMLElement): Promise<Animation[]> {
    await vi.waitFor(() => {
      expect(entryAnimations(row).length, "the row fades in on its first paint").toBeGreaterThan(0);
    });
    return entryAnimations(row);
  }

  // The premise, asserted rather than assumed: without an entry transition on the row there is
  // nothing for a rebuild to replay, and the two cases below would pass over a stylesheet that had
  // lost it.
  it("enters through a starting style, so a replacement would re-animate", async () => {
    expect(ruleBody(loadCSS("26-dock.css"), ".steer-row")).toContain("@starting-style");

    recordSending("chat-1", "m-1", "use tabs instead");
    const anims = await entering(firstRow());
    expect(anims.map((a) => (a as CSSTransition).transitionProperty).sort()).toEqual([
      "opacity",
      "transform",
    ]);
  });

  it("updates the same element rather than replacing it on the confirmation", () => {
    recordSending("chat-1", "m-1", "use tabs instead");
    const sending = firstRow();
    expect(sending.dataset["state"]).toBe("sending");

    recordSteerQueued("chat-1", { id: "steer-m-1", text: "use tabs instead", origin: "user" });

    expect(firstRow(), "the node is updated in place, not rebuilt").toBe(sending);
    expect(sending.dataset["state"]).toBe("sent");
    expect(actions(sending)).toEqual(PER_ROW("use tabs instead"));
  });

  it("does not fade a second time when the confirmation lands", async () => {
    recordSending("chat-1", "m-1", "use tabs instead");
    const row = firstRow();
    await Promise.all((await entering(row)).map((a) => a.finished));

    recordSteerQueued("chat-1", { id: "steer-m-1", text: "use tabs instead", origin: "user" });

    expect(entryAnimations(row), "no second fade over a row already on screen").toEqual([]);
    expect(getComputedStyle(row).opacity, "and it stays fully painted").toBe("1");
  });

  it("leaves an established row alone when a second message arrives", async () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: "first", origin: "user" });
    const first = firstRow();
    await Promise.all((await entering(first)).map((a) => a.finished));

    recordSending("chat-1", "m-2", "second");

    expect(rows()).toHaveLength(2);
    expect(rows()[0], "the established row is the same node").toBe(first);
    expect(entryAnimations(first), "and it does not re-enter").toEqual([]);
  });

  // THE ROW MUST NOT CHANGE HEIGHT WHEN IT CONFIRMS, and this is measured at both pointer tiers
  // because the size of the jump was the hit-target floor: the controls arrive with the
  // confirmation and each is floored to `--hit-floor`, so
  for (const tier of ["fine", "coarse"] as const) {
    it(`keeps its height across the confirmation on a ${tier} pointer`, async () => {
      document.documentElement.dataset["pointer"] = tier;
      recordSending("chat-1", "m-1", "use tabs instead");
      const row = firstRow();
      await settles();
      const before = row.getBoundingClientRect().height;
      // The floor is what makes the two tiers different measurements rather than one measurement
      // run twice, so the premise is asserted.
      expect(
        getComputedStyle(document.documentElement).getPropertyValue("--hit-floor").trim(),
        "the tier is in force",
      ).toBe(tier === "fine" ? "1.5rem" : "2.75rem");

      recordSteerQueued("chat-1", { id: "steer-m-1", text: "use tabs instead", origin: "user" });
      await settles();

      expect(actions(row), "the controls did arrive").toHaveLength(4);
      expect(
        row.getBoundingClientRect().height,
        "and the row did not grow under the reader",
      ).toBeCloseTo(before, 2);
    });
  }
});

// The clamp is CSS-only and has no opener, so what real layout answers here is whether the row is
// clipped to four lines with no control to open it. The stack element is the module's own (captured
// at init), so these cases re-parent it into a narrow host rather than building a second one.
describe("the row's clamp", () => {
  let styleEl: HTMLStyleElement;
  let host: HTMLElement;

  beforeAll(() => {
    styleEl = mountAppCSS();
    host = document.createElement("div");
    host.style.inlineSize = "320px";
    document.body.appendChild(host);
    const stack = document.getElementById("steer-stack");
    if (stack === null) {
      throw new Error("no #steer-stack");
    }
    host.appendChild(stack);
  });

  beforeEach(() => {
    // Same one-line reset as the suite above: a fresh session has no steers, so the render empties
    // the stack. Repeated rather than hoisted because these cases are a sibling describe with their
    // own layout host.
    seq = 0;
    setSessions([makeSession("chat-1")]);
    setActive("chat-1");
  });

  afterAll(() => {
    styleEl.remove();
    host.remove();
  });

  function textEl(row: HTMLElement): HTMLElement {
    const t = row.querySelector<HTMLElement>(".steer-text");
    if (t === null) {
      throw new Error("no .steer-text");
    }
    return t;
  }

  const LONG = "rebase onto main and re-run the census against both bundles first ".repeat(6);

  it("clamps a long message to four lines with the whole text still in the DOM", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: LONG, origin: "user" });
    const row = firstRow();
    expect(textEl(row).textContent).toContain("bundles first");
    expect(textEl(row).scrollHeight).toBeGreaterThan(textEl(row).clientHeight);
    // The count is a stylesheet fact now, with no TypeScript constant to pair it against, so this
    // is where four is pinned.
    expect(
      getComputedStyle(textEl(row)).getPropertyValue("-webkit-line-clamp").trim(),
      "clipped to four lines",
    ).toBe("4");
  });

  // Fails if the opener comes back under any class name: a reader who wants the whole message
  // clicks Edit.
  it("offers no control to expand a clamped message", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: LONG, origin: "user" });
    const row = firstRow();
    expect(row.querySelector(".steer-more")).toBeNull();
    for (const btn of row.querySelectorAll("button")) {
      expect(btn.classList.contains("steer-act"), "every control is an action").toBe(true);
    }
  });

  // The two channels differ by one trim: `data-tooltip` carries the raw text and the accessible
  // name runs it through `oneLine`.
  it("keeps the whole message reachable in the tooltip and the accessible name", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: LONG, origin: "user" });
    const row = firstRow();
    expect(row.dataset["tooltip"]).toBe(LONG);
    expect(row.getAttribute("aria-label")).toBe(`Sent, waiting for the agent: ${LONG.trim()}`);
  });

  // The row is a grid whose middle track is `minmax(0, 1fr)`, and that is what keeps the actions on
  // the row: an `auto` middle track sizes to the text and pushes them off.
  it("keeps every control on the row at the clamped height", () => {
    recordSteerQueued("chat-1", { id: "steer-1", text: LONG, origin: "user" });
    const row = firstRow();
    expect(actions(row).length, "one unread message, so every per-row control is offered").toBe(4);

    const textBox = textEl(row).getBoundingClientRect();
    for (const btn of row.querySelectorAll<HTMLElement>(".steer-act")) {
      const box = btn.getBoundingClientRect();
      expect(box.x, "still in the actions column, right of the message").toBeGreaterThan(textBox.x);
      expect(box.right, "and still inside the row").toBeLessThanOrEqual(
        row.getBoundingClientRect().right + 1,
      );
    }
  });

  // The oracle is the turn header's band (`turn-header.test.ts`): one line, its source then the passage.
  it("draws a quoted passage as a sent prompt's one-line band above the rest, within the four lines", () => {
    const text = `${appendQuote("", quoteSelection(`${"word ".repeat(60)}end`, "From Kiro's reply"))}${LONG}`;
    recordSteerQueued("chat-1", { id: "steer-1", text, origin: "user" });
    const row = firstRow();
    const band = textEl(row).querySelector<HTMLElement>(":scope > blockquote.turn-req-quote");
    expect(band?.querySelector(".turn-req-quote-from")?.textContent).toBe("From Kiro's reply:");
    expect(textEl(row).textContent).not.toContain(">");
    expect(textEl(row).textContent).not.toContain(QUOTE_ATTRIBUTION);
    const bandLine = parseFloat(getComputedStyle(band!).lineHeight);
    expect(band!.getBoundingClientRect().height).toBeCloseTo(bandLine, 0);
    const textLine = parseFloat(getComputedStyle(textEl(row)).lineHeight);
    expect(textEl(row).clientHeight).toBeCloseTo(bandLine + 3 * textLine, 0);
    expect(textEl(row).scrollHeight).toBeGreaterThan(textEl(row).clientHeight);
    // Firefox draws no ellipsis on a band that clips itself inside the clamp, which Chromium cannot show: the band
    // clips nothing, and its line clips and ellipsizes.
    const line = band!.querySelector<HTMLElement>(":scope > .turn-req-quote-line")!;
    expect(getComputedStyle(band!).overflow).toBe("visible");
    expect(getComputedStyle(line).textOverflow).toBe("ellipsis");
    expect(line.scrollWidth).toBeGreaterThan(line.clientWidth);
    const read = `From Kiro's reply: ${"word ".repeat(60)}end\n\n${LONG.trim()}`;
    expect(row.dataset["tooltip"]).toBe(read);
    expect(row.getAttribute("aria-label")).toBe(
      `Sent, waiting for the agent: ${read.replace(/\s+/g, " ")}`,
    );
    expect(actions(row)).toContain('Delete "From Kiro\'s reply: word word word word …"');
  });

  // Each band is one of the four lines, wherever it sits.
  it.each([
    {
      name: "a quote, a line, a quote, then a long rest",
      quotes: 2,
      between: "remind me",
      bands: 2,
    },
    { name: "six quotes back to back, then a long rest", quotes: 6, between: "", bands: 4 },
  ])("holds $name to four lines, each band one line", ({ quotes, between, bands: shownBands }) => {
    const quote = quoteSelection(`${"word ".repeat(60)}end`, "From Kiro's reply");
    let text = "";
    for (let i = 0; i < quotes; i++) {
      text = appendQuote(i === 0 ? "" : `${text}${between}`, quote);
    }
    text += LONG;
    recordSteerQueued("chat-1", { id: "steer-1", text, origin: "user" });
    const row = firstRow();
    const bands = [
      ...textEl(row).querySelectorAll<HTMLElement>(":scope > blockquote.turn-req-quote"),
    ];
    expect(bands).toHaveLength(quotes);
    expect(textEl(row).textContent).not.toContain(">");
    const bandLine = parseFloat(getComputedStyle(bands[0]!).lineHeight);
    for (const band of bands.slice(0, shownBands)) {
      expect(band.getBoundingClientRect().height).toBeCloseTo(bandLine, 0);
    }
    const textLine = parseFloat(getComputedStyle(textEl(row)).lineHeight);
    expect(textEl(row).clientHeight).toBeCloseTo(
      shownBands * bandLine + (4 - shownBands) * textLine,
      0,
    );
    expect(textEl(row).scrollHeight).toBeGreaterThan(textEl(row).clientHeight);
  });

  // The aside ink resolves to the band's own secondary ink in both themes, so it is set apart here
  // to see which rule paints the band.
  const quoted = `${appendQuote("", quoteSelection("quoted", "From Kiro's reply"))}reply`;
  const subordinate: [string, () => void][] = [
    ["sending", () => recordSending("chat-1", "m-1", quoted)],
    [
      "delivering",
      () =>
        recordSteerQueued("chat-1", {
          id: "steer-1",
          text: quoted,
          origin: "user",
          state: "delivering",
        }),
    ],
  ];
  for (const [state, record] of subordinate) {
    it(`dims a ${state} row's quote band to the ink of its text`, () => {
      const root = document.documentElement;
      root.style.setProperty("--c-text-aside", "rgb(1, 2, 3)");
      try {
        record();
        const row = firstRow();
        expect(row.dataset["state"]).toBe(state);
        const band = textEl(row).querySelector<HTMLElement>(":scope > blockquote.turn-req-quote")!;
        expect(getComputedStyle(textEl(row)).color).toBe("rgb(1, 2, 3)");
        expect(getComputedStyle(band).color).toBe("rgb(1, 2, 3)");
      } finally {
        root.style.removeProperty("--c-text-aside");
      }
    });
  }
});

// The run tab mounts the same stack over a step's rows, with the chat's Edit and Delete and no
// Send now: nothing stops a step's turn for a reader.
describe("a stack over a run step's rows", () => {
  it("offers Edit and Delete and no Send now, and hands each to its source", () => {
    const steers = signal<PendingSteer[]>([
      { id: "steer-s1", text: "check the tests", origin: "user" },
    ]);
    const edit = vi.fn((_steer: PendingSteer) => Promise.resolve());
    const remove = vi.fn((_id: string) => Promise.resolve());
    const src: SteerStackSource = {
      read: () => ({ id: "wf_1|root/review", steers: steers.value, queued: [] }),
      edit,
      editByClear: () => Promise.resolve(),
      remove,
      discard: () => Promise.resolve(),
      waitingFor: "the step",
    };
    const stack = document.createElement("ul");
    stack.className = "steer-stack hidden";
    document.body.appendChild(stack);
    mountSteerStack(stack, src);
    const row = stack.querySelector<HTMLElement>(".steer-row")!;
    expect(actions(row)).toEqual(["Edit this message", 'Delete "check the tests"']);
    clickAction(row, "Edit");
    expect(edit).toHaveBeenCalledWith({ id: "steer-s1", text: "check the tests", origin: "user" });
    clickAction(row, "Delete");
    expect(remove).toHaveBeenCalledWith("steer-s1");
    expect(cancelDispatch).not.toHaveBeenCalled();
    steers.value = [];
    expect(stack.classList.contains("hidden")).toBe(true);
    stack.remove();
  });

  it("draws a quoted message to the step as the chat's stack does", () => {
    const text = `${appendQuote("", quoteSelection("quoted", "From Kiro's reply"))}reply`;
    const src: SteerStackSource = {
      read: () => ({
        id: "wf_1|root/review",
        steers: [{ id: "steer-s1", text, origin: "user" }],
        queued: [],
      }),
      edit: () => Promise.resolve(),
      editByClear: () => Promise.resolve(),
      remove: () => Promise.resolve(),
      discard: () => Promise.resolve(),
      waitingFor: "the step",
    };
    const stack = document.createElement("ul");
    stack.className = "steer-stack hidden";
    document.body.appendChild(stack);
    mountSteerStack(stack, src);
    const row = stack.querySelector<HTMLElement>(".steer-row")!;
    expect(row.querySelector(".steer-text > blockquote.turn-req-quote")?.textContent).toBe(
      "From Kiro's reply: quoted",
    );
    expect(textOf(row)).toBe("From Kiro's reply: quotedreply");
    stack.remove();
  });
});
