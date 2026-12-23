import { describe, it, expect, beforeEach, afterEach, vi } from "vitest";
import type * as Dom from "./dom.js";
import type * as ApiClient from "./api-client.js";

import routeApplySrc from "./route-apply.ts?raw";
import navigateSrc from "./navigate.ts?raw";
import pushMessageSrc from "./handlers/push-message.ts?raw";
import notificationOpenSrc from "./notification-open.ts?raw";
import tabMaterializeSrc from "./tab-materialize.ts?raw";
import settingsHighlightSrc from "./settings-highlight.ts?raw";
import recipesSrc from "./recipes.ts?raw";
import docsSrc from "./docs.ts?raw";
import historySrc from "./history.ts?raw";
import settingsSrc from "./settings.ts?raw";
import filesSrc from "./files.ts?raw";
import appSrc from "./app.ts?raw";
import runViewSrc from "./run-view.ts?raw";

// Pinned literally: the trailing `\(` makes the guard read calls, not mentions in prose.
const TOGGLE_CALL = /\btoggle[A-Za-z]*View\s*\(/;

/** The navigation-owning modules, one row and one reason each. */
const POPULATION: readonly { readonly name: string; readonly src: string; readonly why: string }[] =
  [
    {
      name: "route-apply.ts",
      src: routeApplySrc,
      why: "the router: a toggle here destroys the tab its own URL names",
    },
    {
      name: "navigate.ts",
      src: navigateSrc,
      why: "every in-app door into a view, including the turn footer's Review changes",
    },
    {
      name: "handlers/push-message.ts",
      src: pushMessageSrc,
      why: "a notification click is an intent to open, arriving from off-screen",
    },
    {
      name: "notification-open.ts",
      src: notificationOpenSrc,
      why: "the page seam a notification's route is spent through",
    },
    {
      name: "tab-materialize.ts",
      src: tabMaterializeSrc,
      why: "the factory materializes a subject, so a toggle would destroy the tab it describes",
    },
    {
      name: "settings-highlight.ts",
      src: settingsHighlightSrc,
      why: "a link to a named setting, which used to dismiss the panel it pointed at",
    },
    {
      name: "recipes.ts",
      src: recipesSrc,
      why: "a link out of a modal to a named panel",
    },
    {
      name: "docs.ts",
      src: docsSrc,
      why: "a PAGE module owns its content and its activation hooks, never a door that can close its own tab",
    },
    {
      name: "run-view.ts",
      src: runViewSrc,
      why: "the one door every run opener goes through, a notification click among them",
    },
    {
      name: "history.ts",
      src: historySrc,
      why: "the same, and the other place the trap lived: a show* wrapper that toggled",
    },
  ];

describe("the source guard", () => {
  // app.ts is excluded: its toolbar toggles are the affordance the rule protects.
  it.each(POPULATION)("$name reaches no toggle*View call ($why)", ({ src }) => {
    expect.assertions(1);
    expect(src).not.toMatch(TOGGLE_CALL);
  });

  // The NEGATIVE CONTROL: without it the guard passes just as well when the
  // pattern has stopped matching anything at all.
  it.each([
    { name: "settings.ts", src: settingsSrc },
    { name: "files.ts", src: filesSrc },
    { name: "app.ts", src: appSrc },
  ])("$name still contains a toggle call, so the pattern matches", ({ src }) => {
    expect.assertions(1);
    expect(src).toMatch(TOGGLE_CALL);
  });
});

const mocks = vi.hoisted(() => ({
  requestPRFocus: vi.fn<(identity: string) => void>(),
}));

vi.mock("./router.js", () => ({ pushRoute: vi.fn(), replaceRoute: vi.fn() }));
// No-ops rather than absent: Browser Mode links ESM for real.
vi.mock("./deep-link.js", () => ({
  admitLocation: vi.fn(() => "opens"),
  settleDeepLinkedChat: vi.fn(),
}));
vi.mock("./chat.js", () => ({ switchSession: vi.fn() }));
vi.mock("./editor-openers.js", () => ({ openFile: vi.fn() }));
vi.mock("./files.js", () => ({ pointFilesTab: vi.fn() }));
vi.mock("./settings-tabs.js", () => ({ refreshSettingsPanel: vi.fn() }));
vi.mock("./settings-highlight.js", () => ({ flushURLHighlight: vi.fn() }));
vi.mock("./git.js", () => ({ loadGitRepos: vi.fn(), refreshGitView: vi.fn() }));
// The PRs tab is reached through a dynamic import, so mocking it is what makes the
// call OBSERVABLE without pulling the git view into this fixture.
vi.mock("./git-prs-tab.js", () => ({ requestPRFocus: mocks.requestPRFocus }));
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
vi.mock("./tabs-drag.js", () => ({
  attachDrag: vi.fn(),
  setReorderCallback: vi.fn(),
  setMoveCallback: vi.fn(),
  setCloseCallback: vi.fn(),
  setReprojectCallback: vi.fn(),
  dragOwnsStrip: vi.fn(() => false),
  exceedsSlop: vi.fn(() => false),
  pointerDragActivation: vi.fn(() => ({ holdMs: 150, slopPx: 8 })),
}));
vi.mock("./store.js", () =>
  import("./__test-helpers__/store-mock.js").then((m) => ({ ...m.storeMock })),
);
vi.mock("./run-store.js", () => ({ runLabelOf: vi.fn(() => "") }));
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
vi.mock("./chat-export.js", () => ({ downloadChatExport: vi.fn() }));
vi.mock("./toast.js", () => import("./__test-helpers__/toast-mock.js").then((m) => m.toastMock()));
vi.mock("./transport.js", () =>
  import("./__test-helpers__/tabs-server.js").then((m) => m.tabTransportMock()),
);
vi.mock("./api-client.js", async (importOriginal) => ({
  ...(await importOriginal<typeof ApiClient>()),
  apiBlobOrError: vi.fn(),
  apiGetTyped: (await import("./__test-helpers__/tabs-server.js")).tabListRead(),
  apiGet: vi.fn(() => Promise.resolve(null)),
}));

import { openGitView, openTab, tabIdFor, getActiveTabRoute, _resetForTest } from "./tabs.js";
import { applyRoute } from "./route-apply.js";
import { parseRoute } from "./route-path.js";
import { openFile } from "./editor-openers.js";
import {
  registerNotificationOpener,
  _resetNotificationOpenerForTest,
} from "./notification-open.js";
import { routePushMessage } from "./handlers/push-message.js";
import { registerTabOpeners, _resetTabOpenersForTest } from "./tab-materialize.js";
import { ingestTabsChanged, listTabs, _resetTabsSyncForTest } from "./tabs-sync.js";
import { resetActionFramework } from "./actions/__test-helpers__/action-test-setup.js";
import { bindTabsSync, tabServer } from "./__test-helpers__/tabs-server.js";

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
    // Required by TabOpeners; inert here.
    spec: { show: vi.fn(), refresh: vi.fn() },
  });
  resetActionFramework();
  _resetForTest();
  document.body.innerHTML = '<div id="tab-list"></div>';
});

afterEach(() => {
  _resetTabsSyncForTest();
});

describe("an open intent is idempotent", () => {
  it("leaves the git tab open and on prs after two openGitView calls", async () => {
    expect.assertions(3);
    await openGitView("prs");
    expect(tabIdFor("git")).not.toBe("");

    await openGitView("prs");
    expect(tabIdFor("git")).not.toBe("");
    expect(getActiveTabRoute()).toEqual({ kind: "git", tab: "prs" });
  });
});

// The server's ServeMux answers `/file//workspace/a.md` with a 307 to
// `/file/workspace/a.md`, so a reload or a new browser tab parses the path
// without its leading slash.
describe("a file deep link that lost its leading slash", () => {
  beforeEach(() => {
    vi.mocked(openFile).mockClear();
  });

  it("opens the tab already open under the absolute path", async () => {
    expect.assertions(1);
    await openTab({ kind: "editor", ref: "/workspace/a.md" });
    await applyRoute(parseRoute("/file/workspace/a.md", "#L3"));
    expect(vi.mocked(openFile).mock.calls).toEqual([["/workspace/a.md", 3]]);
  });

  it("opens the tab already open under the slash-less path", async () => {
    expect.assertions(1);
    await openTab({ kind: "editor", ref: "workspace/.kiro/steering/a.md" });
    await applyRoute(parseRoute("/file/workspace/.kiro/steering/a.md", ""));
    expect(vi.mocked(openFile).mock.calls).toEqual([["workspace/.kiro/steering/a.md", undefined]]);
  });

  it("opens a file no tab holds under its absolute path", async () => {
    expect.assertions(1);
    await applyRoute(parseRoute("/file/workspace/a.md", ""));
    expect(vi.mocked(openFile).mock.calls).toEqual([["/workspace/a.md", undefined]]);
  });
});

/** The open is a round trip (`tabs_changed` paints) plus a dynamic import, so every assertion polls. */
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

describe("a PR notification's destination", () => {
  const identity = "github:github.com:cplieger/marotte#42";

  function click(): void {
    routePushMessage({
      type: "push",
      reason: "clicked",
      chatId: "",
      subject: `pr:${identity}`,
      title: "Marotte",
      body: "",
    });
  }

  /** What each click's route-apply started, awaited after the case. */
  const opened: unknown[] = [];

  beforeEach(() => {
    mocks.requestPRFocus.mockClear();
    _resetNotificationOpenerForTest();
    // The REAL route-apply, through the real page seam: what a notification click
    // spends is a Route, and the two halves must agree about what that means.
    registerNotificationOpener((route) => {
      opened.push(applyRoute(route));
    });
  });

  afterEach(async () => {
    await Promise.all(opened.splice(0));
    _resetNotificationOpenerForTest();
  });

  it("opens the git tab on prs and focuses the pull request, on every click", async () => {
    expect.assertions(7);
    click();
    // Polled on the focus request: it is the branch's last step.
    await settled(() => mocks.requestPRFocus.mock.calls.length === 1, "the first focus request");
    expect(mocks.requestPRFocus).toHaveBeenCalledWith(identity);
    expect(tabIdFor("git")).not.toBe("");
    expect(getActiveTabRoute()).toEqual({ kind: "git", tab: "prs" });

    // The second click is the point: an intent to open is idempotent.
    click();
    await settled(() => mocks.requestPRFocus.mock.calls.length === 2, "the second focus request");
    expect(tabIdFor("git")).not.toBe("");
    expect(getActiveTabRoute()).toEqual({ kind: "git", tab: "prs" });
  });
});
