// The subagent page: the eviction exemption its tab earns and the demand that ends its lifetime.
// Release properties are asked of `messages-blocks.ts`'s render registry: a render left registered
// outlives its DOM.

import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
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
{
  const form = document.createElement("form");
  form.id = "subagent-composer";
  form.className = "hidden";
  const input = document.createElement("textarea");
  input.id = "subagent-composer-input";
  const send = document.createElement("button");
  send.type = "submit";
  send.className = "send-btn";
  form.append(input, send);
  document.body.appendChild(form);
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

// A sub-agent kiro-cli runs as its own session: its card names the child by its job, the page reads the child's own
// log, and while the job runs a composer redirects it.
describe("a session-backed delegate", () => {
  const child = "child-1";
  const childTurn = "t-child";
  let posts: { url: string; body: string }[] = [];

  function backed(chat: string, turn: string): void {
    seedChats({ chat, turn });
    push(
      chat,
      turn,
      "tool_call",
      { ...invocation(`tc-${child}`, child, "in_progress"), job: { id: child } },
      {
        id: `tc-${child}`,
      },
    );
  }

  beforeEach(() => {
    posts = [];
    vi.stubGlobal(
      "fetch",
      vi.fn((url: string, init?: RequestInit) => {
        if (init?.method === "POST") {
          posts.push({ url, body: String(init.body) });
          return Promise.resolve(new Response(null, { status: 202 }));
        }
        const log = {
          session: child,
          entries: [
            {
              id: childTurn,
              turn: childTurn,
              kind: "turn_open",
              seq: 0,
              ts: 1,
              payload: { n: 1, source: "wire_turn_start" },
            },
            {
              id: `${childTurn}-e1`,
              turn: childTurn,
              kind: "text",
              seq: 1,
              ts: 2,
              payload: { text: "the child's own words\n\n" },
            },
          ],
          open_entries: [],
        };
        return Promise.resolve(
          new Response(JSON.stringify(log), {
            status: 200,
            headers: { "content-type": "application/json" },
          }),
        );
      }),
    );
  });

  afterEach(() => {
    vi.unstubAllGlobals();
  });

  it("renders the child's own log, not the parent's lane", async () => {
    backed("c-backed", "t-backed");
    show("c-backed", child);
    await vi.waitFor(() => {
      expect(body().textContent).toContain("the child's own words");
    });
  });

  it("shows the redirect composer while the job runs and posts the words to the child", async () => {
    backed("c-redirect", "t-redirect");
    show("c-redirect", child);
    const form = document.getElementById("subagent-composer") as HTMLFormElement;
    await vi.waitFor(() => {
      expect(form.classList.contains("hidden")).toBe(false);
    });
    const input = document.getElementById("subagent-composer-input") as HTMLTextAreaElement;
    input.value = "Check the tests too.";
    form.requestSubmit();
    await vi.waitFor(() => {
      expect(posts).toHaveLength(1);
    });
    expect(posts[0]?.url).toContain("/api/chats/c-redirect/subagents/child-1/prompt");
    expect(JSON.parse(posts[0]?.body ?? "{}")).toEqual({ text: "Check the tests too." });
  });

  it("hides the composer for a delegate inside the chat's session", async () => {
    const chat = "c-inline";
    const turn = "t-inline";
    seedChats({ chat, turn });
    delegate(chat, turn, "st-inline");
    show(chat, "st-inline");
    await vi.waitFor(() => {
      expect(body().textContent).toContain("delegate work");
    });
    expect(document.getElementById("subagent-composer")?.classList.contains("hidden")).toBe(true);
  });
});
