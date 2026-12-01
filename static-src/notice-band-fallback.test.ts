// The notice band and the toast stack in an engine with no anchor positioning: the sheet's `@supports (… anchor(…))`
// blocks stripped, `CSS.supports` answering no, and the edges `publishNoticeBand` measures doing the placing.

import { describe, it, expect, vi, afterEach } from "vitest";
import type * as Fallback from "./notice-band-fallback.js";
import {
  bannersUp,
  frames,
  mountShell,
  rewriteSheet,
  toastOnBand,
  toastsUp,
  unmountShell,
} from "./__test-helpers__/phone-shell.js";

let bootSeq = 0;

/** A fresh `publishNoticeBand`: its once-per-document latch would otherwise carry one case's wiring into the next.
 *  The specifier is busted because Browser Mode keys modules by URL. */
async function freshPublish(): Promise<() => void> {
  bootSeq++;
  const mod = (await import(
    /* @vite-ignore */ `./notice-band-fallback.ts?boot=${String(bootSeq)}`
  )) as typeof Fallback;
  return mod.publishNoticeBand;
}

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

afterEach(async () => {
  vi.restoreAllMocks();
  for (const prop of ["--chat-toolbar-bottom", "--notice-band-bottom"]) {
    document.documentElement.style.removeProperty(prop);
  }
  await unmountShell();
});

describe("the notice band without anchor positioning", () => {
  it("measures nothing where the engine anchors", async () => {
    await mountShell(390, 844, "fine");
    (await freshPublish())();
    expect(document.documentElement.style.getPropertyValue("--notice-band-bottom")).toBe("");
  });

  // 320px wraps the toolbar to two rows on touch (12-chat.css), the case the one-row fallback cannot place.
  it("puts the band under a wrapped toolbar and a toast under the band, as the banners come", async () => {
    await mountWithoutAnchors(320, 700);
    (await freshPublish())();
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

  it("keeps a toast under the toolbar on a route that hides the chat view", async () => {
    await mountWithoutAnchors(390, 844);
    (await freshPublish())();
    await frames();
    await chatView(false);
    const stack = await toastsUp(1);
    const toolbar = document.querySelector(".chat-toolbar")!.getBoundingClientRect();
    const top = stack.querySelector(".uip-toast")!.getBoundingClientRect().top;
    expect(top, "the toast's top under the toolbar's bottom").toBeGreaterThanOrEqual(
      toolbar.bottom - 0.5,
    );
  });

  it("places the band once the chat view shows, when the page booted on another route", async () => {
    await mountWithoutAnchors(390, 844);
    await chatView(false);
    (await freshPublish())();
    await frames();
    await chatView(true);
    const stack = await toastsUp(1);
    await bannersUp(1);
    await frames();
    toastOnBand(stack, "one banner");
  });
});
