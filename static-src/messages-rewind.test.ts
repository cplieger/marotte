// A rewind hands the rewound prompt's text back to an empty composer. Every door (the footer button, `/rewind` and
// the composer chord through `rewindLatestTurn`, the refusal callout) runs the one flow driven here.
import { describe, it, expect, vi, beforeEach } from "vitest";
import { FRAME_BUDGET_MS } from "./__test-helpers__/frame-budget.js";
import type { TurnState } from "./types.js";
import type { Caller, Entry } from "./wire/types.gen.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import type * as Toast from "./toast.js";
import type * as StoreLoad from "./store-load.js";
import type * as RewindConfirm from "./rewind-confirm.js";

const mocks = vi.hoisted(() => ({
  confirm: vi.fn((_anchor: HTMLElement, _returnTo?: HTMLElement) => Promise.resolve(true)),
}));

vi.mock("./rewind-confirm.js", async (importOriginal) => ({
  ...(await importOriginal<typeof RewindConfirm>()),
  confirmRewind: mocks.confirm,
}));
vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("./__test-helpers__/toast-mock.js")).toastMock(),
}));
// The network seam: the rewind command goes out through `send`.
vi.mock("./transport.js", { spy: true });
vi.mock("./api-client.js", { spy: true });
vi.mock("./store-load.js", async (importOriginal) => ({
  ...(await importOriginal<typeof StoreLoad>()),
  loadMessages: vi.fn(() => Promise.resolve(true)),
  loadList: vi.fn(),
}));

const outer = document.createElement("div");
outer.id = "messages-wrap-outer";
const wrap = document.createElement("div");
wrap.id = "messages-wrap";
// Tall enough that the view mounts every card of a chat: a case reaches any turn's Rewind.
wrap.style.cssText = "height:4000px;overflow-y:auto;position:relative;";
const messagesEl = document.createElement("div");
messagesEl.id = "messages";
wrap.appendChild(messagesEl);
outer.appendChild(wrap);
document.body.appendChild(outer);
for (const [id, tag] of [
  ["chat-view", "div"],
  ["scroll-bottom", "button"],
  ["send-btn", "button"],
  ["prompt-input", "textarea"],
] as const) {
  const e = document.createElement(tag);
  e.id = id;
  if (id === "scroll-bottom") {
    e.appendChild(document.createElement("span"));
  }
  document.body.appendChild(e);
}

const transport = await import("./transport.js");
const { resetActionFramework } = await import("./actions/__test-helpers__/action-test-setup.js");
const store = await import("./store.js");
const { observeStamp } = await import("./subject-versions.js");
const messages = await import("./messages.js");
const { selectChat } = await import("./chat.js");
const { composerDraft, noteComposerText, seedComposerState } = await import("./composer-state.js");
const mockSend = vi.mocked(transport.send);

messages.mountChatView();

/** A prompt's marks that the reader did not type it: an API caller's or marotte's `caller`, a labelled send's
 *  `label`. A prompt with none carries the server's `typed` record, as one sent from the composer does. */
interface Machine {
  readonly caller?: Caller;
  readonly label?: string;
}

/** Prompt turn `n`; each `calls` element is one edit tool call and the paths it touched. */
function promptTurn(
  n: number,
  calls: readonly (readonly string[])[] = [],
  machine: Machine = {},
): Entry[] {
  const id = `t${String(n)}`;
  const at = (seq: number, kind: Entry["kind"], payload: unknown): Entry =>
    ({ id: `${id}-e${String(seq)}`, turn: id, kind, seq, ts: 1000, payload }) as Entry;
  const tools = calls.map((paths, i) =>
    at(2 + i, "tool_call", {
      id: `${id}-c${String(i)}`,
      title: "Edit",
      kind: "edit",
      status: "completed",
      ts: 1000,
      locations: paths.map((path) => ({ path })),
    }),
  );
  return [
    at(0, "turn_open", {
      prompt: {
        id: `${id}-p`,
        text: `prompt ${id}`,
        ...machine,
        ...(machine.caller === undefined && machine.label === undefined ? { typed: true } : {}),
      },
      source: "prompt",
      n,
    }),
    at(1, "text", { text: `reply ${id}` }),
    ...tools,
    at(2 + tools.length, "turn_close", { outcome: "completed" }),
  ];
}

let seq = 0;

async function until(pred: () => boolean, what: string): Promise<void> {
  const deadline = Date.now() + FRAME_BUDGET_MS;
  while (!pred()) {
    if (Date.now() > deadline) {
      throw new Error(`timed out after ${String(FRAME_BUDGET_MS)}ms waiting for ${what}`);
    }
    await new Promise((r) => setTimeout(r, 8));
  }
}

function cards(): HTMLElement[] {
  const root = messages.activeTranscriptView();
  return root === null ? [] : [...root.querySelectorAll<HTMLElement>(":scope > .turn")];
}

/** A settled chat of `count` prompt turns, active and painted, turn 2 making `calls` and turn `n` marked
 *  `machine[n]`; returns its id. */
async function paintChat(
  count: number,
  calls: readonly (readonly string[])[] = [],
  machine: Readonly<Record<number, Machine>> = {},
): Promise<string> {
  seq += 1;
  const id = `rw${String(seq)}`;
  const turns = new Map<string, TurnState>();
  const order: string[] = [];
  for (let n = 1; n <= count; n++) {
    const entries = promptTurn(n, n === 2 ? calls : [], machine[n]);
    turns.set(`t${String(n)}`, { entries, openEntries: new Map(), closeAt: entries.length - 1 });
    order.push(`t${String(n)}`);
  }
  observeStamp({ kind: "chat", ref: id, version: "1" });
  store.setSessions([
    {
      id,
      name: id,
      model: "",
      acp_session_id: "",
      current_mode_id: "",
      turns,
      turn_order: order,
      turn_count: order.length,
      has_more: false,
      residency: "loaded",
      working_label: "",
      usage: {
        context_pct: 0,
        context_size: 0,
        credits: 0,
        last_turn_ms: 0,
      },
    },
  ]);
  selectChat(id);
  store.setPainted(id);
  await until(() => cards().length === count, `${String(count)} cards for ${id}`);
  // As the activation does once the chat's page landed.
  seedComposerState(id);
  return id;
}

function composer(): HTMLTextAreaElement {
  return document.getElementById("prompt-input") as HTMLTextAreaElement;
}

/** A keystroke as the draft layer sees it: the box and the chat's draft, which a bare `.value` write skips. */
function type(text: string): void {
  composer().value = text;
  noteComposerText(text);
}

function rewindButtonOf(card: HTMLElement | undefined): HTMLButtonElement {
  const btn = card?.querySelector<HTMLButtonElement>(
    ":scope > .turn-footer > .turn-actions-buttons > .turn-rewind",
  );
  if (btn === null || btn === undefined) {
    throw new Error("the turn has no Rewind button");
  }
  return btn;
}

/** Click the first turn's Rewind (whose target is turn 2's prompt) and let the flow settle. */
async function rewindFirstTurn(): Promise<void> {
  rewindButtonOf(cards()[0]).click();
  await until(() => mocks.confirm.mock.calls.length > 0, "the confirm");
  await new Promise((r) => setTimeout(r, 0));
}

beforeEach(() => {
  resetActionFramework();
  mocks.confirm.mockReset();
  mocks.confirm.mockResolvedValue(true);
  mockSend.mockReset();
  mockSend.mockResolvedValue({ ok: true, status: 200 });
  composer().value = "";
  composer().blur();
});

describe("the footer's Rewind control", () => {
  it("is an icon-only button named Rewind, like the turn's other actions", async () => {
    await paintChat(2);
    const btn = rewindButtonOf(cards()[0]);

    expect(btn.getAttribute("aria-label")).toBe("Rewind");
    expect(btn.textContent.trim(), "no visible word").toBe("");
    expect([...btn.children].map((c) => c.getAttribute("class"))).toEqual(["ic-ui"]);
    expect(btn.getAttribute("data-tooltip"), "its tooltip is its name, as theirs are").toBe(
      "Rewind",
    );
  });
});

describe("a confirmed rewind", () => {
  it("puts the rewound prompt's text in an empty composer, focused with the caret at the end", async () => {
    await paintChat(3);
    await rewindFirstTurn();
    await until(() => composer().value !== "", "the prefill");

    expect(composer().value).toBe("prompt t2");
    expect(document.activeElement).toBe(composer());
    expect(composer().selectionStart).toBe("prompt t2".length);
    expect(composer().selectionEnd).toBe("prompt t2".length);
  });

  it("records the prefill as the chat's draft", async () => {
    const chatID = await paintChat(3);
    await rewindFirstTurn();
    await until(() => composer().value !== "", "the prefill");

    expect(composerDraft(chatID)).toBe("prompt t2");
  });

  it("goes under a draft in the composer", async () => {
    const chatID = await paintChat(3);
    type("my next idea");
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await new Promise((r) => setTimeout(r, 0));

    expect(composer().value).toBe("my next idea\n\nprompt t2");
    expect(composerDraft(chatID)).toBe("my next idea\n\nprompt t2");
    selectChat("another-chat");
    selectChat(chatID);
    expect(composer().value).toBe("my next idea\n\nprompt t2");
  });

  it("from `rewindLatestTurn` (the /rewind and Ctrl/Cmd+Up door) gives back the newest prompt", async () => {
    const chatID = await paintChat(3);
    expect(await messages.rewindLatestTurn(chatID)).toBe(true);

    expect(composer().value).toBe("prompt t3");
  });
});

describe("a prompt the reader did not type", () => {
  it("is rewound by `rewindLatestTurn` as the newest prompt turn, and gives nothing back", async () => {
    const chatID = await paintChat(3, [], { 3: { caller: { label: "grelot" } } });
    expect(await messages.rewindLatestTurn(chatID)).toBe(true);
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await new Promise((r) => setTimeout(r, 0));

    expect(JSON.stringify(mockSend.mock.calls[0])).toContain("t3-p");
    expect(composer().value).toBe("");
  });

  it("leaves the composer empty when a rewind takes it back", async () => {
    await paintChat(3, [], { 2: { caller: { label: "grelot" } } });
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await new Promise((r) => setTimeout(r, 0));

    expect(composer().value).toBe("");
  });

  it("leaves the composer empty when a rewind takes back a labelled send", async () => {
    await paintChat(3, [], { 2: { label: "Spec task 2.1" } });
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await new Promise((r) => setTimeout(r, 0));

    expect(composer().value).toBe("");
  });
});

describe("a landed rewind", () => {
  it("drops the cut turns from the turn_revert record alone, with no page refetch", async () => {
    const storeLoad = await import("./store-load.js");
    vi.mocked(storeLoad.loadMessages).mockClear();
    const chatID = await paintChat(3);
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    store.appendEntry(chatID, {
      id: "t2:revert",
      turn: "t1",
      kind: "turn_revert",
      seq: 3,
      ts: 1000,
      payload: {
        from: "t2",
        from_n: 2,
        through: "t3",
        kas_message_id: "t2-p",
        cause: "rewind",
      },
    } as Entry);
    await until(() => cards().length === 1, "the cut turns gone");

    expect(store.get(chatID)?.turn_order).toEqual(["t1"]);
    expect(vi.mocked(storeLoad.loadMessages)).not.toHaveBeenCalled();
  });
});

describe("a rewind that does not happen prefills nothing", () => {
  it("when the confirm is cancelled", async () => {
    await paintChat(3);
    mocks.confirm.mockResolvedValue(false);
    await rewindFirstTurn();

    expect(mockSend).not.toHaveBeenCalled();
    expect(composer().value).toBe("");
  });

  it("when the server refuses the revert", async () => {
    await paintChat(3);
    mockSend.mockResolvedValue({ ok: false, status: 409, error: "busy" });
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await new Promise((r) => setTimeout(r, 0));

    expect(composer().value).toBe("");
  });

  it("when another chat became active while the revert was in flight", async () => {
    await paintChat(3);
    let reply: (r: { ok: boolean; status: number }) => void = () => undefined;
    mockSend.mockImplementation(
      () =>
        new Promise((resolve) => {
          reply = resolve;
        }),
    );
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await paintChat(1);
    reply({ ok: true, status: 200 });
    await new Promise((r) => setTimeout(r, 0));
    await new Promise((r) => setTimeout(r, 0));

    expect(composer().value).toBe("");
  });
});

describe("a rewind the reader switched away from", () => {
  it("lands in the rewound chat's composer when the reader comes back after its answer", async () => {
    const chatID = await paintChat(3);
    let reply: (r: { ok: boolean; status: number }) => void = () => undefined;
    mockSend.mockImplementation(
      () =>
        new Promise((resolve) => {
          reply = resolve;
        }),
    );
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await paintChat(1);
    reply({ ok: true, status: 200 });
    await new Promise((r) => setTimeout(r, 0));
    await new Promise((r) => setTimeout(r, 0));
    expect(composer().value, "the other chat's composer").toBe("");

    selectChat(chatID);
    store.setPainted(chatID);

    expect(composer().value).toBe("prompt t2");
  });
});

describe("a rewind prefill", () => {
  it("waits under its chat when the composer moved to another chat before the cut painted", async () => {
    const chatID = await paintChat(3);
    let reply: (r: { ok: boolean; status: number }) => void = () => undefined;
    mockSend.mockImplementation(
      () =>
        new Promise((resolve) => {
          reply = resolve;
        }),
    );
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    // The composer moves to another chat while the transcript still paints this one.
    selectChat("another-chat");
    reply({ ok: true, status: 200 });
    await new Promise((r) => setTimeout(r, 0));
    await new Promise((r) => setTimeout(r, 0));
    expect(composer().value).toBe("");

    selectChat(chatID);
    expect(composer().value).toBe("prompt t2");
  });

  it("takes the place of a draft of blanks only", async () => {
    const chatID = await paintChat(3);
    type("  ");
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await new Promise((r) => setTimeout(r, 0));

    expect(composer().value).toBe("prompt t2");
    expect(composerDraft(chatID)).toBe("prompt t2");
  });

  it("prefills nothing when the prompt was found not to be the reader's while the confirm was open", async () => {
    const chatID = await paintChat(3);
    let decide: (v: boolean) => void = () => undefined;
    mocks.confirm.mockImplementationOnce(
      () =>
        new Promise<boolean>((resolve) => {
          decide = resolve;
        }),
    );
    rewindButtonOf(cards()[0]).click();
    await until(() => mocks.confirm.mock.calls.length > 0, "the confirm");
    const open = store.get(chatID)?.turns.get("t2")?.entries[0] as {
      payload: { prompt: Record<string, unknown> };
    };
    open.payload.prompt = { ...open.payload.prompt, caller: { label: "grelot" }, typed: false };
    decide(true);
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await new Promise((r) => setTimeout(r, 0));

    expect(composer().value).toBe("");
  });
});

describe("the rewind confirm", () => {
  it("opens on the clicked Rewind, focus going back to it", async () => {
    await paintChat(3);
    mocks.confirm.mockResolvedValue(false);
    await rewindFirstTurn();

    expect(mocks.confirm.mock.calls[0]).toEqual([rewindButtonOf(cards()[0]), undefined]);
  });

  it("from `rewindLatestTurn` opens on the newest prompt's Rewind, focus going back to the composer", async () => {
    const chatID = await paintChat(3);
    mocks.confirm.mockResolvedValue(false);
    expect(await messages.rewindLatestTurn(chatID)).toBe(true);

    expect(mocks.confirm.mock.calls[0]).toEqual([rewindButtonOf(cards()[1]), composer()]);
  });

  it("from `rewindLatestTurn` opens on the composer when the newest prompt is the first", async () => {
    const chatID = await paintChat(1);
    mocks.confirm.mockResolvedValue(false);
    expect(await messages.rewindLatestTurn(chatID)).toBe(true);

    expect(mocks.confirm.mock.calls[0]).toEqual([composer(), composer()]);
  });
});

describe("a rewind in flight", () => {
  /** Hold the revert's answer open; the returned function answers it. */
  function holdReply(): (r: { ok: boolean; status: number; error?: string }) => void {
    let reply: (r: { ok: boolean; status: number; error?: string }) => void = () => undefined;
    mockSend.mockImplementation(
      () =>
        new Promise((resolve) => {
          reply = resolve;
        }),
    );
    return (r) => {
      reply(r);
    };
  }

  function rewindButtons(): HTMLButtonElement[] {
    return cards().flatMap((c) => {
      const b = c.querySelector<HTMLButtonElement>(
        ":scope > .turn-footer > .turn-actions-buttons > .turn-rewind",
      );
      return b === null ? [] : [b];
    });
  }

  it("turns the clicked Rewind into a disabled, busy spinner in the same box, and disables the others", async () => {
    await paintChat(4);
    const before = rewindButtons();
    expect(before).toHaveLength(3);
    const answer = holdReply();
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");

    const [clicked, ...others] = rewindButtons();
    expect(clicked, "the same element, so the footer does not reflow").toBe(before[0]);
    expect(clicked?.disabled).toBe(true);
    expect(clicked?.getAttribute("aria-busy")).toBe("true");
    expect(clicked?.getAttribute("data-tooltip")).toBe("Rewinding\u2026");
    expect(clicked?.getAttribute("aria-label")).toBe("Rewinding\u2026");
    expect(
      [...(clicked?.children ?? [])].map((c) => c.getAttribute("class")),
      "the app's shared ring spinner, alone",
    ).toEqual(["spinner"]);
    for (const b of others) {
      expect(b.disabled).toBe(true);
      expect(b.hasAttribute("aria-busy"), "only the clicked one is busy").toBe(false);
    }

    answer({ ok: true, status: 200 });
  });

  it("draws the ring every other loading mark draws, in the Rewind glyph's box", async () => {
    const sheet = mountAppCSS();
    const reference = document.createElement("span");
    reference.className = "spinner";
    document.body.appendChild(reference);
    try {
      await paintChat(4);
      const glyph = rewindButtonOf(cards()[0]).firstElementChild?.getBoundingClientRect();
      const answer = holdReply();
      await rewindFirstTurn();
      await until(() => mockSend.mock.calls.length === 1, "the rewind command");

      const [clicked] = rewindButtons();
      expect(clicked?.querySelector("svg, .icon-spinner"), "no stroked arc icon").toBeNull();
      const ring = clicked?.querySelector<HTMLElement>(":scope > .spinner");
      if (ring === null || ring === undefined) {
        throw new Error("the pending Rewind has no .spinner");
      }
      expect(ring.getAttribute("aria-hidden"), "the button's label names the state").toBe("true");
      const box = ring.getBoundingClientRect();
      expect([box.width, box.height], "the ring fills the glyph's slot").toEqual([
        glyph?.width,
        glyph?.height,
      ]);
      const host = (e: Element): string[] => {
        const s = getComputedStyle(e);
        return [s.clipPath, s.maskImage];
      };
      const disc = (e: Element): string[] => {
        const s = getComputedStyle(e, "::before");
        return [
          s.backgroundImage,
          s.scale,
          s.animationName,
          s.animationDuration,
          s.animationTimingFunction,
          s.animationIterationCount,
        ];
      };
      expect(host(ring), "the still host's rim and hole").toEqual(host(reference));
      expect(disc(ring), "the turning disc, its arc, track and timing").toEqual(disc(reference));
      expect(disc(ring)[2]).toBe("vk-spin-rotate");

      // The touch tier grows the button glyph past the bare `.spinner`, so this is where the ring's own sizing shows.
      const root = document.documentElement;
      const tier = root.getAttribute("data-pointer");
      root.setAttribute("data-pointer", "coarse");
      try {
        const resting = rewindButtons()[1]?.firstElementChild?.getBoundingClientRect();
        const grown = ring.getBoundingClientRect();
        const bare = reference.getBoundingClientRect();
        expect([grown.width, grown.height], "the ring grows with the touch glyph").toEqual([
          resting?.width,
          resting?.height,
        ]);
        expect(grown.width, "past the bare ring's size").toBeGreaterThan(bare.width);
      } finally {
        if (tier === null) {
          root.removeAttribute("data-pointer");
        } else {
          root.setAttribute("data-pointer", tier);
        }
      }
      answer({ ok: true, status: 200 });
    } finally {
      reference.remove();
      sheet.remove();
    }
  });

  it("survives a repaint while the revert is in flight", async () => {
    const chatID = await paintChat(4);
    const answer = holdReply();
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    const before = rewindButtons();
    // A new pointer tier is a card input every card shares, so this pass repaints each footer through `mountRewind`.
    const root = document.documentElement;
    const tier = root.getAttribute("data-pointer");
    root.setAttribute("data-pointer", tier === "coarse" ? "fine" : "coarse");
    try {
      store.bumpMessages(chatID, "shape");
      await new Promise((r) => setTimeout(r, 30));
    } finally {
      if (tier === null) {
        root.removeAttribute("data-pointer");
      } else {
        root.setAttribute("data-pointer", tier);
      }
    }

    const [clicked, ...others] = rewindButtons();
    expect(clicked, "kept, not re-mounted").toBe(before[0]);
    expect(clicked?.getAttribute("aria-busy")).toBe("true");
    expect(clicked?.disabled).toBe(true);
    expect([...(clicked?.children ?? [])].map((c) => c.getAttribute("class"))).toEqual(["spinner"]);
    expect(others.every((b) => b.disabled)).toBe(true);

    answer({ ok: true, status: 200 });
  });

  it("refuses a second rewind from /rewind with a notice, before any confirm", async () => {
    const toast = await import("./toast.js");
    vi.mocked(toast.notice).mockClear();
    const chatID = await paintChat(3);
    const answer = holdReply();
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");

    expect(await messages.rewindLatestTurn(chatID)).toBe(true);
    expect(mocks.confirm, "no second confirm").toHaveBeenCalledTimes(1);
    expect(mockSend, "no second command").toHaveBeenCalledTimes(1);
    expect(vi.mocked(toast.notice).mock.calls.map((c) => c[0])).toEqual([
      expect.stringContaining("A rewind is already running."),
    ]);

    answer({ ok: true, status: 200 });
  });

  it("sends one command when /rewind's confirm replaces an open one", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    const chatID = await paintChat(3);
    let decideFirst: (v: boolean) => void = () => undefined;
    mocks.confirm.mockImplementationOnce(
      () =>
        new Promise<boolean>((resolve) => {
          decideFirst = resolve;
        }),
    );
    // confirmRewind settles the open ask with false when another opens.
    mocks.confirm.mockImplementationOnce(() => {
      decideFirst(false);
      return Promise.resolve(true);
    });
    const answer = holdReply();
    await rewindFirstTurn();
    kept.push(messages.rewindLatestTurn(chatID));
    await until(() => mockSend.mock.calls.length === 1, "the second door's command");
    expect(
      rewindButtons().find((b) => b.getAttribute("aria-busy") === "true"),
      "the newest turn's rewind runs",
    ).toBe(rewindButtonOf(cards()[1]));
    // Answered before counting: the action's scope queues a second dispatch behind a held first.
    answer({ ok: true, status: 200 });
    await until(() => rewindButtons().every((b) => !b.disabled), "the rewind settled");
    await new Promise((r) => setTimeout(r, 30));

    expect(mocks.confirm).toHaveBeenCalledTimes(2);
    expect(mockSend, "the replaced confirm sends nothing").toHaveBeenCalledTimes(1);
    expect(mockSend.mock.calls[0]?.[0]).toMatchObject({ payload: { message_id: "t3-p" } });
    await Promise.all(kept);
  });

  it("clears on success: the remaining buttons come back enabled with their Rewind face", async () => {
    await paintChat(4);
    const answer = holdReply();
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    answer({ ok: true, status: 200 });
    await until(() => rewindButtons().every((b) => !b.disabled), "the buttons re-enabled");

    for (const b of rewindButtons()) {
      expect(b.hasAttribute("aria-busy")).toBe(false);
      expect(b.getAttribute("aria-label")).toBe("Rewind");
      expect(b.getAttribute("data-tooltip")).toBe("Rewind");
      expect([...b.children].map((c) => c.getAttribute("class"))).toEqual(["ic-ui"]);
    }
  });

  it("clears on failure: the clicked button is back as it was and the error shows", async () => {
    const toast = await import("./toast.js");
    vi.mocked(toast.error).mockClear();
    await paintChat(4);
    const answer = holdReply();
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    answer({ ok: false, status: 409, error: "busy" });
    await until(() => vi.mocked(toast.error).mock.calls.length > 0, "the error toast");
    await until(() => rewindButtons().every((b) => !b.disabled), "the buttons re-enabled");

    const buttons = rewindButtons();
    expect(buttons, "no turn went away").toHaveLength(3);
    for (const b of buttons) {
      expect(b.hasAttribute("aria-busy")).toBe(false);
      expect(b.getAttribute("aria-label")).toBe("Rewind");
      expect(b.getAttribute("data-tooltip")).toBe("Rewind");
      expect([...b.children].map((c) => c.getAttribute("class"))).toEqual(["ic-ui"]);
    }
    expect(vi.mocked(toast.error)).toHaveBeenCalledWith("Could not rewind chat: busy", undefined);
  });

  it("hands focus back to the clicked button after a refusal", async () => {
    await paintChat(3);
    const answer = holdReply();
    const btn = rewindButtonOf(cards()[0]);
    btn.focus();
    const blurred = new Promise((r) => {
      btn.addEventListener("blur", r, { once: true });
    });
    await rewindFirstTurn();
    await until(() => mockSend.mock.calls.length === 1, "the rewind command");
    await blurred;
    answer({ ok: false, status: 409, error: "busy" });
    await until(() => !rewindButtonOf(cards()[0]).disabled, "the button re-enabled");

    expect(document.activeElement).toBe(rewindButtonOf(cards()[0]));
  });

  it("does not mark anything before the confirm, nor after a cancelled one", async () => {
    await paintChat(3);
    let decide: (v: boolean) => void = () => undefined;
    mocks.confirm.mockImplementation(
      () =>
        new Promise<boolean>((resolve) => {
          decide = resolve;
        }),
    );
    rewindButtonOf(cards()[0]).click();
    await until(() => mocks.confirm.mock.calls.length > 0, "the confirm");
    expect(rewindButtons().some((b) => b.disabled || b.hasAttribute("aria-busy"))).toBe(false);
    decide(false);
    await new Promise((r) => setTimeout(r, 0));
    expect(rewindButtons().some((b) => b.disabled || b.hasAttribute("aria-busy"))).toBe(false);
  });
});
