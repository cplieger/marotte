import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { signal } from "@cplieger/reactive";
import type { PreviewHint, PreviewStamp } from "./wire/types.gen.js";
import type { GrantOutcome } from "./actions/preview.js";
import type * as Tabs from "./tabs.js";
import type * as PreviewActions from "./actions/preview.js";
import type * as Navigate from "./navigate.js";
import indexHtml from "../static/index.html?raw";

const kind = signal<string | null>("web");

vi.mock("./tabs.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Tabs>()),
  ...(await import("./__test-helpers__/tabs-mock.js")).tabsMock(),
  getActiveTabKind: () => kind.value,
}));

vi.mock("./navigate.js", async (importOriginal) => ({
  ...(await importOriginal<typeof Navigate>()),
  openAtLine: vi.fn(),
}));

const grants = vi.hoisted(() => ({
  hint: undefined as PreviewHint | undefined,
  refuse: null as string | null,
  epoch: "e1",
  stamp: "s1",
  n: 0,
  hold: false,
  held: [] as (() => void)[],
}));
const stamps = vi.hoisted(() => ({ next: null as PreviewStamp | null, calls: 0 }));

vi.mock("./actions/preview.js", async (importOriginal) => ({
  ...(await importOriginal<typeof PreviewActions>()),
  grantPreview: {
    dispatch: vi.fn((path: string): Promise<GrantOutcome> => {
      if (grants.refuse !== null) {
        return Promise.resolve({ kind: "refused", message: grants.refuse });
      }
      grants.n++;
      const name = path.slice(path.lastIndexOf("/") + 1);
      const out: GrantOutcome = {
        kind: "granted",
        grant: {
          url: `/preview/tok${String(grants.n)}/${encodeURIComponent(name)}`,
          tab_url: `/preview/tab/tok${String(grants.n)}/${encodeURIComponent(name)}`,
          base: `/preview/tok${String(grants.n)}/`,
          expires_at: "2026-10-03T12:00:00Z",
          epoch: grants.epoch,
          stamp: grants.stamp,
          ...(grants.hint === undefined ? {} : { hint: grants.hint }),
        },
      };
      if (!grants.hold) {
        return Promise.resolve(out);
      }
      return new Promise<GrantOutcome>((resolve) => {
        grants.held.push(() => {
          resolve(out);
        });
      });
    }),
  },
  previewStamp: {
    // A dispatch handle: pollAction awaits the answer, then reads its outcome.
    dispatch: vi.fn(() => {
      stamps.calls++;
      const handle = Promise.resolve(stamps.next);
      return Object.assign(handle, {
        outcome: handle.then((value) => ({ status: "success", value })),
      });
    }),
  },
}));

import { grantPreview } from "./actions/preview.js";
import { openAtLine } from "./navigate.js";
import { _resetForTest, releaseWebTab, showWebTab } from "./web-view.js";
import { LS_WEB_VIEWPORT_KEY, clearDeviceKeys } from "./ls-keys.js";
import { PHONE_LAYOUT_QUERY } from "./screen-shape.js";

const grantCalls = (): number => vi.mocked(grantPreview.dispatch).mock.calls.length;

function mountView(): void {
  document.body.insertAdjacentHTML(
    "beforeend",
    `<nav id="sidebar"></nav>
    <div id="shell-panel" class="shell-panel"></div>
    <div id="web-view" data-tab-view>
      <div id="web-stage" class="web-stage" style="width: 720px; height: 500px"></div>
      <div class="editor-toolbar bottom-bar"><div class="view-toolbar-inner">
        <span id="web-path" class="web-path"></span>
        <div class="web-actions">
          <div id="web-viewport" class="seg-bar web-viewport" role="radiogroup" aria-label="Preview width"></div>
          <button type="button" id="web-scale-btn" class="icon-btn web-scale-btn" aria-pressed="true" aria-label="Scale to fit"><span class="web-scale-readout">100%</span></button>
          <button type="button" id="web-reload-btn" class="icon-btn" aria-label="Reload preview"></button>
          <a id="web-open-btn" class="icon-btn" role="link" aria-disabled="true" aria-label="Open in browser"></a>
          <button type="button" id="web-edit-btn" class="icon-btn" aria-label="Edit"></button>
        </div>
      </div></div>
    </div>`,
  );
}

const stage = (): HTMLElement => document.getElementById("web-stage")!;
const frames = (): HTMLIFrameElement[] => [...stage().querySelectorAll("iframe")];
const wrappers = (): HTMLElement[] => [...stage().querySelectorAll<HTMLElement>(".web-frame")];
const radios = (): HTMLElement[] => [
  ...document.querySelectorAll<HTMLElement>('#web-viewport [role="radio"]'),
];
const checked = (): string | undefined =>
  radios().find((r) => r.getAttribute("aria-checked") === "true")?.dataset["mode"];
const scaleBtn = (): HTMLButtonElement =>
  document.getElementById("web-scale-btn") as HTMLButtonElement;

async function flush(): Promise<void> {
  await vi.advanceTimersByTimeAsync(20);
}
async function poll(stamp: PreviewStamp | null): Promise<void> {
  stamps.next = stamp;
  await vi.advanceTimersByTimeAsync(1000);
}
const st = (stamp: string, epoch = "e1"): PreviewStamp => ({
  stamp,
  epoch,
  entries: 1,
  truncated: false,
});

let pageHidden = false;
function setPageHidden(hidden: boolean): void {
  pageHidden = hidden;
  document.dispatchEvent(new Event("visibilitychange"));
}
const shellClasses = (): DOMTokenList => document.getElementById("shell-panel")!.classList;
const drawerClasses = (): DOMTokenList => document.getElementById("sidebar")!.classList;
function stubPhoneLayout(on: boolean): void {
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: on && query === PHONE_LAYOUT_QUERY,
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }));
}

beforeAll(() => {
  mountView();
  Object.defineProperty(document, "visibilityState", {
    configurable: true,
    get: () => (pageHidden ? "hidden" : "visible"),
  });
});

beforeEach(() => {
  vi.useFakeTimers();
  grants.hint = undefined;
  grants.refuse = null;
  grants.epoch = "e1";
  grants.stamp = "s1";
  grants.n = 0;
  grants.hold = false;
  grants.held = [];
  stamps.next = null;
  stamps.calls = 0;
  kind.value = "web";
  pageHidden = false;
  shellClasses().remove("shell-fullscreen", "shell-fullscreen-leaving");
  drawerClasses().remove("open");
  localStorage.removeItem(LS_WEB_VIEWPORT_KEY);
  vi.mocked(grantPreview.dispatch).mockClear();
});

afterEach(() => {
  _resetForTest();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("mounting", () => {
  it("mounts one sandboxed iframe whose src is the grant URL verbatim", async () => {
    showWebTab("/workspace/demo/my page.html");
    await flush();
    const [frame, ...rest] = frames();
    expect(rest).toHaveLength(0);
    expect(frame?.getAttribute("sandbox")).toBe(
      "allow-scripts allow-forms allow-modals allow-popups allow-popups-to-escape-sandbox",
    );
    expect(frame?.title).toBe("Preview of my page.html");
    expect(frame?.getAttribute("src")).toBe("/preview/tok1/my%20page.html");
  });

  it("does not reload a mounted frame on a second show", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    const first = frames()[0];
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(frames()[0]).toBe(first);
    expect(grantCalls()).toBe(1);
  });

  it("unloads the other preview at once and loads it fresh on return", async () => {
    showWebTab("/workspace/a/index.html");
    await flush();
    const a = wrappers()[0]!;
    showWebTab("/workspace/b/index.html");
    await flush();
    expect(a.hidden).toBe(true);
    expect(a.parentElement).toBe(stage());
    expect(a.querySelector("iframe")).toBeNull();
    expect(frames()).toHaveLength(1);
    expect(wrappers()[1]?.hidden).toBe(false);
    showWebTab("/workspace/a/index.html");
    await flush();
    expect(grantCalls()).toBe(3);
    expect(a.querySelector("iframe")?.getAttribute("src")).toBe("/preview/tok3/index.html");
    expect(wrappers()[1]?.querySelector("iframe")).toBeNull();
  });

  it("unloads the preview on leaving the web view and loads it fresh on return", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    kind.value = "chat";
    await flush();
    expect(frames()).toHaveLength(0);
    kind.value = "web";
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(grantCalls()).toBe(2);
    expect(frames()[0]?.getAttribute("src")).toBe("/preview/tok2/index.html");
  });

  it("mounts nothing when shown after the user left the web view", async () => {
    kind.value = "chat";
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(frames()).toHaveLength(0);
    expect(grantCalls()).toBe(0);
  });

  it("mounts nothing when the grant lands after leaving the web view", async () => {
    grants.hold = true;
    showWebTab("/workspace/demo/index.html");
    await flush();
    kind.value = "chat";
    await flush();
    expect(grants.held).toHaveLength(1);
    grants.held.shift()?.();
    await flush();
    expect(frames()).toHaveLength(0);
    grants.hold = false;
    kind.value = "web";
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(frames()[0]?.getAttribute("src")).toBe("/preview/tok2/index.html");
  });

  it("mounts nothing when a Retry's grant lands after leaving the web view", async () => {
    grants.refuse = "the page could not be read";
    showWebTab("/workspace/demo/index.html");
    await flush();
    grants.refuse = null;
    grants.hold = true;
    stage().querySelector("button")!.click();
    await flush();
    kind.value = "chat";
    await flush();
    expect(grants.held).toHaveLength(1);
    grants.held.shift()?.();
    await flush();
    expect(frames()).toHaveLength(0);
  });

  it("starts no grant from a Reload clicked after leaving the web view", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    kind.value = "chat";
    await flush();
    document.getElementById("web-reload-btn")!.click();
    await flush();
    expect(grantCalls()).toBe(1);
    expect(frames()).toHaveLength(0);
    expect(wrappers()[0]?.hidden).toBe(true);
    const open = document.getElementById("web-open-btn")!;
    expect(open.hasAttribute("href")).toBe(false);
    expect(open.getAttribute("aria-disabled")).toBe("true");
  });

  it("keeps only the shown preview's frame mounted", async () => {
    for (const name of ["a", "b", "c", "d", "e"]) {
      showWebTab(`/workspace/${name}/index.html`);
      await flush();
    }
    const fifth = wrappers()[4];
    expect(fifth).toBeDefined();
    expect(frames()).toHaveLength(1);
    expect(fifth!.querySelector("iframe")).toBe(frames()[0]);
  });

  it("removes the wrapper and stops polling on release", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    releaseWebTab("/workspace/demo/index.html");
    const calls = stamps.calls;
    await poll(st("x"));
    expect(wrappers()).toHaveLength(0);
    expect(stamps.calls).toBe(calls);
  });

  it("shows the server's refusal with a Retry that mints a fresh grant", async () => {
    grants.refuse = "Put the page in its own folder";
    showWebTab("/workspace/root.html");
    await flush();
    expect(stage().textContent).toContain("Put the page in its own folder");
    expect(frames()).toHaveLength(0);
    grants.refuse = null;
    stage().querySelector("button")!.click();
    await flush();
    expect(frames()).toHaveLength(1);
  });

  it("reloads by replacing the iframe element with a fresh grant", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    const before = frames()[0]!;
    const wrapper = before.parentElement;
    document.getElementById("web-reload-btn")!.click();
    await flush();
    const after = frames()[0]!;
    expect(after).not.toBe(before);
    expect(after.parentElement).toBe(wrapper);
    expect(after.getAttribute("src")).toBe("/preview/tok2/index.html");
  });
});

describe("out of the reader's sight", () => {
  const path = "/workspace/demo/index.html";
  const src = (): string | null | undefined => frames()[0]?.getAttribute("src");

  it("unloads the preview while the page is hidden and loads it fresh when shown", async () => {
    showWebTab(path);
    await flush();
    setPageHidden(true);
    await flush();
    expect(frames()).toHaveLength(0);
    const calls = stamps.calls;
    await poll(st("s2"));
    expect(stamps.calls).toBe(calls);
    setPageHidden(false);
    await flush();
    expect(src()).toBe("/preview/tok2/index.html");
    expect(document.getElementById("web-open-btn")!.getAttribute("href")).toBe(
      "/preview/tab/tok2/index.html",
    );
  });

  it("mounts nothing from a grant landing after the page is hidden", async () => {
    grants.hold = true;
    showWebTab(path);
    await flush();
    setPageHidden(true);
    await flush();
    expect(grants.held).toHaveLength(1);
    grants.held.shift()?.();
    await flush();
    expect(frames()).toHaveLength(0);
  });

  it("opens no preview while the page is hidden, and opens it once shown", async () => {
    setPageHidden(true);
    showWebTab(path);
    await flush();
    expect(grantCalls()).toBe(0);
    setPageHidden(false);
    await flush();
    expect(src()).toBe("/preview/tok1/index.html");
  });

  it("unloads on pagehide and loads fresh on pageshow", async () => {
    showWebTab(path);
    await flush();
    window.dispatchEvent(new PageTransitionEvent("pagehide", { persisted: true }));
    await flush();
    expect(frames()).toHaveLength(0);
    window.dispatchEvent(new PageTransitionEvent("pageshow", { persisted: true }));
    await flush();
    expect(src()).toBe("/preview/tok2/index.html");
  });

  it("unloads under a full-screen Shell and loads fresh as it leaves", async () => {
    showWebTab(path);
    await flush();
    shellClasses().add("shell-fullscreen");
    await flush();
    expect(frames()).toHaveLength(0);
    shellClasses().add("shell-fullscreen-leaving");
    await flush();
    expect(src()).toBe("/preview/tok2/index.html");
  });

  it("keeps the preview running beside a docked Shell", async () => {
    showWebTab(path);
    await flush();
    shellClasses().remove("shell-closed");
    await flush();
    expect(src()).toBe("/preview/tok1/index.html");
    expect(grantCalls()).toBe(1);
  });

  it("unloads under the open phone drawer and loads fresh when it closes", async () => {
    showWebTab(path);
    await flush();
    stubPhoneLayout(true);
    drawerClasses().add("open");
    await flush();
    expect(frames()).toHaveLength(0);
    drawerClasses().remove("open");
    await flush();
    expect(src()).toBe("/preview/tok2/index.html");
  });

  it("keeps the preview running when the sidebar is open outside the phone layout", async () => {
    showWebTab(path);
    await flush();
    stubPhoneLayout(false);
    drawerClasses().add("open");
    await flush();
    expect(src()).toBe("/preview/tok1/index.html");
    expect(grantCalls()).toBe(1);
  });
});

describe("Edit", () => {
  const edit = (): HTMLButtonElement =>
    document.getElementById("web-edit-btn") as HTMLButtonElement;

  it("opens the shown page's source in the editor", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    showWebTab("/workspace/other/index.html");
    await flush();
    edit().click();
    expect(openAtLine).toHaveBeenCalledTimes(1);
    expect(openAtLine).toHaveBeenCalledWith("/workspace/other/index.html");
  });

  it("opens the source while the preview shows a refusal", async () => {
    grants.refuse = "Put the page in its own folder";
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(stage().textContent).toContain("Put the page in its own folder");
    edit().click();
    expect(openAtLine).toHaveBeenCalledWith("/workspace/demo/index.html");
  });

  it("draws its glyph from the icon registry", () => {
    showWebTab("/workspace/demo/index.html");
    expect(edit().querySelector("svg")).not.toBeNull();
  });
});

describe("Open in browser", () => {
  const open = (): HTMLAnchorElement =>
    document.getElementById("web-open-btn") as HTMLAnchorElement;

  it("links the shown page's tab URL in a new top-level tab with no opener and no referrer", async () => {
    showWebTab("/workspace/demo/my page.html");
    await flush();
    expect(open().getAttribute("href")).toBe("/preview/tab/tok1/my%20page.html");
    expect(open().target).toBe("_blank");
    expect(open().rel).toBe("noopener noreferrer");
    expect(open().hasAttribute("aria-disabled")).toBe(false);
  });

  it("ships as a disabled link that names no target", () => {
    const shipped = new DOMParser()
      .parseFromString(indexHtml, "text/html")
      .getElementById("web-open-btn")!;
    expect(shipped.getAttribute("role")).toBe("link");
    expect(shipped.getAttribute("aria-disabled")).toBe("true");
    for (const attr of ["href", "target", "rel"]) {
      expect(shipped.hasAttribute(attr)).toBe(false);
    }
  });

  it("links nothing until the grant lands", async () => {
    grants.hold = true;
    showWebTab("/workspace/demo/index.html");
    await flush();
    for (const attr of ["href", "target", "rel"]) {
      expect(open().hasAttribute(attr)).toBe(false);
    }
    expect(open().getAttribute("aria-disabled")).toBe("true");
    grants.held.shift()?.();
    await flush();
    expect(open().getAttribute("href")).toBe("/preview/tab/tok1/index.html");
    expect(open().target).toBe("_blank");
    expect(open().rel).toBe("noopener noreferrer");
    expect(open().hasAttribute("aria-disabled")).toBe(false);
  });

  it("links nothing while the preview shows a refusal", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    grants.refuse = "the page could not be read";
    document.getElementById("web-reload-btn")!.click();
    await flush();
    for (const attr of ["href", "target", "rel"]) {
      expect(open().hasAttribute(attr)).toBe(false);
    }
    expect(open().getAttribute("aria-disabled")).toBe("true");
  });

  it("follows a reload's fresh grant and the tab on screen", async () => {
    showWebTab("/workspace/a/index.html");
    await flush();
    document.getElementById("web-reload-btn")!.click();
    await flush();
    expect(open().getAttribute("href")).toBe("/preview/tab/tok2/index.html");
    showWebTab("/workspace/b/index.html");
    await flush();
    expect(open().getAttribute("href")).toBe("/preview/tab/tok3/index.html");
    showWebTab("/workspace/a/index.html");
    expect(open().hasAttribute("href")).toBe(false);
    expect(open().getAttribute("aria-disabled")).toBe("true");
    await flush();
    expect(open().getAttribute("href")).toBe("/preview/tab/tok4/index.html");
  });

  it("keeps a hidden tab's late grant off the shown tab's link", async () => {
    grants.hold = true;
    showWebTab("/workspace/a/index.html");
    await flush();
    grants.hold = false;
    showWebTab("/workspace/b/index.html");
    await flush();
    grants.held.shift()?.();
    await flush();
    expect(open().getAttribute("href")).toBe("/preview/tab/tok2/index.html");
  });

  it("draws its glyph from the icon registry", () => {
    showWebTab("/workspace/demo/index.html");
    expect(open().querySelector("svg")).not.toBeNull();
  });
});

describe("toolbar", () => {
  it("scales a too-wide width and offers 100% instead", async () => {
    grants.hint = { preset: "desktop", source: "meta" };
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(scaleBtn().disabled).toBe(false);
    expect(scaleBtn().getAttribute("aria-pressed")).toBe("true");
    expect(scaleBtn().textContent).toBe("50%");
    scaleBtn().click();
    expect(scaleBtn().getAttribute("aria-pressed")).toBe("false");
    expect(scaleBtn().textContent).toBe("100%");
    expect(stage().hasAttribute("data-overflow")).toBe(true);
  });

  it("disables the scale toggle when the width fits", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(checked()).toBe("fill");
    expect(scaleBtn().disabled).toBe(true);
    expect(scaleBtn().textContent).toBe("100%");
  });

  it("moves the pick with the arrow keys and stores it on this device", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    const fill = radios()[0]!;
    fill.focus();
    fill.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    expect(checked()).toBe("phone");
    expect(
      radios()
        .filter((r) => r.classList.contains("active"))
        .map((r) => r.dataset["mode"]),
    ).toEqual(["phone"]);
    expect(
      radios()
        .filter((r) => r.tabIndex === 0)
        .map((r) => r.dataset["mode"]),
    ).toEqual(["phone"]);
    expect(JSON.parse(localStorage.getItem(LS_WEB_VIEWPORT_KEY)!)).toEqual({
      "/workspace/demo/index.html": { mode: "phone", fit: true },
    });
  });

  it("forgets every pick when this device's state is reset", async () => {
    const pickPhone = (): void => {
      const fill = radios()[0]!;
      fill.focus();
      fill.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowRight", bubbles: true }));
    };
    showWebTab("/workspace/a/index.html");
    await flush();
    pickPhone();
    expect(checked()).toBe("phone");
    clearDeviceKeys();
    releaseWebTab("/workspace/a/index.html");
    showWebTab("/workspace/a/index.html");
    await flush();
    expect(checked()).toBe("fill");
    showWebTab("/workspace/b/index.html");
    await flush();
    pickPhone();
    expect(JSON.parse(localStorage.getItem(LS_WEB_VIEWPORT_KEY)!)).toEqual({
      "/workspace/b/index.html": { mode: "phone", fit: true },
    });
  });

  it("forces fill on a phone-shaped screen", async () => {
    grants.hint = { preset: "desktop", source: "meta" };
    vi.stubGlobal("matchMedia", () => ({ matches: true }));
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(checked()).toBe("fill");
  });

  // Blink restyles the document on any `tabindex` write to the focused element, same value or not
  // (Element::AttributeChanged, core/dom/element.cc).
  it("rewrites no radio whose pick held across a reload", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    radios()[0]!.focus();
    const names: (string | null)[] = [];
    const seen = new MutationObserver((records) => {
      names.push(...records.map((r) => r.attributeName));
    });
    seen.observe(document.getElementById("web-viewport")!, { subtree: true, attributes: true });
    document.getElementById("web-reload-btn")!.click();
    await flush();
    names.push(...seen.takeRecords().map((r) => r.attributeName));
    seen.disconnect();
    expect(frames()[0]?.getAttribute("src"), "the reload ran").toBe("/preview/tok2/index.html");
    expect(names).toEqual([]);
    expect(checked()).toBe("fill");
  });
});

describe("live reload", () => {
  async function loaded(): Promise<void> {
    showWebTab("/workspace/demo/index.html");
    await flush();
    await poll(st("s1"));
  }

  it("reloads after a changed stamp reads the same twice", async () => {
    await loaded();
    expect(grantCalls()).toBe(1);
    await poll(st("s2"));
    expect(grantCalls()).toBe(1);
    await poll(st("s2"));
    expect(grantCalls()).toBe(2);
  });

  it("does not reload on a flapping stamp", async () => {
    await loaded();
    await poll(st("s2"));
    await poll(st("s1"));
    await poll(st("s2"));
    expect(grantCalls()).toBe(1);
  });

  it("keeps a pending change across a failed poll", async () => {
    await loaded();
    await poll(st("s2"));
    await poll(null);
    expect(grantCalls()).toBe(1);
    await poll(st("s2"));
    expect(grantCalls()).toBe(2);
  });

  it("reloads at once when the server's epoch changes", async () => {
    await loaded();
    await poll(st("s1", "e2"));
    expect(grantCalls()).toBe(2);
  });

  it("takes a manual reload's document as the new baseline", async () => {
    await loaded();
    await poll(st("s2"));
    grants.stamp = "s2";
    document.getElementById("web-reload-btn")!.click();
    await flush();
    expect(grantCalls()).toBe(2);
    await poll(st("s2"));
    await poll(st("s2"));
    expect(grantCalls()).toBe(2);
  });

  it("takes a reload before any changed poll as the new baseline", async () => {
    await loaded();
    stamps.next = st("s2");
    grants.stamp = "s2";
    document.getElementById("web-reload-btn")!.click();
    await flush();
    await poll(st("s2"));
    await poll(st("s2"));
    expect(grantCalls()).toBe(2);
  });

  it("loads the folder's current document on return after it changed while hidden", async () => {
    showWebTab("/workspace/demo/index.html");
    await flush();
    kind.value = "chat";
    await flush();
    stamps.next = st("s2");
    grants.stamp = "s2";
    kind.value = "web";
    showWebTab("/workspace/demo/index.html");
    await flush();
    expect(grantCalls()).toBe(2);
    expect(frames()[0]?.getAttribute("src")).toBe("/preview/tok2/index.html");
    await poll(st("s2"));
    await poll(st("s2"));
    expect(grantCalls()).toBe(2);
  });

  it("reloads a change landing after a manual reload and before any poll", async () => {
    await loaded();
    document.getElementById("web-reload-btn")!.click();
    await flush();
    expect(grantCalls()).toBe(2);
    await poll(st("s2"));
    await poll(st("s2"));
    expect(grantCalls()).toBe(3);
  });

  it("lets a later grant's hint govern when an earlier grant lands after it", async () => {
    grants.hint = { preset: "phone", source: "meta" };
    grants.hold = true;
    showWebTab("/workspace/demo/index.html");
    await flush();
    grants.hint = { preset: "desktop", source: "meta" };
    grants.hold = false;
    document.getElementById("web-reload-btn")!.click();
    await flush();
    grants.held.shift()?.();
    await flush();
    expect(grantCalls()).toBe(2);
    expect(checked()).toBe("desktop");
    expect(wrappers()[0]?.style.getPropertyValue("--web-frame-w")).toBe("1440px");
    expect(frames()).toHaveLength(1);
    expect(frames()[0]?.getAttribute("src")).toBe("/preview/tok2/index.html");
  });

  it("ignores stamps while the web view is not active, and polls again on return", async () => {
    await loaded();
    kind.value = "chat";
    await poll(st("s2"));
    await poll(st("s2"));
    expect(grantCalls()).toBe(1);
    const calls = stamps.calls;
    kind.value = "web";
    showWebTab("/workspace/demo/index.html");
    await vi.advanceTimersByTimeAsync(0);
    expect(stamps.calls).toBe(calls + 1);
  });

  it("re-reads the hint on every load, so the mode follows the page", async () => {
    grants.hint = { preset: "phone", source: "meta" };
    await loaded();
    expect(checked()).toBe("phone");
    expect(wrappers()[0]?.style.getPropertyValue("--web-frame-w")).toBe("390px");

    grants.hint = { preset: "desktop", source: "meta" };
    await poll(st("s2"));
    await poll(st("s2"));
    expect(checked()).toBe("desktop");
    expect(wrappers()[0]?.style.getPropertyValue("--web-frame-w")).toBe("1440px");
    expect(wrappers()[0]?.style.getPropertyValue("--web-scale")).toBe("0.5");

    grants.hint = { width: 1024, source: "meta" };
    document.getElementById("web-reload-btn")!.click();
    await flush();
    expect(radios().map((r) => r.getAttribute("aria-label"))).toContain("Page width (1024 px)");
    expect(checked()).toBe("page");

    grants.hint = undefined;
    document.getElementById("web-reload-btn")!.click();
    await flush();
    expect(radios().map((r) => r.dataset["mode"])).toEqual(["fill", "phone", "tablet", "desktop"]);
    expect(checked()).toBe("fill");
  });

  it("keeps a stored pick however the hint changes", async () => {
    localStorage.setItem(
      LS_WEB_VIEWPORT_KEY,
      JSON.stringify({ "/workspace/demo/index.html": { mode: "tablet", fit: true } }),
    );
    grants.hint = { preset: "phone", source: "meta" };
    await loaded();
    expect(checked()).toBe("tablet");
    grants.hint = { width: 1024, source: "meta" };
    document.getElementById("web-reload-btn")!.click();
    await flush();
    expect(checked()).toBe("tablet");
  });
});
