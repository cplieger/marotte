// Right-click menu over `./legacy-ui/popover.js`'s `createPopover` at `pointAnchor(x, y)`. The controller owns dismissal
// and Escape (isolated, so a menu inside a modal does not close the modal) and on-screen placement.

import { el } from "@cplieger/reactive";
import { createPopover, pointAnchor, type PopoverAlign } from "./legacy-ui/popover.js";
import { rovingFocus } from "./legacy-ui/roving-focus.js";
import { lastPress } from "./legacy-ui/scripted-focus.js";

export interface ContextMenuItem {
  label: string;
  action: () => void;
  /** A disabled item stays in the menu and its roving focus (WAI-ARIA menu pattern); a click on it leaves the menu open. */
  disabled?: boolean;
  /** A second line under the label, read as the item's description: why a disabled item is disabled. */
  description?: string;
  /** A glyph before the label. */
  icon?: Node;
  /** The item's keyboard shortcut in `aria-keyshortcuts` form (`Control+Shift+F`), shown at the row's end. */
  shortcut?: string;
  /** A toggle's state, which makes the item a `menuitemcheckbox`. */
  checked?: boolean;
}

interface ContextMenuPosition {
  x: number;
  y: number;
}

let nextDescId = 0;

/** The menu's viewport margin: the popover's flip and clamp margin, and the inset its point keeps. */
const MENU_EDGE_PX = 8;

// One menu shows at a time: a right-click sends no click, so the open menu's outside dismissal never sees it.
let dismissOpen: (() => void) | null = null;

/** `aria-keyshortcuts` spells the modifier `Control`; the row shows the keycap's `Ctrl`, as the shortcut sheet does. */
function keycaps(shortcut: string): string {
  return shortcut.replace(/\bControl\b/g, "Ctrl");
}

/** Show a menu at a viewport point, or under a menu button whose own press toggles it, closing any menu
 *  already open; dismisses on outside click, Escape, a key moving focus outside it (WAI-ARIA menu pattern)
 *  or a viewport resize that shrinks it or changes its width or scale. Returns a dismiss function.
 *  `returnFocus`, the element the menu acts on, carries `data-menu-open` while the menu shows and takes
 *  focus back when the menu closes with focus inside it (Escape, an item). `label` names the menu.
 *  `tracks`, an element whose resize moves the menu button with no window resize, repositions the menu
 *  while it shows and closes it once the button is hidden. */
export function showContextMenu(
  items: ContextMenuItem[],
  at: ContextMenuPosition | HTMLElement,
  opts?: { returnFocus?: HTMLElement; label?: string; align?: PopoverAlign; tracks?: Element },
): () => void {
  const open = dismissOpen;
  dismissOpen = null;
  open?.();
  const menu = el("div", {
    className: "tab-context-menu",
    role: "menu",
    ...(opts?.label === undefined ? {} : { "aria-label": opts.label }),
  });
  // The point stays a margin inside the viewport, so a menu flipped above it keeps one there too.
  const vp = window.visualViewport;
  const vpTop = vp?.offsetTop ?? 0;
  const vpBottom = vpTop + (vp?.height ?? window.innerHeight);
  const pointY = at instanceof HTMLElement ? at.getBoundingClientRect().bottom : at.y;
  const y = Math.min(Math.max(pointY, vpTop + MENU_EDGE_PX), vpBottom - MENU_EDGE_PX);

  let tracking: ResizeObserver | null = null;
  // Created before the item handlers so they can close it. An element anchor is the popover's trigger: it carries
  // `aria-expanded`, and a press on it is not an outside click, so its own handler can toggle the menu.
  const pop = createPopover(at instanceof HTMLElement ? at : pointAnchor(at.x, y), menu, {
    placement: "bottom",
    align: opts?.align ?? "start",
    offset: at instanceof HTMLElement ? 4 : 0,
    margin: MENU_EDGE_PX,
    haspopup: "menu",
    ...(opts?.returnFocus === undefined ? {} : { returnFocus: opts.returnFocus }),
    onClose: () => {
      vp?.removeEventListener("resize", onResize);
      tracking?.disconnect();
      menu.remove();
      opts?.returnFocus?.removeAttribute("data-menu-open");
      if (dismissOpen === dismiss) {
        dismissOpen = null;
      }
    },
  });

  for (const item of items) {
    const btn = el("button", {
      className: "tab-context-item",
      role: item.checked === undefined ? "menuitem" : "menuitemcheckbox",
    });
    if (item.checked !== undefined) {
      btn.setAttribute("aria-checked", String(item.checked));
    }
    if (item.icon !== undefined) {
      btn.append(el("span", { className: "tab-context-icon", "aria-hidden": "true" }, item.icon));
    }
    if (item.description === undefined) {
      btn.append(el("span", { className: "tab-context-label" }, item.label));
    } else {
      const label = el("span", { id: `ctx-label-${String(++nextDescId)}` }, item.label);
      const desc = el(
        "span",
        { className: "tab-context-desc", id: `ctx-desc-${String(nextDescId)}` },
        item.description,
      );
      btn.append(el("span", { className: "tab-context-label" }, label, desc));
      btn.setAttribute("aria-labelledby", label.id);
      btn.setAttribute("aria-describedby", desc.id);
    }
    if (item.shortcut !== undefined) {
      btn.append(
        el("span", { className: "tab-context-key", "aria-hidden": "true" }, keycaps(item.shortcut)),
      );
      btn.setAttribute("aria-keyshortcuts", item.shortcut);
    }
    if (item.disabled === true) {
      btn.setAttribute("aria-disabled", "true");
    }
    btn.addEventListener("click", () => {
      if (item.disabled === true) {
        return;
      }
      pop.hide();
      item.action();
    });
    menu.appendChild(btn);
  }

  rovingFocus(menu, ".tab-context-item");

  const dismiss = (): void => {
    pop.hide();
  };
  // A pointer press outside closes the menu on its click; a press's focus move lands before a menu
  // opened on that press (a macOS Control-click) and must not close it.
  menu.addEventListener("focusout", (e) => {
    if (
      lastPress() === "key" &&
      e.relatedTarget instanceof Node &&
      !menu.contains(e.relatedTarget)
    ) {
      dismiss();
    }
  });
  dismissOpen = dismiss;
  // Its bounds are the viewport's at opening, so a rotation, a zoom or a shorter viewport closes it.
  // An on-screen keyboard the menu's own focus hides only makes the viewport taller.
  const opened = { width: vp?.width, height: vp?.height ?? 0, scale: vp?.scale };
  const onResize = (): void => {
    if (
      vp !== null &&
      (vp.width !== opened.width || vp.scale !== opened.scale || vp.height < opened.height)
    ) {
      dismiss();
    }
  };
  vp?.addEventListener("resize", onResize);
  if (at instanceof HTMLElement && opts?.tracks !== undefined) {
    tracking = new ResizeObserver(() => {
      // Deferred a frame: a write inside the observer's delivery logs a loop error.
      requestAnimationFrame(() => {
        if (!pop.isOpen) {
          return;
        }
        if (at.checkVisibility()) {
          pop.reposition();
        } else {
          dismiss();
        }
      });
    });
    tracking.observe(opts.tracks);
  }
  opts?.returnFocus?.setAttribute("data-menu-open", "");
  // Bounded by the roomier side of the point, the side the popover flips to when the menu overflows.
  const room = Math.max(y - vpTop, vpBottom - y) - MENU_EDGE_PX;
  menu.style.maxBlockSize = `${String(Math.max(room, 0))}px`;
  pop.show();

  // The popover leaves focus to the caller.
  menu.querySelector<HTMLButtonElement>("button")?.focus();

  return dismiss;
}
