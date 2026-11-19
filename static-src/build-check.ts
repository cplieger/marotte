// A page compiled into one build talking to a server of another (`connected.build`). It stops
// reading routes, its stores keep what they hold and its writes still send; it reloads itself
// while hidden unless unsaved.ts reports input only the page holds, and offers Reload while
// visible, each through page-reload.ts. A server back on the page's build ends all of it.

import { effect, untracked } from "@cplieger/reactive";
import { GLOBAL_BANNER, clearBannerCodes, ensureBound, showBanner } from "./banner-stack.js";
import { confirm } from "./confirm.js";
import { reloadAsAsked, reloadPage } from "./page-reload.js";
import { reopenReads, stopReads } from "./read-gate.js";
import { bootMode } from "./reload-guard.js";
import { recheckUnsaved, unsavedOwners } from "./unsaved.js";
import type { ServerEvent } from "./types.js";

const BANNER_CODE = "build-skew";
const UPDATED = "marotte was updated. Reload to keep working.";
const SAVE_FIRST = "marotte was updated. Save your changes, then reload.";

let skewed = false;
let unwatch: (() => void) | null = null;
let removals: MutationObserver | null = null;

/** The frame route with every `connected` frame's build compared first, so no `connected`
 *  handler reads from a server of another build. */
export function checkingBuild(route: (evt: ServerEvent) => boolean): (evt: ServerEvent) => boolean {
  return (evt) => {
    if (evt.type === "connected") {
      const build = (evt.payload as { build?: unknown } | undefined)?.build;
      noteServerBuild(typeof build === "string" ? build : "");
    }
    return route(evt);
  };
}

/**
 * Compare the server's build with the one this page was compiled from. "" is a server that embeds
 * no bundle, which claims nothing, so it neither starts nor ends a skew.
 */
function noteServerBuild(build: string): void {
  if (build === "") {
    return;
  }
  if (build === __BUILD_STAMP__) {
    if (skewed) {
      endSkew();
    }
    return;
  }
  if (skewed) {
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
  reloadPage(mayReloadItself);
}

// Asked again when reloadPage decides: the page can be shown, held or back on its own build by
// then.
function mayReloadItself(): boolean {
  // A reduced boot is the reload-loop guard's verdict (reload-guard.ts): another automatic reload
  // would feed the loop it is bounding.
  return (
    skewed &&
    document.visibilityState === "hidden" &&
    unsavedOwners().length === 0 &&
    bootMode() !== "reduced"
  );
}

function endSkew(): void {
  unwatch?.();
  unwatch = null;
  removals?.disconnect();
  removals = null;
  document.removeEventListener("visibilitychange", onVisibility);
  clearBannerCodes(GLOBAL_BANNER, [BANNER_CODE]);
  reopenReads();
  skewed = false;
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
  // The server can be back on this page's build by the time the person answers.
  reloadAsAsked(() => skewed, owners);
}

function listed(items: readonly string[]): string {
  return items.length < 2
    ? items.join("")
    : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1] ?? ""}`;
}

// deadset:ignore DS1102 -- test seam: resets the skew state, its watchers and the banner
export function _resetForTest(): void {
  endSkew();
}
