// The notice band and the toast stack in an engine with no anchor positioning: the sheet's `@supports (… anchor(…))`
// blocks stripped, `CSS.supports` answering no, and the edges `publishNoticeBand` measures doing the placing.

import { describe, it, expect, vi, afterEach } from "vitest";
import { page as browser } from "vitest/browser";
import appSrc from "./app.ts?raw";
import { publishNoticeBand } from "./notice-band-fallback.js";
import {
  bannersUp,
  frames,
  mountShell,
  onFilesRoute,
  rewriteSheet,
  toastOnBand,
  toastsUp,
  unmountShell,
} from "./__test-helpers__/phone-shell.js";

/** The shipped shell at `w`x`h` on touch in an engine with no anchor positioning. */
async function mountWithoutAnchors(w: number, h: number): Promise<void> {
  vi.spyOn(CSS, "supports").mockReturnValue(false);
  await mountShell(w, h, "coarse");
  await rewriteSheet(withoutAnchorSupports);
}

/** The chat view hidden or shown, as `showView` does on a route change. */
async function chatView(shown: boolean): Promise<void> {
  document.querySelector("#chat-view")!.classList.toggle("hidden", !shown);
  await frames();
}

/** `css` with every `@supports` block whose condition reads `anchor(` removed, braces matched. */
function withoutAnchorSupports(css: string): string {
  let out = css;
  for (let at = out.search(/@supports\s*\([^{]*anchor\(/); at !== -1;) {
    let depth = 0;
    let end = out.indexOf("{", at);
    for (; end < out.length; end++) {
      if (out[end] === "{") {
        depth++;
      } else if (out[end] === "}" && --depth === 0) {
        break;
      }
    }
    out = out.slice(0, at) + out.slice(end + 1);
    at = out.search(/@supports\s*\([^{]*anchor\(/);
  }
  return out;
}

let stop: (() => void) | undefined;

/** `publishNoticeBand`, its stop kept for teardown. */
function publish(): void {
  stop = publishNoticeBand();
}

/** The first toast `--sp-2` under the toolbar's rendered bottom edge. */
function toastUnderToolbar(stack: HTMLElement): void {
  const toolbar = document.querySelector(".chat-toolbar")!.getBoundingClientRect();
  expect(toolbar.height, "the toolbar wraps to two rows").toBeGreaterThan(
    parseFloat(getComputedStyle(document.documentElement).fontSize) * 3.25 + 1,
  );
  const top = stack.querySelector(".uip-toast")!.getBoundingClientRect().top;
  expect(top - toolbar.bottom, "the toast `--sp-2` under the toolbar").toBeCloseTo(8, 0);
}

afterEach(async () => {
  stop?.();
  stop = undefined;
  vi.restoreAllMocks();
  for (const prop of ["--chat-toolbar-bottom", "--notice-band-bottom"]) {
    document.documentElement.style.removeProperty(prop);
  }
  await unmountShell();
});

describe("the notice band without anchor positioning", () => {
  it("measures nothing where the engine anchors", async () => {
    await mountShell(390, 844, "fine");
    publish();
    expect(document.documentElement.style.getPropertyValue("--notice-band-bottom")).toBe("");
  });

  // 320px wraps the toolbar to two rows on touch (12-chat.css), the case the one-row fallback cannot place.
  it("puts the band under a wrapped toolbar and a toast under the band, as the banners come", async () => {
    await mountWithoutAnchors(320, 700);
    publish();
    await frames();
    const stack = await toastsUp(1);
    const toolbar = document.querySelector(".chat-toolbar")!.getBoundingClientRect();
    const band = document.querySelector("#banner-stack")!.getBoundingClientRect();
    expect(toolbar.height, "the toolbar wraps to two rows").toBeGreaterThan(
      parseFloat(getComputedStyle(document.documentElement).fontSize) * 3.25 + 1,
    );
    expect(band.top, "the band under the toolbar").toBeGreaterThanOrEqual(toolbar.bottom - 0.5);
    toastOnBand(stack, "no banner");
    await bannersUp(1);
    await frames();
    toastOnBand(stack, "one banner");
  });

  it("keeps a toast under a wrapped toolbar on a route that hides the chat view", async () => {
    await mountWithoutAnchors(320, 700);
    publish();
    await frames();
    await onFilesRoute();
    toastUnderToolbar(await toastsUp(1));
  });

  it("keeps a toast under a wrapped toolbar when the page booted on another route", async () => {
    await mountWithoutAnchors(320, 700);
    await onFilesRoute();
    publish();
    await frames();
    toastUnderToolbar(await toastsUp(1));
  });

  it("places the band once the chat view shows, when the page booted on another route", async () => {
    await mountWithoutAnchors(390, 844);
    await chatView(false);
    publish();
    await frames();
    await chatView(true);
    const stack = await toastsUp(1);
    await bannersUp(1);
    await frames();
    toastOnBand(stack, "one banner");
  });

  it("measures nothing more once stopped", async () => {
    await mountWithoutAnchors(390, 844);
    publish();
    await frames();
    const before = document.documentElement.style.getPropertyValue("--notice-band-bottom");
    stop?.();
    await bannersUp(2);
    await browser.viewport(400, 800);
    await frames();
    expect(document.documentElement.style.getPropertyValue("--notice-band-bottom")).toBe(before);
  });

  // A toast can show on any route before a chat or a banner first binds the band.
  it("is started by the shell's startup", () => {
    const body = appSrc.slice(appSrc.indexOf("function init(): void {"));
    expect(body.replace(/\/\/.*$/gm, "")).toMatch(/\bpublishNoticeBand\(\);/);
  });
});
