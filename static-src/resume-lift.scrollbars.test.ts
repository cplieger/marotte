// Scrollbars that take layout and the pointer, which only `browser-scrollbars` draws (vitest.config.ts).

import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { liftResumeOverScrollbars } from "./resume-lift.js";
import { scene, settled, type Scene } from "./__test-helpers__/resume-lift-scene.js";

let s: Scene;

beforeEach(() => {
  s = scene();
  expect(s.pre.offsetHeight - s.pre.clientHeight, "a classic scrollbar").toBeGreaterThan(0);
});

afterEach(() => {
  s.remove();
});

describe("liftResumeOverScrollbars", () => {
  it("lets a code block's horizontal scrollbar under the control take the pointer", async () => {
    liftResumeOverScrollbars(s.box, s.btn);
    s.box.scrollTop = s.barUnderControl();
    await settled();
    const { top, bottom } = s.bar();
    const b = s.btn.getBoundingClientRect();
    expect(document.elementFromPoint(b.left + 10, (top + bottom) / 2), "the thumb").toBe(s.pre);
    // --sp-2 is 0.5rem, 8px at the default root size.
    expect(top - b.bottom, "the control's gap over the bar").toBeCloseTo(8, 0);
  });

  it("rises when a block grows a scrollbar under it and settles back when the bar goes", async () => {
    const long = s.pre.textContent;
    s.pre.textContent = "short";
    s.box.scrollTop = s.barUnderControl();
    liftResumeOverScrollbars(s.box, s.btn);
    await settled();
    expect(s.btn.style.translate, "nothing to clear yet").toBe("");

    s.pre.textContent = long;
    await settled();
    expect(s.btn.getBoundingClientRect().bottom, "above the new bar").toBeLessThan(s.bar().top);

    s.pre.textContent = "short";
    await settled();
    expect(s.btn.style.translate, "back at rest").toBe("");
  });
});
