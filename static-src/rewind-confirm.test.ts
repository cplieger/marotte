import { describe, it, expect, beforeEach, afterEach } from "vitest";

import { confirmRewind } from "./rewind-confirm.js";

let anchor: HTMLButtonElement;
let other: HTMLButtonElement;

function panel(): HTMLElement | null {
  return document.querySelector<HTMLElement>(".rewind-confirm");
}

function confirmButton(): HTMLButtonElement {
  const btn = panel()?.querySelector<HTMLButtonElement>("button");
  if (btn === null || btn === undefined) {
    throw new Error("no confirm is open");
  }
  return btn;
}

beforeEach(() => {
  anchor = document.createElement("button");
  anchor.textContent = "Rewind";
  anchor.style.cssText = "position:fixed;top:300px;left:300px";
  other = document.createElement("button");
  document.body.append(anchor, other);
  anchor.focus();
});

afterEach(() => {
  anchor.remove();
  other.remove();
  panel()?.remove();
});

describe("confirmRewind", () => {
  it("opens one destructive Confirm button above the anchor, focused", () => {
    void confirmRewind(anchor);

    const buttons = panel()?.querySelectorAll("button") ?? [];
    expect([...buttons].map((b) => b.textContent)).toEqual(["Confirm"]);
    expect(confirmButton().classList.contains("btn-danger")).toBe(true);
    expect(document.activeElement).toBe(confirmButton());
    expect(confirmButton().getBoundingClientRect().bottom).toBeLessThanOrEqual(
      anchor.getBoundingClientRect().top,
    );
    expect(anchor.getAttribute("aria-expanded")).toBe("true");
  });

  it("answers true on Confirm and gives focus back to the anchor", async () => {
    const answer = confirmRewind(anchor);
    confirmButton().click();

    expect(await answer).toBe(true);
    expect(document.activeElement).toBe(anchor);
  });

  it("gives focus to `returnTo` when one is named", async () => {
    const answer = confirmRewind(anchor, other);
    confirmButton().click();

    expect(await answer).toBe(true);
    expect(document.activeElement).toBe(other);
  });

  it("answers false on Escape", async () => {
    const answer = confirmRewind(anchor);
    confirmButton().dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));

    expect(await answer).toBe(false);
    expect(document.activeElement).toBe(anchor);
  });

  it("leaves no popup ARIA on the anchor once closed", async () => {
    const answer = confirmRewind(anchor);
    confirmButton().click();
    await answer;
    await Promise.resolve();

    expect(anchor.hasAttribute("aria-haspopup")).toBe(false);
    expect(anchor.hasAttribute("aria-expanded")).toBe(false);
  });

  it("answers false on a click outside", async () => {
    const answer = confirmRewind(anchor);
    other.click();

    expect(await answer).toBe(false);
  });

  it("answers false, opening nothing, when the anchor asks again", async () => {
    const first = confirmRewind(anchor);
    const second = confirmRewind(anchor);

    expect([await first, await second]).toEqual([false, false]);
  });

  it("answers false when another anchor asks, which opens its own", async () => {
    const first = confirmRewind(anchor);
    const second = confirmRewind(other);

    expect(await first).toBe(false);
    confirmButton().click();
    expect(await second).toBe(true);
  });
});
