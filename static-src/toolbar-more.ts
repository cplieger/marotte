// The chat toolbar's More menu. Where the chat area is too narrow for the app-wide tools and a title, 12-chat.css
// hides every `.toolbar-global` button and shows More; its menu is built from those buttons at each open, so a row
// reads the button's current name, state and shortcut, and pressing it clicks the button.

import { byId, queryAll } from "./dom.js";
import { showContextMenu, type ContextMenuItem } from "./context-menu.js";

/** The button's glyph and any mark on it (the Git button's dirty dot), copied without their ids. */
function glyphOf(btn: HTMLElement): DocumentFragment {
  const glyph = document.createDocumentFragment();
  for (const child of btn.children) {
    if (child.classList.contains("hidden")) {
      continue;
    }
    const copy = child.cloneNode(true) as Element;
    copy.removeAttribute("id");
    glyph.append(copy);
  }
  return glyph;
}

function itemOf(btn: HTMLButtonElement): ContextMenuItem {
  const label = btn.getAttribute("aria-label") ?? "";
  // The tooltip says more than the name only where a state rewrote it (the Git button's "1 repo with local changes").
  const tooltip = btn.getAttribute("data-tooltip");
  const shortcut = btn.getAttribute("aria-keyshortcuts");
  const pressed = btn.getAttribute("aria-pressed");
  return {
    label,
    icon: glyphOf(btn),
    action: () => {
      btn.click();
    },
    ...(tooltip !== null && tooltip !== label ? { description: tooltip } : {}),
    ...(shortcut === null ? {} : { shortcut }),
    ...(pressed === null ? {} : { checked: pressed === "true" }),
  };
}

/** Bind More: a press opens its menu under it, end-aligned, and a press while it is open closes it. */
export function initToolbarMore(): void {
  const more = byId<HTMLButtonElement>("toolbar-more");
  let dismiss: (() => void) | null = null;
  more.addEventListener("click", () => {
    // The popover keeps `aria-expanded` on its trigger, so it is the open state.
    if (more.getAttribute("aria-expanded") === "true") {
      dismiss?.();
      return;
    }
    const tools = queryAll<HTMLButtonElement>(".chat-toolbar > .toolbar-global");
    dismiss = showContextMenu(tools.map(itemOf), more, {
      returnFocus: more,
      label: "More tools",
      align: "end",
      // A sidebar resize changes the chat area's width, and so More's place and whether it shows.
      tracks: byId("chat-area"),
    });
  });
}

/** The control standing for toolbar button `btn` on screen: `btn`, or More while `btn` is in More's menu. */
export function toolbarHome(btn: HTMLElement): HTMLElement {
  return btn.checkVisibility() ? btn : byId("toolbar-more");
}
