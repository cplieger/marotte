// The composer row's fit runs for a change that can move a control's width, and for no other mutation.
import { describe, it, expect, afterEach } from "vitest";

import { watchPillRow } from "./pill-row-fit.js";

let release: (() => void) | null = null;

afterEach(() => {
  release?.();
  release = null;
  document.body.replaceChildren();
});

function settle(): Promise<void> {
  return new Promise((r) => {
    requestAnimationFrame(() => {
      setTimeout(r, 0);
    });
  });
}

describe("watchPillRow", () => {
  it("fits again on a class change, never on a write that leaves the class as it was", async () => {
    const row = document.createElement("div");
    row.style.inlineSize = "400px";
    const pill = document.createElement("button");
    pill.className = "pill hidden";
    row.append(pill);
    document.body.append(row);
    let fits = 0;
    release = watchPillRow(
      row,
      () => undefined,
      () => {
        fits++;
      },
    );
    await settle();
    const settled = fits;

    pill.classList.add("hidden");
    pill.setAttribute("class", "pill hidden");
    await settle();
    expect(fits, "same-value class writes").toBe(settled);

    pill.classList.remove("hidden");
    await settle();
    expect(fits, "a class change").toBeGreaterThan(settled);
  });
});
