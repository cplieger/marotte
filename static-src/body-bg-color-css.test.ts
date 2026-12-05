// Safari 26+ falls back to body's background colour for its toolbar tint, so the body's gradient
// must sit over a flat page colour on every layout, not over transparent.
import { describe, it, expect, beforeAll, afterAll, afterEach } from "vitest";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";

let style: HTMLStyleElement;

beforeAll(() => {
  style = mountAppCSS();
});

afterAll(() => {
  style.remove();
});

afterEach(() => {
  document.documentElement.removeAttribute("data-theme");
});

/** `--c-bg-primary` as the engine computes a background colour, for a like-for-like compare. */
function pageColor(): string {
  const probe = document.createElement("div");
  probe.style.backgroundColor = "var(--c-bg-primary)";
  document.body.append(probe);
  const color = getComputedStyle(probe).backgroundColor;
  probe.remove();
  return color;
}

describe("the body's background colour under its gradient", () => {
  it.each(["dark", "light"])("is the %s page colour", (theme) => {
    document.documentElement.setAttribute("data-theme", theme);
    const body = getComputedStyle(document.body);
    expect(body.backgroundImage).toMatch(/^linear-gradient/);
    expect(body.backgroundColor).not.toBe("rgba(0, 0, 0, 0)");
    expect(body.backgroundColor).toBe(pageColor());
  });
});
