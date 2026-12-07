// A tree of rows and groups the user reorders and nests: a pointer drag on a row's handle, the
// Alt+Arrow keys on it, or the Move to… menu of every drop slot (WCAG 2.2 SC 2.5.7). The model in
// `sortable-tree-model.ts` decides each move, the consumer's `refuse` its shape rules.

import { el } from "@cplieger/reactive";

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
   *  default. The handle keeps the label as its name. */
  readonly renderContent?: (node: TreeNode, depth: number) => Node;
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
  target: Target | null;
}

const MOVE_KEYS = "Alt+ArrowUp Alt+ArrowDown Alt+ArrowRight Alt+ArrowLeft";

const KEY_DIRECTIONS: Readonly<Record<string, MoveDirection>> = {
  ArrowUp: "up",
  ArrowDown: "down",
  ArrowRight: "indent",
  ArrowLeft: "outdent",
};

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

function count(n: number): string {
  return n === 1 ? "1 item" : `${String(n)} items`;
}

function reason(text: string): HTMLElement {
  return el(
    "span",
    { className: "uip-sortable-reason" },
    iconEl(ICON_CIRCLE_X_UI),
    `Can't drop here: ${text}`,
  );
}

export function mountSortableTree(host: HTMLElement, opts: SortableTreeOptions): SortableTree {
  let tree = opts.tree;
  let press: Press | null = null;
  let drag: Drag | null = null;

  const q = (selector: string): HTMLElement | null => host.querySelector<HTMLElement>(selector);
  const nodeEl = (id: string): HTMLElement | null => q(`[data-sortable-node="${CSS.escape(id)}"]`);
  const handleEl = (id: string): HTMLElement | null =>
    q(`[data-sortable-handle="${CSS.escape(id)}"]`);
  const childrenOf = (groupId: string): HTMLElement | null =>
    q(`[data-sortable-group="${CSS.escape(groupId)}"] > [data-sortable-children]`);

  const level = (depth: number): string =>
    `level ${String(depth + 1)} of ${String(opts.maxDepth + 1)}`;

  const renderChildren = (g: TreeGroup, depth: number): HTMLElement => {
    const list = el("div", { "data-sortable-children": "" });
    list.append(...g.children.map((c) => renderNode(c, depth + 1)));
    return list;
  };

  const renderNode = (node: TreeNode, depth: number): HTMLElement => {
    const item = el("div", {
      className: `uip-sortable-${node.kind}`,
      "data-sortable-node": node.id,
    });
    const handle = el("button", {
      type: "button",
      className: "uip-sortable-handle",
      "data-sortable-handle": node.id,
      "aria-label": `Move ${node.label}`,
      "aria-keyshortcuts": MOVE_KEYS,
    });
    handle.append(iconEl(ICON_GRIP_UI));
    item.append(
      el(
        "div",
        { className: "uip-sortable-head" },
        handle,
        opts.renderContent?.(node, depth) ?? el("span", null, node.label),
      ),
    );
    if (node.kind === "group") {
      item.dataset["sortableGroup"] = node.id;
      item.setAttribute("role", "group");
      item.setAttribute(
        "aria-label",
        `${node.label}, ${level(depth)}, ${count(node.children.length)}`,
      );
      item.append(renderChildren(node, depth));
    }
    return item;
  };

  const draw = (): void => {
    const root = el("div", {
      className: "uip-sortable",
      role: "group",
      "aria-label": tree.label,
      "data-sortable-group": tree.id,
    });
    root.append(renderChildren(tree, 0));
    host.replaceChildren(root);
  };

  const where = (label: string, at: Landing): string => {
    const g = at.parentId === tree.id ? tree : findNode(tree, at.parentId);
    const before = g?.kind === "group" ? g.children[at.index - 1] : undefined;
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
      announce(`Can't move here: ${outcome.reason}`);
      return;
    }
    const label = findNode(tree, id)?.label ?? id;
    const from = nodeEl(id)?.getBoundingClientRect();
    tree = outcome.tree;
    draw();
    const moved = nodeEl(id);
    if (moved !== null && from !== undefined) {
      settle(moved, from);
    }
    focusHandle(id);
    opts.onChange(tree);
    announce(where(label, outcome.at));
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

  const clearTarget = (t: Target | null): void => {
    if (t === null) {
      return;
    }
    t.el.removeAttribute("data-active");
    t.el.removeAttribute("data-refused");
    t.el.removeAttribute("data-drop-centre");
    t.el
      .querySelectorAll(
        ":scope > .uip-sortable-reason, :scope > .uip-sortable-head > .uip-sortable-reason",
      )
      .forEach((r) => {
        r.remove();
      });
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
    d.lifted.style.translate = `${String(x)}px ${String(y)}px`;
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
    clearTarget(d.target);
    d.target = null;
    if (row !== null) {
      const targetId = row.dataset["sortableNode"] ?? "";
      const outcome = makeGroup(tree, d.id, targetId, opts.refuse, opts.makeGroup);
      d.target = { kind: "centre", el: row, outcome };
      row.setAttribute("data-drop-centre", "");
      if (outcome.kind === "refused") {
        row.setAttribute("data-refused", "");
        row.querySelector(".uip-sortable-head")?.append(reason(outcome.reason));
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
      near.el.append(reason(near.slot.refused));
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
    clearTarget(drag.target);
    for (const s of drag.slots) {
      s.el.remove();
    }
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
    drag = { id: p.id, pointerId: p.pointerId, slots: drawSlots(p.id), lifted, target: null };
    track(drag, x, y);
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
        outcome === null ? "Move cancelled" : `Move cancelled. Can't move here: ${outcome.reason}`,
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

  const onPointerMove = (e: PointerEvent): void => {
    if (drag !== null) {
      if (e.pointerId === drag.pointerId) {
        track(drag, e.clientX, e.clientY);
      }
      return;
    }
    if (press?.pointerId !== e.pointerId) {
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

  // A held touch drags rather than scrolls the page.
  const onTouchMove = (e: TouchEvent): void => {
    if (drag !== null || press?.held === true) {
      e.preventDefault();
    }
  };

  draw();
  host.addEventListener("keydown", onKeyDown);
  host.addEventListener("pointerdown", onPointerDown);
  host.addEventListener("touchmove", onTouchMove, { passive: false });
  document.addEventListener("pointermove", onPointerMove, { passive: true });
  document.addEventListener("pointerup", onPointerUp);
  document.addEventListener("pointercancel", onPointerCancel);
  document.addEventListener("keydown", onDocKeyDown, true);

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
      showContextMenu(items, at, handle === null ? undefined : { returnFocus: handle });
    },
    move(id, direction) {
      land(id, directed(id, direction));
    },
    update(next) {
      const active = document.activeElement;
      const focused =
        active instanceof HTMLElement && host.contains(active)
          ? active.dataset["sortableHandle"]
          : undefined;
      endPress();
      if (drag !== null) {
        cancel();
      }
      tree = next;
      draw();
      if (focused !== undefined) {
        focusHandle(focused);
      }
    },
    dispose() {
      endPress();
      endDrag();
      host.removeEventListener("keydown", onKeyDown);
      host.removeEventListener("pointerdown", onPointerDown);
      host.removeEventListener("touchmove", onTouchMove);
      document.removeEventListener("pointermove", onPointerMove);
      document.removeEventListener("pointerup", onPointerUp);
      document.removeEventListener("pointercancel", onPointerCancel);
      document.removeEventListener("keydown", onDocKeyDown, true);
      host.replaceChildren();
    },
  };
}
