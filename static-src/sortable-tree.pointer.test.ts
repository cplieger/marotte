// A mouse drag on a handle: the 5 px slop, the drop slots it draws and the releases that cancel.
// Synthetic pointer events on a real layout; the list follows the pointer from `document`.
import { el } from "@cplieger/reactive";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { until } from "./__test-helpers__/until.js";

import { _resetForTest as resetAnnounce, mountLiveRegions } from "./legacy-ui/announce.js";
import { mountSortableTree } from "./sortable-tree.js";
import type { SortableTree } from "./sortable-tree.js";
import type { Tree } from "./sortable-tree-model.js";

import {
  TWO_EVENTS_AFTER_LEAD,
  fixture,
  make,
  refuse,
  stateAlone,
} from "./__test-helpers__/sortable-tree-fixture.js";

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

const chip = (): HTMLElement | null => document.querySelector<HTMLElement>(".uip-sortable-lifted");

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
    expect(chip()?.textContent).toContain(`Can't drop here: ${TWO_EVENTS_AFTER_LEAD}`);
    expect(refused.querySelector("svg")).not.toBeNull();
    release(target.x, target.y);
    expect(childIds("or:ev")).toEqual(["ev:ci", "ev:rel"]);
    expect(onChange).not.toHaveBeenCalled();
    expect(dragging()).toBeNull();
    await expectAnnounced(`Move cancelled. Can't move here: ${TWO_EVENTS_AFTER_LEAD}`);
  });

  it("a state dropped beside an event in an OR is refused by the state's name", async () => {
    const at = press("st:z");
    moveTo(at.x, at.y + 20);
    const refused = slot("or:ev", 1);
    const target = centre(refused);
    moveTo(target.x, target.y);
    expect(chip()?.textContent).toContain(stateAlone("st:z"));
    release(target.x, target.y);
    expect(onChange).not.toHaveBeenCalled();
    await expectAnnounced(`Move cancelled. Can't move here: ${stateAlone("st:z")}`);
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

  it("a refused slot moves no row and draws no reason over the list", () => {
    const below = top("st:overage");
    const at = press("ev:ci");
    moveTo(at.x, at.y - 20);
    const target = centre(slot("and:root", 0));
    moveTo(target.x, target.y);
    expect(top("st:overage")).toBe(below);
    expect(host.querySelector(".uip-sortable-reason")).toBeNull();
  });

  it("a refused slot's reason rides on the chip, its glyph in the handles' column", () => {
    const at = press("ev:ci");
    moveTo(at.x, at.y - 20);
    const refused = slot("and:root", 1);
    const target = centre(refused);
    moveTo(target.x, target.y);
    expect(host.querySelector(".uip-sortable-reason")).toBeNull();
    const reason = chip()?.querySelector(".uip-sortable-reason");
    expect(reason?.textContent).toBe(`Can't drop here: ${TWO_EVENTS_AFTER_LEAD}`);
    expect(reason?.querySelector("svg")).not.toBeNull();
    const glyph = refused.querySelector("svg")?.getBoundingClientRect();
    const content = host
      .querySelector(
        '[data-sortable-node="ev:pr"] > .uip-sortable-head > :not(.uip-sortable-handle)',
      )
      ?.getBoundingClientRect();
    if (glyph === undefined || content === undefined) {
      throw new Error("no glyph or row content drawn");
    }
    expect(glyph.right).toBeLessThanOrEqual(content.left);
  });

  it("the chip and its reason stay inside the viewport at its right edge", () => {
    host.style.cssText = "position:absolute;top:0;right:0;inline-size:30rem";
    const at = press("ev:ci");
    moveTo(at.x, at.y - 20);
    const line = slot("and:root", 1).getBoundingClientRect();
    moveTo(innerWidth - 2, line.top);
    expect(chip()?.textContent).toContain(TWO_EVENTS_AFTER_LEAD);
    const box = chip()?.getBoundingClientRect();
    expect(box?.left).toBeGreaterThanOrEqual(0);
    expect(box?.right).toBeLessThanOrEqual(innerWidth);
  });

  it("over a refused centre the row is outlined and the chip carries the reason", () => {
    const at = press("st:z");
    moveTo(at.x, at.y - 20);
    const h = host.querySelector('[data-sortable-node="st:e"] > .uip-sortable-head');
    const box = h?.getBoundingClientRect();
    if (h === null || box === undefined) {
      throw new Error("no head for st:e");
    }
    moveTo(box.left + box.width / 2, box.top + box.height / 2);
    expect(h.parentElement?.hasAttribute("data-refused")).toBe(true);
    expect(host.querySelector(".uip-sortable-reason")).toBeNull();
    expect(chip()?.textContent).toContain("Can't drop here: groups go 4 levels deep at most");
    expect(getComputedStyle(h).outlineStyle).toBe("dashed");
  });

  it("the dragged row keeps full opacity and draws its label in secondary ink", () => {
    const at = press("st:z");
    moveTo(at.x, at.y + 20);
    const row = dragging();
    if (!(row instanceof HTMLElement)) {
      throw new Error("no dragged row");
    }
    const ink = document.createElement("span");
    ink.style.color = "var(--c-text-secondary)";
    document.body.append(ink);
    const head = row.querySelector(".uip-sortable-head");
    expect(getComputedStyle(row).opacity).toBe("1");
    expect(head === null ? "" : getComputedStyle(head).color).toBe(getComputedStyle(ink).color);
    ink.remove();
  });

  it("a mouse drag across the handle selects no text", () => {
    expect(getComputedStyle(handle("st:a")).userSelect).toBe("none");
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
    const box = chip()?.getBoundingClientRect();
    expect(box?.left).toBeGreaterThan(point.x);
    expect(box?.top).toBeGreaterThan(point.y);
  });

  it("at the viewport's bottom the chip draws above the pointer", () => {
    const at = press("st:z");
    moveTo(at.x, innerHeight - 4);
    const box = chip()?.getBoundingClientRect();
    expect(box?.bottom).toBeLessThan(innerHeight - 4);
    expect(box?.top).toBeGreaterThanOrEqual(0);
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

  it("makes a group of the two, keeps focus on the moved handle and says so", async () => {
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
    await expectAnnounced("st:z grouped with “st:overage”, level 2 of 5");
  });

  it("on a row in a full group makes the pair there, the group still 12", () => {
    host.querySelector('[data-sortable-node="st:t3"]')?.scrollIntoView({ block: "center" });
    press("st:z");
    const box = head("st:t3");
    const x = box.left + box.width / 2;
    const y = box.top + box.height / 2;
    moveTo(x, y);
    release(x, y);
    expect(childIds("and:twelve")).toHaveLength(12);
    expect(childIds("and:new-st:t3-st:z")).toEqual(["st:t3", "st:z"]);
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

describe("a group dragged over its own members", () => {
  it("says a group can't go inside itself, and its release moves nothing and says why", async () => {
    const at = press("or:1");
    const inner = centre(
      host.querySelector<HTMLElement>('[data-sortable-node="st:d"] > .uip-sortable-head') ??
        handle("st:d"),
    );
    moveTo(at.x, at.y + 10);
    moveTo(inner.x, inner.y);
    expect(chip()?.textContent).toContain("Can't drop here: a group can't go inside itself");
    release(inner.x, inner.y);
    expect(onChange).not.toHaveBeenCalled();
    expect(childIds("or:3")).toEqual(["st:d", "and:4"]);
    await expectAnnounced("Move cancelled. Can't move here: a group can't go inside itself");
  });

  it("over its own head it still only cancels", async () => {
    const at = press("or:1");
    moveTo(at.x + 10, at.y);
    expect(chip()?.querySelector(".uip-sortable-reason")).toBeNull();
    release(at.x + 10, at.y);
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

describe("a move() during a drag", () => {
  it("cancels the drag first, then moves the row, and says both", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    list.move("st:a", "down");
    expect(dragging()).toBeNull();
    expect(document.querySelector("[data-sortable-slot], .uip-sortable-lifted")).toBeNull();
    expect(childIds("or:1")).toEqual(["st:b", "st:a", "and:2"]);
    release(at.x, at.y + 60);
    expect(onChange).toHaveBeenCalledOnce();
    await expectAnnounced("Move cancelled. st:a moved after “st:b”, level 2 of 5");
  });
});

describe("a press after a release the list never saw", () => {
  const down = (
    id: string,
    pointerId: number,
    isPrimary: boolean,
    pointerType = "mouse",
  ): { x: number; y: number } => {
    const b = handle(id).getBoundingClientRect();
    const at = { x: b.x + b.width / 2, y: b.y + b.height / 2 };
    handle(id).dispatchEvent(
      new PointerEvent("pointerdown", {
        clientX: at.x,
        clientY: at.y,
        buttons: 1,
        button: 0,
        pointerId,
        pointerType,
        isPrimary,
        bubbles: true,
        cancelable: true,
      }),
    );
    return at;
  };

  it("a new primary pointer ends the stale drag and starts its own", () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    expect(dragging()).not.toBeNull();
    const z = down("st:z", 2, true);
    expect(dragging()).toBeNull();
    document.dispatchEvent(
      new PointerEvent("pointermove", {
        clientX: z.x,
        clientY: z.y + 60,
        buttons: 1,
        pointerId: 2,
        pointerType: "mouse",
        isPrimary: true,
        bubbles: true,
      }),
    );
    expect(dragging()?.getAttribute("data-sortable-node")).toBe("st:z");
  });

  it("a pen's press leaves a mouse drag alone", () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    down("st:z", 2, true, "pen");
    expect(dragging()?.getAttribute("data-sortable-node")).toBe("st:a");
  });

  it("a second finger leaves the drag alone", () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    down("st:z", 2, false);
    expect(dragging()?.getAttribute("data-sortable-node")).toBe("st:a");
  });
});

describe("a release the list never sees", () => {
  it("a move with no button held cancels the drag, and the next release moves nothing", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    document.dispatchEvent(ptr("pointermove", at.x, at.y + 60, 0));
    expect(dragging()).toBeNull();
    release(at.x, at.y + 60);
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    expect(onChange).not.toHaveBeenCalled();
    await expectAnnounced("Move cancelled");
  });

  it("a move with no button held ends the press, so a later move starts no drag", () => {
    const at = press("st:a");
    document.dispatchEvent(ptr("pointermove", at.x + 2, at.y, 0));
    moveTo(at.x, at.y + 60);
    expect(dragging()).toBeNull();
  });

  it("a window blur cancels the drag", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 60);
    window.dispatchEvent(new Event("blur"));
    expect(dragging()).toBeNull();
    expect(document.querySelector("[data-sortable-slot], .uip-sortable-lifted")).toBeNull();
    await expectAnnounced("Move cancelled");
  });

  it("the page going hidden ends the press", () => {
    const at = press("st:a");
    Object.defineProperty(document, "visibilityState", { configurable: true, value: "hidden" });
    try {
      document.dispatchEvent(new Event("visibilitychange"));
    } finally {
      Reflect.deleteProperty(document, "visibilityState");
    }
    moveTo(at.x, at.y + 60);
    expect(dragging()).toBeNull();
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

describe("a release at a point the last move did not reach", () => {
  it("lands on what is under the release", () => {
    const at = press("st:z");
    moveTo(at.x, at.y + 20);
    const early = centre(slot("and:2", 0));
    moveTo(early.x, early.y);
    const late = centre(slot("and:root", 0));
    release(late.x, late.y);
    expect(childIds("and:root")[0]).toBe("st:z");
    expect(childIds("and:2")).toEqual(["st:c", "or:3"]);
    expect(onChange).toHaveBeenCalledOnce();
  });
});

describe("a group end the consumer draws", () => {
  it("is no drop target, so a release on it cancels", async () => {
    list.dispose();
    list = mountSortableTree(host, {
      tree: fixture(),
      refuse,
      makeGroup: make,
      maxDepth: 4,
      onChange,
      renderGroupEnd: (g) => el("button", { type: "button", "data-add": g.id }, "Add"),
    });
    const add = host.querySelector<HTMLElement>('[data-add="or:1"]');
    if (add === null) {
      throw new Error("no Add drawn for or:1");
    }
    const at = press("st:z");
    moveTo(at.x, at.y - 20);
    const point = centre(add);
    moveTo(point.x, point.y);
    expect(document.querySelector("[data-sortable-slot][data-active], [data-drop-centre]")).toBe(
      null,
    );
    release(point.x, point.y);
    expect(onChange).not.toHaveBeenCalled();
    await expectAnnounced("Move cancelled");
  });
});

describe("a list clipped by the box it scrolls in", () => {
  let box: HTMLElement;
  beforeEach(() => {
    box = document.createElement("div");
    box.style.cssText =
      "position:absolute;top:0;left:0;inline-size:32rem;block-size:240px;overflow-y:auto";
    document.body.append(box);
    box.append(host);
  });
  afterEach(() => {
    box.remove();
  });

  const target = (): HTMLElement | null =>
    document.querySelector<HTMLElement>("[data-sortable-slot][data-active], [data-drop-centre]");
  const frames = async (n: number): Promise<void> => {
    for (let i = 0; i < n; i++) {
      await new Promise((resolve) => requestAnimationFrame(resolve));
    }
  };

  it("a scroll under a still pointer retargets, and the release lands on the new target", async () => {
    const at = press("st:a");
    const y = box.getBoundingClientRect().top + 120;
    moveTo(at.x, y);
    const first = target();
    box.scrollTop = 300;
    await until(() => target() !== first, "the target to follow the scroll", {
      detail: () => `scrollTop ${String(box.scrollTop)}`,
    });
    const now = target();
    if (now === null) {
      throw new Error("no target after the scroll");
    }
    const parent = now.dataset["slotParent"];
    const index = Number(now.dataset["slotIndex"]);
    const grouped = now.dataset["sortableNode"];
    release(at.x, y);
    expect(onChange).toHaveBeenCalledOnce();
    const parentOf = (id: string): string | undefined =>
      host
        .querySelector(`[data-sortable-node="${id}"]`)
        ?.parentElement?.closest<HTMLElement>("[data-sortable-group]")?.dataset["sortableGroup"];
    if (parent === undefined) {
      expect(parentOf("st:a")).toBe(parentOf(grouped ?? ""));
    } else {
      expect(childIds(parent)[index]).toBe("st:a");
    }
  });

  it("a release just below the pane cancels, though the list goes on under it", async () => {
    const at = press("st:a");
    moveTo(at.x, box.getBoundingClientRect().top + 120);
    const below = box.getBoundingClientRect().bottom + 10;
    expect(host.getBoundingClientRect().bottom).toBeGreaterThan(below);
    release(at.x, below);
    expect(onChange).not.toHaveBeenCalled();
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    await expectAnnounced("Move cancelled");
  });

  it("a move just below the pane targets nothing hidden", () => {
    const at = press("st:a");
    moveTo(at.x, box.getBoundingClientRect().top + 120);
    moveTo(at.x, box.getBoundingClientRect().bottom + 10);
    expect(target()).toBeNull();
  });

  it("at the bottom edge but beside the pane scrolls nothing", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 20);
    moveTo(box.getBoundingClientRect().right + 20, box.getBoundingClientRect().bottom - 4);
    await frames(5);
    expect(box.scrollTop).toBe(0);
  });
});

describe("a drag near the edge of the box the list scrolls in", () => {
  let box: HTMLElement;
  beforeEach(() => {
    box = document.createElement("div");
    box.style.cssText =
      "position:absolute;top:0;left:0;inline-size:32rem;block-size:240px;overflow-y:auto";
    document.body.append(box);
    box.append(host);
  });
  afterEach(() => {
    box.remove();
  });

  const target = (): HTMLElement | null =>
    document.querySelector<HTMLElement>("[data-sortable-slot][data-active], [data-drop-centre]");
  const frames = async (n: number): Promise<void> => {
    for (let i = 0; i < n; i++) {
      await new Promise((resolve) => requestAnimationFrame(resolve));
    }
  };

  it("held at the bottom edge scrolls the box and targets the slot now under the pointer", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 20);
    const edge = box.getBoundingClientRect().bottom - 4;
    moveTo(at.x, edge);
    const first = target();
    await until(() => box.scrollTop > 80, "the box to scroll", {
      detail: () => `scrollTop ${String(box.scrollTop)}`,
    });
    expect(target()).not.toBeNull();
    expect(target()).not.toBe(first);
  });

  it("held at the top edge scrolls the box back", async () => {
    box.scrollTop = 200;
    const at = press("st:z");
    moveTo(at.x, at.y - 20);
    moveTo(at.x, box.getBoundingClientRect().top + 4);
    await until(() => box.scrollTop < 120, "the box to scroll up", {
      detail: () => `scrollTop ${String(box.scrollTop)}`,
    });
    expect(box.scrollTop).toBeLessThan(120);
  });

  it("away from the edges scrolls nothing", async () => {
    const at = press("st:a");
    moveTo(at.x, box.getBoundingClientRect().top + 120);
    await frames(5);
    expect(box.scrollTop).toBe(0);
  });

  it("stops scrolling once the drag ends", async () => {
    const at = press("st:a");
    moveTo(at.x, at.y + 20);
    const edge = box.getBoundingClientRect().bottom - 4;
    moveTo(at.x, edge);
    await until(() => box.scrollTop > 0, "the box to scroll");
    release(at.x, edge);
    const stopped = box.scrollTop;
    await frames(5);
    expect(box.scrollTop).toBe(stopped);
  });

  it("a drag started in the frame the last one ended steps the box once a frame", async () => {
    let at = press("st:a");
    moveTo(at.x, at.y + 20);
    const edge = box.getBoundingClientRect().bottom - 4;
    moveTo(at.x, edge);
    await until(() => box.scrollTop > 0, "the box to scroll");
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    at = press("st:a");
    moveTo(at.x, at.y + 20);
    moveTo(at.x, edge);
    const from = box.scrollTop;
    await frames(1);
    expect(box.scrollTop - from).toBeGreaterThan(0);
    expect(box.scrollTop - from).toBeLessThanOrEqual(14);
  });

  it("held at the bottom edge of a list that scrolls itself scrolls the list", async () => {
    box.style.blockSize = "auto";
    host.style.cssText = "block-size:240px;overflow-y:auto";
    const at = press("st:a");
    moveTo(at.x, at.y + 20);
    moveTo(at.x, host.getBoundingClientRect().bottom - 4);
    await until(() => host.scrollTop > 80, "the list to scroll", {
      detail: () => `scrollTop ${String(host.scrollTop)}`,
    });
    expect(host.scrollTop).toBeGreaterThan(80);
  });
});
