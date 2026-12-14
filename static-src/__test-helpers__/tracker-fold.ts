// A tracker's fold over `count` items with no stored choice unless one is given, repainting itself as its owner does.

import { LS_UI_STATE_KEY } from "../ls-keys.js";
import { trackerFold, type TrackerFold } from "../tracker-fold.js";

export interface Folded {
  readonly list: HTMLElement;
  readonly fold: TrackerFold;
  remove(): void;
}

export function mountFold(count: number, stored: boolean | null = null): Folded {
  const host = document.createElement("div");
  host.className = "tracker-host";
  const header = document.createElement("div");
  header.className = "tracker-fold";
  const list = document.createElement("ul");
  list.className = "run-bar";
  host.append(header, list);
  document.body.append(host);
  if (stored === null) {
    localStorage.removeItem(LS_UI_STATE_KEY);
  } else {
    localStorage.setItem(LS_UI_STATE_KEY, JSON.stringify({ hold_open: stored ? "runs" : "" }));
  }
  const fold: TrackerFold = trackerFold({
    list,
    header,
    glyph: document.createElement("span"),
    count: () => count,
    section: "runs",
    repaint: () => {
      fold.paint(count, `${String(count)} workflows running`, false);
    },
  });
  fold.paint(count, `${String(count)} workflows running`, true);
  return {
    list,
    fold,
    remove: () => {
      host.remove();
      localStorage.removeItem(LS_UI_STATE_KEY);
    },
  };
}

export function isFolded(f: Folded): boolean {
  return f.list.hasAttribute("data-folded");
}
