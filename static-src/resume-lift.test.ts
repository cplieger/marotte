import { afterEach, beforeEach, describe, expect, it } from "vitest";

import { liftResumeOverScrollbars } from "./resume-lift.js";
import { scene, settled, type Scene } from "./__test-helpers__/resume-lift-scene.js";

let s: Scene;

beforeEach(() => {
  s = scene();
});

afterEach(() => {
  s.remove();
});

describe("liftResumeOverScrollbars", () => {
  it("leaves the shown control where it is over a block with no horizontal scrollbar", async () => {
    s.pre.textContent = "short";
    liftResumeOverScrollbars(s.box, s.btn);
    s.box.scrollTop = s.barUnderControl();
    await settled();
    s.btn.classList.remove("hidden");
    await settled();
    expect(s.btn.style.translate).toBe("");
  });
});
