// On touch the hooks badge is as tall as the row it lies over. Its hover and press fills sit `--hover-inset` inside
// the badge's box, clear of the card's top edge and the header's bottom; the box is the target and keeps the tier's
// button size.
import { describe, it, expect, beforeAll, afterAll, afterEach } from "vitest";
import { page as browser, userEvent } from "vitest/browser";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { emulateA11yMedia, resetA11yMedia } from "./__test-helpers__/a11y-media.js";
import {
  canvasColor,
  hitFloorPx,
  hoverBox,
  insetPx,
  paddingBox,
  washBound,
} from "./__test-helpers__/painted-box.js";

const { mountHookGroup, rendered, unmountHookGroups } =
  await import("./__test-helpers__/hook-group.js");

let style: HTMLStyleElement | undefined;
let entry: { readonly width: number; readonly height: number } | null = null;

beforeAll(async () => {
  entry = { width: window.innerWidth, height: window.innerHeight };
  style = mountAppCSS();
  await browser.viewport(390, 844);
});
afterAll(async () => {
  style?.remove();
  if (entry !== null) {
    await browser.viewport(entry.width, entry.height);
  }
});
afterEach(async () => {
  await userEvent.unhover(document.body);
  unmountHookGroups();
  document.documentElement.removeAttribute("data-pointer");
  await resetA11yMedia();
});

const CARDS = [
  { name: "a group", commands: ["cmd a", "cmd b"], output: undefined },
  { name: "a lone card", commands: ["cmd a"], output: "ok" },
] as const;

describe("the hooks badge's hover and press fills", () => {
  it.each(
    CARDS.flatMap(
      (c) =>
        [
          [c, "fine", 24],
          [c, "coarse", 44],
        ] as const,
    ),
  )("sit inside %o on the %s tier, over a %ipx target", async (card, tier, target) => {
    document.documentElement.setAttribute("data-pointer", tier);
    const { group, header, badge } = mountHookGroup({
      commands: card.commands,
      hooks: ["guard"],
      ...(card.output === undefined ? {} : { output: card.output }),
    });
    await rendered();
    const inset = insetPx(badge);
    expect(inset).toBeGreaterThan(0);
    expect(hitFloorPx(badge)).toBe(target);

    const box = badge.getBoundingClientRect();
    expect(box.height, "the target keeps the tier's button box").toBe(target);
    expect(box.width, "the target is as wide as the tier's floor").toBeGreaterThanOrEqual(target);
    for (const [x, y] of [
      [box.left + 0.5, box.top + 0.5],
      [box.right - 0.5, box.bottom - 0.5],
    ] as const) {
      expect(badge.contains(document.elementFromPoint(x, y)), "the badge owns its corners").toBe(
        true,
      );
    }

    await userEvent.hover(badge);
    await Promise.all(badge.getAnimations().map((a) => a.finished));
    expect(badge.matches(":hover"), "under the mouse").toBe(true);
    expect(getComputedStyle(badge).backgroundColor, "the hover paints a fill").not.toBe(
      "rgba(0, 0, 0, 0)",
    );

    // The row the badge lies over and the card that clips it.
    const rows = [paddingBox(header), paddingBox(group)];
    for (const [state, fill] of [
      ["hover", hoverBox(badge)],
      ["press wash bound", washBound(badge)],
    ] as const) {
      for (const row of rows) {
        expect(fill.top - row.top, `${state} top gap on ${tier}`).toBeGreaterThanOrEqual(inset);
      }
      expect(
        rows[0]!.bottom - fill.bottom,
        `${state} bottom gap on ${tier}`,
      ).toBeGreaterThanOrEqual(inset);
    }
  });

  it("hides its spacing border under forced colours on the coarse tier", async () => {
    await emulateA11yMedia({ forcedColors: "active" });
    document.documentElement.setAttribute("data-pointer", "coarse");
    const { badge } = mountHookGroup({ commands: ["cmd a", "cmd b"], hooks: ["guard"] });
    await rendered();
    const cs = getComputedStyle(badge);
    expect(parseFloat(cs.borderTopWidth), "the border is spacing").toBeGreaterThan(0);
    expect(cs.borderTopColor, "border colour").toBe(canvasColor(badge));
  });
});
