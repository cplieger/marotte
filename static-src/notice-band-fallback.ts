// The notice band's place in an engine with no anchor positioning (Firefox before 147). The band sits under the chat
// toolbar's rendered bottom edge and the toast stack under the band's (`.banner-stack`, 13-messages.css;
// `.uip-toast-stack`, 04-uip-skin.css), both read through `anchor()` where the engine has it. Here the two edges are
// measured instead and published on the root as `--chat-toolbar-bottom`, from the band's containing block, and
// `--notice-band-bottom`, from the viewport, again whenever the toolbar, the band or the window changes size.

import { maybeEl, queryEl } from "./dom.js";

const ANCHORS = "top: anchor(--notice-band bottom)";

let wired = false;

/** Measure and publish the two edges, once per document, in an engine that cannot anchor; a no-op where it can. */
export function publishNoticeBand(): void {
  if (wired || CSS.supports(`(${ANCHORS})`)) {
    return;
  }
  const toolbar = queryEl<HTMLElement>(".chat-toolbar");
  const band = maybeEl<HTMLElement>("banner-stack");
  if (toolbar == null || band == null) {
    return;
  }
  wired = true;
  const root = document.documentElement;
  const measure = (): void => {
    // A band in a hidden view measures all zeros: the CSS fallbacks place things until it renders again.
    const area = band.offsetParent;
    if (!(area instanceof HTMLElement)) {
      root.style.removeProperty("--chat-toolbar-bottom");
      root.style.removeProperty("--notice-band-bottom");
      return;
    }
    const top = area.getBoundingClientRect().top + area.clientTop;
    root.style.setProperty(
      "--chat-toolbar-bottom",
      `${String(toolbar.getBoundingClientRect().bottom - top)}px`,
    );
    root.style.setProperty(
      "--notice-band-bottom",
      `${String(band.getBoundingClientRect().bottom)}px`,
    );
  };
  const observer = new ResizeObserver(measure);
  observer.observe(toolbar);
  observer.observe(band);
  window.addEventListener("resize", measure);
  measure();
}
