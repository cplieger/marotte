import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { signal } from "@cplieger/reactive";
import type { PageFind } from "./find-registry.js";
import type * as ModHistory from "./history.js";
import { ICON_MODEL_UI, ICON_TAB_RUN, outcomeIcon } from "./icons.js";
import { BOT_RECORD, botSetup } from "./__test-helpers__/bot-setup.js";
import type { BotSetup } from "./wire/types.gen.js";
import { iconEl } from "./icon-el.js";
import { absoluteTime } from "./relative-time.js";
import { forgetRun, noteRunChat } from "./run-store.js";
import { useSteppableClock, waitForOnClock } from "./__test-helpers__/fake-clock.js";
import { FRAME_BUDGET_MS } from "./__test-helpers__/frame-budget.js";
import { formatShortDate } from "./locale-time.js";
import { confirmText } from "./__test-helpers__/confirm-text.js";
import type { Confirmation } from "./confirm.js";
import { BUS_ENGINE_READY, emitBus } from "./bus.js";
import type { HistoryTab } from "./route-path.js";

/**
 * Cache-buster: `vi.resetModules()` does not re-evaluate a module in Browser Mode (URL-keyed module map). The `.ts`
 * extension is load-bearing: written `.js`, coverage attributes every evaluation to a file that does not exist. Only
 * the module under test is busted, so `vi.mock` still intercepts its dependencies.
 */
let bootSeq = 0;

const dispatch = vi.fn();
const skeletonTimingMock = vi.fn(() => ({ cancel: vi.fn() }));
const cancelSessions = vi.fn();
// Resolves with an outcome: openRow refreshes the list on "gone" (the retention-off 404).
const openPreviousSession = vi.fn(() => Promise.resolve("opened"));
const openRunView = vi.fn();
// Resolves with the tab outcome: a search row hands the reader to the chat's find only once the tab is open.
const openChatTab = vi.fn(() => Promise.resolve("opened"));
const openChatFindAt = vi.fn();
const searchDispatch = vi.fn(async () => ({
  matches: [],
  scanned: 0,
  matched: 0,
  truncated: false,
}));
type DeleteOutcome =
  | { status: "success"; value: undefined }
  | { status: "error"; error: { message: string; status?: number; code?: string; cause?: unknown } }
  | { status: "cancelled" };
/** A dispatch handle answering `outcome`, as the actions framework's does. */
function deleteHandle(outcome: DeleteOutcome): Promise<null | undefined> & {
  outcome: Promise<DeleteOutcome>;
} {
  return Object.assign(Promise.resolve(outcome.status === "success" ? undefined : null), {
    outcome: Promise.resolve(outcome),
  });
}
const deleted: DeleteOutcome = { status: "success", value: undefined };
const deleteChatDispatch = vi.fn(
  (_args: {
    id: string;
    impact: unknown;
    guard: { record: string; bot: boolean; specVersion?: number };
  }) => deleteHandle(deleted),
);
const { actionNotice, deleteStopsWork, descendantChatsOf } = vi.hoisted(() => ({
  actionNotice: vi.fn(),
  deleteStopsWork: vi.fn(
    (_chats: readonly { ref: string; name: string }[], _stale?: unknown) =>
      ({ text: "", impact: { chats: [] as unknown[] } }) as {
        text: string;
        impact: { chats: unknown[] };
      },
  ),
  descendantChatsOf: vi.fn((_ref: string): { ref: string; name: string }[] => []),
}));
const deleteRunDispatch = vi.fn(async () => ({ ok: true }));
const confirmMock = vi.fn(async (_q: Confirmation) => true);
const closeTab = vi.fn();
/** The pane History shows: null while it is not on screen. A signal, since the real `historyPaneTab` is a tracked
 *  read, and a fresh one per case: every re-imported module instance stays subscribed to the cell it first read. */
let historyPane = signal<HistoryTab | null>("chats");
// The real setter's no-op while History is not on screen.
const setHistoryPane = vi.fn((tab: HistoryTab) => {
  if (historyPane.peek() !== null) {
    historyPane.value = tab;
  }
});
const pushRoute = vi.fn();

vi.mock("./actions/chat.js", () => ({
  loadSessions: { dispatch, cancel: cancelSessions },
  deleteChat: { dispatch: deleteChatDispatch },
}));
// `GET /api/bots/{id}/setup`'s read, null when it failed.
const loadBotDispatch = vi.fn((_id: string): Promise<BotSetup | null> =>
  Promise.resolve(botSetup(2, 12_800)),
);
// The action's handle: the read's promise and its outcome, a null read being a failure that says nothing.
vi.mock("./actions/bots.js", () => ({
  loadBotSetup: {
    dispatch: (id: string) => {
      const read = loadBotDispatch(id);
      return Object.assign(read, {
        outcome: read.then((setup) =>
          setup === null
            ? {
                status: "error" as const,
                error: { message: "Could not read this Bot", status: 503 },
              }
            : { status: "success" as const, value: setup },
        ),
      });
    },
  },
}));
// Unmocked, these build through actions/index.js, which this suite reduces to one symbol.
vi.mock("./actions/runs.js", () => ({
  deleteRun: { dispatch: deleteRunDispatch },
}));
vi.mock("./confirm.js", () => ({ confirm: confirmMock }));
vi.mock("./roles.js", () => ({
  labelForMode: (id: string) => (id === "vibe" ? "Default" : id),
  // Present-but-inert for real-ESM linking; no case calls them.
  getActive: vi.fn(() => undefined),
  getSessions: vi.fn(() => []),
  tabStatusFor: vi.fn(() => ""),
}));
vi.mock("./actions/index.js", () => ({
  registerCleanup: vi.fn(),
  retryNetwork: (err: { code?: string }) => err.code === "network" || err.code === "timeout",
}));
vi.mock("./close-busy.js", () => ({ deleteStopsWork }));
// The refusal's impact as the real reader answers it; actions/close-impact.test.ts pins the reader.
vi.mock("./actions/close-impact.js", () => ({
  serverImpactOf: (err: { code?: string; cause?: unknown }) =>
    err.code === "close_impact_changed" ? err.cause : undefined,
}));
vi.mock("./notice-subject.js", () => ({ actionNotice }));
vi.mock("./chat.js", () => ({ openPreviousSession, openChatTab }));
// Unmocked, these build through actions/index.js, which this suite stubs to one symbol.
vi.mock("./git-status-store.js", () => ({ currentRepos: () => [] }));
vi.mock("./actions/chat-search.js", () => ({
  searchChats: { dispatch: searchDispatch, cancel: vi.fn() },
}));
// The seam is what a match row hands the transcript's find; the real module would reach the whole store surface.
vi.mock("./find-in-chat.js", () => ({ openChatFindAt }));
vi.mock("./run-view.js", () => ({ openRunView }));
// A signal, since the real `runPendingAsks` is a tracked read and the page's repaint-on-ask rides it; a plain set
// would leave the live case nothing to fire.
const asking = signal<ReadonlySet<string>>(new Set());
vi.mock("./decision-dock.js", () => ({
  runPendingAsks: (id: string) => ({
    count: asking.value.has(id) ? 1 : 0,
    asked: [],
    label: "",
  }),
}));
// Keyed by `(kind, ref)`: ids are opaque and server-minted, so a chat id is not a tab id.
const hasTab = vi.fn((_kind: string, _ref?: string) => false);
// The chat the strip shows once an open resolves: the matched one, unless a test moved the reader.
const activeChatRef = vi.fn(() => "c-redis");
// A signal, since the real `tabSetVersion` is a tracked read and the page re-derives its rows on it.
const tabsVersion = signal(0);
vi.mock("./tabs.js", () => ({
  activeChatRef,
  descendantChatsOf,
  hasTab,
  historyPaneTab: () => historyPane.value,
  setHistoryPane,
  tabSetVersion: () => tabsVersion.value,
}));
// The strip pushes the URL, never the page: a spy, so a push from this graph fails the switch cases.
vi.mock("./router.js", () => ({ pushRoute, replaceRoute: vi.fn() }));
vi.mock("./legacy-ui/skeleton.js", () => ({
  // A spy: whether the arm fires is what the settled-empty case pins.
  skeletonTiming: skeletonTimingMock,
}));
// Stubs the four leaves tool-card.ts needs, so the real glyph is tested without staging the app.
const noop = (): void => {
  /* noop */
};
vi.mock("./editor-openers.js", () => ({ openFileDiff: noop }));
// `openSpec` is for the link: Browser Mode links for real, so one missing export fails the whole file.
vi.mock("./navigate.js", () => ({
  openChange: noop,
  openAtLine: noop,
  openCallDiff: noop,
  openSpec: noop,
}));
vi.mock("./scroll.js", () => ({
  pressHold: noop,
  preserveReadingPosition: (fn: () => void) => {
    fn();
  },
}));
const chatRow = {
  session_id: "sess_chat",
  title: "A conversation",
  status: "idle",
  description: "reading files",
  updated_at: 3000,
};
const ownedRow = {
  session_id: "sess_owned",
  title: "Already open",
  status: "idle",
  chat_id: "c-existing",
  updated_at: 2000,
  record: "r-owned",
};
/** The guard a delete of `ownedRow` names: its record, as an ordinary chat. */
const owned = { record: "r-owned", bot: false };
const failedRow = {
  session_id: "sess_failed",
  title: "Went wrong",
  status: "failed",
  updated_at: 1000,
};
const runRow = {
  workflow_id: "wf_1",
  name: "feature-pipeline",
  status: "completed",
  updated_at: 2500,
};

const runAt = (status: string) => ({ ...runRow, status });

/** As `static/index.html` lays it out: the bar and two panes, each with its list container. */
const VIEW_HTML = `
  <div id="history-view">
    <nav id="history-tab-bar" aria-label="History categories">
      <button type="button" class="seg" data-history-tab="chats"><span class="seg-label">Chats</span></button>
      <button type="button" class="seg" data-history-tab="runs"><span class="seg-label">Runs</span></button>
    </nav>
    <div data-history-panel="chats"><div id="history-table" class="list-container" role="list"></div></div>
    <div data-history-panel="runs" class="hidden"><div id="history-runs" class="list-container" role="list"></div></div>
  </div>`;

function mountView(): HTMLElement {
  document.body.innerHTML = VIEW_HTML;
  return document.getElementById("history-view")!;
}

const chatsPane = (): HTMLElement => document.getElementById("history-table")!;
const runsPane = (): HTMLElement => document.getElementById("history-runs")!;
const rowOf = (key: string): HTMLElement =>
  document.querySelector<HTMLElement>(`[data-key="${key}"]`)!;
const keysIn = (pane: HTMLElement): (string | null)[] =>
  [...pane.querySelectorAll("[data-key]")].map((r) => r.getAttribute("data-key"));

/** The name lives on the open button; a role on the list item would flatten the delete button out of the tree. */
const openName = (row: Element): string | null =>
  row.querySelector("button.entry-open")?.getAttribute("aria-label") ?? null;

const openBtn = (row: Element): HTMLElement => row.querySelector<HTMLElement>("button.entry-open")!;

/**
 * The controller is a module singleton whose effect outlives the view, so each test closes the previous instance or
 * it repaints the next mount.
 */
let current: typeof ModHistory | null = null;

async function freshModule(): Promise<typeof ModHistory> {
  current = (await import(/* @vite-ignore */ `./history.ts?boot=${bootSeq}`)) as typeof ModHistory;
  return current;
}

async function render(payload: unknown): Promise<HTMLElement> {
  const view = mountView();
  dispatch.mockResolvedValue(payload);
  // The pair `showHistoryView` runs.
  const { loadHistoryView, refreshHistoryView } = await freshModule();
  loadHistoryView();
  refreshHistoryView();
  await vi.waitFor(() => {
    if (view.querySelectorAll("[data-key]").length === 0) {
      throw new Error("not rendered");
    }
  });
  return view;
}

function resetAll(): void {
  // Leaving the screen is what makes the previous case's module stop painting into this one's view.
  historyPane.value = null;
  current = null;
  vi.clearAllMocks();
  vi.resetModules();
  bootSeq++;
  hasTab.mockReturnValue(false);
  historyPane = signal<HistoryTab | null>("chats");
  asking.value = new Set();
  forgetRun("wf_1");
}

describe("history: two panes behind one bar", () => {
  beforeEach(resetAll);

  it("puts chats on the Chats pane and runs on the Runs pane, each newest first", async () => {
    await render({
      sessions: [failedRow, chatRow],
      runs: [runRow, { ...runRow, workflow_id: "wf_2", updated_at: 9000 }],
    });
    expect(keysIn(chatsPane())).toEqual(["s:sess_chat", "s:sess_failed"]);
    expect(keysIn(runsPane())).toEqual(["r:wf_2", "r:wf_1"]);
  });

  it("opens on the Chats pane, with the bar and the panels wired as a tablist", async () => {
    const view = await render({ sessions: [chatRow], runs: [runRow] });
    const bar = view.querySelector("#history-tab-bar")!;
    expect(bar.getAttribute("role")).toBe("tablist");
    const chats = bar.querySelector('[data-history-tab="chats"]')!;
    const runs = bar.querySelector('[data-history-tab="runs"]')!;
    expect(chats.classList.contains("active")).toBe(true);
    expect(chats.getAttribute("aria-selected")).toBe("true");
    expect(chats.getAttribute("aria-controls")).toBe("history-panel-chats");
    expect(runs.getAttribute("aria-selected")).toBe("false");
    // The panel half of that pairing.
    const chatsPanel = view.querySelector('[data-history-panel="chats"]')!;
    const runsPanel = view.querySelector('[data-history-panel="runs"]')!;
    expect(chatsPanel.id).toBe("history-panel-chats");
    expect(chatsPanel.getAttribute("role")).toBe("tabpanel");
    expect(chatsPanel.getAttribute("aria-labelledby")).toBe("history-tab-chats");
    expect(chatsPanel.classList.contains("hidden")).toBe(false);
    expect(runsPanel.classList.contains("hidden")).toBe(true);
  });

  it("switches panes from the bar through the pane setter, and pushes no URL of its own", async () => {
    const view = await render({ sessions: [chatRow], runs: [runRow] });
    view.querySelector<HTMLElement>('[data-history-tab="runs"]')!.click();
    expect(view.querySelector('[data-history-panel="runs"]')!.classList.contains("hidden")).toBe(
      false,
    );
    expect(view.querySelector('[data-history-panel="chats"]')!.classList.contains("hidden")).toBe(
      true,
    );
    expect(view.querySelector('[data-history-tab="runs"]')!.getAttribute("aria-selected")).toBe(
      "true",
    );
    expect(setHistoryPane).toHaveBeenCalledWith("runs");
    expect(pushRoute).not.toHaveBeenCalled();
  });

  it("re-selecting the active pane pushes nothing", async () => {
    const view = await render({ sessions: [chatRow], runs: [runRow] });
    view.querySelector<HTMLElement>('[data-history-tab="chats"]')!.click();
    expect(pushRoute).not.toHaveBeenCalled();
  });

  it("paints Runs on the first paint when History is shown on Runs, without a push", async () => {
    const view = mountView();
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [runRow] });
    const { loadHistoryView } = await freshModule();
    // Before the page is wired, as a deep link to /history/runs does.
    historyPane.value = "runs";
    loadHistoryView();
    expect(view.querySelector('[data-history-panel="runs"]')!.classList.contains("hidden")).toBe(
      false,
    );
    expect(pushRoute).not.toHaveBeenCalled();
  });

  it("shows Chats when History is shown on Chats after it left on Runs", async () => {
    const view = await render({ sessions: [chatRow], runs: [runRow] });
    historyPane.value = "chats";
    view.querySelector<HTMLElement>('[data-history-tab="runs"]')!.click();
    expect(view.querySelector('[data-history-panel="runs"]')!.classList.contains("hidden")).toBe(
      false,
    );

    historyPane.value = null;
    historyPane.value = "chats";

    expect(view.querySelector('[data-history-panel="chats"]')!.classList.contains("hidden")).toBe(
      false,
    );
    expect(view.querySelector('[data-history-panel="runs"]')!.classList.contains("hidden")).toBe(
      true,
    );
    expect(view.querySelector('[data-history-tab="chats"]')!.getAttribute("aria-selected")).toBe(
      "true",
    );
  });

  it("keeps the kind chips and the status word off the row", async () => {
    // One kind per pane, so no chip; a run's state is the mark in its leading slot.
    await render({ sessions: [chatRow, failedRow], runs: [runRow] });
    const rows = [...document.querySelectorAll("[data-key]")].map((r) => r.textContent).join(" ");
    expect(rows).not.toContain("Run");
    expect(rows).not.toContain("Chat");
    expect(rows).not.toContain("failed");
    expect(rows).not.toContain("completed");
    expect(rows).not.toContain("idle");
  });
});

describe("history: off screen", () => {
  beforeEach(resetAll);

  it("fetches and paints nothing when its first load lands after the reader left", async () => {
    const view = mountView();
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [runRow] });
    const { loadHistoryView, refreshHistoryView } = await freshModule();
    // The reader left while the page's module was still loading: the pair runs with History gone.
    historyPane.value = null;
    loadHistoryView();
    refreshHistoryView();
    await new Promise((r) => setTimeout(r, 0));

    expect(dispatch, "no list read").not.toHaveBeenCalled();
    const before = chatsPane().innerHTML;
    tabsVersion.value++;
    await new Promise((r) => setTimeout(r, 0));
    expect(chatsPane().innerHTML, "a tab change repaints nothing").toBe(before);
    expect(view.querySelectorAll("[data-key]")).toHaveLength(0);
  });
});

describe("history: opening a row", () => {
  beforeEach(resetAll);

  it("opens an already-owned session as its existing chat", async () => {
    await render({ sessions: [ownedRow], runs: [] });
    openBtn(rowOf("s:sess_owned")).click();
    expect(openPreviousSession).toHaveBeenCalledWith(
      expect.objectContaining({ chat_id: "c-existing" }),
    );
    expect(openRunView).not.toHaveBeenCalled();
  });

  it("drops the row by refreshing when the reopen says the chat is GONE", async () => {
    // Retention off and the conversation deleted since the fetch: "gone" re-fetches, and the server's list drops the row.
    openPreviousSession.mockResolvedValueOnce("gone");
    await render({ sessions: [ownedRow], runs: [] });
    const before = dispatch.mock.calls.length;
    openBtn(rowOf("s:sess_owned")).click();
    await vi.waitFor(() => {
      expect(dispatch.mock.calls.length).toBeGreaterThan(before);
    });
  });

  it("leaves the list alone when the reopen merely failed", async () => {
    // A network failure is not the ephemeral case: the row may be live, so the list does not churn.
    openPreviousSession.mockResolvedValueOnce("failed");
    await render({ sessions: [ownedRow], runs: [] });
    const before = dispatch.mock.calls.length;
    openBtn(rowOf("s:sess_owned")).click();
    await new Promise((r) => setTimeout(r, 0));
    expect(dispatch.mock.calls.length).toBe(before);
  });

  it("routes a run to the read-only run view, never to a chat", async () => {
    // The third argument is the parent chat for the run's tab. Parentlessness is not passed: the composition root reads
    // it from the run store, since a chat-parented run whose chat tab is closed has an empty Parent.
    await render({ sessions: [chatRow], runs: [runRow] });
    openBtn(rowOf("r:wf_1")).click();
    expect(openRunView).toHaveBeenCalledWith("wf_1", "feature-pipeline", "");
    expect(openPreviousSession).not.toHaveBeenCalled();
  });

  it("hands over the launching chat so an agent-launched run nests under it", async () => {
    const parented = { ...runRow, parent_chat_id: "c-launcher" };
    await render({ sessions: [], runs: [parented] });
    openBtn(rowOf("r:wf_1")).click();
    // The chat id nests the run's tab under its conversation; `openRunView` resolves it to a tab id.
    expect(openRunView).toHaveBeenCalledWith("wf_1", "feature-pipeline", "c-launcher");
  });

  it("offers a Retry on load failure instead of an empty state, on both panes", async () => {
    const view = mountView();
    dispatch.mockResolvedValue(null);
    const { loadHistoryView, refreshHistoryView } = await freshModule();
    loadHistoryView();
    refreshHistoryView();
    await vi.waitFor(() => {
      if (view.querySelectorAll(".history-error").length < 2) {
        throw new Error("no error state");
      }
    });
    expect(chatsPane().querySelector(".list-empty")?.textContent).not.toContain("No previous");
    expect(runsPane().querySelector(".list-empty")?.textContent).not.toContain("No previous");
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [] });
    chatsPane().querySelector<HTMLElement>("button")!.click();
    await vi.waitFor(() => {
      if (chatsPane().querySelector("[data-key]") === null) {
        throw new Error("retry did not re-fetch");
      }
    });
  });

  async function failReload(): Promise<void> {
    await render({ sessions: [chatRow], runs: [runRow] });
    dispatch.mockResolvedValue(null);
    current!.refreshHistoryView();
    await vi.waitFor(() => {
      if (document.querySelectorAll(".history-error").length < 2) {
        throw new Error("no error state");
      }
    });
  }

  it("keeps a failed reload's Retry on both panes when the tab set changes", async () => {
    await failReload();
    tabsVersion.value++;
    expect(chatsPane().querySelector(".history-error")).not.toBeNull();
    expect(runsPane().querySelector(".history-error")).not.toBeNull();
    expect(document.querySelector("[data-key]")).toBeNull();
  });

  it("keeps a failed reload's Retry on the Runs pane when the filter is typed", async () => {
    await failReload();
    historyPane.value = "runs";
    await openFind();
    const input = document.getElementById("hist-run-search-input") as HTMLInputElement;
    input.value = "feature";
    // Enter runs the filter in this tick, so the pane is read after its render.
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    expect(runsPane().querySelector(".history-error")).not.toBeNull();
    expect(runsPane().querySelector("[data-key]")).toBeNull();
  });
});

// The server answers 200 with an empty list whether it read nothing or failed, so `sessions_state` / `runs_state`
// separate the two, per list.

describe("history: which empty state each pane shows", () => {
  beforeEach(resetAll);

  async function emptyTexts(payload: unknown): Promise<{ chats: string; runs: string }> {
    mountView();
    dispatch.mockResolvedValue(payload);
    const { loadHistoryView, refreshHistoryView } = await freshModule();
    loadHistoryView();
    refreshHistoryView();
    await vi.waitFor(() => {
      if (
        chatsPane().querySelector(".list-empty") === null ||
        runsPane().querySelector(".list-empty") === null
      ) {
        throw new Error("no empty state");
      }
    });
    return { chats: chatsPane().textContent ?? "", runs: runsPane().textContent ?? "" };
  }

  it("claims nothing to resume only when BOTH reads succeeded", async () => {
    const t = await emptyTexts({
      sessions: [],
      runs: [],
      sessions_state: "ready",
      runs_state: "ready",
    });
    expect(t.chats).toBe("No previous conversations in this workspace.");
    expect(t.runs).toBe("No previous workflow runs in this workspace.");
  });

  it("says the read failed rather than claiming the workspace is empty", async () => {
    const t = await emptyTexts({
      sessions: [],
      runs: [],
      sessions_state: "unavailable",
      runs_state: "unavailable",
    });
    expect(t.chats).toBe("Could not read previous conversations.");
    expect(t.runs).toBe("Could not read workflow runs.");
  });

  it("names WHICH list failed when only one did, on its own pane", async () => {
    const chats = await emptyTexts({
      sessions: [],
      runs: [],
      sessions_state: "unavailable",
      runs_state: "ready",
    });
    expect(chats.chats).toBe("Could not read previous conversations.");
    expect(chats.runs).toBe("No previous workflow runs in this workspace.");

    const runs = await emptyTexts({
      sessions: [],
      runs: [],
      sessions_state: "ready",
      runs_state: "unavailable",
    });
    expect(runs.chats).toBe("No previous conversations in this workspace.");
    expect(runs.runs).toBe("Could not read workflow runs.");
  });

  // The verdict is all the wire carries (the server logs the cause), so copy naming a cause would invent one.
  it("names no cause in any of the four states", async () => {
    const all = [
      await emptyTexts({ sessions: [], runs: [], sessions_state: "ready", runs_state: "ready" }),
      await emptyTexts({
        sessions: [],
        runs: [],
        sessions_state: "unavailable",
        runs_state: "unavailable",
      }),
      await emptyTexts({
        sessions: [],
        runs: [],
        sessions_state: "unavailable",
        runs_state: "ready",
      }),
      await emptyTexts({
        sessions: [],
        runs: [],
        sessions_state: "ready",
        runs_state: "unavailable",
      }),
    ]
      .map((t) => `${t.chats} ${t.runs}`)
      .join(" ")
      .toLowerCase();

    expect(all).not.toContain("account");
    expect(all).not.toContain("entitle");
    expect(all).not.toContain("permission");
    expect(all).not.toContain("expire");
    expect(all).not.toContain("connect");
    expect(all).not.toContain("sign in");
  });
});

describe("history: chats already open in a tab here", () => {
  beforeEach(resetAll);

  it("drops a tagged session whose chat is open here", async () => {
    hasTab.mockImplementation((_kind: string, ref?: string) => ref === "c-existing");
    await render({ sessions: [chatRow, ownedRow], runs: [] });
    expect(document.querySelector('[data-key="s:sess_owned"]')).toBeNull();
    // Only that row goes.
    expect(keysIn(chatsPane())).toEqual(["s:sess_chat"]);
    expect(hasTab).toHaveBeenCalledWith("chat", "c-existing");
  });

  it("keeps a tagged session whose chat is NOT open here", async () => {
    // Owned but closed is what this page is for: reopening it.
    await render({ sessions: [ownedRow], runs: [] });
    expect(document.querySelector('[data-key="s:sess_owned"]')).not.toBeNull();
  });

  it("never asks the tab store about an unowned session", async () => {
    // No `chat_id`: no marotte chat owns it, so it can be no tab.
    await render({ sessions: [chatRow], runs: [] });
    expect(document.querySelector('[data-key="s:sess_chat"]')).not.toBeNull();
    expect(hasTab).not.toHaveBeenCalled();
  });
});

describe("history: a Bot with no stored session", () => {
  beforeEach(resetAll);

  const botA = {
    session_id: "",
    chat_id: "c-bot-a",
    title: "CI watcher",
    updated_at: 2600,
    bot: true,
    record: BOT_RECORD,
  };
  const botB = {
    session_id: "",
    chat_id: "c-bot-b",
    title: "Inbox",
    updated_at: 2400,
    bot: true,
    record: BOT_RECORD,
  };

  it("keys each by its chat, so two render as two rows and a reload keeps both", async () => {
    await render({ sessions: [chatRow, botA, botB], runs: [] });
    expect(keysIn(chatsPane())).toEqual(["s:sess_chat", "b:c-bot-a", "b:c-bot-b"]);

    const before = dispatch.mock.calls.length;
    current!.refreshHistoryView();
    await vi.waitFor(() => {
      expect(dispatch.mock.calls.length).toBeGreaterThan(before);
    });
    await new Promise((r) => setTimeout(r, 0));
    expect(keysIn(chatsPane())).toEqual(["s:sess_chat", "b:c-bot-a", "b:c-bot-b"]);
  });

  it("opens the Bot's chat through the reopen door", async () => {
    await render({ sessions: [botA, botB], runs: [] });
    openBtn(rowOf("b:c-bot-b")).click();
    expect(openPreviousSession).toHaveBeenCalledTimes(1);
    expect(openPreviousSession).toHaveBeenCalledWith(
      expect.objectContaining({ chat_id: "c-bot-b", session_id: "" }),
    );
  });

  it("deletes the Bot by its chat id", async () => {
    await render({ sessions: [botA, botB], runs: [] });
    rowOf("b:c-bot-a").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    });
    expect(deleteChatDispatch.mock.calls[0]?.[0].id).toBe("c-bot-a");
  });

  it("states a failed conversation read above the Bot rows it could still list", async () => {
    await render({
      sessions: [botA],
      runs: [],
      sessions_state: "unavailable",
      runs_state: "ready",
    });
    const pane = chatsPane();
    expect(keysIn(pane)).toEqual(["b:c-bot-a"]);
    expect(pane.querySelectorAll(".list-empty")).toHaveLength(0);
    const status = pane.previousElementSibling;
    expect(status?.getAttribute("role")).toBe("status");
    expect(status?.textContent).toBe("Could not read previous conversations.");

    const before = dispatch.mock.calls.length;
    current!.refreshHistoryView();
    await vi.waitFor(() => {
      expect(dispatch.mock.calls.length).toBeGreaterThan(before);
    });
    await new Promise((r) => setTimeout(r, 0));
    expect(keysIn(pane)).toEqual(["b:c-bot-a"]);
    expect(document.querySelectorAll(".history-status")).toHaveLength(1);
  });

  it("drops the failure line once the conversation read recovers", async () => {
    await render({
      sessions: [botA],
      runs: [],
      sessions_state: "unavailable",
      runs_state: "ready",
    });
    expect(chatsPane().previousElementSibling?.getAttribute("role")).toBe("status");

    dispatch.mockResolvedValue({
      sessions: [botA],
      runs: [],
      sessions_state: "ready",
      runs_state: "ready",
    });
    current!.refreshHistoryView();
    await vi.waitFor(() => {
      expect(chatsPane().previousElementSibling).toBeNull();
    });
    expect(keysIn(chatsPane())).toEqual(["b:c-bot-a"]);
  });

  it("states no failure over the rows of a read that succeeded", async () => {
    await render({ sessions: [botA], runs: [], sessions_state: "ready", runs_state: "ready" });
    const pane = chatsPane();
    expect(keysIn(pane)).toEqual(["b:c-bot-a"]);
    expect(pane.querySelectorAll(".list-empty")).toHaveLength(0);
  });

  it("hides an open Bot's row", async () => {
    hasTab.mockImplementation((_kind: string, ref?: string) => ref === "c-bot-a");
    await render({ sessions: [botA, botB], runs: [] });
    expect(keysIn(chatsPane())).toEqual(["b:c-bot-b"]);
  });
});

describe("history: a Bot's row", () => {
  beforeEach(() => {
    resetAll();
    confirmMock.mockResolvedValue(true);
    deleteChatDispatch.mockImplementation(() => deleteHandle(deleted));
    deleteStopsWork.mockImplementation(() => ({ text: "", impact: { chats: [] } }));
    descendantChatsOf.mockImplementation(() => []);
    loadBotDispatch.mockImplementation(() => Promise.resolve(botSetup(2, 12_800)));
  });

  const botSession = {
    session_id: "sess_bot",
    chat_id: "c-bot",
    title: "Release watcher",
    status: "idle",
    updated_at: 2800,
    bot: true,
    record: BOT_RECORD,
    model: "model-a-5",
    current_mode_id: "bot",
    turn_count: 128,
    credits: 3,
  };
  const botRecord = {
    session_id: "",
    chat_id: "c-bot-r",
    title: "Weekly report",
    updated_at: 2400,
    bot: true,
    record: BOT_RECORD,
  };
  const sub = (key: string): string | undefined =>
    rowOf(key).querySelector(".entry-sub")?.textContent ?? undefined;
  const glyphOf = (key: string): Element | null | undefined =>
    rowOf(key).querySelector(".entry-lead")?.firstElementChild;
  const tagOf = (key: string): HTMLElement | null =>
    rowOf(key).querySelector<HTMLElement>(".bot-tag");

  it("puts Bot first among a session row's facts, with no mode label", async () => {
    await render({ sessions: [botSession], runs: [] });
    expect(sub("s:sess_bot")).toBe("Bot · model-a-5 · 128 turns · 3.00 cr");
  });

  it("states Bot alone on a record row, which carries no other fact", async () => {
    await render({ sessions: [botRecord], runs: [] });
    expect(sub("b:c-bot-r")).toBe("Bot");
  });

  it("puts Bot before the agent's own description", async () => {
    await render({ sessions: [{ ...botSession, description: "watching releases" }], runs: [] });
    expect(sub("s:sess_bot")).toBe("Bot · watching releases");
  });

  it("leads a session row and a record row with the Bot glyph, and tags the name", async () => {
    await render({ sessions: [botSession, botRecord, ownedRow], runs: [] });
    for (const key of ["s:sess_bot", "b:c-bot-r"]) {
      const glyph = glyphOf(key);
      expect(glyph?.tagName.toLowerCase(), key).toBe("svg");
      expect(glyph?.innerHTML, `${key}: the model pill's bot icon`).toBe(
        iconEl(ICON_MODEL_UI).innerHTML,
      );
      const tag = tagOf(key);
      expect(tag?.textContent, key).toBe("Bot");
      expect(tag?.getAttribute("aria-hidden"), key).toBe("true");
      expect(tag?.previousElementSibling, `${key}: after the title`).toBe(
        rowOf(key).querySelector(".entry-title"),
      );
    }
    expect(openName(rowOf("s:sess_bot")), "the name stays the row's title").toBe(
      "Open Release watcher",
    );
    expect(rowOf("s:sess_owned").querySelector(".entry-lead"), "a chat has no lead").toBeNull();
    expect(tagOf("s:sess_owned"), "nor a tag").toBeNull();
  });

  it("describes a Bot's Open button with the row's facts, which say it is a Bot", async () => {
    await render({ sessions: [botSession, botRecord], runs: [] });
    const describedBy = (key: string): string =>
      (openBtn(rowOf(key)).getAttribute("aria-describedby") ?? "")
        .split(" ")
        .filter((id) => id !== "")
        .map((id) => document.getElementById(id)?.textContent ?? `<missing ${id}>`)
        .join(" ");
    expect(openName(rowOf("s:sess_bot"))).toBe("Open Release watcher");
    expect(describedBy("s:sess_bot")).toBe("Bot · model-a-5 · 128 turns · 3.00 cr");
    expect(openName(rowOf("b:c-bot-r"))).toBe("Open Weekly report");
    expect(describedBy("b:c-bot-r")).toBe("Bot");
  });

  it("asks before deleting, naming the Bot's rules and its memory file, then deletes it", async () => {
    await render({ sessions: [botRecord], runs: [{ ...runRow, parent_chat_id: "c-bot-r" }] });
    rowOf("b:c-bot-r").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    });
    expect(loadBotDispatch).toHaveBeenCalledWith("c-bot-r");
    expect(confirmMock).toHaveBeenCalledWith({
      title: "Delete this Bot?",
      body: '"Weekly report" and its stored history are removed for good. Deleting removes this Bot\'s 2 rules and anything in its memory folder, including a memory file of 12.5 KB when last read. It also deletes every workflow run it started, 1 when last listed.',
      confirmLabel: "Delete",
      variant: "destructive",
    });
    expect(deleteChatDispatch.mock.calls[0]?.[0]).toEqual({
      id: "c-bot-r",
      impact: { chats: [] },
      guard: { record: BOT_RECORD, bot: true, specVersion: 1 },
    });
  });

  it("asks again with the new count when the Bot changed before the delete, then deletes at its new version", async () => {
    const changed = botSetup(3, null);
    loadBotDispatch
      .mockImplementationOnce(() => Promise.resolve(botSetup(1, null)))
      .mockImplementationOnce(() =>
        Promise.resolve({ ...changed, bot: { ...changed.bot!, spec_version: 2 } }),
      );
    deleteChatDispatch
      .mockImplementationOnce(() =>
        deleteHandle({
          status: "error",
          error: { message: "changed", status: 409, code: "bot_changed" },
        }),
      )
      .mockImplementationOnce(() => deleteHandle(deleted));
    await render({ sessions: [botRecord], runs: [] });
    rowOf("b:c-bot-r").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(2);
    });
    expect(confirmMock.mock.calls.map((c) => c[0].body)).toEqual([
      '"Weekly report" and its stored history are removed for good. Deleting removes this Bot\'s 1 rule and anything in its memory folder. It also deletes every workflow run it started, none when last listed.',
      "This Bot changed since you were asked. Deleting removes this Bot's 3 rules and anything in its memory folder.",
    ]);
    expect(deleteChatDispatch.mock.calls.map((c) => c[0].guard.specVersion)).toEqual([1, 2]);
  });

  it("still asks when the Bot cannot be read, naming what goes without numbers, then deletes it", async () => {
    loadBotDispatch.mockImplementation(() => Promise.resolve(null));
    await render({ sessions: [botSession], runs: [] });
    rowOf("s:sess_bot").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    });
    expect(loadBotDispatch).toHaveBeenCalledTimes(1);
    expect(confirmMock).toHaveBeenCalledWith({
      title: "Delete this Bot?",
      body: '"Release watcher" and its stored history are removed for good. Deleting also removes this Bot\'s rules and anything in its memory folder. It also deletes every workflow run it started, none when last listed.',
      confirmLabel: "Delete",
      variant: "destructive",
    });
    expect(
      deleteChatDispatch.mock.calls[0]?.[0],
      "the record alone, with no version it did not read",
    ).toEqual({
      id: "c-bot",
      impact: { chats: [] },
      guard: { record: BOT_RECORD, bot: true },
    });
  });

  it("asks only for the last Delete pressed when an earlier Bot's read answers after it", async () => {
    const digest = { ...botRecord, chat_id: "c-bot-d", title: "Digest", updated_at: 2300 };
    const reads = new Map<string, (s: BotSetup) => void>();
    loadBotDispatch.mockImplementation(
      (id: string) => new Promise<BotSetup | null>((r) => reads.set(id, r)),
    );
    let answerDigest = (_yes: boolean): void => undefined;
    confirmMock.mockImplementation(() => new Promise<boolean>((r) => (answerDigest = r)));
    await render({ sessions: [botRecord, digest], runs: [] });
    rowOf("b:c-bot-r").querySelector<HTMLElement>("[data-history-delete]")!.click();
    rowOf("b:c-bot-d").querySelector<HTMLElement>("[data-history-delete]")!.click();
    expect([...reads.keys()]).toEqual(["c-bot-r", "c-bot-d"]);
    reads.get("c-bot-d")?.(botSetup(1, null));
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(1);
    });
    reads.get("c-bot-r")?.(botSetup(2, 12_800));
    await new Promise((r) => setTimeout(r, 0));
    expect(confirmMock, "Weekly report's late read asks nothing").toHaveBeenCalledTimes(1);
    expect(confirmMock.mock.calls[0]?.[0].body).toBe(
      '"Digest" and its stored history are removed for good. Deleting removes this Bot\'s 1 rule and anything in its memory folder. It also deletes every workflow run it started, none when last listed.',
    );
    answerDigest(true);
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    });
    await new Promise((r) => setTimeout(r, 0));
    expect(deleteChatDispatch.mock.calls.map((c) => (c[0] as { id: string }).id)).toEqual([
      "c-bot-d",
    ]);
  });

  /** A delete dispatch whose outcome waits for its `answer`. */
  function heldDelete(): {
    handle: ReturnType<typeof deleteHandle>;
    answer: (o: DeleteOutcome) => void;
  } {
    let answer = (_o: DeleteOutcome): void => undefined;
    const outcome = new Promise<DeleteOutcome>((r) => (answer = r));
    const handle = Object.assign(Promise.resolve(null), { outcome });
    return { handle, answer };
  }
  const digest = { ...botRecord, chat_id: "c-bot-d", title: "Digest", updated_at: 2300 };
  const pressDelete = (key: string): void => {
    rowOf(key).querySelector<HTMLElement>("[data-history-delete]")!.click();
  };
  const tick = (): Promise<void> => new Promise((r) => setTimeout(r, 0));

  it.each([
    ["bot_changed", { message: "changed", status: 409, code: "bot_changed" }],
    [
      "close_impact_changed",
      { message: "changed", status: 409, code: "close_impact_changed", cause: { chats: [] } },
    ],
  ])(
    "asks nothing for an earlier Bot whose %s answer lands while a later Delete asks",
    async (_name, error) => {
      const held = heldDelete();
      deleteChatDispatch.mockImplementationOnce(() => held.handle);
      let answerDigest = (_yes: boolean): void => undefined;
      confirmMock
        .mockImplementationOnce(() => Promise.resolve(true))
        .mockImplementationOnce(() => new Promise<boolean>((r) => (answerDigest = r)));
      await render({ sessions: [botRecord, digest], runs: [] });
      pressDelete("b:c-bot-r");
      await vi.waitFor(() => {
        expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
      });
      pressDelete("b:c-bot-d");
      await vi.waitFor(() => {
        expect(confirmMock).toHaveBeenCalledTimes(2);
      });
      held.answer({ status: "error", error });
      await tick();
      await tick();
      expect(
        confirmMock,
        "Weekly report's conflict asks nothing over Digest",
      ).toHaveBeenCalledTimes(2);
      expect(loadBotDispatch.mock.calls.map((c) => c[0])).toEqual(["c-bot-r", "c-bot-d"]);
      answerDigest(true);
      await vi.waitFor(() => {
        expect(deleteChatDispatch).toHaveBeenCalledTimes(2);
      });
      expect(deleteChatDispatch.mock.calls.map((c) => c[0].id)).toEqual(["c-bot-r", "c-bot-d"]);
    },
  );

  it("asks nothing for an earlier Bot whose re-read after a conflict lands while a later Delete asks", async () => {
    deleteChatDispatch.mockImplementationOnce(() =>
      deleteHandle({
        status: "error",
        error: { message: "changed", status: 409, code: "bot_changed" },
      }),
    );
    let rereadWeekly = (_s: BotSetup | null): void => undefined;
    loadBotDispatch
      .mockImplementationOnce(() => Promise.resolve(botSetup(1, null)))
      .mockImplementationOnce(() => new Promise<BotSetup | null>((r) => (rereadWeekly = r)))
      .mockImplementationOnce(() => Promise.resolve(botSetup(2, null)));
    let answerDigest = (_yes: boolean): void => undefined;
    confirmMock
      .mockImplementationOnce(() => Promise.resolve(true))
      .mockImplementationOnce(() => new Promise<boolean>((r) => (answerDigest = r)));
    await render({ sessions: [botRecord, digest], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(loadBotDispatch).toHaveBeenCalledTimes(2);
    });
    pressDelete("b:c-bot-d");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(2);
    });
    rereadWeekly(botSetup(3, null));
    await tick();
    await tick();
    expect(confirmMock.mock.calls.map((c) => c[0].body)).toEqual([
      '"Weekly report" and its stored history are removed for good. Deleting removes this Bot\'s 1 rule and anything in its memory folder. It also deletes every workflow run it started, none when last listed.',
      '"Digest" and its stored history are removed for good. Deleting removes this Bot\'s 2 rules and anything in its memory folder. It also deletes every workflow run it started, none when last listed.',
    ]);
    answerDigest(false);
    await tick();
    expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
  });

  it("asks again when the toast's Retry meets a Bot changed since the confirm", async () => {
    deleteChatDispatch
      .mockImplementationOnce(() =>
        deleteHandle({ status: "error", error: { message: "offline", code: "network" } }),
      )
      .mockImplementationOnce(() =>
        deleteHandle({
          status: "error",
          error: { message: "changed", status: 409, code: "bot_changed" },
        }),
      )
      .mockImplementationOnce(() => deleteHandle(deleted));
    const changed = botSetup(3, null);
    loadBotDispatch
      .mockImplementationOnce(() => Promise.resolve(botSetup(1, null)))
      .mockImplementationOnce(() =>
        Promise.resolve({ ...changed, bot: { ...changed.bot!, spec_version: 2 } }),
      );
    await render({ sessions: [botRecord], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(actionNotice).toHaveBeenCalledTimes(1);
    });
    const retry = actionNotice.mock.calls[0]?.[3] as { onClick: () => void } | undefined;
    expect(retry, "a network failure offers Retry").toBeDefined();
    retry?.onClick();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(3);
    });
    expect(confirmMock.mock.calls.map((c) => c[0].body).at(-1)).toBe(
      "This Bot changed since you were asked. Deleting removes this Bot's 3 rules and anything in its memory folder.",
    );
    expect(deleteChatDispatch.mock.calls.map((c) => c[0].guard.specVersion)).toEqual([1, 1, 2]);
  });

  it("asks nothing for a Bot whose read lands after a run's Delete was pressed", async () => {
    let readWeekly = (_s: BotSetup | null): void => undefined;
    loadBotDispatch.mockImplementationOnce(
      () => new Promise<BotSetup | null>((r) => (readWeekly = r)),
    );
    let answerRun = (_yes: boolean): void => undefined;
    confirmMock.mockImplementationOnce(() => new Promise<boolean>((r) => (answerRun = r)));
    await render({ sessions: [botRecord], runs: [runRow] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(loadBotDispatch).toHaveBeenCalledTimes(1);
    });
    pressDelete("r:wf_1");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(1);
    });
    readWeekly(botSetup(1, null));
    await tick();
    await tick();
    expect(confirmMock.mock.calls.map((c) => c[0].title)).toEqual(["Delete this run?"]);
    answerRun(true);
    await vi.waitFor(() => {
      expect(deleteRunDispatch).toHaveBeenCalledWith("wf_1");
    });
    expect(deleteChatDispatch).not.toHaveBeenCalled();
  });

  it("deletes no run whose confirm a later Delete took over", async () => {
    let answerRun = (_yes: boolean): void => undefined;
    confirmMock
      .mockImplementationOnce(() => new Promise<boolean>((r) => (answerRun = r)))
      .mockImplementationOnce(() => new Promise<boolean>(() => undefined));
    await render({ sessions: [botRecord], runs: [runRow] });
    pressDelete("r:wf_1");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(1);
    });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(2);
    });
    answerRun(true);
    await tick();
    expect(deleteRunDispatch).not.toHaveBeenCalled();
  });

  it("deletes no Bot whose confirm a later Delete took over", async () => {
    let answerWeekly = (_yes: boolean): void => undefined;
    confirmMock
      .mockImplementationOnce(() => new Promise<boolean>((r) => (answerWeekly = r)))
      .mockImplementationOnce(() => new Promise<boolean>(() => undefined));
    await render({ sessions: [botRecord], runs: [runRow] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(1);
    });
    pressDelete("r:wf_1");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(2);
    });
    answerWeekly(true);
    await tick();
    await tick();
    expect(deleteChatDispatch).not.toHaveBeenCalled();
  });

  it("names the Bot by the name its read answered, with the version it sends", async () => {
    loadBotDispatch.mockImplementationOnce(() =>
      Promise.resolve(botSetup(1, null, false, "Payroll")),
    );
    await render({ sessions: [botRecord], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    });
    expect(confirmMock.mock.calls[0]?.[0].body).toBe(
      '"Payroll" and its stored history are removed for good. Deleting removes this Bot\'s 1 rule and anything in its memory folder. It also deletes every workflow run it started, none when last listed.',
    );
  });

  it("says the runs it deletes could not be listed when the run inventory was unavailable", async () => {
    await render({
      sessions: [botRecord],
      runs: [],
      sessions_state: "ready",
      runs_state: "unavailable",
    });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(1);
    });
    expect(confirmMock.mock.calls[0]?.[0].body).toBe(
      '"Weekly report" and its stored history are removed for good. Deleting removes this Bot\'s 2 rules and anything in its memory folder, including a memory file of 12.5 KB when last read. It also deletes every workflow run it started, which marotte could not list.',
    );
  });

  it("refreshes the page when the toast's Retry deletes the Bot", async () => {
    deleteChatDispatch
      .mockImplementationOnce(() =>
        deleteHandle({ status: "error", error: { message: "offline", code: "network" } }),
      )
      .mockImplementationOnce(() => deleteHandle(deleted));
    await render({ sessions: [botRecord], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(actionNotice).toHaveBeenCalledTimes(1);
    });
    const before = dispatch.mock.calls.length;
    (actionNotice.mock.calls[0]?.[3] as { onClick: () => void }).onClick();
    await vi.waitFor(() => {
      expect(dispatch.mock.calls.length, "the page re-read its inventory").toBeGreaterThan(before);
    });
  });

  it("says nothing was deleted when another record now holds the Bot's id", async () => {
    deleteChatDispatch.mockImplementationOnce(() =>
      deleteHandle({
        status: "error",
        error: { message: "replaced", status: 409, code: "chat_replaced" },
      }),
    );
    await render({ sessions: [botRecord], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(actionNotice).toHaveBeenCalledTimes(1);
    });
    expect(actionNotice.mock.calls[0]?.[1]).toBe(
      "Another chat now holds this Bot's place, so nothing was deleted.",
    );
    expect(confirmMock, "no second question").toHaveBeenCalledTimes(1);
    expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
  });

  // A record no longer at its id is gone, not replaced, and the notice says which.
  it("says the Bot was deleted elsewhere when no record is left at its id", async () => {
    deleteChatDispatch.mockImplementationOnce(() =>
      deleteHandle({
        status: "error",
        error: { message: "gone", status: 409, code: "chat_not_found" },
      }),
    );
    await render({ sessions: [botRecord], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(actionNotice).toHaveBeenCalledTimes(1);
    });
    expect(actionNotice.mock.calls[0]?.[1]).toBe(
      "This Bot was deleted elsewhere, so nothing was deleted.",
    );
    expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
  });

  // The guard is pinned to the record the person pressed: a re-read showing another record at the id deletes nothing.
  it("deletes nothing when a bot_changed re-read finds another record at the Bot's id", async () => {
    loadBotDispatch
      .mockImplementationOnce(() => Promise.resolve(botSetup(1, null)))
      .mockImplementationOnce(() =>
        Promise.resolve({ ...botSetup(1, null), record: "r-ffffffffffffffffffffffff" }),
      );
    deleteChatDispatch.mockImplementationOnce(() =>
      deleteHandle({
        status: "error",
        error: { message: "changed", status: 409, code: "bot_changed" },
      }),
    );
    await render({ sessions: [botRecord], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(actionNotice).toHaveBeenCalledTimes(1);
    });
    expect(actionNotice.mock.calls[0]?.[1]).toBe(
      "Another chat now holds this Bot's place, so nothing was deleted.",
    );
    expect(confirmMock, "no second question").toHaveBeenCalledTimes(1);
    expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
  });

  // A re-read that fails says nothing about the record, so the next send keeps it and drops only the version.
  it("keeps the record guard when the bot_changed re-read fails", async () => {
    loadBotDispatch
      .mockImplementationOnce(() => Promise.resolve(botSetup(1, null)))
      .mockImplementationOnce(() => Promise.resolve(null));
    deleteChatDispatch
      .mockImplementationOnce(() =>
        deleteHandle({
          status: "error",
          error: { message: "changed", status: 409, code: "bot_changed" },
        }),
      )
      .mockImplementationOnce(() => deleteHandle(deleted));
    await render({ sessions: [botRecord], runs: [] });
    pressDelete("b:c-bot-r");
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(2);
    });
    expect(deleteChatDispatch.mock.calls.map((c) => c[0].guard)).toEqual([
      { record: BOT_RECORD, bot: true, specVersion: 1 },
      { record: BOT_RECORD, bot: true },
    ]);
  });

  // Every delete names the record and kind the row showed at the press, ordinary chats too, and a Retry sends them again.
  it("sends a conversation's pressed record and kind, and the toast's Retry re-sends only those", async () => {
    deleteChatDispatch
      .mockImplementationOnce(() =>
        deleteHandle({ status: "error", error: { message: "offline", code: "network" } }),
      )
      .mockImplementationOnce(() => deleteHandle(deleted));
    await render({ sessions: [ownedRow], runs: [] });
    pressDelete("s:sess_owned");
    await vi.waitFor(() => {
      expect(actionNotice).toHaveBeenCalledTimes(1);
    });
    (actionNotice.mock.calls[0]?.[3] as { onClick: () => void }).onClick();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(2);
    });
    expect(deleteChatDispatch.mock.calls.map((c) => c[0].guard)).toEqual([
      { record: "r-owned", bot: false },
      { record: "r-owned", bot: false },
    ]);
    expect(confirmMock, "the Retry asks nothing new").toHaveBeenCalledTimes(1);
  });

  it.each([
    ["chat_replaced", "Another chat now holds this conversation's place, so nothing was deleted."],
    ["chat_not_found", "This conversation was deleted elsewhere, so nothing was deleted."],
  ])(
    "retires a conversation's delete on %s, saying so and sending nothing more",
    async (code, copy) => {
      deleteChatDispatch.mockImplementationOnce(() =>
        deleteHandle({ status: "error", error: { message: code, status: 409, code } }),
      );
      await render({ sessions: [ownedRow], runs: [] });
      pressDelete("s:sess_owned");
      await vi.waitFor(() => {
        expect(actionNotice).toHaveBeenCalledTimes(1);
      });
      expect(actionNotice.mock.calls[0]?.[1]).toBe(copy);
      expect(actionNotice.mock.calls[0]?.[3], "no Retry for a retired delete").toBeUndefined();
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    },
  );

  it("asks a chat's question for a chat, reading no Bot", async () => {
    await render({ sessions: [ownedRow], runs: [] });
    rowOf("s:sess_owned").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    });
    expect(confirmMock.mock.calls[0]?.[0].title).toBe("Delete this conversation?");
    expect(loadBotDispatch).not.toHaveBeenCalled();
  });
});

describe("history: runs covered by an open tab", () => {
  beforeEach(resetAll);

  const openTabs = (open: readonly (readonly [kind: string, ref: string])[]): void => {
    hasTab.mockImplementation((kind: string, ref?: string) =>
      open.some(([k, r]) => k === kind && r === (ref ?? "")),
    );
  };

  it("drops a run whose launching chat is open here", async () => {
    openTabs([["chat", "c-parent"]]);
    await render({
      sessions: [],
      runs: [
        { ...runRow, parent_chat_id: "c-parent" },
        { ...runRow, workflow_id: "wf_solo" },
      ],
    });
    expect(keysIn(runsPane())).toEqual(["r:wf_solo"]);
  });

  it("drops a run whose own run tab is open", async () => {
    openTabs([["run", "wf_1"]]);
    await render({ sessions: [], runs: [runRow, { ...runRow, workflow_id: "wf_2" }] });
    expect(keysIn(runsPane())).toEqual(["r:wf_2"]);
  });

  it("drops a live run of an open chat", async () => {
    openTabs([["chat", "c-parent"]]);
    await render({
      sessions: [],
      runs: [
        { ...runAt("running"), parent_chat_id: "c-parent" },
        { ...runRow, workflow_id: "wf_solo" },
      ],
    });
    expect(keysIn(runsPane())).toEqual(["r:wf_solo"]);
  });

  it("keeps a finished run once its chat is closed, with its outcome glyph", async () => {
    openTabs([
      ["chat", "c-other"],
      ["run", "wf_other"],
    ]);
    await render({ sessions: [], runs: [{ ...runRow, parent_chat_id: "c-parent" }] });
    const row = rowOf("r:wf_1");
    expect(row.querySelector(".entry-lead .tool-icon")).not.toBeNull();
    expect(openName(row)).toBe("Open feature-pipeline, succeeded");
  });

  it("keeps a live parentless run with no tab, with its working mark", async () => {
    await render({ sessions: [], runs: [runAt("running")] });
    const mark = rowOf("r:wf_1").querySelector<HTMLElement>(".entry-lead > .entry-mark");
    expect(mark?.dataset["status"]).toBe("working");
  });

  it("falls back to the run store's launching chat when the row names none", async () => {
    noteRunChat("wf_1", "c-parent");
    openTabs([["chat", "c-parent"]]);
    await render({ sessions: [], runs: [runRow, { ...runRow, workflow_id: "wf_solo" }] });
    expect(keysIn(runsPane())).toEqual(["r:wf_solo"]);
  });

  it("says a chat's run count is unknown in its delete confirm when the run list was unread", async () => {
    confirmMock.mockResolvedValue(false);
    await render({
      sessions: [ownedRow],
      runs: [],
      sessions_state: "ready",
      runs_state: "unavailable",
    });
    rowOf("s:sess_owned").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledWith({
        title: "Delete this conversation?",
        body: '"Already open" and its stored history are removed for good. It also deletes every workflow run it started, which marotte could not list.',
        confirmLabel: "Delete",
        variant: "destructive",
      });
    });
  });

  it("still counts a run hidden by its own open tab in its chat's delete confirm", async () => {
    confirmMock.mockResolvedValue(false);
    openTabs([["run", "wf_2"]]);
    await render({
      sessions: [ownedRow],
      runs: [
        { ...runRow, parent_chat_id: "c-existing" },
        { ...runRow, workflow_id: "wf_2", parent_chat_id: "c-existing" },
      ],
    });
    expect(keysIn(runsPane())).toEqual(["r:wf_1"]);
    rowOf("s:sess_owned").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledWith({
        title: "Delete this conversation?",
        body: '"Already open" and its stored history are removed for good. It also deletes every workflow run it started, 2 when last listed.',
        confirmLabel: "Delete",
        variant: "destructive",
      });
    });
  });

  const launcherPayload = {
    sessions: [chatRow, ownedRow],
    runs: [
      { ...runRow, parent_chat_id: "c-existing" },
      { ...runRow, workflow_id: "wf_solo", updated_at: 100 },
    ],
  };

  it("brings a chat and its runs back when its tab closes on screen, without a refetch", async () => {
    openTabs([["chat", "c-existing"]]);
    await render(launcherPayload);
    expect(keysIn(chatsPane())).toEqual(["s:sess_chat"]);
    expect(keysIn(runsPane())).toEqual(["r:wf_solo"]);
    const fetches = dispatch.mock.calls.length;

    openTabs([]);
    tabsVersion.value++;

    expect(keysIn(chatsPane())).toEqual(["s:sess_chat", "s:sess_owned"]);
    expect(keysIn(runsPane())).toEqual(["r:wf_1", "r:wf_solo"]);
    expect(dispatch.mock.calls.length).toBe(fetches);
  });

  it("takes a chat and its runs out when its tab opens on screen, without a refetch", async () => {
    await render(launcherPayload);
    expect(keysIn(chatsPane())).toEqual(["s:sess_chat", "s:sess_owned"]);
    expect(keysIn(runsPane())).toEqual(["r:wf_1", "r:wf_solo"]);
    const fetches = dispatch.mock.calls.length;

    openTabs([["chat", "c-existing"]]);
    tabsVersion.value++;

    expect(keysIn(chatsPane())).toEqual(["s:sess_chat"]);
    expect(keysIn(runsPane())).toEqual(["r:wf_solo"]);
    expect(dispatch.mock.calls.length).toBe(fetches);
  });
});

// A run's state is its leading slot: the workflow mark while it moves, the outcome glyph once settled (via
// tool-card.ts's applyOutcome), nothing for an unknown status. Exhaustive over RunState.status plus two junk values.

describe("history: a run's state is its leading slot", () => {
  beforeEach(resetAll);

  const markup = (svg: string): string => (iconEl(svg) as HTMLElement).outerHTML;

  // `mark` null keeps the identity glyph (tinted green); otherwise the shared silhouette. One mark per row; its shape
  // changes for a non-success state.
  const settled = [
    { status: "completed", cls: "is-ok", mark: null, word: "succeeded" },
    { status: "failed", cls: "is-fail", mark: outcomeIcon("fail"), word: "failed" },
    { status: "aborted", cls: "is-warn", mark: outcomeIcon("warn"), word: "aborted" },
  ] as const;

  for (const s of settled) {
    it(`paints ${s.status} as one tinted mark in the lead, never the word`, async () => {
      await render({ sessions: [], runs: [runAt(s.status)] });
      const row = rowOf("r:wf_1");
      const icon = row.querySelector(".entry-lead .tool-icon")!;
      expect(icon.classList.contains(s.cls)).toBe(true);
      // One mark, never a glyph plus a badge.
      expect(icon.querySelectorAll("svg")).toHaveLength(1);
      // Tint alone fails WCAG 1.4.1, so the shape is required. The identity glyph is ICON_TAB_RUN, not a toolIcon, which is
      // why the writer captures it.
      expect(icon.querySelector("svg")!.outerHTML).toBe(markup(s.mark ?? ICON_TAB_RUN));
      // The word is in the accessible name only, after the row's "Open X".
      expect(openName(row)).toBe(`Open feature-pipeline, ${s.word}`);
      expect(row.textContent).not.toContain(s.word);
      expect(row.textContent).not.toContain(s.status);
      expect(row.querySelector(".entry-mark")).toBeNull();
    });
  }

  for (const [status, mark] of [
    ["running", "working"],
    ["paused", "waiting"],
  ] as const) {
    it(`gives a ${status} run the workflow mark at ${mark}, and no verdict`, async () => {
      await render({ sessions: [], runs: [runAt(status)] });
      const row = rowOf("r:wf_1");
      // The `data-status` vocabulary run-bar.ts writes, so one run looks the same everywhere.
      const dot = row.querySelector<HTMLElement>(".entry-lead > .entry-mark");
      expect(dot?.dataset["status"]).toBe(mark);
      expect(row.querySelector(".tool-icon")).toBeNull();
      expect(openName(row)).toBe("Open feature-pipeline");
      expect(row.textContent).not.toContain(status);
    });
  }

  it("paints `input` on a run whose ask is queued, ahead of its status, and withholds Delete", async () => {
    // KAS leaves an asking run `running`; the dock's queue outranks the status, as in the run bar and tab dots.
    asking.value = new Set(["wf_1"]);
    await render({ sessions: [], runs: [runAt("running")] });
    const row = rowOf("r:wf_1");
    expect(row.querySelector<HTMLElement>(".entry-lead > .entry-mark")?.dataset["status"]).toBe(
      "input",
    );
    expect(row.querySelector(".tool-icon")).toBeNull();
    // An asking run is moving, so its trash stays withheld.
    expect(row.querySelector("[data-history-delete]")).toBeNull();
  });

  it("repaints the mark when an ask arrives or is answered, with no fetch", async () => {
    // An ask emits no `runs:changed`, so the pane follows the dock's queue itself, on the same element.
    await render({ sessions: [], runs: [runAt("running")] });
    const row = rowOf("r:wf_1");
    const mark = (): string | undefined =>
      row.querySelector<HTMLElement>(".entry-lead > .entry-mark")?.dataset["status"];
    expect(mark()).toBe("working");
    const fetches = dispatch.mock.calls.length;
    asking.value = new Set(["wf_1"]);
    expect(mark()).toBe("input");
    expect(rowOf("r:wf_1")).toBe(row);
    asking.value = new Set();
    expect(mark()).toBe("working");
    expect(dispatch.mock.calls.length).toBe(fetches);
  });

  it("stops following the dock once History leaves the screen", async () => {
    // A page off screen must not keep re-deriving rows on every dock change; the next show re-sets the answer.
    await render({ sessions: [], runs: [runAt("running")] });
    const row = rowOf("r:wf_1");
    const mark = (): string | undefined =>
      row.querySelector<HTMLElement>(".entry-lead > .entry-mark")?.dataset["status"];
    expect(mark()).toBe("working");
    historyPane.value = null;
    asking.value = new Set(["wf_1"]);
    expect(mark()).toBe("working");
  });

  it("guesses no verdict from a status it does not know", async () => {
    // `status` is an open string: an unknown value makes no claim, never a green check.
    await render({ sessions: [], runs: [runAt("quiesced")] });
    const row = rowOf("r:wf_1");
    // The slot stays, empty, so the title keeps its neighbours' offset.
    expect(row.querySelector(".entry-lead")?.childElementCount).toBe(0);
    expect(row.textContent).not.toContain("quiesced");
  });

  it("shows an empty lead when the run reports no status at all", async () => {
    await render({ sessions: [], runs: [runAt("")] });
    expect(rowOf("r:wf_1").querySelector(".entry-lead")?.childElementCount).toBe(0);
  });

  // The server lists agent-parented runs because their chat's transcript may be gone; this page is then the only door,
  // so the outcome is stated.
  it("states the verdict on an agent-parented run too", async () => {
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "aborted", parent_chat_id: "c-owner" }],
    });
    const row = rowOf("r:wf_1");
    expect(row.querySelector(".tool-icon")).not.toBeNull();
    expect(openName(row)).toBe("Open feature-pipeline, aborted");
  });

  it("gives a chat row no lead at all", async () => {
    await render({ sessions: [failedRow], runs: [] });
    const row = rowOf("s:sess_failed");
    expect(row.querySelector(".entry-lead")).toBeNull();
    expect(row.querySelector(".tool-icon")).toBeNull();
  });

  it("repaints a run IN PLACE when a reload finds it settled", async () => {
    // Kept by key across a reload, so a finished run's mark becomes its verdict on the same element.
    await render({ sessions: [], runs: [runAt("running")] });
    const row = rowOf("r:wf_1");
    expect(row.querySelector(".entry-mark")).not.toBeNull();
    dispatch.mockResolvedValue({ sessions: [], runs: [runAt("failed")] });
    const { refreshHistoryView } = await freshModule();
    refreshHistoryView();
    await vi.waitFor(() => {
      if (row.querySelector(".tool-icon") === null) {
        throw new Error("not repainted");
      }
    });
    expect(rowOf("r:wf_1")).toBe(row);
    expect(row.querySelector(".entry-mark")).toBeNull();
    expect(openName(row)).toBe("Open feature-pipeline, failed");
    expect(row.querySelector("[data-history-delete]")).not.toBeNull();
  });
});

// A run one of marotte's bounds stopped. Bounds cancel like a person does and KAS has no "cancelled", so both land on
// `aborted`; `end_reason` tells them apart.

describe("history: an overrun reads differently from a cancel", () => {
  beforeEach(resetAll);

  const sub = (row: Element): string => row.querySelector(".entry-sub")?.textContent ?? "";

  it("says the next scheduled slot stopped the run", async () => {
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "aborted", end_reason: "overran" }],
    });
    expect(sub(rowOf("r:wf_1"))).toContain("next scheduled slot came due");
  });

  it("says the idle window stopped the run, and settles it as aborted", async () => {
    // `running`, so the verdict comes from the reason: the terminal frame may not have landed yet.
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "running", end_reason: "stalled" }],
    });
    const row = rowOf("r:wf_1");
    expect(sub(row)).toBe("stopped: it showed no activity for too long");
    expect(openName(row)).toBe("Open feature-pipeline, aborted");
  });

  it("says a restart interrupted the run", async () => {
    // A run cut off by a restart stopped mid-step through the same cancel, so the sentence says so.
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "aborted", end_reason: "orphaned" }],
    });
    const row = rowOf("r:wf_1");
    expect(sub(row)).toContain("the server restarted while it was running");
    expect(openName(row)).toBe("Open feature-pipeline, aborted");
  });

  it("says a scheduled run was ended for a pause nobody resumed", async () => {
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "aborted", end_reason: "unattended" }],
    });
    const row = rowOf("r:wf_1");
    expect(sub(row)).toContain("stopped: it paused with nobody to resume it");
    expect(openName(row)).toBe("Open feature-pipeline, aborted");
  });

  it("reads an inherited name as no reason: no sentence and no verdict from it", async () => {
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "running", end_reason: "constructor" }],
    });
    const row = rowOf("r:wf_1");
    expect(row.querySelector(".entry-sub")).toBeNull();
    expect(openName(row)).not.toContain("aborted");
  });

  it("says nothing extra for a user cancel, which is the same status", async () => {
    // The distinguisher is the absence of a reason: a person's abort has no sentence.
    await render({ sessions: [], runs: [runAt("aborted")] });
    const row = rowOf("r:wf_1");
    expect(row.textContent).not.toContain("ran past");
    expect(row.querySelector(".entry-sub")).toBeNull();
  });

  it("settles a run the terminal frame has not caught up with yet", async () => {
    // A bound cancels at a node boundary, so KAS may still report `running`; the reason outranks the status.
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "running", end_reason: "overran" }],
    });
    const row = rowOf("r:wf_1");
    expect(row.querySelector(".tool-icon")).not.toBeNull();
    expect(row.querySelector(".entry-mark")).toBeNull();
    expect(openName(row)).toBe("Open feature-pipeline, aborted");
  });

  it("states the reason on an agent-parented run too", async () => {
    // The sentence reports what marotte did, so it shows whatever launched the run, beside the glyph.
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "aborted", parent_chat_id: "c-owner", end_reason: "overran" }],
    });
    const row = rowOf("r:wf_1");
    expect(row.querySelector(".tool-icon")).not.toBeNull();
    expect(sub(row)).toContain("next scheduled slot came due");
  });

  it("ignores an end reason it does not recognise", async () => {
    // An unknown `end_reason` prints no raw enum and does not repaint a completed run as aborted.
    await render({
      sessions: [],
      runs: [{ ...runRow, status: "completed", end_reason: "quiesced" }],
    });
    const row = rowOf("r:wf_1");
    expect(row.textContent).not.toContain("quiesced");
    expect(openName(row)).toBe("Open feature-pipeline, succeeded");
  });
});

// A plain loader, because the toggle-style opener would close the active tab it was fired from.

describe("history: the show loader", () => {
  beforeEach(resetAll);

  async function restore(): Promise<HTMLElement> {
    return render({ sessions: [chatRow], runs: [] });
  }

  it("fills the page from the activation pair alone", async () => {
    const view = await restore();
    expect(view.querySelectorAll("[data-key]")).toHaveLength(1);
  });

  it("is a reload when fired again, and paints one row rather than two", async () => {
    const view = await restore();
    const { loadHistoryView, refreshHistoryView } = await freshModule();
    loadHistoryView();
    refreshHistoryView();
    await vi.waitFor(() => {
      if (dispatch.mock.calls.length < 2) {
        throw new Error("not reloaded");
      }
    });
    expect(view.querySelectorAll("[data-key]")).toHaveLength(1);
  });

  it("registers the find and fetches NOTHING", async () => {
    // The activation registers and the dispatcher's refresh fetches: one `/api/sessions` per first activation.
    mountView();
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [] });
    const { loadHistoryView } = await freshModule();

    loadHistoryView();

    const { pageFind } = await import("./find-registry.js");
    expect(pageFind("history")).not.toBeUndefined();
    expect(dispatch).not.toHaveBeenCalled();
  });

  it("refreshHistoryView issues exactly one read for both panes", async () => {
    await render({ sessions: [chatRow], runs: [runRow] });
    expect(dispatch).toHaveBeenCalledTimes(1);
    expect(keysIn(chatsPane())).toEqual(["s:sess_chat"]);
    expect(keysIn(runsPane())).toEqual(["r:wf_1"]);
  });

  it("arms no placeholder for an EMPTY list once /api/sessions has answered", async () => {
    // No chats and no runs is an answer; its empty-state row has no `data-key`, so only the flag separates it.
    mountView();
    dispatch.mockResolvedValue({ sessions: [], runs: [] });
    const { loadHistoryView, refreshHistoryView } = await freshModule();
    loadHistoryView();

    refreshHistoryView();
    await vi.waitFor(() => {
      if (chatsPane().querySelector(".list-empty") === null) {
        throw new Error("empty state not painted");
      }
    });
    // The first read had nothing to go on, so it arms once, for both panes.
    expect(skeletonTimingMock).toHaveBeenCalledTimes(1);

    refreshHistoryView();
    await vi.waitFor(() => {
      if (dispatch.mock.calls.length < 2) {
        throw new Error("not re-read");
      }
    });

    expect(skeletonTimingMock).toHaveBeenCalledTimes(1);
  });

  it("drops the page's in-flight read when History leaves the screen", async () => {
    await restore();
    cancelSessions.mockClear();
    historyPane.value = null;
    expect(cancelSessions).toHaveBeenCalled();
  });
});

// Cross-chat search: a second mode over the Chats pane, not a filter of the loaded list.

const match = (over: Record<string, unknown> = {}) => ({
  id: "c-redis",
  name: "Redis migration",
  best: {
    turn_id: "t1",
    entry_id: "m1",
    excerpt: "we moved the cache to redis",
    kind: "message",
    segments: ["content"],
    turn: 1,
  },
  hits: 3,
  spread: false,
  score: 12,
  updated_at: 5000,
  ...over,
});

/** Reached the way Ctrl-F and the toolbar magnifier reach it. */
async function openFind(): Promise<PageFind> {
  const { pageFind } = await import("./find-registry.js");
  const find = pageFind("history");
  if (find === undefined) {
    throw new Error("the history page registered no find");
  }
  // A popup: there is no field until it opens.
  find.open();
  return find;
}

async function search(
  result: unknown,
  query = "redis",
): Promise<{ table: HTMLElement; note: HTMLElement; find: PageFind }> {
  // The box's debounce and the popup's close fallback run on the faked clock, stepped past rather than slept out.
  useSteppableClock();
  mountView();
  dispatch.mockResolvedValue({ sessions: [], runs: [] });
  searchDispatch.mockResolvedValue(result as never);
  // The page's own loader, which every door reaches through `showHistoryView`'s lazy import.
  const { loadHistoryView } = await freshModule();
  loadHistoryView();
  const find = await openFind();

  const input = document.getElementById("hist-search-input") as HTMLInputElement;
  input.value = query;
  input.dispatchEvent(new Event("input"));
  await waitForOnClock(() => {
    if (searchDispatch.mock.calls.length === 0) {
      throw new Error("not searched");
    }
  }, FRAME_BUDGET_MS);
  await vi.waitFor(() => {
    if ((document.getElementById("hist-search-note")?.textContent ?? "") === "") {
      throw new Error("no note yet");
    }
  });
  return {
    table: chatsPane(),
    note: document.getElementById("hist-search-note")!,
    find,
  };
}

describe("history: cross-chat search", () => {
  beforeEach(resetAll);
  afterEach(() => {
    vi.useRealTimers();
  });

  it("renders matching CHATS in the row shape, with the hit count in the time slot", async () => {
    const { table } = await search({
      matches: [match()],
      scanned: 12,
      matched: 1,
      truncated: false,
    });
    const row = table.querySelector("[data-search-chat]")!;
    expect(row.getAttribute("data-search-chat")).toBe("c-redis");
    expect(row.classList.contains("entry")).toBe(true);
    expect(row.querySelector(".entry-title")?.textContent).toBe("Redis migration");
    expect(row.querySelector(".entry-sub")?.textContent).toBe("we moved the cache to redis");
    // A count borrows the time slot as text, with no tooltip: it has no absolute form.
    const count = row.querySelector(".entry-time")!;
    expect(count.textContent).toBe("3 matches");
    expect(count.tagName).toBe("SPAN");
    expect(count.hasAttribute("data-tooltip")).toBe(false);
    // Under the Chats pane, not a third container.
    expect(table.id).toBe("history-table");
  });

  it("keeps the typed search when History leaves the screen, and runs it again on the next show", async () => {
    await search({ matches: [match()], scanned: 1, matched: 1, truncated: false });
    historyPane.value = null;
    searchDispatch.mockClear();
    historyPane.value = "chats";
    current!.loadHistoryView();
    current!.refreshHistoryView();
    await vi.waitFor(() => {
      expect(searchDispatch).toHaveBeenCalledWith("redis");
    });
    expect((document.getElementById("hist-search-input") as HTMLInputElement).value).toBe("redis");
  });

  // Words another program posted through the API say who sent them, so the row does not read as the user's.
  it("names the API caller whose words matched before the excerpt", async () => {
    const named = match();
    const { table } = await search({
      matches: [{ ...named, best: { ...named.best, caller: { label: "Agent Mail" } } }],
      scanned: 1,
      matched: 1,
      truncated: false,
    });
    expect(table.querySelector(".entry-sub")?.textContent).toBe(
      "Sent by Agent Mail: we moved the cache to redis",
    );
  });

  // A title-only match has no hit, and must not render an empty excerpt.
  it("explains a title-only match instead of showing an empty excerpt", async () => {
    const { best: _best, ...titleOnly } = match({ hits: 0 });
    const { table } = await search({
      matches: [titleOnly],
      scanned: 4,
      matched: 1,
      truncated: false,
    });
    expect(table.querySelector(".entry-sub")?.textContent).toBe("matches the conversation name");
    expect(table.querySelector(".entry-time")).toBeNull();
  });

  it("opens the matched chat on click and hands its find the query and the best hit", async () => {
    // Without the handoff the reader lands in the chat with nothing marked.
    const { table } = await search({
      matches: [match()],
      scanned: 3,
      matched: 1,
      truncated: false,
    });
    openBtn(table.querySelector("[data-search-chat]")!).click();
    expect(openChatTab).toHaveBeenCalledWith("c-redis", "Redis migration");
    // Search results are existing chats; adopting a session is the other door.
    expect(openPreviousSession).not.toHaveBeenCalled();
    // After the tab resolved: the switch clears the transcript's box, undoing an earlier handoff.
    await vi.waitFor(() => {
      expect(openChatFindAt).toHaveBeenCalledTimes(1);
    });
    expect(openChatFindAt).toHaveBeenCalledWith("redis", match().best);
  });

  it("opens a title-only match without a find, because it has no hit to step to", async () => {
    const { best: _best, ...titleOnly } = match({ hits: 0 });
    const { table } = await search({
      matches: [titleOnly],
      scanned: 4,
      matched: 1,
      truncated: false,
    });
    openBtn(table.querySelector("[data-search-chat]")!).click();
    await vi.waitFor(() => {
      expect(openChatTab).toHaveBeenCalledWith("c-redis", "Redis migration");
    });
    await Promise.resolve();
    expect(openChatFindAt).not.toHaveBeenCalled();
  });

  it("hands nothing to a find when the chat did not open", async () => {
    // Deleted since the search: no transcript for the query, and opening the box would search the active chat.
    openChatTab.mockResolvedValueOnce("not-found");
    const { table } = await search({
      matches: [match()],
      scanned: 3,
      matched: 1,
      truncated: false,
    });
    openBtn(table.querySelector("[data-search-chat]")!).click();
    await vi.waitFor(() => {
      expect(openChatTab).toHaveBeenCalledTimes(1);
    });
    await Promise.resolve();
    expect(openChatFindAt).not.toHaveBeenCalled();
  });

  it("hands nothing to a find when the reader moved to another tab before the open resolved", async () => {
    // The open left the view where the reader went, so a find there would search the wrong chat.
    activeChatRef.mockReturnValueOnce("c-other");
    const { table } = await search({
      matches: [match()],
      scanned: 3,
      matched: 1,
      truncated: false,
    });
    openBtn(table.querySelector("[data-search-chat]")!).click();
    await vi.waitFor(() => {
      expect(openChatTab).toHaveBeenCalledTimes(1);
    });
    await Promise.resolve();
    expect(openChatFindAt).not.toHaveBeenCalled();
  });

  // The shared grammar over one noun: "conversations" on both axes.
  it("states the cut and the scan's reach in the shared grammar", async () => {
    const { note } = await search({
      matches: [match()],
      scanned: 500,
      matched: 62,
      truncated: true,
    });
    // The cut is `matched > matches.length`; `truncated` means older conversations were not read.
    expect(note.textContent).toBe(
      "1 of 62 conversations shown; 500 conversations scanned, not everything was read",
    );
  });

  it("states a whole answer without a cut clause", async () => {
    const { note } = await search({
      matches: [match()],
      scanned: 12,
      matched: 1,
      truncated: false,
    });
    expect(note.textContent).toBe("1 conversation; 12 conversations scanned");
  });

  // Without saying the scan was capped, "no matches" implies the text is nowhere.
  it("says not everything was searched on an empty answer the scan did not finish", async () => {
    const { note } = await search({ matches: [], scanned: 500, matched: 0, truncated: true });
    expect(note.textContent).toBe(
      "No matches in 500 conversations, but not everything was searched",
    );
  });

  it("says plainly that nothing matched when the scan read everything", async () => {
    const { note } = await search({ matches: [], scanned: 7, matched: 0, truncated: false });
    expect(note.textContent).toBe("No matches");
  });

  it("surfaces a failed search rather than an empty list", async () => {
    const { note } = await search(null);
    expect(note.textContent).toBe("Could not search");
  });

  it("is a role=search landmark carrying the shared field attributes", async () => {
    // A search region, reachable by landmark navigation.
    await search({ matches: [match()], scanned: 3, matched: 1, truncated: false });
    const region = document.getElementById("hist-search");
    expect(region?.getAttribute("role")).toBe("search");
    expect(region?.getAttribute("aria-label")).toBe("Search conversations");
    // The same popup as the transcript's find.
    expect(region?.className).toContain("page-find");
    expect(region?.className).toContain("search-pop");
    expect(region?.className).toContain("uip-popup");
    const input = document.getElementById("hist-search-input") as HTMLInputElement;
    expect(input.getAttribute("autocomplete")).toBe("off");
    expect(input.getAttribute("enterkeyhint")).toBe("search");
    expect(input.placeholder, "the one string the page boxes genuinely differ on").toBe(
      "Search conversations\u2026",
    );
  });

  it("ships NO match-case toggle, because the endpoint would not read it", async () => {
    // GET /api/chats/search takes only `q` and always folds case (chat.searchOneChat), so a case toggle would be wired to
    // nothing.
    await search({ matches: [match()], scanned: 3, matched: 1, truncated: false });
    expect(document.querySelector('#hist-search [aria-label="Match case"]')).toBeNull();
    // The query carries only the text.
    expect(searchDispatch).toHaveBeenLastCalledWith("redis");
  });

  it("carries the MAGNIFIER, because it reaches past what is on screen", async () => {
    // The server reads every chat file, so this finds conversations the list lacks; a funnel would promise narrowing.
    await search({ matches: [match()], scanned: 3, matched: 1, truncated: false });
    expect(document.querySelector("#hist-search .page-find-icon circle")).not.toBeNull();
    expect(document.querySelector("#hist-search .page-find-icon polygon")).toBeNull();
    // The × says which of the two it closes.
    expect(document.querySelector('#hist-search [aria-label="Close search"]')).not.toBeNull();
  });

  it("closes on Escape, and the close is what returns the full list", async () => {
    const { table, find } = await search({
      matches: [match()],
      scanned: 3,
      matched: 1,
      truncated: false,
    });
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [] });
    const input = document.getElementById("hist-search-input") as HTMLInputElement;
    input.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Escape", bubbles: true, cancelable: true }),
    );
    // The popup hides on transitionend (or its 400ms fallback), and focus leaves the field only then.
    await waitForOnClock(() => {
      expect(find.focused()).toBe(false);
    }, FRAME_BUDGET_MS);
    expect(input.value).toBe("");
    await waitForOnClock(() => {
      if (table.querySelectorAll('[data-key^="s:"]').length === 0) {
        throw new Error("list not restored");
      }
    }, FRAME_BUDGET_MS);
    await vi.runAllTimersAsync();
    expect(table.querySelector("[data-search-chat]")).toBeNull();
  });

  it("sends a search as typed, trailing space included", async () => {
    // A search, so the popup's trim rule leaves the text alone; the server splits on whitespace itself.
    await search({ matches: [match()], scanned: 3, matched: 1, truncated: false }, "redis ");
    expect(searchDispatch).toHaveBeenLastCalledWith("redis ");
  });

  it("shows the list, not a search, for a box holding only whitespace", async () => {
    const { table } = await search({
      matches: [match()],
      scanned: 3,
      matched: 1,
      truncated: false,
    });
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [] });
    searchDispatch.mockClear();

    const input = document.getElementById("hist-search-input") as HTMLInputElement;
    input.value = "   ";
    input.dispatchEvent(new Event("input"));
    await waitForOnClock(() => {
      if (table.querySelectorAll('[data-key^="s:"]').length === 0) {
        throw new Error("list not restored");
      }
    }, FRAME_BUDGET_MS);
    // The box's debounce, and anything it queues, has run.
    await vi.runAllTimersAsync();
    expect(searchDispatch).not.toHaveBeenCalled();
    expect(table.querySelector("[data-search-chat]")).toBeNull();
  });

  it("returns to the full list when the box is cleared", async () => {
    const { table } = await search({
      matches: [match()],
      scanned: 3,
      matched: 1,
      truncated: false,
    });
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [] });

    const input = document.getElementById("hist-search-input") as HTMLInputElement;
    input.value = "";
    input.dispatchEvent(new Event("input"));
    await waitForOnClock(() => {
      if (table.querySelectorAll('[data-key^="s:"]').length === 0) {
        throw new Error("list not restored");
      }
    }, FRAME_BUDGET_MS);
    await vi.runAllTimersAsync();
    expect(table.querySelector("[data-search-chat]")).toBeNull();
  });

  it("leaves the Runs pane its list while a search is open", async () => {
    // Search is the Chats pane's mode; runs still land and repaint on their own pane.
    await search({ matches: [match()], scanned: 3, matched: 1, truncated: false });
    dispatch.mockResolvedValue({ sessions: [chatRow], runs: [runRow] });
    const { refreshHistoryView } = await freshModule();
    refreshHistoryView();
    // The refresh re-runs the search on the chats pane.
    await vi.waitFor(() => {
      expect(searchDispatch.mock.calls.length).toBeGreaterThanOrEqual(2);
    });
    expect(chatsPane().querySelector("[data-search-chat]")).not.toBeNull();
    expect(chatsPane().querySelector('[data-key="s:sess_chat"]')).toBeNull();
  });
});

// The Runs box narrows the loaded list by name and recipe, but History has ONE find kind on both panes: the magnifier.

describe("history: the runs search", () => {
  beforeEach(resetAll);

  const nightly = {
    workflow_id: "wf_n",
    name: "nightly-sweep",
    status: "completed",
    updated_at: 5,
  };
  const lint = {
    workflow_id: "wf_l",
    name: "lint-all",
    workflow_name: "code-review",
    status: "failed",
    updated_at: 4,
  };

  async function filter(query: string): Promise<{ runs: HTMLElement; find: PageFind }> {
    const view = mountView();
    dispatch.mockResolvedValue({ sessions: [], runs: [nightly, lint] });
    const { loadHistoryView, refreshHistoryView } = await freshModule();
    historyPane.value = "runs";
    loadHistoryView();
    refreshHistoryView();
    await vi.waitFor(() => {
      if (view.querySelectorAll('[data-key^="r:"]').length < 2) {
        throw new Error("not rendered");
      }
    });
    const find = await openFind();
    const input = document.getElementById("hist-run-search-input") as HTMLInputElement;
    input.value = query;
    input.dispatchEvent(new Event("input"));
    await vi.waitFor(() => {
      if (runsPane().querySelectorAll('[data-key^="r:"]').length === 2 && query !== "") {
        throw new Error("not filtered");
      }
    });
    return { runs: runsPane(), find };
  }

  it("is the toolbar's destination on the Runs pane, and it is a search like Chats'", async () => {
    const { find } = await filter("");
    expect(find.kind()).toBe("search");
    const region = document.getElementById("hist-run-search");
    expect(region?.getAttribute("role")).toBe("search");
    expect(region?.getAttribute("aria-label")).toBe("Search workflow runs");
    // The magnifier, as on Chats: the toolbar button must not change glyph when the pane switches.
    expect(document.querySelector("#hist-run-search .page-find-icon circle")).not.toBeNull();
    expect(document.querySelector("#hist-run-search .page-find-icon polygon")).toBeNull();
    // No request: the rows are already here.
    expect(searchDispatch).not.toHaveBeenCalled();
  });

  it("narrows the loaded runs by name and states how many survived", async () => {
    const { runs } = await filter("night");
    expect(keysIn(runs)).toEqual(["r:wf_n"]);
    // The shared grammar over this pane's noun: what matched, then what was read.
    expect(document.getElementById("hist-run-search-note")?.textContent).toBe(
      "1 run; 2 runs scanned",
    );
  });

  it("reads the recipe as well as the label", async () => {
    // The subtitle carries the recipe when it differs from the label, and the filter reads what the row shows.
    const { runs } = await filter("code-review");
    expect(keysIn(runs)).toEqual(["r:wf_l"]);
  });

  it("says so when nothing survives, rather than painting an empty card", async () => {
    const { runs } = await filter("zzz");
    expect(keysIn(runs)).toEqual([]);
    expect(runs.textContent).toBe("No workflow runs match the search.");
    expect(document.getElementById("hist-run-search-note")?.textContent).toBe("No matches");
  });

  it("restores the whole list when the box is cleared, without a fetch", async () => {
    const { runs } = await filter("night");
    const before = dispatch.mock.calls.length;
    const input = document.getElementById("hist-run-search-input") as HTMLInputElement;
    input.value = "";
    input.dispatchEvent(new Event("input"));
    await vi.waitFor(() => {
      if (runs.querySelectorAll('[data-key^="r:"]').length < 2) {
        throw new Error("list not restored");
      }
    });
    expect(dispatch.mock.calls.length).toBe(before);
    expect(document.getElementById("hist-run-search-note")?.textContent).toBe("");
  });

  it("keeps the page's find kind through a pane switch, so the toolbar glyph does not change", async () => {
    mountView();
    dispatch.mockResolvedValue({ sessions: [], runs: [] });
    const { loadHistoryView } = await freshModule();
    loadHistoryView();
    const { pageFind } = await import("./find-registry.js");
    const find = pageFind("history")!;
    expect(find.kind()).toBe("search");
    historyPane.value = "runs";
    expect(find.kind()).toBe("search");
  });
});

describe("history: the per-row delete", () => {
  beforeEach(() => {
    resetAll();
    confirmMock.mockResolvedValue(true);
    deleteChatDispatch.mockImplementation(() => deleteHandle(deleted));
    deleteStopsWork.mockImplementation(() => ({ text: "", impact: { chats: [] } }));
    descendantChatsOf.mockImplementation(() => []);
    actionNotice.mockClear();
    deleteRunDispatch.mockResolvedValue({ ok: true });
  });

  it("gives every settled row a delete button in the actions slot, chats and runs alike", async () => {
    await render({ sessions: [ownedRow], runs: [runRow] });
    for (const key of ["s:sess_owned", "r:wf_1"]) {
      const btn = rowOf(key).querySelector(".entry-actions > [data-history-delete]");
      expect(btn, `${key} has no delete button`).not.toBeNull();
      // Named for the row, so a screen reader announces what it removes.
      expect(btn?.getAttribute("aria-label")).toMatch(/^Delete /);
      expect(btn?.classList.contains("entry-delete")).toBe(true);
    }
  });

  // The run delete cancels a live run before removing it, so on a moving row the trash is a stop control the confirm
  // cannot describe. Stopping is the run page's job.
  it("withholds the delete button from a run that is still moving", async () => {
    await render({
      sessions: [],
      runs: [
        { ...runAt("running"), workflow_id: "wf_live" },
        { ...runAt("paused"), workflow_id: "wf_held" },
        { ...runAt("running"), workflow_id: "wf_agent", parent_chat_id: "c-launcher" },
      ],
    });

    for (const key of ["r:wf_live", "r:wf_held", "r:wf_agent"]) {
      const row = document.querySelector(`[data-key="${key}"]`);
      expect(row, `${key} is not listed`).not.toBeNull();
      expect(
        row?.querySelector("[data-history-delete]"),
        `${key} carries a delete button for a run that is still moving`,
      ).toBeNull();
      expect(row?.querySelector(".entry-actions")).toBeNull();
    }
  });

  // A bound already stopped the run, so a lingering `running` is a frame not yet landed, as in `runVerdict`.
  it("keeps the delete button on a run one of marotte's bounds already stopped", async () => {
    await render({
      sessions: [],
      runs: [{ ...runAt("running"), end_reason: "overran" }],
    });
    expect(rowOf("r:wf_1").querySelector("[data-history-delete]")).not.toBeNull();
  });

  it("keeps the delete button out of the open control, so it is not nested in one", async () => {
    // The open control is a button holding the row's content, the delete button its sibling; neither nests.
    await render({ sessions: [ownedRow], runs: [runRow] });
    for (const key of ["s:sess_owned", "r:wf_1"]) {
      const row = rowOf(key);
      expect(row.getAttribute("role"), `${key} row is a control`).toBe("listitem");
      expect(row.getAttribute("tabindex"), `${key} row is focusable`).toBeNull();
      const open = row.querySelector<HTMLElement>("button.entry-open");
      expect(open, `${key} has no open button`).not.toBeNull();
      expect(open?.getAttribute("aria-label")).toMatch(/^Open /);
      // Two controls, no nesting.
      const controls = [...row.querySelectorAll("button, [role='button'], [tabindex]")];
      expect(controls).toHaveLength(2);
      const del = row.querySelector<HTMLElement>("[data-history-delete]")!;
      expect(open?.contains(del), `${key}'s delete button is inside the open control`).toBe(false);
      // The control holds the row's content, which makes its box the body; history-row-target.test.ts measures it.
      for (const part of [".entry-title", ".entry-time"]) {
        expect(
          open?.querySelector(part),
          `${key}: ${part} is outside the open control`,
        ).not.toBeNull();
      }
    }
  });

  it("deletes a conversation through the chat-delete command and closes no tab itself", async () => {
    await render({ sessions: [ownedRow], runs: [] });
    document.querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledWith({
        id: "c-existing",
        impact: { chats: [] },
        guard: { record: "r-owned", bot: false },
      });
    });
    // delete_chat also reaps the KAS session chain. The tab is the membership coordinator's: it closes tabs for a deleted
    // chat under the same lock, so a `close_tab` here would be a second close.
    expect(closeTab).not.toHaveBeenCalled();
    expect(deleteRunDispatch).not.toHaveBeenCalled();
  });

  it("names the runs a conversation's delete also removes", async () => {
    await render({
      sessions: [ownedRow],
      runs: [
        { ...runRow, parent_chat_id: "c-existing" },
        { ...runRow, workflow_id: "wf_2", parent_chat_id: "c-existing" },
        { ...runRow, workflow_id: "wf_other", parent_chat_id: "c-elsewhere" },
      ],
    });
    rowOf("s:sess_owned").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalled();
    });
    expect(confirmMock).toHaveBeenCalledWith({
      title: "Delete this conversation?",
      body: '"Already open" and its stored history are removed for good. It also deletes every workflow run it started, 2 when last listed.',
      confirmLabel: "Delete",
      variant: "destructive",
    });
  });

  it("says every run it started goes, none when last listed, for a conversation that launched none", async () => {
    await render({ sessions: [ownedRow], runs: [runRow] });
    rowOf("s:sess_owned").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalled();
    });
    expect(confirmMock).toHaveBeenCalledWith({
      title: "Delete this conversation?",
      body: '"Already open" and its stored history are removed for good. It also deletes every workflow run it started, none when last listed.',
      confirmLabel: "Delete",
      variant: "destructive",
    });
  });

  it("deletes a run through the run-delete endpoint", async () => {
    await render({ sessions: [], runs: [runRow] });
    document.querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteRunDispatch).toHaveBeenCalledWith("wf_1");
    });
    expect(deleteChatDispatch).not.toHaveBeenCalled();
    // A run is not a tab.
    expect(closeTab).not.toHaveBeenCalled();
  });

  it("does not ALSO open the row it is deleting", async () => {
    // Siblings, so a click on one never reaches the other.
    await render({ sessions: [ownedRow], runs: [] });
    document.querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalled();
    });
    expect(openPreviousSession).not.toHaveBeenCalled();
    expect(openRunView).not.toHaveBeenCalled();
  });

  it("refreshes the list once the delete has landed", async () => {
    await render({ sessions: [ownedRow], runs: [] });
    const before = dispatch.mock.calls.length;
    document.querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(dispatch.mock.calls.length).toBeGreaterThan(before);
    });
  });

  it("re-reads the list once for a chat delete", async () => {
    await render({ sessions: [ownedRow], runs: [] });
    const before = dispatch.mock.calls.length;
    document.querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
      expect(dispatch.mock.calls.length).toBeGreaterThan(before);
    });
    // The delete's outcome and the button's then-callback run as microtasks once the dispatch answers.
    for (let i = 0; i < 10; i++) {
      await Promise.resolve();
    }
    expect(dispatch.mock.calls.length - before).toBe(1);
  });

  it("deletes nothing when the confirm is declined", async () => {
    confirmMock.mockResolvedValue(false);
    await render({ sessions: [ownedRow], runs: [runRow] });
    rowOf("s:sess_owned").querySelector<HTMLElement>("[data-history-delete]")!.click();
    rowOf("r:wf_1").querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(2);
    });
    expect(deleteChatDispatch).not.toHaveBeenCalled();
    expect(deleteRunDispatch).not.toHaveBeenCalled();
    expect(closeTab).not.toHaveBeenCalled();
  });

  it("leaves the row in place when the delete failed", async () => {
    // The action returns null on a non-2xx: a failed delete must not refresh, which would drop a row the server still holds.
    deleteChatDispatch.mockImplementation(() =>
      deleteHandle({ status: "error", error: { message: "boom", status: 500 } }),
    );
    await render({ sessions: [ownedRow], runs: [] });
    const before = dispatch.mock.calls.length;
    document.querySelector<HTMLElement>("[data-history-delete]")!.click();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalled();
    });
    expect(document.querySelector('[data-key="s:sess_owned"]')).not.toBeNull();
    expect(dispatch.mock.calls).toHaveLength(before);
    expect(closeTab).not.toHaveBeenCalled();
  });
  const busy = {
    chats: [{ ref: "d", turns: ["t1"], asks: [], runs: [], steers: [], queued: [], children: [] }],
  };
  const stale = (impact: unknown): DeleteOutcome => ({
    status: "error",
    error: {
      message: "what closing this tab stops changed; confirm again",
      status: 409,
      code: "close_impact_changed",
      cause: impact,
    },
  });

  async function clickDelete(): Promise<void> {
    await render({ sessions: [ownedRow], runs: [] });
    rowOf("s:sess_owned").querySelector<HTMLElement>("[data-history-delete]")!.click();
  }

  it("the confirm names a descendant chat's live reply and sends the impact it read", async () => {
    descendantChatsOf.mockImplementation(() => [{ ref: "d", name: "Deploy notes" }]);
    deleteStopsWork.mockImplementation(() => ({
      text: "Closing its tabs also stops the reply in Deploy notes.",
      impact: busy,
    }));
    await clickDelete();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledWith({
        id: "c-existing",
        impact: busy,
        guard: owned,
      });
    });
    expect(descendantChatsOf).toHaveBeenCalledWith("c-existing");
    expect(deleteStopsWork.mock.calls[0]?.[0]).toEqual([{ ref: "d", name: "Deploy notes" }]);
    expect(confirmMock).toHaveBeenCalledWith({
      title: "Delete this conversation?",
      body: '"Already open" and its stored history are removed for good. It also deletes every workflow run it started, none when last listed. Closing its tabs also stops the reply in Deploy notes.',
      confirmLabel: "Delete",
      variant: "destructive",
    });
  });

  it("an idle subtree keeps today's text and still sends the impact", async () => {
    const idle = {
      chats: [{ ref: "d", turns: [], asks: [], runs: [], steers: [], queued: [], children: [] }],
    };
    deleteStopsWork.mockImplementation(() => ({ text: "", impact: idle }));
    await clickDelete();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledWith({
        id: "c-existing",
        impact: idle,
        guard: owned,
      });
    });
    expect(confirmMock).toHaveBeenCalledWith({
      title: "Delete this conversation?",
      body: '"Already open" and its stored history are removed for good. It also deletes every workflow run it started, none when last listed.',
      confirmLabel: "Delete",
      variant: "destructive",
    });
  });

  it("a stale confirm stages no toast, asks again naming the delete, and accept sends the merged impact", async () => {
    const server = {
      chats: [{ ref: "e", turns: [], asks: ["4"], runs: [], steers: [], queued: [], children: [] }],
    };
    const merged = { chats: [...busy.chats, ...server.chats] };
    deleteStopsWork.mockImplementation((_chats, staleArg) =>
      staleArg === undefined
        ? { text: "", impact: busy }
        : {
            text: "Closing its tabs also cancels the question waiting for your answer in e.",
            impact: merged,
          },
    );
    deleteChatDispatch.mockImplementationOnce(() => deleteHandle(stale(server)));
    await clickDelete();
    await vi.waitFor(() => {
      expect(deleteChatDispatch).toHaveBeenCalledTimes(2);
    });
    expect(deleteStopsWork.mock.calls[1]?.[1]).toEqual({ sent: busy, server });
    expect(confirmText(confirmMock.mock.calls[1]?.[0])).toBe(
      'Delete "Already open" anyway? What deleting it also stops changed. Closing its tabs also cancels the question waiting for your answer in e.',
    );
    expect(deleteChatDispatch.mock.calls[1]?.[0]).toEqual({
      id: "c-existing",
      impact: merged,
      guard: owned,
    });
    expect(actionNotice).not.toHaveBeenCalled();
  });

  it("declining the second confirm deletes nothing more", async () => {
    deleteChatDispatch.mockImplementationOnce(() => deleteHandle(stale({ chats: [] })));
    confirmMock.mockResolvedValueOnce(true).mockResolvedValueOnce(false);
    await clickDelete();
    await vi.waitFor(() => {
      expect(confirmMock).toHaveBeenCalledTimes(2);
    });
    expect(deleteChatDispatch).toHaveBeenCalledTimes(1);
    expect(actionNotice).not.toHaveBeenCalled();
  });

  it("any other refusal toasts once with dev's text", async () => {
    deleteChatDispatch.mockImplementation(() =>
      deleteHandle({ status: "error", error: { message: "boom", status: 500 } }),
    );
    await clickDelete();
    await vi.waitFor(() => {
      expect(actionNotice).toHaveBeenCalledTimes(1);
    });
    expect(actionNotice).toHaveBeenCalledWith(
      "c-existing",
      "Could not delete chat: boom",
      "error",
      undefined,
    );
    expect(confirmMock).toHaveBeenCalledTimes(1);
  });
});

describe("history: the row's subtitle and time", () => {
  /** The facts `/api/sessions` states for the chat that owns the row. */
  const facts = {
    model: "model-a-5",
    current_mode_id: "vibe",
    turn_count: 34,
    credits: 12.5,
  };

  const sub = (key: string): string | undefined =>
    rowOf(key).querySelector(".entry-sub")?.textContent ?? undefined;

  beforeEach(() => {
    resetAll();
  });

  it("states model, mode, turns and credits from the session row", async () => {
    await render({ sessions: [{ ...ownedRow, ...facts }], runs: [] });
    expect(sub("s:sess_owned")).toBe("model-a-5 · Default · 34 turns · 12.50 cr");
  });

  it("states a sub-cent metered chat as under a cent, never as 0.00", async () => {
    await render({ sessions: [{ ...ownedRow, ...facts, credits: 0.004 }], runs: [] });
    expect(sub("s:sess_owned")).toBe("model-a-5 · Default · 34 turns · <0.01 cr");
  });

  it("omits a zero credit total rather than printing 0.00", async () => {
    // An unmetered chat would carry a cost column that says nothing.
    await render({
      sessions: [{ ...ownedRow, ...facts, turn_count: 1, credits: 0 }],
      runs: [],
    });
    expect(sub("s:sess_owned")).toBe("model-a-5 · Default · 1 turn");
  });

  it("prefers the agent's own description to the facts", async () => {
    await render({
      sessions: [{ ...ownedRow, ...facts, description: "reading files" }],
      runs: [],
    });
    expect(sub("s:sess_owned")).toBe("reading files");
  });

  it("draws no subtitle for a chat with no description and no facts", async () => {
    // Placeholders would read as fact.
    await render({ sessions: [ownedRow], runs: [] });
    expect(sub("s:sess_owned")).toBeUndefined();
  });

  it("keeps the facts of a chat opened from History and closed again with no prompt", async () => {
    // The row is hidden while its tab is open and returns when the tab closes. The facts ride the session row, so
    // nothing the client drops on a tab close can take them.
    const row = { ...ownedRow, ...facts };
    hasTab.mockImplementation((_kind: string, ref?: string) => ref === "c-existing");
    await render({ sessions: [chatRow, row], runs: [] });
    expect(document.querySelector('[data-key="s:sess_owned"]')).toBeNull();

    hasTab.mockReturnValue(false);
    tabsVersion.value++;
    await vi.waitFor(() => {
      expect(sub("s:sess_owned")).toBe("model-a-5 · Default · 34 turns · 12.50 cr");
    });
  });

  it("states a run's duration, and nothing when it never started", async () => {
    await render({
      sessions: [],
      runs: [
        {
          workflow_id: "wf_timed",
          name: "nightly",
          status: "completed",
          started_at: 1000,
          updated_at: 901000,
        },
        { workflow_id: "wf_untimed", name: "never-ran", status: "failed", updated_at: 2000 },
      ],
    });
    expect(sub("r:wf_timed")).toBe("15m");
    expect(sub("r:wf_untimed")).toBeUndefined();
  });

  it("times a resumed run from its creation, because a resume restamps its start", async () => {
    await render({
      sessions: [],
      runs: [
        {
          workflow_id: "wf_resumed",
          name: "nightly",
          status: "completed",
          created_at: 1000,
          started_at: 841000,
          updated_at: 901000,
        },
      ],
    });
    expect(sub("r:wf_resumed")).toBe("15m");
  });

  it("names the recipe only when the label is not already the recipe", async () => {
    await render({
      sessions: [],
      runs: [
        {
          ...runRow,
          workflow_id: "wf_labelled",
          name: "review-auth",
          workflow_name: "code-review",
        },
        { ...runRow, workflow_id: "wf_bare", name: "code-review", workflow_name: "code-review" },
      ],
    });
    expect(sub("r:wf_labelled")).toBe("code-review");
    expect(sub("r:wf_bare")).toBeUndefined();
  });

  it("names the launching conversation from the run row", async () => {
    await render({
      sessions: [],
      runs: [
        {
          ...runRow,
          parent_chat_id: "c-launcher",
          parent_chat_name: "Rebuild the rail",
          started_at: 1000,
          updated_at: 61000,
        },
        { ...runRow, workflow_id: "wf_orphan", parent_chat_id: "c-gone" },
      ],
    });
    expect(sub("r:wf_1")).toBe("1m · from Rebuild the rail");
    expect(sub("r:wf_orphan")).toBeUndefined();
  });

  it("states where a live run stands, and nothing once it ended", async () => {
    await render({
      sessions: [],
      runs: [
        { ...runAt("running"), workflow_id: "wf_step", standing: { node: "build", kind: "step" } },
        { ...runAt("running"), workflow_id: "wf_watch", standing: { node: "ci", kind: "watch" } },
        {
          ...runAt("paused"),
          workflow_id: "wf_cap",
          standing: { node: "review", kind: "pass_limit" },
        },
        { ...runAt("completed"), workflow_id: "wf_done" },
      ],
    });
    expect(sub("r:wf_step")).toBe("at build");
    expect(sub("r:wf_watch")).toBe("waiting on ci");
    expect(sub("r:wf_cap")).toBe("review reached its pass limit");
    expect(sub("r:wf_done")).toBeUndefined();
  });

  it("puts a live run's position after the recipe and before the launching chat", async () => {
    await render({
      sessions: [],
      runs: [
        {
          ...runAt("running"),
          name: "review-auth",
          workflow_name: "code-review",
          standing: { node: "build", kind: "step" },
          parent_chat_id: "c-launcher",
          parent_chat_name: "Rebuild the rail",
        },
      ],
    });
    expect(sub("r:wf_1")).toBe("code-review · at build · from Rebuild the rail");
  });

  it("states no duration for a live run, whose updated_at is its last start", async () => {
    await render({
      sessions: [],
      runs: [
        {
          ...runAt("running"),
          workflow_id: "wf_live",
          created_at: 1000,
          started_at: 1000,
          updated_at: 901000,
        },
        {
          ...runAt("paused"),
          workflow_id: "wf_held",
          created_at: 1000,
          started_at: 1000,
          updated_at: 901000,
        },
      ],
    });
    expect(sub("r:wf_live")).toBeUndefined();
    expect(sub("r:wf_held")).toBeUndefined();
  });

  it("shows the time relative at a glance and absolute on demand", async () => {
    // One vocabulary: relative under a day, a date beyond, the full timestamp as tooltip.
    const recent = Date.now() - 5 * 60_000;
    const old = Date.UTC(2024, 8, 12, 10, 0, 0);
    await render({
      sessions: [
        { ...chatRow, session_id: "sess_recent", updated_at: recent },
        { ...chatRow, session_id: "sess_old", updated_at: old },
      ],
      runs: [],
    });
    const recentTime = rowOf("s:sess_recent").querySelector<HTMLElement>("time.entry-time")!;
    expect(recentTime.textContent).toBe("5 minutes ago");
    expect(recentTime.getAttribute("data-tooltip")).toBe(absoluteTime(recent));
    expect(recentTime.getAttribute("datetime")).toBe(new Date(recent).toISOString());
    const oldTime = rowOf("s:sess_old").querySelector<HTMLElement>("time.entry-time")!;
    expect(oldTime.textContent).toBe(formatShortDate(old, { year: true }));
    // Inside the open control, at the trailing end of the title line.
    expect(openBtn(rowOf("s:sess_recent")).contains(recentTime)).toBe(true);
  });
});

// History types like Find in chat: the same pause, Enter at once, and a floor under which typing alone does not
// read every chat.
describe("history: when the cross-chat search runs", () => {
  beforeEach(resetAll);
  afterEach(() => {
    vi.useRealTimers();
  });

  const ANSWER = { matches: [match()], spread: false, scanned: 2, matched: 1, truncated: false };

  async function openBox(): Promise<HTMLInputElement> {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    mountView();
    dispatch.mockResolvedValue({ sessions: [], runs: [] });
    searchDispatch.mockResolvedValue(ANSWER as never);
    const { loadHistoryView } = await freshModule();
    loadHistoryView();
    await openFind();
    return document.getElementById("hist-search-input") as HTMLInputElement;
  }

  function type(input: HTMLInputElement, value: string): void {
    input.value = value;
    input.dispatchEvent(new Event("input"));
  }

  function enter(input: HTMLInputElement): void {
    input.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }),
    );
  }

  it("searches once the reader pauses for 300 ms, not before", async () => {
    const input = await openBox();
    type(input, "deadset security failure");
    vi.advanceTimersByTime(299);
    expect(searchDispatch).not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(searchDispatch).toHaveBeenCalledExactlyOnceWith("deadset security failure");
  });

  it("waits for three characters while typing, says so, and searches any length on Enter", async () => {
    const input = await openBox();
    type(input, "ab");
    vi.advanceTimersByTime(1000);
    await vi.waitFor(() => {
      expect(document.getElementById("hist-search-note")?.textContent).toBe(
        "Type 3 characters, or press Enter to search",
      );
    });
    expect(searchDispatch).not.toHaveBeenCalled();

    enter(input);
    expect(searchDispatch).toHaveBeenCalledExactlyOnceWith("ab");
  });

  it("counts no space toward the three characters", async () => {
    const input = await openBox();
    type(input, "a b");
    vi.advanceTimersByTime(1000);
    expect(searchDispatch).not.toHaveBeenCalled();
  });

  it("labels a row whose words no single message holds", async () => {
    const input = await openBox();
    searchDispatch.mockResolvedValue({ ...ANSWER, matches: [match({ spread: true })] } as never);
    type(input, "deadset security failure");
    enter(input);
    await vi.waitFor(() => {
      expect(chatsPane().querySelector(".entry-sub")?.textContent).toBe(
        "Words spread across messages: we moved the cache to redis",
      );
    });
  });
});

// A read the server refused while no engine was ready is asked again when the engine is back.
describe("history: the engine's return", () => {
  beforeEach(resetAll);

  const answered = {
    sessions: [chatRow],
    runs: [runRow],
    sessions_state: "ready",
    runs_state: "ready",
  };

  it("re-asks a list that could not read the runs, and not one that answered", async () => {
    await render({ ...answered, runs: [], runs_state: "unavailable" });
    dispatch.mockClear();
    dispatch.mockResolvedValue(answered);

    emitBus(BUS_ENGINE_READY);
    await vi.waitFor(() => {
      expect(keysIn(runsPane())).toEqual(["r:wf_1"]);
    });
    expect(dispatch).toHaveBeenCalledTimes(1);

    dispatch.mockClear();
    emitBus(BUS_ENGINE_READY);
    await Promise.resolve();
    expect(dispatch, "a list that answered").not.toHaveBeenCalled();
  });

  it("re-asks a list whose read failed", async () => {
    await render(answered);
    dispatch.mockResolvedValue(null);
    current?.refreshHistoryView();
    await vi.waitFor(() => {
      expect(keysIn(chatsPane())).toEqual([]);
    });
    dispatch.mockClear();
    dispatch.mockResolvedValue(answered);

    emitBus(BUS_ENGINE_READY);
    await vi.waitFor(() => {
      expect(keysIn(chatsPane())).toEqual(["s:sess_chat"]);
    });
    expect(dispatch).toHaveBeenCalledTimes(1);
  });

  it("sends no second read while the first is out, and one more after it", async () => {
    mountView();
    let answer: (d: unknown) => void = () => undefined;
    dispatch.mockReturnValueOnce(
      new Promise((resolve) => {
        answer = resolve;
      }),
    );
    const { loadHistoryView, refreshHistoryView } = await freshModule();
    loadHistoryView();
    refreshHistoryView();
    await vi.waitFor(() => {
      expect(dispatch).toHaveBeenCalledTimes(1);
    });

    emitBus(BUS_ENGINE_READY);
    emitBus(BUS_ENGINE_READY);
    await Promise.resolve();
    expect(dispatch, "a second sessions read beside the first").toHaveBeenCalledTimes(1);
    dispatch.mockResolvedValue(answered);
    answer({ ...answered, runs: [], runs_state: "unavailable" });
    await vi.waitFor(() => {
      expect(dispatch, "one more read after it").toHaveBeenCalledTimes(2);
    });
    await vi.waitFor(() => {
      expect(keysIn(runsPane())).toEqual(["r:wf_1"]);
    });
  });

  it("asks nothing while the page is off screen", async () => {
    const view = await render({ ...answered, runs_state: "unavailable" });
    view.style.display = "none";
    dispatch.mockClear();

    emitBus(BUS_ENGINE_READY);
    await Promise.resolve();
    expect(dispatch).not.toHaveBeenCalled();
  });
});
