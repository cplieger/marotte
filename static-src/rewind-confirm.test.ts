import { describe, it, expect, beforeAll, afterAll, beforeEach, afterEach } from "vitest";

import { expectAnchored, resizeViewport } from "./__test-helpers__/anchored-panel.js";
import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { confirmRewind } from "./rewind-confirm.js";

let anchor: HTMLButtonElement;
let other: HTMLButtonElement;
let style: HTMLStyleElement;
let entry: { readonly width: number; readonly height: number };

beforeAll(() => {
  style = mountAppCSS();
  entry = { width: window.innerWidth, height: window.innerHeight };
});

afterAll(async () => {
  style.remove();
  await resizeViewport(entry.width, entry.height);
});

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
  anchor.className = "turn-rewind";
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
  it("opens one destructive Rewind button above the anchor, focused", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(confirmRewind(anchor));

    const buttons = panel()?.querySelectorAll("button") ?? [];
    expect([...buttons].map((b) => b.textContent)).toEqual(["Rewind"]);
    // The app's destructive confirm, the modal's filled OK.
    expect([...confirmButton().classList]).toEqual(["uip-ask-ok", "is-destructive"]);
    expect(document.activeElement).toBe(confirmButton());
    expect(confirmButton().getBoundingClientRect().bottom).toBeLessThanOrEqual(
      anchor.getBoundingClientRect().top,
    );
    expect(anchor.getAttribute("aria-expanded")).toBe("true");
    confirmButton().click();
    await Promise.all(kept);
  });

  it("asks its question and says what a rewind does, named and described by them", async () => {
    const kept: (PromiseLike<unknown> | undefined)[] = [];
    kept.push(confirmRewind(anchor));
    const dialog = panel()!;
    const text = (attr: string): string | null | undefined =>
      document.getElementById(dialog.getAttribute(attr) ?? "")?.textContent;

    expect(dialog.getAttribute("role")).toBe("dialog");
    expect(dialog.hasAttribute("aria-label")).toBe(false);
    expect(text("aria-labelledby")).toBe("Rewind to this turn?");
    expect(text("aria-describedby")).toBe(
      "Removes every message after this turn and undoes the edits Kiro's file tool made in them.",
    );
    expect(dialog.querySelector(".uip-ask-title")?.textContent).toBe("Rewind to this turn?");
    confirmButton().click();
    await Promise.all(kept);
  });

  it("paints Rewind pressed while its confirm is open, as an open trigger does", async () => {
    const pressed = document.createElement("button");
    pressed.className = "turn-action-btn";
    pressed.setAttribute("aria-pressed", "true");
    document.body.append(pressed);
    // The paint, not its fade: `.turn-rewind` eases its fill over --dur-micro.
    anchor.style.transition = "none";
    const resting = getComputedStyle(anchor).backgroundColor;
    const answer = confirmRewind(anchor);

    expect(getComputedStyle(anchor).backgroundColor).toBe(
      getComputedStyle(pressed).backgroundColor,
    );
    expect(getComputedStyle(anchor).color).toBe(getComputedStyle(pressed).color);
    pressed.remove();
    confirmButton().dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    await answer;
    await Promise.resolve();
    expect(getComputedStyle(anchor).backgroundColor).toBe(resting);
  });

  describe("anchored to Rewind, inside the viewport", () => {
    afterEach(async () => {
      await resizeViewport(entry.width, entry.height);
    });

    for (const [name, width, height, place] of [
      ["on a desktop", 1280, 800, "right:249px;bottom:400px"],
      ["on a 390px phone", 390, 844, "right:25px;bottom:400px"],
      ["on a 390px phone with Rewind at the bottom", 390, 844, "right:25px;bottom:12px"],
      ["on a 390px phone with Rewind at the top", 390, 844, "right:25px;top:8px"],
      ["on a 390px phone with Rewind at the start edge", 390, 844, "left:12px;bottom:12px"],
    ] as const) {
      it(name, async () => {
        const kept: (PromiseLike<unknown> | undefined)[] = [];
        await resizeViewport(width, height);
        anchor.style.cssText = `position:fixed;${place}`;
        kept.push(confirmRewind(anchor));

        expectAnchored(panel()!, anchor);
        const p = panel()!.getBoundingClientRect();
        const t = anchor.getBoundingClientRect();
        // The popover's own offset, the gap every createPopover surface keeps from its trigger.
        expect(Math.min(Math.abs(t.top - p.bottom), Math.abs(p.top - t.bottom))).toBeCloseTo(4, 0);
        confirmButton().click();
        await Promise.all(kept);
      });
    }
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

    // The first confirm left the DOM synchronously, so its title and message ids stay unique.
    expect(document.querySelectorAll(".rewind-confirm")).toHaveLength(1);
    expect(await first).toBe(false);
    confirmButton().click();
    expect(await second).toBe(true);
  });
});
