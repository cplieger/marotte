// A view whose module loads on demand, and what the view shows when its load failed with no tab to go back to.

import { el } from "@cplieger/reactive";

import { ActionError } from "./actions/index.js";
import { queryEl } from "./dom.js";

/** `run` with the module unless `signal` aborted first, as a switch away does. Rejected as the network failure it is
 *  when the module did not arrive: a browser asks for it anew at the next import, so the switch's own retries and its
 *  Retry can bring it. */
export function withModule<M>(
  module: Promise<M>,
  signal: AbortSignal,
  run: (m: M) => void,
): Promise<void> {
  return module.then(
    (m) => {
      if (!signal.aborted) {
        run(m);
      }
    },
    () => {
      throw new ActionError("module did not load", { status: 0, code: "network" });
    },
  );
}

/** Show in place of the view `view` selects that it could not be loaded, with a Retry. */
export function showViewLoadError(view: string, retry: () => void): void {
  clearViewLoadError(view);
  const button = el("button", { type: "button", className: "btn-small" }, "Retry");
  button.addEventListener("click", retry);
  const host = queryEl(view);
  host?.classList.add("view-unloaded");
  host?.append(
    el(
      "div",
      { className: "list-empty view-load-error", role: "alert" },
      el("span", {}, "This page could not be loaded. Check your connection and try again."),
      button,
    ),
  );
}

export function clearViewLoadError(view: string): void {
  const host = queryEl(view);
  host?.classList.remove("view-unloaded");
  host?.querySelector(":scope > .view-load-error")?.remove();
}
