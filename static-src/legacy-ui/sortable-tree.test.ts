import { el } from "@cplieger/reactive";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { mountAppCSS } from "../__test-helpers__/css-rules.js";
import { until } from "../__test-helpers__/until.js";

import { _resetForTest as resetAnnounce, mountLiveRegions } from "./announce.js";
import { mountSortableTree } from "./sortable-tree.js";
import type { SortableTree } from "./sortable-tree.js";
import type { Tree } from "./sortable-tree-model.js";

import {
  TWO_EVENTS,
  TWO_EVENTS_AFTER_LEAD,
  fixture,
  make,
  refuse,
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
  list.dispose();
  host.remove();
  document.querySelectorAll('[role="menu"]').forEach((m) => {
    m.remove();
  });
  releaseRegions();
  resetAnnounce();
  vi.unstubAllGlobals();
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
  if (g === null) {
    throw new Error(`no group ${groupId}`);
  }
  return [...g.querySelectorAll(":scope > [data-sortable-children] > [data-sortable-node]")].map(
    (n) => (n as HTMLElement).dataset["sortableNode"] ?? "",
  );
}

function press(id: string, key: string): void {
  const h = handle(id);
  h.focus();
  h.dispatchEvent(
    new KeyboardEvent("keydown", { key, altKey: true, bubbles: true, cancelable: true }),
  );
}

async function expectAnnounced(expected: string): Promise<void> {
  const live = (): string =>
    document.querySelector('[role="status"][aria-live="polite"]')?.textContent ?? "";
  await until(() => live() === expected, `the live region to read "${expected}"`, {
    detail: () => `it reads "${live()}"`,
  });
  expect(live()).toBe(expected);
}

describe("the move keys on a handle", () => {
  it("Alt+ArrowDown moves the row, keeps focus on its handle and announces where it went", async () => {
    press("st:a", "ArrowDown");
    expect(childIds("or:1")).toEqual(["st:b", "st:a", "and:2"]);
    expect(document.activeElement).toBe(handle("st:a"));
    expect(onChange).toHaveBeenCalledOnce();
    await expectAnnounced("st:a moved after “st:b”, level 2 of 5");
  });

  it("Alt+ArrowRight under a row groups the two and names the level", async () => {
    press("st:overage", "ArrowRight");
    expect(childIds("and:root")).not.toContain("st:overage");
    expect(document.activeElement).toBe(handle("st:overage"));
    await expectAnnounced("st:overage grouped with “ev:pr”, level 2 of 5");
  });

  it("Alt+ArrowRight under a group moves into it and names the row it follows", async () => {
    press("st:z", "ArrowRight");
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2", "st:z"]);
    await expectAnnounced("st:z moved after “and:2”, level 2 of 5");
  });

  it("Alt+ArrowLeft outdents to the level above", async () => {
    press("st:c", "ArrowLeft");
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2", "st:c"]);
    expect(document.activeElement).toBe(handle("st:c"));
    await expectAnnounced("st:c moved after “and:2”, level 2 of 5");
  });

  it("a move out to the root names the root's level", async () => {
    press("st:a", "ArrowLeft");
    expect(childIds("and:root")).toContain("st:a");
    await expectAnnounced("st:a moved after “or:1”, level 1 of 5");
  });

  it("a refused move moves nothing and says why", async () => {
    press("ev:ci", "ArrowLeft");
    expect(childIds("or:ev")).toEqual(["ev:ci", "ev:rel"]);
    expect(onChange).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(handle("ev:ci"));
    await expectAnnounced(`Can't move here: ${TWO_EVENTS_AFTER_LEAD}`);
  });

  it("a refusal that starts with a name keeps its capital after the lead", async () => {
    list.dispose();
    list = mountSortableTree(host, {
      tree: fixture(),
      refuse: () => "CI runs one at a time",
      makeGroup: make,
      maxDepth: 4,
      onChange,
    });
    press("st:a", "ArrowDown");
    await expectAnnounced("Can't move here: CI runs one at a time");
  });

  it("an arrow without Alt moves nothing", () => {
    const h = handle("st:a");
    h.focus();
    h.dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowDown", bubbles: true }));
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    expect(onChange).not.toHaveBeenCalled();
  });
});

describe("Move to…", () => {
  function menuItems(): HTMLElement[] {
    return [...document.querySelectorAll<HTMLElement>('[role="menu"] [role="menuitem"]')];
  }

  it("lists every slot by name, the refused ones disabled with their reason", () => {
    list.openMoveTo("ev:ci", { x: 10, y: 10 });
    const items = menuItems();
    expect(items.length).toBeGreaterThan(0);
    const top = items.find((i) => i.textContent.startsWith("Top of “and:root”"));
    expect(top?.getAttribute("aria-disabled")).toBe("true");
    const descId = top?.getAttribute("aria-describedby") ?? "";
    expect(document.getElementById(descId)?.textContent).toBe(TWO_EVENTS);
    const allowed = items.find((i) => i.textContent.startsWith("After “ev:rel”"));
    expect(allowed?.hasAttribute("aria-disabled")).toBe(false);
  });

  it("choosing a slot moves the row there, focuses its handle and announces", async () => {
    list.openMoveTo("st:z", { x: 10, y: 10 });
    const target = menuItems().find((i) => i.textContent.startsWith("Top of “and:2”"));
    target?.click();
    expect(childIds("and:2")).toEqual(["st:z", "st:c", "or:3"]);
    expect(document.activeElement).toBe(handle("st:z"));
    await expectAnnounced("st:z moved to the top of “and:2”, level 3 of 5");
  });
});

describe("an open Move to… menu", () => {
  const menu = (): Element | null => document.querySelector('[role="menu"]');

  it("closes on update()", () => {
    list.openMoveTo("st:z", { x: 10, y: 10 });
    expect(menu()).not.toBeNull();
    list.update(fixture());
    expect(menu()).toBeNull();
  });

  it("closes on dispose()", () => {
    list.openMoveTo("st:z", { x: 10, y: 10 });
    list.dispose();
    expect(menu()).toBeNull();
  });
});

describe("cancelling a drag", () => {
  it("Escape puts the row back and announces Move cancelled", async () => {
    const h = handle("st:a");
    const box = h.getBoundingClientRect();
    const at = {
      clientX: box.x + 2,
      clientY: box.y + 2,
      pointerId: 1,
      pointerType: "mouse",
      bubbles: true,
    };
    h.dispatchEvent(new PointerEvent("pointerdown", { ...at, button: 0, buttons: 1 }));
    h.dispatchEvent(
      new PointerEvent("pointermove", { ...at, clientY: at.clientY + 40, buttons: 1 }),
    );
    expect(host.querySelector("[data-sortable-node].uip-sortable-dragging")).not.toBeNull();
    document.dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true }));
    expect(host.querySelector(".uip-sortable-dragging")).toBeNull();
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
    expect(onChange).not.toHaveBeenCalled();
    await expectAnnounced("Move cancelled");
  });
});

describe("the settle motion", () => {
  function transformTransitions(id: string): Animation[] {
    const node = host.querySelector(`[data-sortable-node="${id}"]`);
    return (node?.getAnimations() ?? []).filter(
      (a) => a instanceof CSSTransition && a.transitionProperty === "transform",
    );
  }

  it("a moved row slides to its new place", () => {
    press("st:a", "ArrowDown");
    expect(transformTransitions("st:a").length).toBeGreaterThan(0);
  });

  it("under reduced motion it lands at once", () => {
    vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("reduce"), media: q }));
    press("st:a", "ArrowDown");
    expect(childIds("or:1")).toEqual(["st:b", "st:a", "and:2"]);
    expect(transformTransitions("st:a")).toEqual([]);
  });
});

describe("the consumer's hooks", () => {
  it("renderContent draws each item's content beside its handle, kept across a move", () => {
    list.dispose();
    list = mountSortableTree(host, {
      tree: fixture(),
      refuse,
      makeGroup: make,
      maxDepth: 4,
      onChange,
      renderContent: (node, depth) => {
        const s = document.createElement("span");
        s.dataset["content"] = `${node.id}@${String(depth)}`;
        return s;
      },
    });
    const content = (id: string): string | undefined =>
      host.querySelector<HTMLElement>(`[data-sortable-node="${id}"] [data-content]`)?.dataset[
        "content"
      ];
    expect(content("st:a")).toBe("st:a@2");
    expect(content("or:1")).toBe("or:1@1");
    press("st:a", "ArrowDown");
    expect(content("st:a")).toBe("st:a@2");
    expect(handle("st:a").getAttribute("aria-label")).toBe("Move st:a");
  });

  it("update() draws an outside change and keeps focus on the focused handle", () => {
    handle("st:b").focus();
    const next = fixture();
    const or1 = next.children[2];
    if (or1?.kind !== "group") {
      throw new Error("fixture changed");
    }
    list.update({ ...next, children: next.children.with(2, { ...or1, label: "OR" }) });
    const g = host.querySelector('[data-sortable-group="or:1"]');
    expect(g?.getAttribute("aria-label")).toBe("OR, level 2 of 5, 3 items");
    expect(document.activeElement).toBe(handle("st:b"));
    expect(onChange).not.toHaveBeenCalled();
  });

  function remount(extra: Partial<Parameters<typeof mountSortableTree>[1]>): void {
    list.dispose();
    list = mountSortableTree(host, {
      tree: fixture(),
      refuse,
      makeGroup: make,
      maxDepth: 4,
      onChange,
      ...extra,
    });
  }

  it("update() keeps focus on a control the consumer drew, patched to the new tree", () => {
    remount({
      renderContent: (node) => el("button", { type: "button", "data-content": "" }, node.label),
    });
    const button = host.querySelector<HTMLElement>('[data-sortable-node="or:1"] [data-content]');
    button?.focus();
    const next = fixture();
    const or1 = next.children[2];
    if (or1?.kind !== "group") {
      throw new Error("fixture changed");
    }
    list.update({ ...next, children: next.children.with(2, { ...or1, label: "OR" }) });
    expect(document.activeElement).toBe(button);
    expect(button?.textContent).toBe("OR");
  });

  it("an open disclosure in another item survives a move as the same element", () => {
    remount({
      renderContent: (node) => el("details", null, el("summary", null, node.label), "limits"),
    });
    const details = (id: string): HTMLDetailsElement | null =>
      host.querySelector<HTMLDetailsElement>(`[data-sortable-node="${id}"] details`);
    const before = details("st:z");
    if (before === null) {
      throw new Error("no details drawn");
    }
    before.open = true;
    press("st:a", "ArrowDown");
    expect(childIds("or:1")).toEqual(["st:b", "st:a", "and:2"]);
    expect(details("st:z")).toBe(before);
    expect(before.open).toBe(true);
  });

  it("update() keeps focus on a control the consumer drew when its row moves to another group", () => {
    remount({
      renderContent: (node) => el("button", { type: "button", "data-content": "" }, node.label),
    });
    const button = host.querySelector<HTMLElement>('[data-sortable-node="st:a"] [data-content]');
    button?.focus();
    const next = fixture();
    const or1 = next.children[2];
    if (or1?.kind !== "group") {
      throw new Error("fixture changed");
    }
    const [stA, ...rest] = or1.children;
    if (stA === undefined) {
      throw new Error("fixture changed");
    }
    list.update({ ...next, children: [...next.children.with(2, { ...or1, children: rest }), stA] });
    expect(childIds("and:root").at(-1)).toBe("st:a");
    expect(document.activeElement).toBe(button);
  });

  it("a group moved a level keeps its element and names its new level", () => {
    const before = host.querySelector('[data-sortable-group="and:4"]');
    expect(before?.getAttribute("aria-label")).toBe("and:4, level 5 of 5, 1 item");
    press("and:4", "ArrowLeft");
    expect(childIds("and:2")).toEqual(["st:c", "or:3", "and:4"]);
    const after = host.querySelector('[data-sortable-group="and:4"]');
    expect(after).toBe(before);
    expect(after?.getAttribute("aria-label")).toBe("and:4, level 4 of 5, 1 item");
  });

  it("renderGroupEnd draws after a group's last member, kept across a move, with no slot", () => {
    remount({
      renderGroupEnd: (g, depth) =>
        el("button", { type: "button", "data-end": `${g.id}@${String(depth)}` }, "Add"),
    });
    const end = (id: string): Element | null | undefined =>
      host.querySelector(`[data-sortable-group="${id}"]`)?.lastElementChild;
    const or1End = end("or:1");
    expect(or1End?.getAttribute("data-end")).toBe("or:1@1");
    expect(or1End?.previousElementSibling?.hasAttribute("data-sortable-children")).toBe(true);
    expect(end("and:root")?.getAttribute("data-end")).toBe("and:root@0");
    press("st:a", "ArrowDown");
    expect(end("or:1")).toBe(or1End);
    const h = handle("st:z");
    const box = h.getBoundingClientRect();
    const at = { clientX: box.x + 2, clientY: box.y + 2, pointerId: 1, pointerType: "mouse" };
    h.dispatchEvent(
      new PointerEvent("pointerdown", { ...at, button: 0, buttons: 1, bubbles: true }),
    );
    document.dispatchEvent(
      new PointerEvent("pointermove", { ...at, clientY: at.clientY + 40, buttons: 1 }),
    );
    const slots = [...host.querySelectorAll("[data-sortable-slot]")];
    expect(slots.length).toBeGreaterThan(0);
    expect(slots.every((s) => s.parentElement?.hasAttribute("data-sortable-children"))).toBe(true);
    expect(end("or:1")).toBe(or1End);
  });

  it("move() runs a menu move with the move keys' focus and announcement", async () => {
    list.move("st:overage", "indent");
    expect(childIds("and:root")).not.toContain("st:overage");
    expect(document.activeElement).toBe(handle("st:overage"));
    expect(onChange).toHaveBeenCalledOnce();
    await expectAnnounced("st:overage grouped with “ev:pr”, level 2 of 5");
  });
});
