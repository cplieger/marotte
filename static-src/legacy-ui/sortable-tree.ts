// A tree of rows and groups the user reorders and nests: a pointer drag on a row's handle, the
// Alt+Arrow keys on it, or the Move to… menu of every drop slot (WCAG 2.2 SC 2.5.7). The model in
// `sortable-tree-model.ts` decides each move, the consumer's `refuse` its shape rules.

import { el, patch, reconcile } from "@cplieger/reactive";

import { SCROLL_SETTLED_MS, caughtFling, watchForFlings } from "../context-hold.js";
import { showContextMenu } from "../context-menu.js";
import { iconEl } from "../icon-el.js";
import { ICON_CIRCLE_X_UI, ICON_GRIP_UI } from "../icons.js";
import { exceedsSlop, pointerDragActivation } from "../tabs-drag.js";

import { announce } from "./announce.js";
import { focusOptions } from "./scripted-focus.js";
import {
  indent,
  makeGroup,
  moveDown,
  moveTo,
  moveUp,
  outdent,
  slotsFor,
} from "./sortable-tree-model.js";
import type {
  Landing,
  MakeGroup,
  Outcome,
  Refuse,
  Slot,
  Tree,
  TreeGroup,
  TreeNode,
} from "./sortable-tree-model.js";

export interface SortableTreeOptions {
  readonly tree: Tree;
  readonly refuse: Refuse;
  readonly makeGroup: MakeGroup;
  /** The deepest group's depth, the root at 0. Tooltips, group names and announcements count
   *  levels from 1, the root's, to `maxDepth + 1`. */
  readonly maxDepth: number;
  /** Called with the new tree after every accepted move. */
  readonly onChange: (tree: Tree) => void;
  /** Draws a node's content beside its handle, the root's children at depth 1; the label by
   *  default. The handle keeps the label as its name. Called when the node or its depth changes,
   *  and patched into what was drawn (`@cplieger/reactive` `patch`) so focus and an open
   *  disclosure stay: give handlers as `el()` `on*` props. */
  readonly renderContent?: (node: TreeNode, depth: number) => Node;
  /** Draws what ends a group, after its members and outside the drop slots, the root at depth 0.
   *  Called and patched as `renderContent` is. */
  readonly renderGroupEnd?: (group: TreeGroup, depth: number) => Node | null;
}

type MoveDirection = "up" | "down" | "indent" | "outdent";

export interface SortableTree {
  /** Opens the Move to… menu for the node `id` at a viewport point. */
  openMoveTo(id: string, at: { readonly x: number; readonly y: number }): void;
  /** Moves the node `id` as its move key does, with the same focus and announcement. */
  move(id: string, direction: MoveDirection): void;
  /** Draws a tree changed outside the list, keeping focus on the focused handle. */
  update(tree: Tree): void;
  dispose(): void;
}

interface Drawn {
  node: TreeNode;
  depth: number;
  readonly el: HTMLElement;
  readonly head: HTMLElement;
  readonly children: HTMLElement;
}

interface Press {
  readonly id: string;
  readonly pointerId: number;
  readonly x: number;
  readonly y: number;
  readonly rule: ReturnType<typeof pointerDragActivation>;
  held: boolean;
  timer: ReturnType<typeof setTimeout> | null;
}

type Target =
  | { readonly kind: "slot"; readonly el: HTMLElement; readonly slot: Slot }
  | { readonly kind: "centre"; readonly el: HTMLElement; readonly outcome: Outcome };

interface Drag {
  readonly id: string;
  readonly pointerId: number;
  readonly slots: readonly { readonly el: HTMLElement; readonly slot: Slot }[];
  readonly lifted: HTMLElement;
  readonly scroller: HTMLElement;
  target: Target | null;
  x: number;
  y: number;
  frame: number;
}

const MOVE_KEYS = "Alt+ArrowUp Alt+ArrowDown Alt+ArrowRight Alt+ArrowLeft";

const KEY_DIRECTIONS: Readonly<Record<string, MoveDirection>> = {
  ArrowUp: "up",
  ArrowDown: "down",
  ArrowRight: "indent",
  ArrowLeft: "outdent",
};

/** How near the top or bottom of what is seen of the list's scroller, in px, a drag scrolls it. */
const EDGE_PX = 32;
/** The scroll per frame, in px, with the pointer at or past that edge. */
const EDGE_SPEED = 14;

const reducedMotion = (): boolean => window.matchMedia("(prefers-reduced-motion: reduce)").matches;

function findNode(g: TreeGroup, id: string): TreeNode | null {
  for (const c of g.children) {
    if (c.id === id) {
      return c;
    }
    const inner = c.kind === "group" ? findNode(c, id) : null;
    if (inner !== null) {
      return inner;
    }
  }
  return null;
}

/** `el` or the nearest box around it that scrolls now, else the page. */
function scrollerOf(el: Element): HTMLElement {
  for (let at: Element | null = el; at !== null; at = at.parentElement) {
    const y = getComputedStyle(at).overflowY;
    if (
      at instanceof HTMLElement &&
      (y === "auto" || y === "scroll") &&
      at.scrollHeight > at.clientHeight
    ) {
      return at;
    }
  }
  const page = document.scrollingElement;
  return page instanceof HTMLElement ? page : document.documentElement;
}

/** The band of the viewport where `scroller`'s content is seen, cut to the visual viewport. */
function seenOf(scroller: HTMLElement): { readonly top: number; readonly bottom: number } {
  const vv = window.visualViewport;
  const top = vv?.offsetTop ?? 0;
  const bottom = top + (vv?.height ?? innerHeight);
  if (scroller === document.scrollingElement) {
    return { top, bottom };
  }
  const box = scroller.getBoundingClientRect().top + scroller.clientTop;
  return { top: Math.max(top, box), bottom: Math.min(bottom, box + scroller.clientHeight) };
}

function ids(g: TreeGroup): string[] {
  return g.children.flatMap((c) => [c.id, ...(c.kind === "group" ? ids(c) : [])]);
}

function count(n: number): string {
  return n === 1 ? "1 item" : `${String(n)} items`;
}

/** A consumer's sentence-case reason after a lead: its first letter lowered, unless the second
 *  is a capital too, as in a name such as "CI". */
function afterLead(lead: string, text: string): string {
  const second = text.charAt(1);
  const keep = second !== second.toLowerCase();
  return `${lead}${keep ? text : text.charAt(0).toLowerCase() + text.slice(1)}`;
}

function reason(text: string): HTMLElement {
  return el(
    "span",
    { className: "uip-sortable-reason" },
    iconEl(ICON_CIRCLE_X_UI),
    afterLead("Can't drop here: ", text),
  );
}

/** Puts the chip at the point, on the point's other side when it would leave the viewport's top
 *  or bottom (`data-flip`), and moved in from its sides. */
function placeChip(chip: HTMLElement, x: number, y: number): void {
  const vv = window.visualViewport;
  const top = vv?.offsetTop ?? 0;
  const left = vv?.offsetLeft ?? 0;
  chip.removeAttribute("data-flip");
  chip.style.translate = `${String(x)}px ${String(y)}px`;
  const drawn = chip.getBoundingClientRect();
  if (drawn.top < top || drawn.bottom > top + (vv?.height ?? innerHeight)) {
    chip.setAttribute("data-flip", "");
  }
  const box = chip.getBoundingClientRect();
  const dx = Math.max(left - box.left, Math.min(0, left + (vv?.width ?? innerWidth) - box.right));
  if (dx !== 0) {
    chip.style.translate = `${String(x + dx)}px ${String(y)}px`;
  }
}

export function mountSortableTree(host: HTMLElement, opts: SortableTreeOptions): SortableTree {
  let tree = opts.tree;
  let press: Press | null = null;
  let drag: Drag | null = null;
  let closeMenu: (() => void) | null = null;
  let edgeStepAt = -Infinity;

  const q = (selector: string): HTMLElement | null => host.querySelector<HTMLElement>(selector);
  const nodeEl = (id: string): HTMLElement | null => q(`[data-sortable-node="${CSS.escape(id)}"]`);
  const handleEl = (id: string): HTMLElement | null =>
    q(`[data-sortable-handle="${CSS.escape(id)}"]`);
  const childrenOf = (groupId: string): HTMLElement | null =>
    q(`[data-sortable-group="${CSS.escape(groupId)}"] > [data-sortable-children]`);

  const level = (depth: number): string =>
    `level ${String(depth + 1)} of ${String(opts.maxDepth + 1)}`;

  const drawn = new Map<string, Drawn>();
  const rootList = el("div", { "data-sortable-children": "" });
  const root = el("div", { className: "uip-sortable", role: "group" }, rootList);

  const paint = (d: Drawn, node: TreeNode, depth: number): void => {
    d.node = node;
    d.depth = depth;
    const handle = el("button", {
      type: "button",
      className: "uip-sortable-handle",
      "data-sortable-handle": node.id,
      "aria-label": `Move ${node.label}`,
      "aria-keyshortcuts": MOVE_KEYS,
    });
    handle.append(iconEl(ICON_GRIP_UI));
    patch(d.head, handle, opts.renderContent?.(node, depth) ?? el("span", null, node.label));
    if (node.kind === "group") {
      d.el.setAttribute(
        "aria-label",
        `${node.label}, ${level(depth)}, ${count(node.children.length)}`,
      );
      patch(d.el, d.head, d.children, opts.renderGroupEnd?.(node, depth));
    }
  };

  /** The node's element, the one drawn before when its id and kind are the same, so content the
   *  consumer drew keeps its focus and state across moves. */
  const drawNode = (node: TreeNode, depth: number): HTMLElement => {
    let d = drawn.get(node.id);
    if (d?.node.kind !== node.kind) {
      const head = el("div", { className: "uip-sortable-head" });
      const children = el("div", { "data-sortable-children": "" });
      const item = el(
        "div",
        { className: `uip-sortable-${node.kind}`, "data-sortable-node": node.id },
        head,
      );
      if (node.kind === "group") {
        item.dataset["sortableGroup"] = node.id;
        item.setAttribute("role", "group");
        item.append(children);
      }
      d = { node, depth, el: item, head, children };
      drawn.set(node.id, d);
    } else if (d.node === node && d.depth === depth) {
      return d.el;
    }
    paint(d, node, depth);
    if (node.kind === "group") {
      placeChildren(d.children, node, depth);
    }
    return d.el;
  };

  const placeChildren = (list: HTMLElement, g: TreeGroup, depth: number): void => {
    reconcile(list, g.children, {
      key: (c) => `${c.kind}:${c.id}`,
      mount: (c) => drawNode(c, depth + 1),
      update: (_, c) => {
        drawNode(c, depth + 1);
      },
    });
  };

  const draw = (): void => {
    root.dataset["sortableGroup"] = tree.id;
    root.setAttribute("aria-label", tree.label);
    placeChildren(rootList, tree, 0);
    patch(root, rootList, opts.renderGroupEnd?.(tree, 0));
    const live = new Set(ids(tree));
    for (const id of drawn.keys()) {
      if (!live.has(id)) {
        drawn.delete(id);
      }
    }
  };

  /** Where `id` landed in `tree`, the tree before the move being `old`. */
  const where = (id: string, old: Tree, at: Landing): string => {
    const label = findNode(old, id)?.label ?? id;
    const g = at.parentId === tree.id ? tree : findNode(tree, at.parentId);
    const members = g?.kind === "group" ? g.children : [];
    const isNew = at.parentId !== old.id && findNode(old, at.parentId) === null;
    const other = members.find((c) => c.id !== id);
    if (isNew && other !== undefined) {
      return `${label} grouped with “${other.label}”, ${level(at.depth)}`;
    }
    const before = members[at.index - 1];
    const spot =
      before === undefined
        ? `to the top of “${g?.label ?? at.parentId}”`
        : `after “${before.label}”`;
    return `${label} moved ${spot}, ${level(at.depth)}`;
  };

  const focusHandle = (id: string): void => {
    const h = handleEl(id);
    h?.focus(focusOptions(h));
  };

  /** Slides the node from where it was drawn before the move to where it is now. */
  const settle = (node: HTMLElement, from: DOMRect): void => {
    const to = node.getBoundingClientRect();
    const dx = from.left - to.left;
    const dy = from.top - to.top;
    if (reducedMotion() || (dx === 0 && dy === 0)) {
      return;
    }
    node.style.transform = `translate(${String(dx)}px, ${String(dy)}px)`;
    node.getBoundingClientRect();
    node.classList.add("uip-sortable-settling");
    node.style.transform = "";
    const done = (): void => {
      node.classList.remove("uip-sortable-settling");
    };
    node.addEventListener("transitionend", done, { once: true });
    node.addEventListener("transitioncancel", done, { once: true });
  };

  const land = (id: string, outcome: Outcome): void => {
    if (outcome.kind === "refused") {
      focusHandle(id);
      announce(afterLead("Can't move here: ", outcome.reason));
      return;
    }
    const old = tree;
    const from = nodeEl(id)?.getBoundingClientRect();
    tree = outcome.tree;
    draw();
    const moved = nodeEl(id);
    if (moved !== null && from !== undefined) {
      settle(moved, from);
    }
    focusHandle(id);
    opts.onChange(tree);
    announce(where(id, old, outcome.at));
  };

  const directed = (id: string, direction: MoveDirection): Outcome => {
    switch (direction) {
      case "up":
        return moveUp(tree, id, opts.refuse);
      case "down":
        return moveDown(tree, id, opts.refuse);
      case "indent":
        return indent(tree, id, opts.refuse, opts.makeGroup);
      case "outdent":
        return outdent(tree, id, opts.refuse);
    }
  };

  const onKeyDown = (e: KeyboardEvent): void => {
    const h =
      e.target instanceof HTMLElement
        ? e.target.closest<HTMLElement>("[data-sortable-handle]")
        : null;
    const id = h?.dataset["sortableHandle"];
    if (!e.altKey || drag !== null || id === undefined) {
      return;
    }
    const direction = KEY_DIRECTIONS[e.key];
    if (direction !== undefined) {
      e.preventDefault();
      land(id, directed(id, direction));
    }
  };

  const drawSlots = (movingId: string): { el: HTMLElement; slot: Slot }[] =>
    slotsFor(tree, movingId, opts.refuse).map((slot) => {
      const s = el("div", {
        className: "uip-sortable-slot",
        "aria-hidden": "true",
        "data-sortable-slot": "",
        "data-slot-parent": slot.parentId,
        "data-slot-index": String(slot.index),
        "data-uip-tooltip": level(slot.depth),
      });
      const list = childrenOf(slot.parentId);
      // `slot.index` counts the group's children without the moving node, which is still drawn.
      const kids = [...(list?.children ?? [])].filter(
        (c) =>
          c instanceof HTMLElement &&
          c.dataset["sortableNode"] !== undefined &&
          c.dataset["sortableNode"] !== movingId,
      );
      list?.insertBefore(s, kids[slot.index] ?? null);
      return { el: s, slot };
    });

  const clearTarget = (d: Drag): void => {
    d.lifted.querySelector(".uip-sortable-reason")?.remove();
    const t = d.target;
    d.target = null;
    if (t === null) {
      return;
    }
    t.el.removeAttribute("data-active");
    t.el.removeAttribute("data-refused");
    t.el.removeAttribute("data-drop-centre");
    t.el.querySelector(":scope > .uip-sortable-refusal")?.remove();
  };

  /** The row whose middle half the point is over, other than the moving node and its members. */
  const centreUnder = (d: Drag, x: number, y: number): HTMLElement | null => {
    const moving = nodeEl(d.id);
    for (const r of host.querySelectorAll<HTMLElement>(".uip-sortable-row")) {
      const head = r.querySelector(".uip-sortable-head")?.getBoundingClientRect();
      if (moving?.contains(r) === false && head !== undefined) {
        const band = head.height / 4;
        if (x >= head.left && x <= head.right && y >= head.top + band && y <= head.bottom - band) {
          return r;
        }
      }
    }
    return null;
  };

  /** The slot nearest the point's y. Slots take no height, so a group's last slot and its
   *  parents' next ones share a y; among those the deepest one starting left of x wins. */
  const nearestSlot = (d: Drag, x: number, y: number): Drag["slots"][number] | null => {
    const measured = d.slots.map((s) => ({ s, box: s.el.getBoundingClientRect() }));
    const least = Math.min(...measured.map((m) => Math.abs(y - m.box.top)));
    const level = measured.filter((m) => Math.abs(y - m.box.top) <= least + 1);
    const under = level.filter((m) => m.box.left <= x);
    const byLeft = (under.length > 0 ? under : level).sort((p, q) => p.box.left - q.box.left);
    return (under.length > 0 ? byLeft.at(-1) : byLeft[0])?.s ?? null;
  };

  const track = (d: Drag, x: number, y: number): void => {
    d.x = x;
    d.y = y;
    retarget(d, x, y);
    placeChip(d.lifted, x, y);
  };

  const retarget = (d: Drag, x: number, y: number): void => {
    const box = host.getBoundingClientRect();
    const own = nodeEl(d.id)?.getBoundingClientRect();
    const overOwn =
      own !== undefined && x >= own.left && x <= own.right && y >= own.top && y <= own.bottom;
    const inside = !overOwn && x >= box.left && x <= box.right && y >= box.top && y <= box.bottom;
    const row = inside ? centreUnder(d, x, y) : null;
    const near = inside && row === null ? nearestSlot(d, x, y) : null;
    if ((row ?? near?.el ?? null) === (d.target?.el ?? null)) {
      return;
    }
    clearTarget(d);
    if (row !== null) {
      const targetId = row.dataset["sortableNode"] ?? "";
      const outcome = makeGroup(tree, d.id, targetId, opts.refuse, opts.makeGroup);
      d.target = { kind: "centre", el: row, outcome };
      row.setAttribute("data-drop-centre", "");
      if (outcome.kind === "refused") {
        row.setAttribute("data-refused", "");
        d.lifted.append(reason(outcome.reason));
      }
      return;
    }
    if (near === null) {
      return;
    }
    d.target = { kind: "slot", ...near };
    near.el.setAttribute("data-active", "");
    if (near.slot.refused !== null) {
      near.el.setAttribute("data-refused", "");
      near.el.append(el("span", { className: "uip-sortable-refusal" }, iconEl(ICON_CIRCLE_X_UI)));
      d.lifted.append(reason(near.slot.refused));
    }
  };

  const endPress = (): void => {
    if (press?.timer != null) {
      clearTimeout(press.timer);
    }
    press = null;
  };

  const endDrag = (): void => {
    if (drag === null) {
      return;
    }
    clearTarget(drag);
    for (const s of drag.slots) {
      s.el.remove();
    }
    cancelAnimationFrame(drag.frame);
    drag.lifted.remove();
    nodeEl(drag.id)?.classList.remove("uip-sortable-dragging");
    drag = null;
  };

  const cancel = (): void => {
    endDrag();
    announce("Move cancelled");
  };

  const startDrag = (p: Press, x: number, y: number): void => {
    const node = nodeEl(p.id);
    const label = findNode(tree, p.id)?.label ?? p.id;
    node?.classList.add("uip-sortable-dragging");
    const lifted = el("div", { className: "uip-sortable-lifted", "aria-hidden": "true" }, label);
    document.body.append(lifted);
    drag = {
      id: p.id,
      pointerId: p.pointerId,
      slots: drawSlots(p.id),
      lifted,
      scroller: scrollerOf(host),
      target: null,
      x,
      y,
      frame: 0,
    };
    track(drag, x, y);
    drag.frame = requestAnimationFrame(edgeScroll);
  };

  // A held touch cannot scroll the page, so a slot out of sight is reached by holding near an edge.
  const edgeScroll = (): void => {
    const d = drag;
    if (d === null) {
      return;
    }
    const { top, bottom } = seenOf(d.scroller);
    const into = d.y < top + EDGE_PX ? d.y - top - EDGE_PX : Math.max(0, d.y - bottom + EDGE_PX);
    if (into !== 0) {
      const before = d.scroller.scrollTop;
      const step = Math.max(-1, Math.min(1, into / EDGE_PX)) * EDGE_SPEED;
      d.scroller.scrollBy({ top: Math.round(step), behavior: "instant" });
      if (d.scroller.scrollTop !== before) {
        edgeStepAt = performance.now();
        track(d, d.x, d.y);
      }
    }
    d.frame = requestAnimationFrame(edgeScroll);
  };

  const drop = (d: Drag): void => {
    const t = d.target;
    endDrag();
    const outcome: Outcome | null =
      t === null
        ? null
        : t.kind === "centre"
          ? t.outcome
          : moveTo(tree, d.id, t.slot.parentId, t.slot.index, opts.refuse);
    if (outcome === null || outcome.kind === "refused") {
      focusHandle(d.id);
      announce(
        outcome === null
          ? "Move cancelled"
          : afterLead("Move cancelled. Can't move here: ", outcome.reason),
      );
      return;
    }
    land(d.id, outcome);
  };

  const onPointerDown = (e: PointerEvent): void => {
    const h =
      e.target instanceof Element ? e.target.closest<HTMLElement>("[data-sortable-handle]") : null;
    const id = h?.dataset["sortableHandle"];
    if (
      press !== null ||
      drag !== null ||
      id === undefined ||
      (e.pointerType === "mouse" && e.button !== 0)
    ) {
      return;
    }
    const rule = pointerDragActivation(e.pointerType);
    // A touch that stops a fling rests on whichever handle the scroll left under it; the list's own
    // edge scroll is no fling.
    const ownScroll = performance.now() - edgeStepAt < SCROLL_SETTLED_MS;
    if (rule.holdMs > 0 && !ownScroll && caughtFling(e)) {
      return;
    }
    const p: Press = {
      id,
      pointerId: e.pointerId,
      x: e.clientX,
      y: e.clientY,
      rule,
      held: false,
      timer: null,
    };
    if (rule.holdMs > 0) {
      p.timer = setTimeout(() => {
        p.held = true;
      }, rule.holdMs);
    }
    press = p;
  };

  // No button held means the release went somewhere the list never heard, such as another window.
  const onPointerMove = (e: PointerEvent): void => {
    if (drag !== null) {
      if (e.pointerId === drag.pointerId) {
        if (e.buttons === 0) {
          cancel();
        } else {
          track(drag, e.clientX, e.clientY);
        }
      }
      return;
    }
    if (press?.pointerId !== e.pointerId) {
      return;
    }
    if (e.buttons === 0) {
      endPress();
      return;
    }
    if (!exceedsSlop(e.clientX - press.x, e.clientY - press.y, press.rule)) {
      return;
    }
    // A touch that travels before its hold is the page's scroll.
    if (press.rule.holdMs > 0 && !press.held) {
      endPress();
      return;
    }
    const p = press;
    endPress();
    startDrag(p, e.clientX, e.clientY);
  };

  const onPointerUp = (e: PointerEvent): void => {
    if (drag?.pointerId === e.pointerId) {
      drop(drag);
    } else if (press?.pointerId === e.pointerId) {
      endPress();
    }
  };

  const onPointerCancel = (e: PointerEvent): void => {
    if (drag?.pointerId === e.pointerId) {
      cancel();
    } else if (press?.pointerId === e.pointerId) {
      endPress();
    }
  };

  const onDocKeyDown = (e: KeyboardEvent): void => {
    if (e.key !== "Escape") {
      return;
    }
    if (drag !== null) {
      e.preventDefault();
      e.stopPropagation();
      cancel();
    }
    endPress();
  };

  const abandon = (): void => {
    endPress();
    if (drag !== null) {
      cancel();
    }
  };

  const onVisibilityChange = (): void => {
    if (document.visibilityState === "hidden") {
      abandon();
    }
  };

  // A held touch drags rather than scrolls the page.
  const onTouchMove = (e: TouchEvent): void => {
    if (drag !== null || press?.held === true) {
      e.preventDefault();
    }
  };

  watchForFlings();
  draw();
  host.replaceChildren(root);
  host.addEventListener("keydown", onKeyDown);
  host.addEventListener("pointerdown", onPointerDown);
  host.addEventListener("touchmove", onTouchMove, { passive: false });
  document.addEventListener("pointermove", onPointerMove, { passive: true });
  document.addEventListener("pointerup", onPointerUp);
  document.addEventListener("pointercancel", onPointerCancel);
  document.addEventListener("keydown", onDocKeyDown, true);
  document.addEventListener("visibilitychange", onVisibilityChange);
  window.addEventListener("blur", abandon);

  return {
    openMoveTo(id, at) {
      const items = slotsFor(tree, id, opts.refuse).map((slot) => ({
        label: slot.name,
        ...(slot.refused === null ? {} : { disabled: true, description: slot.refused }),
        action: () => {
          land(id, moveTo(tree, id, slot.parentId, slot.index, opts.refuse));
        },
      }));
      const handle = handleEl(id);
      closeMenu = showContextMenu(items, at, handle === null ? undefined : { returnFocus: handle });
    },
    move(id, direction) {
      if (drag !== null) {
        cancel();
      }
      land(id, directed(id, direction));
    },
    update(next) {
      const active = document.activeElement;
      const held = active instanceof HTMLElement && host.contains(active) ? active : null;
      closeMenu?.();
      abandon();
      tree = next;
      draw();
      // A kept element moved to another group lost focus on the way.
      if (held !== null && host.contains(held) && document.activeElement !== held) {
        held.focus(focusOptions(held));
      }
    },
    dispose() {
      closeMenu?.();
      endPress();
      endDrag();
      host.removeEventListener("keydown", onKeyDown);
      host.removeEventListener("pointerdown", onPointerDown);
      host.removeEventListener("touchmove", onTouchMove);
      document.removeEventListener("pointermove", onPointerMove);
      document.removeEventListener("pointerup", onPointerUp);
      document.removeEventListener("pointercancel", onPointerCancel);
      document.removeEventListener("keydown", onDocKeyDown, true);
      document.removeEventListener("visibilitychange", onVisibilityChange);
      window.removeEventListener("blur", abandon);
      drawn.clear();
      host.replaceChildren();
    },
  };
}
