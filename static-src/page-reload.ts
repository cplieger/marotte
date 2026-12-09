// Every reload marotte's own code makes goes through reloadPage: a reload cuts every request off
// mid-flight, and reactive's beforeunload cancels every pending action, so a write still queued or
// unanswered is lost with no dialog. page-reload.node.test.ts fails on a reload anywhere else in
// marotte's sources. The one reload outside it is @cplieger/web-terminal-ui's "Terminal failed to
// start" panel, which takes no host reload.

import { el, effect, untracked } from "@cplieger/reactive";
import { isWrite, pendingCount, subscribeToActions, type ActionInstance } from "./actions/index.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { announce } from "./legacy-ui/announce.js";
import { createModal, type ModalController } from "./legacy-ui/modal.js";
import { flushWrites, writesUnanswered } from "./pending-writes.js";
import { refusedSaveNoun } from "./refused-saves.js";
import { spinnerEl } from "./spinner.js";
import { showToast } from "./toast.js";
import { recheckUnsaved, unsavedOwners } from "./unsaved.js";

const WAITING = "Saving and reloading marotte…";
const FAILED = "A change could not be saved, so marotte did not reload.";

const defaultReload = (): void => {
  location.reload();
};

let reload = defaultReload;
let reloaded = false;
/** The decided reload's `wanted`, while the page waits for its writes. */
let pending: (() => boolean) | null = null;
let cover: ModalController | null = null;
let timer: ReturnType<typeof setTimeout> | null = null;
let watch: (() => void) | null = null;
let unfail: (() => void) | null = null;
/** The queues were flushed again since the last write closed. */
let reflushed = false;

/**
 * Reload the page once no action is running and every write it holds is answered, if `wanted()`
 * is still true then. A "person" reload with input held first asks "Discard unsaved changes?"
 * naming it; a "page" reload does nothing while input is held. Once decided, the page is covered
 * and `#app` inert until it navigates; a write failing from the ask on releases it with an error.
 * Resolves true once decided; false when `wanted()` is false, the person declines, input is held
 * for a "page" reload, a write fails while the person is asked, or a reload is already decided.
 */
export async function reloadPage(by: "person" | "page", wanted: () => boolean): Promise<boolean> {
  if (decided() || !wanted()) {
    return false;
  }
  recheckUnsaved();
  const held = untracked(unsavedOwners);
  if (held.length > 0) {
    if (by === "page") {
      return false;
    }
    const refusals: string[] = [];
    const unwatch = onWriteRefused((instance) => {
      refusals.push(refusal(instance));
    });
    let discard: boolean;
    try {
      discard = await confirm({
        title: "Discard unsaved changes?",
        body: `Reloading drops ${listed(held)}.`,
        confirmLabel: "Discard and reload",
        variant: "destructive",
      });
    } finally {
      unwatch();
    }
    // Another reload can have been decided while the dialog was open.
    if (!discard || decided() || !wanted()) {
      return false;
    }
    // A named background save outranks a write whose own error already shows.
    const refused = refusals.findLast((said) => said !== FAILED) ?? refusals[0];
    if (refused !== undefined) {
      showToast(refused, "error");
      return false;
    }
  }
  decide(wanted);
  return true;
}

function onWriteRefused(fn: (instance: ActionInstance) => void): () => void {
  return subscribeToActions((instance) => {
    if (instance.status === "error" && isWrite(instance)) {
      fn(instance);
    }
  });
}

/** The reload's error for a refused write: a background save shows nothing of its own, so the
 *  error names what it carried. */
function refusal(instance: ActionInstance): string {
  const noun = refusedSaveNoun(instance.name);
  return noun === undefined
    ? FAILED
    : `Your ${noun} could not be saved, so marotte did not reload.`;
}

function decided(): boolean {
  return reloaded || pending !== null;
}

function listed(items: readonly string[]): string {
  return items.length < 2
    ? items.join("")
    : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1] ?? ""}`;
}

// Blurred before `inert` and the flush, so a field that saves on change commits and is sent.
function decide(wanted: () => boolean): void {
  pending = wanted;
  if (document.activeElement instanceof HTMLElement) {
    document.activeElement.blur();
  }
  unfail = onWriteRefused(failed);
  showCover();
  flushWrites();
  timer = setTimeout(settle, 0);
}

function showCover(): void {
  if (cover === null) {
    const text = el("p", { id: "page-reload-title", tabIndex: -1 }, WAITING);
    cover = createModal(el("div", {}, spinnerEl(), text), {
      closeOnBackdrop: false,
      closeOnEscape: false,
      initialFocus: text,
    });
  }
  cover.open();
  const app = maybeEl("app");
  if (app !== null) {
    app.inert = true;
  }
  announce(WAITING);
}

// A dispatch queued behind its action's scope counts as pending only some promise hops after it
// is queued, so the wait is judged a task after the flush, and a task after each write settles.
// A settling write can queue another (an upload's success queues the attachment list behind its
// debounce), so once quiet the queues are flushed again and judged a task later.
function settle(): void {
  timer = null;
  watch?.();
  watch = null;
  if (untracked(writesOpen)) {
    reflushed = false;
    watch = effect(() => {
      if (!writesOpen() && timer === null) {
        timer = setTimeout(settle, 0);
      }
    });
    return;
  }
  if (!reflushed) {
    reflushed = true;
    flushWrites();
    timer = setTimeout(settle, 0);
    return;
  }
  if (pending?.() !== true) {
    release();
    return;
  }
  // The cover and `inert` stay: `location.reload()` only starts the navigation, and the page takes
  // input until its answer arrives.
  stopWaiting();
  reloaded = true;
  reload();
}

function failed(instance: ActionInstance): void {
  release();
  showToast(refusal(instance), "error");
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
  unfail?.();
  unfail = null;
  pending = null;
  reflushed = false;
}

function release(): void {
  stopWaiting();
  cover?.close();
  const app = maybeEl("app");
  if (app !== null) {
    app.inert = false;
  }
}

// deadset:ignore DS1102 -- test seam: stands in for location.reload
export function _setReloadForTest(fn: () => void): void {
  reload = fn;
}

// deadset:ignore DS1102 -- test seam: drops a pending reload, its cover, and one already made
export function _resetForTest(): void {
  release();
  cover?.dispose();
  cover = null;
  reload = defaultReload;
  reloaded = false;
}
