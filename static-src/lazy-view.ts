// A view whose module loads on demand. A load that fails leaves the view empty, so the view then says so and offers a
// Retry, which works: a browser asks for a module that failed to load anew.

import { el } from "@cplieger/reactive";

import { queryEl } from "./dom.js";

type Load = () => Promise<unknown>;

const failed = new Map<string, Set<Load>>();

/** Run `load` for the view `view` selects. While it fails, the view shows that in place of its content; Retry runs
 *  every load of this view that failed, in their order. */
export function loadView(view: string, load: Load): void {
  void load().then(
    () => {
      failed.delete(view);
      show(view, null);
    },
    () => {
      const loads = failed.get(view) ?? new Set();
      failed.set(view, loads.add(load));
      show(view, loadError(view));
    },
  );
}

function loadError(view: string): HTMLElement {
  const button = el("button", { type: "button", className: "btn-small" }, "Retry");
  button.addEventListener("click", () => {
    const loads = failed.get(view) ?? [];
    failed.delete(view);
    for (const load of loads) {
      loadView(view, load);
    }
  });
  return el(
    "div",
    { className: "list-empty view-load-error", role: "alert" },
    el("span", {}, "This page could not be loaded. Check your connection and try again."),
    button,
  );
}

function show(view: string, error: HTMLElement | null): void {
  const host = queryEl(view);
  host?.querySelector(":scope > .view-load-error")?.remove();
  host?.classList.toggle("view-unloaded", error !== null);
  if (error !== null) {
    host?.append(error);
  }
}
