// A mouse's screen keeps the wide layout whatever its height: the phone layout follows a narrow screen, or a short
// one with no fine pointer (`phone-layout.touch.test.ts`). Where the turn map draws, and on the run page, the resume
// control covers no text; in a short window, which draws no map, the chat's text runs to the composer's end and its
// control floats in the end corner over it.

import { describe, it, expect, afterEach } from "vitest";
import {
  atLiveEdge,
  frames,
  coversNoText,
  dockedLayout,
  drawerLayout,
  endsOnComposer,
  inEndCorner,
  mountShell,
  RUN_PAGE,
  showResume,
  showRunTab,
  startsOnComposer,
  takesTapOverText,
  unmountShell,
} from "./__test-helpers__/phone-shell.js";
import { phoneLayout } from "./screen-shape.js";

afterEach(async () => {
  document.documentElement.removeAttribute("dir");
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

  // Where the map draws: a desktop, a laptop whose chat area leaves no gutter, and one whose gutter is narrower
  // than the map's strip.
  for (const [w, h] of [
    [1440, 900],
    [1024, 768],
    [1120, 800],
  ] as const) {
    it(`keeps the resume control off the transcript's text at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "fine");
      coversNoText(await showResume());
    });
  }

  // A short window draws no map, so the column reserves no strip for the chat's control.
  for (const [w, h] of [
    [844, 390],
    [1280, 400],
  ] as const) {
    it(`runs the transcript to the composer's end at the live edge and scrolled up, its control in the corner, at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "fine");
      await atLiveEdge();
      endsOnComposer();
      const btn = await showResume();
      endsOnComposer();
      inEndCorner(btn);
      takesTapOverText(btn);
    });
  }

  // The sidebar docks on the left in either direction, so a right-to-left chat's end corner is beside it.
  it("keeps the chat's control clear of the docked sidebar in a right-to-left page at 844x390", async () => {
    await mountShell(844, 390, "fine");
    document.documentElement.dir = "rtl";
    await frames();
    dockedLayout();
    takesTapOverText(await showResume());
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
