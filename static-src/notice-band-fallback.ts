// The notice band's place in an engine with no anchor positioning (Firefox before 147). The band sits under the chat
// toolbar's rendered bottom edge and the toast stack under the band's (`.banner-stack`, 13-messages.css;
// `.uip-toast-stack`, 04-uip-skin.css), both read through `anchor()` where the engine has it. Here the two edges are
// measured instead and published on the root as `--chat-toolbar-bottom`, from the band's containing block, and
// `--notice-band-bottom`, from the viewport, again whenever the toolbar, the band or the window changes size;
// while the band's view is hidden, the toast stack's edge is the toolbar's.

import { maybeEl, queryEl } from "./dom.js";

const ANCHORS = "top: anchor(--notice-band bottom)";

/** Measure and publish the two edges in an engine that cannot anchor, until the returned function stops it; a no-op
 *  where it can. Call once. */
export function publishNoticeBand(): () => void {
  const none = (): void => undefined;
  if (CSS.supports(`(${ANCHORS})`)) {
    return none;
  }
  const toolbar = queryEl<HTMLElement>(".chat-toolbar");
  const band = maybeEl<HTMLElement>("banner-stack");
  if (toolbar == null || band == null) {
    return none;
  }
  const root = document.documentElement;
  const measure = (): void => {
    const area = band.offsetParent;
    if (area instanceof HTMLElement) {
      const top = area.getBoundingClientRect().top + area.clientTop;
      root.style.setProperty(
        "--chat-toolbar-bottom",
        `${String(toolbar.getBoundingClientRect().bottom - top)}px`,
      );
      root.style.setProperty(
        "--notice-band-bottom",
        `${String(band.getBoundingClientRect().bottom)}px`,
      );
      return;
    }
    // A band in a hidden view measures all zeros, so a toast stands `--sp-2` under the toolbar, which shows on every
    // route; with neither shown, the CSS fallbacks place it.
    root.style.removeProperty("--chat-toolbar-bottom");
    if (toolbar.offsetParent === null) {
      root.style.removeProperty("--notice-band-bottom");
      return;
    }
    root.style.setProperty(
      "--notice-band-bottom",
      `calc(${String(toolbar.getBoundingClientRect().bottom)}px + var(--sp-2))`,
    );
  };
  const observer = new ResizeObserver(measure);
  observer.observe(toolbar);
  observer.observe(band);
  window.addEventListener("resize", measure);
  measure();
  return () => {
    observer.disconnect();
    window.removeEventListener("resize", measure);
  };
}
