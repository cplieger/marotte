// The tab strip as a PROJECTION. No case opens a tab by calling a mutator: each dispatches against
// `__test-helpers__/tabs-server.ts`, and opens/closes are awaited (they resolve once the row is IN
// the projection). Ids are opaque, addressed by `tabIdFor`. Mostly "event-first"; ordering is
// `tabs-projection.test.ts`'s subject.

import type * as Dom from "./dom.js";
import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import type { CloseImpact } from "./wire/types.gen.js";
import type { Mock } from "vitest";
import { computed, effect } from "@cplieger/reactive";
import { mountLiveRegions } from "./legacy-ui/announce.js";

// Mock dependencies that tabs.ts imports at module level.
vi.mock("./router.js", () => ({ pushRoute: vi.fn(), replaceRoute: vi.fn() }));
vi.mock("./icons.js", () => ({
  ICON_MODEL_UI: "",
  ICON_CLOSE: "",
  ICON_TAB_CHAT: "",
  ICON_TAB_SETTINGS: "",
  ICON_TAB_GIT: "",
  ICON_TAB_FILES: "",
  ICON_TAB_RUN: "",
  ICON_TAB_WEB: "",
  ICON_TAB_AGENT: "",
  // roles.ts is in this graph now (tab-materialize.ts derives a delegate tab's
  // label from it), and Browser Mode links for real rather than reading
  // properties off a namespace object, so every name it imports has to be here.
  ICON_TAB_PLAN: "",
  ICON_TAB_SPEC: "",
  ICON_TAB_QUICK_SPEC: "",
  ICON_TAB_BUG: "",
  ICON_TAB_AUTONOMOUS: "",
  ICON_TAB_REVIEW: "",
  ICON_SUBAGENT_INTROSPECT: "",
  ICON_SUBAGENT_GATHERER: "",
  ICON_SUBAGENT_TASK: "",
  ICON_SUBAGENT_CREATOR: "",
  ICON_TAB_EDITOR: "",
  ICON_TAB_DOCS: "",
  ICON_TAB_SUBTAB: "",
  ICON_SEND: "",
  ICON_ALERT: "",
  ICON_PIN_FILLED: "",
}));
// The active tab is this SCREEN's, so it is written per field to its own module
// rather than folded into any shared document. Stubbed here so the cases below
// can read it back without touching localStorage.
vi.mock("./device-view.js", async (importOriginal) => {
  let active = "";
  return {
    ...(await importOriginal<Record<string, unknown>>()),
    activeView: vi.fn(() => active),
    setActiveView: vi.fn((id: string) => {
      active = id;
    }),
  };
});
vi.mock("./dom.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Dom>()),
  $: new Proxy(
    {},
    {
      get: (_t, prop: string) => {
        // tabList and promptInput are stable attached elements (keyboard navigation; last-tab close focuses
        // the composer, and the rollback reads it).
        if (prop === "tabList") {
          let tl = document.getElementById("tab-list");
          if (tl === null) {
            tl = document.createElement("div");
            tl.id = "tab-list";
            document.body.appendChild(tl);
          }
          return tl;
        }
        if (prop === "pinnedList" || prop === "botList") {
          const id = prop === "pinnedList" ? "pinned-list" : "bot-list";
          let pl = document.getElementById(id);
          if (pl === null) {
            pl = document.createElement("div");
            pl.id = id;
            document.body.appendChild(pl);
          }
          return pl;
        }
        if (prop === "sidebar") {
          let sidebar = document.getElementById("sidebar");
          if (sidebar === null) {
            sidebar = document.createElement("aside");
            sidebar.id = "sidebar";
            document.body.appendChild(sidebar);
          }
          return sidebar;
        }
        if (prop === "promptInput") {
          let input = document.getElementById("prompt-input");
          if (input === null) {
            input = document.createElement("textarea");
            input.id = "prompt-input";
            document.body.appendChild(input);
          }
          return input;
        }
        return document.createElement("div");
      },
    },
  ),
  // `byId` (page-title.ts, every view switch) must exist for real ESM linking.
  setBusy: vi.fn(),
  byId: (id: string) => {
    let el = document.getElementById(id);
    if (el === null) {
      el = document.createElement("span");
      el.id = id;
      document.body.appendChild(el);
    }
    return el;
  },
}));
// Type-only, for the `importOriginal` below.
import type * as TabsDrag from "./tabs-drag.js";
// Spreading the original keeps `exceedsSlop` real, so the tap-vs-drag cases below
// measure against the production slop rather than a restated number that could drift.
vi.mock("./tabs-drag.js", async (importOriginal) => ({
  ...(await importOriginal<typeof TabsDrag>()),
  attachDrag: vi.fn(),
  setReorderCallback: vi.fn(),
  setMoveCallback: vi.fn(),
  setCloseCallback: vi.fn(),
  yieldDragToMenu: vi.fn(() => true),
}));
// The COMPLETE store helper (the factory's name stores, the close's active-pointer writers, and
// what actions/chat.js links): a partial factory fails the file when store.ts grows an export.
vi.mock("./store.js", () =>
  import("./__test-helpers__/store-mock.js").then((m) => ({ ...m.storeMock })),
);
vi.mock("./run-store.js", () => ({
  // Inert here; a Browser-Mode mock is linked as real ESM, so a name any module in the graph
  // reaches has to exist on it.
  runLabelOf: vi.fn(() => ""),
}));
// The composer half of the close gesture: retargeting and the failed-send
// restore are per-chat state this suite does not stage, so both are inert.
vi.mock("./composer-state.js", () => ({
  adoptUnownedComposer: vi.fn(),
  retargetComposer: vi.fn(),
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
vi.mock("./context-menu.js", () => ({ showContextMenu: vi.fn() }));
// A web tab's spec reaches its preview through a lazy import; spied so a retarget's release and show are seen.
const web = vi.hoisted(() => ({
  show: vi.fn<(path: string) => void>(),
  release: vi.fn<(path: string) => void>(),
}));
vi.mock("./web-view.js", () => ({ showWebTab: web.show, releaseWebTab: web.release }));
const files = vi.hoisted(() => ({ show: vi.fn() }));
vi.mock("./files.js", () => ({ showFilesTab: files.show, releaseFilesTab: vi.fn() }));
vi.mock("./chat-export.js", () => ({ downloadChatExport: vi.fn() }));
vi.mock("./toast.js", () => import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock()));
// The fake collection: `send` answers the four tab commands off it, `newOpID`
// mints the correlation id, and `apiGetTyped` is the boot read.
vi.mock("./transport.js", () =>
  import("./__test-helpers__/tabs-server.js").then((m) => m.tabTransportMock()),
);
vi.mock("./api-client.js", () =>
  import("./__test-helpers__/tabs-server.js").then((m) => ({
    apiBlobOrError: vi.fn(),
    apiGetTyped: m.tabListRead(),
    // Present-but-inert so real-ESM linking succeeds: tabs.ts imports
    // `normalizeDirPath` from files-shared.js, which imports this name. No case
    // here reaches a listing fetch.
    apiGet: vi.fn(() => Promise.resolve(null)),
  })),
);

import {
  openTab,
  openEditorView,
  openRunTab,
  activateRestoredTab,
  showUnshownTab,
  closeTab,
  activateTab,
  renameTab,
  hasTab,
  tabIdFor,
  tabIdForRoute,
  getActiveTabId,
  getActiveTabKind,
  tabSetVersion,
  activeChatRef,
  setOnEmpty,
  EMPTY_RESPAWN_MS,
  setTabPinned,
  openFilesView,
  toggleFilesView,
  filesTabForRoute,
  refreshActiveView,
  subscribeTabCues,
  registerTabNotice,
  registerCloseGate,
  claimNavigation,
  navigationHeld,
  setSettingsTab,
  openSettingsView,
  openGitView,
  toggleSettingsView,
  getActiveTabRoute,
  subTabOf,
  _resetForTest,
} from "./tabs.js";
// The namespace, for the activation seam: a named import of an export a build lacks fails the
// whole file's linking in Browser Mode rather than only the case that calls it.
import * as tabsModule from "./tabs.js";
import { pushRoute, replaceRoute } from "./router.js";
// The REAL freshness leaf: `viewStale` is what the dispatcher spends, so a case
// that wants a FRESH view records a load the way `loadMessages` does rather than
// faking the verdict. `chat` is the one kind whose ledger can answer "fresh" at all.
import { observeStamp, _resetForTest as _resetFreshnessForTest } from "./subject-versions.js";
import { closeTabCommand } from "./actions/tabs.js";
import { exportBot } from "./actions/bots.js";
import { get as getSession } from "./store.js";
import type { Session } from "./types.js";
import { adoptUnownedComposer, retargetComposer } from "./composer-state.js";
import { info as toastInfo, error as toastErrorFn } from "./toast.js";
import {
  attachDrag,
  pointerDragActivation,
  setReorderCallback,
  setMoveCallback,
  setCloseCallback,
  yieldDragToMenu,
} from "./tabs-drag.js";
import { loadCSS, mountAppCSS, ruleBody } from "./__test-helpers__/css-rules.js";
import { $ } from "./dom.js";
import { showContextMenu } from "./context-menu.js";
import type { ContextMenuItem } from "./context-menu.js";
import type { OpenTabOutcome } from "./tabs.js";
import { registerTabOpeners, _resetTabOpenersForTest } from "./tab-materialize.js";
import type { TabOpeners } from "./tab-materialize.js";
import {
  ingestTabsChanged,
  listTabs,
  beginRemove,
  removeCommitted,
  opTimedOut,
  _resetTabsSyncForTest,
} from "./tabs-sync.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import {
  bindTabsSync,
  fakeSubject,
  tabServer,
  settleTabs,
} from "./__test-helpers__/tabs-server.js";
import { pressAfterScroll, SCROLLER_RESTED_MS } from "./__test-helpers__/fling.js";
import { until } from "./__test-helpers__/until.js";
import type { TabKind } from "./types.js";

// The harness takes the sync layer's two entry points by hand: its own module
// cannot import them, because the `api-client.js` mock factory imports the
// harness and that module is what tabs-sync reads the collection through.
bindTabsSync({ ingest: ingestTabsChanged, list: listTabs });

// The store's own reorderTabs, captured HERE because tabs.ts registers it once
// at module load and every suite below clears mocks in its beforeEach. Driving it
// is exactly what a completed drag does.
const commitDrop = vi.mocked(setReorderCallback).mock.calls[0]?.[0];
// The same for a drop into another section and a drop on History.
const commitMove = vi.mocked(setMoveCallback).mock.calls[0]?.[0];
const commitCloseDrop = vi.mocked(setCloseCallback).mock.calls[0]?.[0];

// `materializeTab` needs openers registered; a spec's `onClose` is the FACTORY's, so a teardown is
// watched through the opener it delegates to.

interface Openers {
  chatShow: Mock<TabOpeners["chat"]["show"]>;
  chatRefresh: Mock<TabOpeners["chat"]["refresh"]>;
  chatClose: Mock<TabOpeners["chat"]["close"]>;
  editorShow: Mock<TabOpeners["editor"]["show"]>;
  editorRefresh: Mock<TabOpeners["editor"]["refresh"]>;
  editorClose: Mock<TabOpeners["editor"]["close"]>;
  editorMove: Mock<TabOpeners["editor"]["move"]>;
  runShow: Mock<TabOpeners["run"]["show"]>;
  runRefresh: Mock<TabOpeners["run"]["refresh"]>;
  subagentShow: Mock<TabOpeners["subagent"]["show"]>;
  subagentRefresh: Mock<TabOpeners["subagent"]["refresh"]>;
  specShow: Mock<TabOpeners["spec"]["show"]>;
  specRefresh: Mock<TabOpeners["spec"]["refresh"]>;
}

let openers: Openers;

function registerOpeners(): void {
  openers = {
    chatShow: vi.fn<TabOpeners["chat"]["show"]>(),
    chatRefresh: vi.fn<TabOpeners["chat"]["refresh"]>(() => Promise.resolve()),
    chatClose: vi.fn<TabOpeners["chat"]["close"]>(),
    editorShow: vi.fn<TabOpeners["editor"]["show"]>(),
    editorRefresh: vi.fn<TabOpeners["editor"]["refresh"]>(),
    editorClose: vi.fn<TabOpeners["editor"]["close"]>(),
    editorMove: vi.fn<TabOpeners["editor"]["move"]>(),
    runShow: vi.fn<TabOpeners["run"]["show"]>(),
    runRefresh: vi.fn<TabOpeners["run"]["refresh"]>(),
    subagentShow: vi.fn<TabOpeners["subagent"]["show"]>(),
    subagentRefresh: vi.fn<TabOpeners["subagent"]["refresh"]>(),
    specShow: vi.fn<TabOpeners["spec"]["show"]>(),
    specRefresh: vi.fn<TabOpeners["spec"]["refresh"]>(),
  };
  registerTabOpeners({
    chat: {
      prefetch: vi.fn(),
      select: vi.fn(),
      loadFailed: vi.fn(),
      show: openers.chatShow,
      refresh: openers.chatRefresh,
      close: openers.chatClose,
      dot: () => "",
    },
    editor: {
      show: openers.editorShow,
      refresh: openers.editorRefresh,
      close: openers.editorClose,
      move: openers.editorMove,
    },
    run: { show: openers.runShow, refresh: openers.runRefresh },
    subagent: { show: openers.subagentShow, refresh: openers.subagentRefresh },
    spec: { show: openers.specShow, refresh: openers.specRefresh },
  });
}

// --- Openers the cases below drive ---

/** Open a chat tab for `ref`. Awaited, because the row lands with the frame, and its activation
 *  runs and settles before the case goes on, as a visit the reader waited out. */
async function openChat(
  ref: string,
  opts: { activate?: boolean; parent?: string; owns?: boolean } = {},
): Promise<OpenTabOutcome> {
  const outcome = await openTab({ kind: "chat", ref, ...opts });
  await visited();
  return outcome;
}

/** Run the deferred activation half now and let its refresh settle, inside the task, so no strip
 *  frame paints in between. */
async function visited(): Promise<void> {
  tabsModule.flushActivationForTest();
  // The settle is the refresh promise's reaction, a microtask or two behind it.
  await Promise.resolve();
  await Promise.resolve();
}

/** The projection's id for a chat, read back rather than composed. */
function chatID(ref: string): string {
  return tabIdFor("chat", ref);
}

async function openChats(...refs: string[]): Promise<Record<string, string>> {
  const ids: Record<string, string> = {};
  for (const ref of refs) {
    await openChat(ref);
    ids[ref] = chatID(ref);
  }
  return ids;
}

/** renderDOM is RAF-deferred, so a DOM assertion has to wait for it. */
function paint(): Promise<void> {
  return new Promise<void>((resolve) => {
    requestAnimationFrame(() => {
      resolve();
    });
  });
}

/** Every section's rows in DOM order, which is the strip's order: Open, Pinned, then Bots. */
function rows(): HTMLElement[] {
  return [
    ...document.querySelectorAll<HTMLElement>(
      "#tab-list [data-tab-id], #pinned-list [data-tab-id], #bot-list [data-tab-id]",
    ),
  ];
}

/** The rows on the strip, departing ones excluded: no stylesheet runs their exit. */
async function rowIDs(): Promise<string[]> {
  await paint();
  return rows()
    .filter((e) => !e.classList.contains("exiting"))
    .map((e) => e.dataset["tabId"] ?? "");
}

/** The rendered strip as REFS rather than opaque ids, which is what makes an
 *  order assertion readable. A row whose subject the projection has dropped
 *  answers with its raw id so a stray one is visible rather than blank. */
async function rowRefs(): Promise<string[]> {
  const ids = await rowIDs();
  const byID = new Map(tabServer.subjects().map((s) => [s.id, s.ref === "" ? s.kind : s.ref]));
  return ids.map((id) => byID.get(id) ?? id);
}

beforeEach(() => {
  tabServer.reset();
  _resetTabsSyncForTest();
  _resetTabOpenersForTest();
  registerOpeners();
  resetActionFramework();
  _resetForTest();
  _resetFreshnessForTest();
  // Provide minimal DOM for renderDOM subscriber (tab-list element).
  document.body.innerHTML =
    '<div id="tab-sections"><section id="open-section"><div id="tab-list"></div></section>' +
    '<section id="pinned-section" hidden><div id="pinned-list"></div></section>' +
    '<section id="bot-section" hidden><div id="bot-list"></div></section></div>';
});

afterEach(() => {
  vi.useRealTimers();
  _resetTabsSyncForTest();
});

describe("openTab", () => {
  it("opens a new tab and activates it", async () => {
    expect.assertions(2);
    await openChat("a");
    expect(hasTab("chat", "a")).toBe(true);
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  it("opens one tab per distinct subject", async () => {
    expect.assertions(4);
    await openChats("a", "b", "c");
    for (const ref of ["a", "b", "c"]) {
      expect(hasTab("chat", ref)).toBe(true);
    }
    expect(getActiveTabId()).toBe(chatID("c"));
  });

  // `(kind, ref)` uniqueness makes a second open idempotent; `created: false` emits no frame, so
  // openTab resolves from the response. A chat still POSTs: the server re-holds its record.
  it("re-activates rather than opening a second tab for one subject", async () => {
    expect.assertions(3);
    await openChats("a", "b");
    await openChat("a");
    expect(getActiveTabId()).toBe(chatID("a"));
    expect(tabServer.sentOfType("open_tab")).toHaveLength(3);
    expect(await rowRefs()).toEqual(["a", "b"]);
  });

  // The server answers an open of a held non-chat row `created: false` and commits nothing.
  it("activates a held non-chat tab with no round trip", async () => {
    expect.assertions(3);
    await openTab({ kind: "settings" });
    await openChat("a");
    await openTab({ kind: "settings" });
    expect(getActiveTabId()).toBe(tabIdFor("settings"));
    expect(tabServer.sentOfType("open_tab")).toHaveLength(2);
    expect(await rowRefs()).toEqual(["settings", "a"]);
  });

  // `activate: false` is what a bulk restore passes: the strip is the reader's,
  // so restoring the saved set must not move the active tab.
  it("leaves the active tab alone when told not to activate", async () => {
    expect.assertions(2);
    await openChat("a");
    await openChat("b", { activate: false });
    expect(hasTab("chat", "b")).toBe(true);
    expect(getActiveTabId()).toBe(chatID("a"));
  });
});

// Editor tabs are MULTI-INSTANCE: uniqueness is on (kind, ref) and the ref is the path.
describe("openEditorView (multi-instance by path)", () => {
  it("opens one tab per distinct path", async () => {
    expect.assertions(5);
    for (const p of ["src/a.ts", "docs/b.md", "out/shot.png"]) {
      await openEditorView(p);
    }
    for (const p of ["src/a.ts", "docs/b.md", "out/shot.png"]) {
      expect(hasTab("editor", p)).toBe(true);
    }
    expect(getActiveTabId()).toBe(tabIdFor("editor", "out/shot.png"));
    expect(await rowRefs()).toEqual(["src/a.ts", "docs/b.md", "out/shot.png"]);
  });

  // Two pills for one file is the same file: re-activate, never a second tab.
  it("re-activates rather than duplicating when the same path opens twice", async () => {
    expect.assertions(2);
    await openEditorView("src/a.ts");
    await openEditorView("docs/b.md");
    await openEditorView("src/a.ts");
    expect(getActiveTabId()).toBe(tabIdFor("editor", "src/a.ts"));
    expect(await rowRefs()).toEqual(["src/a.ts", "docs/b.md"]);
  });

  // The path travels in the SUBJECT's ref and in the route, never parsed back out
  // of the id.
  it("names the tab by basename while the subject keeps the whole path", async () => {
    expect.assertions(3);
    await openEditorView("a/b/c.ts");
    await paint();
    const id = tabIdFor("editor", "a/b/c.ts");
    const tab = document.querySelector(`[data-tab-id="${id}"]`);
    expect(tab?.textContent).toContain("c.ts");
    expect(tab?.textContent).not.toContain("a/b");
    expect(tabServer.idFor("editor", "a/b/c.ts")).toBe(id);
  });
});

describe("closeTab", () => {
  // The successor is the most recently visited open tab; the first tab is only the fallback. Checked
  // on the boot read and every applied removal.
  it.each([
    {
      desc: "closing the active tab activates the most recently visited open tab",
      setup: ["a", "b", "c"],
      activate: "b",
      close: "b",
      expectActive: "c",
      expectHas: ["a", "c"],
      expectGone: ["b"],
    },
    {
      desc: "activates the previously visited tab when the closed one was last",
      setup: ["a", "b", "c"],
      activate: "c",
      close: "c",
      expectActive: "b",
      expectHas: ["a", "b"],
      expectGone: ["c"],
    },
    {
      desc: "closing an inactive tab preserves active",
      setup: ["a", "b", "c"],
      activate: "c",
      close: "a",
      expectActive: "c",
      expectHas: ["b", "c"],
      expectGone: ["a"],
    },
    {
      desc: "closing the only tab results in empty state",
      setup: ["a"],
      activate: "a",
      close: "a",
      expectActive: "",
      expectHas: [],
      expectGone: ["a"],
    },
  ])("$desc", async ({ setup, activate, close, expectActive, expectHas, expectGone }) => {
    expect.assertions(1 + expectHas.length + expectGone.length);
    await openChats(...setup);
    await activateTab(chatID(activate));
    await closeTab(chatID(close));
    expect(getActiveTabId()).toBe(expectActive === "" ? "" : chatID(expectActive));
    for (const ref of expectHas) {
      expect(hasTab("chat", ref)).toBe(true);
    }
    for (const ref of expectGone) {
      expect(hasTab("chat", ref)).toBe(false);
    }
  });

  // Closing an id the collection does not hold is NOT an error: two devices can
  // close one tab, so the answer is an empty `closed` list and no frame.
  it("closing an id nothing holds leaves the strip alone", async () => {
    expect.assertions(3);
    await openChats("a", "b");
    await closeTab("tb_missing");
    expect(getActiveTabId()).toBe(chatID("b"));
    expect(hasTab("chat", "a")).toBe(true);
    expect(hasTab("chat", "b")).toBe(true);
  });

  // The projection REMOVES a tab before tearing it down, so a teardown that closes its own tab (the
  // editor's) finds it gone instead of recursing.
  it("a teardown that closes its own tab does not recurse", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    expect.assertions(3);
    let closes = 0;
    openers.editorClose.mockImplementation((path: string) => {
      closes++;
      kept.push(closeTab(tabIdFor("editor", path)));
    });
    await openEditorView("self.ts");
    await closeTab(tabIdFor("editor", "self.ts"));
    expect(closes).toBe(1);
    expect(hasTab("editor", "self.ts")).toBe(false);
    expect(getActiveTabId()).toBe("");
    await Promise.all(kept);
  });

  it("a teardown observes the tab as already gone", async () => {
    expect.assertions(1);
    let presentDuringTeardown = true;
    openers.editorClose.mockImplementation(() => {
      presentDuringTeardown = hasTab("editor", "t.ts");
    });
    await openEditorView("t.ts");
    await closeTab(tabIdFor("editor", "t.ts"));
    expect(presentDuringTeardown).toBe(false);
  });

  it("removes the named tab and only that tab when a cascade precedes the splice", async () => {
    expect.assertions(4);
    await openChat("before");
    await openChat("p");
    await openTab({ kind: "chat", ref: "c", parent: chatID("p") });
    await openChat("after");
    await closeTab(chatID("p"));
    expect(hasTab("chat", "p")).toBe(false);
    expect(hasTab("chat", "c")).toBe(false);
    expect(hasTab("chat", "before")).toBe(true);
    expect(hasTab("chat", "after")).toBe(true);
  });

  // A refused close leaves the strip EXACTLY as it was, because nothing renders
  // optimistically. That is the whole reason the projection paints from the frame
  // rather than from the gesture.
  it("leaves the tab in place when the mutation fails", async () => {
    expect.assertions(3);
    await openChats("a", "b");
    tabServer.failNext("close_tab");
    await closeTab(chatID("b"));
    expect(hasTab("chat", "b")).toBe(true);
    expect(await rowRefs()).toEqual(["a", "b"]);
    expect(openers.chatClose).not.toHaveBeenCalled();
  });
});

/** The empty-state respawn is a timer: a faked clock steps to its due time rather than sleeping it
 *  out, and runs with real time so the harness's zero-delay deliveries still land on their own. */
function fakeRespawnClock(): void {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
}

// The last-tab close looks like pre-boot state, so the DOM subscriber must not skip it, or the row
// lingers until the empty-state respawn and both animate at once.
describe("closing the last tab", () => {
  beforeEach(fakeRespawnClock);

  it("starts the closed row's exit on close, not on the respawn", async () => {
    expect.assertions(2);
    await openChat("only");
    await paint();
    await closeTab(chatID("only"));
    await paint();
    expect(rows()).toHaveLength(1);
    expect(rows()[0]?.classList.contains("exiting")).toBe(true);
  });

  // The respawn must find an empty strip. No stylesheet, so the removal is driven by hand (the 0.18s
  // exit beats the 500ms empty-state delay).
  it("leaves the strip empty before the empty-state callback fires", async () => {
    expect.assertions(3);
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    await openChat("only");
    await paint();
    await closeTab(chatID("only"));
    await paint();
    rows()[0]?.dispatchEvent(new Event("animationend"));
    expect(rows()).toHaveLength(0);
    expect(onEmpty).not.toHaveBeenCalled();
    // Re-opening cancels the pending respawn, so no timer outlives the test.
    await openChat("respawned");
    expect(onEmpty).not.toHaveBeenCalled();
  });

  // A REMOTE close must not mint a chat here, or devices loop minting chats. Provenance is `op_id`
  // correlation: a frame carrying this device's op is local.
  it("does not respawn when the LAST tab was closed remotely", async () => {
    expect.assertions(2);
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    await openChat("only");
    tabServer.closeRemotely(chatID("only"));
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).not.toHaveBeenCalled();

    // The local close still respawns: an empty strip is a dead end the reader did
    // not ask for when they closed the tab themselves.
    await openChat("mine");
    await closeTab(chatID("mine"));
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).toHaveBeenCalledTimes(1);
  });

  // The respawn DEFERS while a remove is pending; the settlement (here `closed: []`) re-arms it.
  it("defers the respawn while a remove is pending, and re-arms when it settles", async () => {
    expect.assertions(3);
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    await openChats("held", "mine");

    // An optimistic close of "held" is in flight (the machine holds its op; the
    // gesture half that empties the strip belongs to the close task — what
    // matters here is the PENDING REMOVE, which is the deferral's whole input).
    const onConfirm = vi.fn();
    beginRemove("op-held", {
      id: chatID("held"),
      captured: tabServer.subjects().filter((s) => s.id === chatID("held")),
      onConfirm,
      rollback: vi.fn(),
    });
    // Another device's close of the same tab lands first: the row leaves the
    // strip, while OUR dispatch stays unanswered (a foreign frame settles no op).
    tabServer.closeRemotely(chatID("held"));
    await settleTabs();

    // The reader closes the last tab. The strip is empty, the respawn is due —
    // and deferred, because "held"'s remove is still pending.
    await closeTab(chatID("mine"));
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).not.toHaveBeenCalled();

    // The response finally arrives: closed [] — the other device's close won.
    // Semantic confirmation settles the op and re-arms the respawn.
    removeCommitted("op-held", [], tabServer.version());
    expect(onConfirm).toHaveBeenCalledTimes(1);
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).toHaveBeenCalledTimes(1);
  });

  // VERIFYING arm: an unanswered close keeps the respawn waiting until an authoritative list settles it.
  it("defers the respawn while a remove is verifying, until an authoritative list settles it", async () => {
    expect.assertions(2);
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    await openChats("held", "mine");
    beginRemove("op-held", {
      id: chatID("held"),
      captured: tabServer.subjects().filter((s) => s.id === chatID("held")),
      onConfirm: vi.fn(),
      rollback: vi.fn(),
    });
    tabServer.closeRemotely(chatID("held"));
    await settleTabs();
    await closeTab(chatID("mine"));

    // The dispatch times out: no restore, no retire — verifying.
    opTimedOut("op-held");
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).not.toHaveBeenCalled();

    // An authoritative snapshot (a gap re-list, a verify tick — one mechanism)
    // no longer holds the row: silent confirmation, and the respawn re-arms.
    await listTabs();
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).toHaveBeenCalledTimes(1);
  });

  // The deferral's other exit: the settlement RESTORED a row, so the strip is
  // not empty and there is nothing to respawn.
  it("drops the deferred respawn when the settlement restores the row", async () => {
    expect.assertions(4);
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    await openChats("held", "mine");
    const rollback = vi.fn();
    beginRemove("op-held", {
      id: chatID("held"),
      captured: tabServer.subjects().filter((s) => s.id === chatID("held")),
      onConfirm: vi.fn(),
      rollback,
    });
    // The row leaves the PROJECTION only: a foreign frame this device should not
    // have received (the server still holds the tab). The projection is now a
    // version ahead, so a same-version reopen elsewhere re-aligns them.
    tabServer.emitRaw({
      removed_ids: [chatID("held")],
      order: [chatID("mine")],
      version: tabServer.version() + 1,
    });
    tabServer.openElsewhere({ kind: "chat", ref: "other" });
    await settleTabs();
    await closeTab(chatID("mine"));
    opTimedOut("op-held");
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).not.toHaveBeenCalled();

    // The authoritative list still holds "held": restore, not confirm. The strip
    // has rows again, so the deferred respawn is DROPPED rather than re-armed.
    await listTabs();
    expect(rollback).toHaveBeenCalledTimes(1);
    expect(hasTab("chat", "held")).toBe(true);
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).not.toHaveBeenCalled();
  });
});

describe("boot's one activation is the tab the URL names", () => {
  let origin = "";

  beforeEach(() => {
    origin = location.pathname + location.search + location.hash;
  });

  afterEach(() => {
    history.replaceState(null, "", origin);
  });

  /** The boot shape: a strip the server holds, this screen's remembered tab, a fresh projection
   *  that has run no `onShow`, and the URL the page loaded at. */
  async function bootAt(path: string, remembered: () => string): Promise<void> {
    await openRunTab("wf-r", "run R", { owns: false });
    await openChat("x");
    const id = remembered();
    _resetTabsSyncForTest();
    _resetForTest();
    const { setActiveView } = await import("./device-view.js");
    setActiveView(id);
    await listTabs();
    openers.runShow.mockClear();
    openers.chatShow.mockClear();
    history.replaceState(null, "", path);
  }

  it("leaves a remembered run tab unshown when the URL names another chat", async () => {
    await bootAt("/chat/other", () => tabIdFor("run", "wf-r"));
    expect(getActiveTabId()).not.toBe("");
    expect(getActiveTabId()).toBe(tabIdFor("run", "wf-r"));

    activateRestoredTab();

    expect(openers.runShow).not.toHaveBeenCalled();
  });

  it("shows the remembered chat when the URL names it", async () => {
    await bootAt("/chat/x", () => chatID("x"));

    activateRestoredTab();

    expect(openers.chatShow.mock.calls).toEqual([["x"]]);
  });

  it("shows the remembered tab on the root URL", async () => {
    await bootAt("/", () => tabIdFor("run", "wf-r"));
    activateRestoredTab();

    expect(openers.runShow).toHaveBeenCalledTimes(1);
  });

  it("shows the unshown remembered tab when the URL's route falls back to it", async () => {
    await bootAt("/chat/other", () => tabIdFor("run", "wf-r"));
    activateRestoredTab();

    showUnshownTab();
    tabsModule.flushActivationForTest();

    expect(openers.runShow).toHaveBeenCalledTimes(1);
  });

  it("shows the unshown remembered tab when the reader clicks it", async () => {
    await bootAt("/chat/other", () => tabIdFor("run", "wf-r"));
    activateRestoredTab();

    await activateTab(tabIdFor("run", "wf-r"));

    expect(openers.runShow).toHaveBeenCalledTimes(1);
  });

  it("has no fallback left once the URL's route activated its own tab", async () => {
    await bootAt("/chat/x", () => tabIdFor("run", "wf-r"));
    activateRestoredTab();
    await activateTab(chatID("x"));

    showUnshownTab();
    tabsModule.flushActivationForTest();

    expect(openers.chatShow.mock.calls).toEqual([["x"]]);
    expect(openers.runShow).not.toHaveBeenCalled();
  });
});

describe("activateTab", () => {
  it.each([
    { desc: "activates existing tab", target: "a", expectActive: "a" },
    { desc: "keeps an already-active tab active", target: "b", expectActive: "b" },
  ])("$desc", async ({ target, expectActive }) => {
    expect.assertions(1);
    await openChats("a", "b");
    await activateTab(chatID(target));
    expect(getActiveTabId()).toBe(chatID(expectActive));
  });

  it("activating a tab nothing holds is a no-op", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    expect.assertions(1);
    await openChats("a", "b");
    kept.push(activateTab("tb_missing"));
    expect(getActiveTabId()).toBe(chatID("b"));
    await Promise.all(kept);
  });

  it("closes the mobile drawer when the active tab is tapped", async () => {
    await openChats("a", "b");
    const sidebar = $.sidebar;
    sidebar.classList.add("open");

    await activateTab(chatID("b"));

    expect(getActiveTabId()).toBe(chatID("b"));
    expect(sidebar.classList.contains("open")).toBe(false);
  });

  // A CLOSE IS NOT NAVIGATION: closing a tab from the phone drawer must not dismiss the drawer.
  it.each([
    { desc: "the active tab", close: "b" },
    { desc: "a background tab", close: "a" },
  ])("leaves the mobile drawer open when closing $desc", async ({ close }) => {
    expect.assertions(1);
    await openChats("a", "b");
    const sidebar = $.sidebar;
    sidebar.classList.add("open");

    await closeTab(chatID(close));

    expect(sidebar.classList.contains("open")).toBe(true);
  });
});

// A late reply may take the view only while its claim holds: the user's own moves and later
// requests supersede it, the app's hand-overs do not.
describe("navigation claims", () => {
  it("a user activation of another tab supersedes a claim", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    await openChats("a", "b");
    const ticket = claimNavigation();
    kept.push(activateTab(chatID("a")));
    expect(navigationHeld(ticket)).toBe(false);
    await Promise.all(kept);
  });

  it("a same-tab activation leaves a claim held", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    await openChats("a", "b");
    const ticket = claimNavigation();
    kept.push(activateTab(chatID("b")));
    expect(navigationHeld(ticket)).toBe(true);
    await Promise.all(kept);
  });

  it("a close handing the view to its successor leaves a claim held", async () => {
    await openChats("a", "b");
    const ticket = claimNavigation();
    await closeTab(chatID("b"));
    expect(getActiveTabId()).toBe(chatID("a"));
    expect(navigationHeld(ticket)).toBe(true);
  });

  it("a later claim supersedes an earlier one", () => {
    const first = claimNavigation();
    const second = claimNavigation();
    expect(navigationHeld(first)).toBe(false);
    expect(navigationHeld(second)).toBe(true);
  });

  it("an open whose reply lands after the user moved lists the tab without activating it", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    await openChats("a", "b");
    const pending = openChat("c");
    kept.push(activateTab(chatID("a")));
    await expect(pending).resolves.toBe("opened");
    expect(hasTab("chat", "c")).toBe(true);
    expect(getActiveTabId()).toBe(chatID("a"));
    await Promise.all(kept);
  });
});

// The in-memory history is read through the one decision it drives: which tab a close hands over to.
describe("MRU activation history", () => {
  // A subtree close skips every removed id; the most recent entry is the removed child, and the
  // target is neither it nor position 0.
  it("skips a whole closed subtree, not just the clicked tab", async () => {
    expect.assertions(2);
    await openChats("first", "a");
    await openChat("p");
    await openTab({ kind: "chat", ref: "c", parent: chatID("p") });
    await visited();
    // History: [c, p, a, first]. Re-activating the parent puts it at the head, so
    // the subtree holds the two most recent entries.
    await activateTab(chatID("p"));

    await closeTab(chatID("p"));

    expect(getActiveTabId()).toBe(chatID("a"));
    expect(hasTab("chat", "c")).toBe(false);
  });

  // The first-tab rule is the FALLBACK now, not the rule, and it still has to
  // work: a cold boot restores a strip with no history, and `activate: false` opens
  // never claim recency for a tab the reader has not visited.
  it("falls back to the first tab when the history is exhausted", async () => {
    expect.assertions(2);
    await openChat("a");
    await openChat("b", { activate: false });
    await openChat("c", { activate: false });
    // History: [a] alone — neither automatic open activated anything.
    await closeTab(chatID("a"));

    expect(getActiveTabId()).toBe(chatID("b"));
    expect(await rowRefs()).toEqual(["b", "c"]);
  });

  // Four tabs: with three, recency and position agree on the survivor.
  it("closing a non-active tab leaves active alone", async () => {
    expect.assertions(2);
    await openChats("a", "b", "c", "d");
    await activateTab(chatID("b")); // history [b, d, c, a]

    await closeTab(chatID("d"));
    expect(getActiveTabId()).toBe(chatID("b"));

    await closeTab(chatID("b"));
    expect(getActiveTabId()).toBe(chatID("c"));
  });

  // A reorder replaces `state.tabs` without changing set membership, so it must
  // not touch recency. The dropped order puts `b` first, so the assertion separates
  // "most recent" from "position 0".
  it("is not affected by a reorder", async () => {
    expect.assertions(2);
    await openChats("a", "b", "c");
    await activateTab(chatID("a")); // history [a, c, b]
    commitDrop?.([chatID("b"), chatID("a"), chatID("c")]);
    await settleTabs();
    expect(await rowRefs()).toEqual(["b", "a", "c"]);

    await closeTab(chatID("a"));
    expect(getActiveTabId()).toBe(chatID("c"));
  });

  // The `tabs_changed` door (`removed_ids`, `local: false`). The PRUNE is not asserted: stale entries
  // are inert (`hasRow`, never-reused ids), so only the pick is observable.
  it("hands over to the most recent survivor when another device closes the active tab", async () => {
    expect.assertions(2);
    await openChats("a", "b", "c");
    await activateTab(chatID("b")); // history [b, c, a]

    tabServer.closeRemotely(chatID("b"));
    await settleTabs();

    expect(hasTab("chat", "b")).toBe(false);
    expect(getActiveTabId()).toBe(chatID("c"));
  });

  // `removed_ids` is a LIST, and a remote close of a parent is where it carries
  // more than one id. The child is the entry behind the head, so a walk that
  // skipped only the id it was handed would land on a row that is gone.
  it("skips every id a remote removal names, not just the first", async () => {
    expect.assertions(2);
    await openChats("first", "a");
    await openChat("p");
    await openTab({ kind: "chat", ref: "c", parent: chatID("p") });
    await visited();
    await activateTab(chatID("p")); // history [p, c, a, first]

    tabServer.closeRemotely(chatID("p"));
    await settleTabs();

    expect(hasTab("chat", "c")).toBe(false);
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  // A refused close restores the row under its ORIGINAL id, so its history place must return too.
  it("a refused close restores the closed tab's place in the history", async () => {
    expect.assertions(4);
    await openChats("a", "b", "c");
    await activateTab(chatID("b"));
    await activateTab(chatID("a")); // history [a, b, c]
    tabServer.failNext("close_tab");

    // Non-active, so the rollback restores the row without moving the active tab.
    await closeTab(chatID("b"));
    expect(hasTab("chat", "b")).toBe(true);
    expect(await rowRefs()).toEqual(["a", "b", "c"]);
    expect(getActiveTabId()).toBe(chatID("a"));

    await closeTab(chatID("a"));
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  // A verify-settled restore: readList adopts the snapshot BEFORE the callback, so nothing is spliced
  // and only the restore can return the place.
  it("a verify-settled restore returns the closed tab's place in the history", async () => {
    expect.assertions(3);
    await openChats("first", "y", "x", "act"); // history [act, x, y, first]
    const doomedTab = chatID("x");

    // No answer at all: the response is held and the dispatch canceled, which reaches
    // opTimedOut as a real 5s timeout does. Manual mode keeps the echo frame back,
    // or a matching op_id would confirm the op instead.
    tabServer.setMode("manual");
    tabServer.holdResponses();
    const closing = closeTab(doomedTab);
    closeTabCommand.cancel();
    tabServer.releaseResponses();
    await closing;
    expect(hasTab("chat", "x")).toBe(false);

    // The authoritative list still holds the row: the close never committed.
    const held = tabServer
      .subjects()
      .map((s) => ({ ...s }))
      .concat([{ id: doomedTab, kind: "chat", ref: "x", parent: "", pinned: false, owns: true }]);
    tabServer.queueList({ tabs: held, recent: [], version: tabServer.version() + 1 });
    await listTabs();
    expect(hasTab("chat", "x")).toBe(true);

    // With the slot restored the active tab's close hands over to `x`; without it
    // the history reads [act, y, first] and `y` takes over instead.
    await closeTab(chatID("act"));
    expect(getActiveTabId()).toBe(chatID("x"));
  });

  // The captured slot is an ANCHOR, not an index: the dispatch await can move every entry. History
  // [b,a,c], close `c`, open `d` before the refusal: the anchor gives [d,b,a,c], an index [d,b,c,a].
  it("restores a rank the await window moved, not the index it was captured at", async () => {
    expect.assertions(5);
    await openChat("first", { activate: false });
    await openChats("a", "b", "c"); // history [c, b, a]
    await activateTab(chatID("a"));
    await activateTab(chatID("b")); // history [b, a, c] — `c` is the tail, behind `a`
    tabServer.failNext("close_tab");
    tabServer.holdResponses();

    // Both dispatches in flight at once, the OPEN released first, so its
    // activation lands inside the close's window and the history reads [d, b, a].
    const opening = openChat("d");
    const closing = closeTab(chatID("c"));

    // The interleaving is what the case DISCRIMINATES on, so it is asserted off the reactive seam.
    const seen: { active: string; back: boolean }[] = [];
    const stop = effect(() => {
      tabSetVersion();
      seen.push({ active: getActiveTabId(), back: hasTab("chat", "c") });
    });

    tabServer.releaseResponses();
    await opening;
    await closing;
    stop();
    // The frame the rollback landed on: `d` already active, so at the head.
    expect(seen.find((s) => s.back)).toEqual({ active: chatID("d"), back: true });
    expect(hasTab("chat", "c")).toBe(true);
    expect(getActiveTabId()).toBe(chatID("d"));

    // The rank, read the only way it is observable: `c` came back BEHIND `a`, so
    // closing `d` then `b` hands over to `a` rather than to the restored tab.
    await closeTab(chatID("d"));
    expect(getActiveTabId()).toBe(chatID("b"));
    await closeTab(chatID("b"));
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  // Adjacent removed entries each anchor on their predecessor, so the restore replays capture order
  // by SLOT; the child is more recent, where slot and parent-first order disagree.
  it("returns adjacent removed siblings in their original relative order", async () => {
    expect.assertions(5);
    await openChat("first", { activate: false });
    await openChat("a");
    await openChat("p");
    await openTab({ kind: "chat", ref: "c", parent: chatID("p") });
    await visited();
    await openChat("b"); // history [b, c, p, a] — the pair, adjacent, mid-history
    await openChat("d", { activate: false });
    tabServer.failNext("close_tab");
    tabServer.holdResponses();

    const closing = closeTab(chatID("p"));
    // The reader's gesture inside the window, synchronous: history [d, b, a].
    await activateTab(chatID("d"));
    tabServer.releaseResponses();
    await closing;
    expect(hasTab("chat", "p")).toBe(true);
    expect(hasTab("chat", "c")).toBe(true);

    // [d, b, c, p, a]: the pair is back behind `b`, and `c` still outranks `p`.
    await closeTab(chatID("d"));
    expect(getActiveTabId()).toBe(chatID("b"));
    await closeTab(chatID("b"));
    expect(getActiveTabId()).toBe(chatID("c"));
    await closeTab(chatID("c"));
    expect(getActiveTabId()).toBe(chatID("p"));
  });

  // The anchor itself was closed: fall back to the tail (understating recency beats inverting it).
  it("falls back to the tail when the anchor itself was closed in the window", async () => {
    expect.assertions(4);
    await openChat("first", { activate: false });
    await openChats("a", "c", "s", "b"); // history [b, s, c, a]
    await openChat("d", { activate: false });
    tabServer.failNext("close_tab");
    tabServer.holdResponses();

    const closing = closeTab(chatID("c")); // anchored on `s`
    tabServer.closeRemotely(chatID("s")); // and `s` goes, mid-window
    await activateTab(chatID("d")); // history [d, b, a]
    tabServer.releaseResponses();
    await closing;
    expect(hasTab("chat", "c")).toBe(true);
    expect(hasTab("chat", "s")).toBe(false);

    // [d, b, a, c], so `a` outranks the restored tab; the captured index put `c`
    // in front of it.
    await closeTab(chatID("d"));
    expect(getActiveTabId()).toBe(chatID("b"));
    await closeTab(chatID("b"));
    expect(getActiveTabId()).toBe(chatID("a"));
  });
});

// The RESYNC door: an asleep device gets the removal as a `GET /api/tabs` lacking the row, never a
// frame. Characterization: a re-list must not become a union or pin the active row.
describe("a resync that drops the active tab", () => {
  /** The set the server holds minus `gone`, adopted through a real re-list. */
  async function resyncWithout(...gone: readonly string[]): Promise<void> {
    tabServer.queueList({
      tabs: tabServer.subjects().filter((s) => !gone.includes(s.id)),
      recent: [],
      version: tabServer.version() + 1,
    });
    await listTabs();
  }

  it("keeps a tab closed while this device was disconnected", async () => {
    expect.assertions(2);
    const ids = await openChats("a", "b");

    await resyncWithout(ids["b"] ?? "");

    // A snapshot is a COMPLETE set, so the row it does not name is gone rather
    // than merged back in.
    expect(hasTab("chat", "b")).toBe(false);
    expect(hasTab("chat", "a")).toBe(true);
  });

  it("hands the view to the most recently visited survivor", async () => {
    // `b` is active and gone. The MRU survivor is `c` while position 0 is `a`, so
    // the assertion separates the two rules rather than agreeing with both.
    expect.assertions(2);
    const ids = await openChats("a", "c", "b"); // history [b, c, a]

    await resyncWithout(ids["b"] ?? "");
    await visited();

    expect(getActiveTabId()).toBe(ids["c"]);
    expect(openers.chatShow).toHaveBeenLastCalledWith("c");
  });

  it("falls back to the first survivor when the history holds none", async () => {
    // The boot-shaped strip: two tabs the reader never visited, so nothing but the
    // departing row has a history entry.
    expect.assertions(1);
    await openChat("a", { activate: false });
    await openChat("z", { activate: false });
    await openChat("b"); // history [b] alone

    await resyncWithout(chatID("b"));

    expect(getActiveTabId()).toBe(chatID("a"));
  });

  it("reaches the empty state and respawns nothing when the whole set went", async () => {
    // `local: false`: a strip emptied by another device must not mint a chat here,
    // which is the shape of the loop that minted one every 1.5s on the live instance.
    expect.assertions(2);
    fakeRespawnClock();
    const onEmpty = vi.fn();
    setOnEmpty(onEmpty);
    const ids = await openChats("a", "b");

    await resyncWithout(ids["a"] ?? "", ids["b"] ?? "");

    expect(getActiveTabId()).toBe("");
    await vi.advanceTimersByTimeAsync(EMPTY_RESPAWN_MS);
    expect(onEmpty).not.toHaveBeenCalled();
  });
});

// Read INSIDE AN EFFECT (app.ts's find affordance), so it must track the tab set: BUS_TAB_CHANGED
// is deduped on the active tab id and misses sub-tab switches.
describe("getActiveTabKind is reactive", () => {
  it("re-runs an effect that reads it when the active tab changes", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    expect.assertions(3);
    await openChat("a");
    await openTab({ kind: "settings" });

    const seen: (TabKind | null)[] = [];
    const stop = effect(() => {
      seen.push(getActiveTabKind());
    });
    expect(seen).toEqual(["settings"]); // the settings tab is active after opening

    kept.push(activateTab(chatID("a")));
    expect(seen.at(-1)).toBe("chat");

    kept.push(activateTab(tabIdFor("settings")));
    expect(seen.at(-1)).toBe("settings");
    stop();
    await Promise.all(kept);
  });

  it("re-runs when the active tab is CLOSED and another takes over", async () => {
    expect.assertions(1);
    await openChat("a");
    await openTab({ kind: "settings" });

    const seen: (TabKind | null)[] = [];
    const stop = effect(() => {
      seen.push(getActiveTabKind());
    });

    await closeTab(tabIdFor("settings"));
    expect(seen.at(-1)).toBe("chat");
    stop();
  });
});

// A name override is keyed on the SUBJECT (it arrives before the server mints an id), so the row is
// BUILT with the right label.
describe("renameTab and the name a row renders", () => {
  it("renames an existing tab", async () => {
    expect.assertions(2);
    await openChat("a");
    renameTab(chatID("a"), "Renamed");
    await paint();
    expect(rows()[0]?.querySelector(".tab-name")?.textContent).toBe("Renamed");
    expect(hasTab("chat", "a")).toBe(true);
  });

  it("renaming a tab nothing holds is a no-op", async () => {
    expect.assertions(1);
    await openChat("a");
    expect(() => {
      renameTab("tb_missing", "Whatever");
    }).not.toThrow();
  });

  // The override is applied when the row is BUILT, not after: a caller's name
  // reaches `nameOverrides` before the dispatch, so the first paint carries it.
  it("renders a caller's name from the first frame, never the factory placeholder", async () => {
    expect.assertions(1);
    await openRunTab("wf-1", "Nightly sweep");
    await paint();
    expect(rows()[0]?.querySelector(".tab-name")?.textContent).toBe("Nightly sweep");
  });

  // A re-list rebuilds every row from the factory, so an override that lived only
  // on the row would be lost by any gap or 409.
  it("survives a re-list, which rebuilds every row", async () => {
    expect.assertions(1);
    await openRunTab("wf-1", "Nightly sweep");
    // A version two past local: the sync layer stops applying and re-lists.
    tabServer.emitRaw({ version: tabServer.version() + 2 });
    await settleTabs();
    await paint();
    expect(rows()[0]?.querySelector(".tab-name")?.textContent).toBe("Nightly sweep");
  });
});

describe("the tooltip a row carries", () => {
  /** A title far longer than any strip is wide, so the case cannot pass by the
   *  label happening to fit. */
  const LONG = "Rewrite the streaming parser so a delta extends its own subtask's block";

  it("carries the row's FULL title, past the width the label renders", async () => {
    expect.assertions(3);
    await openChat("a");
    renameTab(chatID("a"), LONG);
    await paint();
    expect(rows()[0]?.dataset["tooltip"]).toBe(LONG);
    // The label is the same string, and the truncation is CSS's; a stylesheet is
    // not loaded here, so the clip itself is 10-shell-app.css's own assertion.
    expect(rows()[0]?.querySelector(".tab-name")?.textContent).toBe(LONG);
    // data-tooltip is the app's tooltip system (tooltip.ts). Nothing gains a
    // native one.
    expect(rows()[0]?.hasAttribute("title")).toBe(false);
  });

  it("repaints on a rename, so the hover cannot name the previous title", async () => {
    expect.assertions(1);
    await openChat("a");
    await paint();
    renameTab(chatID("a"), LONG);
    await paint();
    expect(rows()[0]?.dataset["tooltip"]).toBe(LONG);
  });

  // Every kind, not just chat: an editor tab renders a basename and a files tab a
  // folder, and both truncate through the same rule.
  it("carries a NON-chat row's title too", async () => {
    expect.assertions(2);
    await openEditorView("/workspace/marotte/static-src/messages-blocks.ts");
    await paint();
    const label = rows()[0]?.querySelector(".tab-name")?.textContent ?? "";
    expect(label).not.toBe("");
    expect(rows()[0]?.dataset["tooltip"]).toBe(label);
  });

  it("survives a re-list, which rebuilds every row", async () => {
    expect.assertions(1);
    await openChat("a");
    renameTab(chatID("a"), LONG);
    // A version two past local: the sync layer stops applying and re-lists.
    tabServer.emitRaw({ version: tabServer.version() + 2 });
    await settleTabs();
    await paint();
    expect(rows()[0]?.dataset["tooltip"]).toBe(LONG);
  });

  it("carries no attribute at all for a row with an empty name", async () => {
    expect.assertions(2);
    await openChat("a");
    renameTab(chatID("a"), LONG);
    await paint();
    renameTab(chatID("a"), "");
    await paint();
    // Empty and present would leave `[data-tooltip]` — the selector tooltip.ts
    // resolves a trigger with — standing over nothing to show.
    expect(rows()[0]?.hasAttribute("data-tooltip")).toBe(false);
    expect(rows()[0]?.hasAttribute("title")).toBe(false);
  });
});

// hasTab is keyed by `(kind, ref)` rather than by id: ids are opaque, so a consumer
// holding a chat id or a path cannot construct one.
describe("hasTab", () => {
  it("returns false for an empty projection", () => {
    expect.assertions(1);
    expect(hasTab("chat", "a")).toBe(false);
  });

  it("returns true after open, false after close", async () => {
    expect.assertions(2);
    await openChat("a");
    expect(hasTab("chat", "a")).toBe(true);
    await closeTab(chatID("a"));
    expect(hasTab("chat", "a")).toBe(false);
  });

  it("answers per SUBJECT, so one kind's ref does not satisfy another's", async () => {
    expect.assertions(3);
    await openEditorView("src/a.ts");
    expect(hasTab("editor", "src/a.ts")).toBe(true);
    expect(hasTab("chat", "src/a.ts")).toBe(false);
    // A singleton's ref is empty, which is the one kind whose identity is its
    // kind.
    expect(hasTab("settings")).toBe(false);
  });
});

// What BACK/FORWARD asks first: an entry answering "" is a closed tab, so app.ts redirects instead
// of re-opening it (which would broadcast to every device).
describe("tabIdForRoute", () => {
  it("resolves the route a tab carries to that tab's id", async () => {
    expect.assertions(1);
    await openChat("a");
    expect(tabIdForRoute({ kind: "chat", id: "a" })).toBe(chatID("a"));
  });

  it("answers '' once that tab is closed", async () => {
    expect.assertions(2);
    await openChats("a", "b");
    const id = chatID("a");
    await closeTab(id);
    expect(tabIdForRoute({ kind: "chat", id: "a" })).toBe("");
    // And the neighbour that took over is still resolvable, so the redirect has
    // somewhere honest to land.
    expect(tabIdForRoute({ kind: "chat", id: "b" })).toBe(chatID("b"));
  });

  // The route kind is `file` and the tab kind is `editor`: the one place the two
  // vocabularies differ, and the one this lookup exists to stop a caller
  // re-deriving.
  it("resolves /file/{path} to the editor tab holding that path", async () => {
    expect.assertions(2);
    await openEditorView("src/a.ts");
    expect(tabIdForRoute({ kind: "file", path: "src/a.ts" })).toBe(tabIdFor("editor", "src/a.ts"));
    expect(tabIdForRoute({ kind: "file", path: "src/b.ts" })).toBe("");
  });

  // A singleton's sub-position is not identity, so a sub-tab deep link resolves to the open singleton.
  it("ignores a singleton's sub-position", async () => {
    expect.assertions(2);
    expect(tabIdForRoute({ kind: "settings", tab: "tools" })).toBe("");
    await openTab({ kind: "settings" });
    expect(tabIdForRoute({ kind: "settings", tab: "tools" })).toBe(tabIdFor("settings"));
  });

  // A files route names a FOLDER, so this consults `filesTabForRoute`: the generic path answered ""
  // for an unopened folder and redirected away from an open browser.
  it("resolves a files route to the OPEN browser, not only to an exact ref match", async () => {
    expect.assertions(3);
    // Nothing open: there is no browser to move, so the redirect is correct.
    expect(tabIdForRoute({ kind: "files", path: "/workspace/_ui-qa" })).toBe("");

    await openTab({ kind: "files", ref: "/workspace" });
    const open = tabIdFor("files", "/workspace");
    // The exact folder resolves, as any generic lookup would.
    expect(tabIdForRoute({ kind: "files", path: "/workspace" })).toBe(open);
    // And so does a DIFFERENT folder, which is the arm's reason for existing.
    expect(tabIdForRoute({ kind: "files", path: "/workspace/_ui-qa" })).toBe(open);
  });

  // "/" names no chat, so it resolves to nothing even with chats open. That is
  // what sends a back press onto "/" through the redirect, which canonicalizes it
  // to whatever is on screen — the same thing applyInitialRoute does on load.
  it("answers '' for the default route", async () => {
    expect.assertions(1);
    await openChat("a");
    expect(tabIdForRoute({ kind: "chat", id: "" })).toBe("");
  });
});

describe("keyboard navigation (real tabs.ts handler via rendered tab nodes)", () => {
  async function renderTabs(...refs: string[]): Promise<HTMLElement[]> {
    await openChats(...refs);
    await paint();
    const list = document.getElementById("tab-list");
    if (list === null) {
      throw new Error("tab-list missing");
    }
    return [...list.querySelectorAll<HTMLElement>('[role="tab"]')];
  }

  it("ArrowRight moves focus to the next tab and wraps past the last", async () => {
    expect.assertions(3);
    const nodes = await renderTabs("a", "b", "c");
    expect(nodes).toHaveLength(3);

    nodes[0]?.focus();
    nodes[0]?.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    expect(document.activeElement).toBe(nodes[1]);

    nodes[2]?.focus();
    nodes[2]?.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    expect(document.activeElement).toBe(nodes[0]);
  });

  it("ArrowLeft moves focus to the previous tab and wraps before the first", async () => {
    expect.assertions(2);
    const nodes = await renderTabs("a", "b", "c");

    nodes[2]?.focus();
    nodes[2]?.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
    expect(document.activeElement).toBe(nodes[1]);

    nodes[0]?.focus();
    nodes[0]?.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true }));
    expect(document.activeElement).toBe(nodes[2]);
  });

  it("Home and End jump to the first and last tab", async () => {
    expect.assertions(2);
    const nodes = await renderTabs("a", "b", "c");

    nodes[1]?.focus();
    nodes[1]?.dispatchEvent(new KeyboardEvent("keydown", { key: "Home", bubbles: true }));
    expect(document.activeElement).toBe(nodes[0]);

    nodes[1]?.dispatchEvent(new KeyboardEvent("keydown", { key: "End", bubbles: true }));
    expect(document.activeElement).toBe(nodes[2]);
  });

  it("Enter activates the focused tab", async () => {
    expect.assertions(1);
    const nodes = await renderTabs("a", "b", "c");
    // c is active (last opened); Enter on the first tab's node activates it.
    nodes[0]?.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  // The row the keyboard user stands on leaves the strip inside the keydown, so focus moves
  // first or it falls to <body>.
  it("Delete moves focus to a surviving sibling before the close lands", async () => {
    expect.assertions(2);
    const nodes = await renderTabs("a", "b", "c");
    nodes[1]?.focus();
    tabServer.setMode("manual");
    nodes[1]?.dispatchEvent(new KeyboardEvent("keydown", { key: "Delete", bubbles: true }));
    expect(document.activeElement).toBe(nodes[2]);
    expect(await rowIDs()).toEqual([chatID("a"), chatID("c")]);
    tabServer.setMode("event-first");
    tabServer.flushFrames();
    await settleTabs();
  });
});

// A person's close asks the registered gate with the tab's chat subtree; only its yes closes.
describe("a person's close goes through the close gate", () => {
  type Gate = Parameters<typeof registerCloseGate>[0];

  function deferred(): { promise: Promise<boolean>; resolve: (ok: boolean) => void } {
    let resolve: (ok: boolean) => void = () => undefined;
    const promise = new Promise<boolean>((r) => {
      resolve = r;
    });
    return { promise, resolve };
  }

  function tapClose(id: string): void {
    const x = document.querySelector<HTMLElement>(`[data-tab-id="${id}"] .tab-close`);
    if (x === null) {
      throw new Error("no close control");
    }
    for (const type of ["pointerdown", "pointerup"] as const) {
      x.dispatchEvent(
        new PointerEvent(type, {
          pointerId: 1,
          pointerType: "mouse",
          isPrimary: true,
          bubbles: true,
        }),
      );
    }
    x.dispatchEvent(new MouseEvent("click", { bubbles: true }));
  }

  function rowEl(id: string): HTMLElement {
    const node = document.querySelector<HTMLElement>(`[data-tab-id="${id}"]`);
    if (node === null) {
      throw new Error("row missing");
    }
    return node;
  }

  it("asks with the closed tab and every chat under it; a no keeps the row and sends nothing", async () => {
    expect.assertions(5);
    await openChat("a");
    await openChat("t", { parent: chatID("a") });
    await openRunTab("wf_1", "A run", { parent: chatID("a"), owns: false });
    await paint();
    const gate = vi.fn<Gate>(() => ({ verdict: Promise.resolve(false) }));
    registerCloseGate(gate);

    tapClose(chatID("a"));
    await settleTabs();

    expect(gate).toHaveBeenCalledTimes(1);
    const [, ref, chats] = gate.mock.calls[0] ?? [];
    expect(ref).toBe("a");
    expect(chats?.map((c) => c.ref)).toEqual(["a", "t"]);
    expect(hasTab("chat", "a")).toBe(true);
    expect(tabServer.sentOfType("close_tab")).toHaveLength(0);
  });

  it("closes once the gate says yes", async () => {
    expect.assertions(2);
    await openChats("a", "b");
    await paint();
    registerCloseGate(() => ({ verdict: Promise.resolve(true) }));

    tapClose(chatID("a"));
    await until(() => tabServer.sentOfType("close_tab").length === 1, "the close dispatched");
    await settleTabs();

    expect(hasTab("chat", "a")).toBe(false);
    expect(hasTab("chat", "b")).toBe(true);
  });

  it("gates a middle-click too", async () => {
    expect.assertions(2);
    await openChats("a", "b");
    await paint();
    const gate = vi.fn<Gate>(() => ({ verdict: Promise.resolve(false) }));
    registerCloseGate(gate);

    rowEl(chatID("a")).dispatchEvent(new MouseEvent("auxclick", { button: 1, bubbles: true }));
    await settleTabs();

    expect(gate).toHaveBeenCalledTimes(1);
    expect(hasTab("chat", "a")).toBe(true);
  });

  it("Delete leaves focus on the tab while the gate is open and after a no", async () => {
    expect.assertions(3);
    await openChats("a", "b", "c");
    await paint();
    const answer = deferred();
    registerCloseGate(() => ({ verdict: answer.promise }));
    const node = rowEl(chatID("b"));
    node.focus();

    node.dispatchEvent(new KeyboardEvent("keydown", { key: "Delete", bubbles: true }));
    expect(document.activeElement).toBe(node);
    answer.resolve(false);
    await settleTabs();

    expect(document.activeElement).toBe(node);
    expect(tabServer.sentOfType("close_tab")).toHaveLength(0);
  });

  it("Delete moves focus to the successor once the gate says yes", async () => {
    expect.assertions(2);
    await openChats("a", "b", "c");
    await paint();
    const answer = deferred();
    registerCloseGate(() => ({ verdict: answer.promise }));
    const node = rowEl(chatID("b"));
    const successor = rowEl(chatID("c"));
    node.focus();

    node.dispatchEvent(new KeyboardEvent("keydown", { key: "Delete", bubbles: true }));
    answer.resolve(true);
    await until(() => tabServer.sentOfType("close_tab").length === 1, "the close dispatched");

    expect(document.activeElement).toBe(successor);
    await settleTabs();
    expect(hasTab("chat", "b")).toBe(false);
  });

  it("a plain yes closes in the same task", async () => {
    expect.assertions(2);
    await openChats("a", "b");
    await paint();
    registerCloseGate(() => ({ verdict: true }));

    tapClose(chatID("a"));

    expect(tabServer.sentOfType("close_tab")).toHaveLength(1);
    await settleTabs();
    expect(hasTab("chat", "a")).toBe(false);
  });

  it.each<{ gesture: string; act: (id: string) => void }>([
    { gesture: "the ×", act: (id) => tapClose(id) },
    {
      gesture: "Delete",
      act: (id) =>
        rowEl(id).dispatchEvent(new KeyboardEvent("keydown", { key: "Delete", bubbles: true })),
    },
    {
      gesture: "Backspace",
      act: (id) =>
        rowEl(id).dispatchEvent(new KeyboardEvent("keydown", { key: "Backspace", bubbles: true })),
    },
    {
      gesture: "a middle-click",
      act: (id) =>
        rowEl(id).dispatchEvent(new MouseEvent("auxclick", { button: 1, bubbles: true })),
    },
  ])("closes a Bot row on $gesture through the gate, and the row leaves Bots", async ({ act }) => {
    expect.assertions(5);
    tabServer.markBots("x");
    await openChats("a", "x");
    await paint();
    const id = chatID("x");
    expect(rowEl(id).parentElement?.id).toBe("bot-list");
    const gate = vi.fn<Gate>(() => ({ verdict: Promise.resolve(true) }));
    registerCloseGate(gate);

    act(id);
    await until(() => tabServer.sentOfType("close_tab").length === 1, "the close dispatched");
    await settleTabs();

    expect(gate).toHaveBeenCalledTimes(1);
    expect(gate.mock.calls[0]?.[1]).toBe("x");
    expect(hasTab("chat", "x")).toBe(false);
    expect(await botRefs()).toEqual([]);
  });

  it("never asks for a tab with no chat under it", async () => {
    expect.assertions(2);
    await openEditorView("/a.ts");
    await paint();
    const gate = vi.fn<Gate>(() => ({ verdict: Promise.resolve(false) }));
    registerCloseGate(gate);

    tapClose(tabIdFor("editor", "/a.ts"));
    await settleTabs();

    expect(gate).not.toHaveBeenCalled();
    expect(hasTab("editor", "/a.ts")).toBe(false);
  });
});

// The server checks the impact a person's close sends against what the close would stop, and refuses one
// another device made stale (409 close_impact_changed with its own impact): nothing closes, and the person
// answers again on the merge.
describe("a close another device made stale", () => {
  type Gate = Parameters<typeof registerCloseGate>[0];
  type Impact = CloseImpact;

  const work = (ref: string, turns: string[] = []) => ({
    ref,
    turns,
    asks: [],
    runs: [],
    steers: [],
    queued: [],
    children: [],
    jobs: [],
  });
  const merged = (a: Impact, b: Impact): Impact => {
    const out = new Map<string, Impact["chats"][number]>();
    for (const w of [...a.chats, ...b.chats]) {
      const had = out.get(w.ref);
      out.set(
        w.ref,
        had === undefined ? w : { ...had, turns: [...new Set([...had.turns, ...w.turns])] },
      );
    }
    return { chats: [...out.values()] };
  };

  function tapClose(id: string): void {
    const x = document.querySelector<HTMLElement>(`[data-tab-id="${id}"] .tab-close`);
    if (x === null) {
      throw new Error("no close control");
    }
    for (const type of ["pointerdown", "pointerup"] as const) {
      x.dispatchEvent(
        new PointerEvent(type, {
          pointerId: 1,
          pointerType: "mouse",
          isPrimary: true,
          bubbles: true,
        }),
      );
    }
    x.dispatchEvent(new MouseEvent("click", { bubbles: true }));
  }

  /** A gate that sends `first` and, asked again, answers `again` on the merge it was handed. */
  function staleGate(first: Impact, again: boolean): ReturnType<typeof vi.fn<Gate>> {
    return vi.fn<Gate>((_name, _ref, _chats, stale) =>
      stale === undefined
        ? { verdict: true, impact: first }
        : { verdict: Promise.resolve(again), impact: merged(stale.sent, stale.server) },
    );
  }

  function refuseWith(server: Impact): void {
    tabServer.failNext(
      "close_tab",
      409,
      "what closing this tab stops changed; confirm again",
      "close_impact_changed",
      {
        error: "what closing this tab stops changed; confirm again",
        reason: "close_impact_changed",
        impact: server,
      },
    );
  }

  it("closes nothing, toasts nothing, asks again with the server's impact and accept sends the merged one", async () => {
    await openChat("a");
    await paint();
    const sent = { chats: [work("a")] };
    const server = { chats: [work("a"), work("x", ["t9"])] };
    const gate = staleGate(sent, true);
    registerCloseGate(gate);
    refuseWith(server);

    tapClose(chatID("a"));
    await until(
      () => tabServer.sentOfType("close_tab").length === 2,
      "the second close dispatched",
    );
    await settleTabs();

    expect(gate).toHaveBeenCalledTimes(2);
    expect(gate.mock.calls[1]?.[3]).toEqual({ sent, server });
    const payloads = tabServer.sentOfType("close_tab").map((c) => c.payload["impact"]);
    expect(payloads).toEqual([sent, { chats: [work("a"), work("x", ["t9"])] }]);
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
    expect(hasTab("chat", "a")).toBe(false);
  });

  it("a reply that ended and another device's new reply asks again, and the merge carries both ids", async () => {
    await openChat("a");
    await paint();
    const sent = { chats: [work("a", ["t1"])] };
    const server = { chats: [work("a", ["t2"])] };
    registerCloseGate(staleGate(sent, true));
    refuseWith(server);

    tapClose(chatID("a"));
    await until(
      () => tabServer.sentOfType("close_tab").length === 2,
      "the second close dispatched",
    );

    expect(tabServer.sentOfType("close_tab")[1]?.payload["impact"]).toEqual({
      chats: [work("a", ["t1", "t2"])],
    });
  });

  it("a close the page thought idle but the server finds busy asks first", async () => {
    await openChat("a");
    await paint();
    const sent = { chats: [work("a")] };
    const gate = staleGate(sent, false);
    registerCloseGate(gate);
    refuseWith({ chats: [work("a", ["res:7"])] });

    tapClose(chatID("a"));
    await until(() => gate.mock.calls.length === 2, "the second dialog");
    await settleTabs();

    expect(tabServer.sentOfType("close_tab")).toHaveLength(1);
    expect(hasTab("chat", "a")).toBe(true);
  });

  it("declining the second dialog leaves the tab open and sends nothing more", async () => {
    await openChats("a", "b");
    await paint();
    const gate = staleGate({ chats: [work("a")] }, false);
    registerCloseGate(gate);
    refuseWith({ chats: [work("a", ["t3"])] });

    tapClose(chatID("a"));
    await until(() => gate.mock.calls.length === 2, "the second dialog");
    await settleTabs();

    expect(hasTab("chat", "a")).toBe(true);
    expect(tabServer.sentOfType("close_tab")).toHaveLength(1);
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });

  it("a person's close of a tab with no chat sends an empty impact", async () => {
    await openEditorView("/a.ts");
    await paint();

    tapClose(tabIdFor("editor", "/a.ts"));
    await settleTabs();

    expect(tabServer.sentOfType("close_tab")[0]?.payload["impact"]).toEqual({ chats: [] });
  });

  it("a remote close sends no impact", async () => {
    await openChat("a");
    await settleTabs();

    await closeTab(chatID("a"));

    expect(tabServer.sentOfType("close_tab")[0]?.payload).not.toHaveProperty("impact");
  });
});

// `#tab-list` scrolls, so a drag must never activate the row under its first contact; a pan along an
// exhausted axis produces no cancel, so the guard is travelled distance. POINTER events, with
// `isPrimary` stated (it defaults false).
describe("a drag on the strip scrolls it and never activates a row", () => {
  const ORIGIN_X = 40;
  const ORIGIN_Y = 100;

  function click(x: number, y: number): MouseEvent {
    return new MouseEvent("click", { clientX: x, clientY: y, bubbles: true, cancelable: true });
  }

  // `buttons` is stated: a held contact is what a reflow cannot fake (touch reports 1, then 0).
  function ptr(
    type: "pointerdown" | "pointermove" | "pointerup",
    x: number,
    y: number,
    pointerType: string,
  ): PointerEvent {
    return new PointerEvent(type, {
      pointerId: 1,
      pointerType,
      isPrimary: true,
      buttons: type === "pointerup" ? 0 : 1,
      clientX: x,
      clientY: y,
      bubbles: true,
      cancelable: true,
    });
  }

  /** One whole gesture on `target`: press at the origin, travel by `(dx, dy)`,
   *  release there, and the click a browser sends after it. A zero travel sends no
   *  move at all, which is what a stationary tap looks like on the wire. */
  function gesture(target: HTMLElement, dx: number, dy: number, pointerType = "touch"): void {
    target.dispatchEvent(ptr("pointerdown", ORIGIN_X, ORIGIN_Y, pointerType));
    if (dx !== 0 || dy !== 0) {
      target.dispatchEvent(ptr("pointermove", ORIGIN_X + dx, ORIGIN_Y + dy, pointerType));
    }
    target.dispatchEvent(ptr("pointerup", ORIGIN_X + dx, ORIGIN_Y + dy, pointerType));
    target.dispatchEvent(click(ORIGIN_X + dx, ORIGIN_Y + dy));
  }

  /** Two chats, painted. `b` is the active one, so an activation of `a` is visible
   *  and a suppressed one leaves `b` where it was. */
  async function renderTabs(): Promise<HTMLElement[]> {
    await openChats("a", "b");
    await paint();
    return rows();
  }

  const slop = pointerDragActivation("touch").slopPx;
  const past = slop + 1;

  it.each([
    { desc: "sideways", dx: past, dy: 0 },
    { desc: "vertically", dx: 0, dy: past },
    { desc: "diagonally", dx: past, dy: past },
  ])("leaves the active tab alone when the finger travels $desc", async ({ dx, dy }) => {
    expect.assertions(1);
    const nodes = await renderTabs();
    gesture(nodes[0] as HTMLElement, dx, dy);
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("activates the row a stationary tap released on", async () => {
    expect.assertions(1);
    const nodes = await renderTabs();
    gesture(nodes[0] as HTMLElement, 0, 0);
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  // The slop is inclusive: a finger never holds perfectly still, and travel AT the
  // threshold is still the tap the reader meant. Measured as a DISTANCE, so a
  // diagonal wobble whose legs are each under the slop is judged on its length.
  it.each([
    { desc: "at the slop on one axis", dx: slop, dy: 0 },
    { desc: "diagonally inside it", dx: 5, dy: 5 },
  ])("activates the row a tap that wobbled $desc released on", async ({ dx, dy }) => {
    expect.assertions(1);
    const nodes = await renderTabs();
    gesture(nodes[0] as HTMLElement, dx, dy);
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  // The same Euclidean metric as the drag that would start: 4px on each axis is
  // 5.66px of travel, past the mouse's 5px, so this release is a drag's and must
  // not also activate the row.
  it("leaves the active tab alone when a mouse travels past its distance diagonally", async () => {
    expect.assertions(1);
    const nodes = await renderTabs();
    gesture(nodes[0] as HTMLElement, 4, 4, "mouse");
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("activates the row a mouse clicked", async () => {
    expect.assertions(1);
    const nodes = await renderTabs();
    gesture(nodes[0] as HTMLElement, 0, 0, "mouse");
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  // macOS Safari makes a Control-click's press a `contextmenu` and still sends a pointer click on its
  // release; a right button's release sends none, and neither gesture activates the row.
  it("leaves the active tab alone when the press opened the tab's menu", async () => {
    expect.assertions(1);
    const nodes = await renderTabs();
    const row = nodes[0] as HTMLElement;
    row.dispatchEvent(ptr("pointerdown", ORIGIN_X, ORIGIN_Y, "mouse"));
    row.dispatchEvent(
      new MouseEvent("contextmenu", { bubbles: true, cancelable: true, buttons: 1, ctrlKey: true }),
    );
    row.dispatchEvent(ptr("pointerup", ORIGIN_X, ORIGIN_Y, "mouse"));
    row.dispatchEvent(
      new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1, ctrlKey: true }),
    );
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  // A keyboard dismissal shifts client coordinates under a still pointer; read as travel it refuses
  // the activation.
  it("activates the row a click held through a viewport shift released on", async () => {
    expect.assertions(1);
    const nodes = await renderTabs();
    const vv = {
      height: 400,
      offsetTop: 300,
      addEventListener: (): void => undefined,
      removeEventListener: (): void => undefined,
    };
    vi.stubGlobal("visualViewport", vv);
    const row = nodes[0] as HTMLElement;

    row.dispatchEvent(ptr("pointerdown", ORIGIN_X, 320, "mouse"));
    vv.height = 700;
    vv.offsetTop = 0;
    row.dispatchEvent(ptr("pointermove", ORIGIN_X, 20, "mouse"));
    row.dispatchEvent(ptr("pointerup", ORIGIN_X, 20, "mouse"));
    row.dispatchEvent(click(ORIGIN_X, 20));

    expect(getActiveTabId()).toBe(chatID("a"));
  });

  // The × is the strip's one destructive control; read through the PROJECTION, since an optimistic
  // close leaves the row animating out.
  it("keeps the tab a drag started on the × released over", async () => {
    expect.assertions(2);
    const nodes = await renderTabs();
    gesture(nodes[0]?.querySelector<HTMLElement>(".tab-close") as HTMLElement, past, 0);
    await settleTabs();
    expect(hasTab("chat", "a")).toBe(true);
    expect(tabServer.sentOfType("close_tab")).toHaveLength(0);
  });

  it("closes the tab a stationary tap on the × released on", async () => {
    expect.assertions(1);
    const nodes = await renderTabs();
    gesture(nodes[0]?.querySelector<HTMLElement>(".tab-close") as HTMLElement, 0, 0);
    await settleTabs();
    expect(hasTab("chat", "a")).toBe(false);
  });
});

describe("setTabDirty (editor unsaved indicator)", () => {
  it("shows a steady dirty dot when dirty and clears it when clean", async () => {
    expect.assertions(4);
    const { setTabDirty } = await import("./tabs.js");
    await openEditorView("/a.ts");
    await paint();
    const id = tabIdFor("editor", "/a.ts");
    const row = document.querySelector<HTMLElement>(`[data-tab-id="${id}"]`);
    const dot = row?.querySelector<HTMLElement>(".tab-status-dot");
    const sr = row?.querySelector<HTMLElement>(".tab-status-sr");
    if (dot === null || dot === undefined || sr === null || sr === undefined) {
      throw new Error("dot missing");
    }

    setTabDirty(id, true);
    expect(dot.dataset["status"]).toBe("dirty");
    // The announced word rides the same write, so an editor tab is not the one
    // surface where the dot is colour-only.
    expect(sr.textContent).toBe(", unsaved changes");

    setTabDirty(id, false);
    // The attribute is REMOVED rather than emptied: `[data-status]` alone is the
    // CSS reveal condition, so an empty value would leave a clean file's tab
    // showing an idle-styled dot.
    expect(dot.hasAttribute("data-status")).toBe(false);
    expect(sr.textContent).toBe("");
  });

  it("no-ops when the tab is not mounted", async () => {
    expect.assertions(1);
    const { setTabDirty } = await import("./tabs.js");
    expect(() => {
      setTabDirty("tb_missing", true);
    }).not.toThrow();
  });
});

// The dot's AGE reaches a reader only through the tooltip and the screen-reader span, so these read
// those two.

describe("the dot's age", () => {
  /** Five minutes ago, so `relativeTime` gives a stable phrase (a sub-minute "just now" would pass
   *  with the argument dropped). */
  const FIVE_MIN_AGO = Date.now() - 5 * 60 * 1000;

  /** The tooltip and the announced word, which `paintDot` writes from ONE string.
   *  Read together so a case cannot pass on the surface a pointer reveals while
   *  the screen-reader channel says something else. */
  function dotText(id: string): { tooltip: string; announced: string } {
    const row = document.querySelector<HTMLElement>(`[data-tab-id="${id}"]`);
    const dot = row?.querySelector<HTMLElement>(".tab-status-dot");
    const sr = row?.querySelector<HTMLElement>(".tab-status-sr");
    return { tooltip: dot?.dataset["tooltip"] ?? "", announced: sr?.textContent ?? "" };
  }

  it("appends an age to the two OUTCOMES and to no other state", async () => {
    expect.assertions(7);
    const { setTabStatus } = await import("./tabs.js");
    await openChat("a");
    await paint();
    const id = chatID("a");

    setTabStatus(id, "done", FIVE_MIN_AGO);
    expect(dotText(id).tooltip, "done").toBe("turn finished · 5 minutes ago");
    setTabStatus(id, "failed", FIVE_MIN_AGO);
    expect(dotText(id).tooltip, "failed").toBe("turn failed · 5 minutes ago");

    // The other five describe NOW, so an age there would date a state that is
    // still true. `withAge` is reached only from the two arms above, which is what
    // keeps `NEUTRAL_PHRASE` total by type with no age term in it.
    for (const status of ["working", "waiting", "input", "idle", "dirty"] as const) {
      setTabStatus(id, status, FIVE_MIN_AGO);
      expect(dotText(id).tooltip, status).not.toMatch(/5 minutes ago/u);
    }
  });

  it("says exactly what it said before the argument existed when no since is supplied", async () => {
    expect.assertions(2);
    const { setTabStatus } = await import("./tabs.js");
    await openChat("a");
    await paint();
    const id = chatID("a");

    // The four production callers that pass nothing (`run-dots`, `turn-teardown`,
    // `subagent-dots`, `setTabDirty`) have to keep their old output byte for byte,
    // or the feature is a change to every dot rather than an addition to two.
    setTabStatus(id, "done");
    expect(dotText(id).tooltip).toBe("turn finished");
    expect(dotText(id).announced).toBe(", turn finished");
  });

  it("recovers the age when the element is rebuilt", async () => {
    expect.assertions(2);
    const { setTabStatus } = await import("./tabs.js");
    await openChat("a");
    await paint();
    const id = chatID("a");
    setTabStatus(id, "done", FIVE_MIN_AGO);
    expect(dotText(id).tooltip, "before the rebuild").toBe("turn finished · 5 minutes ago");

    // A fresh row reads the age back off the ROW (`row.dotSince`), or a finished chat stays ageless.
    document.getElementById("tab-list")?.replaceChildren();
    await openChat("b");
    await paint();

    expect(dotText(id).tooltip, "after the rebuild").toBe("turn finished · 5 minutes ago");
  });

  it("does not move the attention surfaces for a since-only change", async () => {
    expect.assertions(2);
    const { setTabStatus } = await import("./tabs.js");
    await openChat("a");
    await paint();
    const id = chatID("a");
    setTabStatus(id, "done", FIVE_MIN_AGO);

    let runs = 0;
    const stop = subscribeTabCues(() => {
      runs++;
    });
    expect(runs, "the effect's own first run").toBe(1);

    // Same state, newer age: `recordDotStatus` compares `dotStatus` alone, so the favicon/title fold
    // does not wake.
    setTabStatus(id, "done", Date.now() - 60 * 60 * 1000);
    stop();
    expect(runs, "after a since-only write").toBe(1);
  });

  // BOTH omitted-`since` rows, and each alone passes under one of the two wrong
  // readings: delete-always shows no age after a same-status repaint, and
  // preserve-always shows the previous turn's age after a state change.
  it("shows no age when a done repaint with no since follows a DIFFERENT state", async () => {
    expect.assertions(1);
    const { setTabStatus } = await import("./tabs.js");
    await openChat("a");
    await paint();
    const id = chatID("a");

    setTabStatus(id, "done", FIVE_MIN_AGO);
    setTabStatus(id, "working");
    setTabStatus(id, "done");

    // The age belongs to the STATE, so the previous turn's is not this turn's.
    expect(dotText(id).tooltip).toBe("turn finished");
  });

  it("preserves the age when a repaint with no since keeps the SAME state", async () => {
    expect.assertions(1);
    const { setTabStatus } = await import("./tabs.js");
    await openChat("a");
    await paint();
    const id = chatID("a");

    setTabStatus(id, "done", FIVE_MIN_AGO);
    // `turn-teardown.ts` repaints `done` with no `since` and the chat row effect
    // resupplies it a microtask later, so blanking here is half a visible blink.
    setTabStatus(id, "done");

    expect(dotText(id).tooltip).toBe("turn finished · 5 minutes ago");
  });
});

// cueCandidates feeds the favicon and `(N)` title count. The cue is the dot carried off-page, so a
// turn that ENDED raises one whatever its outcome; these pin the projection verbatim.

describe("cueCandidates", () => {
  it("reports every owned chat tab's dot VERBATIM, stopped verdicts included", async () => {
    expect.assertions(2);
    const { setTabStatus, cueCandidates } = await import("./tabs.js");
    await openChat("c-done");
    await openChat("c-failed");

    // `done` is what a cancelled or unreadable turn latches (store.ts
    // `outcomeLatch`), so this row IS the ratified case: it is indistinguishable
    // here from a turn that finished with an answer, deliberately.
    setTabStatus(chatID("c-done"), "done");
    setTabStatus(chatID("c-failed"), "failed");

    expect(cueCandidates()).toEqual([
      { id: chatID("c-done"), kind: "chat", ref: "c-done", status: "done", seen: 0 },
      { id: chatID("c-failed"), kind: "chat", ref: "c-failed", status: "failed", seen: 0 },
    ]);

    // And a tab whose dot has never been written reports "" rather than a guess, which no cue
    // counts.
    await openChat("c-fresh");
    expect(cueCandidates()).toContainEqual({
      id: chatID("c-fresh"),
      kind: "chat",
      ref: "c-fresh",
      status: "",
      seen: 0,
    });
  });

  it("excludes a VIEW tab, so one chat is never counted twice", async () => {
    expect.assertions(1);
    const { setTabStatus, cueCandidates } = await import("./tabs.js");
    await openChat("c-owned");
    await openChat("c-watched", { owns: false });
    setTabStatus(chatID("c-owned"), "done");
    setTabStatus(chatID("c-watched"), "done");

    expect(cueCandidates().map((c) => c.id)).toEqual([chatID("c-owned")]);
  });

  it("reports a RUN tab's dot, which is the one non-chat kind that bears a cue", async () => {
    expect.assertions(1);
    const { setTabStatus, cueCandidates } = await import("./tabs.js");
    // A run tab's dot speaks the same vocabulary (`runStatusFor`), and a run outlives its launching
    // turn, so it is counted.
    await openRunTab("wf_1", "A run");
    setTabStatus(tabIdFor("run", "wf_1"), "done");

    expect(cueCandidates()).toEqual([
      { id: tabIdFor("run", "wf_1"), kind: "run", ref: "wf_1", status: "done", seen: 0 },
    ]);
  });

  it("excludes an editor tab, whose dirty mark is not an agent state", async () => {
    expect.assertions(1);
    const { setTabStatus, cueCandidates } = await import("./tabs.js");
    await openEditorView("/a.ts");
    setTabStatus(tabIdFor("editor", "/a.ts"), "dirty");

    expect(cueCandidates()).toEqual([]);
  });

  // The `owns` conjunct is about CHATS: a run tab and its launching chat are two subjects, both counted.
  it("counts a run tab AND its launching chat, because they are two subjects", async () => {
    expect.assertions(1);
    const { setTabStatus, cueCandidates } = await import("./tabs.js");
    await openChat("c-launcher");
    await openRunTab("wf_2", "Its run", { parent: chatID("c-launcher"), owns: false });
    setTabStatus(chatID("c-launcher"), "failed");
    setTabStatus(tabIdFor("run", "wf_2"), "done");

    expect(cueCandidates().map((c) => [c.id, c.status])).toEqual([
      [chatID("c-launcher"), "failed"],
      [tabIdFor("run", "wf_2"), "done"],
    ]);
  });

  // The SERVER's `owns`, arriving as frames: `openTab`'s `owns ?? true` cannot tell a server that
  // omits it from one that states it.
  it("counts a chat tab the server authored as owned, and excludes one it authored as a view", async () => {
    expect.assertions(2);
    const { setTabStatus, cueCandidates } = await import("./tabs.js");
    tabServer.openElsewhere({ kind: "chat", ref: "c-owned-remote", owns: true });
    tabServer.openElsewhere({ kind: "chat", ref: "c-view-remote", owns: false });
    tabServer.flushFrames();
    await settleTabs();
    setTabStatus(chatID("c-owned-remote"), "done");
    setTabStatus(chatID("c-view-remote"), "done");

    expect(cueCandidates().map((c) => c.id)).toContain(chatID("c-owned-remote"));
    expect(cueCandidates().map((c) => c.id)).not.toContain(chatID("c-view-remote"));
  });

  it("reports the seen marker a later frame carries", async () => {
    expect.assertions(1);
    const { cueCandidates } = await import("./tabs.js");
    const sub = tabServer.openElsewhere({ kind: "chat", ref: "c-read" });
    tabServer.flushFrames();
    await settleTabs();
    tabServer.emitRaw({ changed: { ...sub, seen: 4 }, version: tabServer.version() + 1 });
    await settleTabs();

    expect(cueCandidates()[0]?.seen).toBe(4);
  });

  // `owns` never changes after open, so a row's `spec` is a SNAPSHOT and a later frame cannot promote
  // a view into the cue.
  it("never lets a later frame change a tab's authority", async () => {
    expect.assertions(2);
    const { setTabStatus, cueCandidates } = await import("./tabs.js");
    const view = tabServer.openElsewhere({ kind: "chat", ref: "c-view", owns: false });
    tabServer.flushFrames();
    await settleTabs();
    setTabStatus(chatID("c-view"), "done");
    expect(cueCandidates()).toEqual([]);

    tabServer.emitRaw({
      changed: { ...view, owns: true },
      version: tabServer.version() + 1,
    });
    await settleTabs();

    expect(cueCandidates()).toEqual([]);
  });
});

// `subagent-dots.ts`'s seam: the TRACKED read is the contract (a delegate tab often arrives after its
// invocation). That suite mocks `tabs.js`, so it is pinned here.
describe("openSubagentRefs", () => {
  it("re-runs an effect that reads it when a subagent tab lands or leaves", async () => {
    expect.assertions(3);
    const { openSubagentRefs, openSubagentTab } = await import("./tabs.js");
    await openChat("c1");

    const seen: string[][] = [];
    const stop = effect(() => {
      seen.push(openSubagentRefs());
    });
    expect(seen).toEqual([[]]);

    await openSubagentTab("c1", "task-1");
    expect(seen.at(-1)).toEqual(["c1/task-1"]);

    await closeTab(tabIdFor("subagent", "c1/task-1"));
    expect(seen.at(-1)).toEqual([]);
    stop();
  });

  it("reports only subagent tabs, whatever else is on the strip", async () => {
    expect.assertions(1);
    const { openSubagentRefs, openSubagentTab } = await import("./tabs.js");
    await openChat("c1");
    await openRunTab("wf_1", "A run");
    await openEditorView("/a.ts");
    await openSubagentTab("c1", "task-1");

    // The COMPOSITE ref verbatim, because that is what carries the two halves the
    // dot needs; an id would say nothing.
    expect(openSubagentRefs()).toEqual(["c1/task-1"]);
  });
});

// `run-dots.ts`'s seam: a cold-restored run tab's arrival is the only signal a fetch is owed.
describe("openRunRefs", () => {
  it("re-runs an effect that reads it when a run tab lands or leaves", async () => {
    expect.assertions(3);
    const { openRunRefs } = await import("./tabs.js");

    const seen: string[][] = [];
    const stop = effect(() => {
      seen.push(openRunRefs());
    });
    expect(seen).toEqual([[]]);

    await openRunTab("wf_seed", "A run");
    expect(seen.at(-1)).toEqual(["wf_seed"]);

    await closeTab(tabIdFor("run", "wf_seed"));
    expect(seen.at(-1)).toEqual([]);
    stop();
  });

  it("reports a run SUB-tab as well as a top-level one, and nothing else", async () => {
    expect.assertions(1);
    const { openRunRefs } = await import("./tabs.js");
    await openChat("c1");
    await openEditorView("/a.ts");
    await openRunTab("wf_top", "Top-level");
    // Nested under its launching chat; both rows are restored from the same kind of
    // persisted subject.
    await openRunTab("wf_child", "Sub-tab", { parent: tabIdFor("chat", "c1") });

    // WORKFLOW ids, not tab ids: the run store is keyed by the ref. Sorted because
    // strip ORDER is not this seam's subject — the seed iterates the whole list, and
    // a sub-tab's position is its parent's (pinned in the sub-tabs block below).
    expect([...openRunRefs()].sort()).toEqual(["wf_child", "wf_top"]);
  });
});

// A sub-tab is a SUBJECT fact (`TabSubject.Parent`); the strip only lays itself out from it.

describe("sub-tabs", () => {
  /** Open a chat nested under the tab already open for `parentRef`. */
  function openChild(ref: string, parentRef: string): Promise<OpenTabOutcome> {
    return openTab({ kind: "chat", ref, parent: chatID(parentRef) });
  }

  it("sorts a child immediately after its parent, not at the end", async () => {
    expect.assertions(1);
    await openChats("p", "other");
    await openChild("c", "p");
    expect(await rowRefs()).toEqual(["p", "c", "other"]);
  });

  it("keeps several children in creation order under one parent", async () => {
    expect.assertions(1);
    await openChats("p", "other");
    await openChild("c1", "p");
    await openChild("c2", "p");
    expect(await rowRefs()).toEqual(["p", "c1", "c2", "other"]);
  });

  it("indents a child and leaves a top-level tab flat", async () => {
    expect.assertions(2);
    await openChat("p");
    await openChild("c", "p");
    await paint();
    const child = rows().find((r) => r.dataset["tabId"] === chatID("c"));
    const parent = rows().find((r) => r.dataset["tabId"] === chatID("p"));
    expect(child?.classList.contains("tab-child")).toBe(true);
    expect(parent?.classList.contains("tab-child")).toBe(false);
  });

  // A tab nobody can see is worse than a tab in the wrong place, which is the
  // server's rule for an unknown parent and the strip's for a parent it does not
  // hold.
  it("falls back to top-level when the parent is not open", async () => {
    expect.assertions(2);
    await openTab({ kind: "chat", ref: "orphan", parent: "tb_missing" });
    expect(hasTab("chat", "orphan")).toBe(true);
    expect(await rowRefs()).toEqual(["orphan"]);
  });

  // A parent and its children go as ONE mutation, so the removal arrives as one
  // frame naming every id.
  it("closes children with their parent, in one frame", async () => {
    expect.assertions(4);
    await openChat("p");
    await openChild("c1", "p");
    await openChild("c2", "p");
    const before = tabServer.version();
    await closeTab(chatID("p"));
    expect(hasTab("chat", "p")).toBe(false);
    expect(hasTab("chat", "c1")).toBe(false);
    expect(hasTab("chat", "c2")).toBe(false);
    expect(tabServer.version()).toBe(before + 1);
  });

  // Children first, so a child's teardown never runs against a parent that has
  // already gone.
  it("tears down children before the parent", async () => {
    expect.assertions(1);
    const order: string[] = [];
    openers.chatClose.mockImplementation((ref: string) => {
      order.push(ref);
    });
    await openChat("p");
    await openChild("c", "p");
    await closeTab(chatID("p"));
    expect(order).toEqual(["c", "p"]);
  });

  it("closing a child leaves the parent alone", async () => {
    expect.assertions(2);
    await openChat("p");
    await openChild("c", "p");
    await closeTab(chatID("c"));
    expect(hasTab("chat", "p")).toBe(true);
    expect(hasTab("chat", "c")).toBe(false);
  });

  // The exit animation is chosen after the row left the projection, so the parent id rides the
  // element (CSS in 10-shell-app.css).
  describe("the exit animation", () => {
    // A sub-tab folds UP into the row it hangs off, where its work came from.
    it("merges a child up into a parent that stays", async () => {
      expect.assertions(2);
      await openChat("p");
      await openChild("c", "p");
      const child = chatID("c");
      await paint();
      await closeTab(child);
      await paint();
      const row = rows().find((r) => r.dataset["tabId"] === child);
      expect(row?.classList.contains("exiting")).toBe(true);
      expect(row?.classList.contains("exiting-merge")).toBe(true);
    });

    // A child cannot merge into a row that is leaving too, so the whole subtree
    // takes the parent's own exit and the group reads as one block departing
    // rather than as N children folding into a vanishing target.
    it("sends a closed parent's children out with it, not into it", async () => {
      expect.assertions(6);
      await openChat("p");
      await openChild("c1", "p");
      await openChild("c2", "p");
      const ids = [chatID("p"), chatID("c1"), chatID("c2")];
      await paint();
      await closeTab(ids[0] ?? "");
      await paint();
      for (const id of ids) {
        const row = rows().find((r) => r.dataset["tabId"] === id);
        expect(row?.classList.contains("exiting")).toBe(true);
        expect(row?.classList.contains("exiting-merge")).toBe(false);
      }
    });

    // An ORPHAN carries a parent its strip does not hold, so it renders indented
    // with nothing above it to merge into. The survivor-set test answers that for
    // free: the parent is not open, so the row takes the sideways exit.
    it("swipes an orphan out rather than merging it into nothing", async () => {
      expect.assertions(2);
      await openTab({ kind: "chat", ref: "orphan", parent: "tb_missing" });
      const id = chatID("orphan");
      await paint();
      await closeTab(id);
      await paint();
      const row = rows().find((r) => r.dataset["tabId"] === id);
      expect(row?.classList.contains("exiting")).toBe(true);
      expect(row?.classList.contains("exiting-merge")).toBe(false);
    });
  });

  // `owns: false` is the VIEW case: dismissing it must not kill the watched work. Asserted on a CHAT,
  // the kind that still has an ownership axis (a run tab is always a view).
  it("does not tear down a tab that owns nothing", async () => {
    expect.assertions(2);
    await openChat("watch", { owns: false });
    await closeTab(chatID("watch"));
    expect(hasTab("chat", "watch")).toBe(false);
    expect(openers.chatClose).not.toHaveBeenCalled();
  });

  it("tears down an owning tab", async () => {
    expect.assertions(2);
    await openChat("mine");
    await closeTab(chatID("mine"));
    expect(hasTab("chat", "mine")).toBe(false);
    expect(openers.chatClose).toHaveBeenCalledTimes(1);
  });

  it("still removes a view child when its parent closes", async () => {
    expect.assertions(1);
    await openChat("p");
    await openRunTab("wf-1", "A view", { parent: chatID("p") });
    await closeTab(chatID("p"));
    expect(hasTab("run", "wf-1")).toBe(false);
  });

  // A cascade reaches every DESCENDANT, not just the direct children, and an
  // owns:false one among them still skips its teardown through its ownership
  // check.
  it("tears down every owning descendant of a closed parent", async () => {
    expect.assertions(5);
    const order: string[] = [];
    openers.chatClose.mockImplementation((ref: string) => {
      order.push(ref);
    });
    await openChat("p");
    await openChild("c", "p");
    await openChild("gc", "c");
    await openRunTab("wf-view", "A view", { parent: chatID("p") });
    await closeTab(chatID("p"));
    expect(order).toEqual(["gc", "c", "p"]);
    // The run sub-tab went with the cascade and tore nothing down, which is what a
    // view child is: removed with its parent, never a teardown of its own.
    expect(hasTab("run", "wf-view")).toBe(false);
    for (const ref of ["p", "c", "gc"]) {
      expect(hasTab("chat", ref)).toBe(false);
    }
  });

  // A reorder names TOP-LEVEL ids and the projection expands them, so a drop on a
  // strip holding a sub-tab is a valid exact set rather than a 409.
  it("expands a drop's top-level order to the exact set the server demands", async () => {
    expect.assertions(2);
    await openChat("p");
    await openChild("c", "p");
    await openChat("other");
    commitDrop?.([chatID("other"), chatID("p")]);
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(1);
    expect(await rowRefs()).toEqual(["other", "p", "c"]);
  });

  it("is not independently draggable", async () => {
    expect.assertions(1);
    await openChat("p");
    await openChild("c", "p");
    await paint();
    // attachDrag runs once per DRAGGABLE row; the child must not get a handle,
    // because its position is its parent's rather than its own.
    expect(vi.mocked(attachDrag)).toHaveBeenCalledTimes(1);
  });
});

// `TabSubject.Pinned` is stored server-side; the SECTION partition (Open groups, then Pinned) is a
// client rendering rule over the stored order, kept in the ARRAY because a drop and the keyboard
// arrows read DOM order back.

/** Each tab section's rendered rows as refs, departing rows excluded. */
async function sectionRefs(): Promise<{ open: string[]; pinned: string[] }> {
  await paint();
  const byID = new Map(tabServer.subjects().map((s) => [s.id, s.ref === "" ? s.kind : s.ref]));
  const refsIn = (listID: string): string[] =>
    [...(document.getElementById(listID)?.querySelectorAll<HTMLElement>("[data-tab-id]") ?? [])]
      .filter((e) => !e.classList.contains("exiting"))
      .map((e) => {
        const id = e.dataset["tabId"] ?? "";
        return byID.get(id) ?? id;
      });
  return { open: refsIn("tab-list"), pinned: refsIn("pinned-list") };
}

/** The Bots section's rendered rows as refs, departing rows excluded. */
async function botRefs(): Promise<string[]> {
  await paint();
  const byID = new Map(tabServer.subjects().map((s) => [s.id, s.ref]));
  return [
    ...(document.getElementById("bot-list")?.querySelectorAll<HTMLElement>("[data-tab-id]") ?? []),
  ]
    .filter((e) => !e.classList.contains("exiting"))
    .map((e) => byID.get(e.dataset["tabId"] ?? "") ?? "");
}

function rowEl(id: string): HTMLElement | null {
  return document.querySelector<HTMLElement>(`[data-tab-id="${id}"]`);
}

describe("tab sections", () => {
  it("seats a pinned group in Pinned and every other group in Open", async () => {
    expect.assertions(1);
    await openChats("a", "b", "c");
    await setTabPinned(chatID("c"), true);
    expect(await sectionRefs()).toEqual({ open: ["a", "b"], pinned: ["c"] });
  });

  it("opens a new tab at the end of Open, above Pinned", async () => {
    expect.assertions(1);
    await openChats("a", "b");
    await setTabPinned(chatID("a"), true);
    await openChat("c");
    expect(await sectionRefs()).toEqual({ open: ["b", "c"], pinned: ["a"] });
  });

  // A stored order can hold its pinned tabs first: the server never rearranges the stored order, so
  // the stored position alone decides where a pin or unpin lands.
  it("lands a pin last in Pinned and an unpin first in Open over a pinned-first stored order", async () => {
    expect.assertions(4);
    await openChats("p", "q", "a", "b");
    await setTabPinned(chatID("p"), true);
    await setTabPinned(chatID("q"), true);
    expect(tabServer.subjects().map((s) => s.ref)).toEqual(["p", "q", "a", "b"]);
    expect(await sectionRefs()).toEqual({ open: ["a", "b"], pinned: ["p", "q"] });
    await setTabPinned(chatID("a"), true);
    await setTabPinned(chatID("p"), false);
    expect(await sectionRefs()).toEqual({ open: ["p", "b"], pinned: ["q", "a"] });
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(0);
  });

  it("lands a pin first in Pinned and an unpin last in Open once a drop stored Open first", async () => {
    expect.assertions(3);
    await openChats("p", "q", "a", "b");
    await setTabPinned(chatID("p"), true);
    await setTabPinned(chatID("q"), true);
    commitDrop?.([chatID("b"), chatID("a")]);
    await settleTabs();
    expect(tabServer.subjects().map((s) => s.ref)).toEqual(["b", "a", "p", "q"]);
    await setTabPinned(chatID("a"), true);
    expect(await sectionRefs()).toEqual({ open: ["b"], pinned: ["a", "p", "q"] });
    await setTabPinned(chatID("q"), false);
    expect(await sectionRefs()).toEqual({ open: ["b", "q"], pinned: ["a", "p"] });
  });

  // The drag announces "position N" from this answer, so it counts the dropped section's heads only.
  it("answers a drop inside Pinned with Pinned's heads and keeps Open's groups", async () => {
    expect.assertions(4);
    await openChats("x", "y", "p", "q");
    await setTabPinned(chatID("p"), true);
    await setTabPinned(chatID("q"), true);
    expect(commitDrop?.([chatID("q"), chatID("p")])).toEqual([chatID("q"), chatID("p")]);
    await settleTabs();
    expect(await sectionRefs()).toEqual({ open: ["x", "y"], pinned: ["q", "p"] });
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(1);
    expect(tabServer.sentOfType("reorder_tabs")[0]?.payload["order"]).toEqual([
      chatID("x"),
      chatID("y"),
      chatID("q"),
      chatID("p"),
    ]);
  });

  it("answers a drop inside Open with Open's heads and sends the whole sectioned order", async () => {
    expect.assertions(3);
    await openChats("a", "b", "c");
    await setTabPinned(chatID("a"), true);
    expect(commitDrop?.([chatID("c"), chatID("b")])).toEqual([chatID("c"), chatID("b")]);
    await settleTabs();
    expect(await sectionRefs()).toEqual({ open: ["c", "b"], pinned: ["a"] });
    expect(tabServer.sentOfType("reorder_tabs")[0]?.payload["order"]).toEqual([
      chatID("c"),
      chatID("b"),
      chatID("a"),
    ]);
  });

  it("answers null and sends nothing for a drop that moved nothing", async () => {
    expect.assertions(2);
    await openChats("a", "b", "c");
    await setTabPinned(chatID("c"), true);
    expect(commitDrop?.([chatID("a"), chatID("b")])).toBeNull();
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(0);
  });

  it("carries a parent's children into its section", async () => {
    expect.assertions(2);
    await openChat("p");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("p") });
    await openChat("other");
    await setTabPinned(chatID("p"), true);
    expect(await sectionRefs()).toEqual({ open: ["other"], pinned: ["p", "kid"] });
    await setTabPinned(chatID("other"), true);
    expect(await sectionRefs()).toEqual({ open: [], pinned: ["p", "kid", "other"] });
  });

  // A tangent can parent on a side chat, so grouping must carry the whole descendant tree.
  it("carries a whole descendant tree, not just direct children", async () => {
    expect.assertions(2);
    await openChat("p");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("p") });
    await openTab({ kind: "chat", ref: "grandkid", parent: chatID("kid") });
    await openChat("other");
    await setTabPinned(chatID("p"), true);
    expect(await sectionRefs()).toEqual({ open: ["other"], pinned: ["p", "kid", "grandkid"] });
    await setTabPinned(chatID("other"), true);
    expect(await sectionRefs()).toEqual({
      open: [],
      pinned: ["p", "kid", "grandkid", "other"],
    });
  });

  // A drop names top-level ids only, so the walk that reproduces the strip has to descend.
  it("keeps a nested descendant behind its parent through a reorder", async () => {
    expect.assertions(1);
    await openChat("p");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("p") });
    await openTab({ kind: "chat", ref: "grandkid", parent: chatID("kid") });
    await openChat("other");
    commitDrop?.([chatID("other"), chatID("p")]);
    await settleTabs();
    expect(await sectionRefs()).toEqual({ open: ["other", "p", "kid", "grandkid"], pinned: [] });
  });

  // A sub-tab's position is its parent's, the same rule that denies it a drag
  // handle, and the refusal is LOCAL, before it costs a round trip.
  it("refuses to pin a sub-tab without asking the server", async () => {
    expect.assertions(2);
    await openChat("p");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("p") });
    await openChat("other");
    await setTabPinned(chatID("kid"), true);
    expect(await sectionRefs()).toEqual({ open: ["p", "kid", "other"], pinned: [] });
    expect(tabServer.sentOfType("pin_tab")).toHaveLength(0);
  });

  // A repeat of the pin already in force sends nothing either: the subject already
  // says so, and the server would commit nothing and emit nothing.
  it("sends nothing when the pin is already what was asked for", async () => {
    expect.assertions(2);
    await openChat("a");
    await setTabPinned(chatID("a"), true);
    expect(tabServer.sentOfType("pin_tab")).toHaveLength(1);
    await setTabPinned(chatID("a"), true);
    expect(tabServer.sentOfType("pin_tab")).toHaveLength(1);
  });

  it("marks the pinned row for the pin glyph", async () => {
    expect.assertions(3);
    await openChat("a");
    await setTabPinned(chatID("a"), true);
    await paint();
    const id = chatID("a");
    expect(rowEl(id)?.classList.contains("tab-pinned")).toBe(true);
    // The glyph itself is decorative; the announced state is the .sr-only word.
    expect(rowEl(id)?.querySelector(".tab-pin .sr-only")?.textContent).toBe("Pinned");
    await setTabPinned(id, false);
    await paint();
    expect(rowEl(id)?.classList.contains("tab-pinned")).toBe(false);
  });

  // A pin moves the row between the two lists: the same element, so its listeners and dot survive.
  it("moves the same row element between Open and Pinned", async () => {
    expect.assertions(4);
    await openChats("a", "b");
    await paint();
    const id = chatID("a");
    const before = rowEl(id);
    expect(before?.parentElement?.id).toBe("tab-list");
    await setTabPinned(id, true);
    await paint();
    expect(rowEl(id)).toBe(before);
    expect(before?.parentElement?.id).toBe("pinned-list");
    await setTabPinned(id, false);
    await paint();
    expect(before?.parentElement?.id).toBe("tab-list");
  });

  // A pin arrives as a `changed` upsert, so the row is REUSED: the subject is
  // replaced wholesale while the spec, the name override and the dot stay. Nothing
  // may re-materialize, or a pin would re-run a tab's activation wiring.
  it("keeps the row's local half across a pin", async () => {
    expect.assertions(2);
    await openChat("a");
    renameTab(chatID("a"), "Renamed");
    await setTabPinned(chatID("a"), true);
    await paint();
    expect(rowEl(chatID("a"))?.querySelector(".tab-name")?.textContent).toBe("Renamed");
    expect(openers.chatShow).toHaveBeenCalledTimes(1);
  });

  // A pin applied on ANOTHER device arrives as the same `changed` frame, so the
  // partition has to move the row with no local gesture behind it.
  it("re-sections on a pin this device did not make", async () => {
    expect.assertions(1);
    await openChats("a", "b");
    const aID = chatID("a");
    const subject = tabServer.subjects().find((s) => s.id === aID);
    if (subject === undefined) {
      throw new Error("a not in the collection");
    }
    tabServer.emitRaw({
      changed: { ...subject, pinned: true },
      version: tabServer.version() + 1,
    });
    await settleTabs();
    expect(await sectionRefs()).toEqual({ open: ["b"], pinned: ["a"] });
  });
});

// A drop into the other section pins or unpins at the drop position: one `pin_tab` carrying the
// whole order, shown before the server answers and put back if it refuses.
describe("a drop between sections", () => {
  const pinnedList = (): HTMLElement => $.pinnedList;
  const openList = (): HTMLElement => $.tabList;

  async function twoOpenTwoPinned(): Promise<void> {
    await openChats("a", "b", "p", "q");
    await setTabPinned(chatID("p"), true);
    await setTabPinned(chatID("q"), true);
    expect(await sectionRefs()).toEqual({ open: ["a", "b"], pinned: ["p", "q"] });
  }

  it("pins an Open tab dropped among the pinned at its position, in one pin_tab", async () => {
    expect.assertions(7);
    await twoOpenTwoPinned();
    const pinsBefore = tabServer.sentOfType("pin_tab").length;
    expect(
      commitMove?.(chatID("b"), pinnedList(), [chatID("p"), chatID("b"), chatID("q")]),
    ).toEqual([chatID("p"), chatID("b"), chatID("q")]);
    expect(await sectionRefs(), "shown before the answer").toEqual({
      open: ["a"],
      pinned: ["p", "b", "q"],
    });
    await settleTabs();
    const sent = tabServer.sentOfType("pin_tab").slice(pinsBefore);
    expect(sent.map((c) => c.payload)).toEqual([
      expect.objectContaining({
        id: chatID("b"),
        pinned: true,
        order: [chatID("a"), chatID("p"), chatID("b"), chatID("q")],
      }),
    ]);
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(0);
    expect(await sectionRefs()).toEqual({ open: ["a"], pinned: ["p", "b", "q"] });
    expect(tabServer.subjects().find((t) => t.ref === "b")?.pinned).toBe(true);
  });

  it("unpins a pinned tab dropped among the open at its position", async () => {
    expect.assertions(4);
    await twoOpenTwoPinned();
    commitMove?.(chatID("q"), openList(), [chatID("a"), chatID("q"), chatID("b")]);
    await settleTabs();
    expect(tabServer.sentOfType("pin_tab").at(-1)?.payload).toEqual(
      expect.objectContaining({
        id: chatID("q"),
        pinned: false,
        order: [chatID("a"), chatID("q"), chatID("b"), chatID("p")],
      }),
    );
    expect(await sectionRefs()).toEqual({ open: ["a", "q", "b"], pinned: ["p"] });
    expect(tabServer.subjects().find((t) => t.ref === "q")?.pinned).toBe(false);
  });

  it("only reorders on a drop inside one section", async () => {
    expect.assertions(3);
    await twoOpenTwoPinned();
    const pinsBefore = tabServer.sentOfType("pin_tab").length;
    commitDrop?.([chatID("b"), chatID("a")]);
    await settleTabs();
    expect(tabServer.sentOfType("pin_tab")).toHaveLength(pinsBefore);
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(1);
  });

  it("puts the tab back, shows the pin error and re-lists when the order went stale (409)", async () => {
    expect.assertions(4);
    await twoOpenTwoPinned();
    const listsBefore = tabServer.listCalls();
    tabServer.failNext("pin_tab", 409, "set moved");
    tabServer.queueList(null);
    commitMove?.(chatID("b"), pinnedList(), [chatID("p"), chatID("b"), chatID("q")]);
    await settleTabs();
    expect(await sectionRefs()).toEqual({ open: ["a", "b"], pinned: ["p", "q"] });
    expect(tabServer.listCalls()).toBe(listsBefore + 1);
    expect(vi.mocked(toastErrorFn).mock.calls.map((c) => c[0])).toEqual([
      expect.stringContaining("Could not pin that tab"),
    ]);
  });

  it("puts the tab back and shows the pin error when the command fails", async () => {
    expect.assertions(3);
    await twoOpenTwoPinned();
    tabServer.failNext("pin_tab", 500, "boom");
    commitMove?.(chatID("q"), openList(), [chatID("q"), chatID("a"), chatID("b")]);
    await settleTabs();
    expect(await sectionRefs()).toEqual({ open: ["a", "b"], pinned: ["p", "q"] });
    expect(vi.mocked(toastErrorFn).mock.calls.map((c) => c[0])).toEqual([
      expect.stringContaining("Could not pin that tab"),
    ]);
  });

  it("refuses a Bot's tab dropped into another section, sending nothing", async () => {
    expect.assertions(3);
    tabServer.markBots("x");
    await openChats("a", "x");
    expect(commitMove?.(chatID("x"), pinnedList(), [chatID("x")])).toBeNull();
    await settleTabs();
    expect(tabServer.sentOfType("pin_tab")).toHaveLength(0);
    expect(await botRefs()).toEqual(["x"]);
  });

  it("closes an idle tab dropped on History through the close path", async () => {
    expect.assertions(2);
    await openChats("a", "b");
    const id = chatID("a");
    commitCloseDrop?.(id);
    await settleTabs();
    expect(tabServer.sentOfType("close_tab").map((c) => c.payload["id"])).toEqual([id]);
    expect(hasTab("chat", "a")).toBe(false);
  });

  it("asks the close gate on a History drop, and a Cancel keeps the tab", async () => {
    expect.assertions(4);
    await openChats("a", "b");
    const gate = vi.fn<Parameters<typeof registerCloseGate>[0]>(() => ({
      verdict: Promise.resolve(false),
    }));
    registerCloseGate(gate);
    commitCloseDrop?.(chatID("a"));
    await settleTabs();
    expect(gate).toHaveBeenCalledTimes(1);
    expect(gate.mock.calls[0]?.[1]).toBe("a");
    expect(hasTab("chat", "a")).toBe(true);
    expect(tabServer.sentOfType("close_tab")).toHaveLength(0);
  });
});

describe("the Bots section", () => {
  it("seats a Bot group in Bots and ranks it after Open and Pinned", async () => {
    expect.assertions(3);
    tabServer.markBots("x");
    await openChats("x", "a", "p");
    await setTabPinned(chatID("p"), true);
    expect(await sectionRefs()).toEqual({ open: ["a"], pinned: ["p"] });
    expect(await botRefs()).toEqual(["x"]);
    expect(
      tabsModule.openTabSubjects().map((s) => s.ref),
      "the projection's order",
    ).toEqual(["a", "p", "x"]);
  });

  it("carries a Bot's sub-tabs into Bots behind it", async () => {
    expect.assertions(2);
    tabServer.markBots("x");
    await openChat("x");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("x") });
    await openChat("a");
    expect(await botRefs()).toEqual(["x", "kid"]);
    expect(await sectionRefs()).toEqual({ open: ["a"], pinned: [] });
  });

  it("answers a drop inside Bots with Bots' heads and keeps every other section's groups", async () => {
    expect.assertions(4);
    tabServer.markBots("x", "y");
    await openChats("a", "x", "y", "p");
    await setTabPinned(chatID("p"), true);
    expect(commitDrop?.([chatID("y"), chatID("x")])).toEqual([chatID("y"), chatID("x")]);
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")[0]?.payload["order"]).toEqual([
      chatID("a"),
      chatID("p"),
      chatID("y"),
      chatID("x"),
    ]);
    expect(await sectionRefs()).toEqual({ open: ["a"], pinned: ["p"] });
    expect(await botRefs()).toEqual(["y", "x"]);
  });

  it("re-seats Bots on an order another device sent", async () => {
    expect.assertions(1);
    tabServer.markBots("x", "y");
    await openChats("a", "x", "y");
    tabServer.emitRaw({
      order: [chatID("y"), chatID("a"), chatID("x")],
      version: tabServer.version() + 1,
    });
    await settleTabs();
    expect(await botRefs()).toEqual(["y", "x"]);
  });

  it("drops a Bot row a remote close names in removed_ids", async () => {
    expect.assertions(2);
    tabServer.markBots("x", "y");
    await openChats("a", "x", "y");
    tabServer.closeRemotely(chatID("x"));
    await settleTabs();
    expect(await botRefs()).toEqual(["y"]);
    expect(await sectionRefs()).toEqual({ open: ["a"], pinned: [] });
  });
});

describe("openFilesView vs toggleFilesView", () => {
  // "Go to" is not "toggle": a toggle CLOSES a visible browser, breaking callers that need it shown.
  // The kind is multi-instance, so each takes a folder; `hasTab("files")` with no ref is false.
  const HOME = "/workspace";

  it("shows the browser when it is not open", async () => {
    expect.assertions(2);
    await openChat("c-1");
    await openFilesView(HOME);
    expect(hasTab("files", HOME)).toBe(true);
    expect(getActiveTabId()).toBe(tabIdFor("files", HOME));
  });

  it("activates the browser when it is open but not active", async () => {
    expect.assertions(2);
    await openFilesView(HOME);
    await openChat("c-1");
    expect(getActiveTabId()).toBe(chatID("c-1"));
    await openFilesView(HOME);
    expect(getActiveTabId()).toBe(tabIdFor("files", HOME));
  });

  it("is a NO-OP when the browser is already active, where the toggle closes", async () => {
    expect.assertions(4);
    await openFilesView(HOME);
    expect(getActiveTabId()).toBe(tabIdFor("files", HOME));

    await openFilesView(HOME);
    expect(hasTab("files", HOME), "an open must never close the tab it is asked to open").toBe(
      true,
    );
    expect(getActiveTabId()).toBe(tabIdFor("files", HOME));

    // The contrast is the point: the toolbar button still wants a toggle.
    await toggleFilesView(HOME);
    expect(hasTab("files", HOME)).toBe(false);
  });

  // A show that closed the tab ran the files view's teardown (the factory's
  // `onClose`, which drops the listing and the search bar) against a search the
  // caller was in the middle of opening.
  it("dispatches nothing at all on a second open", async () => {
    expect.assertions(2);
    await openFilesView(HOME);
    const before = tabServer.sent().length;
    await openFilesView(HOME);
    expect(tabServer.sent()).toHaveLength(before);
    expect(tabServer.sentOfType("close_tab")).toHaveLength(0);
  });

  // The toggle's three-way shape. `openAt` decides only the OPEN arm: a browser that
  // is already open is brought forward or closed at whatever folder it holds, which
  // is why the second case's argument is deliberately a folder no tab was opened at.
  it("opens at the folder it is handed when no browser is open", async () => {
    expect.assertions(2);
    await openChat("c-1");
    await toggleFilesView(HOME);
    expect(hasTab("files", HOME)).toBe(true);
    expect(getActiveTabId()).toBe(tabIdFor("files", HOME));
  });

  it("activates the most recent browser rather than opening a second one", async () => {
    expect.assertions(3);
    await openFilesView(HOME);
    await openChat("c-1");
    await toggleFilesView("/elsewhere");
    expect(getActiveTabId()).toBe(tabIdFor("files", HOME));
    expect(hasTab("files", "/elsewhere")).toBe(false);
    expect(tabServer.sentOfType("open_tab")).toHaveLength(2);
  });

  it("closes the ACTIVE browser, and only that one", async () => {
    expect.assertions(3);
    await openFilesView("/a");
    await openTab({ kind: "files", ref: "/b" });
    await settleTabs();
    expect(getActiveTabId()).toBe(tabIdFor("files", "/b"));
    await toggleFilesView(HOME);
    expect(hasTab("files", "/b")).toBe(false);
    expect(hasTab("files", "/a")).toBe(true);
  });
});

describe("the file browser is multi-instance", () => {
  // A folder is content any browser can show, and a tab's
  // ref is where it was OPENED. So two browsers coexist, and a route resolves to ONE
  // of them rather than minting a third.
  it("keeps two browsers open at once", async () => {
    expect.assertions(3);
    await openTab({ kind: "files", ref: "/a" });
    await openTab({ kind: "files", ref: "/b" });
    await settleTabs();
    expect(hasTab("files", "/a")).toBe(true);
    expect(hasTab("files", "/b")).toBe(true);
    expect(tabIdFor("files", "/a")).not.toBe(tabIdFor("files", "/b"));
  });

  it("resolves a route to the browser OPENED at that folder", async () => {
    expect.assertions(2);
    await openTab({ kind: "files", ref: "/a" });
    await openTab({ kind: "files", ref: "/b" });
    await settleTabs();
    // /b is active, so rung 1 has to beat rung 2 for this to answer /a.
    expect(filesTabForRoute("/a")).toEqual({ id: tabIdFor("files", "/a"), ref: "/a" });
    expect(filesTabForRoute("/b")).toEqual({ id: tabIdFor("files", "/b"), ref: "/b" });
  });

  it("normalises its own argument, so a legacy spelling still resolves", async () => {
    expect.assertions(2);
    await openTab({ kind: "files", ref: "/a" });
    await settleTabs();
    expect(filesTabForRoute("a")).toEqual({ id: tabIdFor("files", "/a"), ref: "/a" });
    expect(filesTabForRoute("/a/")).toEqual({ id: tabIdFor("files", "/a"), ref: "/a" });
  });

  it("falls back to the ACTIVE browser for a folder no tab was opened at", async () => {
    expect.assertions(1);
    await openTab({ kind: "files", ref: "/a" });
    await openTab({ kind: "files", ref: "/b" });
    await settleTabs();
    expect(filesTabForRoute("/somewhere/else")).toEqual({
      id: tabIdFor("files", "/b"),
      ref: "/b",
    });
  });

  it("falls back to the MOST RECENT browser when the active tab is not one", async () => {
    expect.assertions(1);
    // A tab is visited once its view's module is there and has shown it.
    for (const ref of ["/a", "/b"]) {
      await openTab({ kind: "files", ref });
      await visited();
      await vi.waitUntil(() => files.show.mock.lastCall?.[0] === ref);
      await visited();
    }
    await settleTabs();
    await openChat("c-1");
    expect(filesTabForRoute("/somewhere/else")).toEqual({
      id: tabIdFor("files", "/b"),
      ref: "/b",
    });
  });

  it("answers nothing at all when no browser is open", async () => {
    expect.assertions(1);
    await openChat("c-1");
    expect(filesTabForRoute("/a")).toEqual({ id: "", ref: "" });
  });

  // `admitLocation`: a files route resolves while ANY browser is open, "" when none is, so the router
  // canonicalises instead of opening one.
  it("admits a files route while any browser is open, and refuses one when none is", async () => {
    expect.assertions(3);
    await openChat("c-1");
    expect(tabIdForRoute({ kind: "files", path: "/deep/inside" })).toBe("");
    await openTab({ kind: "files", ref: "/a" });
    await settleTabs();
    expect(tabIdForRoute({ kind: "files", path: "/deep/inside" })).toBe(tabIdFor("files", "/a"));
    expect(tabIdForRoute({ kind: "files", path: "/a" })).toBe(tabIdFor("files", "/a"));
  });
});

// Close provenance is `op_id` alone: it decides WHEN the client-local teardown runs (this device's
// close at confirmation, a remote one at the applied removal), never WHAT it does.

describe("close provenance", () => {
  it("runs the teardown exactly once for a close this device dispatched", async () => {
    expect.assertions(2);
    await openChat("a");
    await closeTab(chatID("a"));
    await settleTabs();
    expect(openers.chatClose).toHaveBeenCalledTimes(1);
    expect(openers.chatClose).toHaveBeenCalledWith("a");
  });

  it("runs the same teardown for a close from another device", async () => {
    expect.assertions(2);
    await openChat("a");
    tabServer.closeRemotely(chatID("a"));
    await settleTabs();
    // The teardown STILL RUNS — that is the point: this device keeps no store
    // row, dock card or composer state for a tab that is gone, whoever closed it.
    expect(openers.chatClose).toHaveBeenCalledWith("a");
    expect(hasTab("chat", "a")).toBe(false);
  });

  it("tears down a remotely-cascaded child too, children first", async () => {
    expect.assertions(1);
    const seen: string[] = [];
    openers.chatClose.mockImplementation((ref: string) => {
      seen.push(ref);
    });
    await openChat("parent");
    await openTab({ kind: "chat", ref: "child", parent: chatID("parent") });
    tabServer.closeRemotely(chatID("parent"));
    await settleTabs();
    expect(seen).toEqual(["child", "parent"]);
  });
});

// ---------------------------------------------------------------------------
// Which mutations are allowed to swap the visible view
// ---------------------------------------------------------------------------

// The view effect runs on every mutation, and a redundant swap replays the entry fade; counting
// `class` mutations is what separates a skip from an idempotent re-run.
describe("the visible view is only swapped when it actually changes", () => {
  let views: HTMLElement[];
  let mutations = 0;
  let mo: MutationObserver | undefined;

  /** Stage the two views showView resolves against, with chat already the shown
   *  one — the state a reader is in whenever a chat tab is active. */
  function stageViews(): void {
    for (const id of ["chat-view", "settings-view"]) {
      const v = document.createElement("div");
      v.id = id;
      v.setAttribute("data-tab-view", "");
      if (id !== "chat-view") {
        v.classList.add("hidden");
      }
      document.body.appendChild(v);
    }
    views = [...document.querySelectorAll<HTMLElement>("[data-tab-view]")];
  }

  function watch(): void {
    mutations = 0;
    mo = new MutationObserver((records) => {
      mutations += records.length;
    });
    for (const v of views) {
      mo.observe(v, { attributes: true, attributeFilter: ["class"] });
    }
  }

  /** MutationObserver delivers in a microtask, so let it flush before counting. */
  async function settle(): Promise<number> {
    await Promise.resolve();
    mo?.takeRecords().forEach(() => {
      mutations += 1;
    });
    return mutations;
  }

  beforeEach(() => {
    stageViews();
  });

  afterEach(() => {
    mo?.disconnect();
    mo = undefined;
  });

  it("does not touch the views when a non-active tab closes", async () => {
    await openChat("a");
    await openChat("b");
    // "b" is active and the chat view is already the shown one.
    watch();

    await closeTab(chatID("a"));

    // The strip lost a row, but which view is visible did not change, so there is
    // nothing to animate and nothing to swap.
    expect(await settle()).toBe(0);
    expect(document.getElementById("chat-view")?.classList.contains("hidden")).toBe(false);
  });

  it("does not touch the views when the active tab moves between two chats", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    await openChat("a");
    await openChat("b");
    watch();

    // Both rows share one view element, so skipping the swap loses no animation.
    kept.push(activateTab(chatID("a")));

    expect(await settle()).toBe(0);
    await Promise.all(kept);
  });

  it("still swaps when the active tab needs a different view", async () => {
    await openChat("a");
    watch();

    await openTab({ kind: "settings", ref: "" });
    // The activation half shows the view, after the gesture's frame.
    await new Promise((r) => requestAnimationFrame(() => setTimeout(r, 0)));

    // A real navigation: settings has its own view element, so the swap has to
    // run — and this is the case the guard must not swallow.
    expect(await settle()).toBeGreaterThan(0);
    expect(document.getElementById("settings-view")?.classList.contains("hidden")).toBe(false);
    expect(document.getElementById("chat-view")?.classList.contains("hidden")).toBe(true);
  });

  it("repairs a view state that drifted, even with the active tab unchanged", async () => {
    await openChat("a");
    // Something outside this module left every view hidden. The guard reads the
    // DOM rather than remembering what it last showed, so the next mutation
    // notices and puts the right one back instead of trusting a cached answer.
    for (const v of views) {
      v.classList.add("hidden");
    }
    watch();

    await openChat("b");

    expect(document.getElementById("chat-view")?.classList.contains("hidden")).toBe(false);
  });
});

// The optimistic close: the gesture applies only what a rollback can undo; every destructive step
// waits for the machine's confirmation. The real closeTab end to end; the transition table is
// tabs-sync.test.ts's.

describe("optimistic close: the reversible gesture", () => {
  it("removes the subtree at the gesture and defers the teardown to the frame", async () => {
    expect.assertions(4);
    tabServer.setMode("manual");
    await openChats("a", "b");
    const doomed = chatID("b");

    const closing = closeTab(doomed);
    // The row left the strip synchronously with the gesture…
    expect(hasTab("chat", "b")).toBe(false);
    await closing;
    // …and the response alone (frames still held) runs NO teardown: the op is
    // confirmed-awaiting-frame, and client-local state must survive a rollback.
    expect(openers.chatClose).not.toHaveBeenCalled();

    tabServer.flushFrames();
    await settleTabs();
    expect(openers.chatClose).toHaveBeenCalledTimes(1);
    expect(openers.chatClose).toHaveBeenCalledWith("b");
  });

  it("runs the teardown exactly once, frame-first", async () => {
    expect.assertions(2);
    tabServer.setMode("event-first");
    await openChats("a", "b");
    await closeTab(chatID("b"));
    await settleTabs();
    expect(openers.chatClose).toHaveBeenCalledTimes(1);
    expect(openers.chatClose).toHaveBeenCalledWith("b");
  });

  it("runs the teardown exactly once, response-first", async () => {
    expect.assertions(2);
    tabServer.setMode("response-first");
    await openChats("a", "b");
    await closeTab(chatID("b"));
    await settleTabs();
    expect(openers.chatClose).toHaveBeenCalledTimes(1);
    expect(openers.chatClose).toHaveBeenCalledWith("b");
  });

  it("dispatches close_tab and nothing else — delete_chat does not exist on this path", async () => {
    expect.assertions(2);
    await openChats("a");
    await closeTab(chatID("a"));
    await settleTabs();
    expect(tabServer.sentOfType("delete_chat")).toHaveLength(0);
    expect(tabServer.sentOfType("close_tab")).toHaveLength(1);
  });

  it("a definitive refusal restores the chat row in place, re-activates it, and toasts", async () => {
    expect.assertions(6);
    await openChats("a", "b", "c");
    await activateTab(chatID("b"));
    vi.mocked(openers.chatShow).mockClear();
    tabServer.failNext("close_tab");

    await closeTab(chatID("b"));
    await visited();

    expect(hasTab("chat", "b")).toBe(true);
    expect(await rowRefs()).toEqual(["a", "b", "c"]);
    expect(getActiveTabId()).toBe(chatID("b"));
    // The restored chat was RE-ACTIVATED (its view reloads from retained state)…
    expect(openers.chatShow).toHaveBeenCalledWith("b");
    // …and none of the chat's client state was torn down in between.
    expect(openers.chatClose).not.toHaveBeenCalled();
    expect(vi.mocked(toastErrorFn)).toHaveBeenCalledWith(
      "Could not close that tab, so it was put back.",
    );
  });

  it("a definitive refusal names the chat by the row's name at the gesture", async () => {
    await openChats("a", "b");
    renameTab(chatID("b"), "Fix the parser");
    const notices: unknown[][] = [];
    registerTabNotice((...args) => {
      notices.push(args);
    });
    tabServer.failNext("close_tab");

    await closeTab(chatID("b"));

    expect(notices).toEqual([
      ["b", "Fix the parser", "Could not close that tab, so it was put back.", "error"],
    ]);
  });

  it("a definitive refusal leaves a dirty editor's state untouched", async () => {
    expect.assertions(3);
    await openChats("a");
    await openEditorView("dirty.ts");
    tabServer.failNext("close_tab");

    await closeTab(tabIdFor("editor", "dirty.ts"));

    // The editor teardown is what deletes its FileState (the unsaved buffer),
    // so its absence IS the dirty state surviving the refused close.
    expect(openers.editorClose).not.toHaveBeenCalled();
    expect(hasTab("editor", "dirty.ts")).toBe(true);
    expect(await rowRefs()).toEqual(["a", "dirty.ts"]);
  });

  it("a reopen inside the window skips the chat-scoped teardown (row-scoped forget only)", async () => {
    expect.assertions(4);
    tabServer.setMode("manual");
    await openChats("a", "keep");

    await closeTab(chatID("a"));
    // Reopened from History before the close settled: the server serialized
    // close-then-open, so the reply mints a NEW tab id for the same chat.
    await openTab({ kind: "chat", ref: "a" });
    expect(hasTab("chat", "a")).toBe(true);

    tabServer.flushFrames();
    await settleTabs();
    // The close confirmed — but the subject is open again, so the chat-scoped
    // teardown is SKIPPED: the reopen re-established the chat's client state.
    expect(openers.chatClose).not.toHaveBeenCalled();
    expect(hasTab("chat", "a")).toBe(true);
    expect(tabServer.idFor("chat", "a")).toBe(tabIdFor("chat", "a"));
  });

  it("burst closes settle independently: one confirms while the other rolls back", async () => {
    expect.assertions(5);
    await openChats("a", "b", "c");
    tabServer.holdResponses();
    const first = closeTab(chatID("a"));
    tabServer.failNext("close_tab");
    const second = closeTab(chatID("b"));
    expect(hasTab("chat", "a")).toBe(false);
    expect(hasTab("chat", "b")).toBe(false);

    tabServer.releaseResponses();
    await Promise.all([first, second]);
    await settleTabs();

    expect(hasTab("chat", "a")).toBe(false);
    expect(hasTab("chat", "b")).toBe(true);
    expect(openers.chatClose).toHaveBeenCalledTimes(1);
  });

  it("children close with their parent and are restored with it, in place", async () => {
    expect.assertions(3);
    await openChat("before");
    await openChat("p");
    await openTab({ kind: "chat", ref: "c", parent: chatID("p") });
    await openChat("after");
    tabServer.failNext("close_tab");

    await closeTab(chatID("p"));

    expect(hasTab("chat", "p")).toBe(true);
    expect(hasTab("chat", "c")).toBe(true);
    expect(await rowRefs()).toEqual(["before", "p", "c", "after"]);
  });
});

describe("optimistic close: timeout, verifying, and authoritative settlement", () => {
  // A cancellation ends the dispatch with no answer and lands on opTimedOut before the op's own deadline; the last
  // case here covers that deadline, and the next block the transport's AbortSignal.timeout.

  /** A close whose dispatch ends with NO answer: response held, then the
   *  in-flight dispatch canceled. The op lands in `verifying`. */
  async function closeIntoVerifying(id: string): Promise<void> {
    tabServer.setMode("manual");
    tabServer.holdResponses();
    const closing = closeTab(id);
    closeTabCommand.cancel();
    tabServer.releaseResponses();
    await closing;
  }

  it("settles a verifying close as CONFIRMED when the authoritative list says absent", async () => {
    expect.assertions(4);
    await openChats("a", "keep");
    await closeIntoVerifying(chatID("a"));
    expect(hasTab("chat", "a")).toBe(false);
    expect(openers.chatClose).not.toHaveBeenCalled();

    // The server's live collection no longer holds the tab (the command
    // committed even though its answer was lost): absent → silent confirm.
    await listTabs();
    expect(openers.chatClose).toHaveBeenCalledWith("a");
    expect(vi.mocked(toastInfo)).not.toHaveBeenCalled();
  });

  it("settles a verifying close as RESTORED when the row is authoritatively present", async () => {
    expect.assertions(4);
    await openChats("a", "keep");
    const doomedTab = chatID("a");
    await closeIntoVerifying(doomedTab);

    // The authoritative list still holds the row: the close never committed.
    const held = tabServer
      .subjects()
      .map((s) => ({ ...s }))
      .concat([{ id: doomedTab, kind: "chat", ref: "a", parent: "", pinned: false, owns: true }]);
    tabServer.queueList({ tabs: held, recent: [], version: tabServer.version() + 1 });
    await listTabs();

    expect(hasTab("chat", "a")).toBe(true);
    expect(openers.chatClose).not.toHaveBeenCalled();
    // Restored with a notice — this arm is the machine's, not a server error's,
    // so the ordinary failure toast stays silent.
    expect(vi.mocked(toastInfo)).toHaveBeenCalledTimes(1);
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });

  it("verifies and restores a close whose dispatch never settles, on the op's own clock", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
    await openChats("a", "keep");
    const doomedTab = chatID("a");
    tabServer.setMode("manual");
    tabServer.holdResponses();
    try {
      kept.push(closeTab(doomedTab));
      const held = tabServer
        .subjects()
        .map((s) => ({ ...s }))
        .concat([{ id: doomedTab, kind: "chat", ref: "a", parent: "", pinned: false, owns: true }]);
      tabServer.queueList({ tabs: held, recent: [], version: tabServer.version() + 1 });
      const listsBefore = tabServer.listCalls();

      await vi.advanceTimersByTimeAsync(5_000 + 1_000);

      expect(tabServer.listCalls(), "the verifying re-list went out").toBeGreaterThan(listsBefore);
      expect(hasTab("chat", "a")).toBe(true);
      expect(vi.mocked(toastInfo)).toHaveBeenCalledTimes(1);
    } finally {
      tabServer.releaseResponses();
    }
    await Promise.all(kept);
  });
});

describe("optimistic close: a committed close whose answer is late or an error", () => {
  it("a close the transport timed out on shows no error and stays closed", async () => {
    await openChats("a", "keep");
    for (let attempt = 0; attempt < 3; attempt++) {
      tabServer.commitThenAnswerNext("close_tab", {
        ok: false,
        status: 0,
        error: "Request timed out",
        code: "timeout",
      });
    }

    await closeTab(chatID("a"));

    expect(hasTab("chat", "a")).toBe(false);
    expect(openers.chatClose).toHaveBeenCalledWith("a");
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });

  it("a close the server answers only after 30 s shows no error and stays closed", async () => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
    // The action's deadline is an AbortSignal.timeout: put it on the faked clock.
    const deadline = vi.spyOn(AbortSignal, "timeout").mockImplementation((ms) => {
      const ac = new AbortController();
      setTimeout(() => {
        ac.abort(new DOMException("signal timed out", "TimeoutError"));
      }, ms);
      return ac.signal;
    });
    try {
      await openChats("a", "keep");
      tabServer.answerAfterNext("close_tab", 30_000, {
        ok: true,
        status: 200,
        body: { closed: [chatID("a")], version: tabServer.version() + 1 },
      });

      let settled = false;
      const closing = closeTab(chatID("a")).then(() => {
        settled = true;
      });
      await vi.advanceTimersByTimeAsync(5_000);
      expect(settled).toBe(true);
      await closing;
      await vi.advanceTimersByTimeAsync(25_000);

      expect(tabServer.sentOfType("close_tab")).toHaveLength(1);
      expect(hasTab("chat", "a")).toBe(false);
      expect(openers.chatClose).toHaveBeenCalledWith("a");
      expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
    } finally {
      deadline.mockRestore();
    }
  });

  it("a close cut off by the network before its frame verifies instead of refusing", async () => {
    await openChats("a", "keep");
    tabServer.setMode("manual");
    for (let attempt = 0; attempt < 3; attempt++) {
      tabServer.commitThenAnswerNext("close_tab", {
        ok: false,
        status: 0,
        error: "Network error",
        code: "network",
      });
    }

    await closeTab(chatID("a"));
    expect(hasTab("chat", "a")).toBe(false);
    tabServer.flushFrames();

    expect(hasTab("chat", "a")).toBe(false);
    expect(openers.chatClose).toHaveBeenCalledWith("a");
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });

  it("a retry the server answers 'already in progress' before the frame verifies instead of refusing", async () => {
    await openChats("a", "keep");
    tabServer.setMode("manual");
    tabServer.commitThenAnswerNext("close_tab", {
      ok: false,
      status: 0,
      error: "Network error",
      code: "network",
    });
    tabServer.commitThenAnswerNext("close_tab", {
      ok: false,
      status: 409,
      error: "request already in progress",
    });

    await closeTab(chatID("a"));
    expect({
      sent: tabServer.sentOfType("close_tab").length,
      restored: hasTab("chat", "a"),
      toasts: vi.mocked(toastErrorFn).mock.calls.length,
    }).toEqual({ sent: 2, restored: false, toasts: 0 });
    tabServer.flushFrames();

    expect(hasTab("chat", "a")).toBe(false);
    expect(openers.chatClose).toHaveBeenCalledWith("a");
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });

  it("an 'already in progress' retry for a tab this projection lacks shows nothing", async () => {
    await openChats("keep");
    tabServer.commitThenAnswerNext("close_tab", {
      ok: false,
      status: 0,
      error: "Network error",
      code: "network",
    });
    tabServer.commitThenAnswerNext("close_tab", {
      ok: false,
      status: 409,
      error: "request already in progress",
    });

    await closeTab("t-elsewhere");

    expect(tabServer.sentOfType("close_tab")).toHaveLength(2);
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });

  it("a network non-answer for a tab this projection lacks shows nothing", async () => {
    await openChats("keep");
    for (let attempt = 0; attempt < 3; attempt++) {
      tabServer.commitThenAnswerNext("close_tab", {
        ok: false,
        status: 0,
        error: "Network error",
        code: "network",
      });
    }

    await closeTab("t-elsewhere");

    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });

  it("an error answered after the close's frame confirmed it shows nothing", async () => {
    await openChats("a", "keep");
    tabServer.commitThenAnswerNext("close_tab", { ok: false, status: 500, error: "nope" });

    await closeTab(chatID("a"));

    expect(hasTab("chat", "a")).toBe(false);
    expect(openers.chatClose).toHaveBeenCalledWith("a");
    expect(vi.mocked(toastErrorFn)).not.toHaveBeenCalled();
  });
});

describe("optimistic close: the last tab and the empty-state surface", () => {
  /** The two views the empty surface resolves against, chat hidden behind the
   *  settings view — the state a reader is in when a singleton is active. */
  function stageViews(): { chatView: HTMLElement; settingsView: HTMLElement } {
    const chatView = document.createElement("div");
    chatView.id = "chat-view";
    chatView.setAttribute("data-tab-view", "");
    const settingsView = document.createElement("div");
    settingsView.id = "settings-view";
    settingsView.setAttribute("data-tab-view", "");
    document.body.append(chatView, settingsView);
    return { chatView, settingsView };
  }

  it("renders the empty chat surface when the strip empties, without disposing the closed view", async () => {
    expect.assertions(3);
    const { chatView, settingsView } = stageViews();
    await openTab({ kind: "settings" });
    expect(settingsView.classList.contains("hidden")).toBe(false);

    await closeTab(tabIdFor("settings"));
    await settleTabs();

    // The empty-state surface is the CHAT view (empty transcript + composer,
    // whose Send creates a fresh chat); the departed view is hidden, not torn
    // down — every dispose belongs to confirmed teardown.
    expect(chatView.classList.contains("hidden")).toBe(false);
    expect(settingsView.classList.contains("hidden")).toBe(true);
  });

  it("keeps create-vs-send on CREATE while the strip is empty", async () => {
    expect.assertions(3);
    await openChat("solo");
    expect(activeChatRef()).toBe("solo");
    tabServer.setMode("manual");
    const closing = closeTab(chatID("solo"));
    // The projection's active subject is what app.ts keys the decision on: with
    // the strip empty (close still pending), Send must create a fresh chat, not
    // send into the chat being closed — whose STORE row is still retained.
    expect(activeChatRef()).toBe("");
    await closing;
    expect(activeChatRef()).toBe("");
  });

  it("rollback of a last-tab close restores the view and the empty-state composer text", async () => {
    expect.assertions(5);
    await openChat("solo");
    const solo = chatID("solo");
    vi.mocked(openers.chatShow).mockClear();
    tabServer.failNext("close_tab");

    const closing = closeTab(solo);
    // Typed into the EMPTY-STATE composer while the close was in flight: with
    // no live chat this text is parked nowhere but the box. (Read through the
    // dom mock's getter, which mints the element on first access.)
    const input = $.promptInput;
    input.value = "half a thought";
    await closing;
    await visited();

    // The subtree is back, re-activated, and the composer's unowned text went to the
    // restored chat (tab-close-draft.test.ts pins what that keeps).
    expect(hasTab("chat", "solo")).toBe(true);
    expect(getActiveTabId()).toBe(solo);
    expect(openers.chatShow).toHaveBeenCalledWith("solo");
    expect(vi.mocked(adoptUnownedComposer)).toHaveBeenCalledWith("solo");
    expect(vi.mocked(retargetComposer)).not.toHaveBeenCalled();
  });

  it("keyboard close of the last tab moves focus to the composer", async () => {
    expect.assertions(1);
    await openChat("solo");
    await paint();
    const row = rows()[0];
    row?.focus();
    row?.dispatchEvent(new KeyboardEvent("keydown", { key: "Delete", bubbles: true }));
    const input = document.getElementById("prompt-input");
    expect(document.activeElement).toBe(input);
  });
});

// `refreshRow` is private, so its two doors drive it; `editor` is always stale, and a `chat` with a
// current-epoch ledger record is "fresh".
describe("the freshness dispatcher", () => {
  it("refreshes the row an activation activated, after its onShow", async () => {
    await openEditorView("/w/a.ts");
    await visited();
    expect(openers.editorRefresh).toHaveBeenCalledWith("/w/a.ts");
    // The kind's VIEW activation first, then the data half: a refresh that ran
    // ahead of the show would fetch into a surface pointing at another subject.
    expect(openers.editorShow.mock.invocationCallOrder[0]).toBeLessThan(
      openers.editorRefresh.mock.invocationCallOrder[0] ?? 0,
    );
  });

  it("refreshes nothing when the view is already fresh", async () => {
    observeStamp({ kind: "chat", ref: "a", version: "1" });
    await openChat("a");
    expect(openers.chatShow).toHaveBeenCalledWith("a");
    expect(openers.chatRefresh).not.toHaveBeenCalled();
  });

  it("the already-active early return runs neither half", async () => {
    await openEditorView("/w/a.ts");
    await visited();
    openers.editorShow.mockClear();
    openers.editorRefresh.mockClear();
    await activateTab(tabIdFor("editor", "/w/a.ts"));
    expect(openers.editorShow).not.toHaveBeenCalled();
    expect(openers.editorRefresh).not.toHaveBeenCalled();
  });

  it("refreshActiveView refreshes the active row and no other", async () => {
    await openEditorView("/w/a.ts");
    await visited();
    await openEditorView("/w/b.ts");
    await visited();
    openers.editorRefresh.mockClear();
    refreshActiveView();
    expect(openers.editorRefresh.mock.calls).toEqual([["/w/b.ts"]]);
  });

  // It is not a mutation: it writes no projection state, so nothing re-renders and
  // no route is pushed. `pushRoute` is the router mock, which is the one channel a
  // URL could move through from here.
  it("refreshActiveView emits nothing and pushes no route", async () => {
    await openEditorView("/w/a.ts");
    await visited();
    await paint();
    const version = tabSetVersion();
    const painted = $.tabList.innerHTML;
    const { pushRoute } = await import("./router.js");
    vi.mocked(pushRoute).mockClear();

    refreshActiveView();
    await paint();

    expect(tabSetVersion()).toBe(version);
    expect($.tabList.innerHTML).toBe(painted);
    expect(vi.mocked(pushRoute)).not.toHaveBeenCalled();
  });

  // `activateSuccessor` leaves `state.active` empty on an empty strip, and a gap
  // arriving in that window has no view to refresh. Ruled rather than guarded:
  // reaching for the row unchecked would throw here.
  it("refreshActiveView is a no-op on an empty strip", () => {
    expect(() => {
      refreshActiveView();
    }).not.toThrow();
    expect(openers.chatRefresh).not.toHaveBeenCalled();
  });

  // `forgetRow` deliberately does NOT drop the ledger record: closing a tab does not
  // destroy its subject, so a reopened chat keeps its loaded window and costs zero
  // message fetches. Adding a `forgetView` call there turns this red.
  it("a closed chat tab reopens without refetching", async () => {
    observeStamp({ kind: "chat", ref: "a", version: "1" });
    await openChat("a");
    await closeTab(chatID("a"));
    openers.chatRefresh.mockClear();

    await openChat("a");

    expect(openers.chatShow).toHaveBeenCalledWith("a");
    expect(openers.chatRefresh).not.toHaveBeenCalled();
  });
});

// A drop shows its order at once; a pending reorder in tabs-sync keeps it until the server answers.

describe("a drop is shown before the server confirms it", () => {
  async function threeChatsHeld(): Promise<void> {
    await openChats("a", "b", "c");
    tabServer.setMode("manual");
  }

  it("shows a dropped order before the server's frame lands", async () => {
    expect.assertions(2);
    await threeChatsHeld();
    commitDrop?.([chatID("c"), chatID("a"), chatID("b")]);
    expect(await rowRefs()).toEqual(["c", "a", "b"]);
    expect(tabServer.pendingCount(), "the frame is still held").toBe(1);
  });

  it("keeps the dropped order through a render between the drop and the frame", async () => {
    expect.assertions(1);
    await threeChatsHeld();
    commitDrop?.([chatID("c"), chatID("a"), chatID("b")]);
    renameTab(chatID("a"), "renamed");
    expect(await rowRefs()).toEqual(["c", "a", "b"]);
  });

  // An open lays the strip out again before the reorder's frame lands, from the order the drop stored.
  it("keeps the dropped order through an open before the frame, the new tab last", async () => {
    expect.assertions(1);
    await threeChatsHeld();
    commitDrop?.([chatID("c"), chatID("a"), chatID("b")]);
    await openTab({ kind: "chat", ref: "d" });
    expect(await rowRefs()).toEqual(["c", "a", "b", "d"]);
  });

  it("keeps the dropped order through a re-list that predates it", async () => {
    expect.assertions(1);
    await threeChatsHeld();
    const before = {
      tabs: tabServer.subjects().map((s) => ({ ...s })),
      recent: [],
      version: tabServer.version(),
    };
    commitDrop?.([chatID("c"), chatID("a"), chatID("b")]);
    await settleTabs();
    tabServer.queueList(before);
    await listTabs();
    expect(await rowRefs()).toEqual(["c", "a", "b"]);
  });

  it("changes nothing on screen when the confirming frame lands", async () => {
    expect.assertions(2);
    await threeChatsHeld();
    commitDrop?.([chatID("c"), chatID("a"), chatID("b")]);
    await settleTabs();
    expect(await rowRefs()).toEqual(["c", "a", "b"]);
    tabServer.flushFrames();
    await settleTabs();
    expect(await rowRefs()).toEqual(["c", "a", "b"]);
  });

  // The re-list here is unreachable, so only the rollback can put the strip back.
  it("rolls a refused drop back and re-lists on a 409", async () => {
    expect.assertions(3);
    await openChats("a", "b", "c");
    const listsBefore = tabServer.listCalls();
    tabServer.failNext("reorder_tabs", 409, "set moved");
    tabServer.queueList(null);
    commitDrop?.([chatID("c"), chatID("a"), chatID("b")]);
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(1);
    expect(tabServer.listCalls()).toBe(listsBefore + 1);
    expect(await rowRefs()).toEqual(["a", "b", "c"]);
  });

  it("rolls a failed drop back", async () => {
    expect.assertions(2);
    await openChats("a", "b", "c");
    tabServer.failNext("reorder_tabs", 500, "boom");
    commitDrop?.([chatID("c"), chatID("a"), chatID("b")]);
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(1);
    expect(await rowRefs()).toEqual(["a", "b", "c"]);
  });
});

// Move up/down moves a GROUP within its section, committed like a drop.

describe("Move up / Move down in the chat menu", () => {
  // The root pair app boot mounts; the outer beforeEach has just reset the body.
  let releaseRegions: () => void = () => undefined;
  beforeEach(() => {
    releaseRegions = mountLiveRegions(document.body);
  });
  afterEach(() => {
    releaseRegions();
  });

  /** Open the context menu on `ref`'s row and answer with the items it offered. */
  async function menuFor(ref: string): Promise<ContextMenuItem[]> {
    await paint();
    const row = rows().find((r) => r.dataset["tabId"] === chatID(ref));
    if (row === undefined) {
      throw new Error(`no row for ${ref}`);
    }
    vi.mocked(showContextMenu).mockClear();
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    return vi.mocked(showContextMenu).mock.lastCall?.[0] ?? [];
  }

  function item(items: ContextMenuItem[], label: string): ContextMenuItem {
    const found = items.find((i) => i.label === label);
    if (found === undefined) {
      throw new Error(`no ${label}`);
    }
    return found;
  }

  async function expectAnnounced(expected: string): Promise<void> {
    const live = (): string =>
      document.querySelector('[role="status"][aria-live="polite"]')?.textContent ?? "";
    await until(() => live() === expected, `the live region to read "${expected}"`, {
      detail: () => `it reads "${live()}"`,
    });
    expect(live()).toBe(expected);
  }

  it("offers both after Pin and before the exports, on every chat row", async () => {
    expect.assertions(2);
    await openChat("p");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("p") });
    expect((await menuFor("p")).map((i) => i.label)).toEqual([
      "Pin",
      "Move up",
      "Move down",
      "Rename\u2026",
      "Export as Markdown",
      "Export as JSON",
      "Download Kiro session",
    ]);
    expect((await menuFor("kid")).map((i) => i.label)).toEqual([
      "Move up",
      "Move down",
      "Rename\u2026",
      "Export as Markdown",
      "Export as JSON",
      "Download Kiro session",
    ]);
  });

  it("disables Move up on the first group and Move down on the last", async () => {
    expect.assertions(4);
    await openChats("a", "b");
    expect(item(await menuFor("a"), "Move up").disabled).toBe(true);
    expect(item(await menuFor("a"), "Move down").disabled).toBe(false);
    expect(item(await menuFor("b"), "Move up").disabled).toBe(false);
    expect(item(await menuFor("b"), "Move down").disabled).toBe(true);
  });

  it("stays inside its section at either edge", async () => {
    expect.assertions(4);
    await openChats("a", "b", "c", "d");
    await setTabPinned(chatID("a"), true);
    await setTabPinned(chatID("d"), true);
    expect(item(await menuFor("b"), "Move up").disabled, "first in Open").toBe(true);
    expect(item(await menuFor("c"), "Move down").disabled, "last in Open, above Pinned").toBe(true);
    expect(item(await menuFor("a"), "Move up").disabled, "first in Pinned, under Open").toBe(true);
    expect(item(await menuFor("d"), "Move down").disabled, "last in Pinned").toBe(true);
  });

  it("sends the sectioned order and counts the position inside the section", async () => {
    expect.assertions(2);
    await openChats("p", "b", "c");
    await setTabPinned(chatID("p"), true);
    renameTab(chatID("c"), "Sea");
    item(await menuFor("c"), "Move up").action();
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")[0]?.payload["order"]).toEqual([
      chatID("c"),
      chatID("b"),
      chatID("p"),
    ]);
    await expectAnnounced("Moved Sea to position 1");
  });

  it("offers a Bot row a chat row's menu without Pin and with no Bot entry", async () => {
    expect.assertions(1);
    tabServer.markBots("x");
    await openChats("a", "x");
    expect((await menuFor("x")).map((i) => i.label)).toEqual([
      "Move up",
      "Move down",
      "Rename\u2026",
      "Export as Markdown",
      "Export as JSON",
      "Download Kiro session",
    ]);
  });

  it("offers Export Bot file after Export as JSON on a started Bot's row only", async () => {
    expect.assertions(4);
    tabServer.markBots("x", "d");
    await openChats("a", "x", "d");
    vi.mocked(getSession).mockImplementation(
      (id: string) =>
        ({
          bot: {
            state: id === "d" ? "draft" : "active",
            idle_minutes: 0,
            rules: 1,
            rules_version: 1,
            spec_version: 1,
          },
        }) as unknown as Session,
    );
    try {
      const labels = (await menuFor("x")).map((i) => i.label);
      expect(
        labels.slice(labels.indexOf("Export as JSON"), labels.indexOf("Export as JSON") + 2),
      ).toEqual(["Export as JSON", "Export Bot file"]);
      expect((await menuFor("d")).map((i) => i.label)).not.toContain("Export Bot file");
      vi.mocked(getSession).mockImplementation(() => undefined);
      expect((await menuFor("a")).map((i) => i.label)).not.toContain("Export Bot file");
      vi.mocked(getSession).mockImplementation(
        () =>
          ({
            bot: { state: "active", idle_minutes: 0, rules: 1, rules_version: 1, spec_version: 1 },
          }) as unknown as Session,
      );
      const run = vi
        .spyOn(exportBot, "dispatch")
        .mockImplementation(() => Promise.resolve(undefined) as never);
      item(await menuFor("x"), "Export Bot file").action();
      expect(run).toHaveBeenCalledWith({ chatID: "x", name: expect.any(String) as string });
    } finally {
      vi.mocked(getSession).mockImplementation(() => undefined);
    }
  });

  it("keeps a Bot inside Bots at either edge", async () => {
    expect.assertions(4);
    tabServer.markBots("x", "y");
    await openChats("a", "x", "y", "p");
    await setTabPinned(chatID("p"), true);
    expect(item(await menuFor("x"), "Move up").disabled, "first in Bots, under Pinned").toBe(true);
    expect(item(await menuFor("y"), "Move down").disabled, "last in Bots").toBe(true);
    expect(item(await menuFor("p"), "Move down").disabled, "last in Pinned, above Bots").toBe(true);
    expect(item(await menuFor("a"), "Move down").disabled, "last in Open").toBe(true);
  });

  it("moves a Bot inside Bots and counts its position there", async () => {
    expect.assertions(2);
    tabServer.markBots("x", "y");
    await openChats("a", "x", "y");
    renameTab(chatID("y"), "Why");
    item(await menuFor("y"), "Move up").action();
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")[0]?.payload["order"]).toEqual([
      chatID("a"),
      chatID("y"),
      chatID("x"),
    ]);
    await expectAnnounced("Moved Why to position 1");
  });

  it("disables both on a sub-tab, whose position is its parent's", async () => {
    expect.assertions(2);
    await openChat("p");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("p") });
    await openChat("other");
    const items = await menuFor("kid");
    expect(item(items, "Move up").disabled).toBe(true);
    expect(item(items, "Move down").disabled).toBe(true);
  });

  it("carries a parent's sub-tab with it, in one exact-set reorder", async () => {
    expect.assertions(3);
    await openChat("p");
    await openTab({ kind: "chat", ref: "kid", parent: chatID("p") });
    await openChat("other");
    item(await menuFor("other"), "Move up").action();
    await settleTabs();
    expect(await rowRefs()).toEqual(["other", "p", "kid"]);
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(1);
    expect(tabServer.sentOfType("reorder_tabs")[0]?.payload["order"]).toEqual([
      chatID("other"),
      chatID("p"),
      chatID("kid"),
    ]);
  });

  it("shows the move before the server's frame lands", async () => {
    expect.assertions(1);
    await openChats("a", "b");
    tabServer.setMode("manual");
    item(await menuFor("a"), "Move down").action();
    expect(await rowRefs()).toEqual(["b", "a"]);
  });

  it("announces the move with the drag's own phrase", async () => {
    expect.assertions(1);
    await openChats("a", "b");
    renameTab(chatID("b"), "Bee");
    item(await menuFor("b"), "Move up").action();
    await expectAnnounced("Moved Bee to position 1");
  });

  it("sends nothing from a disabled item", async () => {
    expect.assertions(2);
    await openChats("a", "b");
    const up = item(await menuFor("a"), "Move up");
    expect(up.disabled).toBe(true);
    up.action();
    await settleTabs();
    expect(tabServer.sentOfType("reorder_tabs")).toHaveLength(0);
  });
});

// iOS WebKit fires no `contextmenu` for a long press (https://bugs.webkit.org/show_bug.cgi?id=213953),
// so a chat row's menu opens from its own 500 ms touch hold too.
describe("the touch hold on a chat tab", () => {
  const HOLD_MS = 500;
  const AT = { x: 40, y: 100 };

  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"], shouldAdvanceTime: true });
    vi.mocked(showContextMenu).mockClear();
  });

  afterEach(() => {
    // A hold a case left pressed: its lift listener goes with the pointer.
    window.dispatchEvent(new PointerEvent("pointercancel", { pointerId: 1, pointerType: "touch" }));
  });

  function touchEvent(type: string, dx = 0, pointerId = 1, pointerType = "touch"): PointerEvent {
    return new PointerEvent(type, {
      pointerId,
      pointerType,
      isPrimary: pointerId === 1,
      buttons: type === "pointerup" ? 0 : 1,
      clientX: AT.x + dx,
      clientY: AT.y,
      bubbles: true,
      cancelable: true,
    });
  }

  function touch(
    type: string,
    target: Element,
    dx = 0,
    pointerId = 1,
    pointerType = "touch",
  ): void {
    target.dispatchEvent(touchEvent(type, dx, pointerId, pointerType));
  }

  /** Chats `a` and `b`, painted, `b` active; answers `a`'s row. */
  async function rowA(): Promise<HTMLElement> {
    await openChats("a", "b");
    await paint();
    const row = rows().find((r) => r.dataset["tabId"] === chatID("a"));
    if (row === undefined) {
      throw new Error("no row for a");
    }
    return row;
  }

  const menuLabels = (): string[] =>
    (vi.mocked(showContextMenu).mock.lastCall?.[0] ?? []).map((i) => i.label);

  function backgroundOf(value: string): string {
    const probe = document.createElement("div");
    probe.style.background = value;
    document.body.append(probe);
    const color = getComputedStyle(probe).backgroundColor;
    probe.remove();
    return color;
  }

  it("opens the chat menu once the hold reaches 500 ms, with no contextmenu", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS - 1);
    expect(showContextMenu, "before the hold completes").not.toHaveBeenCalled();
    vi.advanceTimersByTime(1);
    expect(showContextMenu).toHaveBeenCalledTimes(1);
    expect(menuLabels()[0]).toBe("Pin");
  });

  it("swallows the lift's click, so no tab opens and the menu stays", async () => {
    const row = await rowA();
    const outside = vi.fn();
    document.addEventListener("click", outside);
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS);
    touch("pointerup", row);
    row.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }));
    document.removeEventListener("click", outside);
    expect(getActiveTabId()).toBe(chatID("b"));
    expect(outside, "the menu's outside dismissal saw the lift").not.toHaveBeenCalled();
  });

  it("builds one menu when the platform's contextmenu follows the hold", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS);
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    expect(showContextMenu).toHaveBeenCalledTimes(1);
  });

  it("opens no menu for a touch that travels past the slop before the hold", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    touch("pointermove", row, pointerDragActivation("touch").slopPx + 1);
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).not.toHaveBeenCalled();
  });

  it("opens no menu for a touch the browser cancels before the hold", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    touch("pointercancel", row);
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).not.toHaveBeenCalled();
  });

  it("keeps the hold while another finger travels", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    touch("pointermove", row, pointerDragActivation("touch").slopPx + 1, 2);
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).toHaveBeenCalledTimes(1);
  });

  it("opens no menu when the row's drag refuses the hold", async () => {
    const row = await rowA();
    vi.mocked(yieldDragToMenu).mockReturnValueOnce(false);
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).not.toHaveBeenCalled();
  });

  /** The sidebar's scroller, above the row's own list, as in the app. */
  const sections = (): HTMLElement => document.getElementById("tab-sections") as HTMLElement;

  it("opens no menu for a touch that lands while the scroller holding the row is scrolling", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown"));
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).not.toHaveBeenCalled();
  });

  it("opens no menu from the platform's contextmenu for a touch that caught a fling", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown"));
    vi.advanceTimersByTime(HOLD_MS);
    const menu = new MouseEvent("contextmenu", { bubbles: true, cancelable: true });
    row.dispatchEvent(menu);
    expect(showContextMenu).not.toHaveBeenCalled();
    expect(menu.defaultPrevented, "the platform's own menu").toBe(true);
  });

  it("lets a tap that caught a fling click its row", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown"));
    touch("pointerup", row);
    row.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }));
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  it("opens the menu from the platform's contextmenu for the next touch after a fling's lift", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown"));
    touch("pointerup", row);
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    expect(showContextMenu).toHaveBeenCalledTimes(1);
  });

  it("opens the menu for a touch that lands after the scroller holding the row came to rest", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown"), SCROLLER_RESTED_MS);
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).toHaveBeenCalledTimes(1);
  });

  it("opens the menu when the scroller holding the row scrolls under a still finger", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    sections().dispatchEvent(new Event("scroll"));
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).toHaveBeenCalledTimes(1);
  });

  it("opens the menu for a touch that lands while a scroller that does not hold the row scrolls", async () => {
    const row = await rowA();
    const elsewhere = document.createElement("div");
    document.body.append(elsewhere);
    pressAfterScroll(elsewhere, row, touchEvent("pointerdown"));
    elsewhere.remove();
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).toHaveBeenCalledTimes(1);
  });

  it("swallows the held finger's lift click when a second finger lands on the row", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS);
    touch("pointerdown", row, 0, 2);
    touch("pointerup", row);
    row.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }));
    touch("pointercancel", row, 0, 2);
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("keeps the first finger's hold when a second finger lands before it completes", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(200);
    touch("pointerdown", row, 0, 2);
    vi.advanceTimersByTime(HOLD_MS - 200);
    expect(showContextMenu, "the first finger's hold").toHaveBeenCalledTimes(1);
    touch("pointerup", row);
    row.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }));
    touch("pointercancel", row, 0, 2);
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  const rowB = (): HTMLElement => {
    const row = rows().find((r) => r.dataset["tabId"] === chatID("b"));
    if (row === undefined) {
      throw new Error("no row for b");
    }
    return row;
  };
  const clickRow = (row: HTMLElement): void => {
    row.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }));
  };

  it("starts no hold for a second finger on another row", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(200);
    touch("pointerdown", rowB(), 30, 2);
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).toHaveBeenCalledTimes(1);
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1], "the first finger's point").toEqual(AT);
    touch("pointercancel", rowB(), 30, 2);
  });

  // A pointer's `contextmenu` is a PointerEvent carrying its id (https://www.w3.org/TR/pointerevents3/#the-click-auxclick-and-contextmenu-events).
  it("opens no menu from a second finger's contextmenu on another row", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    touch("pointerdown", rowB(), 30, 2);
    const menu = new PointerEvent("contextmenu", {
      pointerId: 2,
      pointerType: "touch",
      bubbles: true,
      cancelable: true,
      clientX: AT.x + 30,
      clientY: AT.y,
    });
    rowB().dispatchEvent(menu);
    expect(showContextMenu, "the second finger's menu").not.toHaveBeenCalled();
    expect(menu.defaultPrevented, "the platform's own menu").toBe(true);
    vi.advanceTimersByTime(HOLD_MS);
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1], "the first finger's hold").toEqual(AT);
    touch("pointercancel", rowB(), 30, 2);
  });

  it("starts a new hold for the next primary touch when the last one's end never arrived", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(200);
    touch("pointerdown", rowB());
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu).toHaveBeenCalledTimes(1);
    expect(vi.mocked(showContextMenu).mock.lastCall?.[2]?.returnFocus, "the new touch's row").toBe(
      rowB(),
    );
  });

  it("keeps the first finger's hold when a second finger lifts from another row", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(200);
    touch("pointerdown", rowB(), 30, 2);
    touch("pointerup", rowB(), 30, 2);
    vi.advanceTimersByTime(HOLD_MS - 200);
    expect(showContextMenu, "the first finger's hold").toHaveBeenCalledTimes(1);
  });

  // Each pointer type has its own primary pointer (https://www.w3.org/TR/pointerevents3/#the-primary-pointer).
  it("keeps the first finger's hold when a primary pen lands on another row", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(200);
    rowB().dispatchEvent(
      new PointerEvent("pointerdown", {
        pointerId: 2,
        pointerType: "pen",
        isPrimary: true,
        clientX: AT.x + 30,
        clientY: AT.y,
        bubbles: true,
      }),
    );
    vi.advanceTimersByTime(HOLD_MS - 200);
    expect(showContextMenu, "the first finger's hold").toHaveBeenCalledTimes(1);
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1], "the first finger's point").toEqual(AT);
  });

  it("opens the platform's contextmenu on a row whose touch travelled past the slop, and swallows its lift", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    touch("pointermove", row, pointerDragActivation("touch").slopPx + 1);
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    expect(showContextMenu).toHaveBeenCalledTimes(1);
    touch("pointerup", row, pointerDragActivation("touch").slopPx + 1);
    clickRow(row);
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it.each([
    { how: "a mouse", pointerType: "mouse" },
    { how: "the keyboard", pointerType: "" },
  ])("opens another row's menu from $how while a touch press is live", async ({ pointerType }) => {
    const row = await rowA();
    touch("pointerdown", row);
    rowB().dispatchEvent(
      new PointerEvent("contextmenu", {
        pointerId: 1,
        pointerType,
        bubbles: true,
        cancelable: true,
        clientX: AT.x + 30,
        clientY: AT.y,
      }),
    );
    expect(showContextMenu).toHaveBeenCalledTimes(1);
    expect(vi.mocked(showContextMenu).mock.lastCall?.[2]?.returnFocus).toBe(rowB());
    touch("pointercancel", row);
  });

  it("credits a contextmenu that carries no pointer to the live press's row", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    rowB().dispatchEvent(
      new MouseEvent("contextmenu", {
        bubbles: true,
        cancelable: true,
        clientX: AT.x,
        clientY: AT.y + 30,
      }),
    );
    expect(showContextMenu).toHaveBeenCalledTimes(1);
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1]).toEqual({ x: AT.x, y: AT.y + 30 });
    expect(vi.mocked(showContextMenu).mock.lastCall?.[2]?.returnFocus, "the pressed row").toBe(row);
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu, "the hold after the menu").toHaveBeenCalledTimes(1);
  });

  it("places a credited menu that carries no point at the pressed row", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    rowB().dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    const box = row.getBoundingClientRect();
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1]).toEqual({ x: box.left, y: box.bottom });
    touch("pointercancel", row);
  });

  it("leaves the lift's click to the row's drag when the drag refuses the hold", async () => {
    const row = await rowA();
    vi.mocked(yieldDragToMenu).mockReturnValueOnce(false);
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS);
    touch("pointerup", row);
    clickRow(row);
    expect(getActiveTabId()).toBe(chatID("a"));
  });

  it("swallows the lift of a touch that caught a fling and stayed down past the hold", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown"));
    vi.advanceTimersByTime(HOLD_MS);
    touch("pointerup", row);
    clickRow(row);
    expect(showContextMenu).not.toHaveBeenCalled();
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("swallows the lift of a touch that caught a fling and got the platform's contextmenu", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown"));
    vi.advanceTimersByTime(300);
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    touch("pointerup", row);
    clickRow(row);
    expect(showContextMenu).not.toHaveBeenCalled();
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("opens no menu from the platform's contextmenu for a pen that caught a fling, and swallows its lift", async () => {
    const row = await rowA();
    pressAfterScroll(sections(), row, touchEvent("pointerdown", 0, 1, "pen"));
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    touch("pointerup", row, 0, 1, "pen");
    clickRow(row);
    expect(showContextMenu).not.toHaveBeenCalled();
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("opens a pen's menu from the platform's contextmenu alone on a still list, and swallows its lift", async () => {
    const row = await rowA();
    touch("pointerdown", row, 0, 1, "pen");
    vi.advanceTimersByTime(HOLD_MS);
    expect(showContextMenu, "by time alone").not.toHaveBeenCalled();
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    expect(showContextMenu).toHaveBeenCalledTimes(1);
    touch("pointerup", row, 0, 1, "pen");
    clickRow(row);
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("swallows the lift click when the scroller holding the row scrolls after the menu opens", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS);
    sections().dispatchEvent(new Event("scroll"));
    touch("pointerup", row);
    row.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 }));
    expect(getActiveTabId()).toBe(chatID("b"));
  });

  it("holds again from a new first finger after a held finger's lift never arrived", async () => {
    const row = await rowA();
    touch("pointerdown", row);
    vi.advanceTimersByTime(HOLD_MS);
    row.dispatchEvent(
      new PointerEvent("pointerdown", {
        pointerId: 3,
        pointerType: "touch",
        isPrimary: true,
        clientX: AT.x,
        clientY: AT.y,
        bubbles: true,
      }),
    );
    vi.advanceTimersByTime(HOLD_MS);
    touch("pointercancel", row, 0, 3);
    expect(showContextMenu).toHaveBeenCalledTimes(2);
  });

  it("places a keyboard-opened menu, which carries no point, at the row's left and bottom", async () => {
    const row = await rowA();
    const box = row.getBoundingClientRect();
    row.dispatchEvent(
      new MouseEvent("contextmenu", { bubbles: true, cancelable: true, clientX: 0, clientY: 0 }),
    );
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1]).toEqual({ x: box.left, y: box.bottom });
  });

  it("places a pointer-opened menu at the pointer", async () => {
    const row = await rowA();
    row.dispatchEvent(
      new MouseEvent("contextmenu", {
        bubbles: true,
        cancelable: true,
        clientX: AT.x,
        clientY: AT.y,
      }),
    );
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1]).toEqual(AT);
  });

  it("places a held menu at the touch point, a 0 coordinate included", async () => {
    const row = await rowA();
    row.dispatchEvent(
      new PointerEvent("pointerdown", {
        pointerId: 1,
        pointerType: "touch",
        isPrimary: true,
        clientX: AT.x,
        clientY: 0,
        bubbles: true,
      }),
    );
    vi.advanceTimersByTime(HOLD_MS);
    expect(vi.mocked(showContextMenu).mock.lastCall?.[1]).toEqual({ x: AT.x, y: 0 });
  });

  it("paints the row a menu is open on in its hover wash", async () => {
    const style = mountAppCSS();
    try {
      const row = await rowA();
      row.setAttribute("data-menu-open", "");
      for (const a of row.getAnimations()) {
        a.finish();
      }
      expect(getComputedStyle(row).backgroundColor).toBe(backgroundOf("var(--c-hover-select)"));
    } finally {
      style.remove();
    }
  });

  it("selects no text and shows no callout on a chat row", async () => {
    const style = mountAppCSS();
    try {
      const row = await rowA();
      expect(getComputedStyle(row).userSelect).toBe("none");
    } finally {
      style.remove();
    }
    // WebKit's callout is iOS-only: Chromium computes no such property, so the declaration is read.
    expect(ruleBody(loadCSS("10-shell-app.css"), '.tab[data-kind="chat"]')).toMatch(
      /(?:^|[;{\s])-webkit-touch-callout:\s*none;/,
    );
  });
});

// ---------------------------------------------------------------------------
// In-place rename of a chat row: double-click, F2 or the menu's Rename…
// opens a field over the name; Enter or blur sends `rename_chat`, Escape sends
// nothing. The label itself repaints from the server's frame, not from here.
// ---------------------------------------------------------------------------

describe("in-place chat rename", () => {
  async function rowFor(ref: string): Promise<HTMLElement> {
    await paint();
    const row = rows().find((r) => r.dataset["tabId"] === chatID(ref));
    if (row === undefined) {
      throw new Error(`no row for ${ref}`);
    }
    return row;
  }

  function field(row: HTMLElement): HTMLInputElement {
    const input = row.querySelector<HTMLInputElement>(".tab-name-input");
    if (input === null) {
      throw new Error("no rename field");
    }
    return input;
  }

  function renames(): unknown[] {
    return tabServer.sentOfType("rename_chat").map((c) => c.payload);
  }

  it("opens a bounded, labelled field on double-click", async () => {
    expect.assertions(3);
    await openChat("a");
    const row = await rowFor("a");
    row.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    const input = field(row);
    expect(input.maxLength).toBe(128);
    expect(input.getAttribute("aria-label")).toBe("Chat name");
    expect(document.activeElement).toBe(input);
  });

  it("sends the trimmed name on Enter", async () => {
    expect.assertions(2);
    await openChat("a");
    const row = await rowFor("a");
    row.dispatchEvent(new KeyboardEvent("keydown", { key: "F2", bubbles: true }));
    const input = field(row);
    input.value = "  Release notes  ";
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settleTabs();
    expect(renames()).toEqual([{ name: "Release notes" }]);
    expect(row.querySelector(".tab-name-input")).toBeNull();
  });

  it("sends nothing on Escape and puts the name back", async () => {
    expect.assertions(3);
    await openChat("a");
    const row = await rowFor("a");
    row.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    const input = field(row);
    input.value = "Something else";
    input.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await settleTabs();
    expect(renames()).toEqual([]);
    expect(row.querySelector(".tab-name-input")).toBeNull();
    expect(row.querySelector<HTMLElement>(".tab-name")?.hidden).toBe(false);
  });

  it("sends nothing for an unchanged name or an emptied field that is left, and an empty name on Enter", async () => {
    expect.assertions(3);
    await openChat("a");
    const row = await rowFor("a");
    row.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    field(row).dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settleTabs();
    expect(renames()).toEqual([]);
    row.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    const input = field(row);
    input.value = "   ";
    input.blur();
    await settleTabs();
    expect(renames()).toEqual([]);
    row.dispatchEvent(new MouseEvent("dblclick", { bubbles: true }));
    field(row).value = "   ";
    field(row).dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
    await settleTabs();
    expect(renames()).toEqual([{ name: "" }]);
  });

  it("opens from the context menu", async () => {
    expect.assertions(1);
    await openChat("a");
    const row = await rowFor("a");
    vi.mocked(showContextMenu).mockClear();
    row.dispatchEvent(new MouseEvent("contextmenu", { bubbles: true, cancelable: true }));
    const items = vi.mocked(showContextMenu).mock.lastCall?.[0] ?? [];
    items.find((i) => i.label === "Rename\u2026")?.action();
    expect(row.querySelector(".tab-name-input")).not.toBeNull();
  });
});

// The URL follows the tab the reader is shown. A switch defers its activation past the gesture's
// frame, so `showView` (which re-runs on every emit) must not push the target's route before the
// activation does, and the activation pushes it once.
describe("routes follow the activation", () => {
  it("a sub-tab change on the active settings tab pushes its route", async () => {
    await openTab({ kind: "settings" });
    tabsModule.flushActivationForTest();
    vi.mocked(pushRoute).mockClear();

    setSettingsTab("tools");

    expect(vi.mocked(pushRoute).mock.calls).toEqual([[{ kind: "settings", tab: "tools" }]]);
  });

  it("a pending switch pushes no route until its activation runs, then pushes it once", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    await openChats("a", "b");
    vi.mocked(pushRoute).mockClear();

    kept.push(activateTab(chatID("a")));

    expect(vi.mocked(pushRoute), "pushed while the activation is pending").not.toHaveBeenCalled();
    tabsModule.flushActivationForTest();
    expect(vi.mocked(pushRoute).mock.calls).toEqual([[{ kind: "chat", id: "a" }]]);
    await Promise.all(kept);
  });

  it("a route change on a target whose activation has run pushes the new route", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    await openChats("a");
    await openTab({ kind: "settings" });
    kept.push(activateTab(chatID("a")));
    tabsModule.flushActivationForTest();
    kept.push(activateTab(tabIdFor("settings")));
    tabsModule.flushActivationForTest();
    vi.mocked(pushRoute).mockClear();

    setSettingsTab("tools");

    expect(vi.mocked(pushRoute).mock.calls).toEqual([[{ kind: "settings", tab: "tools" }]]);
    await Promise.all(kept);
  });
});

// A link to a sub-tab (Code intelligence's Install, a recipe's Permissions, Connect GitHub) must
// show that panel, whether its view is closed or already on another sub-tab.
describe("a view opener shows the sub-tab it names", () => {
  it("Settings, closed and then already open", async () => {
    await openSettingsView("tools");
    tabsModule.flushActivationForTest();
    expect(getActiveTabRoute()).toEqual({ kind: "settings", tab: "tools" });
    expect(subTabOf("settings")).toBe("tools");
    expect(vi.mocked(pushRoute)).toHaveBeenLastCalledWith({ kind: "settings", tab: "tools" });

    await openSettingsView("permissions");
    expect(subTabOf("settings")).toBe("permissions");
    expect(vi.mocked(pushRoute)).toHaveBeenLastCalledWith({ kind: "settings", tab: "permissions" });
  });

  it("the git view", async () => {
    await openGitView("sources");
    tabsModule.flushActivationForTest();
    expect(getActiveTabRoute()).toEqual({ kind: "git", tab: "sources" });
    expect(subTabOf("git")).toBe("sources");
    expect(vi.mocked(pushRoute)).toHaveBeenLastCalledWith({ kind: "git", tab: "sources" });
  });

  it("a row the frame builds while the response is held is born on the door's route", async () => {
    tabServer.holdResponses();
    const opening = openSettingsView("instructions");
    await vi.waitFor(() => {
      expect(tabIdFor("settings")).not.toBe("");
    });
    expect(subTabOf("settings")).toBe("instructions");
    tabServer.releaseResponses();
    await opening;
    expect(subTabOf("settings")).toBe("instructions");
  });

  it("a row the response builds is born on the door's route", async () => {
    tabServer.setMode("response-first");
    await openSettingsView("instructions");
    expect(subTabOf("settings")).toBe("instructions");
  });

  it("a failed open leaves no route for a later row", async () => {
    tabServer.failNext("open_tab");
    await openSettingsView("tools");
    expect(tabIdFor("settings")).toBe("");
    tabServer.openElsewhere({ kind: "settings" });
    tabServer.flushFrames();
    expect(subTabOf("settings")).toBe("general");
  });

  it("a toggle onto an open background tab keeps its sub-tab", async () => {
    await openSettingsView("tools");
    await openChats("a");
    await toggleSettingsView();
    tabsModule.flushActivationForTest();
    expect(getActiveTabRoute()).toEqual({ kind: "settings", tab: "tools" });
  });
});

describe("subTabOf", () => {
  it("answers null with no row and follows a background row's route", async () => {
    const seen: (string | null)[] = [];
    const shown = computed(() => subTabOf("settings"));
    const stop = effect(() => {
      seen.push(shown.value);
    });
    await openTab({ kind: "settings", activate: false });
    setSettingsTab("permissions");
    await closeTab(tabIdFor("settings"));
    stop();
    expect(seen).toEqual([null, "general", "permissions", null]);
  });
});

describe("recentClosed", () => {
  const alpha = {
    ref: "c-alpha",
    record: "r-c-alpha",
    name: "Alpha",
    closed_at: 1_700_000_000_000,
  };
  const beta = { ref: "c-beta", record: "r-c-beta", name: "Beta", closed_at: 1_700_000_001_000 };

  /** The tracked reader, through the namespace: a named import of an export a build lacks fails
   *  the whole file's linking. */
  function held(): readonly unknown[] {
    return (tabsModule as unknown as { recentClosed: () => readonly unknown[] }).recentClosed();
  }

  it("adopts the list a boot read carries", async () => {
    tabServer.queueList({ tabs: [], recent: [beta, alpha], version: 3 });
    await listTabs();
    expect(held()).toEqual([beta, alpha]);
  });

  it("adopts the list a frame carries and keeps it through a frame without one", async () => {
    tabServer.queueList({ tabs: [], recent: [], version: 1 });
    await listTabs();
    tabServer.emitRaw({ recent: { items: [alpha] }, version: 2 });
    await settleTabs();
    expect(held()).toEqual([alpha]);

    tabServer.emitRaw({ changed: fakeSubject("tb_x", { ref: "c-x" }), version: 3 });
    await settleTabs();
    expect(held()).toEqual([alpha]);

    tabServer.emitRaw({ recent: { items: [] }, version: 4 });
    await settleTabs();
    expect(held()).toEqual([]);
  });

  it("ignores the list a stale frame carries", async () => {
    tabServer.queueList({ tabs: [], recent: [alpha], version: 5 });
    await listTabs();
    tabServer.emitRaw({ recent: { items: [beta] }, version: 5 });
    tabServer.emitRaw({ recent: { items: [beta] }, version: 4 });
    await settleTabs();
    expect(held()).toEqual([alpha]);
  });

  it("is replaced by a re-list after a gap", async () => {
    tabServer.queueList({ tabs: [], recent: [alpha], version: 1 });
    await listTabs();
    tabServer.queueList({ tabs: [], recent: [beta], version: 7 });
    tabServer.emitRaw({ recent: { items: [] }, version: 6 });
    await settleTabs();
    expect(tabServer.listCalls()).toBe(2);
    expect(held()).toEqual([beta]);
  });

  it("is never edited by this device: its own open and close leave it until a frame says", async () => {
    tabServer.queueList({ tabs: [], recent: [alpha], version: 0 });
    await listTabs();
    // The fake server's frames carry no `recent`, as a server whose list did not change sends.
    await openChat("c-alpha");
    expect(held()).toEqual([alpha]);
    await closeTab(chatID("c-alpha"));
    await settleTabs();
    expect(held()).toEqual([alpha]);
  });

  it("is a tracked read: an effect over it re-runs when a frame replaces it", async () => {
    tabServer.queueList({ tabs: [], recent: [], version: 1 });
    await listTabs();
    const seen: number[] = [];
    const stop = effect(() => {
      seen.push(held().length);
    });
    tabServer.emitRaw({ recent: { items: [beta, alpha] }, version: 2 });
    await settleTabs();
    stop();
    expect(seen).toEqual([0, 2]);
  });

  it("names a chat a remote frame opens, and one a re-list adds, in the tracked open refs", async () => {
    tabServer.queueList({ tabs: [], recent: [], version: 1 });
    await listTabs();
    const seen: string[][] = [];
    const stop = effect(() => {
      seen.push(tabsModule.openChatRefs());
    });
    tabServer.emitRaw({ changed: fakeSubject("tb_r", { ref: "c-remote" }), version: 2 });
    await settleTabs();
    tabServer.queueList({
      tabs: [fakeSubject("tb_r", { ref: "c-remote" }), fakeSubject("tb_l", { ref: "c-listed" })],
      recent: [],
      version: 9,
    });
    tabServer.emitRaw({ recent: { items: [] }, version: 8 });
    await settleTabs();
    stop();
    expect(seen.at(-1)).toEqual(["c-remote", "c-listed"]);
    expect(seen).toContainEqual(["c-remote"]);
  });
});

// The server moves a tab when its file is renamed (Membership.FollowRename): the same id, a new ref.
describe("a retargeted tab", () => {
  const from = "/workspace/.kiro/prompts/Remember.md";
  const to = "/workspace/.kiro/prompts/Recall.md";
  const nameOf = async (id: string): Promise<string | null | undefined> => {
    await paint();
    return rows()
      .find((r) => r.dataset["tabId"] === id)
      ?.querySelector(".tab-name")?.textContent;
  };

  it("rebuilds the row's name and route and hands the old spec the new ref", async () => {
    await openChat("a");
    await openEditorView(from, { activate: false });
    const id = tabIdFor("editor", from);
    tabServer.retargetRemotely(id, to);
    await settleTabs();
    expect(openers.editorMove).toHaveBeenCalledWith(from, to);
    expect(openers.editorClose).not.toHaveBeenCalled();
    expect(tabIdFor("editor", to)).toBe(id);
    expect(tabIdFor("editor", from)).toBe("");
    expect(await nameOf(id)).toBe("Recall.md");
    expect(getActiveTabId(), "a background tab stays in the background").toBe(chatID("a"));
    expect(openers.editorShow).not.toHaveBeenCalledWith(to);
  });

  it("an active retargeted tab replaces the address and shows the new path", async () => {
    await openEditorView(from);
    await visited();
    const id = tabIdFor("editor", from);
    vi.mocked(pushRoute).mockClear();
    vi.mocked(replaceRoute).mockClear();
    openers.editorShow.mockClear();
    tabServer.retargetRemotely(id, to);
    await settleTabs();
    // The address is replaced before the view's own push, which router.ts then skips as the current address, so
    // Back does not return to the old path.
    const replaced = vi.mocked(replaceRoute).mock.invocationCallOrder[0] ?? Infinity;
    expect(vi.mocked(replaceRoute)).toHaveBeenCalledWith({ kind: "file", path: to });
    for (const [i, [route]] of vi.mocked(pushRoute).mock.calls.entries()) {
      if (route.kind === "file" && route.path === to) {
        expect(vi.mocked(pushRoute).mock.invocationCallOrder[i]).toBeGreaterThan(replaced);
      }
    }
    expect(openers.editorShow).toHaveBeenCalledWith(to);
    expect(getActiveTabRoute()).toEqual({ kind: "file", path: to });
  });

  it("a re-list carrying a new ref does the same", async () => {
    await openEditorView(from, { activate: false });
    const id = tabIdFor("editor", from);
    tabServer.retargetElsewhere(id, to);
    await listTabs();
    await settleTabs();
    expect(openers.editorMove).toHaveBeenCalledWith(from, to);
    expect(tabIdFor("editor", to)).toBe(id);
    expect(await nameOf(id)).toBe("Recall.md");
  });

  it("a web tab's retarget releases the old preview and shows the new one", async () => {
    const page = "/workspace/site/index.html";
    const moved = "/workspace/site/home.html";
    await openTab({ kind: "web", ref: page });
    await visited();
    const id = tabIdFor("web", page);
    web.show.mockClear();
    tabServer.retargetRemotely(id, moved);
    await settleTabs();
    await vi.waitFor(() => {
      expect(web.release).toHaveBeenCalledWith(page);
      expect(web.show).toHaveBeenCalledWith(moved);
    });
    expect(tabIdFor("web", moved)).toBe(id);
  });
});
