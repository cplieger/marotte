// Twin of web-terminal-ui src/features/tabs/{index,strip}.ts; when changing drag
// behaviour or its constants, check the other app. Both judge a live drag's viewport
// against the PRESS-time frame, so a move a hold lifted across still ends the drag.
// marotte-only: a mouse drags on the pointer path (`MOUSE_DRAG`, `pointerDragActivation`'s mouse
// case) where the twin keeps native drag and drop; the drop targets over `#tab-sections` (another
// `data-drop` section's list or header, History's close); no press on a row in a `data-folded` list;
// `yieldDragToMenu`; and `caught-fling.ts`'s verdict, where the twin listens for a scroll during the press.

import { announce } from "./legacy-ui/announce.js";
import { caughtFling, watchForFlings } from "./caught-fling.js";

import type { ViewportBox } from "./viewport-frame.js";
import { onViewportChange, viewportBox, viewportMoved } from "./viewport-frame.js";

/** How long a press must hold, and how far it may stray meanwhile, to become a drag.
 *  A `holdMs` of 0 means no hold: travel past `slopPx` starts the drag. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts DragActivation ruled: CONTRIBUTING.md "Kept copies"
interface DragActivation {
  readonly holdMs: number;
  readonly slopPx: number;
}

// 8px is Android's touch slop and bounds `context-hold.ts`'s touch hold as well; 150ms clears its
// 100ms tap window and wins the race against the platform long press. A mouse competes with no
// native pan, so a time gate there is pure latency.
// https://android.googlesource.com/platform/frameworks/base/+/refs/heads/main/core/java/android/view/ViewConfiguration.java
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts TOUCH_DRAG ruled: CONTRIBUTING.md "Kept copies"
export const TOUCH_DRAG: DragActivation = { holdMs: 150, slopPx: 8 };
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts PEN_DRAG ruled: CONTRIBUTING.md "Kept copies"
export const PEN_DRAG: DragActivation = { holdMs: 150, slopPx: 8 };
export const MOUSE_DRAG: DragActivation = { holdMs: 0, slopPx: 5 };

/** How long (ms) the pointer must have been un-moved before a position report at an
 *  unchanged position is believed as "stopped". A still pointer delivers no
 *  pointermove, so a live drag re-reports its last position on a tick of this
 *  length; `REORDER_REST_MS` is the net for a tick that gets starved. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts REORDER_STILL_MS ruled: CONTRIBUTING.md "Kept copies"
export const REORDER_STILL_MS = 50;

/** Fallback: commit the pending slot this long after the last MOVEMENT. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts REORDER_REST_MS ruled: CONTRIBUTING.md "Kept copies"
export const REORDER_REST_MS = 450;

/** Travel (px) along the strip's axis below which the pointer counts as still, so a
 *  resting hand's tremor does not keep pushing the slot out. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts REORDER_MOVE_EPS_PX ruled: CONTRIBUTING.md "Kept copies"
export const REORDER_MOVE_EPS_PX = 3;

/** The slide every displaced row takes. `translate`, never `transform`: a running
 *  CSS animation on `transform` (a row's entry) outranks the inline style. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts REORDER_SHIFT_TRANS ruled: CONTRIBUTING.md "Kept copies"
export const REORDER_SHIFT_TRANS = "translate 0.2s cubic-bezier(0.2, 0, 0, 1)";

/** When the inline slide comes off the rows and the stylesheet has them back. A
 *  margin past the transition rather than its end event, which an interrupted
 *  transition never fires. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts REORDER_SETTLE_MS ruled: CONTRIBUTING.md "Kept copies"
export const REORDER_SETTLE_MS = 300;

/** How long `.tab-slotted` stays on a row that just took the slot. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts REORDER_SLOT_FADE_MS ruled: CONTRIBUTING.md "Kept copies"
export const REORDER_SLOT_FADE_MS = 300;

/** The activation rules for a `PointerEvent.pointerType`. An unknown type takes the
 *  touch rules, because hold-plus-slop can never hijack a scroll and distance-only
 *  can. */
export function pointerDragActivation(pointerType: string): DragActivation {
  switch (pointerType) {
    case "mouse":
      return MOUSE_DRAG;
    case "pen":
      return PEN_DRAG;
    default:
      return TOUCH_DRAG;
  }
}

/** Whether travel `(dx, dy)` from the press origin is past `rule`'s slop. ONE metric
 *  for the strip: the drag reads it, and so does `tabs.ts`'s tap guard, because two
 *  metrics could call one gesture both a reorder and an activation. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts exceedsSlop ruled: CONTRIBUTING.md "Kept copies"
export function exceedsSlop(dx: number, dy: number, rule: DragActivation): boolean {
  return Math.hypot(dx, dy) > rule.slopPx;
}

/** The last position seen along the strip's axis, and when it last moved by more than
 *  REORDER_MOVE_EPS_PX. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts RestState ruled: CONTRIBUTING.md "Kept copies"
interface RestState {
  at: number | null;
  movedAt: number;
}

/** Folds one position report into `rest` and answers whether the pointer has now been
 *  still for REORDER_STILL_MS. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.16/src/features/tabs/strip.ts noteRestSample ruled: CONTRIBUTING.md "Kept copies"
export function noteRestSample(rest: RestState, pos: number, now: number): boolean {
  const moved = rest.at === null || Math.abs(pos - rest.at) > REORDER_MOVE_EPS_PX;
  rest.at = pos;
  if (moved) {
    rest.movedAt = now;
  }
  return !moved && now - rest.movedAt >= REORDER_STILL_MS;
}

/** How long (ms) after the release of a drag that moved the strip swallows the one click that
 *  release fires, a mouse's too: the mouse drag here is pointer-driven, not native. A ceiling, not
 *  a delay: the first click or the next press ends it. It is armed after the drop's synchronous
 *  commit, so the commit's own time does not count, and it stays under a deliberate second tap. */
// copy-of: @cplieger/web-terminal-ui@9.1.0-dev.17/src/features/tabs/strip.ts DROP_CLICK_SWALLOW_MS ruled: .kiro/steering/marotte-client.md "Module rules"
export const DROP_CLICK_SWALLOW_MS = 350;

/** `commit`, `close` and `cancelled` arrive on the pointer's release edge, its `pointerup` or its
 *  own `pointercancel`, so after a drag that moved each swallows the click that release may fire;
 *  `tap` is a lifted hold released without travel, which is the reader's tap and activates the row;
 *  `abandoned` has no release of its own, so it swallows nothing, or the NEXT gesture's click would
 *  be swallowed and the strip would stop answering taps. */
type DragEnd = "commit" | "close" | "cancelled" | "tap" | "abandoned";

/** Where the pointer would drop the row. `slot`: before a row of `list` (its own, or an unfolded
 *  list of another `data-drop="tabs"` section). `end`: the end of another section's list, from its
 *  header or over its folded rows. `close`: a `data-drop="close"` section, History. `refuse`: a
 *  section that takes no drop from this row, which keeps the row home and drops nothing. */
type DropTarget =
  | { readonly kind: "slot"; readonly list: HTMLElement }
  | { readonly kind: "end"; readonly list: HTMLElement; readonly section: HTMLElement }
  | { readonly kind: "close"; readonly section: HTMLElement }
  | { readonly kind: "refuse" };

/** A press that has not become a drag yet. ONE per controller rather than a
 *  closure per row: a release ANYWHERE has to disarm it, and the strip has one
 *  primary gesture at a time. */
interface PendingPress {
  readonly el: HTMLElement;
  readonly pointerId: number;
  readonly pointerType: string;
  readonly clientX: number;
  readonly clientY: number;
  readonly frame: ViewportBox;
  holdTimer: ReturnType<typeof setTimeout> | null;
  releaseViewport: () => void;
}

function inBox(el: Element, x: number, y: number): boolean {
  const box = el.getBoundingClientRect();
  return box.width > 0 && x >= box.left && x <= box.right && y >= box.top && y <= box.bottom;
}

/** A top-level row: a sub-tab is never a slot, folded for the drag in the dragged row's list and
 *  left as it is in another section's. */
function isSlotRow(node: Element | null): node is HTMLElement {
  return (
    node instanceof HTMLElement &&
    node.dataset["tabId"] !== undefined &&
    !node.classList.contains("tab-child") &&
    !node.classList.contains("exiting")
  );
}

function sectionName(list: Element): string {
  return list.closest(".side-section")?.querySelector(".side-section-name")?.textContent ?? "";
}

function topLevelOrder(list: HTMLElement): string[] {
  return [...list.children].filter(isSlotRow).map((c) => c.dataset["tabId"] ?? "");
}

/** The next row a drop could land before, past a dragged parent's folded children. */
function nextSlotSibling(row: HTMLElement): HTMLElement | null {
  let next = row.nextElementSibling;
  while (next !== null && !isSlotRow(next)) {
    next = next.nextElementSibling;
  }
  return next;
}

/** A row's top in the list's content frame, from LAYOUT offsets, so a row a slide is
 *  drawing elsewhere is hit-tested where it sits. `#tab-list` is unpositioned in the
 *  app and positioned in the tests, so both arms are live. */
function rowTopInList(row: HTMLElement, list: HTMLElement): number {
  return row.offsetParent === list ? row.offsetTop : row.offsetTop - list.offsetTop;
}

function sameOrder(a: readonly string[], b: readonly string[]): boolean {
  return a.length === b.length && a.every((id, i) => id === b[i]);
}

function prefersReducedMotion(): boolean {
  return window.matchMedia("(prefers-reduced-motion: reduce)").matches;
}

class TabDragController {
  private dragEl: HTMLElement | null = null;
  private dragList: HTMLElement | null = null;
  private dragGhost: HTMLElement | null = null;
  private dragOriginX = 0;
  private dragOriginY = 0;
  private dragRule: DragActivation = TOUCH_DRAG;
  private dragMoved = false;
  private dragStartOrder: readonly string[] = [];
  private rest: RestState = { at: null, movedAt: 0 };
  private stillTick: ReturnType<typeof setInterval> | null = null;
  private restTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly shifted = new Set<HTMLElement>();
  private shiftTimer: ReturnType<typeof setTimeout> | null = null;
  private slotFadeEl: HTMLElement | null = null;
  private slotFadeTimer: ReturnType<typeof setTimeout> | null = null;
  /** When the drop's click swallow ends, on `performance.now()`'s clock. */
  private dropClickUntil = 0;
  private dragFrame: ViewportBox = { offsetLeft: 0, offsetTop: 0, width: 0, height: 0 };
  private releaseViewport: (() => void) | null = null;
  private reorderCallback: ((order: string[]) => readonly string[] | null) | null = null;
  private moveCallback:
    ((id: string, into: HTMLElement, order: string[]) => readonly string[] | null) | null = null;
  private closeCallback: ((id: string) => void) | null = null;
  private reprojectCallback: (() => void) | null = null;
  private pending: PendingPress | null = null;
  private dragX = 0;
  /** Where the dragged row was lifted from, so a target that opens no slot puts it back. */
  private homeNext: HTMLElement | null = null;
  private markedHead: HTMLElement | null = null;
  private spokenTarget: HTMLElement | null = null;
  /** Sections and headers an empty section hid, shown for the drag so they can take a drop. */
  private shownForDrag: HTMLElement[] = [];

  // Bound handlers for add/removeEventListener identity.
  private readonly boundDragMove = (e: PointerEvent): void => {
    this.onDragMove(e);
  };
  private readonly boundRelease = (e: PointerEvent): void => {
    this.onRelease(e);
  };
  private readonly boundCancelled = (): void => {
    this.endDrag("cancelled");
  };
  private readonly boundAbandon = (): void => {
    this.endDrag("abandoned");
  };
  // `lostpointercapture` bubbles, and the row's implicit touch capture ending when
  // the list takes it over is not a loss.
  private readonly boundLostCapture = (e: Event): void => {
    if (e.target === this.dragList) {
      this.endDrag("abandoned");
    }
  };
  private readonly boundKeydown = (e: KeyboardEvent): void => {
    if (e.key === "Escape") {
      this.endDrag("abandoned");
    }
  };
  private readonly boundVisibility = (): void => {
    if (document.visibilityState === "hidden") {
      this.endDrag("abandoned");
    }
  };
  // A long press that has not moved belongs to the row's own menu, so the lift
  // yields to it; once the row is travelling, a platform long-press must not open a
  // menu under the finger.
  private readonly boundContextMenu = (e: Event): void => {
    if (this.dragMoved) {
      e.preventDefault();
      e.stopPropagation();
    } else {
      this.endDrag("abandoned");
    }
  };
  // A TRIGGER, not a decision: `visualViewport`'s `scroll` also fires on an
  // ordinary page scroll with the geometry unchanged.
  private readonly boundViewportChange = (): void => {
    if (viewportMoved(viewportBox(), this.dragFrame)) {
      this.endDrag("abandoned");
    }
  };
  // A press whose viewport moved under it can no longer be verified: the row that
  // was under the pointer may not be under it now, so the reader presses again.
  private readonly boundPendingViewport = (): void => {
    if (this.pending !== null && viewportMoved(viewportBox(), this.pending.frame)) {
      this.clearPending();
    }
  };
  private readonly boundPendingMove = (e: PointerEvent): void => {
    this.onPressMove(e);
  };
  private readonly boundPendingRelease = (e: PointerEvent): void => {
    if (this.pending?.pointerId === e.pointerId) {
      this.clearPending();
    }
  };
  private readonly boundPendingPointerDown = (e: PointerEvent): void => {
    if (this.pending !== null && this.pending.pointerId !== e.pointerId) {
      this.clearPending();
    }
  };
  private readonly boundPendingKeydown = (e: KeyboardEvent): void => {
    if (e.key === "Escape") {
      this.clearPending();
    }
  };
  private readonly boundPendingVisibility = (): void => {
    if (document.visibilityState === "hidden") {
      this.clearPending();
    }
  };
  private readonly boundPendingBlur = (): void => {
    this.clearPending();
  };
  // `setPointerCapture` routes events and does not stop a pan, and `touch-action`
  // is fixed when the gesture begins (Pointer Events 3), so a live drag's movement
  // is kept from the scroller here. Bound per row at attach rather than at lift,
  // because a non-passive listener added mid-gesture is not honoured by Safari.
  // https://www.w3.org/TR/pointerevents3/#determining-supported-direct-manipulation-behavior
  private readonly boundTouchMove = (e: TouchEvent): void => {
    if (this.dragEl !== null && e.cancelable) {
      e.preventDefault();
    }
  };
  private readonly boundDropClick = (e: MouseEvent): void => {
    if (performance.now() < this.dropClickUntil) {
      e.preventDefault();
      e.stopPropagation();
    }
    this.endDropSwallow();
  };
  // A release's own click comes before any new press, so a press means that click never came,
  // and the next click is the reader's.
  private readonly boundDropPress = (): void => {
    this.endDropSwallow();
  };

  /** Whether a drag holds the strip: true from the lift until the drag ends. */
  ownsStrip(): boolean {
    return this.dragEl !== null;
  }

  carried(): HTMLElement | null {
    return this.dragEl;
  }

  shownForDrop(el: HTMLElement): boolean {
    return this.shownForDrag.includes(el);
  }

  yieldToMenu(): boolean {
    if (this.dragMoved && this.dragEl !== null) {
      return false;
    }
    this.endDrag("abandoned");
    return true;
  }

  setReorderCallback(fn: (order: string[]) => readonly string[] | null): void {
    this.reorderCallback = fn;
  }

  setMoveCallback(
    fn: (id: string, into: HTMLElement, order: string[]) => readonly string[] | null,
  ): void {
    this.moveCallback = fn;
  }

  setCloseCallback(fn: (id: string) => void): void {
    this.closeCallback = fn;
  }

  setReprojectCallback(fn: () => void): void {
    this.reprojectCallback = fn;
  }

  attachDrag(tabEl: HTMLElement): void {
    watchForFlings();
    tabEl.addEventListener("pointerdown", (e) => {
      if ((e.target as HTMLElement).closest(".tab-close") !== null) {
        return;
      }
      if (!e.isPrimary) {
        return;
      }
      this.arm(tabEl, e);
    });
    tabEl.addEventListener("touchmove", this.boundTouchMove, { passive: false });
  }

  private reproject(): void {
    this.reprojectCallback?.();
  }

  private arm(tabEl: HTMLElement, e: PointerEvent): void {
    this.clearPending();
    // A folded list shows only its active row and is sliding or shut, so it has no order to drag.
    if (tabEl.parentElement?.hasAttribute("data-folded") === true) {
      return;
    }
    const { holdMs } = pointerDragActivation(e.pointerType);
    // A pointer that waits on a hold competes with the native pan, so it can land on a fling.
    if (holdMs > 0 && caughtFling(e)) {
      return;
    }
    const pending: PendingPress = {
      el: tabEl,
      pointerId: e.pointerId,
      pointerType: e.pointerType,
      clientX: e.clientX,
      clientY: e.clientY,
      frame: viewportBox(),
      holdTimer: null,
      releaseViewport: onViewportChange(this.boundPendingViewport),
    };
    this.pending = pending;
    if (holdMs > 0) {
      pending.holdTimer = setTimeout(() => {
        pending.holdTimer = null;
        if (this.pending === pending) {
          this.startDrag(pending);
        }
      }, holdMs);
    }
    // Capture phase on `window`, so moves and releases the row never sees still reach the arm. No
    // `isPrimary` check: the pointerId decides, so a non-primary release cannot clear a primary arm.
    // Passive, because WebKit lays the whole page out again when a blocking `pointermove` listener
    // joins or leaves the window, which would delay every tab click's first paint.
    window.addEventListener("pointermove", this.boundPendingMove, { capture: true, passive: true });
    window.addEventListener("pointerup", this.boundPendingRelease, true);
    window.addEventListener("pointercancel", this.boundPendingRelease, true);
    window.addEventListener("pointerdown", this.boundPendingPointerDown, true);
    window.addEventListener("keydown", this.boundPendingKeydown);
    window.addEventListener("blur", this.boundPendingBlur);
    document.addEventListener("visibilitychange", this.boundPendingVisibility);
  }

  private clearPending(): void {
    const pending = this.pending;
    if (pending === null) {
      return;
    }
    this.pending = null;
    if (pending.holdTimer !== null) {
      clearTimeout(pending.holdTimer);
    }
    pending.releaseViewport();
    window.removeEventListener("pointermove", this.boundPendingMove, true);
    window.removeEventListener("pointerup", this.boundPendingRelease, true);
    window.removeEventListener("pointercancel", this.boundPendingRelease, true);
    window.removeEventListener("pointerdown", this.boundPendingPointerDown, true);
    window.removeEventListener("keydown", this.boundPendingKeydown);
    window.removeEventListener("blur", this.boundPendingBlur);
    document.removeEventListener("visibilitychange", this.boundPendingVisibility);
  }

  private onPressMove(e: PointerEvent): void {
    const pending = this.pending;
    if (pending?.pointerId !== e.pointerId) {
      return;
    }
    // A held button is the one thing a reflow cannot fake, which is what makes the
    // gate independent of any coordinate frame.
    if (e.buttons === 0) {
      return;
    }
    // A viewport event waits for the next rendering step, so this move can read the
    // moved geometry before it arrives, and a mouse lifts on the move itself.
    if (viewportMoved(viewportBox(), pending.frame)) {
      this.clearPending();
      return;
    }
    const rule = pointerDragActivation(pending.pointerType);
    if (!exceedsSlop(e.clientX - pending.clientX, e.clientY - pending.clientY, rule)) {
      return;
    }
    if (rule.holdMs > 0) {
      // Travel before the hold completes is a scroll, and it stays the scroller's.
      this.clearPending();
      return;
    }
    this.startDrag(pending);
    this.onDragMove(e);
  }

  /** Fold sub-tabs into their parent during the drag (their position is derived, not dragged). */
  private setChildrenCollapsed(list: HTMLElement | null, on: boolean): void {
    for (const c of list?.querySelectorAll<HTMLElement>(".tab-child") ?? []) {
      if (on) {
        c.dataset["dragCollapsed"] = "";
      } else {
        delete c.dataset["dragCollapsed"];
      }
    }
  }

  private startDrag(press: PendingPress): void {
    this.clearPending();
    this.endShift();
    this.endSlotFade();
    const tabEl = press.el;
    const list = tabEl.parentElement;
    this.dragEl = tabEl;
    this.dragList = list;
    this.dragFrame = press.frame;
    this.dragOriginX = press.clientX;
    this.dragOriginY = press.clientY;
    this.dragX = press.clientX;
    this.dragRule = pointerDragActivation(press.pointerType);
    this.dragMoved = false;
    this.rest = { at: null, movedAt: 0 };
    this.setChildrenCollapsed(list, true);
    this.dragStartOrder = list === null ? [] : topLevelOrder(list);
    this.homeNext = nextSlotSibling(tabEl);

    const rect = tabEl.getBoundingClientRect();
    // Cloned BEFORE the row takes the slot's look, so the ghost is the pristine row.
    this.dragGhost = tabEl.cloneNode(true) as HTMLElement;
    // A row lifted mid-entry would play the entry on its ghost in place of the bob.
    this.dragGhost.classList.remove("entering");
    this.dragGhost.classList.add("tab-drag-ghost");
    this.dragGhost.style.width = `${String(rect.width)}px`;
    this.dragGhost.style.left = `${String(rect.left)}px`;
    this.dragGhost.style.top = `${String(rect.top)}px`;
    document.body.appendChild(this.dragGhost);

    tabEl.classList.add("dragging");
    document.body.classList.add("tab-dragging");

    // `window` in the CAPTURE phase for the pointer trio, because pointer capture
    // retargeting the release is exactly the thing that fails when a drag gets
    // stuck. `pointermove` there too, so a drag survives a capture that never took.
    window.addEventListener("pointermove", this.boundDragMove, { passive: true });
    window.addEventListener("pointerup", this.boundRelease, true);
    window.addEventListener("pointercancel", this.boundCancelled, true);
    window.addEventListener("pointerdown", this.boundAbandon, true);
    window.addEventListener("contextmenu", this.boundContextMenu, true);
    window.addEventListener("keydown", this.boundKeydown);
    window.addEventListener("blur", this.boundAbandon);
    document.addEventListener("visibilitychange", this.boundVisibility);
    // `abandoned`: after a real release the window listeners already ended the drag, so this lost
    // capture another way; there is no release whose click the drop swallow could take.
    list?.addEventListener("lostpointercapture", this.boundLostCapture);
    this.releaseViewport = onViewportChange(this.boundViewportChange);

    // On the LIST, which the preview never moves (re-inserting the row would release capture). LAST:
    // it can throw `NotFoundError`, which must leave an endable drag.
    list?.setPointerCapture(press.pointerId);
  }

  private detachDragListeners(list: HTMLElement | null): void {
    window.removeEventListener("pointermove", this.boundDragMove);
    window.removeEventListener("pointerup", this.boundRelease, true);
    window.removeEventListener("pointercancel", this.boundCancelled, true);
    window.removeEventListener("pointerdown", this.boundAbandon, true);
    window.removeEventListener("contextmenu", this.boundContextMenu, true);
    window.removeEventListener("keydown", this.boundKeydown);
    window.removeEventListener("blur", this.boundAbandon);
    document.removeEventListener("visibilitychange", this.boundVisibility);
    list?.removeEventListener("lostpointercapture", this.boundLostCapture);
    this.releaseViewport?.();
    this.releaseViewport = null;
  }

  private onDragMove(e: PointerEvent): void {
    if (this.dragEl === null || this.dragGhost === null) {
      return;
    }
    this.dragGhost.style.translate = `0 ${String(e.clientY - this.dragOriginY)}px`;
    this.dragX = e.clientX;
    if (!this.dragMoved) {
      if (!exceedsSlop(e.clientX - this.dragOriginX, e.clientY - this.dragOriginY, this.dragRule)) {
        return;
      }
      this.dragMoved = true;
      this.showDropSections();
      this.stillTick = setInterval(() => {
        if (this.rest.at !== null) {
          this.trackRest(this.rest.at);
        }
      }, REORDER_STILL_MS);
    }
    this.trackRest(e.clientY);
  }

  /** The first row of `list` whose layout midpoint is below the pointer, or null for the end.
   *  `scrollTop` is in the sum, which is what lets a wheel scroll during a drag
   *  re-aim the slot. */
  private dropTargetBefore(list: HTMLElement, clientY: number): HTMLElement | null {
    const y = clientY - list.getBoundingClientRect().top - list.clientTop + list.scrollTop;
    for (const child of list.children) {
      if (child === this.dragEl || !isSlotRow(child)) {
        continue;
      }
      if (y < rowTopInList(child, list) + child.offsetHeight / 2) {
        return child;
      }
    }
    return null;
  }

  /** The slot a position report aims at: before a row of the target list, the row's own place for a
   *  target that opens none, or, outside every target, its own list as the twin aims it. */
  private slotFor(
    target: DropTarget | null,
    clientY: number,
  ): { list: HTMLElement; before: HTMLElement | null } | null {
    const own = this.dragList;
    if (own === null) {
      return null;
    }
    if (target === null) {
      return { list: own, before: this.dropTargetBefore(own, clientY) };
    }
    if (target.kind === "slot") {
      return { list: target.list, before: this.dropTargetBefore(target.list, clientY) };
    }
    return { list: own, before: this.homeNext };
  }

  /** A travelling pointer rearranges nothing; the slot opens when it comes to rest. */
  private trackRest(clientY: number): void {
    const dragged = this.dragEl;
    if (dragged === null) {
      return;
    }
    const still = noteRestSample(this.rest, clientY, Date.now());
    // Recomputed from THIS report, never a stored pending target.
    const target = this.targetAt(this.dragX, clientY);
    this.markTarget(target);
    if (still) {
      this.speakTarget(target);
    }
    const slot = this.slotFor(target, clientY);
    if (
      slot === null ||
      (slot.list === dragged.parentElement && slot.before === nextSlotSibling(dragged))
    ) {
      this.endRestNet();
      return;
    }
    if (still) {
      this.endRestNet();
      this.commitSlot(slot.list, slot.before);
      return;
    }
    this.armRestNet(slot.list, slot.before);
  }

  private armRestNet(list: HTMLElement, before: HTMLElement | null): void {
    this.endRestNet();
    this.restTimer = setTimeout(() => {
      this.restTimer = null;
      this.commitSlot(list, before);
    }, REORDER_REST_MS);
  }

  private endRestNet(): void {
    if (this.restTimer !== null) {
      clearTimeout(this.restTimer);
      this.restTimer = null;
    }
  }

  private stopTick(): void {
    if (this.stillTick !== null) {
      clearInterval(this.stillTick);
      this.stillTick = null;
    }
  }

  /** Move the dragged row itself into `list`'s slot before `before` (null: the end). */
  private commitSlot(list: HTMLElement, before: HTMLElement | null): void {
    const dragged = this.dragEl;
    if (dragged?.isConnected !== true) {
      return;
    }
    // A render can remove a row while the gesture is open, and insertBefore throws
    // on a reference that is no longer a child.
    if (before !== null && before.parentNode !== list) {
      return;
    }
    if (
      dragged.parentElement === list &&
      (before === dragged || before === nextSlotSibling(dragged))
    ) {
      return;
    }
    this.flipTo(() => {
      // A re-seat blurs the row, which would drop a keyboard user's place.
      const hadFocus = dragged.contains(document.activeElement);
      list.insertBefore(dragged, before);
      if (hadFocus) {
        dragged.focus({ preventScroll: true });
      }
    }, dragged);
    this.flashSlot(dragged);
    this.announceTarget(dragged);
  }

  /** FLIP a rearranging mutation so every row that ends up somewhere new slides
   *  there, in every section a drop can reach. `hold` is the one row that must not slide. */
  private flipTo<T>(mutate: () => T, hold: HTMLElement | null): T {
    const list = this.dragList;
    if (list === null || prefersReducedMotion()) {
      this.endShift();
      return mutate();
    }
    const column = list.closest("#tab-sections");
    const lists = column === null ? [list] : [...column.querySelectorAll(".side-section-list")];
    // Rects, because this is VISUAL position, mid-slide included, so a second
    // commit continues from wherever the first got to.
    const first = new Map<HTMLElement, number>();
    for (const row of lists.flatMap((l) => [
      ...l.querySelectorAll<HTMLElement>(":scope > [data-tab-id]"),
    ])) {
      if (row !== hold) {
        first.set(row, row.getBoundingClientRect().top);
      }
    }
    this.endShift();
    const result = mutate();
    const invert = new Map<HTMLElement, number>();
    for (const [row, was] of first) {
      const dy = row.isConnected ? was - row.getBoundingClientRect().top : 0;
      if (Math.abs(dy) >= 0.5) {
        invert.set(row, dy);
      }
    }
    if (invert.size === 0) {
      return result;
    }
    this.applyShift(invert, "none");
    // The read commits the inverted state; without it the two writes collapse into
    // one style change and the row snaps instead of sliding.
    list.getBoundingClientRect();
    this.applyShift(new Map([...invert.keys()].map((row) => [row, 0])), REORDER_SHIFT_TRANS);
    this.shiftTimer = setTimeout(() => {
      this.endShift();
    }, REORDER_SETTLE_MS);
    return result;
  }

  private applyShift(px: ReadonlyMap<HTMLElement, number>, trans: string): void {
    if (this.shiftTimer !== null) {
      clearTimeout(this.shiftTimer);
      this.shiftTimer = null;
    }
    for (const [row, dy] of px) {
      row.style.transition = trans;
      row.style.translate = `0 ${String(Math.round(dy))}px`;
      this.shifted.add(row);
    }
  }

  /** Idempotent. */
  private endShift(): void {
    if (this.shiftTimer !== null) {
      clearTimeout(this.shiftTimer);
      this.shiftTimer = null;
    }
    for (const row of this.shifted) {
      row.style.transition = "";
      row.style.translate = "";
    }
    this.shifted.clear();
  }

  private flashSlot(row: HTMLElement): void {
    this.endSlotFade();
    // The layout read between the two writes keeps them from collapsing into one,
    // which would restart nothing.
    row.classList.remove("tab-slotted");
    row.getBoundingClientRect();
    row.classList.add("tab-slotted");
    this.slotFadeEl = row;
    this.slotFadeTimer = setTimeout(() => {
      this.slotFadeTimer = null;
      this.endSlotFade();
    }, REORDER_SLOT_FADE_MS);
  }

  private endSlotFade(): void {
    if (this.slotFadeTimer !== null) {
      clearTimeout(this.slotFadeTimer);
      this.slotFadeTimer = null;
    }
    this.slotFadeEl?.classList.remove("tab-slotted");
    this.slotFadeEl = null;
  }

  /** A slot is a PREVIEW Escape can still undo, so it announces a target and only
   *  the drop announces a move. */
  private announceTarget(row: HTMLElement): void {
    const list = row.parentElement;
    const at = list === null ? -1 : topLevelOrder(list).indexOf(row.dataset["tabId"] ?? "");
    if (list === null || at < 0) {
      return;
    }
    this.spokenTarget = null;
    const where = list === this.dragList ? "" : ` in ${sectionName(list)}`;
    announce(`Drop position ${String(at + 1)}${where}`);
  }

  private announceMoved(row: HTMLElement, order: readonly string[], into?: HTMLElement): void {
    const at = order.indexOf(row.dataset["tabId"] ?? "");
    if (at >= 0) {
      const name = row.querySelector(".tab-name")?.textContent ?? "tab";
      const where = into === undefined ? "" : `${sectionName(into)}, `;
      announce(`Moved ${name} to ${where}position ${String(at + 1)}`);
    }
  }

  private revertPreview(announceCancel: boolean): void {
    this.flipTo(() => {
      this.hideDropSections();
      this.reproject();
    }, null);
    if (announceCancel) {
      announce("Move cancelled");
    }
  }

  /** What a release at `(x, y)` drops on, or null outside `#tab-sections`. Inside the dragged list,
   *  or inside the column outside every other section (its own header, the empty tail), it is a
   *  slot in the dragged list. Another section takes a drop only by its `data-drop`, and only from a
   *  row whose own section has `data-drop="tabs"`, so a Bot row never leaves the Bots section. */
  private targetAt(x: number, y: number): DropTarget | null {
    const list = this.dragList;
    if (list === null) {
      return null;
    }
    if (inBox(list, x, y)) {
      return { kind: "slot", list };
    }
    const column = list.closest<HTMLElement>("#tab-sections");
    if (column === null || !inBox(column, x, y)) {
      return null;
    }
    const own = list.closest<HTMLElement>(".side-section");
    const over = [...column.querySelectorAll<HTMLElement>(".side-section")].find(
      (s) => s !== own && inBox(s, x, y),
    );
    if (over === undefined) {
      return { kind: "slot", list };
    }
    if (own?.dataset["drop"] !== "tabs") {
      return { kind: "refuse" };
    }
    if (over.dataset["drop"] === "close") {
      return { kind: "close", section: over };
    }
    const into =
      over.dataset["drop"] === "tabs"
        ? over.querySelector<HTMLElement>(".side-section-list")
        : null;
    if (into === null) {
      return { kind: "refuse" };
    }
    const head = over.querySelector(":scope > .side-section-h");
    return into.hasAttribute("data-folded") || (head !== null && inBox(head, x, y))
      ? { kind: "end", list: into, section: over }
      : { kind: "slot", list: into };
  }

  /** The section a target lands in, when that is not the dragged row's own. */
  private targetSection(target: DropTarget | null): HTMLElement | null {
    if (target === null || target.kind === "refuse") {
      return null;
    }
    if (target.kind !== "slot") {
      return target.section;
    }
    return target.list === this.dragList ? null : target.list.closest<HTMLElement>(".side-section");
  }

  /** The destination section's header reads as the target, by its `data-drop-label`. */
  private markTarget(target: DropTarget | null): void {
    const section = this.targetSection(target);
    const head = section?.querySelector<HTMLElement>(":scope > .side-section-h") ?? null;
    if (head !== this.markedHead) {
      this.markedHead?.removeAttribute("data-drop-target");
      this.markedHead = head;
    }
    if (head !== null && section !== null) {
      head.dataset["dropTarget"] = section.dataset["dropLabel"] ?? "";
    }
  }

  /** A target that opens no slot speaks its label once the pointer rests on it. */
  private speakTarget(target: DropTarget | null): void {
    if (target === null || target.kind === "slot" || target.kind === "refuse") {
      return;
    }
    if (target.section !== this.spokenTarget) {
      this.spokenTarget = target.section;
      announce(target.section.dataset["dropLabel"] ?? "");
    }
  }

  /** An empty section's hidden section or header is shown while a row that may leave its section
   *  travels, so it can take the drop. A hidden History stays hidden: it has no row to show, and
   *  with retention off a close deletes the chat, so it is never a target off screen. */
  private showDropSections(): void {
    const own = this.dragList?.closest<HTMLElement>(".side-section");
    const column = own?.closest("#tab-sections");
    if (own?.dataset["drop"] !== "tabs" || column === null || column === undefined) {
      return;
    }
    for (const s of column.querySelectorAll<HTMLElement>('.side-section[data-drop="tabs"]')) {
      const head = s.querySelector<HTMLElement>(":scope > .side-section-h");
      for (const el of s === own || head === null ? [] : [s, head]) {
        if (el.hidden) {
          el.hidden = false;
          this.shownForDrag.push(el);
        }
      }
    }
  }

  /** Hides what `showDropSections` showed. Inside `flipTo`'s mutation, after the first rects are
   *  read with the sections shown and before the callback's render paints each section's emptiness
   *  from the strip it holds. */
  private hideDropSections(): void {
    for (const el of this.shownForDrag) {
      el.hidden = true;
    }
    this.shownForDrag = [];
  }

  /** A release decides by POSITION, never by a slot a timer had pending (`targetAt`). Anywhere
   *  no target takes the drop is a refused drop and reverts, as an HTML5 drop outside its target
   *  does. */
  private onRelease(e: PointerEvent): void {
    this.endRestNet();
    if (!this.dragMoved) {
      // Never activate here: that closes the phone drawer before the release's click, which then lands
      // on what the drawer uncovered. The click still reaches the row, whose own listener activates it.
      this.endDrag("tap");
      return;
    }
    const target = this.targetAt(e.clientX, e.clientY);
    if (target === null || target.kind === "refuse") {
      this.endDrag("cancelled", true);
      return;
    }
    if (target.kind === "close") {
      this.endDrag("close");
      return;
    }
    this.commitSlot(
      target.list,
      target.kind === "end" ? null : this.dropTargetBefore(target.list, e.clientY),
    );
    this.endDrag("commit");
  }

  /** Take the strip back to a settled state: every end re-projects (a commit from its order, else
   *  the held order). Idempotent, since several recovery paths can fire in one turn. `refused` is a
   *  moved pointer released where no drop lands, announced as cancelled whatever the preview did.
   *  A commit whose row sits in another section's list is a move; `close` hands the row to the
   *  close path after the rows are back. */
  private endDrag(end: DragEnd, refused = false): void {
    const tabEl = this.dragEl;
    if (tabEl === null) {
      return;
    }
    const list = this.dragList;
    const into = tabEl.parentElement;
    const id = tabEl.dataset["tabId"] ?? "";
    // Top-level ids only (isSlotRow skips sub-tabs): what the tab store persists and what
    // reorderTabs re-anchors children against.
    const order = list === null ? [...this.dragStartOrder] : topLevelOrder(list);
    const changed = !sameOrder(order, this.dragStartOrder);
    this.stopTick();
    this.endRestNet();
    this.endSlotFade();
    this.dragGhost?.remove();
    this.dragGhost = null;
    tabEl.classList.remove("dragging");
    this.detachDragListeners(list);
    document.body.classList.remove("tab-dragging");
    this.markTarget(null);
    // A spoken header or History target was a preview too, though no row moved.
    const spoke = this.spokenTarget !== null;
    this.spokenTarget = null;
    this.homeNext = null;
    // Over BEFORE any callback, so a render the callbacks cause re-seats rows.
    this.dragEl = null;
    this.dragStartOrder = [];
    this.rest = { at: null, movedAt: 0 };
    this.setChildrenCollapsed(list, false);
    if (end === "commit" && into !== null && into !== list) {
      const intoOrder = topLevelOrder(into);
      const applied = this.flipTo(() => {
        this.hideDropSections();
        const result = this.moveCallback?.(id, into, intoOrder) ?? null;
        this.reproject();
        return result;
      }, null);
      if (applied === null) {
        announce("Move cancelled");
      } else {
        this.announceMoved(tabEl, applied, into);
      }
    } else if (end === "commit" && changed) {
      // The projection may undo the drop, so the order it applied, not the previewed one, is
      // what slides in and what is announced.
      const applied = this.flipTo(() => {
        this.hideDropSections();
        const result = this.reorderCallback?.(order) ?? null;
        this.reproject();
        return result;
      }, null);
      if (applied === null) {
        announce("Move cancelled");
      } else {
        this.announceMoved(tabEl, applied);
      }
    } else {
      this.revertPreview(end !== "close" && (changed || refused || spoke));
      if (end === "close") {
        this.closeCallback?.(id);
      }
    }
    this.dragList = null;
    if (this.dragMoved && (end === "commit" || end === "close" || end === "cancelled")) {
      this.armDropSwallow();
    }
  }

  /** Window, capture phase: the release's click goes to the list holding the capture, or, where
   *  capture never took, to the press's and release's common ancestor; neither need be a row. */
  private armDropSwallow(): void {
    this.dropClickUntil = performance.now() + DROP_CLICK_SWALLOW_MS;
    window.addEventListener("click", this.boundDropClick, true);
    window.addEventListener("pointerdown", this.boundDropPress, true);
  }

  private endDropSwallow(): void {
    window.removeEventListener("click", this.boundDropClick, true);
    window.removeEventListener("pointerdown", this.boundDropPress, true);
  }
}

// ---------------------------------------------------------------------------
// Singleton instance + function exports that form the module's public API.
// ---------------------------------------------------------------------------

const instance = new TabDragController();

/** Whether a live drag holds the strip's order: from the lift until the drag
 *  starts ending. A render in that window must not re-seat an existing row. */
export function dragOwnsStrip(): boolean {
  return instance.ownsStrip();
}

/** The row a live drag carries, or null: a render leaves it in the list its preview put it in. */
export function draggedRow(): HTMLElement | null {
  return instance.carried();
}

/** Whether `el` is an empty section or header a live drag showed to take a drop: a render leaves
 *  its `hidden` alone until the drag ends and re-projects. */
export function shownForDrop(el: HTMLElement): boolean {
  return instance.shownForDrop(el);
}

/** Whether a row's touch-hold menu may open: false under a travelling row; an unmoved lift ends
 *  abandoned, as a platform `contextmenu` ends it (`boundContextMenu`). */
export function yieldDragToMenu(): boolean {
  return instance.yieldToMenu();
}

/** Set the callback invoked when a drag commits a changed top-level order. It
 *  answers the top-level order it applied, or null when it applied none. */
export function setReorderCallback(fn: (order: string[]) => readonly string[] | null): void {
  instance.setReorderCallback(fn);
}

/** Set the callback invoked when a drag drops a row into another section's list `into` (a
 *  `data-drop="tabs"` section). `order` is `into`'s top-level order with the row in it; it answers
 *  the order it applied there, or null when it applied none. */
export function setMoveCallback(
  fn: (id: string, into: HTMLElement, order: string[]) => readonly string[] | null,
): void {
  instance.setMoveCallback(fn);
}

/** Set the callback invoked when a drag drops a row on a `data-drop="close"` section (History).
 *  It runs after the rows are back in place, and closes the tab as its × would. */
export function setCloseCallback(fn: (id: string) => void): void {
  instance.setCloseCallback(fn);
}

/** Set the callback that re-renders the strip's rows in the committed order. Every
 *  end of a drag calls it, so a cancel and an unchanged drop both put the rows back. */
export function setReprojectCallback(fn: () => void): void {
  instance.setReprojectCallback(fn);
}

/** Attach drag-to-reorder behavior to a tab element. */
export function attachDrag(tabEl: HTMLElement): void {
  instance.attachDrag(tabEl);
}
