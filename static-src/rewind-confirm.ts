// The rewind's second press: one Confirm button in a popover above the Rewind control that opened it.

import { el } from "@cplieger/reactive";
import { createPopover } from "./legacy-ui/popover.js";

let open: { anchor: HTMLElement; hide: () => void } | null = null;

/**
 * Ask above `anchor` for a rewind: true on Confirm; false on Escape, a click outside, a second ask on the same
 * anchor (the toggle) or an ask on another anchor. Focus moves to Confirm and goes back to `returnTo` on close.
 */
export function confirmRewind(
  anchor: HTMLElement,
  returnTo: HTMLElement = anchor,
): Promise<boolean> {
  const again = open?.anchor === anchor;
  open?.hide();
  if (again) {
    return Promise.resolve(false);
  }
  return new Promise((resolve) => {
    let confirmed = false;
    const ok = el(
      "button",
      { type: "button", className: "btn-small btn-danger" },
      "Confirm",
    ) as HTMLButtonElement;
    const panel = el(
      "div",
      { className: "rewind-confirm", role: "dialog", "aria-label": "Confirm rewind" },
      ok,
    );
    const pop = createPopover(anchor, panel, {
      placement: "top",
      align: "end",
      haspopup: "dialog",
      initialFocus: ok,
      returnFocus: returnTo,
      onClose: () => {
        if (open?.anchor === anchor) {
          open = null;
        }
        panel.remove();
        // Dispose clears the anchor's popup ARIA; deferred out of the popover's own close pass.
        queueMicrotask(() => {
          pop.dispose();
        });
        resolve(confirmed);
      },
    });
    ok.addEventListener("click", () => {
      confirmed = true;
      pop.hide();
    });
    open = {
      anchor,
      hide: () => {
        pop.hide();
      },
    };
    pop.show();
  });
}
