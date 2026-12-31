// What a list says when its newest read failed. The rows from before stay, with their time.

import { el } from "@cplieger/reactive";

import { formatClock } from "./locale-time.js";

/** `from` is when the list was last read, null when it never was. */
export function readFailed(what: string, from: number | null, again: () => void): HTMLElement {
  const text =
    from === null
      ? `Could not load ${what}.`
      : `As of ${formatClock(from)}. Could not load ${what} again.`;
  const btn = el("button", { type: "button", className: "btn-small" }, "Try again");
  btn.addEventListener("click", again);
  return el("div", { className: "read-failed" }, el("span", {}, text), btn);
}
