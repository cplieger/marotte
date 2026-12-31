// The one line below the title bar, in every view, for what holds for the whole page: the server cannot be reached, or
// it is another one now and the page has to load anew. In both what the page shows has stopped.

import { byId, maybeEl } from "./dom.js";
import { formatClock, formatDateClock } from "./locale-time.js";
import { reconnectStream } from "./sse-adapter.js";
import type { ConnectionStatus } from "./types.js";

/** How long a loss lasts before it is told: a page that wakes, or a server that restarts, is back sooner. */
const TOLD_AFTER_MS = 10_000;

const DAY_MS = 86_400_000;

let connected = false;
/** When the stream was last up; null while it never was. */
let upUntil: number | null = null;
let timer: ReturnType<typeof setTimeout> | undefined;
/** The page has to load anew, so the stream's state says nothing any more. */
let ended = false;

function show(text: string, button: string, onClick: () => void): void {
  byId("page-line").hidden = false;
  const btn = byId("page-line-btn");
  btn.textContent = button;
  btn.onclick = onClick;
  // Last: a live region tells only what changes while it is on the page.
  byId("page-line-text").textContent = text;
}

function offlineText(): string {
  if (upUntil === null) {
    return "Offline. marotte does not answer.";
  }
  const at = Date.now() - upUntil < DAY_MS ? formatClock(upUntil) : formatDateClock(upUntil);
  return `Offline since ${at}. What you see is from then.`;
}

/** Tell a loss that lasts ten seconds of a page somebody looks at: a hidden page's stream may rest on purpose. */
function wait(): void {
  clearTimeout(timer);
  if (!connected && !ended && !document.hidden) {
    timer = setTimeout(() => {
      show(offlineText(), "Try again", reconnectStream);
    }, TOLD_AFTER_MS);
  }
}

/** Take the stream's state. */
export function noteStream(status: ConnectionStatus): void {
  const was = connected;
  connected = status === "connected";
  if (ended) {
    return;
  }
  if (connected) {
    clearTimeout(timer);
    byId("page-line").hidden = true;
    byId("page-line-text").textContent = "";
  } else if (was) {
    upUntil = Date.now();
    wait();
  }
}

/** Say that the page has to load anew. It holds until then. */
export function sayReload(text: string, reload: () => void): void {
  ended = true;
  clearTimeout(timer);
  show(text, "Reload", reload);
}

// deadset:ignore DS1102 -- test seam: forgets the stream's state, its timer and that the page has ended
export function _resetForTest(): void {
  clearTimeout(timer);
  connected = false;
  upUntil = null;
  ended = false;
  const line = maybeEl("page-line");
  if (line !== null) {
    line.hidden = true;
  }
}

export function initPageLine(): void {
  document.addEventListener("visibilitychange", wait);
  wait();
}
