// Platform detection & iOS workarounds. Runs once at import time; everything is a static read after
// that.

import { isIOSFamily } from "./focus-zoom.js";

export const isStandalone: boolean =
  (navigator as { standalone?: boolean }).standalone === true ||
  window.matchMedia("(display-mode: standalone)").matches;

export const isIOS: boolean = isIOSFamily(navigator);

// ---------------------------------------------------------------------------
// guardDuplicateActivation — absorbs duplicated pointer→click dispatch of ONE
// physical activation; the 300 ms tap-delay class is already eliminated by
// `touch-action: manipulation`. Keyboard activations are never filtered.
// ---------------------------------------------------------------------------

// A duplicate dispatch replays one gesture within a few ms; no deliberate human input falls under
// 50 ms (fastest sustained clicking is ~60 ms+ apart).
const GHOST_CLICK_MS = 50;

/** A keyboard activation (detail 0 / no pointerType) always dispatches. `now` is a test seam. */
export function guardDuplicateActivation(
  fn: (e: MouseEvent) => void,
  now: () => number = () => performance.now(),
): (e: MouseEvent) => void {
  let lastPointerType = "";
  let lastAcceptedAt = -Infinity;
  return (e: MouseEvent): void => {
    const pointerType = e instanceof PointerEvent ? e.pointerType : "";
    if (e.detail > 0 && pointerType !== "") {
      const t = now();
      if (pointerType === lastPointerType && t - lastAcceptedAt < GHOST_CLICK_MS) {
        return;
      }
      lastPointerType = pointerType;
      lastAcceptedAt = t;
    }
    fn(e);
  };
}

// fixIOSViewport — keeps a focused input visible when the iOS virtual keyboard raises and the
// VISUAL VIEWPORT shrinks under it. Debounced so it fires once after the keyboard animation
// settles, and never blurs the input.

export function fixIOSViewport(input: HTMLElement): (() => void) | undefined {
  if (window.visualViewport == null) {
    return undefined;
  }
  let timer = 0;
  const handler = (): void => {
    clearTimeout(timer);
    timer = window.setTimeout(() => {
      if (document.activeElement === input) {
        input.scrollIntoView({ block: "nearest" });
      }
    }, 120);
  };
  window.visualViewport.addEventListener("resize", handler);
  return () => {
    clearTimeout(timer);
    window.visualViewport?.removeEventListener("resize", handler);
  };
}

// WebKit on iOS can leave a field focused from script without editing it, and a press on the
// already-focused field fires no new focus, so no caret shows until a blur and re-focus inside a user
// gesture (https://github.com/actualbudget/actual/issues/2392). Touch starts editing on its own.

/** On iOS-family WebKit, the first non-touch press on `input` after a focus no press started
 *  re-focuses it before the press places the caret. `ios` is a test seam. */
export function refocusOnPointerPress(input: HTMLElement, ios: boolean = isIOS): void {
  if (!ios) {
    return;
  }
  let pressed = false;
  let scripted = false;
  input.addEventListener("focus", () => {
    scripted = !pressed;
    pressed = false;
  });
  input.addEventListener("pointerdown", (e: PointerEvent) => {
    if (document.activeElement !== input) {
      pressed = true;
      return;
    }
    if (e.pointerType === "touch" || !scripted) {
      return;
    }
    pressed = true;
    input.blur();
    input.focus({ preventScroll: true });
  });
}

// initSidebarSwipe — edge-swipe-to-open and swipe-left-to-close gestures for the PWA sidebar, in
// standalone (PWA) mode only: a browser tab's edge swipe navigates the tab's history, out of marotte
// on a fresh tab. Standalone iOS has the same swipe since 12.2, but it walks only the app's own
// history (https://medium.com/@firt/whats-new-on-ios-12-2-for-progressive-web-apps-75c348f8e945).

export function initSidebarSwipe(chatArea: HTMLElement, sidebar: HTMLElement): void {
  if (!isStandalone) {
    return;
  }

  let startX = 0;
  let startY = 0;
  let tracking = false;

  const reset = (): void => {
    tracking = false;
  };

  chatArea.addEventListener(
    "touchstart",
    (e: TouchEvent) => {
      const t = e.touches[0];
      if (t === undefined) {
        return;
      }
      if (t.clientX <= 30) {
        startX = t.clientX;
        startY = t.clientY;
        tracking = true;
      }
    },
    { passive: true },
  );
  chatArea.addEventListener(
    "touchmove",
    (e: TouchEvent) => {
      if (!tracking) {
        return;
      }
      const t = e.touches[0];
      if (t === undefined) {
        return;
      }
      const dx = t.clientX - startX;
      const dy = Math.abs(t.clientY - startY);
      if (dx > 50 && dx > dy) {
        sidebar.classList.add("open");
        tracking = false;
      }
    },
    { passive: true },
  );
  chatArea.addEventListener("touchend", reset, { passive: true });

  sidebar.addEventListener(
    "touchstart",
    (e: TouchEvent) => {
      const t = e.touches[0];
      if (t === undefined) {
        return;
      }
      if (sidebar.classList.contains("open")) {
        startX = t.clientX;
        startY = t.clientY;
        tracking = true;
      }
    },
    { passive: true },
  );
  sidebar.addEventListener(
    "touchmove",
    (e: TouchEvent) => {
      if (!tracking) {
        return;
      }
      const t = e.touches[0];
      if (t === undefined) {
        return;
      }
      const dx = startX - t.clientX;
      const dy = Math.abs(t.clientY - startY);
      if (dx > 50 && dx > dy) {
        sidebar.classList.remove("open");
        tracking = false;
      }
    },
    { passive: true },
  );
  sidebar.addEventListener("touchend", reset, { passive: true });
}
