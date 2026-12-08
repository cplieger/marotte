import { describe, it, expect, vi, beforeAll, afterAll, beforeEach, afterEach } from "vitest";

import indexHtml from "../static/index.html?raw";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import type * as Router from "./router.js";
import type * as History from "./history.js";
import type * as DeviceView from "./device-view.js";
import type * as Store from "./store.js";
import type * as RunStore from "./run-store.js";
import type * as ComposerState from "./composer-state.js";
import type * as ContextMenu from "./context-menu.js";
import type * as ChatExport from "./chat-export.js";
import type * as Toast from "./toast.js";
import type * as Transport from "./transport.js";
import type * as ApiClient from "./api-client.js";
import type * as Chat from "./chat.js";
import type * as StoreLoad from "./store-load.js";
import type * as RouteApply from "./route-apply.js";
import type * as FindDispatch from "./find-dispatch.js";

vi.mock("./router.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Router>()),
  pushRoute: vi.fn(),
  replaceRoute: vi.fn(),
}));
// The page's own lists are not this suite's subject; where History shows and what it selects are.
vi.mock("./history.js", async (importOriginal) => ({
  ...(await importOriginal<typeof History>()),
  refreshHistoryView: vi.fn(),
}));
vi.mock("./device-view.js", async (importOriginal) => {
  let active = "";
  return {
    ...(await importOriginal<typeof DeviceView>()),
    activeView: vi.fn(() => active),
    setActiveView: vi.fn((id: string) => {
      active = id;
    }),
  };
});
vi.mock("./store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Store>()),
  ...(await import("./__test-helpers__/store-mock.js")).storeMock,
}));
vi.mock("./run-store.js", async (importOriginal) => ({
  ...(await importOriginal<typeof RunStore>()),
  runLabelOf: vi.fn(() => ""),
}));
vi.mock("./composer-state.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ComposerState>()),
  retargetComposer: vi.fn(),
  adoptUnownedComposer: vi.fn(),
  giveBackComposerText: vi.fn(),
  saveComposerState: vi.fn(),
  restoreComposerState: vi.fn(),
  flushComposerDraft: vi.fn(),
  dropComposerState: vi.fn(),
  seedComposerState: vi.fn(),
  adoptRemoteComposerState: vi.fn(),
  noteComposerText: vi.fn(),
  initComposerState: vi.fn(),
  _resetComposerStateForTest: vi.fn(),
}));
vi.mock("./context-menu.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ContextMenu>()),
  showContextMenu: vi.fn(),
}));
vi.mock("./chat-export.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ChatExport>()),
  downloadChatExport: vi.fn(),
}));
vi.mock("./toast.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Toast>()),
  ...(await import("./__test-helpers__/toast-mock.js")).toastMock(),
}));
vi.mock("./transport.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Transport>()),
  ...(await import("./__test-helpers__/tabs-server.js")).tabTransportMock(),
}));
vi.mock("./chat.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Chat>()),
  switchSession: vi.fn(),
  resolveUnknownChat: vi.fn(),
}));
vi.mock("./store-load.js", async (importOriginal) => ({
  ...(await importOriginal<typeof StoreLoad>()),
  chatListLoaded: vi.fn(() => true),
  serverMayAnswer: vi.fn(() => true),
}));
vi.mock("./api-client.js", async (importOriginal) => {
  const tabs = (await import("./__test-helpers__/tabs-server.js")).tabListRead();
  return {
    ...(await importOriginal<typeof ApiClient>()),
    apiGetTyped: vi.fn((path: string) => tabs(path)),
    apiGet: vi.fn(() => Promise.resolve(null)),
  };
});

import {
  activateTab,
  adoptSubject,
  closeTab,
  getActiveTabId,
  getActiveTabKind,
  getActiveTabRoute,
  openTab,
  refreshActiveView,
  setOnEmpty,
  tabIdFor,
  EMPTY_RESPAWN_MS,
  _resetForTest,
} from "./tabs.js";
import { pushRoute } from "./router.js";
import { error as toastError } from "./toast.js";
import { maybeEl, queryEl } from "./dom.js";
import { afterNextPaint } from "./next-paint.js";
import { registerFind } from "./find-registry.js";
import type { PageFind } from "./find-registry.js";
import { registerTabOpeners, _resetTabOpenersForTest } from "./tab-materialize.js";
import { ingestTabsChanged, listTabs, _resetTabsSyncForTest } from "./tabs-sync.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { bindTabsSync, fakeSubject, tabServer } from "./__test-helpers__/tabs-server.js";
import { until } from "./__test-helpers__/until.js";
import { ActionError } from "./actions/index.js";

bindTabsSync({ ingest: ingestTabsChanged, list: listTabs });

let shell: HTMLElement;
let style: HTMLStyleElement;
// Imported once the shell exists: their graphs read the shipped DOM at import.
let applyRoute: typeof RouteApply.applyRoute;
let handleFindKey: typeof FindDispatch.handleFindKey;
/** Every chat view's load; a case makes one chat's refuse. */
const chatRefresh = vi.fn((_chatID: string, _signal: AbortSignal) => Promise.resolve());

beforeAll(async () => {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  for (const s of doc.querySelectorAll("script")) {
    s.remove();
  }
  shell = document.createElement("div");
  for (const n of [...doc.body.childNodes]) {
    shell.appendChild(document.importNode(n, true));
  }
  document.body.appendChild(shell);
  style = mountAppCSS();
  // Imported once the shell exists: its graph reads the shipped DOM at import.
  const { initHistorySection } = await import("./history-section.js");
  initHistorySection();
  // Loaded once the shell exists, so the lazy import showing History makes resolves at once.
  await import("./history.js");
  ({ applyRoute } = await import("./route-apply.js"));
  ({ handleFindKey } = await import("./find-dispatch.js"));
});

afterAll(() => {
  shell.remove();
  style.remove();
});

beforeEach(() => {
  tabServer.reset();
  _resetTabsSyncForTest();
  _resetTabOpenersForTest();
  registerTabOpeners({
    chat: {
      prefetch: vi.fn(),
      select: vi.fn(),
      loadFailed: vi.fn(),
      show: vi.fn(),
      refresh: chatRefresh,
      close: vi.fn(),
      dot: () => "",
    },
    editor: { show: vi.fn(), refresh: vi.fn(), close: vi.fn(), move: vi.fn() },
    run: { show: vi.fn(), refresh: vi.fn() },
    subagent: { show: vi.fn(), refresh: vi.fn() },
    spec: { show: vi.fn(), refresh: vi.fn() },
  });
  resetActionFramework();
  _resetForTest();
  // A row an earlier case closed may still be playing its exit, still marked selected.
  for (const id of ["tab-list", "pinned-list", "bot-list"]) {
    el(id).replaceChildren();
  }
  vi.mocked(pushRoute).mockClear();
  chatRefresh.mockImplementation(() => Promise.resolve());
});

afterEach(() => {
  _resetTabsSyncForTest();
});

/** Through dom.ts, which also finds a hidden view parked off the page. */
function el<T extends HTMLElement>(id: string): T {
  const e = maybeEl<T>(id);
  if (e === null) {
    throw new Error(`no #${id}`);
  }
  return e;
}

/** Eight tasks, then past the next paint: queued after any activation half, which runs there. */
async function settle(): Promise<void> {
  for (let i = 0; i < 8; i++) {
    await new Promise((r) => {
      setTimeout(r, 0);
    });
  }
  await new Promise<void>((r) => {
    afterNextPaint(r);
  });
}

const SECTIONS = ["tab-list", "pinned-list", "bot-list", "history-list"] as const;

/** Every row the sidebar's sections draw, by its visible name. */
function sectionRowNames(): string[] {
  return SECTIONS.flatMap((id) =>
    [...el(id).querySelectorAll<HTMLElement>(".tab:not(.exiting), li")].map((n) =>
      n.textContent.trim(),
    ),
  );
}

function selectedRows(): string[] {
  return SECTIONS.flatMap((id) =>
    [...el(id).querySelectorAll<HTMLElement>(".tab.active, [aria-selected='true']")].map(
      (n) => n.dataset["tabId"] ?? n.textContent.trim(),
    ),
  );
}

function historyShown(): boolean {
  return !el("history-view").classList.contains("hidden");
}

function footRowSelected(): boolean {
  const row = el("history-more");
  return row.classList.contains("active") && row.getAttribute("aria-current") === "page";
}

function footRowDeselected(): boolean {
  const row = el("history-more");
  return !row.classList.contains("active") && !row.hasAttribute("aria-current");
}

/** Press More, the History section's last row: a closed chat in the server's list draws the
 *  section, and an unfold shows More. */
async function pressMore(): Promise<void> {
  if (el("history-section").hidden) {
    tabServer.emitRecent([
      { ref: "c-closed", record: "r-c-closed", name: "Closed", closed_at: Date.now() },
    ]);
    await Promise.resolve();
  }
  const toggle = el("history-section").querySelector<HTMLButtonElement>(".side-section-toggle");
  if (toggle?.getAttribute("aria-expanded") === "false") {
    toggle.click();
  }
  el("history-more").click();
}

function lastRoute(): unknown {
  return vi.mocked(pushRoute).mock.lastCall?.[0];
}

/** History on screen as a destination, with no tab of its own. */
function expectHistoryPane(opens: number, tab: "chats" | "runs" = "chats"): void {
  expect(
    sectionRowNames().filter((n) => n === "History"),
    "no History row",
  ).toEqual([]);
  expect(opensSent(), "no open_tab is sent").toBe(opens);
  expect(selectedRows(), "no section row is drawn selected").toEqual([]);
  expect(historyShown(), "the History view shows").toBe(true);
  expect(footRowSelected(), "More is selected").toBe(true);
  expect(getActiveTabId()).toBe("");
  expect(getActiveTabKind()).toBeNull();
  expect(lastRoute()).toEqual({ kind: "history", tab });
}

async function openSingletons(): Promise<{ settings: string; git: string }> {
  await openTab({ kind: "settings" });
  await openTab({ kind: "git" });
  await settle();
  return { settings: tabIdFor("settings"), git: tabIdFor("git") };
}

function opensSent(): number {
  return tabServer.sentOfType("open_tab").length;
}

describe("History from the History section's More, with no tab", () => {
  it("shows the History view from More, adding no tab", async () => {
    const { git } = await openSingletons();
    const opens = opensSent();
    const count = tabServer.subjects().length;
    const sidebar = el("sidebar");
    sidebar.classList.add("open");

    await pressMore();
    expect(sidebar.classList.contains("open"), "the phone drawer closes").toBe(false);
    await settle();

    expectHistoryPane(opens);
    expect(tabServer.subjects()).toHaveLength(count);
    expect(el("history-more").hasAttribute("aria-pressed"), "a destination, not a toggle").toBe(
      false,
    );
    expect(getActiveTabRoute()).toEqual({ kind: "history", tab: "chats" });
    expect(
      el(`tab-list`).querySelector(`[data-tab-id="${git}"]`),
      "git stays a row",
    ).not.toBeNull();
  });

  it("shows it from the /history route, a deep link and Back alike", async () => {
    await openSingletons();
    const opens = opensSent();

    await applyRoute({ kind: "history" }, "deeplink");
    await settle();
    expectHistoryPane(opens);

    await activateTab(tabIdFor("git"));
    await settle();
    await applyRoute({ kind: "history" }, "history");
    await settle();
    expectHistoryPane(opens);
  });

  it("keeps History on a second press of More", async () => {
    await pressMore();
    await settle();
    await pressMore();
    await settle();

    expect(historyShown()).toBe(true);
    expect(footRowSelected()).toBe(true);
  });

  it("leaves History for the tab under it and for another tab, deselecting More", async () => {
    const { settings, git } = await openSingletons();
    for (const to of [git, settings]) {
      await pressMore();
      await settle();
      expect(historyShown()).toBe(true);

      await activateTab(to);
      await settle();

      expect(historyShown(), `left for ${to}`).toBe(false);
      expect(footRowDeselected()).toBe(true);
      expect(getActiveTabId()).toBe(to);
      expect(selectedRows()).toEqual([to]);
    }
  });

  it("leaves History for a new chat and for an open that activates", async () => {
    await openSingletons();
    await pressMore();
    await settle();

    // New chat's door: chat.ts adopts the minted subject, then activates it. The outgoing view stays
    // up until the chat paints (transcript-cover.ts `deferReveal`), so the selection is the read.
    adoptSubject(fakeSubject("t-new", { kind: "chat", ref: "c-new" }));
    await activateTab("t-new");
    await settle();
    expect(footRowDeselected()).toBe(true);
    expect(selectedRows()).toEqual(["t-new"]);
    expect(getActiveTabId()).toBe("t-new");

    await pressMore();
    await settle();
    await openTab({ kind: "docs" });
    await settle();
    expect(historyShown()).toBe(false);
    expect(footRowDeselected()).toBe(true);
    expect(getActiveTabKind()).toBe("docs");
  });

  it("leaves History on Back to a tab's route", async () => {
    const { settings } = await openSingletons();
    await pressMore();
    await settle();

    await applyRoute({ kind: "settings", tab: "general" }, "history");
    await settle();

    expect(historyShown()).toBe(false);
    expect(footRowDeselected()).toBe(true);
    expect(getActiveTabId()).toBe(settings);
  });

  it("stays up when the tab under it closes, and leaving lands on its successor", async () => {
    const { settings, git } = await openSingletons();
    await pressMore();
    await settle();

    await closeTab(git);
    await settle();

    expect(historyShown(), "a close's successor does not take the view").toBe(true);
    expect(footRowSelected()).toBe(true);
    expect(selectedRows()).toEqual([]);
    expect(getActiveTabId()).toBe("");

    await activateTab(settings);
    await settle();
    expect(historyShown()).toBe(false);
    expect(getActiveTabId()).toBe(settings);
  });

  it("stays up when a refused close puts the tab under it back", async () => {
    const { git } = await openSingletons();
    await pressMore();
    await settle();

    tabServer.failNext("close_tab", 500);
    await closeTab(git);
    await settle();

    expect(tabIdFor("git"), "the tab is back").toBe(git);
    expect(historyShown()).toBe(true);
    expect(footRowSelected()).toBe(true);
    expect(selectedRows()).toEqual([]);
  });

  it("waits to respawn a chat into an emptied strip while History shows", async () => {
    await openTab({ kind: "settings" });
    await settle();
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    await pressMore();
    await settle();

    await closeTab(tabIdFor("settings"));
    await new Promise((r) => setTimeout(r, EMPTY_RESPAWN_MS + 100));

    expect(onEmpty).not.toHaveBeenCalled();
    expect(historyShown()).toBe(true);
    expect(footRowSelected()).toBe(true);
  });

  it("drops a respawn armed before it opens, so the respawned chat never takes the view", async () => {
    await openTab({ kind: "settings" });
    await settle();
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    // A frozen clock, so the respawn the close arms cannot fire before the press however slow the
    // run is.
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    try {
      const closed = closeTab(tabIdFor("settings"));
      await vi.advanceTimersByTimeAsync(0);
      await closed;
      await vi.advanceTimersByTimeAsync(0);
      expect(onEmpty, "armed, not yet fired").not.toHaveBeenCalled();

      await pressMore();
      await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS + 100);
    } finally {
      vi.useRealTimers();
    }
    await settle();

    expect(onEmpty).not.toHaveBeenCalled();
    expect(historyShown()).toBe(true);
    expect(footRowSelected()).toBe(true);
  });

  it("returns to History when a switch from it fails", async () => {
    const { git } = await openSingletons();
    adoptSubject(fakeSubject("t-b", { kind: "chat", ref: "c-b" }));
    await settle();
    chatRefresh.mockImplementation((chatID) =>
      chatID === "c-b"
        ? Promise.reject(new ActionError("bad request", { status: 400 }))
        : Promise.resolve(),
    );
    await pressMore();
    await settle();

    el("tab-list").querySelector<HTMLElement>('[data-tab-id="t-b"]')?.focus();
    await activateTab("t-b");
    await settle();

    expect(historyShown(), "back on History").toBe(true);
    expect(document.activeElement, "focus followed the return").toBe(el("history-more"));
    expect(footRowSelected()).toBe(true);
    expect(selectedRows()).toEqual([]);
    expect(getActiveTabRoute()).toEqual({ kind: "history", tab: "chats" });
    expect(lastRoute()).toEqual({ kind: "history", tab: "chats" });

    await applyRoute({ kind: "chat", id: "" }, "deeplink");
    await settle();
    expect(getActiveTabId(), "the tab under History is the one it covered").toBe(git);
  });

  it("puts focus on History's pane pill when a switch from it fails and no More is drawn", async () => {
    await openSingletons();
    adoptSubject(fakeSubject("t-b", { kind: "chat", ref: "c-b" }));
    await settle();
    chatRefresh.mockImplementation((chatID) =>
      chatID === "c-b"
        ? Promise.reject(new ActionError("bad request", { status: 400 }))
        : Promise.resolve(),
    );
    await applyRoute({ kind: "history" }, "deeplink");
    await settle();
    expect(el("history-section").hidden, "nothing closed, so no section").toBe(true);

    el("tab-list").querySelector<HTMLElement>('[data-tab-id="t-b"]')?.focus();
    await activateTab("t-b");
    await settle();

    expect(historyShown(), "back on History").toBe(true);
    const pill = el("history-view").querySelector('[data-history-tab][aria-selected="true"]');
    expect(pill, "the shown pane's pill").not.toBeNull();
    expect(document.activeElement).toBe(pill);
  });

  it("says only what failed when a switch from History fails offline", async () => {
    await openSingletons();
    adoptSubject(fakeSubject("t-b", { kind: "chat", ref: "c-b" }));
    await settle();
    chatRefresh.mockImplementation((chatID) =>
      chatID === "c-b"
        ? Promise.reject(new ActionError("network", { status: 0, code: "network" }))
        : Promise.resolve(),
    );
    await pressMore();
    await settle();

    vi.mocked(toastError).mockClear();
    await activateTab("t-b");
    await until(() => vi.mocked(toastError).mock.calls.length > 0, "the switch's refusal toast", {
      timeout: 5000,
    });
    await settle();

    expect(historyShown(), "back on History").toBe(true);
    expect(vi.mocked(toastError).mock.calls.map(([message]) => message)).toEqual([
      "Could not reach marotte.",
    ]);
  });

  it("returns to History over the tab it covered when a switch to that tab fails", async () => {
    adoptSubject(fakeSubject("t-a", { kind: "chat", ref: "c-a" }));
    adoptSubject(fakeSubject("t-b", { kind: "chat", ref: "c-b" }));
    await settle();
    await activateTab("t-b");
    await settle();
    await activateTab("t-a");
    await settle();
    await pressMore();
    await settle();
    chatRefresh.mockImplementation((chatID) =>
      chatID === "c-a"
        ? Promise.reject(new ActionError("bad request", { status: 400 }))
        : Promise.resolve(),
    );

    await activateTab("t-a");
    await settle();
    expect(historyShown(), "back on History").toBe(true);

    chatRefresh.mockImplementation(() => Promise.resolve());
    await applyRoute({ kind: "chat", id: "" }, "deeplink");
    await settle();
    expect(getActiveTabId(), "the tab under History is the one it covered").toBe("t-a");
  });

  it("refreshes History's lists and no chat on an invalidation while it shows", async () => {
    adoptSubject(fakeSubject("t-a", { kind: "chat", ref: "c-a" }));
    await settle();
    await activateTab("t-a");
    await settle();
    await pressMore();
    await settle();
    const { refreshHistoryView } = await import("./history.js");
    chatRefresh.mockClear();
    vi.mocked(refreshHistoryView).mockClear();

    refreshActiveView();
    await settle();

    expect(refreshHistoryView).toHaveBeenCalledOnce();
    expect(chatRefresh).not.toHaveBeenCalled();
  });

  it("leaves for the tab under it on an open naming the root route", async () => {
    const { git } = await openSingletons();
    await pressMore();
    await settle();

    await applyRoute({ kind: "chat", id: "" }, "deeplink");
    await settle();

    expect(historyShown()).toBe(false);
    expect(footRowDeselected()).toBe(true);
    expect(getActiveTabId()).toBe(git);
    expect(el("git-view").classList.contains("hidden"), "git's view shows").toBe(false);
    expect(lastRoute()).toEqual({ kind: "git", tab: "changes" });
  });

  it("leaves for the empty strip on an open naming the root route, then respawns once", async () => {
    await openTab({ kind: "settings" });
    await settle();
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    await pressMore();
    await settle();
    await closeTab(tabIdFor("settings"));
    await settle();

    await applyRoute({ kind: "chat", id: "" }, "deeplink");
    await settle();
    expect(historyShown()).toBe(false);
    expect(footRowDeselected()).toBe(true);

    await new Promise((r) => setTimeout(r, EMPTY_RESPAWN_MS + 100));
    expect(onEmpty).toHaveBeenCalledOnce();
  });

  it("reopens on the pane it last showed", async () => {
    const { git } = await openSingletons();
    await pressMore();
    await settle();
    queryEl<HTMLButtonElement>('[data-history-tab="runs"]')?.click();
    await settle();
    await activateTab(git);
    await settle();

    await pressMore();
    await settle();

    expect(historyShown()).toBe(true);
    expect(getActiveTabRoute()).toEqual({ kind: "history", tab: "runs" });
    expect(queryEl<HTMLElement>('[data-history-panel="runs"]')?.classList.contains("hidden")).toBe(
      false,
    );
  });

  it("reopens on the pane a link showed it on", async () => {
    const { git } = await openSingletons();
    await applyRoute({ kind: "history", tab: "runs" }, "deeplink");
    await settle();
    await activateTab(git);
    await settle();

    await pressMore();
    await settle();

    expect(getActiveTabRoute()).toEqual({ kind: "history", tab: "runs" });
  });

  it("routes its Chats and Runs pills with no tab", async () => {
    const opens = opensSent();
    await pressMore();
    await settle();

    queryEl<HTMLButtonElement>('[data-history-tab="runs"]')?.click();
    await settle();
    expectHistoryPane(opens, "runs");
    expect(getActiveTabRoute()).toEqual({ kind: "history", tab: "runs" });

    queryEl<HTMLButtonElement>('[data-history-tab="chats"]')?.click();
    await settle();
    expectHistoryPane(opens, "chats");

    await applyRoute({ kind: "history", tab: "runs" }, "deeplink");
    await settle();
    expectHistoryPane(opens, "runs");
    const runs = queryEl<HTMLElement>('[data-history-panel="runs"]');
    expect(runs?.classList.contains("hidden")).toBe(false);
  });

  // Both panes scroll in `#history-view`: each is its own page, so it opens at its own place, a
  // link landing on the other pane included.
  it("opens each pane at its own scroll position, the top for one not read before", async () => {
    const { git } = await openSingletons();
    await pressMore();
    await settle();
    const fill = (pane: string): HTMLElement => {
      const filler = document.createElement("div");
      filler.style.blockSize = "4000px";
      queryEl<HTMLElement>(`[data-history-panel="${pane}"]`)?.append(filler);
      return filler;
    };
    const fillers = [fill("chats"), fill("runs")];
    const view = el("history-view");
    const readAt = async (top: number): Promise<void> => {
      const done = new Promise((r) => {
        view.addEventListener("scroll", r, { once: true });
      });
      view.scrollTop = top;
      await done;
    };
    try {
      await readAt(900);
      queryEl<HTMLButtonElement>('[data-history-tab="runs"]')?.click();
      await settle();
      expect(view.scrollTop, "Runs was never read").toBe(0);
      await readAt(300);
      queryEl<HTMLButtonElement>('[data-history-tab="chats"]')?.click();
      await settle();
      expect(view.scrollTop, "Chats comes back where it was read").toBe(900);

      await activateTab(git);
      await settle();
      await applyRoute({ kind: "history", tab: "runs" }, "deeplink");
      await settle();
      expect(view.scrollTop, "a link to Runs lands on Runs' own place").toBe(300);
    } finally {
      for (const f of fillers) {
        f.remove();
      }
    }
  });

  it("sends Ctrl-F to History's find while it shows", async () => {
    await pressMore();
    await settle();
    const open = vi.fn(() => true);
    const stub: PageFind = {
      open,
      toggle: vi.fn(),
      focused: () => false,
      kind: () => "search",
    };
    registerFind("history", stub);

    const e = new KeyboardEvent("keydown", { key: "f", ctrlKey: true, cancelable: true });
    handleFindKey(e);

    expect(open).toHaveBeenCalledOnce();
    expect(e.defaultPrevented).toBe(true);
  });

  it("opens with 48 tabs open, taking no slot", async () => {
    for (let i = 0; i < 48; i++) {
      adoptSubject(fakeSubject(`t-${String(i)}`, { kind: "chat", ref: `c-${String(i)}` }));
    }
    tabServer.failNext("open_tab", 409, "48 tabs are open", "tab_cap");
    await settle();
    const opens = opensSent();

    await pressMore();
    await settle();

    expectHistoryPane(opens);
  });
});
