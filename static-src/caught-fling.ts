// caught-fling.ts — Whether a touch press caught a momentum scroll, from each scroller's last `scroll`.

/** A momentum scroll fires `scroll` every frame, so a scroller silent this long had stopped before the touch. */
export const SCROLL_SETTLED_MS = 100;

const lastScroll = new WeakMap<EventTarget, number>();
let scrollsTracked = false;

/** Start recording each scroller's last scroll time, which `caughtFling` reads. Idempotent. */
export function watchForFlings(): void {
  if (scrollsTracked) {
    return;
  }
  scrollsTracked = true;
  // `scroll` does not bubble, so the capture phase on `document` sees every scroller's.
  document.addEventListener(
    "scroll",
    (e) => {
      if (e.target !== null) {
        lastScroll.set(e.target, e.timeStamp);
      }
    },
    { capture: true, passive: true },
  );
}

/** The one verdict on whether a press caught a fling: a scroller holding its target scrolled within
 *  `SCROLL_SETTLED_MS` before it, so the finger rests on whichever row the fling stopped under. A
 *  scroll after the press is never the finger's, whose own travel ends a hold by the slop or a
 *  `pointercancel`: it is a layout clamp, such as the drag lift folding sub-tabs, or a programmatic
 *  scroll. False for every press until `watchForFlings` has run. */
export function caughtFling(e: PointerEvent): boolean {
  for (let n = e.target instanceof Node ? e.target : null; n !== null; n = n.parentNode) {
    const t = lastScroll.get(n);
    if (t !== undefined && e.timeStamp - t < SCROLL_SETTLED_MS) {
      return true;
    }
  }
  return false;
}
