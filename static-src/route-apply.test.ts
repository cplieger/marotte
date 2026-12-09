import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import { useSteppableClock } from "./__test-helpers__/fake-clock.js";
import type * as Router from "./router.js";
import type * as Chat from "./chat.js";
import type * as StoreLoad from "./store-load.js";
import type * as WebView from "./web-view.js";
import type * as EditorOpeners from "./editor-openers.js";
import type * as Files from "./files.js";
import type * as SettingsHighlight from "./settings-highlight.js";
import type * as DeviceView from "./device-view.js";
import type * as Dom from "./dom.js";
import type * as TabsDrag from "./tabs-drag.js";
import type * as Store from "./store.js";
import type * as RunStore from "./run-store.js";
import type * as ComposerState from "./composer-state.js";
import type * as ContextMenu from "./context-menu.js";
import type * as ChatExport from "./chat-export.js";
import type * as Toast from "./toast.js";
import type * as Transport from "./transport.js";
import type * as ApiClient from "./api-client.js";
import type * as TurnRail from "./turn-rail.js";
import type * as Docs from "./docs.js";

vi.mock("./router.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Router>()),
  pushRoute: vi.fn(),
  replaceRoute: vi.fn(),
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
vi.mock("./web-view.js", async (importOriginal) => ({
  ...(await importOriginal<typeof WebView>()),
  showWebTab: vi.fn(),
  releaseWebTab: vi.fn(),
}));
vi.mock("./editor-openers.js", async (importOriginal) => ({
  ...(await importOriginal<typeof EditorOpeners>()),
  openFile: vi.fn(),
}));
vi.mock("./files.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Files>()),
  pointFilesTab: vi.fn(),
}));
vi.mock("./settings-highlight.js", async (importOriginal) => ({
  ...(await importOriginal<typeof SettingsHighlight>()),
  flushURLHighlight: vi.fn(),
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
vi.mock("./dom.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Dom>()),
  $: new Proxy(
    {},
    {
      get: (_t, prop: string) => {
        if (prop === "tabList") {
          let tl = document.getElementById("tab-list");
          if (tl === null) {
            tl = document.createElement("div");
            tl.id = "tab-list";
            document.body.appendChild(tl);
          }
          return tl;
        }
        return document.createElement("div");
      },
    },
  ),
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
vi.mock("./tabs-drag.js", async (importOriginal) => ({
  ...(await importOriginal<typeof TabsDrag>()),
  attachDrag: vi.fn(),
  isDragHandled: vi.fn(() => false),
  setReorderCallback: vi.fn(),
  setReprojectCallback: vi.fn(),
  dragOwnsStrip: vi.fn(() => false),
  exceedsSlop: vi.fn(() => false),
  pointerDragActivation: vi.fn(() => ({ holdMs: 150, slopPx: 8 })),
}));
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
vi.mock("./turn-rail.js", async (importOriginal) => ({
  ...(await importOriginal<typeof TurnRail>()),
  jumpToTurn: vi.fn(() => Promise.resolve(true)),
}));
vi.mock("./docs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Docs>()),
  resolveDocsTab: vi.fn(() => "steering"),
  showDocsTab: vi.fn(),
  refreshDocsView: vi.fn(),
}));
vi.mock("./bot-advanced.js", async (importOriginal) => ({
  ...(await importOriginal<Record<string, unknown>>()),
  openBotAdvanced: vi.fn(),
  closeBotAdvanced: vi.fn(() => Promise.resolve(true)),
}));
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiGetTyped: (await import("./__test-helpers__/tabs-server.js")).tabListRead(),
  apiGet: vi.fn(() => Promise.resolve(null)),
}));

import { closeTab, getActiveTabId, getActiveTabRoute, tabIdFor, _resetForTest } from "./tabs.js";
import { get, getActiveId } from "./store.js";
import { switchSession } from "./chat.js";
import { jumpToTurn as jumpToTurnFn } from "./turn-rail.js";

const jumpToTurn = vi.mocked(jumpToTurnFn);
import { applyRoute } from "./route-apply.js";
import { closeBotAdvanced, openBotAdvanced } from "./bot-advanced.js";
import { replaceRoute } from "./router.js";
import { registerTabOpeners, _resetTabOpenersForTest } from "./tab-materialize.js";
import { ingestTabsChanged, listTabs, _resetTabsSyncForTest } from "./tabs-sync.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { bindTabsSync, tabServer } from "./__test-helpers__/tabs-server.js";
import type { Route } from "./route-path.js";

bindTabsSync({ ingest: ingestTabsChanged, list: listTabs });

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
      refresh: vi.fn(() => Promise.resolve()),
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
  vi.mocked(replaceRoute).mockClear();
  document.body.innerHTML = '<div id="tab-list"></div>';
});

afterEach(() => {
  vi.useRealTimers();
  _resetTabsSyncForTest();
});

/** An open is a server round trip whose frame is what paints, so a check polls. */
async function settled(check: () => boolean, what: string): Promise<void> {
  for (let i = 0; i < 50; i++) {
    if (check()) {
      break;
    }
    await new Promise((r) => {
      setTimeout(r, 1);
    });
  }
  expect(check(), what).toBe(true);
}

const page = "/workspace/demo/index.html";
const webRoute: Route = { kind: "web", path: page };
const otherPage = "/workspace/demo/other.html";
const otherWebRoute: Route = { kind: "web", path: otherPage };

describe("applyRoute for a web preview", () => {
  it("opens the preview tab a deep link names", async () => {
    expect.assertions(1);
    await applyRoute(webRoute, "deeplink");
    await settled(() => tabIdFor("web", page) !== "", "the web tab opened");
  });

  it("activates an open preview tab from a history entry without canonicalizing", async () => {
    expect.assertions(3);
    await applyRoute(webRoute, "deeplink");
    await settled(() => tabIdFor("web", page) !== "", "the web tab opened");
    const id = tabIdFor("web", page);
    await applyRoute(webRoute, "history");
    expect(tabIdFor("web", page)).toBe(id);
    expect(replaceRoute).not.toHaveBeenCalled();
  });

  it("refuses to reopen a closed preview tab from a history entry", async () => {
    expect.assertions(5);
    await applyRoute(webRoute, "deeplink");
    await settled(() => tabIdFor("web", page) !== "", "the web tab opened");
    await closeTab(tabIdFor("web", page));
    await settled(() => tabIdFor("web", page) === "", "the web tab closed");
    useSteppableClock();
    await applyRoute(webRoute, "history");
    // Any timer the route queued has run, and a second page opened after that rides the same open
    // path, so a reopen started by either would have landed first.
    await vi.runAllTimersAsync();
    await applyRoute(otherWebRoute, "deeplink");
    await settled(() => tabIdFor("web", otherPage) !== "", "the other web tab opened");
    expect(tabIdFor("web", page)).toBe("");
    expect(replaceRoute).toHaveBeenCalledTimes(1);
  });
});

describe("applyRoute for a turn permalink", () => {
  it("lands a #turn-<n> through the rail's jump once the chat is active", async () => {
    vi.mocked(get).mockReturnValue({ id: "c1" } as ReturnType<typeof get>);
    vi.mocked(getActiveId).mockReturnValue("c1");
    vi.mocked(switchSession).mockResolvedValue("activated");
    jumpToTurn.mockClear();
    await applyRoute({ kind: "chat", id: "c1", turn: 7 }, "deeplink");
    await settled(() => jumpToTurn.mock.calls.length > 0, "the jump ran");
    expect(jumpToTurn).toHaveBeenCalledWith("c1", 7);
  });

  it("does not jump for a plain chat route", async () => {
    vi.mocked(get).mockReturnValue({ id: "c1" } as ReturnType<typeof get>);
    vi.mocked(getActiveId).mockReturnValue("c1");
    vi.mocked(switchSession).mockResolvedValue("activated");
    jumpToTurn.mockClear();
    useSteppableClock();
    await applyRoute({ kind: "chat", id: "c1" }, "deeplink");
    // Any timer the route queued has run, and a permalink applied after that lands through the
    // same switch and import, so a jump started by either would be recorded ahead of it.
    await vi.runAllTimersAsync();
    await applyRoute({ kind: "chat", id: "c1", turn: 7 }, "deeplink");
    await settled(() => jumpToTurn.mock.calls.length > 0, "the permalink's jump ran");
    expect(jumpToTurn.mock.calls).toEqual([["c1", 7]]);
  });
});

// A Bot's Advanced page is `/chat/{id}/bot` (design.md §9.3): the Bot's own tab, then the page.
describe("applyRoute for a Bot's page", () => {
  const bot = {
    id: "c1",
    bot: { state: "active", idle_minutes: 0, rules: 1, rules_version: 1, spec_version: 0 },
  };

  beforeEach(() => {
    vi.mocked(openBotAdvanced).mockClear();
    vi.mocked(closeBotAdvanced).mockClear();
    vi.mocked(switchSession).mockReset();
    vi.mocked(switchSession).mockResolvedValue("activated");
  });

  it("opens the Bot's tab, then its page", async () => {
    vi.mocked(get).mockReturnValue(bot as ReturnType<typeof get>);
    vi.mocked(getActiveId).mockReturnValue("c1");
    await applyRoute({ kind: "chat", id: "c1", bot: true }, "deeplink");
    await settled(() => vi.mocked(openBotAdvanced).mock.calls.length > 0, "the page opened");
    expect(switchSession).toHaveBeenCalledWith("c1");
    expect(openBotAdvanced).toHaveBeenCalledWith("c1");
    expect(replaceRoute).not.toHaveBeenCalled();
  });

  it("canonicalizes the segment away on a chat that is not a Bot", async () => {
    vi.mocked(get).mockReturnValue({ id: "c1" } as ReturnType<typeof get>);
    vi.mocked(getActiveId).mockReturnValue("c1");
    useSteppableClock();
    await applyRoute({ kind: "chat", id: "c1", bot: true }, "deeplink");
    await vi.runAllTimersAsync();
    expect(replaceRoute).toHaveBeenCalledWith({ kind: "chat", id: "c1" });
    expect(switchSession).toHaveBeenCalledWith("c1");
    expect(openBotAdvanced).not.toHaveBeenCalled();
  });

  it("leaves the page for the view under it when Back lands on the Bot's chat", async () => {
    vi.mocked(get).mockReturnValue(bot as ReturnType<typeof get>);
    vi.mocked(getActiveId).mockReturnValue("c1");
    await applyRoute({ kind: "chat", id: "c1" }, "deeplink");
    await settled(() => vi.mocked(closeBotAdvanced).mock.calls.length > 0, "the page closed");
    expect(openBotAdvanced).not.toHaveBeenCalled();
  });
});

describe("applyRoute for a docs sub-tab", () => {
  it("records the sub-tab the docs page applied, not the one the URL asked for", async () => {
    await applyRoute({ kind: "docs", tab: "memories" }, "deeplink");
    await settled(() => tabIdFor("docs") !== "", "the docs tab opened");
    await settled(
      () =>
        JSON.stringify(getActiveTabRoute()) === JSON.stringify({ kind: "docs", tab: "steering" }),
      "the docs tab's route names the applied sub-tab",
    );
  });
});

// The server answers an open of a (kind, ref) the strip holds with `created: false` and changes
// nothing, so a deep link or Back to such a tab activates it with no round trip.
describe("applyRoute to a tab already in the strip", () => {
  const cases: { route: Route; kind: Parameters<typeof tabIdFor>[0]; ref: string }[] = [
    { route: { kind: "docs", tab: "steering" }, kind: "docs", ref: "" },
    { route: { kind: "settings", tab: "general" }, kind: "settings", ref: "" },
    { route: { kind: "git", tab: "changes" }, kind: "git", ref: "" },
    { route: { kind: "run", id: "wf_1" }, kind: "run", ref: "wf_1" },
    { route: { kind: "spec", dir: "/workspace/s" }, kind: "spec", ref: "/workspace/s" },
    { route: { kind: "subagent", chat: "c1", id: "t1" }, kind: "subagent", ref: "c1/t1" },
    { route: webRoute, kind: "web", ref: page },
  ];
  for (const c of cases) {
    it(`activates an open ${c.route.kind} tab without sending open_tab`, async () => {
      expect.assertions(4);
      await applyRoute(c.route, "deeplink");
      await settled(() => tabIdFor(c.kind, c.ref) !== "", `the ${c.route.kind} tab opened`);
      const away = c.kind === "web" ? otherPage : page;
      await applyRoute({ kind: "web", path: away }, "deeplink");
      await settled(() => getActiveTabId() === tabIdFor("web", away), "another tab is active");
      const sends = tabServer.sentOfType("open_tab").length;
      await applyRoute(c.route, "deeplink");
      await settled(
        () => getActiveTabId() === tabIdFor(c.kind, c.ref),
        `the ${c.route.kind} tab is active`,
      );
      expect(tabServer.sentOfType("open_tab")).toHaveLength(sends);
    });
  }
});
