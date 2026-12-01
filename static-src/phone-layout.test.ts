// A mouse's screen keeps the wide layout whatever its height: the phone layout follows a narrow screen, or a short
// one with no fine pointer (`phone-layout.touch.test.ts`). The resume control covers no transcript text here either.

import { describe, it, expect, afterEach } from "vitest";
import {
  coversNoText,
  dockedLayout,
  drawerLayout,
  endsOnComposer,
  mountShell,
  RUN_PAGE,
  showResume,
  showRunTab,
  startsOnComposer,
  unmountShell,
} from "./__test-helpers__/phone-shell.js";
import { phoneLayout } from "./screen-shape.js";

afterEach(async () => {
  await unmountShell();
});

describe("a mouse's screen", () => {
  it("has a fine pointer, the premise of every case below", () => {
    expect(matchMedia("(any-pointer: fine)").matches).toBe(true);
  });

  for (const [w, h] of [
    [1440, 900],
    [844, 390],
  ] as const) {
    it(`keeps the sidebar docked at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "fine");
      dockedLayout();
      expect(phoneLayout()).toBe(false);
    });
  }

  it("uses the drawer on a narrow window (390x844)", async () => {
    await mountShell(390, 844, "fine");
    drawerLayout(390);
    expect(phoneLayout()).toBe(true);
  });

  // A desktop, a phone-sized short window, a laptop whose chat area leaves no gutter, one whose gutter is narrower
  // than the map's strip, and a short wide window.
  for (const [w, h] of [
    [1440, 900],
    [844, 390],
    [1024, 768],
    [1120, 800],
    [1280, 400],
  ] as const) {
    it(`keeps the resume control off the transcript's text at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "fine");
      coversNoText(await showResume());
    });

    it(`keeps the run tab's resume control off the run page's text at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "fine");
      await showRunTab();
      coversNoText(await showResume("run-scroll-bottom", RUN_PAGE), RUN_PAGE);
    });

    it(`starts the transcript on the composer's column at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "fine");
      startsOnComposer();
    });
  }

  // Wide enough that the column's gutter holds the control: neither page gives up a strip.
  for (const [w, h] of [
    [1440, 900],
    [1280, 400],
  ] as const) {
    it(`runs the transcript and the run page to the composer's end at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "fine");
      endsOnComposer();
      await showRunTab();
      endsOnComposer(RUN_PAGE);
    });
  }
});
