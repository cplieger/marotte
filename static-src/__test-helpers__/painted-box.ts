// Where a control's hover and press backgrounds paint, against the box that holds it. Importers run in a browser project.
import { mountAppCSS } from "./css-rules.js";

export interface Edges {
  readonly top: number;
  readonly right: number;
  readonly bottom: number;
  readonly left: number;
}

function px(value: string): number {
  return Number.parseFloat(value);
}

/** The padding box of `el`: its border box less `border` on each side. */
function inside(el: Element): Edges {
  const r = el.getBoundingClientRect();
  const cs = getComputedStyle(el);
  return {
    top: r.top + px(cs.borderTopWidth),
    right: r.right - px(cs.borderRightWidth),
    bottom: r.bottom - px(cs.borderBottomWidth),
    left: r.left + px(cs.borderLeftWidth),
  };
}

/** The box a hover or selected background fills, from the `background-clip` in force. */
export function hoverBox(el: Element): Edges {
  const clip = getComputedStyle(el).backgroundClip;
  if (clip === "border-box") {
    const r = el.getBoundingClientRect();
    return { top: r.top, right: r.right, bottom: r.bottom, left: r.left };
  }
  if (clip === "padding-box") {
    return inside(el);
  }
  throw new Error(`unmodelled background-clip ${clip}`);
}

/** The bound of the press wash: 03-base.css paints it as an inset `box-shadow`, which clips at the padding box. */
export function washBound(el: Element): Edges {
  return inside(el);
}

/** The shipped stylesheet with every `:active` rewritten to `.${cls}`, so a test reads the pressed cascade by adding the
 *  class (a synthetic press drives no `:active`). Remove the returned element after the suite. */
export function mountAppCSSActiveAs(cls: string): HTMLStyleElement {
  const style = mountAppCSS();
  style.textContent = (style.textContent ?? "").replaceAll(":active", `.${cls}`);
  return style;
}

/** The computed `Canvas` colour in the media in force: a system colour keeps its value under forced colours. */
export function canvasColor(el: Element): string {
  const probe = document.createElement("div");
  probe.style.cssText = "position:absolute;visibility:hidden;color:Canvas";
  el.appendChild(probe);
  const c = getComputedStyle(probe).color;
  probe.remove();
  return c;
}

/** The padding box of `el`: what a child's background must stay inside to read as inset from it. */
export function paddingBox(el: Element): Edges {
  return inside(el);
}

/** `--hover-inset` in px, resolved on `el`; 0 while the token is undeclared. */
export function insetPx(el: Element): number {
  const probe = document.createElement("div");
  probe.style.cssText = "position:absolute;visibility:hidden;inline-size:var(--hover-inset)";
  el.appendChild(probe);
  const w = probe.getBoundingClientRect().width;
  probe.remove();
  return w;
}

/** `--hit-floor` in px at the tier in force. */
export function hitFloorPx(el: Element): number {
  const probe = document.createElement("div");
  probe.style.cssText = "position:absolute;visibility:hidden;inline-size:var(--hit-floor)";
  el.appendChild(probe);
  const w = probe.getBoundingClientRect().width;
  probe.remove();
  return w;
}
