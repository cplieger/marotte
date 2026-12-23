// The subagent page: the eviction exemption its tab earns and the demand that ends its lifetime.
// Release properties are asked of `messages-blocks.ts`'s render registry: a render left registered
// outlives its DOM.

import { describe, it, expect, beforeAll, beforeEach, afterAll, afterEach, vi } from "vitest";
import { http, HttpResponse } from "msw";
import { setupWorker } from "msw/browser";
import { signal, touch } from "@cplieger/reactive";
import type { Session } from "./types.js";
import type { Entry, EntryToolCall } from "./wire/types.gen.js";
import { makeToolCall } from "./__test-helpers__/model.js";
import { stateLive } from "./__test-helpers__/liveness.js";

// tabs.ts's real graph reads the shared DOM registry at module scope, and
// `byId` throws on a missing element — so the hosts exist before any import.
for (const id of [
  "messages",
  "messages-wrap",
  "messages-wrap-outer",
  "chat-view",
  "scroll-bottom",
  "send-btn",
  "prompt-input",
  "tab-strip",
  // The page's own host: `paint` bails silently without it, which would make the
  // repaint case below pass on an empty document.
  "subagent-body",
  // The bottom bar's run dock host, which `paint` requires beside the body.
  "subagent-exec-dock",
]) {
  const d = document.createElement(id === "prompt-input" ? "textarea" : "div");
  d.id = id;
  document.body.appendChild(d);
}

// A spy mock rather than a factory: the graph behind subagent-view imports a
// wide slice of tabs.ts's surface, and a hand-kept name list here would rot.
// The spy keeps every export real and lets the cases below steer `hasTab`.
vi.mock("./tabs.js", { spy: true });
vi.mock("./scroll.js", () => import("./__test-helpers__/scroll-mock.js").then((m) => m.scrollMock));
// Spied so the paint effect's re-runs are COUNTABLE. Every export stays real, which
// `blockShape` and `shapeExtends` need — they run on every body render.
vi.mock("./subagent-slice.js", { spy: true });
// The delegation target. Spied rather than replaced, so the module's other exports
// stay real for the graph behind subagent-view; the one case that drives it stubs
// the implementation, because the real refresh reaches the loader.
vi.mock("./chat.js", { spy: true });
vi.mock("./toast.js", { spy: true });
const store = await import("./store.js");
const { hasTab, openSubagentRefs } = await import("./tabs.js");
const { subagentRef } = await import("./tab-materialize.js");
const { sliceSubagent } = await import("./subagent-slice.js");
const { openSubagentTab } = await import("./tabs.js");
const { subagentTabProjectsChat, showSubagent, refreshSubagent, openSubagentView } =
  await import("./subagent-view.js");
const { refreshChatView } = await import("./chat.js");
const { clearAllEntrySigs } = await import("./store-signals.js");
const { mountedWindow } = await import("./messages-blocks.js");
const { recheckUnsaved, unsavedOwners } = await import("./unsaved.js");
const { dispatch } = await import("./bus.js");
const { showToast } = await import("./toast.js");
const mockHasTab = vi.mocked(hasTab);

/** `messages-blocks.ts`'s unexported `renderIDFor`, mirrored: the registry is the only observable
 *  of a release. */
function detachedRenderID(turnID: string, lane: string): string {
  return `${turnID}#${lane}`;
}

function memberIsMounted(turnID: string, lane: string): boolean {
  return mountedWindow(detachedRenderID(turnID, lane)) !== undefined;
}

// The page's DEMAND input: a controllable fake of `openSubagentRefs`, TRACKED like production's,
// since the real reader answers `[]` here.
let refs: readonly string[] = [];
const refsVersion = signal(0);

/** Bumps a version the fake reads, which is the whole subscription: production's reader subscribes
 *  to the tab projection's own `stateVersion` the same way. */
function setSubagentTabs(open: readonly string[]): void {
  refs = open;
  refsVersion.value += 1;
}

/** Open ONE subagent tab and activate it, in production's order: the row lands in the
 *  projection, then the activation reaches `showSubagent` through the tab's `onShow`. */
function show(chatID: string, subtaskID: string): void {
  setSubagentTabs([subagentRef(chatID, subtaskID)]);
  showSubagent(chatID, subtaskID);
}

/** Withdraw the demand entirely: the reader closed every subagent tab. */
function closeSubagentTabs(): void {
  setSubagentTabs([]);
}

// --- The entry-log fixture ---

function makeSession(chatID: string): Session {
  return {
    id: chatID,
    name: chatID,
    model: "",
    acp_session_id: "",
    current_mode_id: "",
    supervised_mode: false,
    usage: store.defaultUsage(),
    turns: new Map(),
    turn_order: [],
    turn_count: 0,
    has_more: false,
    working_label: "Thinking",
  };
}

/** The `turn_open` of `turnID`, which is always `seq` 0. Reader-prompted, so the turn
 *  draws. */
function turnOpen(turnID: string): Entry {
  return {
    id: `${turnID}-open`,
    turn: turnID,
    kind: "turn_open",
    seq: 0,
    ts: 1,
    payload: { source: "prompt", n: 1, prompt: { id: `m-${turnID}`, text: "delegate this" } },
  };
}

/** The next `seq` for a turn. `appendEntry` REFUSES an entry whose `seq` is not exactly
 *  `entries.length`, so the fixture cannot hand-number them and stay valid as a case
 *  appends more. */
const seqOf = new Map<string, number>();
function nextSeq(turnID: string): number {
  const n = (seqOf.get(turnID) ?? 0) + 1;
  seqOf.set(turnID, n);
  return n;
}

/** Seed one turn per chat, through the store's own operations: a fixture assembled by
 *  hand could hold a `seq` the store refuses. */
function seedChats(...chats: readonly { readonly chat: string; readonly turn: string }[]): void {
  store.setSessions(chats.map((c) => makeSession(c.chat)));
  for (const c of chats) {
    seqOf.delete(c.turn);
    store.openTurn(c.chat, turnOpen(c.turn));
    stateLive(c.chat, true);
  }
}

function push(
  chat: string,
  turn: string,
  kind: Entry["kind"],
  payload: unknown,
  opts: { readonly id?: string; readonly lane?: string } = {},
): void {
  const seq = nextSeq(turn);
  const base: Entry = {
    id: opts.id ?? `${turn}-e${String(seq)}`,
    turn,
    kind,
    seq,
    ts: seq + 1,
    payload,
  };
  store.appendEntry(
    chat,
    opts.lane === undefined ? base : Object.assign(base, { lane: opts.lane }),
  );
}

/** A later entry arriving in `lane`. Ends on a paragraph break, so the incremental
 *  markdown parser has no trailing token to hold and the whole text is on screen or none
 *  of it is — without it every assertion below is one character short. */
function laneText(chat: string, turn: string, lane: string, text: string): void {
  push(chat, turn, "text", { text: `${text}\n\n` }, { lane });
}

function invocation(
  id: string,
  subtask: string,
  status: EntryToolCall["status"] = "completed",
): EntryToolCall {
  return makeToolCall({
    id,
    title: "Sub-agent: reviewer",
    kind: "other",
    status,
    agent_subtask_id: subtask,
    input: { name: "reviewer" },
  });
}

/** ONE delegate: the chat's own prose, the invocation in the ISSUER's lane, and the delegate's
 *  own prose in its lane. */
function delegate(chat: string, turn: string, lane: string, body = "delegate work"): void {
  push(chat, turn, "text", { text: "parent prose" });
  push(chat, turn, "tool_call", invocation(`tc-${lane}`, lane), { id: `tc-${lane}` });
  push(chat, turn, "text", { text: body }, { lane });
}

function body(): HTMLElement {
  return document.getElementById("subagent-body") as HTMLElement;
}
function emptyNoteText(): string {
  return body().querySelector(".ev-d-empty")?.textContent ?? "";
}

beforeEach(() => {
  clearAllEntrySigs();
  mockHasTab.mockReset();
  mockHasTab.mockReturnValue(false);
  // Re-installed per test: the root config sets `mockReset: true`, which restores a
  // `{ spy: true }` export to the original reader.
  refs = [];
  vi.mocked(openSubagentRefs).mockImplementation(() => {
    touch(refsVersion);
    return [...refs];
  });
});

// Evicting the chat an open subagent tab projects would blank it; answered from the RESIDENT lanes.
describe("subagentTabProjectsChat", () => {
  it("exempts a chat with an open subagent tab for one of its delegates", () => {
    seedChats({ chat: "c1", turn: "t1" });
    delegate("c1", "t1", "st-1");
    mockHasTab.mockImplementation((kind, ref) => kind === "subagent" && ref === "c1/st-1");

    expect(subagentTabProjectsChat("c1")).toBe(true);
    // The lookup is by the tab's own composite ref, chatID/subtaskID.
    expect(mockHasTab).toHaveBeenCalledWith("subagent", "c1/st-1");
  });

  // An OPEN entry never reaches the log, so a delegate whose first words are still
  // arriving has no sealed entry at all — and it is exactly the one whose window must
  // not be evicted.
  it("exempts a chat whose delegate lane holds only an open entry", () => {
    seedChats({ chat: "c1", turn: "t1" });
    push("c1", "t1", "text", { text: "parent prose" });
    store.openEntry("c1", {
      turn: "t1",
      id: "t1-live",
      lane: "st-live",
      kind: "text",
      text: "first words",
      n: 1,
    });
    mockHasTab.mockImplementation((kind, ref) => kind === "subagent" && ref === "c1/st-live");

    expect(subagentTabProjectsChat("c1")).toBe(true);
  });

  it("exempts nothing when no subagent tab is open", () => {
    seedChats({ chat: "c1", turn: "t1" });
    delegate("c1", "t1", "st-1");
    expect(subagentTabProjectsChat("c1")).toBe(false);
  });

  it("exempts nothing for a chat whose entries carry no delegate lane", () => {
    seedChats({ chat: "c1", turn: "t1" });
    push("c1", "t1", "text", { text: "no delegate here" });
    mockHasTab.mockReturnValue(true); // even with tabs open, no lane to ask about
    expect(subagentTabProjectsChat("c1")).toBe(false);
    expect(mockHasTab).not.toHaveBeenCalled();
  });

  it("answers false for an unknown chat", () => {
    store.setSessions([]);
    expect(subagentTabProjectsChat("c-missing")).toBe(false);
  });

  it("does not cross chats: the ref carries the asking chat's id", () => {
    seedChats({ chat: "c1", turn: "t1" }, { chat: "c2", turn: "t2" });
    delegate("c1", "t1", "st-1");
    delegate("c2", "t2", "st-1");
    // A tab open for c2's delegate must not exempt c1, subtask id collision or
    // not — the ref is chat-scoped.
    mockHasTab.mockImplementation((kind, ref) => kind === "subagent" && ref === "c2/st-1");
    expect(subagentTabProjectsChat("c1")).toBe(false);
    expect(subagentTabProjectsChat("c2")).toBe(true);
  });
});

// The page's live input is the LANE: with no transcript view, only its own subscription paints.
describe("a delegate's prose with no transcript view anywhere", () => {
  it("renders an entry that arrives in the delegate's lane after the mount", async () => {
    const chat = "c-stream";
    const turn = "t-stream";
    seedChats({ chat, turn });
    delegate(chat, turn, "st-1");

    show(chat, "st-1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("delegate work");
    });
    // The page holds the delegate's LANE and nothing else: the chat's own prose is not
    // this render's, which is what makes the routing claim below have content.
    expect(body().textContent).not.toContain("parent prose");

    laneText(chat, turn, "st-1", "and then more");

    await vi.waitFor(() => {
      expect(body().textContent).toContain("and then more");
    });
  });
});

// A switch must drop the previous page's RENDER: the repaint gate is a union over registered renders.
describe("switching delegates releases the page's render", () => {
  it("unregisters the outgoing delegate's render and keeps the incoming one", async () => {
    const chat = "c-switch";
    const turn = "t-switch";
    seedChats({ chat, turn });
    push(chat, turn, "text", { text: "parent prose" });
    push(chat, turn, "tool_call", invocation("tc-A", "sw-A"), { id: "tc-A" });
    push(chat, turn, "text", { text: "first delegate" }, { lane: "sw-A" });
    push(chat, turn, "tool_call", invocation("tc-B", "sw-B"), { id: "tc-B" });
    push(chat, turn, "text", { text: "second delegate" }, { lane: "sw-B" });

    // BOTH tabs open, so this tests SUPERSEDE, not the demand effect.
    setSubagentTabs([subagentRef(chat, "sw-A"), subagentRef(chat, "sw-B")]);
    showSubagent(chat, "sw-A");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("first delegate");
    });
    expect(memberIsMounted(turn, "sw-A")).toBe(true);

    // The SWITCH is the property. One delegate cannot express it: the release only asks
    // for the wrong pair where the page's own key and the visible lane disagree, which
    // is true for exactly one paint after a switch.
    showSubagent(chat, "sw-B");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("second delegate");
    });
    expect(body().textContent).not.toContain("first delegate");

    expect(memberIsMounted(turn, "sw-A")).toBe(false);
    expect(memberIsMounted(turn, "sw-B")).toBe(true);
  });
});

// An older engine's pipeline replays as ordinary delegates: a stage's page is its own lane alone.
describe("a stage-shaped delegate", () => {
  it("shows its own lane and no sibling's", async () => {
    const chat = "c-stage";
    const turn = "t-stage";
    seedChats({ chat, turn });
    push(chat, turn, "tool_call", invocation("invoke_subagent_orc_1_stage_plan", "st-plan"), {
      id: "invoke_subagent_orc_1_stage_plan",
    });
    push(chat, turn, "text", { text: "the plan stage report" }, { lane: "st-plan" });
    push(chat, turn, "tool_call", invocation("invoke_subagent_orc_1_stage_review", "st-review"), {
      id: "invoke_subagent_orc_1_stage_review",
    });
    push(chat, turn, "text", { text: "the review stage report" }, { lane: "st-review" });

    show(chat, "st-plan");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("the plan stage report");
    });
    expect(body().textContent).not.toContain("the review stage report");
    expect(body().querySelectorAll(".ev-d-body")).toHaveLength(1);
  });

  it("mounts the run dock in the bottom bar with no verbs, the page holding only the detail", async () => {
    const chat = "c-dock";
    const turn = "t-dock";
    seedChats({ chat, turn });
    push(chat, turn, "tool_call", invocation("invoke_subagent_orc_1_stage_plan", "st-plan"), {
      id: "invoke_subagent_orc_1_stage_plan",
    });
    push(chat, turn, "text", { text: "the plan stage report" }, { lane: "st-plan" });
    show(chat, "st-plan");
    const dock = document.getElementById("subagent-exec-dock")!;
    await vi.waitFor(() => {
      expect(dock.querySelector(".ev-dock")).not.toBeNull();
    });
    expect(dock.querySelector(".run-controls")).toBeNull();
    expect(dock.querySelector(".ev-dock-body .ev-tree")).not.toBeNull();
    expect(body().querySelector(".ev-tree, .ev-tl, .ev-head")).toBeNull();
    expect(body().querySelector(".ev-detail")).not.toBeNull();
  });
});

// A delegate that has produced nothing yet: the note's two sentences are the whole vocabulary,
// and it answers "nothing yet" rather than "not here".
describe("a delegate with no output", () => {
  it.each([
    ["completed", "This delegate finished without producing any transcript."],
    ["in_progress", "Waiting for this delegate to produce output\u2026"],
  ] as const)("says what a %s delegate is doing", async (status, sentence) => {
    const chat = `c-empty-${status}`;
    const turn = `t-empty-${status}`;
    seedChats({ chat, turn });
    push(chat, turn, "tool_call", invocation(`tc-${status}`, "st-quiet", status), {
      id: `tc-${status}`,
    });

    show(chat, "st-quiet");
    await vi.waitFor(() => {
      expect(emptyNoteText()).toBe(sentence);
    });
    // Nothing is mounted for it, which is what leaves the note on screen.
    expect(body().querySelector('.ev-d-body[data-path="st-quiet"]')).toBeNull();
    expect(memberIsMounted(turn, "st-quiet")).toBe(false);
  });
});

// DEMAND IS AN INPUT: an effect over the open-tab set releases the page.
describe("demand for the mounted page", () => {
  it("drops the page and its body when the last subagent tab closes", async () => {
    const chat = "c-close";
    const turn = "t-close";
    seedChats({ chat, turn });
    delegate(chat, turn, "st-1");

    show(chat, "st-1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("delegate work");
    });
    expect(memberIsMounted(turn, "st-1")).toBe(true);

    closeSubagentTabs();

    // The page LEFT the host, so "no page mounted" and "the host holds no page" agree.
    expect(body().querySelector(".ev-page")).toBeNull();
    expect(memberIsMounted(turn, "st-1")).toBe(false);
  });

  // The chat compare and the id compare, each on their own. A subtask id is only unique WITHIN a
  // chat, which `subagentTabProjectsChat`'s own cases already pin from the other side.
  it.each([
    {
      what: "a tab for the same subtask id in a different chat",
      chat: "c-outside-chat",
      turn: "t-outside-chat",
      ref: subagentRef("c-elsewhere", "st-1"),
    },
    {
      what: "a tab for another delegate of the same chat",
      chat: "c-outside-member",
      turn: "t-outside-member",
      ref: subagentRef("c-outside-member", "st-other"),
    },
  ])("does not count $what as demand", async ({ chat, turn, ref }) => {
    seedChats({ chat, turn });
    delegate(chat, turn, "st-1");

    show(chat, "st-1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("delegate work");
    });

    setSubagentTabs([ref]);

    expect(body().querySelector(".ev-page")).toBeNull();
    expect(memberIsMounted(turn, "st-1")).toBe(false);
  });

  // Superseding is the other release path: the tab set does not move, so `mountPage`'s own release
  // is under test.
  it("still supersedes: mounting another delegate's page releases the previous one", async () => {
    const chat = "c-supersede";
    const turn = "t-supersede";
    seedChats({ chat, turn }, { chat: "c-super-other", turn: "t-super-other" });
    delegate(chat, turn, "st-1", "first delegate");
    delegate("c-super-other", "t-super-other", "st-other");

    setSubagentTabs([subagentRef(chat, "st-1"), subagentRef("c-super-other", "st-other")]);
    showSubagent(chat, "st-1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("first delegate");
    });
    const page = body().querySelector(".ev-page");

    showSubagent("c-super-other", "st-other");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("delegate work");
    });

    expect(body().querySelector(".ev-page")).not.toBe(page);
    expect(memberIsMounted(turn, "st-1")).toBe(false);
  });

  // The drop writes `shown`: the paint effect depends on `shown` and the chat's version, so the next
  // entry would re-mount a page for a closed tab.
  it("does not re-mount the page on the launching chat's next entry", async () => {
    const chat = "c-resurrect";
    const turn = "t-resurrect";
    seedChats({ chat, turn });
    delegate(chat, turn, "st-1");

    show(chat, "st-1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("delegate work");
    });
    closeSubagentTabs();
    expect(body().querySelector(".ev-page")).toBeNull();

    // A REAL entry for the launching chat, in its OWN lane so the cause is structural,
    // and its version bump is asserted as the PREMISE: without it this test cannot fail.
    const version = store.messagesVersionOf(chat);
    const before = version.peek();
    push(chat, turn, "text", { text: "the parent carries on" });
    expect(version.peek()).not.toBe(before);

    expect(body().querySelector(".ev-page")).toBeNull();
    expect(memberIsMounted(turn, "st-1")).toBe(false);
  });

  // A SECOND effect: taking the tab set in the paint effect would re-project on every tab mutation.
  it("does not re-project the delegate on a tab-set change that leaves the demand alone", async () => {
    const chat = "c-churn";
    const turn = "t-churn";
    seedChats({ chat, turn });
    delegate(chat, turn, "st-1");

    show(chat, "st-1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("delegate work");
    });

    const projections = vi.mocked(sliceSubagent).mock.calls.length;
    const page = body().querySelector(".ev-page");
    expect(page).not.toBeNull();

    // A new tab-set version carrying the SAME demand: the strip moved (a pin, a
    // reorder, a tab of another kind opening), this page's delegate did not.
    setSubagentTabs([subagentRef(chat, "st-1")]);

    expect(vi.mocked(sliceSubagent).mock.calls.length).toBe(projections);
    expect(body().querySelector(".ev-page")).toBe(page);
  });
});

// The page projects the launching chat's entries, so the chat's window is what refreshes it.

describe("refreshSubagent delegates to the launching chat", () => {
  it("refreshes the launching chat and nothing else", () => {
    vi.mocked(refreshChatView).mockImplementation(() => Promise.resolve());
    const signal = new AbortController().signal;

    refreshSubagent("c-launcher", signal);

    expect(refreshChatView).toHaveBeenCalledTimes(1);
    expect(refreshChatView).toHaveBeenCalledWith("c-launcher", signal);
    expect(vi.mocked(sliceSubagent)).not.toHaveBeenCalled();
  });

  // The subagent page keeps its own error row, so the parent's failed load is not its refusal.
  it("resolves when the launching chat's load fails", async () => {
    const parentLoad = Promise.reject(new Error("load failed"));
    vi.mocked(refreshChatView).mockImplementation(
      () => parentLoad as unknown as ReturnType<typeof refreshChatView>,
    );
    const warn = vi.spyOn(console, "warn").mockImplementation(() => undefined);
    try {
      refreshSubagent("c-launcher", new AbortController().signal);
      await new Promise((r) => setTimeout(r, 0));
      // The spy records the promise's settlement, which marks it handled, so the owner is
      // witnessed by its log rather than by the absence of an unhandled rejection.
      expect(warn, "nothing owned the parent's failed load").toHaveBeenCalled();
    } finally {
      warn.mockRestore();
    }
  });
});

describe("the page's own door", () => {
  // A DEEP LINK awaits this: `app.ts`'s `subagent` branch holds the router's claim until it settles,
  // so no projection emit overwrites the URL the reader opened.
  it("returns the tab open, so a deep link can await it", async () => {
    let release = (): void => undefined;
    vi.mocked(openSubagentTab).mockImplementationOnce(
      () =>
        new Promise<void>((res) => {
          release = res;
        }),
    );
    let settled = false;
    const opening = openSubagentView("c-launcher", "sub-1").then(() => {
      settled = true;
    });

    await Promise.resolve();
    expect(settled, "must not settle before the tab open does").toBe(false);
    release();
    await opening;
    expect(settled).toBe(true);
  });
});

// `.page-content` is ONE scroller for every subagent tab, so each TAB keeps its own offset.
describe("the page's scroll position", () => {
  const long = Array.from({ length: 150 }, (_, i) => `Paragraph ${String(i)}.`).join("\n\n");

  function scroller(): HTMLElement {
    const el = document.querySelector<HTMLElement>("[id='subagent-view'] > .page-content");
    if (el === null) {
      throw new Error("no .page-content");
    }
    return el;
  }

  /** Two frames: the scroll event is dispatched in the rendering step, and the
   *  offset is recorded from it. */
  async function frames(): Promise<void> {
    for (let i = 0; i < 2; i++) {
      await new Promise<void>((resolve) => {
        requestAnimationFrame(() => {
          resolve();
        });
      });
    }
  }

  // The production shape: `#subagent-body` inside the view's scrolling `.page-content`.
  // Unwrapped afterwards, because Browser Mode keeps the body across cases.
  let view: HTMLElement;
  beforeEach(() => {
    view = document.createElement("div");
    view.id = "subagent-view";
    view.style.cssText = "display:flex;flex-direction:column;height:300px;width:600px";
    const content = document.createElement("div");
    content.className = "page-content";
    content.style.cssText = "flex:1 1 0;min-height:0;overflow-y:auto";
    content.appendChild(body());
    view.appendChild(content);
    document.body.appendChild(view);
  });
  afterEach(() => {
    closeSubagentTabs();
    document.body.appendChild(body());
    view.remove();
  });

  it("is per delegate: A, then B, then A lands each where it was left", async () => {
    const chat = "c-scroll";
    const turn = "t-scroll";
    seedChats({ chat, turn });
    delegate(chat, turn, "sc-A", `first ${long}`);
    push(chat, turn, "tool_call", invocation("tc-sc-B", "sc-B"), { id: "tc-sc-B" });
    push(chat, turn, "text", { text: `second ${long}` }, { lane: "sc-B" });
    setSubagentTabs([subagentRef(chat, "sc-A"), subagentRef(chat, "sc-B")]);

    showSubagent(chat, "sc-A");
    await vi.waitFor(() => {
      expect(scroller().scrollHeight).toBeGreaterThan(scroller().clientHeight + 800);
    });
    scroller().scrollTop = 700;
    await frames();
    showSubagent(chat, "sc-B");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("second Paragraph 0.");
    });
    expect(scroller().scrollTop).toBe(0);
    scroller().scrollTop = 300;
    await frames();
    showSubagent(chat, "sc-A");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("first Paragraph 0.");
    });
    expect(scroller().scrollTop).toBe(700);
  });
});

// The page paints only while its tab is the visible view: a hidden subagent tab does no work for its
// launching chat's entries, and showing it again draws what arrived meanwhile.
describe("a hidden subagent tab", () => {
  it("projects nothing for the chat's entries until its tab is shown again", async () => {
    const { showOnlyView } = await import("./view-swap.js");
    const chat = "c-hidden";
    const turn = "t-hidden";
    seedChats({ chat, turn });
    delegate(chat, turn, "st-h");
    const host = body();
    const dock = document.getElementById("subagent-exec-dock") as HTMLElement;
    const view = document.createElement("div");
    view.id = "subagent-view";
    view.dataset["tabView"] = "";
    view.append(host, dock);
    const other = document.createElement("div");
    other.dataset["tabView"] = "";
    document.body.append(view, other);
    try {
      showOnlyView(view);
      show(chat, "st-h");
      await vi.waitFor(() => {
        expect(host.textContent).toContain("delegate work");
      });

      showOnlyView(other);
      vi.mocked(sliceSubagent).mockClear();
      for (let n = 0; n < 20; n++) {
        laneText(chat, turn, "st-h", `hidden ${String(n)}`);
      }
      expect(vi.mocked(sliceSubagent)).not.toHaveBeenCalled();

      showOnlyView(view);
      show(chat, "st-h");
      await vi.waitFor(() => {
        expect(host.textContent).toContain("hidden 19");
      });
    } finally {
      showOnlyView(null);
      document.body.append(host, dock);
      view.remove();
      other.remove();
    }
  });
});

// A long delegate's page mounts a window from the lane's head, as a run step mounts one from its live edge, and grows
// it a slice at a time as the reader nears its mounted end.
describe("a long delegate's page", () => {
  /** The step budget's newest window plus the overscan floor, and its tool-card share. */
  const WINDOW_ENTRIES = 96 + 24;
  const WINDOW_TOOL_CALLS = 32;

  let view: HTMLElement;
  let content: HTMLElement;
  beforeEach(() => {
    view = document.createElement("div");
    view.id = "subagent-view";
    view.style.cssText = "display:flex;flex-direction:column;height:600px;width:800px";
    content = document.createElement("div");
    content.className = "page-content";
    content.style.cssText = "flex:1 1 0;min-height:0;overflow-y:auto";
    content.appendChild(body());
    view.appendChild(content);
    document.body.appendChild(view);
  });
  afterEach(() => {
    closeSubagentTabs();
    document.body.appendChild(body());
    view.remove();
  });

  const mountedEntries = (): number => body().querySelectorAll("[data-entry-seq]").length;
  const mountedCalls = (): number => body().querySelectorAll(".tool-call").length;

  /** 2,000 entries in `lane`: runs of prose and groups of tool calls, 300 calls in all. */
  function longLane(chat: string, turn: string, lane: string): void {
    push(chat, turn, "tool_call", invocation(`tc-${lane}`, lane, "in_progress"), {
      id: `tc-${lane}`,
    });
    let n = 0;
    while (n < 2000) {
      for (let i = 0; i < 17 && n < 2000; i++, n++) {
        laneText(chat, turn, lane, `line ${String(n)}`);
      }
      for (let i = 0; i < 3 && n < 2000; i++, n++) {
        push(
          chat,
          turn,
          "tool_call",
          makeToolCall({
            id: `call-${lane}-${String(n)}`,
            title: `Run ${String(n)}`,
            kind: "execute",
          }),
          { lane, id: `call-${lane}-${String(n)}` },
        );
      }
    }
  }

  it("mounts the head of the lane, not the whole lane", async () => {
    const chat = "c-long";
    const turn = "t-long";
    seedChats({ chat, turn });
    longLane(chat, turn, "lg-1");

    show(chat, "lg-1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("line 0");
    });

    expect(mountedEntries()).toBeLessThanOrEqual(WINDOW_ENTRIES);
    expect(mountedCalls()).toBeLessThanOrEqual(WINDOW_TOOL_CALLS);
    expect(body().textContent).not.toContain("line 1999");
  });

  it("seats the next slice, within the same budget, when the reader nears the mounted end", async () => {
    const chat = "c-long-door";
    const turn = "t-long-door";
    seedChats({ chat, turn });
    longLane(chat, turn, "lg-2");

    show(chat, "lg-2");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("line 0");
    });
    const first = mountedEntries();
    expect(first).toBeLessThanOrEqual(WINDOW_ENTRIES);

    content.scrollTop = content.scrollHeight;
    await expect.poll(() => mountedEntries()).toBeGreaterThan(first);
    expect(mountedEntries() - first).toBeLessThanOrEqual(WINDOW_ENTRIES);
  });

  it("mounts what a live delegate appends past an unmounted tail only when the reader reaches it", async () => {
    const chat = "c-long-live";
    const turn = "t-long-live";
    seedChats({ chat, turn });
    longLane(chat, turn, "lg-3");

    show(chat, "lg-3");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("line 0");
    });
    const first = mountedEntries();
    laneText(chat, turn, "lg-3", "arrived late");
    await new Promise((r) => requestAnimationFrame(r));

    expect(mountedEntries()).toBe(first);
    expect(body().textContent).not.toContain("arrived late");
  });

  it("lands a returning reader where they left it, past the first slice", async () => {
    const chat = "c-long-back";
    const turn = "t-long-back";
    seedChats({ chat, turn });
    longLane(chat, turn, "lg-4");
    push(chat, turn, "tool_call", invocation("tc-lg-5", "lg-5"), { id: "tc-lg-5" });
    laneText(chat, turn, "lg-5", "other delegate");
    setSubagentTabs([subagentRef(chat, "lg-4"), subagentRef(chat, "lg-5")]);

    showSubagent(chat, "lg-4");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("line 0");
    });
    // Two slices down, then park it.
    for (let i = 0; i < 2; i++) {
      const before = mountedEntries();
      content.scrollTop = content.scrollHeight;
      await expect.poll(() => mountedEntries()).toBeGreaterThan(before);
    }
    content.scrollTop = content.scrollHeight - content.clientHeight - 50;
    const parked = content.scrollTop;
    await new Promise((r) => requestAnimationFrame(r));
    await new Promise((r) => requestAnimationFrame(r));

    showSubagent(chat, "lg-5");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("other delegate");
    });
    showSubagent(chat, "lg-4");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("line 0");
    });

    expect(content.scrollTop).toBe(parked);
  });
});

// A sub-agent kiro-cli runs as its own session: KAS names the child on the move update (with its job), the page reads
// the child's own log, and the composer redirects that one child, keeping each child's words apart.
describe("a sub-agent session's page", () => {
  const worker = setupWorker();
  const posts: { path: string; text: string }[] = [];
  const stops: string[] = [];
  /** A failing redirect waits for this before it answers. */
  let releaseFailure: (() => void) | undefined;

  const childLog = (session: string, words: string) => ({
    session,
    entries: [
      {
        id: `${session}-open`,
        turn: `${session}-t1`,
        kind: "turn_open",
        seq: 0,
        ts: 1,
        payload: { source: "prompt", n: 1, prompt: { id: `${session}-p`, text: "the task" } },
      },
      {
        id: `${session}-e1`,
        turn: `${session}-t1`,
        kind: "text",
        seq: 1,
        ts: 2,
        payload: { text: `${words}\n\n` },
      },
    ],
    open_entries: [],
    working: true,
  });

  beforeAll(async () => {
    const form = document.createElement("form");
    form.id = "subagent-composer";
    const box = document.createElement("textarea");
    box.id = "subagent-composer-input";
    const stop = document.createElement("button");
    stop.type = "button";
    stop.className = "subagent-stop";
    form.append(box, stop);
    document.body.append(form);
    await worker.start({ quiet: true });
  });

  beforeEach(() => {
    posts.length = 0;
    stops.length = 0;
    worker.use(
      http.get("/api/chats/:chat/subagents/:session", ({ params }) =>
        HttpResponse.json(
          childLog(String(params["session"]), `child ${String(params["session"])} says`),
        ),
      ),
      http.post("/api/chats/:chat/subagents/:session/prompt", async ({ request, params }) => {
        const body = (await request.json()) as { text: string };
        posts.push({
          path: `${String(params["chat"])}/${String(params["session"])}`,
          text: body.text,
        });
        if (body.text.startsWith("fail")) {
          await new Promise<void>((resolve) => {
            releaseFailure = resolve;
          });
          return HttpResponse.json({ error: "kiro-cli refused it" }, { status: 409 });
        }
        return new HttpResponse(null, { status: 202 });
      }),
      http.post("/api/chats/:chat/subagents/:session/cancel", ({ params }) => {
        stops.push(`${String(params["chat"])}/${String(params["session"])}`);
        return new HttpResponse(null, { status: 202 });
      }),
    );
  });

  afterEach(() => {
    worker.resetHandlers();
    closeSubagentTabs();
  });

  afterAll(async () => {
    const kept: unknown[] = [];
    kept.push(worker.stop());
    await Promise.all(kept);
  });

  const input = (): HTMLTextAreaElement =>
    document.getElementById("subagent-composer-input") as HTMLTextAreaElement;
  const composerShown = (): boolean =>
    !(document.getElementById("subagent-composer") as HTMLElement).classList.contains("hidden");

  /** A chat whose turn created the invocation unnamed and whose move update named `child` with its job. */
  function movedChild(chat: string, turn: string, child: string): void {
    seedChats({ chat, turn });
    moveChild(chat, turn, child);
  }

  /** `movedChild` into a chat already seeded. */
  function moveChild(chat: string, turn: string, child: string): void {
    const created = makeToolCall({
      id: `inv-${child}`,
      title: "Sub-agent: general-task-execution",
      kind: "other",
      status: "pending",
      input: { name: "general-task-execution" },
    });
    push(chat, turn, "tool_call", created, { id: `inv-${child}` });
    store.applyToolProgress(chat, turn, {
      turn,
      tool_call_id: `inv-${child}`,
      status: "in_progress",
      agent_subtask_id: child,
      job: { id: child },
    });
  }

  // First in this block, with the retirement case after it: the drafts later cases leave would hold the page on their
  // own.
  it("drops the unsent words of a child that stops working, so they no longer hold the page", async () => {
    movedChild("c-stop", "t-stop", "sess-stop");
    let working = true;
    worker.use(
      http.get("/api/chats/:chat/subagents/:session", ({ params }) => {
        const log = childLog(String(params["session"]), "a finished child");
        return HttpResponse.json({
          ...log,
          entries: [
            ...log.entries,
            {
              id: "sess-stop-close",
              turn: "sess-stop-t1",
              kind: "turn_close",
              seq: 2,
              ts: 3,
              payload: { outcome: "completed" },
            },
          ],
          working,
        });
      }),
    );
    show("c-stop", "sess-stop");
    await vi.waitFor(() => {
      expect(composerShown()).toBe(true);
    });
    input().value = "words it will never take";
    recheckUnsaved();
    expect(unsavedOwners()).toContain("a message to a sub-agent");
    push(
      "c-stop",
      "t-stop",
      "tool_result",
      {
        status: "completed",
        agent_subtask_id: "sess-stop",
        job: { id: "sess-stop", end: { status: "completed", duration_ms: 5 } },
      },
      { id: "inv-sess-stop:result" },
    );
    working = false;
    dispatch({ type: "subagent_log", chat_id: "c-stop", payload: { session: "sess-stop" } });
    show("c-stop", "sess-stop");
    await vi.waitFor(() => {
      expect(composerShown()).toBe(false);
    });
    expect(unsavedOwners()).not.toContain("a message to a sub-agent");
  });

  it("stops the child shown, by its own session, while it works past its job's end", async () => {
    movedChild("c-halt", "t-halt", "sess-halt");
    push(
      "c-halt",
      "t-halt",
      "tool_result",
      {
        status: "failed",
        agent_subtask_id: "sess-halt",
        job: { id: "sess-halt", end: { status: "cancelled", duration_ms: 5 } },
      },
      { id: "inv-sess-halt:result" },
    );
    show("c-halt", "sess-halt");
    await vi.waitFor(() => {
      expect(composerShown()).toBe(true);
    });
    (document.querySelector("#subagent-composer .subagent-stop") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(stops).toEqual(["c-halt/sess-halt"]);
    });
  });

  it("retires a hidden child's draft once the child stops or its chat is deleted", async () => {
    seedChats({ chat: "c-h1", turn: "t-h1" }, { chat: "c-h2", turn: "t-h2" });
    moveChild("c-h1", "t-h1", "sess-h1");
    moveChild("c-h2", "t-h2", "sess-h2");
    moveChild("c-h2", "t-h2", "sess-h3");
    setSubagentTabs([
      subagentRef("c-h1", "sess-h1"),
      subagentRef("c-h2", "sess-h2"),
      subagentRef("c-h2", "sess-h3"),
    ]);
    showSubagent("c-h1", "sess-h1");
    await vi.waitFor(() => {
      expect(composerShown()).toBe(true);
    });
    input().value = "words for one that finishes";
    showSubagent("c-h2", "sess-h2");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("child sess-h2 says");
    });
    input().value = "words for two whose chat goes";
    showSubagent("c-h2", "sess-h3");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("child sess-h3 says");
    });
    recheckUnsaved();
    expect(unsavedOwners()).toContain("a message to a sub-agent");

    worker.use(
      http.get("/api/chats/c-h1/subagents/sess-h1", () =>
        HttpResponse.json({ ...childLog("sess-h1", "done"), working: false }),
      ),
    );
    dispatch({ type: "subagent_log", chat_id: "c-h1", payload: { session: "sess-h1" } });
    dispatch({ type: "chat_deleted", chat_id: "", payload: { id: "c-h2" } });
    await vi.waitFor(() => {
      recheckUnsaved();
      expect(unsavedOwners()).not.toContain("a message to a sub-agent");
    });
    showSubagent("c-h1", "sess-h1");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("done");
    });
    expect(input().value).toBe("");
  });

  it("opens the child named only by the move, reads its own log, and still finds it once the result lands", async () => {
    movedChild("c-move", "t-move", "sess-m");
    show("c-move", "sess-m");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("child sess-m says");
    });
    expect(composerShown()).toBe(true);
    push(
      "c-move",
      "t-move",
      "tool_result",
      { status: "completed", agent_subtask_id: "sess-m", job: { id: "sess-m" } },
      {
        id: "inv-sess-m:result",
      },
    );
    show("c-move", "sess-m");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("child sess-m says");
    });
  });

  it("keeps a draft under its child: A's words are not B's, across chats, and A's late failure lands under A", async () => {
    // One seed: each `seedChats` replaces the session list.
    seedChats({ chat: "c-a", turn: "t-a" }, { chat: "c-b", turn: "t-b" });
    moveChild("c-a", "t-a", "sess-a");
    moveChild("c-b", "t-b", "sess-b");
    setSubagentTabs([subagentRef("c-a", "sess-a"), subagentRef("c-b", "sess-b")]);
    showSubagent("c-a", "sess-a");
    await vi.waitFor(() => {
      expect(composerShown()).toBe(true);
    });
    input().value = "fail: words for A";
    (document.getElementById("subagent-composer") as HTMLFormElement).requestSubmit();
    await vi.waitFor(() => {
      expect(posts).toEqual([{ path: "c-a/sess-a", text: "fail: words for A" }]);
    });

    showSubagent("c-b", "sess-b");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("child sess-b says");
    });
    expect(input().value).toBe("");
    releaseFailure?.();
    await new Promise((r) => setTimeout(r, 50));
    expect(input().value).toBe("");

    showSubagent("c-a", "sess-a");
    await vi.waitFor(() => {
      expect(input().value).toBe("fail: words for A");
    });
  });

  it("sends B's words to B when two children of one chat are open", async () => {
    movedChild("c-two", "t-two", "sess-1");
    moveChild("c-two", "t-two", "sess-2");
    setSubagentTabs([subagentRef("c-two", "sess-1"), subagentRef("c-two", "sess-2")]);
    showSubagent("c-two", "sess-1");
    await vi.waitFor(() => {
      expect(composerShown()).toBe(true);
    });
    input().value = "words for one";
    showSubagent("c-two", "sess-2");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("child sess-2 says");
    });
    input().value = "words for two";
    (document.getElementById("subagent-composer") as HTMLFormElement).requestSubmit();
    await vi.waitFor(() => {
      expect(posts).toEqual([{ path: "c-two/sess-2", text: "words for two" }]);
    });
    showSubagent("c-two", "sess-1");
    await vi.waitFor(() => {
      expect(input().value).toBe("words for one");
    });
  });

  it("words a stop or a redirect that may have gone through from the flag", async () => {
    worker.use(
      http.post("/api/chats/:chat/subagents/:session/cancel", () =>
        HttpResponse.json({ error: "the bridge fell over" }, { status: 500 }),
      ),
      http.post("/api/chats/:chat/subagents/:session/prompt", () =>
        HttpResponse.json({ error: "the bridge fell over" }, { status: 500 }),
      ),
    );
    movedChild("c-doubt", "t-doubt", "sess-doubt");
    show("c-doubt", "sess-doubt");
    await vi.waitFor(() => {
      expect(composerShown()).toBe(true);
    });
    vi.mocked(showToast).mockClear();
    (document.querySelector("#subagent-composer .subagent-stop") as HTMLButtonElement).click();
    await vi.waitFor(() => {
      expect(showToast).toHaveBeenCalledWith(
        "The sub-agent did not stop: it may have gone through, so check before you try again",
        "error",
      );
    });
    input().value = "words that may land";
    (document.getElementById("subagent-composer") as HTMLFormElement).requestSubmit();
    await vi.waitFor(() => {
      expect(showToast).toHaveBeenCalledWith(
        "The sub-agent did not take the message: it may have gone through, so check before you try again",
        "error",
      );
    });
  });
});
