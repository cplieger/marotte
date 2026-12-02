// The resume control is one component for the chat and the run tab: the same square glyph button,
// docked at its reading area's inline end, never centred over the run's content.
import { afterAll, afterEach, beforeAll, describe, expect, it } from "vitest";
import { page } from "vitest/browser";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";

let style: HTMLStyleElement;
let host: HTMLElement | undefined;

beforeAll(() => {
  style = mountAppCSS();
});

afterAll(() => {
  style.remove();
});

afterEach(async () => {
  host?.remove();
  host = undefined;
  delete document.documentElement.dataset["pointer"];
  await page.viewport(1280, 720);
});

function resumeButton(id: string): HTMLButtonElement {
  const btn = document.createElement("button");
  btn.type = "button";
  btn.id = id;
  btn.className = "scroll-resume";
  const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
  svg.setAttribute("class", "ic-ui");
  svg.setAttribute("viewBox", "0 0 24 24");
  const label = document.createElement("span");
  label.textContent = "Latest";
  btn.append(svg, label);
  return btn;
}

/** The run tab's nesting: the view, its scroller and the measure inside it. */
function runTab(): { scroller: HTMLElement; btn: HTMLButtonElement } {
  host = document.createElement("div");
  host.id = "run-view";
  host.style.cssText = "position:fixed;inset:0;";
  const scroller = document.createElement("div");
  scroller.className = "page-content";
  const body = document.createElement("div");
  body.id = "run-body";
  body.style.blockSize = "3000px";
  const btn = resumeButton("run-scroll-bottom");
  scroller.append(body, btn);
  host.append(scroller);
  document.body.append(host);
  return { scroller, btn };
}

/** The chat's nesting the control is positioned in, narrower than the turn map's threshold, whose
 *  foot form `scroll-bottom-parity.test.ts` owns. */
function chat(width = 800): HTMLButtonElement {
  host = document.createElement("div");
  host.id = "chat-area";
  host.style.cssText = `position:fixed;top:0;left:0;margin:0;inline-size:min(100vw, ${String(width)}px);block-size:100vh;`;
  const outer = document.createElement("div");
  outer.id = "messages-wrap-outer";
  outer.style.cssText = "position:relative;block-size:600px;";
  const btn = resumeButton("scroll-bottom");
  outer.append(btn);
  host.append(outer);
  document.body.append(host);
  return btn;
}

describe("the run tab's resume control", () => {
  it("sits at the scroller's inline end, a square glyph with its label withheld", () => {
    const { scroller, btn } = runTab();
    const s = scroller.getBoundingClientRect();
    const b = btn.getBoundingClientRect();
    const pad = parseFloat(getComputedStyle(scroller).paddingInlineEnd);
    const gutter = (scroller.offsetWidth - scroller.clientWidth) / 2;
    expect(Math.abs(s.right - b.right - pad - gutter)).toBeLessThanOrEqual(1);
    expect(b.left - s.left).toBeGreaterThan((s.right - b.right) * 4);
    expect(Math.abs(b.width - b.height)).toBeLessThanOrEqual(0.5);
    expect(getComputedStyle(btn.querySelector("span")!).display).toBe("none");
  });

  it("is the chat's own phone control, box for box", async () => {
    await page.viewport(390, 844);
    const chatBtn = chat().getBoundingClientRect();
    host?.remove();
    const { btn } = runTab();
    const runBtn = btn.getBoundingClientRect();
    expect([runBtn.width, runBtn.height]).toEqual([chatBtn.width, chatBtn.height]);
  });
});

describe("the chat's resume control", () => {
  it("sits in the reading area's corner on a phone, --sp-2 from the end and the foot", async () => {
    await page.viewport(390, 844);
    const btn = chat();
    const outer = btn.parentElement!.getBoundingClientRect();
    const b = btn.getBoundingClientRect();
    expect(Math.abs(outer.right - b.right - 8)).toBeLessThanOrEqual(1);
    expect(Math.abs(outer.bottom - b.bottom - 8)).toBeLessThanOrEqual(1);
    expect(getComputedStyle(btn.querySelector("span")!).display).toBe("none");
  });

  // Where the turn map draws, the control is the foot of the map's column at the chat area's end.
  it("docks at the end of a wider window's chat area, glyph only", () => {
    const btn = chat();
    const outer = btn.parentElement!.getBoundingClientRect();
    const b = btn.getBoundingClientRect();
    expect(b.left - outer.left).toBeGreaterThan((outer.right - b.right) * 4);
    expect(getComputedStyle(btn.querySelector("span")!).display).toBe("none");
  });

  // 560 and 920 are an iPad's chat area in portrait and landscape; 1120 is past the label's 70rem.
  it.each([
    [560, false],
    [920, false],
    [1120, true],
  ])(
    "docks at the map's foot in touch mode in a %ipx chat area, with a 44px target (label %s)",
    (width, label) => {
      document.documentElement.dataset["pointer"] = "coarse";
      const btn = chat(width);
      const outer = btn.parentElement!.getBoundingClientRect();
      const b = btn.getBoundingClientRect();
      expect(b.left - outer.left, "at the chat area's end").toBeGreaterThan(outer.width / 2);
      expect(b.right, "inside the chat area").toBeLessThanOrEqual(outer.right);
      expect(getComputedStyle(btn.querySelector("span")!).display !== "none", "the label").toBe(
        label,
      );
      const cx = b.left + b.width / 2;
      const cy = b.top + b.height / 2;
      for (const [x, y] of [
        [cx, cy - 21.5],
        [cx, cy + 21.5],
        [b.left + 0.5, cy],
        [b.right - 0.5, cy],
      ] as const) {
        const at = document.elementFromPoint(x, y);
        expect(at !== null && btn.contains(at), `a press at ${String(x)},${String(y)}`).toBe(true);
      }
      if (!label) {
        expect(b.width, "the 44px square").toBeGreaterThanOrEqual(44 - 0.5);
      }
    },
  );

  // Too short for the turn map, the transcript shows a few lines, which a centred pill would cover.
  it("docks glyph only at the inline end on a window too short for the turn map", async () => {
    await page.viewport(1280, 400);
    const btn = chat(1120);
    const outer = btn.parentElement!.getBoundingClientRect();
    const b = btn.getBoundingClientRect();
    expect(b.left - outer.left).toBeGreaterThan((outer.right - b.right) * 4);
    expect(Math.abs(b.width - b.height)).toBeLessThanOrEqual(0.5);
    expect(getComputedStyle(btn.querySelector("span")!).display).toBe("none");
  });
});
