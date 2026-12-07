// A mouse drag on a handle: the 5 px slop, the drop slots it draws and the releases that cancel.
// Synthetic pointer events on a real layout; the list follows the pointer from `document`.
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { mountAppCSS } from "../__test-helpers__/css-rules.js";
import { until } from "../__test-helpers__/until.js";

import { _resetForTest as resetAnnounce, mountLiveRegions } from "./announce.js";
import { mountSortableTree } from "./sortable-tree.js";
import type { SortableTree } from "./sortable-tree.js";
import type { Tree } from "./sortable-tree-model.js";

import { TWO_EVENTS, fixture, make, refuse } from "./__test-helpers__/sortable-tree-fixture.js";

let host: HTMLElement;
let list: SortableTree;
let releaseRegions: () => void = () => undefined;
const onChange = vi.fn<(tree: Tree) => void>();

let appCSS: HTMLStyleElement;
beforeAll(() => {
  appCSS = mountAppCSS();
});
afterAll(() => {
  appCSS.remove();
});

beforeEach(() => {
  releaseRegions = mountLiveRegions(document.body);
  host = document.createElement("div");
  host.style.cssText = "position:absolute;top:0;left:0;inline-size:30rem";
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
  releaseRegions();
  resetAnnounce();
});

function handle(id: string): HTMLElement {
  const h = host.querySelector<HTMLElement>(`[data-sortable-handle="${id}"]`);
  if (h === null) {
    throw new Error(`no handle for ${id}`);
  }
  return h;
}

function childIds(groupId: string): string[] {
  const g = host.querySelector(`[data-sortable-group="${groupId}"]`);
  return [
    ...(g?.querySelectorAll(":scope > [data-sortable-children] > [data-sortable-node]") ?? []),
  ].map((n) => (n as HTMLElement).dataset["sortableNode"] ?? "");
}

function ptr(type: string, x: number, y: number, buttons: number): PointerEvent {
  return new PointerEvent(type, {
    clientX: x,
    clientY: y,
    buttons,
    button: 0,
    pointerId: 1,
    pointerType: "mouse",
    isPrimary: true,
    bubbles: true,
    cancelable: true,
  });
}

/** Press `id`'s handle at its centre and return that point. */
function press(id: string): { x: number; y: number } {
  const box = handle(id).getBoundingClientRect();
  const at = { x: box.x + box.width / 2, y: box.y + box.height / 2 };
  handle(id).dispatchEvent(ptr("pointerdown", at.x, at.y, 1));
  return at;
}

function moveTo(x: number, y: number): void {
  document.dispatchEvent(ptr("pointermove", x, y, 1));
}

function release(x: number, y: number): void {
  document.dispatchEvent(ptr("pointerup", x, y, 0));
}

const dragging = (): Element | null =>
  host.querySelector("[data-sortable-node].uip-sortable-dragging");

function slot(parentId: string, index: number): HTMLElement {
  const s = document.querySelector<HTMLElement>(
    `[data-sortable-slot][data-slot-parent="${parentId}"][data-slot-index="${String(index)}"]`,
  );
  if (s === null) {
    throw new Error(`no slot at ${parentId}[${String(index)}]`);
  }
  return s;
}

function centre(el: HTMLElement): { x: number; y: number } {
  const box = el.getBoundingClientRect();
  return { x: box.x + box.width / 2, y: box.y + box.height / 2 };
}

async function expectAnnounced(expected: string): Promise<void> {
  const live = (): string =>
    document.querySelector('[role="status"][aria-live="polite"]')?.textContent ?? "";
  await until(() => live() === expected, `the live region to read "${expected}"`, {
    detail: () => `it reads "${live()}"`,
  });
  expect(live()).toBe(expected);
}

describe("the mouse slop", () => {
  it("a 4 px move is no drag", () => {
    const at = press("st:a");
    moveTo(at.x + 4, at.y);
    expect(dragging()).toBeNull();
    expect(document.querySelector("[data-sortable-slot]")).toBeNull();
  });

  it("a 5 px move is still no drag", () => {
    const at = press("st:a");
    moveTo(at.x + 5, at.y);
    expect(dragging()).toBeNull();
  });

  it("a 6 px move starts the drag", () => {
    const at = press("st:a");
    moveTo(at.x + 6, at.y);
    expect(dragging()?.getAttribute("data-sortable-node")).toBe("st:a");
  });
});

describe("the drop slots", () => {
  it("are drawn while dragging, each naming its depth in its tooltip", () => {
    const at = press("st:z");
    moveTo(at.x, at.y + 20);
    expect(slot("and:root", 0).dataset["uipTooltip"]).toBe("level 1 of 5");
    expect(slot("and:2", 0).dataset["uipTooltip"]).toBe("level 3 of 5");
    expect(slot("and:4", 0).dataset["uipTooltip"]).toBe("level 5 of 5");
  });

  it("a release on an allowed slot moves the row there", async () => {
    const at = press("st:z");
    moveTo(at.x, at.y + 20);
    const target = centre(slot("and:2", 0));
    moveTo(target.x, target.y);
    release(target.x, target.y);
    expect(childIds("and:2")).toEqual(["st:z", "st:c", "or:3"]);
    expect(onChange).toHaveBeenCalledOnce();
    expect(document.querySelector("[data-sortable-slot]")).toBeNull();
    await expectAnnounced("st:z moved to the top of “and:2”, level 3 of 5");
  });

  it("a refused slot under the pointer shows its reason, and a release there cancels", async () => {
    const at = press("ev:ci");
    moveTo(at.x, at.y - 20);
    const refused = slot("and:root", 0);
    const target = centre(refused);
    moveTo(target.x, target.y);
    expect(refused.hasAttribute("data-refused")).toBe(true);
    expect(refused.textContent).toContain(TWO_EVENTS);
    expect(refused.querySelector("svg")).not.toBeNull();
    release(target.x, target.y);
    expect(childIds("or:ev")).toEqual(["ev:ci", "ev:rel"]);
    expect(onChange).not.toHaveBeenCalled();
    expect(dragging()).toBeNull();
    await expectAnnounced(`Move cancelled. Can't move here: ${TWO_EVENTS}`);
  });
});

describe("the layout while dragging", () => {
  const top = (id: string): number =>
    host.querySelector(`[data-sortable-node="${id}"]`)?.getBoundingClientRect().top ?? NaN;

  it("starting a drag adds no height and moves no row", () => {
    const height = host.getBoundingClientRect().height;
    const last = top("st:t11");
    const at = press("st:z");
    moveTo(at.x, at.y + 20);
    expect(dragging()).not.toBeNull();
    expect(host.getBoundingClientRect().height).toBe(height);
    expect(top("st:t11")).toBe(last);
  });

  it("a refused slot's reason lies over the list and moves no row", () => {
    const below = top("st:overage");
    const at = press("ev:ci");
    moveTo(at.x, at.y - 20);
    const refused = slot("and:root", 0);
    const target = centre(refused);
    moveTo(target.x, target.y);
    expect(refused.textContent).toBe(`Can't drop here: ${TWO_EVENTS}`);
    expect(top("st:overage")).toBe(below);
  });

  it("at a group's closing edge the pointer's x picks the level", () => {
    const at = press("st:z");
    moveTo(at.x, at.y - 20);
    const inner = slot("and:4", 1).getBoundingClientRect();
    const outer = slot("or:1", 3).getBoundingClientRect();
    expect(inner.top).toBe(outer.top);
    const active = (): HTMLElement | null =>
      document.querySelector<HTMLElement>("[data-sortable-slot][data-active]");
    // One pixel up: st:z itself starts at that edge, and a point over the moving row is no target.
    moveTo(inner.left + 2, inner.top - 1);
    expect(active()).toBe(slot("and:4", 1));
    moveTo(outer.left + 2, outer.top - 1);
    expect(active()).toBe(slot("or:1", 3));
  });

  it("the lifted chip sits off the pointer", () => {
    const at = press("st:z");
    const point = { x: at.x + 40, y: at.y + 20 };
    moveTo(point.x, point.y);
    const chip = document.querySelector(".uip-sortable-lifted")?.getBoundingClientRect();
    expect(chip?.left).toBeGreaterThan(point.x);
    expect(chip?.top).toBeGreaterThan(point.y);
  });
});

describe("a drop on a row's centre", () => {
  function head(id: string): DOMRect {
    const h = host.querySelector(`[data-sortable-node="${id}"] > .uip-sortable-head`);
    if (h === null) {
      throw new Error(`no head for ${id}`);
    }
    return h.getBoundingClientRect();
  }

  it("makes a group of the two and keeps focus on the moved handle", () => {
    const at = press("st:z");
    moveTo(at.x, at.y - 20);
    const box = head("st:overage");
    const y = box.top + box.height / 2;
    moveTo(at.x, y);
    expect(
      host.querySelector('[data-sortable-node="st:overage"]')?.hasAttribute("data-drop-centre"),
    ).toBe(true);
    release(at.x, y);
    expect(childIds("and:new-st:overage-st:z")).toEqual(["st:overage", "st:z"]);
    expect(onChange).toHaveBeenCalledOnce();
    expect(document.activeElement).toBe(handle("st:z"));
  });

  it("a point in the head's top quarter is a slot, not the centre", () => {
    const at = press("st:z");
    moveTo(at.x, at.y - 20);
    moveTo(at.x, head("st:overage").top + 1);
    expect(
      host.querySelector('[data-sortable-node="st:overage"]')?.hasAttribute("data-drop-centre"),
    ).toBe(false);
    expect(document.querySelector("[data-sortable-slot][data-active]")).not.toBeNull();
  });
});

describe("a release back over the moving row", () => {
  it("cancels and leaves the list as it was", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    const own = centre(
      host.querySelector<HTMLElement>('[data-sortable-node="st:a"] > .uip-sortable-head') ??
        handle("st:a"),
    );
    moveTo(at.x, own.y);
    release(at.x, own.y);
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    expect(onChange).not.toHaveBeenCalled();
    await expectAnnounced("Move cancelled");
  });
});

describe("an update during a drag", () => {
  it("cancels the drag, so the release that follows moves nothing", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    list.update(fixture());
    expect(dragging()).toBeNull();
    expect(document.querySelector("[data-sortable-slot], .uip-sortable-lifted")).toBeNull();
    release(at.x, at.y + 60);
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    expect(onChange).not.toHaveBeenCalled();
    await expectAnnounced("Move cancelled");
  });
});

describe("a release outside the list", () => {
  it("cancels and puts the row back", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 20);
    const below = host.getBoundingClientRect().bottom + 200;
    moveTo(at.x, below);
    release(at.x, below);
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    expect(onChange).not.toHaveBeenCalled();
    expect(dragging()).toBeNull();
    await expectAnnounced("Move cancelled");
  });
});
