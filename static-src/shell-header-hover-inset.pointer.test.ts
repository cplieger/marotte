// The shell panel's header buttons are as tall as the header's content band. Their hover, selected and press fills sit
// `--hover-inset` inside the box, clear of the header's top and its bottom rule; the box is the target and keeps the
// tier's button size.
import { describe, it, expect, afterEach } from "vitest";
import { page as browser, userEvent } from "vitest/browser";

import indexHtml from "../static/index.html?raw";
import { emulateA11yMedia, resetA11yMedia } from "./__test-helpers__/a11y-media.js";
import {
  canvasColor,
  hitFloorPx,
  hoverBox,
  insetPx,
  mountAppCSSActiveAs,
  paddingBox,
  washBound,
} from "./__test-helpers__/painted-box.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";

let style: HTMLStyleElement | null = null;
let host: HTMLElement | null = null;

afterEach(async () => {
  host?.remove();
  host = null;
  style?.remove();
  style = null;
  document.documentElement.removeAttribute("data-pointer");
  await resetA11yMedia();
  await browser.viewport(1280, 720);
});

const LABELS = ["Key toolbar", "Restart shell", "Full screen", "Close shell"] as const;

/** The panel as `index.html` authors it, open, with the key toolbar's trigger revealed. */
function mountPanel(): { header: HTMLElement; buttons: HTMLButtonElement[] } {
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  const panel = doc.getElementById("shell-panel");
  expect(panel, "#shell-panel in index.html").not.toBeNull();
  host = document.createElement("div");
  host.style.cssText = "position:fixed;top:100px;left:0;inline-size:800px";
  host.append(document.importNode(panel!, true));
  document.body.append(host);
  const shell = host.querySelector<HTMLElement>("#shell-panel")!;
  shell.classList.remove("shell-closed");
  host.querySelector("#shell-keys-btn")!.classList.remove("hidden");
  const header = host.querySelector<HTMLElement>(".shell-header")!;
  const buttons = [...header.querySelectorAll<HTMLButtonElement>(".shell-header-btn")];
  expect(buttons.map((b) => b.getAttribute("aria-label"))).toEqual([...LABELS]);
  return { header, buttons };
}

/** Hover `b` with the real mouse and wait out its fill's transition. */
async function hover(b: Element): Promise<void> {
  await userEvent.hover(b);
  await Promise.all(b.getAnimations().map((a) => a.finished));
  expect(b.matches(":hover"), "under the mouse").toBe(true);
  expect(getComputedStyle(b).backgroundColor, "the hover paints a fill").not.toBe(
    "rgba(0, 0, 0, 0)",
  );
}

describe("the shell header's icon buttons", () => {
  it.each([
    ["fine", 36],
    ["coarse", 44],
  ] as const)(
    "paint every state inside the header on the %s tier, over a %ipx target",
    async (tier, target) => {
      await browser.viewport(1440, 900);
      document.documentElement.setAttribute("data-pointer", tier);
      style = mountAppCSS();
      const { header, buttons } = mountPanel();
      const inset = insetPx(header);
      expect(inset).toBeGreaterThan(0);
      // The header's own box, less the rule under it.
      const band = paddingBox(header);
      expect(hitFloorPx(header)).toBe(tier === "fine" ? 24 : 44);

      for (const b of buttons) {
        const name = b.getAttribute("aria-label") ?? "";
        const box = b.getBoundingClientRect();
        expect(box.width, `${name} target width`).toBe(target);
        expect(box.height, `${name} target height`).toBe(target);
        // The target stays the whole box: its corners answer to the button.
        for (const [x, y] of [
          [box.left + 0.5, box.top + 0.5],
          [box.right - 0.5, box.bottom - 0.5],
        ] as const) {
          expect(b.contains(document.elementFromPoint(x, y)), `${name} owns its corner`).toBe(true);
        }

        b.setAttribute("aria-pressed", "true");
        const resting = { "selected at rest": hoverBox(b) };
        b.removeAttribute("aria-pressed");
        await hover(b);
        const states = {
          hover: hoverBox(b),
          "press wash bound": washBound(b),
        };
        b.setAttribute("aria-pressed", "true");
        await hover(b);
        const selected = { "selected hover": hoverBox(b) };
        b.removeAttribute("aria-pressed");
        await userEvent.unhover(b);

        for (const [state, fill] of Object.entries({ ...resting, ...states, ...selected })) {
          expect(fill.top - band.top, `${name} ${state} top gap on ${tier}`).toBeGreaterThanOrEqual(
            inset,
          );
          expect(
            band.bottom - fill.bottom,
            `${name} ${state} bottom gap on ${tier}`,
          ).toBeGreaterThanOrEqual(inset);
        }
      }
    },
  );

  it("paint a selected button's fill inside the box while it is pressed", () => {
    document.documentElement.setAttribute("data-pointer", "coarse");
    style = mountAppCSSActiveAs("test-active");
    const { header, buttons } = mountPanel();
    const inset = insetPx(header);
    expect(inset).toBeGreaterThan(0);
    const band = paddingBox(header);
    for (const b of buttons) {
      const name = b.getAttribute("aria-label") ?? "";
      b.setAttribute("aria-pressed", "true");
      b.classList.add("test-active");
      expect(getComputedStyle(b).backgroundClip, `${name} pressed clips at the padding box`).toBe(
        "padding-box",
      );
      const fill = hoverBox(b);
      expect(fill.top - band.top, `${name} pressed top gap`).toBeGreaterThanOrEqual(inset);
      expect(band.bottom - fill.bottom, `${name} pressed bottom gap`).toBeGreaterThanOrEqual(inset);
    }
  });

  it.each(["fine", "coarse"] as const)(
    "hide their spacing border under forced colours on the %s tier",
    async (tier) => {
      await emulateA11yMedia({ forcedColors: "active" });
      document.documentElement.setAttribute("data-pointer", tier);
      style = mountAppCSS();
      const { buttons } = mountPanel();
      for (const b of buttons) {
        const cs = getComputedStyle(b);
        expect(parseFloat(cs.borderTopWidth), "the border is spacing").toBeGreaterThan(0);
        expect(cs.borderTopColor, `${b.getAttribute("aria-label")} border colour`).toBe(
          canvasColor(b),
        );
      }
    },
  );
});
