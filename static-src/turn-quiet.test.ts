// A running turn that has shown nothing new past the silence threshold says so in its notice slot, through the real
// paint and the real frame handlers: the line appears with no frame arriving, leaves on the next frame of the chat's
// own turn, and stays off while another surface speaks for the turn.
import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import type { TurnState } from "./types.js";
import type { Entry, RunEntryState } from "./wire/types.gen.js";
import { makeSession } from "./__test-helpers__/model.js";
import type * as Scroll from "./scroll.js";
import type * as ApiClient from "./api-client.js";

for (const id of [
  "messages",
  "messages-wrap",
  "messages-wrap-outer",
  "chat-view",
  "scroll-bottom",
  "banner-stack",
]) {
  if (document.getElementById(id) === null) {
    const d = document.createElement("div");
    d.id = id;
    document.body.appendChild(d);
  }
}

vi.mock("./scroll.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Scroll>()),
  ...(await import("./__test-helpers__/scroll-mock.js")).scrollMock,
}));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGet: vi.fn(() => Promise.resolve(null)),
}));

const { mountChatView, activeTranscriptView } = await import("./messages.js");
const { setSessions, setActive, setPainted, bumpMessages } = await import("./store.js");
const { clearSilence, turnSilenceMsFor } = await import("./silence.js");
const { pushDecision, dropDecisions } = await import("./decision-dock.js");
const { dispatch } = await import("./bus.js");
const { toolCallSigs } = await import("./store-signals.js");
await import("./handlers/entries.js");
await import("./handlers/turn.js");

mountChatView();

const TURN = "t1";
const PAST_THRESHOLD_MS = 2 * 60_000 + 5_000;

function entry(
  seq: number,
  kind: Entry["kind"],
  payload: unknown,
  id = `${TURN}-e${String(seq)}`,
): Entry {
  return { id, turn: TURN, lane: "", kind, seq, ts: seq + 1, payload } as Entry;
}

interface Setup {
  head?: RunEntryState;
  compacting?: boolean;
  body?: Entry[];
}

/** A chat whose one turn has no `turn_close`, painted; resolves with its card. */
async function paintRunning(chatID: string, setup: Setup = {}): Promise<HTMLElement> {
  const entries = [
    entry(0, "turn_open", { prompt: { id: `${TURN}-p`, text: "go" }, source: "prompt", n: 1 }),
    entry(1, "text", { text: "Looking into it" }),
    ...(setup.body ?? []),
  ];
  const turns = new Map<string, TurnState>([[TURN, { entries, openEntries: new Map() }]]);
  setSessions([
    {
      ...makeSession({ id: chatID, name: chatID }),
      turns,
      turn_order: [TURN],
      turn_count: 1,
      compacting: setup.compacting ?? false,
      run: {
        send: "prompt",
        entries: [
          {
            id: "r1",
            kind: "turn",
            state: setup.head ?? "running",
            origin: "prompt",
            turn: TURN,
            wait: { after: "next" },
          },
        ],
        next_wait: { after: "next" },
        unread_wait: { after: "next" },
        version: 1,
      },
    },
  ]);
  setActive(chatID);
  setPainted(chatID);
  bumpMessages(chatID, "load");
  // `performance`, since `Date` is faked.
  const deadline = performance.now() + 2_000;
  for (;;) {
    const card = activeTranscriptView()?.querySelector<HTMLElement>(":scope > .turn");
    if (card != null) {
      return card;
    }
    if (performance.now() > deadline) {
      throw new Error("timed out waiting for the card");
    }
    await new Promise((r) => setTimeout(r, 8));
  }
}

const notice = (card: HTMLElement): HTMLElement | null =>
  card.querySelector<HTMLElement>(":scope > .turn-notice");

function send(type: "entry_delta" | "turn_closed", chatID: string, payload: unknown): void {
  dispatch({ type, chat_id: chatID, payload });
}

beforeEach(() => {
  clearSilence();
  // Only the clock and the ticker: the paint's own timers and frames stay real.
  vi.useFakeTimers({ toFake: ["setInterval", "clearInterval", "Date"] });
});

afterEach(() => {
  clearSilence();
  vi.useRealTimers();
});

describe("a quiet running turn", () => {
  it("shows No output for 2 minutes in its notice slot once past the threshold, with no frame arriving", async () => {
    const card = await paintRunning("c-quiet");
    vi.advanceTimersByTime(60_000);
    expect(notice(card)).toBeNull();

    vi.advanceTimersByTime(PAST_THRESHOLD_MS - 60_000);
    const n = notice(card);
    expect(n?.textContent).toBe("No output for 2 minutes");
    expect(n?.hasAttribute("data-quiet")).toBe(true);
    expect(n?.hasAttribute("data-vk-chrome")).toBe(true);
    expect(n?.dataset["findUnit"]).toBeUndefined();
    expect(n?.getAttribute("role")).toBe("status");
    // The count changes every minute; only it sits outside the live region.
    expect(n?.querySelector(".turn-quiet-count")?.getAttribute("aria-live")).toBe("off");

    vi.advanceTimersByTime(60_000);
    expect(notice(card)).toBe(n);
    expect(n?.textContent).toBe("No output for 3 minutes");
  });

  it("the next entry_delta removes the line", async () => {
    const card = await paintRunning("c-delta");
    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    expect(notice(card)).not.toBeNull();

    send("entry_delta", "c-delta", {
      turn: TURN,
      entry_id: `${TURN}-e9`,
      lane: "",
      n: 1,
      delta: "x",
    });
    expect(notice(card)).toBeNull();
  });

  it("a run step's frames do not stamp the chat, so its own turn's line stays", async () => {
    const card = await paintRunning("c-run-frame");
    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    send("entry_delta", "c-run-frame", {
      turn: "step-turn",
      entry_id: "step-e1",
      lane: "",
      n: 1,
      delta: "x",
      workflow_id: "wf-1",
    });
    expect(notice(card)?.textContent).toBe("No output for 2 minutes");
  });

  it("a reloaded running turn counts from the card's build", async () => {
    // The store load holds the turn, but this view applied no frame for it.
    expect(turnSilenceMsFor("c-reload")).toBeUndefined();
    const card = await paintRunning("c-reload");
    expect(turnSilenceMsFor("c-reload")).toBe(0);

    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    expect(notice(card)?.textContent).toBe("No output for 2 minutes");
  });

  it("a settled turn's failure text replaces the quiet line, and the close forgets the clock", async () => {
    const card = await paintRunning("c-close");
    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    expect(notice(card)?.hasAttribute("data-quiet")).toBe(true);

    send("turn_closed", "c-close", {
      entry: entry(2, "turn_close", {
        elapsed_ms: 4000,
        outcome: "failed",
        failure_reason: "The model is unavailable.",
      }),
    });
    const n = notice(card);
    expect(n?.textContent).toBe("The model is unavailable.");
    expect(n?.hasAttribute("data-quiet")).toBe(false);
    expect(n?.hasAttribute("data-vk-chrome")).toBe(false);
    expect(turnSilenceMsFor("c-close")).toBeUndefined();
  });
});

describe("no line while another surface speaks for the turn", () => {
  it("while a tool call is in flight, whose own card states its silence", async () => {
    const card = await paintRunning("c-tool", {
      body: [
        entry(
          2,
          "tool_call",
          { id: "tc-1", title: "Run Command", kind: "execute", status: "in_progress" },
          "tc-1",
        ),
      ],
    });
    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    expect(notice(card)).toBeNull();
  });

  it("but once that call has settled, the turn's own quiet speaks", async () => {
    const card = await paintRunning("c-tool-done", {
      body: [
        entry(
          2,
          "tool_call",
          { id: "tc-1", title: "Run Command", kind: "execute", status: "in_progress" },
          "tc-1",
        ),
        entry(3, "tool_result", { status: "completed" }, "tc-1:result"),
      ],
    });
    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    expect(notice(card)?.textContent).toBe("No output for 2 minutes");
  });

  it("and for a settled call whose card the window has not mounted, read off its tool_result", async () => {
    const card = await paintRunning("c-tool-unmounted", {
      body: [
        entry(
          2,
          "tool_call",
          { id: "tc-1", title: "Run Command", kind: "execute", status: "in_progress" },
          "tc-1",
        ),
        entry(3, "tool_result", { status: "completed" }, "tc-1:result"),
      ],
    });
    // No card, so no signal: only the call as created, still `in_progress`, and its result.
    toolCallSigs.clearAll();
    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    expect(notice(card)?.textContent).toBe("No output for 2 minutes");
  });

  it("while a decision waits on the reader, and again once it is answered", async () => {
    const card = await paintRunning("c-decision");
    pushDecision({
      kind: "user_input",
      chatID: "c-decision",
      runID: "",
      requestID: 7,
      payload: { question: "Which branch?", request_id: 7 },
      submit: () => Promise.resolve("answered"),
    } as Parameters<typeof pushDecision>[0]);
    try {
      vi.advanceTimersByTime(PAST_THRESHOLD_MS);
      expect(notice(card)).toBeNull();
    } finally {
      dropDecisions("c-decision");
    }
    expect(notice(card)?.textContent).toBe("No output for 2 minutes");
  });

  // A question a child run queued under this chat waits on the child, not on this turn, so the parent's quiet stays.
  it("not for a question a child run queued", async () => {
    const card = await paintRunning("c-child-question");
    pushDecision({
      kind: "user_input",
      chatID: "c-child-question",
      runID: "wf_child",
      requestID: 8,
      payload: { question: "Which branch?", request_id: 8 },
      submit: () => Promise.resolve("answered"),
    } as Parameters<typeof pushDecision>[0]);
    try {
      vi.advanceTimersByTime(PAST_THRESHOLD_MS);
      expect(notice(card)?.textContent).toBe("No output for 2 minutes");
    } finally {
      dropDecisions("c-child-question");
    }
  });

  it("while a compaction runs", async () => {
    const card = await paintRunning("c-compact", { compacting: true });
    vi.advanceTimersByTime(PAST_THRESHOLD_MS);
    expect(notice(card)).toBeNull();
  });

  for (const head of ["starting", "stopping"] as const) {
    it(`while the head entry is ${head}`, async () => {
      const card = await paintRunning(`c-${head}`, { head });
      vi.advanceTimersByTime(PAST_THRESHOLD_MS);
      expect(notice(card)).toBeNull();
    });
  }
});
