import { el } from "@cplieger/reactive";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

import { mountAppCSS } from "./__test-helpers__/css-rules.js";
import { until } from "./__test-helpers__/until.js";

import { _resetForTest as resetAnnounce, mountLiveRegions } from "./legacy-ui/announce.js";
import { mountSortableTree } from "./sortable-tree.js";
import type { SortableTree } from "./sortable-tree.js";
import type { Tree, TreeGroup } from "./sortable-tree-model.js";

import {
  TOO_DEEP,
  TWO_EVENTS,
  TWO_EVENTS_AFTER_LEAD,
  fixture,
  group,
  make,
  refuse,
  row,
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

describe("moves faster than the live region writes", () => {
  it("two quick moves and an edge refusal read as one message, the success first", async () => {
    const region = document.querySelector('[role="status"][aria-live="polite"]');
    if (region === null) {
      throw new Error("no polite region");
    }
    const written: string[] = [];
    const watch = new MutationObserver(() => {
      if (region.textContent !== "") {
        written.push(region.textContent ?? "");
      }
    });
    watch.observe(region, { childList: true, characterData: true, subtree: true });
    press("st:a", "ArrowDown");
    press("st:a", "ArrowDown");
    press("st:a", "ArrowDown");
    expect(childIds("or:1")).toEqual(["st:b", "and:2", "st:a"]);
    const said = "st:a moved after “and:2”, level 2 of 5. Can't move here: already at the bottom";
    await expectAnnounced(said);
    watch.disconnect();
    expect(written).toEqual([said]);
  });

  it("a move after the last message was written starts a new one", async () => {
    press("st:a", "ArrowDown");
    await expectAnnounced("st:a moved after “st:b”, level 2 of 5");
    press("st:a", "ArrowUp");
    await expectAnnounced("st:a moved to the top of “or:1”, level 2 of 5");
  });
});

describe("modifiers beside Alt", () => {
  it.each([
    ["Ctrl", { ctrlKey: true }],
    ["Shift", { shiftKey: true }],
    ["Meta", { metaKey: true }],
  ])("%s+Alt+ArrowRight moves nothing", (_, mods) => {
    const h = handle("st:overage");
    h.focus();
    h.dispatchEvent(
      new KeyboardEvent("keydown", {
        key: "ArrowRight",
        altKey: true,
        ...mods,
        bubbles: true,
        cancelable: true,
      }),
    );
    expect(childIds("and:root")).toContain("st:overage");
    expect(onChange).not.toHaveBeenCalled();
  });

  it("an Alt+Arrow something else already handled moves nothing", () => {
    const h = handle("st:a");
    h.focus();
    const e = new KeyboardEvent("keydown", {
      key: "ArrowDown",
      altKey: true,
      bubbles: true,
      cancelable: true,
    });
    e.preventDefault();
    h.dispatchEvent(e);
    expect(childIds("or:1")).toEqual(["st:a", "st:b", "and:2"]);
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

  it("a slot the flow's shape refuses is disabled with the state's sentence", () => {
    list.openMoveTo("st:z", { x: 10, y: 10 });
    const top = menuItems().find((i) => i.textContent.startsWith("Top of “or:ev”"));
    expect(top?.getAttribute("aria-disabled")).toBe("true");
    expect(document.getElementById(top?.getAttribute("aria-describedby") ?? "")?.textContent).toBe(
      stateAlone("st:z"),
    );
  });

  it("offers Group with each other row, the refused ones disabled with their reason", () => {
    list.openMoveTo("st:overage", { x: 10, y: 10 });
    const items = menuItems();
    const deep = items.find((i) => i.textContent.startsWith("Group with “st:e”"));
    expect(deep?.getAttribute("aria-disabled")).toBe("true");
    expect(document.getElementById(deep?.getAttribute("aria-describedby") ?? "")?.textContent).toBe(
      TOO_DEEP,
    );
    const a = items.find((i) => i.textContent.startsWith("Group with “st:a”"));
    expect(a?.hasAttribute("aria-disabled")).toBe(false);
    expect(items.some((i) => i.textContent.startsWith("Group with “st:overage”"))).toBe(false);
  });

  it("Group with a row in a full group makes the pair there, as a drop on its centre does", async () => {
    list.openMoveTo("st:z", { x: 10, y: 10 });
    const after = menuItems().find((i) => i.textContent.startsWith("After “st:t3”"));
    expect(after?.getAttribute("aria-disabled")).toBe("true");
    menuItems()
      .find((i) => i.textContent.startsWith("Group with “st:t3”"))
      ?.click();
    expect(childIds("and:twelve")).toHaveLength(12);
    expect(childIds("and:twelve")[3]).toBe("and:new-st:t3-st:z");
    expect(childIds("and:new-st:t3-st:z")).toEqual(["st:t3", "st:z"]);
    expect(onChange).toHaveBeenCalledOnce();
    expect(document.activeElement).toBe(handle("st:z"));
    await expectAnnounced("st:z grouped with “st:t3”, level 3 of 5");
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

  it("closes before a move made while it shows, so its places never go stale", () => {
    list.update(group("and:root", [row("st:a"), row("st:b"), row("st:c"), row("st:d")]));
    list.openMoveTo("st:a", { x: 10, y: 10 });
    list.move("st:c", "up");
    expect(menu()).toBeNull();
    expect(childIds("and:root")).toEqual(["st:a", "st:c", "st:b", "st:d"]);
  });

  it("closes when a key moves focus out of it to the list", () => {
    list.openMoveTo("st:a", { x: 10, y: 10 });
    document.activeElement?.dispatchEvent(
      new KeyboardEvent("keydown", { key: "Tab", bubbles: true }),
    );
    handle("st:c").focus();
    expect(menu()).toBeNull();
    expect(document.activeElement).toBe(handle("st:c"));
  });

  it("is named for the item it moves", () => {
    list.openMoveTo("st:z", { x: 10, y: 10 });
    expect(menu()?.getAttribute("aria-label")).toBe("Move st:z to");
  });

  it("does not open when there is nowhere else to go, and says so at the handle", async () => {
    list.update(group("and:root", [row("ev:pr")]));
    handle("ev:pr").focus();
    list.openMoveTo("ev:pr", { x: 10, y: 10 });
    expect(menu()).toBeNull();
    expect(document.activeElement).toBe(handle("ev:pr"));
    await expectAnnounced("Nowhere else to move ev:pr");
  });

  it("an update() that moves its item to another group leaves focus on the item's handle", () => {
    list.openMoveTo("st:a", { x: 10, y: 10 });
    expect(menu()?.contains(document.activeElement)).toBe(true);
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
    expect(menu()).toBeNull();
    expect(document.activeElement).toBe(handle("st:a"));
  });
});

describe("where a handle says its item is", () => {
  const place = (id: string): string =>
    document.getElementById(handle(id).getAttribute("aria-describedby") ?? "")?.textContent ?? "";
  const twins = (): Tree =>
    group("and:root", [
      {
        kind: "group",
        id: "g1",
        label: "A",
        children: [{ kind: "row", id: "a", label: "x" }, row("p")],
      },
      {
        kind: "group",
        id: "g2",
        label: "B",
        children: [{ kind: "row", id: "b", label: "x" }, row("q")],
      },
      row("m"),
    ]);

  it("names its position, its group and the group's level", () => {
    expect(place("st:a")).toBe("item 1 of 3 in “or:1”, level 2 of 5");
    expect(place("ev:pr")).toBe("item 1 of 6 in “and:root”, level 1 of 5");
    expect(place("st:e")).toBe("item 1 of 1 in “and:4”, level 5 of 5");
  });

  it("follows a move, the siblings that did not move included", () => {
    press("st:a", "ArrowDown");
    expect(place("st:a")).toBe("item 2 of 3 in “or:1”, level 2 of 5");
    expect(place("st:b")).toBe("item 1 of 3 in “or:1”, level 2 of 5");
    expect(place("and:2")).toBe("item 3 of 3 in “or:1”, level 2 of 5");
  });

  it("a move after one of two equal labels names the group it went into", async () => {
    list.update(twins());
    list.openMoveTo("m", { x: 10, y: 10 });
    [...document.querySelectorAll<HTMLElement>('[role="menu"] [role="menuitem"]')]
      .find((i) => i.textContent.startsWith("After “x” in “B”"))
      ?.click();
    expect(childIds("g2")).toEqual(["b", "m", "q"]);
    await expectAnnounced("m moved after “x” in “B”, level 2 of 5");
  });

  it("a grouping with one of two equal labels names the group it was made in", async () => {
    list.update(twins());
    list.openMoveTo("m", { x: 10, y: 10 });
    [...document.querySelectorAll<HTMLElement>('[role="menu"] [role="menuitem"]')]
      .find((i) => i.textContent.startsWith("Group with “x” in “A”"))
      ?.click();
    await expectAnnounced("m grouped with “x” in “A”, level 3 of 5");
  });
});

describe("update() removing the focused item", () => {
  const without = (id: string): Tree => {
    const drop = (g: TreeGroup): TreeGroup => ({
      ...g,
      children: g.children
        .filter((c) => c.id !== id)
        .map((c) => (c.kind === "group" ? drop(c) : c)),
    });
    return drop(fixture());
  };

  it("focuses the previous item's handle", () => {
    handle("st:b").focus();
    list.update(without("st:b"));
    expect(document.activeElement).toBe(handle("st:a"));
  });

  it("with no previous item focuses what ends its group", () => {
    list.dispose();
    list = mountSortableTree(host, {
      tree: fixture(),
      refuse,
      makeGroup: make,
      maxDepth: 4,
      onChange,
      renderGroupEnd: (g) => el("button", { type: "button", "data-end": g.id }, "Add"),
    });
    handle("st:a").focus();
    list.update(without("st:a"));
    expect(document.activeElement?.getAttribute("data-end")).toBe("or:1");
  });

  it("with no previous item and no group end focuses its group's handle", () => {
    handle("st:a").focus();
    list.update(without("st:a"));
    expect(document.activeElement).toBe(handle("or:1"));
  });

  it("first in the list, with no group end, focuses the next item's handle", () => {
    const next = fixture().children[1]?.id ?? "";
    handle("ev:pr").focus();
    list.update(without("ev:pr"));
    expect(document.activeElement).toBe(handle(next));
  });

  it("with every old root item replaced, focuses the first new handle", () => {
    handle("ev:pr").focus();
    list.update(group("and:root", [row("st:new1"), row("st:new2")]));
    expect(document.activeElement).toBe(handle("st:new1"));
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
  it("leaves no listener behind on a row moved again and again", () => {
    const node = host.querySelector<HTMLElement>('[data-sortable-node="st:a"]');
    if (node === null) {
      throw new Error("no st:a");
    }
    const added: string[] = [];
    const removed: string[] = [];
    const add = node.addEventListener.bind(node);
    const remove = node.removeEventListener.bind(node);
    node.addEventListener = (type: string, ...rest: [EventListenerOrEventListenerObject]) => {
      added.push(type);
      add(type, ...rest);
    };
    node.removeEventListener = (type: string, ...rest: [EventListenerOrEventListenerObject]) => {
      removed.push(type);
      remove(type, ...rest);
    };
    for (const key of ["ArrowDown", "ArrowUp", "ArrowDown"]) {
      press("st:a", key);
      node.dispatchEvent(new TransitionEvent("transitionend", { propertyName: "transform" }));
    }
    expect(added.length).toBeGreaterThan(0);
    expect(removed.toSorted()).toEqual(added.toSorted());
    expect(node.classList.contains("uip-sortable-settling")).toBe(false);
  });

  it("a member's own transition ending does not end the row's settle", () => {
    press("st:a", "ArrowDown");
    const node = host.querySelector<HTMLElement>('[data-sortable-node="st:a"]');
    node
      ?.querySelector(".uip-sortable-head")
      ?.dispatchEvent(
        new TransitionEvent("transitionend", { propertyName: "transform", bubbles: true }),
      );
    expect(node?.classList.contains("uip-sortable-settling")).toBe(true);
  });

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
