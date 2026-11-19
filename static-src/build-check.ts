// A page compiled into one build talking to a server of another (`connected.build`). It stops
// reading routes, its stores keep what they hold and its writes still send; it reloads itself
// while hidden unless unsaved.ts reports input only the page holds, and offers Reload while
// visible.

import { effect, untracked } from "@cplieger/reactive";
import { GLOBAL_BANNER, clearBannerCodes, ensureBound, showBanner } from "./banner-stack.js";
import { confirm } from "./confirm.js";
import { _resetReadGateForTest, stopReads } from "./read-gate.js";
import { bootMode } from "./reload-guard.js";
import { recheckUnsaved, unsavedOwners } from "./unsaved.js";

const BANNER_CODE = "build-skew";
const UPDATED = "marotte was updated. Reload to keep working.";
const SAVE_FIRST = "marotte was updated. Save your changes, then reload.";

const defaultReload = (): void => {
  location.reload();
};

let reload = defaultReload;
let skewed = false;
let reloading = false;
let unwatch: (() => void) | null = null;
let removals: MutationObserver | null = null;

/**
 * Compare the server's build with the one this page was compiled from. "" is a server that embeds
 * no bundle, which claims nothing. Once skewed the page stays skewed: every reconnect after the
 * first is a no-op.
 */
export function noteServerBuild(build: string): void {
  if (skewed || build === "" || build === __BUILD_STAMP__) {
    return;
  }
  skewed = true;
  stopReads();
  document.addEventListener("visibilitychange", onVisibility);
  // A form that leaves the page fires no input event, so its hold is asked again on removal.
  removals = new MutationObserver(recheckUnsaved);
  removals.observe(document.body, { childList: true, subtree: true });
  // Bound here, outside the effect: a bindList created inside a run is disposed with it.
  ensureBound();
  unwatch = effect(() => {
    const held = unsavedOwners().length > 0;
    untracked(() => {
      showBanner(GLOBAL_BANNER, BANNER_CODE, held ? SAVE_FIRST : UPDATED, "warning", false, {
        label: "Reload",
        onClick: () => {
          void reloadAsked();
        },
      });
      reloadIfHidden();
    });
  });
}

// A field changed by code fires no event, so the owners are asked again before deciding.
function onVisibility(): void {
  recheckUnsaved();
  reloadIfHidden();
}

function reloadIfHidden(): void {
  // A reduced boot is the reload-loop guard's verdict (reload-guard.ts): another automatic reload
  // would feed the loop it is bounding.
  if (
    reloading ||
    document.visibilityState !== "hidden" ||
    unsavedOwners().length > 0 ||
    bootMode() === "reduced"
  ) {
    return;
  }
  reloading = true;
  reload();
}

async function reloadAsked(): Promise<void> {
  recheckUnsaved();
  const owners = unsavedOwners();
  if (owners.length > 0) {
    const ok = await confirm({
      title: "Discard unsaved changes?",
      body: `Reloading drops ${listed(owners)}.`,
      confirmLabel: "Discard and reload",
      variant: "destructive",
    });
    if (!ok) {
      return;
    }
  }
  reloading = true;
  reload();
}

function listed(items: readonly string[]): string {
  return items.length < 2
    ? items.join("")
    : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1] ?? ""}`;
}

// deadset:ignore DS1102 -- test seam: stands in for location.reload
export function _setReloadForTest(fn: () => void): void {
  reload = fn;
}

// deadset:ignore DS1102 -- test seam: resets the skew state, its watchers and the banner
export function _resetForTest(): void {
  unwatch?.();
  unwatch = null;
  removals?.disconnect();
  removals = null;
  document.removeEventListener("visibilitychange", onVisibility);
  clearBannerCodes(GLOBAL_BANNER, [BANNER_CODE]);
  _resetReadGateForTest();
  reload = defaultReload;
  skewed = false;
  reloading = false;
}
