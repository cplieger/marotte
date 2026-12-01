// The git view's activation and fetch halves: the dispatcher supplies the fetch, so the panel must not fetch on
// activation too.
import { describe, it, expect, vi, beforeEach } from "vitest";

import type * as ModGit from "./git.js";

let bootSeq = 0;

const H = vi.hoisted(() => ({
  refreshChanges: vi.fn(),
  openSettingsView: vi.fn(),
  refreshPRsDispatch: vi.fn(),
  changesClose: vi.fn(),
  prsClose: vi.fn(),
  /** `getGitTab` is the only reader that matters here; null is no git row. */
  tab: { current: "changes" as string | null },
  /** What `getActiveTabRoute` answers: the switch gate fetches only while Git is on screen. */
  activeKind: { current: "git" as string },
  /** The subscriber `initGitTabs` would notify. Captured so a case can fire it. */
  listener: { fn: null as ((tab: string) => void) | null },
}));

const find = { open: vi.fn(), toggle: vi.fn(), focused: vi.fn(() => false), kind: vi.fn(() => "") };

vi.mock("./git-tabs.js", () => ({
  initGitTabs: vi.fn(),
  onGitTabChange: (fn: (tab: string) => void) => {
    H.listener.fn = fn;
    // `subscribe` fires immediately on attach, the fire the `painted` gate refuses: a DOM sync, not a switch.
    if (H.tab.current !== null) {
      fn(H.tab.current);
    }
    return () => undefined;
  },
  getGitTab: () => H.tab.current,
  readGitTab: () => H.tab.current,
}));
vi.mock("./git-changes-tab.js", () => ({
  initChangesTab: vi.fn(),
  refreshChanges: H.refreshChanges,
  changesFind: { ...find, close: H.changesClose },
}));
vi.mock("./git-prs-tab.js", () => ({
  initPRsTab: vi.fn(),
  prsFind: { ...find, close: H.prsClose },
}));
vi.mock("./actions/git-prs.js", () => ({
  refreshPRs: { dispatch: H.refreshPRsDispatch },
}));
vi.mock("./git-badge.js", () => ({ initGitBadge: vi.fn(), refreshGitBadge: vi.fn() }));
vi.mock("./git-status-store.js", () => ({ refreshGitStatus: vi.fn() }));
vi.mock("./find-registry.js", () => ({ registerFind: vi.fn() }));
vi.mock("./tabs.js", async () => ({
  ...(await import("./__test-helpers__/tabs-mock.js")).tabsMock(),
  getActiveTabRoute: () => ({ kind: H.activeKind.current }),
  openSettingsView: H.openSettingsView,
}));

/** A fresh module per test: `initialized` and `painted` are module-level. */
async function load(): Promise<typeof ModGit> {
  bootSeq += 1;
  return (await import(/* @vite-ignore */ `./git.ts?boot=${String(bootSeq)}`)) as typeof ModGit;
}

function fetched(): number {
  return H.refreshChanges.mock.calls.length + H.refreshPRsDispatch.mock.calls.length;
}

beforeEach(() => {
  vi.clearAllMocks();
  H.tab.current = "changes";
  H.activeKind.current = "git";
  H.listener.fn = null;
});

describe("initGitPanel", () => {
  it("fires no fetch of its own and closes no find box on the first call", async () => {
    const { initGitPanel } = await load();

    initGitPanel();

    expect(fetched()).toBe(0);
    expect(H.changesClose).not.toHaveBeenCalled();
    expect(H.prsClose).not.toHaveBeenCalled();
  });

  it("fires none on a second call either", async () => {
    const { initGitPanel } = await load();
    initGitPanel();

    initGitPanel();

    expect(fetched()).toBe(0);
  });

  it("refetches on a real sub-tab switch, and closes both find boxes", async () => {
    const { initGitPanel } = await load();
    initGitPanel();

    H.listener.fn?.("prs");

    // Arriving reads what the poller holds; only the refresh button asks for a cycle.
    expect(H.refreshPRsDispatch).toHaveBeenCalledWith();
    expect(H.changesClose).toHaveBeenCalledTimes(1);
    expect(H.prsClose).toHaveBeenCalledTimes(1);
  });

  it("fetches nothing on a switch with Git in the background, and still closes both find boxes", async () => {
    const { initGitPanel } = await load();
    initGitPanel();
    H.activeKind.current = "chat";

    // A door aimed at a background git row: its activation's `refreshGitView` fetches.
    H.listener.fn?.("sources");

    expect(fetched()).toBe(0);
    expect(H.changesClose).toHaveBeenCalledTimes(1);
    expect(H.prsClose).toHaveBeenCalledTimes(1);
  });

  it("treats a git row's birth after a boot with none as the first paint, not a switch", async () => {
    H.tab.current = null;
    const { initGitPanel } = await load();
    initGitPanel();

    H.listener.fn?.("changes");

    expect(fetched()).toBe(0);
    expect(H.changesClose).not.toHaveBeenCalled();
  });
});

describe("refreshGitView", () => {
  it("dispatches the ACTIVE sub-tab's refresh and no other", async () => {
    H.tab.current = "prs";
    const { refreshGitView } = await load();

    refreshGitView();

    expect(H.refreshPRsDispatch).toHaveBeenCalledTimes(1);
    expect(H.refreshChanges).not.toHaveBeenCalled();
  });

  it("forces the Changes tab, whose local fetch is the only way to learn remote state", async () => {
    const { refreshGitView } = await load();

    refreshGitView();

    expect(H.refreshChanges).toHaveBeenCalledWith(true);
  });

  it("fetches nothing on Sources, whose one line links to Settings", async () => {
    H.tab.current = "sources";
    const { refreshGitView } = await load();

    refreshGitView();

    expect(fetched()).toBe(0);
  });

  it("fetches nothing with no git row", async () => {
    H.tab.current = null;
    const { refreshGitView } = await load();

    refreshGitView();

    expect(fetched()).toBe(0);
  });

  it("runs the one-shot init itself, so it does not depend on onShow having run", async () => {
    // Two dynamic imports of one specifier resolve in any order, so the refresh cannot assume the init landed first.
    const { refreshGitView } = await load();

    refreshGitView();

    expect(H.listener.fn).not.toBeNull();
    expect(H.refreshChanges).toHaveBeenCalledTimes(1);
  });
});

describe("the Sources tab's link", () => {
  function plantLink(): HTMLAnchorElement {
    document.body.innerHTML = `<p class="section-hint">Forge accounts and their repositories moved to <a id="git-sources-link" href="/settings/integrations">Settings → Integrations</a>.</p>`;
    return document.getElementById("git-sources-link") as HTMLAnchorElement;
  }

  function press(link: HTMLAnchorElement, init: MouseEventInit): MouseEvent {
    const ev = new MouseEvent("click", { bubbles: true, cancelable: true, ...init });
    link.dispatchEvent(ev);
    return ev;
  }

  it("opens Settings → Integrations in the app on a plain click", async () => {
    const link = plantLink();
    const { initGitPanel } = await load();
    initGitPanel();

    const ev = press(link, { button: 0 });

    expect(ev.defaultPrevented).toBe(true);
    expect(H.openSettingsView).toHaveBeenCalledExactlyOnceWith("integrations");
  });

  it.each([
    { name: "ctrl", init: { button: 0, ctrlKey: true } },
    { name: "meta", init: { button: 0, metaKey: true } },
    { name: "shift", init: { button: 0, shiftKey: true } },
    { name: "alt", init: { button: 0, altKey: true } },
    { name: "middle", init: { button: 1 } },
  ])("leaves a $name click to the browser", async ({ init }) => {
    const link = plantLink();
    // The browser would follow the href and leave the test page.
    const stop = (e: Event): void => {
      e.preventDefault();
    };
    const { initGitPanel } = await load();
    initGitPanel();
    let handled: boolean | null = null;
    document.addEventListener(
      "click",
      (e) => {
        handled = e.defaultPrevented;
        stop(e);
      },
      { once: true },
    );

    press(link, init);

    expect(handled).toBe(false);
    expect(H.openSettingsView).not.toHaveBeenCalled();
  });
});
