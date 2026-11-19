// The page's one reload. A reload cuts every request off mid-flight, and reactive's beforeunload
// cancels every pending action, so a write still queued or unanswered is lost with no dialog.
// page-reload.node.test.ts fails on a reload anywhere else.

import { effect, untracked } from "@cplieger/reactive";
import { pendingCount } from "./actions/index.js";
import { flushWrites, writesUnanswered } from "./pending-writes.js";

const defaultReload = (): void => {
  location.reload();
};

let reload = defaultReload;
let reloaded = false;
let wants: (() => boolean)[] = [];
let deferral: ReturnType<typeof setTimeout> | null = null;
let watch: (() => void) | null = null;

/**
 * Reload once every write is answered, if any caller's `wanted()` is still true then; a call made
 * while an earlier one waits joins it. The focused field is blurred first, so a field that saves on
 * change commits, and every queued write is sent. Once the page has reloaded, a call does nothing.
 */
export function reloadPage(wanted: () => boolean): void {
  if (reloaded || !wanted()) {
    return;
  }
  wants.push(wanted);
  if (document.activeElement instanceof HTMLElement) {
    document.activeElement.blur();
  }
  flushWrites();
  stopWaiting();
  // A dispatch queued behind its action's scope counts as pending only from a later microtask.
  deferral = setTimeout(() => {
    deferral = null;
    watch = effect(() => {
      if (!writesOpen()) {
        queueMicrotask(decide);
      }
    });
  }, 0);
}

/** An action still running, or a write sent outside one with no answer yet. Reactive. */
function writesOpen(): boolean {
  return pendingCount() > 0 || writesUnanswered() > 0;
}

function decide(): void {
  if (watch === null || untracked(writesOpen)) {
    return;
  }
  const asked = wants;
  stopWaiting();
  wants = [];
  if (asked.some((wanted) => wanted())) {
    reloaded = true;
    reload();
  }
}

function stopWaiting(): void {
  if (deferral !== null) {
    clearTimeout(deferral);
    deferral = null;
  }
  watch?.();
  watch = null;
}

// deadset:ignore DS1102 -- test seam: stands in for location.reload
export function _setReloadForTest(fn: () => void): void {
  reload = fn;
}

// deadset:ignore DS1102 -- test seam: drops a waiting reload and forgets one already made
export function _resetForTest(): void {
  stopWaiting();
  wants = [];
  reload = defaultReload;
  reloaded = false;
}
