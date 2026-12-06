// The rewind's second press: a question and one destructive Rewind button in a popover above the Rewind control
// that opened it.

import { el } from "@cplieger/reactive";
import { createPopover } from "./legacy-ui/popover.js";

let open: { anchor: HTMLElement; hide: () => void } | null = null;

/**
 * Ask above `anchor` for a rewind: true on its Rewind button; false on Escape, a click outside, a second ask on the same
 * anchor (the toggle) or an ask on another anchor. Focus moves to that button and goes back to `returnTo` on close.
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
    // The modal destructive confirm's markup and classes (legacy-ui/ask.ts); the ids are unique because one
    // confirm is open at a time and a closing one leaves the DOM before the next is built.
    const ok = el(
      "button",
      { type: "button", className: "uip-ask-ok is-destructive" },
      "Rewind",
    ) as HTMLButtonElement;
    const panel = el(
      "div",
      {
        className: "rewind-confirm",
        role: "dialog",
        "aria-labelledby": "rewind-confirm-title",
        "aria-describedby": "rewind-confirm-msg",
      },
      el("h2", { className: "uip-ask-title", id: "rewind-confirm-title" }, "Rewind to this turn?"),
      el(
        "p",
        { className: "uip-ask-msg", id: "rewind-confirm-msg" },
        "Removes this prompt and everything after it, and undoes the file edits Kiro made in those turns.",
      ),
      el("div", { className: "uip-ask-actions" }, ok),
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
