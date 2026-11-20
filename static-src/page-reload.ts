// Every reload marotte's own code makes goes through reloadPage: a reload cuts every request off
// mid-flight, and reactive's beforeunload cancels every pending action, so a write still queued or
// unanswered is lost with no dialog. page-reload.node.test.ts fails on a reload anywhere else in
// marotte's sources. The one reload outside it is @cplieger/web-terminal-ui's "Terminal failed to
// start" panel, which takes no host reload.

import { effect, untracked } from "@cplieger/reactive";
import { pendingCount } from "./actions/index.js";
import { confirm } from "./confirm.js";
import { flushWrites, writesUnanswered } from "./pending-writes.js";
import { recheckUnsaved, unsavedHolds, type Hold } from "./unsaved.js";

const defaultReload = (): void => {
  location.reload();
};

/** One caller's reload: wanted while `wanted()` holds, dropping no hold outside `consented`. */
interface Ask {
  readonly wanted: () => boolean;
  readonly consented: readonly Hold[];
}

let reload = defaultReload;
let reloaded = false;
let asks: Ask[] = [];
let timer: ReturnType<typeof setTimeout> | null = null;
let watch: (() => void) | null = null;

/**
 * The reload no person asked for: it consents to no held input, so it waits for none and drops
 * none. Reloads once no action is running and no counted write is unanswered, if `wanted()` is
 * still true and nothing is held then; a call made while an earlier one waits joins it. Before
 * each decision the focused field is blurred, so a field that saves on change commits, and every
 * queued write is sent. Once the page has reloaded, a call does nothing.
 */
export function reloadPage(wanted: () => boolean): void {
  join({ wanted, consented: [] });
}

/**
 * The reload a person asked for. With input held, it asks "Discard unsaved changes?" naming it
 * first; then it reloads as `reloadPage` does, dropping only the holds the dialog named, so a hold
 * that appears after the ask drops the reload and the next ask names it. Resolves true once the
 * reload is joined; false when `wanted()` is false, the person declines, a hold appeared while the
 * dialog was open, or the page has already reloaded.
 */
export async function reloadAsAsked(wanted: () => boolean): Promise<boolean> {
  if (!wanted()) {
    return false;
  }
  // Captured before the dialog: a hold that appears while it is open was not named.
  const consented = heldNow();
  if (
    consented.length > 0 &&
    !(await confirm({
      title: "Discard unsaved changes?",
      body: `Reloading drops ${listed(consented.map((h) => h.owner))}.`,
      confirmLabel: "Discard and reload",
      variant: "destructive",
    }))
  ) {
    return false;
  }
  return join({ wanted, consented });
}

function join(ask: Ask): boolean {
  if (reloaded || !allowed(ask)) {
    return false;
  }
  asks.push(ask);
  stopWaiting();
  pass();
  return true;
}

function allowed(ask: Ask): boolean {
  return ask.wanted() && heldNow().every((h) => ask.consented.includes(h));
}

function heldNow(): readonly Hold[] {
  recheckUnsaved();
  return untracked(unsavedHolds);
}

function listed(items: readonly string[]): string {
  return items.length < 2
    ? items.join("")
    : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1] ?? ""}`;
}

// A dispatch queued behind its action's scope counts as pending only some promise hops after it
// is queued, so each flush is judged a task later, never in a microtask.
function pass(): void {
  if (document.activeElement instanceof HTMLElement) {
    document.activeElement.blur();
  }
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
  const waiting = asks;
  asks = [];
  if (waiting.some(allowed)) {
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
  asks = [];
  reload = defaultReload;
  reloaded = false;
}
