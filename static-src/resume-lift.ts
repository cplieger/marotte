// The resume control floats over the reading column's end corner on a phone-shaped screen, where it can cover the
// horizontal scrollbar of a code block or table and take the pointer from its thumb.

/** The horizontal scrollers a rendered message holds: a code block's `pre` and a table region. */
const SCROLLERS = ".cp-code > pre, .cp-table-scroll";

/** Keep `btn` clear of every horizontal scrollbar under it inside `scroller`: while it shows and covers one, it is
 *  lifted above that bar by the bar's thickness and its `--sp-2` gap, and put back once it covers none. */
export function liftResumeOverScrollbars(scroller: HTMLElement, btn: HTMLElement): void {
  let frame = 0;
  let lifted = 0;
  const place = (): void => {
    frame = 0;
    lifted = liftFor(scroller, btn, lifted);
    if (lifted === 0) {
      btn.style.removeProperty("translate");
    } else {
      btn.style.translate = `0 ${String(-lifted)}px`;
    }
  };
  const queue = (): void => {
    frame ||= requestAnimationFrame(place);
  };
  scroller.addEventListener("scroll", queue, { passive: true });
  new MutationObserver(queue).observe(btn, { attributes: true, attributeFilter: ["class"] });
}

/** How far `btn` must rise to clear the highest scrollbar band it covers; 0 while hidden or covering none. */
function liftFor(scroller: HTMLElement, btn: HTMLElement, lifted: number): number {
  if (btn.classList.contains("hidden")) {
    return 0;
  }
  const r = btn.getBoundingClientRect();
  // The rect carries the current lift; the bands are judged against the resting box.
  const top = r.top + lifted;
  const bottom = r.bottom + lifted;
  const gap = parseFloat(getComputedStyle(btn).getPropertyValue("--sp-2")) || 0;
  let lift = 0;
  for (const el of scroller.querySelectorAll<HTMLElement>(SCROLLERS)) {
    if (el.scrollWidth <= el.clientWidth) {
      continue;
    }
    const cs = getComputedStyle(el);
    const borderEnd = parseFloat(cs.borderBottomWidth) || 0;
    const bar =
      el.offsetHeight - el.clientHeight - (parseFloat(cs.borderTopWidth) || 0) - borderEnd;
    if (bar <= 0) {
      continue; // an overlay scrollbar reserves no band to clear
    }
    const e = el.getBoundingClientRect();
    const barBottom = e.bottom - borderEnd;
    const barTop = barBottom - bar;
    if (barTop < bottom && barBottom > top && e.left < r.right && e.right > r.left) {
      lift = Math.max(lift, bottom - barTop + gap);
    }
  }
  return lift;
}
