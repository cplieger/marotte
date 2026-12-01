// The toast stack's place on the shipped shell under the shipped stylesheet: under the notice band whether the
// phone drawer is open or not, every action reachable on a short or keyboard-reduced screen, clear of a notch on
// either inline edge, and placed in an engine with no anchor positioning.

import { describe, it, expect, afterEach } from "vitest";
import { paintViewportHeight } from "./dock-ask.js";
import { manifestSheets } from "./__test-helpers__/css-rules.js";
import {
  bannersUp,
  drawer,
  lastActionReachable,
  mountShell,
  sideInsets,
  toastOnBand,
  toastsUp,
  unmountShell,
} from "./__test-helpers__/phone-shell.js";

afterEach(async () => {
  for (const attr of ["data-short-band", "data-tight-band", "data-keyboard", "dir"]) {
    document.documentElement.removeAttribute(attr);
  }
  document.documentElement.style.removeProperty("--dock-viewport-h");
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

  for (const [what, height, scale] of [
    ["a keyboard up", 420, 1],
    ["zoomed in", 422, 2],
  ] as const) {
    it(`stays on the band with ${what} and keeps every action on screen, the drawer open`, async () => {
      await mountShell(390, 844, "fine");
      paintViewportHeight(height, scale);
      await bannersUp(1);
      const stack = await toastsUp(3, true);
      await drawer(true);
      toastOnBand(stack, "open");
      await lastActionReachable(stack, height);
    });
  }
});

describe("a stack taller than the screen", () => {
  it("scrolls to its last action under two banners at 844x390", async () => {
    await mountShell(844, 390, "fine");
    await bannersUp(2);
    const stack = await toastsUp(3, true);
    toastOnBand(stack, "docked");
    await lastActionReachable(stack, 390);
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
