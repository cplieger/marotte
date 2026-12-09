// Tests for platform.ts refocusOnPointerPress: a trackpad or mouse press on the composer focused from
// script re-focuses it on iOS-family WebKit, so editing starts.
import { afterEach, describe, expect, it, vi } from "vitest";
import { refocusOnPointerPress } from "./platform.js";

function textarea(): HTMLTextAreaElement {
  const el = document.createElement("textarea");
  document.body.append(el);
  return el;
}

function press(el: HTMLElement, pointerType: string): void {
  el.dispatchEvent(new PointerEvent("pointerdown", { pointerType, bubbles: true }));
}

/** Counts the blur and focus events a press dispatches on `el`. */
function watch(el: HTMLElement): { blurs: number; focuses: number } {
  const seen = { blurs: 0, focuses: 0 };
  el.addEventListener("blur", () => seen.blurs++);
  el.addEventListener("focus", () => seen.focuses++);
  return seen;
}

afterEach(() => {
  document.body.replaceChildren();
});

describe("refocusOnPointerPress", () => {
  it.each(["mouse", "pen"])("re-focuses an already-focused field on a %s press", (type) => {
    const el = textarea();
    refocusOnPointerPress(el, true);
    el.focus();
    const seen = watch(el);
    press(el, type);
    expect(seen).toEqual({ blurs: 1, focuses: 1 });
    expect(document.activeElement).toBe(el);
  });

  it("re-focuses once per focus that came from script", () => {
    const el = textarea();
    refocusOnPointerPress(el, true);
    el.focus();
    const seen = watch(el);
    press(el, "mouse");
    press(el, "mouse");
    expect(seen).toEqual({ blurs: 1, focuses: 1 });
  });

  it("leaves a field a press focused alone on the next press", () => {
    const el = textarea();
    refocusOnPointerPress(el, true);
    press(el, "mouse");
    el.focus();
    const seen = watch(el);
    press(el, "mouse");
    expect(seen).toEqual({ blurs: 0, focuses: 0 });
    expect(document.activeElement).toBe(el);
  });

  it("keeps the page's scroll when it re-focuses", () => {
    const el = textarea();
    refocusOnPointerPress(el, true);
    el.focus();
    const focus = vi.spyOn(el, "focus");
    press(el, "mouse");
    expect(focus).toHaveBeenCalledWith({ preventScroll: true });
  });

  it("does nothing on a touch press", () => {
    const el = textarea();
    refocusOnPointerPress(el, true);
    el.focus();
    const seen = watch(el);
    press(el, "touch");
    expect(seen).toEqual({ blurs: 0, focuses: 0 });
  });

  it("does nothing when the field is not focused", () => {
    const el = textarea();
    refocusOnPointerPress(el, true);
    const seen = watch(el);
    press(el, "mouse");
    expect(seen).toEqual({ blurs: 0, focuses: 0 });
    expect(document.activeElement).not.toBe(el);
  });

  it("does nothing off iOS", () => {
    const el = textarea();
    refocusOnPointerPress(el, false);
    el.focus();
    const seen = watch(el);
    press(el, "mouse");
    expect(seen).toEqual({ blurs: 0, focuses: 0 });
  });
});
