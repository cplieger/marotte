// A finger on a handle: travel before the 150 ms hold is the page's scroll, a hold then a move drags.
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { mountAppCSS } from "../__test-helpers__/css-rules.js";
import { TOUCH_DRAG } from "../tabs-drag.js";

import { mountSortableTree } from "./sortable-tree.js";
import type { SortableTree } from "./sortable-tree.js";

import { fixture, make, refuse } from "./__test-helpers__/sortable-tree-fixture.js";

let host: HTMLElement;
let list: SortableTree;

let appCSS: HTMLStyleElement;
beforeAll(() => {
  appCSS = mountAppCSS();
  document.documentElement.dataset["pointer"] = "coarse";
});
afterAll(() => {
  appCSS.remove();
  delete document.documentElement.dataset["pointer"];
});

beforeEach(() => {
  vi.useFakeTimers();
  host = document.createElement("div");
  host.style.cssText = "position:absolute;top:0;left:0;inline-size:22rem";
  document.body.append(host);
  list = mountSortableTree(host, {
    tree: fixture(),
    refuse,
    makeGroup: make,
    maxDepth: 4,
    onChange: () => undefined,
  });
});

afterEach(() => {
  document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
  list.dispose();
  host.remove();
  vi.useRealTimers();
});

function ptr(type: string, x: number, y: number): PointerEvent {
  return new PointerEvent(type, {
    clientX: x,
    clientY: y,
    buttons: type === "pointerup" ? 0 : 1,
    pointerId: 3,
    pointerType: "touch",
    isPrimary: true,
    bubbles: true,
    cancelable: true,
  });
}

function pressHandle(id: string): { x: number; y: number } {
  const h = host.querySelector<HTMLElement>(`[data-sortable-handle="${id}"]`);
  if (h === null) {
    throw new Error(`no handle for ${id}`);
  }
  const box = h.getBoundingClientRect();
  const at = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  h.dispatchEvent(ptr("pointerdown", at.x, at.y));
  return at;
}

const dragging = (): Element | null =>
  host.querySelector("[data-sortable-node].uip-sortable-dragging");

describe("a touch on a handle", () => {
  it("is a scroll when it travels before the hold", () => {
    const at = pressHandle("st:a");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs - 50);
    document.dispatchEvent(ptr("pointermove", at.x, at.y + 30));
    vi.advanceTimersByTime(100);
    document.dispatchEvent(ptr("pointermove", at.x, at.y + 60));
    expect(dragging()).toBeNull();
  });

  it("drags once held, then moved", () => {
    const at = pressHandle("st:a");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    document.dispatchEvent(ptr("pointermove", at.x, at.y + 30));
    expect(dragging()?.getAttribute("data-sortable-node")).toBe("st:a");
  });

  it("is at least 44 px square on a touch screen", () => {
    const h = host.querySelector<HTMLElement>('[data-sortable-handle="st:a"]');
    const box = h?.getBoundingClientRect();
    expect(box?.width).toBeGreaterThanOrEqual(44);
    expect(box?.height).toBeGreaterThanOrEqual(44);
  });
});
