// A tracker's fold on a mouse's screen: only the item count and the reader's choice decide it, whatever the height.

import { describe, it, expect, afterEach } from "vitest";
import { page as browser } from "vitest/browser";
import { FOLD_AT } from "./stack-fold.js";
import { isFolded, mountFold, type Folded } from "./__test-helpers__/tracker-fold.js";

let f: Folded | null = null;

afterEach(async () => {
  f?.remove();
  f = null;
  await browser.viewport(1280, 720);
});

describe("a tracker's fold on a mouse's screen", () => {
  for (const [w, h] of [
    [1440, 900],
    [844, 390],
  ] as const) {
    it(`starts open under the fold threshold and folded from it at ${String(w)}x${String(h)}`, async () => {
      await browser.viewport(w, h);
      f = mountFold(FOLD_AT - 1);
      expect(isFolded(f), "under the threshold").toBe(false);
      f.remove();
      f = mountFold(FOLD_AT);
      expect(isFolded(f), "at the threshold").toBe(true);
    });
  }
});
