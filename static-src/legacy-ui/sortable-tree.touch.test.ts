// A finger on a handle: travel before the 150 ms hold is the page's scroll, a hold then a move drags.
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { mountAppCSS } from "../__test-helpers__/css-rules.js";
import { TOUCH_SLOP_PX } from "../context-hold.js";
import { TOUCH_DRAG } from "../tabs-drag.js";

import { mountSortableTree } from "./sortable-tree.js";
import type { SortableTree } from "./sortable-tree.js";
import type { Tree } from "./sortable-tree-model.js";

import { fixture, make, refuse } from "./__test-helpers__/sortable-tree-fixture.js";

let host: HTMLElement;
let list: SortableTree;
const onChange = vi.fn<(tree: Tree) => void>();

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
  onChange.mockReset();
  list = mountSortableTree(host, {
    tree: fixture(),
    refuse,
    makeGroup: make,
    maxDepth: 4,
    onChange,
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

function childIds(groupId: string): string[] {
  const g = host.querySelector(`[data-sortable-group="${groupId}"]`);
  return [
    ...(g?.querySelectorAll(":scope > [data-sortable-children] > [data-sortable-node]") ?? []),
  ].map((n) => (n as HTMLElement).dataset["sortableNode"] ?? "");
}

function touchMove(): TouchEvent {
  const e = new TouchEvent("touchmove", { bubbles: true, cancelable: true });
  host.querySelector('[data-sortable-handle="st:a"]')?.dispatchEvent(e);
  return e;
}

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

  it("a tremor after the hold is no drag, and lifting leaves the list as it was", () => {
    const at = pressHandle("st:a");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    document.dispatchEvent(ptr("pointermove", at.x + 1, at.y));
    expect(dragging()).toBeNull();
    document.dispatchEvent(ptr("pointerup", at.x + 1, at.y));
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    expect(onChange).not.toHaveBeenCalled();
  });

  it("a hold then a move past the slop onto an allowed slot moves the row", () => {
    const at = pressHandle("st:z");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    document.dispatchEvent(ptr("pointermove", at.x, at.y - TOUCH_SLOP_PX - 1));
    const s = document.querySelector<HTMLElement>(
      '[data-sortable-slot][data-slot-parent="and:2"][data-slot-index="0"]',
    );
    const box = s?.getBoundingClientRect();
    const y = (box?.top ?? 0) + (box?.height ?? 0) / 2;
    document.dispatchEvent(ptr("pointermove", at.x, y));
    document.dispatchEvent(ptr("pointerup", at.x, y));
    expect(childIds("and:2")).toEqual(["st:z", "st:c", "or:3"]);
    expect(onChange).toHaveBeenCalledOnce();
  });

  it("is no drag when it stops a fling, however long it rests", () => {
    host.dispatchEvent(new Event("scroll"));
    const at = pressHandle("st:a");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    expect(touchMove().defaultPrevented).toBe(false);
    document.dispatchEvent(ptr("pointermove", at.x, at.y + 30));
    expect(dragging()).toBeNull();
  });

  it("keeps the page from scrolling once held, and not before", () => {
    pressHandle("st:a");
    expect(touchMove().defaultPrevented).toBe(false);
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    expect(touchMove().defaultPrevented).toBe(true);
  });

  it("lifts the chip above the finger", () => {
    const at = pressHandle("st:z");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    const point = { x: at.x + 40, y: at.y - 30 };
    document.dispatchEvent(ptr("pointermove", point.x, point.y));
    const chip = document.querySelector(".uip-sortable-lifted")?.getBoundingClientRect();
    expect(chip?.bottom).toBeLessThan(point.y);
  });

  it("with the finger at the viewport's top corner draws the chip below it, on screen", () => {
    const at = pressHandle("st:z");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    document.dispatchEvent(ptr("pointermove", at.x, at.y - 30));
    document.dispatchEvent(ptr("pointermove", 2, 4));
    const chip = document.querySelector(".uip-sortable-lifted")?.getBoundingClientRect();
    expect(chip?.top).toBeGreaterThanOrEqual(0);
    expect(chip?.left).toBeGreaterThanOrEqual(0);
  });

  it("a press just after a drag that edge-scrolled the list starts a drag", () => {
    host.style.blockSize = "240px";
    host.style.overflowY = "auto";
    const at = pressHandle("st:a");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    document.dispatchEvent(ptr("pointermove", at.x, 230));
    vi.advanceTimersByTime(48);
    expect(host.scrollTop).toBeGreaterThan(0);
    document.dispatchEvent(ptr("pointerup", at.x, 230));
    // The scroll event the browser fires for those steps, which a faked frame never delivers.
    host.dispatchEvent(new Event("scroll"));
    vi.advanceTimersByTime(50);
    const next = pressHandle("st:b");
    vi.advanceTimersByTime(TOUCH_DRAG.holdMs);
    document.dispatchEvent(ptr("pointermove", next.x, next.y + 30));
    expect(dragging()?.getAttribute("data-sortable-node")).toBe("st:b");
  });

  it("is at least 44 px square on a touch screen", () => {
    const h = host.querySelector<HTMLElement>('[data-sortable-handle="st:a"]');
    const box = h?.getBoundingClientRect();
    expect(box?.width).toBeGreaterThanOrEqual(44);
    expect(box?.height).toBeGreaterThanOrEqual(44);
  });
});
