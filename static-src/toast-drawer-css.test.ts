// The toast stack's place on the shipped shell under the shipped stylesheet: under the notice band whether the
// phone drawer is open or not, every action reachable on a short or keyboard-reduced screen, clear of a notch on
// either inline edge, and placed in an engine with no anchor positioning.

import { describe, it, expect, afterEach } from "vitest";
import { paintViewportInsets } from "./viewport-frame.js";
import { manifestSheets } from "./__test-helpers__/css-rules.js";
import {
  bannersUp,
  drawer,
  lastActionReachable,
  mountShell,
  onFilesRoute,
  sideInsets,
  toastOnBand,
  toastsUp,
  unmountShell,
  visibleBox,
} from "./__test-helpers__/phone-shell.js";

const VIEWPORT_INSETS = ["top", "right", "bottom", "left"].map((e) => `--viewport-inset-${e}`);

afterEach(async () => {
  for (const attr of ["data-short-band", "data-tight-band", "data-keyboard", "dir"]) {
    document.documentElement.removeAttribute(attr);
  }
  for (const prop of VIEWPORT_INSETS) {
    document.documentElement.style.removeProperty(prop);
  }
  await unmountShell();
});

describe("a toast and the phone drawer", () => {
  for (const banners of [0, 1]) {
    it(`stands on the notice band before and after the drawer opens, ${String(banners)} banner(s) up`, async () => {
      await mountShell(390, 844, "fine");
      await bannersUp(banners);
      const stack = await toastsUp(1);
      toastOnBand(stack, "closed");
      const closed = stack.querySelector(".uip-toast")!.getBoundingClientRect();
      await drawer(true);
      toastOnBand(stack, "open");
      const open = stack.querySelector(".uip-toast")!.getBoundingClientRect();
      expect([open.top, open.right], "the same toast, the same place").toEqual([
        closed.top,
        closed.right,
      ]);
    });
  }

  // A 390x844 phone with a keyboard up, then zoomed to 2x at its upper-start quarter and panned to its lower-end one.
  for (const [what, box, onBand] of [
    ["a keyboard up", visibleBox(390, 420), true],
    ["zoomed in at the top", visibleBox(195, 422), true],
    ["zoomed in and panned down and across", visibleBox(195, 422, 195, 422), false],
  ] as const) {
    it(`keeps every action inside the visible viewport with ${what}, the drawer open`, async () => {
      await mountShell(390, 844, "fine");
      paintViewportInsets(box);
      await bannersUp(1);
      const stack = await toastsUp(3, true);
      await drawer(true);
      if (onBand) {
        toastOnBand(stack, "open");
      }
      await lastActionReachable(stack, box);
    });
  }
});

describe("a toast on another route", () => {
  // 320px wraps the toolbar to two rows on touch (12-chat.css), which the one-row clearance cannot place.
  for (const from of ["booted there", "navigated from the chat"] as const) {
    it(`stands under a wrapped toolbar on the files page, ${from}`, async () => {
      await mountShell(320, 700, "coarse");
      if (from === "booted there") {
        await onFilesRoute();
      }
      const stack = await toastsUp(1);
      await onFilesRoute();
      const toolbar = document.querySelector(".chat-toolbar")!.getBoundingClientRect();
      expect(toolbar.height, "the toolbar wraps to two rows").toBeGreaterThan(
        parseFloat(getComputedStyle(document.documentElement).fontSize) * 3.25 + 1,
      );
      const top = stack.querySelector(".uip-toast")!.getBoundingClientRect().top;
      expect(top - toolbar.bottom, "the toast `--sp-2` under the toolbar").toBeCloseTo(8, 0);
    });
  }
});

describe("a stack taller than the screen", () => {
  it("scrolls to its last action under two banners at 844x390", async () => {
    await mountShell(844, 390, "fine");
    await bannersUp(2);
    const stack = await toastsUp(3, true);
    toastOnBand(stack, "docked");
    await lastActionReachable(stack, visibleBox(844, 390));
  });
});

describe("a toast beside a notch", () => {
  for (const [w, h] of [
    [667, 375],
    [844, 390],
  ] as const) {
    for (const dir of ["ltr", "rtl"] as const) {
      for (const notch of ["left", "right"] as const) {
        it(`keeps its box clear of a 59px ${notch} notch in a ${dir} page at ${String(w)}x${String(h)}`, async () => {
          await mountShell(w, h, "fine");
          document.documentElement.dir = dir;
          await sideInsets(notch === "left" ? 59 : 0, notch === "right" ? 59 : 0);
          const stack = await toastsUp(1);
          await drawer(true);
          const r = stack.querySelector(".uip-toast")!.getBoundingClientRect();
          expect(r.width, "the toast is laid out").toBeGreaterThan(0);
          const fromEdge = { left: r.left, right: innerWidth - r.right };
          expect(fromEdge[notch], `the ${notch} notch`).toBeGreaterThanOrEqual(59 - 0.5);
        });
      }
    }
  }
});

/** Every declaration in `css` with its enclosing at-rule preludes, comments dropped. */
function declarations(css: string): { decl: string; within: string[] }[] {
  const text = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const out: { decl: string; within: string[] }[] = [];
  const preludes: string[] = [];
  let buf = "";
  let depth = 0;
  for (const ch of text) {
    if (ch === "(") {
      depth++;
    } else if (ch === ")") {
      depth--;
    }
    if (depth > 0) {
      buf += ch;
      continue;
    }
    if (ch === "{") {
      preludes.push(buf.trim());
      buf = "";
    } else if (ch === ";" || ch === "}") {
      if (buf.trim() !== "") {
        out.push({ decl: buf.trim(), within: [...preludes] });
      }
      buf = "";
      if (ch === "}") {
        preludes.pop();
      }
    } else {
      buf += ch;
    }
  }
  return out;
}

describe("anchor positioning in an engine without it", () => {
  // A declaration holding `var()` is valid at parse time, so it wins the cascade over the declaration before it,
  // and in an engine that has no `anchor()` it then resolves invalid and falls to the property's initial value.
  it("puts every anchor() that holds a var() inside an @supports for anchor()", () => {
    const bare = manifestSheets().flatMap(({ name, css }) =>
      declarations(css)
        .filter(({ decl }) => /\banchor\(/.test(decl) && /\bvar\(/.test(decl))
        .filter(({ within }) => !within.some((p) => /^@supports\b.*\banchor\(/.test(p)))
        .map(({ decl }) => `${name}: ${decl.replace(/\s+/g, " ")}`),
    );
    expect(bare).toEqual([]);
  });
});
