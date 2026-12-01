// A short touch screen (a phone on its side) opens a tracker folded to its header row, unless the reader chose.

import { describe, it, expect, afterEach } from "vitest";
import { page as browser } from "vitest/browser";
import { isFolded, mountFold, type Folded } from "./__test-helpers__/tracker-fold.js";

let f: Folded | null = null;

afterEach(async () => {
  f?.remove();
  f = null;
  await browser.viewport(1280, 720);
});

async function resized(w: number, h: number): Promise<void> {
  const seen = new Promise((r) => {
    window.addEventListener("resize", r, { once: true });
  });
  await browser.viewport(w, h);
  await seen;
  await new Promise((r) => requestAnimationFrame(r));
}

describe("a tracker's fold on a touch screen", () => {
  it("starts folded on its side (844x390) from two items", async () => {
    await browser.viewport(844, 390);
    f = mountFold(2);
    expect(isFolded(f)).toBe(true);
    expect(f.fold.toggle()!.getAttribute("aria-expanded")).toBe("false");
  });

  it("starts open upright (390x844) under the fold threshold", async () => {
    await browser.viewport(390, 844);
    f = mountFold(2);
    expect(isFolded(f)).toBe(false);
  });

  it("keeps the reader's stored choice on its side", async () => {
    await browser.viewport(844, 390);
    f = mountFold(2, true);
    expect(isFolded(f)).toBe(false);
  });

  it("re-settles when the phone turns, with no stored choice", async () => {
    await browser.viewport(390, 844);
    f = mountFold(2);
    expect(isFolded(f), "upright").toBe(false);
    await resized(844, 390);
    expect(isFolded(f), "on its side").toBe(true);
    expect(f.fold.toggle()!.getAttribute("aria-expanded")).toBe("false");
    await resized(390, 844);
    expect(isFolded(f), "upright again").toBe(false);
  });

  it("leaves a chosen fold where the reader put it when the phone turns", async () => {
    await browser.viewport(844, 390);
    f = mountFold(2);
    f.fold.toggle()!.click();
    for (const a of f.list.getAnimations()) {
      a.finish();
    }
    await new Promise((r) => requestAnimationFrame(r));
    expect(isFolded(f), "opened by the reader").toBe(false);
    await resized(390, 844);
    await resized(844, 390);
    expect(isFolded(f), "still open").toBe(false);
  });
});
