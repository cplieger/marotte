// The one line below the title bar, in every view, for what holds for the whole page: the server cannot be reached, or
// it is another one now and the page has to load anew. In both what the page shows has stopped. While neither holds, it
// has room for a standing question (setStanding).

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

interface LineButton {
  readonly label: string;
  readonly onClick: () => void;
}

/** What the line says while the server answers. */
let standing: { readonly text: string; readonly buttons: readonly LineButton[] } | null = null;
/** The line tells a loss, which goes before what stands. */
let offline = false;

function show(text: string, buttons: readonly LineButton[]): void {
  byId("page-line").hidden = false;
  for (const [i, id] of ["page-line-btn", "page-line-second"].entries()) {
    const button = buttons[i];
    const btn = byId(id);
    btn.hidden = button === undefined;
    btn.textContent = button?.label ?? "";
    btn.onclick = button?.onClick ?? null;
  }
  // Last: a live region tells only what changes while it is on the page.
  const line = byId("page-line-text");
  if (line.textContent !== text) {
    line.textContent = text;
  }
}

/** Show what stands, or nothing. */
function rest(): void {
  if (standing !== null) {
    show(standing.text, standing.buttons);
    return;
  }
  byId("page-line").hidden = true;
  byId("page-line-text").textContent = "";
}

/** Ask something in every view until null takes it back. A loss, or that the page has to load anew, is told instead. */
export function setStanding(text: string | null, buttons: readonly LineButton[] = []): void {
  standing = text === null ? null : { text, buttons };
  if (!offline && !ended) {
    rest();
  }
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
      offline = true;
      show(offlineText(), [{ label: "Try again", onClick: reconnectStream }]);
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
    offline = false;
    rest();
  } else if (was) {
    upUntil = Date.now();
    wait();
  }
}

/** Say that the page has to load anew. It holds until then. */
export function sayReload(text: string, reload: () => void): void {
  ended = true;
  clearTimeout(timer);
  show(text, [{ label: "Reload", onClick: reload }]);
}

// deadset:ignore DS1102 -- test seam: forgets the stream's state, its timer and that the page has ended
export function _resetForTest(): void {
  clearTimeout(timer);
  connected = false;
  upUntil = null;
  ended = false;
  offline = false;
  standing = null;
  const line = maybeEl("page-line");
  if (line !== null) {
    line.hidden = true;
  }
}

export function initPageLine(): void {
  document.addEventListener("visibilitychange", wait);
  wait();
}
