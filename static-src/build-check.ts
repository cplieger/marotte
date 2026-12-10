// A page compiled into one build talking to a server of another build (`connected.build`) or of
// another process (server-epoch.ts). It stops reading routes and applying frames, its stores keep
// what they hold and its writes still send; it reloads itself while hidden and offers Reload while
// visible, each through page-reload.ts, which drops no input the person did not consent to. Nothing
// ends it: every build change is also a new process, and no later process is the page's, a
// rollback's included.

import { effect, signal, untracked } from "@cplieger/reactive";
import { GLOBAL_BANNER, clearBannerCodes, ensureBound, showBanner } from "./banner-stack.js";
import { reloadPage } from "./page-reload.js";
import { _resetForTest as resetReadGate, readsStopped, stopReads } from "./read-gate.js";
import { bootMode } from "./reload-guard.js";
import { _resetForTest as forgetServerEpoch, setEpochChangeSink } from "./server-epoch.js";
import { recheckUnsaved, unsavedOwners } from "./unsaved.js";
import type { ServerEvent } from "./types.js";

const BANNER_CODE = "build-skew";
const UPDATED = "marotte was updated. Reload to keep working.";
const SAVE_FIRST = "marotte was updated. Save your changes, then reload.";
const RESTARTED = "marotte restarted. Reload to keep working.";
const RESTARTED_SAVE_FIRST = "marotte restarted. Save your changes, then reload.";

const buildSkewed = signal(false);
let unwatch: (() => void) | null = null;
let removals: MutationObserver | null = null;

/** The frame route with every `connected` frame's build compared first. Once the page notes
 *  another build or process it routes no frame: the reload reads all of it, and a frame applied
 *  meanwhile can drop held input (a pending set removes every open question). */
export function checkingBuild(route: (evt: ServerEvent) => boolean): (evt: ServerEvent) => boolean {
  return (evt) => {
    if (evt.type === "connected") {
      const build = (evt.payload as { build?: unknown } | undefined)?.build;
      noteServerBuild(typeof build === "string" ? build : "");
    }
    return readsStopped() ? false : route(evt);
  };
}

/**
 * Compare the server's build with the one this page was compiled from. "" is a server that embeds
 * no bundle, which claims nothing. A server back on this page's build changes only the banner's
 * sentence: it is another process, so the page still reloads.
 */
function noteServerBuild(build: string): void {
  if (build === "") {
    return;
  }
  buildSkewed.value = build !== __BUILD_STAMP__;
  if (buildSkewed.value) {
    enterSkew();
  }
}

setEpochChangeSink(enterSkew);

function bannerText(held: boolean): string {
  if (buildSkewed.value) {
    return held ? SAVE_FIRST : UPDATED;
  }
  return held ? RESTARTED_SAVE_FIRST : RESTARTED;
}

function enterSkew(): void {
  if (unwatch !== null) {
    return;
  }
  stopReads();
  document.addEventListener("visibilitychange", onVisibility);
  // A form that leaves the page fires no input event, so its hold is asked again on removal.
  removals = new MutationObserver(recheckUnsaved);
  removals.observe(document.body, { childList: true, subtree: true });
  // Bound here, outside the effect: a bindList created inside a run is disposed with it.
  ensureBound();
  unwatch = effect(() => {
    const text = bannerText(unsavedOwners().length > 0);
    untracked(() => {
      showBanner(GLOBAL_BANNER, BANNER_CODE, text, "warning", false, {
        label: "Reload",
        onClick: () => {
          void reloadPage("person", () => true);
        },
      });
      reloadIfHidden();
    });
  });
}

// A field changed by code fires no event, so the owners are asked again here: on a return to
// visible no reload decision runs to ask them, and the banner's text depends on them.
function onVisibility(): void {
  recheckUnsaved();
  reloadIfHidden();
}

function reloadIfHidden(): void {
  void reloadPage("page", mayReloadItself);
}

// Asked again once the writes are answered: the page can be shown by then.
function mayReloadItself(): boolean {
  // A reduced boot is the reload-loop guard's verdict (reload-guard.ts): another automatic reload
  // would feed the loop it is bounding.
  return document.visibilityState === "hidden" && bootMode() !== "reduced";
}

// deadset:ignore DS1102 -- test seam: resets the skew state, its watchers, the banner and the reads
export function _resetForTest(): void {
  unwatch?.();
  unwatch = null;
  removals?.disconnect();
  removals = null;
  document.removeEventListener("visibilitychange", onVisibility);
  clearBannerCodes(GLOBAL_BANNER, [BANNER_CODE]);
  buildSkewed.value = false;
  forgetServerEpoch();
  resetReadGate();
}
