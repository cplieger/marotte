// Every reload marotte's own code makes goes through reloadPage: a reload cuts every request off
// mid-flight, and reactive's beforeunload cancels every pending action, so a write still queued or
// unanswered is lost with no dialog. page-reload.node.test.ts fails on a reload anywhere else in
// marotte's sources. The one reload outside it is @cplieger/web-terminal-ui's "Terminal failed to
// start" panel, which takes no host reload.

import { el, effect, untracked } from "@cplieger/reactive";
import { pendingCount } from "./actions/index.js";
import { confirm } from "./confirm.js";
import { maybeEl } from "./dom.js";
import { announce } from "./legacy-ui/announce.js";
import { createModal, type ModalController } from "./legacy-ui/modal.js";
import { flushWrites, onWriteFailed, writesUnanswered } from "./pending-writes.js";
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

/**
 * Reload the page once every write it holds is sent and answered, if `wanted()` is still true
 * then. A "person" reload with input held asks "Discard unsaved changes?" naming it first; a "page"
 * reload, which no person asked for, does nothing while input is held. Once decided, the page
 * takes no input until it reloads: it is covered and `#app` is inert. A write that fails releases
 * the page and cancels the reload. Resolves true once decided; false when `wanted()` is false, the
 * person declines, input is held for a "page" reload, or a reload is already decided or made.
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
    const discard = await confirm({
      title: "Discard unsaved changes?",
      body: `Reloading drops ${listed(held)}.`,
      confirmLabel: "Discard and reload",
      variant: "destructive",
    });
    // Another reload can have been decided while the dialog was open.
    if (!discard || decided() || !wanted()) {
      return false;
    }
  }
  decide(wanted);
  return true;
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
  unfail = onWriteFailed(failed);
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
function settle(): void {
  timer = null;
  watch?.();
  watch = null;
  if (untracked(writesOpen)) {
    watch = effect(() => {
      if (!writesOpen() && timer === null) {
        timer = setTimeout(settle, 0);
      }
    });
    return;
  }
  const wanted = pending;
  release();
  if (wanted?.() === true) {
    reloaded = true;
    reload();
  }
}

function failed(): void {
  release();
  showToast(FAILED, "error");
}

/** An action still running, or a write sent outside one with no answer yet. Reactive. */
function writesOpen(): boolean {
  return pendingCount() > 0 || writesUnanswered() > 0;
}

function release(): void {
  if (timer !== null) {
    clearTimeout(timer);
    timer = null;
  }
  watch?.();
  watch = null;
  unfail?.();
  unfail = null;
  pending = null;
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
