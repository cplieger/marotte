// A touch screen's layout by its shape: narrow (a phone upright) or short (a phone on its side) gets the phone
// layout, the sidebar a drawer behind the header's menu button. There the turn map is not drawn, the chat's text runs
// to the composer's end and its resume control floats in the end corner over it; the run page reserves no end strip
// either, its control over the text. A tablet's controls, at the map's foot and in the run page's gutter, cover no
// text.

import { describe, it, expect, afterEach } from "vitest";
import { paintViewportHeight } from "./dock-ask.js";
import { paintViewportInsets } from "./viewport-frame.js";
import {
  atLiveEdge,
  bannersUp,
  coversNoText,
  drawer,
  drawerLayout,
  endLinkUnderControl,
  endsOnComposer,
  frames,
  inEndCorner,
  inRunPageCorner,
  lastActionReachable,
  mountShell,
  noEndStrip,
  overlaps,
  RUN_PAGE,
  showResume,
  showRunTab,
  sideInsets,
  startsOnComposer,
  takesTapOverText,
  toastOnBand,
  toastsUp,
  unmountShell,
  visibleBox,
} from "./__test-helpers__/phone-shell.js";
import { createFollowScroller } from "./scroll-controller.js";
import { phoneLayout } from "./screen-shape.js";

afterEach(async () => {
  for (const attr of ["data-short-band", "data-tight-band", "data-keyboard", "dir"]) {
    document.documentElement.removeAttribute(attr);
  }
  for (const prop of [
    "--dock-viewport-h",
    ...["top", "right", "bottom", "left"].map((e) => `--viewport-inset-${e}`),
  ]) {
    document.documentElement.style.removeProperty(prop);
  }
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

  // Only where the turn map draws: on a phone-shaped screen the chat's control floats over the text.
  it("keeps the resume control off the transcript's text at 1180x820", async () => {
    await mountShell(1180, 820, "coarse");
    coversNoText(await showResume());
  });

  it("keeps the run tab's resume control off the run page's text on a tablet (1180x820)", async () => {
    await mountShell(1180, 820, "coarse");
    await showRunTab();
    coversNoText(await showResume("run-scroll-bottom", RUN_PAGE), RUN_PAGE);
  });

  // A phone on its side, a small one and a phone upright.
  for (const [w, h] of [
    [844, 390],
    [667, 375],
    [390, 844],
  ] as const) {
    it(`reserves no strip at the run page's end at the live edge and scrolled up, its control in the corner, at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "coarse");
      await showRunTab();
      await atLiveEdge("run-scroll-bottom", RUN_PAGE);
      noEndStrip(RUN_PAGE);
      const btn = await showResume("run-scroll-bottom", RUN_PAGE);
      noEndStrip(RUN_PAGE);
      inRunPageCorner(btn);
      takesTapOverText(btn, RUN_PAGE, w === 390);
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

  it("shows the run tab's control off the live edge and hides it back there, the last line clear, at 390x844", async () => {
    await mountShell(390, 844, "coarse");
    await showRunTab();
    const scroller = document.querySelector<HTMLElement>(RUN_PAGE.scroller)!;
    const body = document.querySelector<HTMLElement>(RUN_PAGE.text)!;
    const btn = document.getElementById("run-scroll-bottom")!;
    const f = createFollowScroller(body, scroller, btn);
    f.attach({ el: body, scrollTop: 0, readingState: "following" });
    await frames();
    expect(btn.checkVisibility(), "hidden at the live edge").toBe(false);
    scroller.dispatchEvent(new WheelEvent("wheel", { deltaY: -1 }));
    scroller.scrollTop = scroller.scrollHeight / 2;
    await frames();
    expect(btn.checkVisibility(), "shown off the live edge").toBe(true);
    noEndStrip(RUN_PAGE);
    btn.click();
    await frames();
    expect(btn.checkVisibility(), "hidden back at the live edge").toBe(false);
    const last = body.lastElementChild!.getBoundingClientRect();
    const s = scroller.getBoundingClientRect();
    expect(last.bottom, "the last line inside the scroller").toBeLessThanOrEqual(s.bottom + 0.5);
    noEndStrip(RUN_PAGE);
    f.detach();
  });

  // Focus brings its target into view clear of the floating control, as a Tab to a link or a code block's button does.
  for (const dir of ["ltr", "rtl"] as const) {
    for (const what of ["the chat", "the run page"] as const) {
      it(`scrolls a focused link at the end of a line clear of ${what}'s control in a ${dir} page at 390x844`, async () => {
        await mountShell(390, 844, "coarse");
        document.documentElement.dir = dir;
        if (what === "the run page") {
          await showRunTab();
        }
        const btn =
          what === "the run page"
            ? await showResume("run-scroll-bottom", RUN_PAGE)
            : await showResume();
        const link = await endLinkUnderControl(btn, what === "the run page" ? RUN_PAGE : undefined);
        link.focus();
        await frames();
        expect(document.activeElement, "the link focused").toBe(link);
        expect(overlaps(link, btn), "the link clear of the control").toBe(false);
      });
    }
  }

  // An iPhone on its side reports its notch on both inline edges (`safe-area-inset.test.ts` INSET_SIDE).
  it("keeps both resume controls and the run page's text clear of a 59px notch inset at 844x390", async () => {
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
    noEndStrip(RUN_PAGE);
    inRunPageCorner(run);
    takesTapOverText(run, RUN_PAGE);
  });

  // The insets are physical and the control, the transcript and the run page lay out by inline edge, so each edge takes
  // its own side's inset in either direction: one notch, the other edge bare. A phone on its side, and a narrow
  // window taller than the short-screen bound.
  for (const [w, h] of [
    [844, 390],
    [740, 500],
  ] as const) {
    for (const dir of ["ltr", "rtl"] as const) {
      for (const notch of ["left", "right"] as const) {
        it(`spends a ${notch} notch on the ${notch} edge in a ${dir} page at ${String(w)}x${String(h)}`, async () => {
          await mountShell(w, h, "coarse");
          document.documentElement.dir = dir;
          await sideInsets(notch === "left" ? 59 : 0, notch === "right" ? 59 : 0);
          const bare = notch === "left" ? "right" : "left";
          const chat = (await showResume()).getBoundingClientRect();
          const fromEdge = { left: chat.left, right: innerWidth - chat.right };
          const end = dir === "ltr" ? "right" : "left";
          expect(fromEdge[end], "the chat's control at the inline end").toBeLessThan(
            innerWidth / 2,
          );
          if (end === notch) {
            expect(fromEdge[end], "the chat's control clear of the notch").toBeGreaterThanOrEqual(
              59 - 0.5,
            );
          }
          for (const [what, sel] of [
            ["the transcript", "#messages-wrap"],
            ["the run page", "#run-view > .page-content"],
          ] as const) {
            if (what === "the run page") {
              await showRunTab();
              const run = (await showResume("run-scroll-bottom", RUN_PAGE)).getBoundingClientRect();
              const runFromEdge = { left: run.left, right: innerWidth - run.right };
              expect(runFromEdge[end], "the run tab's control at the inline end").toBeLessThan(
                innerWidth / 2,
              );
              if (end === notch) {
                expect(
                  runFromEdge[end],
                  "the run tab's control clear of the notch",
                ).toBeGreaterThanOrEqual(59 - 0.5);
              }
            }
            const pad = getComputedStyle(document.querySelector(sel)!);
            const padOf = {
              left: parseFloat(pad.paddingLeft),
              right: parseFloat(pad.paddingRight),
            };
            expect(
              padOf[notch],
              `${what}'s ${notch} padding clears the notch`,
            ).toBeGreaterThanOrEqual(59 - 0.5);
            expect(padOf[bare], `${what}'s ${bare} padding takes no notch`).toBeLessThanOrEqual(
              16.5,
            );
          }
        });
      }
    }
  }

  for (const banners of [0, 1]) {
    it(`keeps a toast on the notice band before and after the drawer opens on its side, ${String(banners)} banner(s) up`, async () => {
      await mountShell(844, 390, "coarse");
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

  it("scrolls a stack of three wrapped toasts under two banners to its last action, the drawer open on its side", async () => {
    await mountShell(844, 390, "coarse");
    await bannersUp(2);
    const stack = await toastsUp(3, true);
    await drawer(true);
    toastOnBand(stack, "open");
    await lastActionReachable(stack, visibleBox(844, 390));
  });

  it("keeps a toast on the band and its actions above the keyboard on its side", async () => {
    await mountShell(844, 390, "coarse");
    paintViewportInsets(visibleBox(844, 200));
    await bannersUp(1);
    const stack = await toastsUp(3, true);
    await drawer(true);
    toastOnBand(stack, "open");
    await lastActionReachable(stack, visibleBox(844, 200));
  });

  // Three banners end about 228px down, past a 200px band above the keyboard.
  it("keeps the last action above the keyboard on its side under three banners", async () => {
    await mountShell(844, 390, "coarse");
    paintViewportInsets(visibleBox(844, 200));
    await bannersUp(3);
    const stack = await toastsUp(3, true);
    await drawer(true);
    await lastActionReachable(stack, visibleBox(844, 200));
  });

  for (const [w, h] of [
    [390, 844],
    [844, 390],
    [932, 430],
  ] as const) {
    it(`runs the transcript to the composer's end at the live edge and scrolled up, its control in the corner, at ${String(w)}x${String(h)}`, async () => {
      await mountShell(w, h, "coarse");
      drawerLayout(w);
      await atLiveEdge();
      endsOnComposer();
      const btn = await showResume();
      endsOnComposer();
      inEndCorner(btn);
      // At 932px the capped column can end before the control, so only the narrow cases demand an overlap.
      takesTapOverText(btn, undefined, w === 390);
    });
  }
});
