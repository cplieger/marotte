// The streaming caret (13-messages.css `[data-vk-caret]::after`) is a terminal bar cursor: at most
// 2px wide, from at or above the cap line down to the descender line of the text it follows, and
// the line it sits on is as tall with it as without it. That holds in every element the stream can
// write into, in both themes, on both pointer tiers and at every pixel ratio. Its edges are read
// from the paint, since a pseudo-element has no geometry API. The cap line and baseline are the ink
// of a capital H written just before the caret, whose stems run from one to the other, and the
// descender line is the bottom of that H's range rect, the font's ascender-to-descender box.
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";

import { emulateA11yMedia, resetA11yMedia } from "./__test-helpers__/a11y-media.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { restoreDeviceScale, setDeviceScale } from "./__test-helpers__/device-scale.js";
import { createMarkdownStream, releaseMarkdownIn } from "./markdown.js";

/** Each context the stream writes into. The library holds a write's last code point, so each
 *  source ends one character past what it shows. */
const CONTEXTS = [
  { name: "a paragraph", md: "fix rounds H!" },
  { name: "a list item", md: "- fix rounds H!" },
  { name: "a heading", md: "## Fix rounds H!" },
  { name: "inline code", md: "run `fix rounds H!" },
  { name: "a code block", md: "```\nfix rounds H!" },
] as const;

const THEMES = ["dark", "light"] as const;
const TIERS = ["fine", "coarse"] as const;
/** A page that starts above 1 runs at a real device scale (`browser-align-dpr2`), where Chromium
 *  snaps text to device pixels as no emulated ratio does, so it is measured as it is. A 1x page
 *  emulates each ratio; 1.25 stands for browser zoom, which Chromium reports as a fractional one. */
const NATIVE = window.devicePixelRatio;
const RATIOS: readonly (number | null)[] = NATIVE > 1 ? [null] : [1, 1.25, 2];

let style: HTMLStyleElement;
let host: HTMLElement | undefined;

beforeAll(() => {
  style = mountAppCSS();
});

afterAll(() => {
  style.remove();
});

afterEach(async () => {
  if (host !== undefined) {
    releaseMarkdownIn(host);
    host.remove();
    host = undefined;
  }
  document.documentElement.removeAttribute("data-theme");
  delete document.documentElement.dataset["pointer"];
  if (NATIVE === 1) {
    await restoreDeviceScale();
  }
});

/** The last non-blank text node under `root`: the run the caret follows. */
function lastText(root: Element): Text {
  const walk = document.createTreeWalker(root, NodeFilter.SHOW_TEXT);
  let last: Text | null = null;
  for (let n = walk.nextNode(); n !== null; n = walk.nextNode()) {
    if (n instanceof Text && n.data.trim() !== "") {
      last = n;
    }
  }
  if (last === null) {
    throw new Error("no text under the caret holder");
  }
  return last;
}

/** The accent as the paint reports it, resolved through a canvas so any colour syntax compares. */
function accentRGB(): number[] {
  const probe = document.createElement("div");
  probe.style.color = "var(--c-accent)";
  document.body.append(probe);
  const color = getComputedStyle(probe).color;
  probe.remove();
  const ctx = document.createElement("canvas").getContext("2d", { willReadFrequently: true });
  if (ctx === null) {
    throw new Error("no 2d context");
  }
  ctx.fillStyle = color;
  ctx.fillRect(0, 0, 1, 1);
  return [...ctx.getImageData(0, 0, 1, 1).data].slice(0, 3);
}

interface Capture {
  data: Uint8ClampedArray;
  width: number;
  height: number;
  /** Captured pixels per CSS px. */
  scale: number;
  left: number;
  top: number;
}

async function capture(holder: Element): Promise<Capture> {
  const box = holder.getBoundingClientRect();
  const png = await page.screenshot({ element: holder, save: false });
  const bitmap = await createImageBitmap(
    await (await fetch(`data:image/png;base64,${png}`)).blob(),
  );
  const canvas = document.createElement("canvas");
  canvas.width = bitmap.width;
  canvas.height = bitmap.height;
  const ctx = canvas.getContext("2d", { willReadFrequently: true });
  if (ctx === null) {
    throw new Error("no 2d context");
  }
  ctx.drawImage(bitmap, 0, 0);
  return {
    data: ctx.getImageData(0, 0, bitmap.width, bitmap.height).data,
    width: bitmap.width,
    height: bitmap.height,
    scale: bitmap.width / box.width,
    left: box.left,
    top: box.top,
  };
}

function pixel(c: Capture, x: number, y: number): number[] {
  const i = (y * c.width + x) * 4;
  return [c.data[i] ?? 0, c.data[i + 1] ?? 0, c.data[i + 2] ?? 0];
}

function dist(a: readonly number[], b: readonly number[]): number {
  return Math.hypot(
    (a[0] ?? 0) - (b[0] ?? 0),
    (a[1] ?? 0) - (b[1] ?? 0),
    (a[2] ?? 0) - (b[2] ?? 0),
  );
}

/** Coverage under this is the capture's colour noise, not ink. */
const NOISE = 0.2;

/** The two edges along `axis`, in viewport CSS px, of the `ink` painted over `bg` in columns
 *  [x0, x1) and rows [y0, y1): its top and bottom for "y", its left and right for "x". Each row's
 *  (column's) coverage is its most covered pixel, so a solid run (an H's stem, the caret) reads 1
 *  inside and a fraction on an antialiased edge, and each edge lands between pixels at that
 *  fraction. */
function edges(
  c: Capture,
  ink: readonly number[],
  bg: readonly number[],
  [x0, x1]: readonly [number, number],
  [y0, y1]: readonly [number, number],
  axis: "x" | "y" = "y",
): { start: number; end: number } {
  const full = dist(ink, bg);
  const [a0, a1, b0, b1] = axis === "y" ? [y0, y1, x0, x1] : [x0, x1, y0, y1];
  const cover: number[] = [];
  for (let a = a0; a < a1; a++) {
    let best = 0;
    for (let b = b0; b < b1; b++) {
      const p = axis === "y" ? pixel(c, b, a) : pixel(c, a, b);
      // Only pixels on the segment from bg to ink: another colour (a neighbouring glyph's
      // antialiasing against the caret) is not this ink.
      if (dist(p, bg) + dist(p, ink) <= full + 24) {
        best = Math.max(best, Math.min(1, dist(p, bg) / full));
      }
    }
    cover.push(best);
  }
  const first = cover.findIndex((v) => v > NOISE);
  const last = cover.findLastIndex((v) => v > NOISE);
  expect(first, "the premise: the ink is in the capture").toBeGreaterThanOrEqual(0);
  const mid = Math.round((first + last) / 2);
  let top = first;
  for (let r = first; r < mid && (cover[r] ?? 0) < 1 - NOISE; r++) {
    top += 1 - (cover[r] ?? 0);
  }
  let bottom = last + 1;
  for (let r = last; r > mid && (cover[r] ?? 0) < 1 - NOISE; r--) {
    bottom -= 1 - (cover[r] ?? 0);
  }
  const origin = axis === "y" ? c.top : c.left;
  return { start: origin + (a0 + top) / c.scale, end: origin + (a0 + bottom) / c.scale };
}

describe("the streaming caret", () => {
  for (const ratio of RATIOS) {
    const at = ratio === null ? `the native ${String(NATIVE)}x` : `${String(ratio)}x`;
    for (const theme of THEMES) {
      for (const tier of TIERS) {
        for (const ctx of CONTEXTS) {
          it(`is a bar to the descender line in ${ctx.name}, ${theme}, ${tier}, at ${at}`, async () => {
            if (ratio !== null) {
              await setDeviceScale(ratio);
            }
            if (theme === "light") {
              document.documentElement.dataset["theme"] = "light";
            }
            document.documentElement.dataset["pointer"] = tier;
            host = document.createElement("div");
            host.className = "message assistant streaming";
            document.body.append(host);
            createMarkdownStream(host, { flushIntervalMs: 0 }).write(ctx.md);

            const holder = host.querySelector("[data-vk-caret]");
            expect(holder, "the premise: the stream marked its insertion point").not.toBeNull();
            if (holder === null) {
              return;
            }
            // The blink's first half is fully opaque; the chunk fades end where they rest.
            for (const a of document.getAnimations()) {
              if (a.effect?.getComputedTiming().iterations === Infinity) {
                a.pause();
                a.currentTime = 0;
              } else {
                a.finish();
              }
            }

            const text = lastText(holder);
            // Code holds no code point back, so there the H is followed by the `!`.
            const h = text.data.lastIndexOf("H");
            expect(h, "the premise: the text ends in the H").toBeGreaterThanOrEqual(
              text.data.length - 2,
            );
            const range = document.createRange();
            range.setStart(text, h);
            range.setEnd(text, h + 1);
            const glyph = range.getBoundingClientRect();
            range.setStart(text, text.data.length - 1);
            range.setEnd(text, text.data.length);
            const end = range.getBoundingClientRect().right;
            const shot = await capture(holder);
            const s = shot.scale;
            const col = (x: number): number => Math.round((x - shot.left) * s);
            const row = (y: number): number => Math.round((y - shot.top) * s);
            // The H's row band is its range rect, the font's ascender-to-descender box, which
            // holds the cap band; the pixel at its top-left corner is the text's background.
            const rows: [number, number] = [
              Math.max(0, row(glyph.top) - 1),
              Math.min(shot.height, row(glyph.bottom) + 1),
            ];
            const bg = pixel(shot, col(glyph.left) + 1, rows[0] + 1);
            const hCols: [number, number] = [col(glyph.left), col(glyph.right)];
            let ink = bg;
            for (let y = rows[0]; y < rows[1]; y++) {
              for (let x = hCols[0]; x < hCols[1]; x++) {
                const p = pixel(shot, x, y);
                if (dist(p, bg) > dist(ink, bg)) {
                  ink = p;
                }
              }
            }
            const cap = edges(shot, ink, bg, hCols, rows);
            const caretCols: [number, number] = [col(end) + 1, shot.width];
            const caretBg = pixel(shot, caretCols[0], 0);
            const caret = edges(shot, accentRGB(), caretBg, caretCols, [0, shot.height]);
            const bar = edges(shot, accentRGB(), caretBg, caretCols, [0, shot.height], "x");
            // Half a captured pixel either way, one at a real scale above 1: there the outlines
            // are unhinted, so the cap line falls between device pixels, while Blink snaps a box to
            // whole ones (ToPixelSnappedRect, physical_rect.h) and rounds the text baseline on its
            // own, two roundings of up to half a pixel each. Playwright captures at the page's own
            // scale, not an emulated ratio, so the pixel is a device pixel only at the native one.
            const tol = (NATIVE > 1 ? 1 : 0.5) / s + 0.01;
            expect.soft(bar.end - bar.start, "a bar at most 2px wide").toBeLessThanOrEqual(2 + tol);
            expect
              .soft(caret.start, "top at or above the cap line")
              .toBeLessThanOrEqual(cap.start + tol);
            expect
              .soft(caret.start, "top inside the text's box")
              .toBeGreaterThanOrEqual(glyph.top - tol);
            expect.soft(caret.end, "bottom below the baseline").toBeGreaterThan(cap.end + tol);
            expect
              .soft(Math.abs(caret.end - glyph.bottom), "bottom on the descender line")
              .toBeLessThanOrEqual(tol);
            // The capture is at the page's scale, so the device-pixel width is read from the
            // declared one: 13-messages.css owns its value at each ratio.
            const devicePx =
              parseFloat(getComputedStyle(holder, "::after").paddingInlineStart) *
              window.devicePixelRatio;
            expect.soft(devicePx, "at least one device pixel wide").toBeGreaterThanOrEqual(1);
            expect
              .soft(Math.abs(devicePx - Math.round(devicePx)), "a width of whole device pixels")
              .toBeLessThanOrEqual(0.01);

            const withCaret = host.getBoundingClientRect().height;
            holder.removeAttribute("data-vk-caret");
            const without = host.getBoundingClientRect().height;
            holder.setAttribute("data-vk-caret", "");
            expect
              .soft(withCaret, "the line box is as tall with the caret as without")
              .toBe(without);
          });
        }
      }
    }
  }
});

describe("the streaming caret under forced colors", () => {
  afterEach(async () => {
    await resetA11yMedia();
  });

  it("paints in the text's system colour, not the forced Canvas", async () => {
    await emulateA11yMedia({ forcedColors: "active" });
    host = document.createElement("div");
    host.className = "message assistant streaming";
    document.body.append(host);
    createMarkdownStream(host, { flushIntervalMs: 0 }).write(CONTEXTS[0].md);
    const holder = host.querySelector("[data-vk-caret]");
    expect(holder, "the premise: the stream marked its insertion point").not.toBeNull();
    if (holder === null) {
      return;
    }
    const canvas = document.createElement("div");
    canvas.style.backgroundColor = "Canvas";
    document.body.append(canvas);
    const canvasColor = getComputedStyle(canvas).backgroundColor;
    canvas.remove();

    const paint = getComputedStyle(holder, "::after").backgroundColor;
    expect(paint).toBe(getComputedStyle(holder).color);
    expect(paint).not.toBe(canvasColor);
  });
});
