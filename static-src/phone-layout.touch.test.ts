// A touch screen's layout by its shape: narrow (a phone upright) or short (a phone on its side) gets the phone
// layout, the sidebar a drawer behind the header's menu button, and the resume control covers no transcript text.

import { describe, it, expect, afterEach } from "vitest";
import { paintViewportHeight } from "./dock-ask.js";
import {
  coversNoText,
  drawerLayout,
  endsOnComposer,
  frames,
  mountShell,
  RUN_PAGE,
  showResume,
  showRunTab,
  sideInsets,
  startsOnComposer,
  unmountShell,
} from "./__test-helpers__/phone-shell.js";
import { phoneLayout } from "./screen-shape.js";

afterEach(async () => {
  for (const attr of ["data-short-band", "data-tight-band", "data-keyboard"]) {
    document.documentElement.removeAttribute(attr);
  }
  document.documentElement.style.removeProperty("--dock-viewport-h");
  await unmountShell();
});

describe("a touch screen", () => {
  it("has no fine pointer, the premise of every case below", () => {
    expect(matchMedia("(any-pointer: fine)").matches).toBe(false);
  });

  for (const [w, h, what] of [
    [844, 390, "on its side"],
    [932, 430, "on its side, the widest phone"],
    [667, 375, "on its side, a small phone"],
    [390, 844, "upright"],
  ] as const) {
    it(`uses the phone layout ${what} (${String(w)}x${String(h)})`, async () => {
      await mountShell(w, h, "coarse");
      drawerLayout(w);
      expect(phoneLayout(), "the script's reading of the same layout").toBe(true);
    });
  }

  it("keeps the phone layout on its side while the keyboard is up", async () => {
    await mountShell(844, 390, "coarse");
    paintViewportHeight(200, 1);
    await frames();
    expect(document.documentElement.hasAttribute("data-keyboard"), "the keyboard").toBe(true);
    drawerLayout(844);
  });

  it("keeps the wide layout on a tablet on its side (1180x820)", async () => {
    await mountShell(1180, 820, "coarse");
    expect(document.querySelector<HTMLElement>("#menu-toggle")!.checkVisibility()).toBe(false);
    expect(phoneLayout()).toBe(false);
  });

  // A phone on its side, a small one, a phone upright, and a tablet whose chat area sits beside the sidebar.
  for (const [w, h] of [
    [844, 390],
    [667, 375],
    [390, 844],
    [1180, 820],
  ] as const) {
    // A phone-shaped screen reserves no strip, so there the chat's control floats over the text (user); the run tab keeps its strip.
    if (w === 1180) {
      it(`keeps the resume control off the transcript's text at ${String(w)}x${String(h)}`, async () => {
        await mountShell(w, h, "coarse");
        coversNoText(await showResume());
      });
    }

    it(`keeps the run tab's resume control off the run page's text at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "coarse");
      await showRunTab();
      coversNoText(await showResume("run-scroll-bottom", RUN_PAGE), RUN_PAGE);
    });
  }

  for (const [w, h] of [
    [844, 390],
    [932, 430],
    [1180, 820],
  ] as const) {
    it(`starts the transcript on the composer's column at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "coarse");
      startsOnComposer();
    });
  }

  it("runs the transcript to the composer's end on a tablet, its control at the turn map's foot (1180x820)", async () => {
    await mountShell(1180, 820, "coarse");
    endsOnComposer();
  });

  it("keeps the upright phone's resume control in the reading area's corner, both insets --sp-2", async () => {
    await mountShell(390, 844, "coarse");
    const b = (await showResume()).getBoundingClientRect();
    const outer = document.querySelector("#messages-wrap-outer")!.getBoundingClientRect();
    const scrollbar = parseFloat(
      getComputedStyle(document.documentElement).getPropertyValue("--scrollbar-w"),
    );
    expect(outer.right - b.right - scrollbar, "the end inset past the scrollbar").toBeCloseTo(8, 0);
    expect(outer.bottom - b.bottom, "the bottom inset").toBeCloseTo(8, 0);
  });

  // An iPhone on its side reports its notch on both inline edges (`safe-area-inset.test.ts` INSET_SIDE).
  it("keeps both resume controls clear of a 59px notch inset, and the run page's text clear of its control, at 844x390", async () => {
    await mountShell(844, 390, "coarse");
    await sideInsets(59);
    const chat = await showResume();
    expect(
      innerWidth - chat.getBoundingClientRect().right,
      "the chat's control",
    ).toBeGreaterThanOrEqual(59 - 0.5);
    await showRunTab();
    const run = await showResume("run-scroll-bottom", RUN_PAGE);
    expect(
      innerWidth - run.getBoundingClientRect().right,
      "the run tab's control",
    ).toBeGreaterThanOrEqual(59 - 0.5);
    expect(
      document.querySelector("#run-body")!.getBoundingClientRect().left,
      "the run page's start",
    ).toBeGreaterThanOrEqual(59 - 0.5);
    coversNoText(run, RUN_PAGE);
  });
});
