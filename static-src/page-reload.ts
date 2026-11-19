// Every reload marotte's own code makes goes through reloadPage: a reload cuts every request off
// mid-flight, and reactive's beforeunload cancels every pending action, so a write still queued or
// unanswered is lost with no dialog. page-reload.node.test.ts fails on a reload anywhere else in
// marotte's sources. The one reload outside it is @cplieger/web-terminal-ui's "Terminal failed to
// start" panel, which takes no host reload.

import { effect, untracked } from "@cplieger/reactive";
import { pendingCount } from "./actions/index.js";
import { flushWrites, writesUnanswered } from "./pending-writes.js";
import { recheckUnsaved, unsavedOwners } from "./unsaved.js";

const defaultReload = (): void => {
  location.reload();
};

let reload = defaultReload;
let reloaded = false;
let wants: (() => boolean)[] = [];
let timer: ReturnType<typeof setTimeout> | null = null;
let watch: (() => void) | null = null;

/**
 * Reload once no action is running and no counted write is unanswered, if any caller's `wanted()`
 * is still true then; a call made while an earlier one waits joins it. The focused field is
 * blurred first, so a field that saves on change commits. Every queued write is sent at the call
 * and again before each decision, so a write queued during the wait is sent and waited for too.
 * Once the page has reloaded, a call does nothing.
 */
export function reloadPage(wanted: () => boolean): void {
  if (reloaded || !wanted()) {
    return;
  }
  wants.push(wanted);
  if (document.activeElement instanceof HTMLElement) {
    document.activeElement.blur();
  }
  stopWaiting();
  pass();
}

/**
 * The reload a person asked for: `reloadPage(wanted)`, dropped if input appears that `accepted`
 * (the owners holding input when they asked, unsaved.ts) does not name, so the next ask names it.
 */
export function reloadAsAsked(
  wanted: () => boolean,
  accepted: readonly string[] = heldNow(),
): void {
  reloadPage(() => wanted() && heldNow().every((owner) => accepted.includes(owner)));
}

function heldNow(): readonly string[] {
  recheckUnsaved();
  return unsavedOwners();
}

// A dispatch queued behind its action's scope counts as pending only some promise hops after it
// is queued, so each flush is judged a task later, never in a microtask.
function pass(): void {
  flushWrites();
  timer = setTimeout(settle, 0);
}

function settle(): void {
  timer = null;
  if (untracked(writesOpen)) {
    watch = effect(() => {
      if (!writesOpen() && timer === null) {
        timer = setTimeout(nextPass, 0);
      }
    });
    return;
  }
  const asked = wants;
  wants = [];
  if (asked.some((wanted) => wanted())) {
    reloaded = true;
    reload();
  }
}

function nextPass(): void {
  timer = null;
  watch?.();
  watch = null;
  pass();
}

/** An action still running, or a write sent outside one with no answer yet. Reactive. */
function writesOpen(): boolean {
  return pendingCount() > 0 || writesUnanswered() > 0;
}

function stopWaiting(): void {
  if (timer !== null) {
    clearTimeout(timer);
    timer = null;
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
