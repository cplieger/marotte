// The shipped shell (`#app` from index.html) under the shipped stylesheet, and the claims the phone layout and the
// resume control make about it, for the touch and the mouse projects alike.

import { expect } from "vitest";
import { page as browser, userEvent } from "vitest/browser";
import indexHtml from "../../static/index.html?raw";
import { mountAppCSS } from "./css-rules.js";
import type { ViewportBox } from "../viewport-frame.js";

let style: HTMLStyleElement | null = null;

/** The shell at `w`x`h` on the `tier` the app would write, its transcript filled with long lines. */
export async function mountShell(w: number, h: number, tier: "fine" | "coarse"): Promise<void> {
  await browser.viewport(w, h);
  expect([window.innerWidth, window.innerHeight], "the viewport resized").toEqual([w, h]);
  document.documentElement.dataset["pointer"] = tier;
  style ??= mountAppCSS();
  const doc = new DOMParser().parseFromString(indexHtml, "text/html");
  const app = doc.getElementById("app")!;
  document.body.replaceChildren(document.importNode(app, true));
  document.body.style.margin = "0";
  fillTranscript();
  await frames();
  publishScrollbar();
  await frames();
}

/** The chat scroller's classic scrollbar width on the root, as `scroll-controller.ts` publishes it. */
function publishScrollbar(): void {
  const wrap = document.querySelector<HTMLElement>("#messages-wrap")!;
  document.documentElement.style.setProperty(
    "--scrollbar-w",
    `${String(wrap.offsetWidth - wrap.clientWidth)}px`,
  );
}

/** The shipped sheet with a notched phone's side insets: `left` px on the left edge and `right` px on the right, both
 *  `left` by default, as iOS reports them on its side. */
export async function sideInsets(left: number, right = left): Promise<void> {
  await rewriteSheet((css) =>
    css
      .replace(/env\(\s*safe-area-inset-left\s*(?:,[^)]*)?\)/g, `${String(left)}px`)
      .replace(/env\(\s*safe-area-inset-right\s*(?:,[^)]*)?\)/g, `${String(right)}px`),
  );
}

/** The mounted sheet rewritten by `edit`, laid out again. */
export async function rewriteSheet(edit: (css: string) => string): Promise<void> {
  style!.textContent = edit(style!.textContent);
  await frames();
  publishScrollbar();
  await frames();
}

export async function unmountShell(): Promise<void> {
  document.body.replaceChildren();
  document.body.style.removeProperty("margin");
  style?.remove();
  style = null;
  document.documentElement.style.removeProperty("--scrollbar-w");
  delete document.documentElement.dataset["pointer"];
  await browser.viewport(1280, 720);
}

/** Two frames twice, then every finite transition and animation finished, so a read sees where things rest. */
export async function frames(): Promise<void> {
  for (let i = 0; i < 2; i++) {
    await new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(r)));
  }
  restAll();
}

function restAll(): void {
  for (const a of document.getAnimations()) {
    if (Number.isFinite(a.effect?.getComputedTiming().endTime)) {
      a.finish();
    }
  }
}

const LINE =
  "The step retried the build against the cached toolchain and the same linker error came back on every pass. ";

/** Paragraphs of long lines past a scroller's height in `into`, so text sits under every point of its column. */
function fillText(into: Element, className: string): void {
  for (let i = 0; i < 40; i++) {
    const p = document.createElement("p");
    p.className = className;
    p.textContent = LINE.repeat(3);
    into.append(p);
  }
}

/** The active transcript view filled, the capped column the transcript draws in. */
function fillTranscript(): void {
  const view = document.createElement("div");
  view.className = "transcript-view is-active";
  fillText(view, "message");
  document.querySelector("#messages")!.append(view);
}

/** The drawer layout: the sidebar off-canvas until opened, the menu button in the header, the chat area full width. */
export function drawerLayout(w: number): void {
  const sidebar = document.querySelector<HTMLElement>("#sidebar")!;
  expect(sidebar.getBoundingClientRect().right, "the sidebar off-canvas").toBeLessThanOrEqual(0.5);
  expect(
    document.querySelector<HTMLElement>("#menu-toggle")!.checkVisibility(),
    "the menu button",
  ).toBe(true);
  const area = document.querySelector<HTMLElement>("#chat-area")!.getBoundingClientRect();
  expect(area.left, "the chat area from the screen's start").toBeCloseTo(0, 0);
  expect(area.width, "the chat area full width").toBeCloseTo(w, 0);
  restAll();
  const probe = document.createElement("div");
  probe.style.background = "var(--c-bg-primary)";
  document.body.append(probe);
  const flat = getComputedStyle(probe).backgroundColor;
  probe.remove();
  expect(getComputedStyle(document.body).backgroundColor, "the flat page canvas").toBe(flat);

  sidebar.classList.add("open");
  restAll();
  const open = sidebar.getBoundingClientRect();
  sidebar.classList.remove("open");
  restAll();
  expect(open.left, "the opened drawer at the screen's start").toBeCloseTo(0, 0);
  expect(open.width, "the opened drawer over the whole screen").toBeCloseTo(w, 0);
  expect(
    document.querySelector<HTMLElement>("#sidebar-close")!.checkVisibility(),
    "the drawer's close button",
  ).toBe(true);
}

/** The docked layout: the sidebar on screen beside the chat area, no menu button. */
export function dockedLayout(): void {
  const sidebar = document.querySelector<HTMLElement>("#sidebar")!.getBoundingClientRect();
  expect(sidebar.left, "the sidebar docked at the screen's start").toBeCloseTo(0, 0);
  expect(sidebar.width, "the sidebar has a width").toBeGreaterThan(100);
  expect(
    document.querySelector<HTMLElement>("#menu-toggle")!.checkVisibility(),
    "no menu button",
  ).toBe(false);
  const area = document.querySelector<HTMLElement>("#chat-area")!.getBoundingClientRect();
  expect(area.left, "the chat area after the sidebar").toBeGreaterThanOrEqual(sidebar.right - 0.5);
}

/** Where a resume control reads: the scroller it follows, the text in it, the area it must stay inside, the
 *  capped column the text draws in and the composer's box that column shares its start with. */
interface ReadingArea {
  scroller: string;
  text: string;
  area: string;
  column: string;
  composer: string;
}

const CHAT: ReadingArea = {
  scroller: "#messages-wrap",
  text: "#messages",
  area: "#messages-wrap-outer",
  column: ".transcript-view.is-active",
  composer: "#prompt-box",
};

/** The run tab's page: one scroller holding the page's body and the control after it. */
export const RUN_PAGE: ReadingArea = {
  scroller: "#run-view > .page-content",
  text: "#run-body",
  area: "#run-view > .page-content",
  column: "#run-body",
  composer: "#run-composer > .prompt-box",
};

/** The reading area's column starts where its composer's box does: one measure for the two. */
export function startsOnComposer(where: ReadingArea = CHAT): void {
  const column = document.querySelector(where.column)!.getBoundingClientRect();
  const composer = document.querySelector(where.composer)!.getBoundingClientRect();
  expect(composer.width, "the composer is laid out").toBeGreaterThan(0);
  expect(
    Math.abs(column.left - composer.left),
    `the column's start ${String(column.left)} on the composer's ${String(composer.left)}`,
  ).toBeLessThanOrEqual(0.5);
}

/** The reading area's text runs to its composer's end: no strip taken where the column's gutter holds the control. */
export function endsOnComposer(where: ReadingArea = CHAT): void {
  const column = document.querySelector(where.column)!;
  const textEnd =
    column.getBoundingClientRect().right - parseFloat(getComputedStyle(column).paddingInlineEnd);
  const composer = document.querySelector(where.composer)!.getBoundingClientRect();
  expect(composer.width, "the composer is laid out").toBeGreaterThan(0);
  expect(
    Math.abs(textEnd - composer.right),
    `the text's end ${String(textEnd)} on the composer's ${String(composer.right)}`,
  ).toBeLessThanOrEqual(0.5);
}

/** The run tab shown in place of the chat, its page filled with long lines. */
export async function showRunTab(): Promise<void> {
  document.querySelector("#chat-view")!.classList.add("hidden");
  document.querySelector("#run-view")!.classList.remove("hidden");
  fillText(document.querySelector("#run-body")!, "run-line");
  await frames();
}

/** A resume control shown, its scroller at its middle, so text fills the visible column. */
export async function showResume(
  id = "scroll-bottom",
  where: ReadingArea = CHAT,
): Promise<HTMLElement> {
  const btn = document.getElementById(id)!;
  btn.querySelector("span")!.textContent = "12 new blocks";
  btn.classList.remove("hidden");
  const wrap = document.querySelector<HTMLElement>(where.scroller)!;
  wrap.scrollTop = (wrap.scrollHeight - wrap.clientHeight) / 2;
  await frames();
  return btn;
}

/** Every line box of the text that shows inside the scroller. */
function visibleLines(where: ReadingArea): DOMRect[] {
  const wrap = document.querySelector<HTMLElement>(where.scroller)!.getBoundingClientRect();
  const lines: DOMRect[] = [];
  const walker = document.createTreeWalker(
    document.querySelector(where.text)!,
    NodeFilter.SHOW_TEXT,
  );
  const range = document.createRange();
  for (let n = walker.nextNode(); n !== null; n = walker.nextNode()) {
    range.selectNodeContents(n);
    for (const r of range.getClientRects()) {
      if (r.bottom > wrap.top && r.top < wrap.bottom && r.width > 0) {
        lines.push(r);
      }
    }
  }
  return lines;
}

/** The control inside the reading area and over no line of its text. */
export function coversNoText(btn: HTMLElement, where: ReadingArea = CHAT): void {
  const b = btn.getBoundingClientRect();
  const outer = document.querySelector(where.area)!.getBoundingClientRect();
  expect(b.width, "the control is shown").toBeGreaterThan(0);
  expect(b.left, "inside the reading area, start").toBeGreaterThanOrEqual(outer.left - 0.5);
  expect(b.right, "inside the reading area, end").toBeLessThanOrEqual(outer.right + 0.5);
  expect(b.bottom, "inside the reading area, bottom").toBeLessThanOrEqual(outer.bottom + 0.5);
  const lines = visibleLines(where);
  expect(lines.length, "text under the visible column").toBeGreaterThan(5);
  const covered = lines.filter(
    (r) => r.left < b.right && r.right > b.left && r.top < b.bottom && r.bottom > b.top,
  );
  expect(
    covered.map((r) => `${String(Math.round(r.left))}..${String(Math.round(r.right))}`),
    "line boxes under the control",
  ).toEqual([]);
}

/** `n` banners in the shell's notice band, each one line, as `banner-stack.ts` renders them. */
export async function bannersUp(n: number): Promise<HTMLElement> {
  const band = document.querySelector<HTMLElement>("#banner-stack")!;
  for (let i = 0; i < n; i++) {
    const banner = document.createElement("div");
    banner.className = "banner banner-error";
    const msg = document.createElement("span");
    msg.className = "banner-msg";
    msg.textContent = "Reconnecting to the server.";
    banner.append(msg);
    band.append(banner);
  }
  await frames();
  return band;
}

/** `n` shown error toasts, each with an action, in one body-level stack, where the library mounts it. `long` wraps
 *  each message over several lines. */
export async function toastsUp(n: number, long = false): Promise<HTMLElement> {
  const stack = document.createElement("div");
  stack.className = "uip-toast-stack";
  for (let i = 0; i < n; i++) {
    const toast = document.createElement("div");
    toast.className = "uip-toast uip-toast--error is-shown";
    const msg = document.createElement("span");
    msg.className = "uip-toast-msg";
    msg.textContent =
      (long ? LINE.repeat(2) : "") + "Could not close that tab, so it was put back.";
    const action = document.createElement("button");
    action.type = "button";
    action.className = "uip-toast-retry";
    action.textContent = "Open";
    toast.append(msg, action);
    stack.append(toast);
  }
  document.body.append(stack);
  await frames();
  return stack;
}

/** The chat view hidden behind another route's view, the files page, as `showView` swaps them. */
export async function onFilesRoute(): Promise<void> {
  document.querySelector("#chat-view")!.classList.add("hidden");
  document.querySelector("#files-view")!.classList.remove("hidden");
  await frames();
}

/** The drawer opened or closed, at rest. */
export async function drawer(open: boolean): Promise<void> {
  document.querySelector("#sidebar")!.classList.toggle("open", open);
  await frames();
}

/** The first toast's top sits on the notice band's bottom edge, banner-to-toast gap included. */
export function toastOnBand(stack: HTMLElement, what: string): void {
  const band = document.querySelector("#banner-stack")!.getBoundingClientRect();
  const top = stack.querySelector(".uip-toast")!.getBoundingClientRect().top;
  expect(
    Math.abs(top - band.bottom),
    `${what}: the toast's top ${String(top)} on the band's bottom ${String(band.bottom)}`,
  ).toBeLessThanOrEqual(0.5);
}

/** The visible viewport, `width`x`height` at `offsetLeft`,`offsetTop` of the layout viewport. */
export function visibleBox(
  width: number,
  height: number,
  offsetLeft = 0,
  offsetTop = 0,
): ViewportBox {
  return { offsetLeft, offsetTop, width, height };
}

/** Every toast's action reachable: the stack inside the visible viewport `box`, a wheel over its first toast scrolls
 *  it to its end, and there the last action shows whole inside `box` and takes a tap at its centre. */
export async function lastActionReachable(stack: HTMLElement, box: ViewportBox): Promise<void> {
  const bottom = box.offsetTop + box.height;
  const right = box.offsetLeft + box.width;
  const s = stack.getBoundingClientRect();
  expect(
    [s.top >= box.offsetTop - 0.5, s.bottom <= bottom + 0.5],
    `the stack ${String(s.top)}..${String(s.bottom)} on screen`,
  ).toEqual([true, true]);
  const end = stack.scrollHeight - stack.clientHeight;
  expect(end, "the toasts overflow the stack").toBeGreaterThan(0);
  await userEvent.wheel(stack.querySelector(".uip-toast")!, { delta: { y: stack.scrollHeight } });
  await expect
    .poll(() => stack.scrollTop, { message: "a wheel over a toast scrolls the stack to its end" })
    .toBeGreaterThanOrEqual(end - 1);
  const actions = stack.querySelectorAll<HTMLElement>(".uip-toast-retry");
  const last = actions[actions.length - 1]!;
  const r = last.getBoundingClientRect();
  expect(r.height, "the last action is laid out").toBeGreaterThan(0);
  expect(
    [
      r.top >= box.offsetTop - 0.5,
      r.bottom <= bottom + 0.5,
      r.left >= box.offsetLeft - 0.5,
      r.right <= right + 0.5,
    ],
    `the last action ${String(r.left)},${String(r.top)}..${String(r.right)},${String(r.bottom)} on screen`,
  ).toEqual([true, true, true, true]);
  const hit = document.elementFromPoint(r.left + r.width / 2, r.top + r.height / 2);
  expect(hit === last || last.contains(hit), "a tap lands on the last action").toBe(true);
}

/** A scroller at its live edge, its resume control hidden as the scroll owner leaves it there. */
export async function atLiveEdge(id = "scroll-bottom", where: ReadingArea = CHAT): Promise<void> {
  document.getElementById(id)!.classList.add("hidden");
  const wrap = document.querySelector<HTMLElement>(where.scroller)!;
  wrap.scrollTop = wrap.scrollHeight;
  await frames();
}

/** The chat's resume control in the reading area's end corner, `--sp-2` from its end past the scrollbar and from
 *  its bottom. */
export function inEndCorner(btn: HTMLElement): void {
  const b = btn.getBoundingClientRect();
  const outer = document.querySelector(CHAT.area)!.getBoundingClientRect();
  const scrollbar = parseFloat(
    getComputedStyle(document.documentElement).getPropertyValue("--scrollbar-w"),
  );
  expect(outer.right - b.right - scrollbar, "the end inset past the scrollbar").toBeCloseTo(8, 0);
  expect(outer.bottom - b.bottom, "the bottom inset").toBeCloseTo(8, 0);
}

/** The reading area's text ends as far from its scroller's end edge as it starts from its start edge, and is as wide
 *  as the scroller's content box or the column's cap, whichever is less: no strip reserved at the end, nor one at each
 *  edge, in either direction. */
export function noEndStrip(where: ReadingArea): void {
  const scroller = document.querySelector<HTMLElement>(where.scroller)!;
  const s = scroller.getBoundingClientRect();
  const sPad = getComputedStyle(scroller);
  const column = document.querySelector(where.column)!;
  const c = column.getBoundingClientRect();
  const pad = getComputedStyle(column);
  const fromLeft = c.left + parseFloat(pad.paddingLeft) - s.left;
  const fromRight = s.right - (c.right - parseFloat(pad.paddingRight));
  expect(
    Math.abs(fromLeft - fromRight),
    `the text ${String(fromLeft)} from the left edge and ${String(fromRight)} from the right`,
  ).toBeLessThanOrEqual(0.5);
  const content =
    scroller.clientWidth - parseFloat(sPad.paddingLeft) - parseFloat(sPad.paddingRight);
  const text = c.width - parseFloat(pad.paddingLeft) - parseFloat(pad.paddingRight);
  expect(text, "the text as wide as the scroller's content box or the column's cap").toBeCloseTo(
    Math.min(content, parseFloat(pad.maxWidth)),
    0,
  );
}

/** A short link at the end of its own line in the reading area's text, scrolled under the shown control `btn`. */
export async function endLinkUnderControl(
  btn: HTMLElement,
  where: ReadingArea = CHAT,
): Promise<HTMLAnchorElement> {
  const text = document.querySelector(where.text)!;
  const lines = text.querySelectorAll("p");
  const p = document.createElement("p");
  p.style.textAlign = "end";
  const link = document.createElement("a");
  link.href = "#end-link";
  link.textContent = "Open";
  p.append(link);
  lines[Math.floor(lines.length / 2)]!.after(p);
  await frames();
  const b = btn.getBoundingClientRect();
  const l = link.getBoundingClientRect();
  document.querySelector<HTMLElement>(where.scroller)!.scrollTop +=
    (l.top + l.bottom) / 2 - (b.top + b.bottom) / 2;
  await frames();
  expect(overlaps(link, btn), "the link under the control").toBe(true);
  return link;
}

/** Whether `a`'s and `b`'s boxes share any area. */
export function overlaps(a: Element, b: Element): boolean {
  const r = a.getBoundingClientRect();
  const q = b.getBoundingClientRect();
  return r.left < q.right && r.right > q.left && r.top < q.bottom && r.bottom > q.top;
}

/** The run tab's resume control in its scroller's end corner: on the content box's end, past the scroller's padding
 *  and its scrollbar gutter on that side, and `--sp-4` above its padding box's bottom, where a sticky offset counts
 *  from. */
export function inRunPageCorner(btn: HTMLElement): void {
  const b = btn.getBoundingClientRect();
  const scroller = document.querySelector<HTMLElement>(RUN_PAGE.scroller)!;
  const s = scroller.getBoundingClientRect();
  const pad = getComputedStyle(scroller);
  const gutter = (scroller.offsetWidth - scroller.clientWidth) / 2;
  if (pad.direction === "rtl") {
    expect(b.left - s.left - gutter, "the end inset past the gutter").toBeCloseTo(
      parseFloat(pad.paddingLeft),
      0,
    );
  } else {
    expect(s.right - b.right - gutter, "the end inset past the gutter").toBeCloseTo(
      parseFloat(pad.paddingRight),
      0,
    );
  }
  expect(s.bottom - parseFloat(pad.paddingBottom) - b.bottom, "the bottom inset").toBeCloseTo(
    16,
    0,
  );
}

/** A tap on the floating control lands on it: where it overlaps a line of text, at the middle of the overlap, and
 *  at its centre where it overlaps none. `overText` demands a scrolled transcript and at least one overlap. */
export function takesTapOverText(
  btn: HTMLElement,
  where: ReadingArea = CHAT,
  overText = false,
): void {
  const b = btn.getBoundingClientRect();
  const over = visibleLines(where)
    .map((r) => ({
      left: Math.max(r.left, b.left),
      right: Math.min(r.right, b.right),
      top: Math.max(r.top, b.top),
      bottom: Math.min(r.bottom, b.bottom),
    }))
    .filter((r) => r.right > r.left && r.bottom > r.top);
  if (overText) {
    const wrap = document.querySelector<HTMLElement>(where.scroller)!;
    expect(wrap.scrollHeight, "the transcript overflows its scroller").toBeGreaterThan(
      wrap.clientHeight,
    );
    expect(over.length, "lines of text under the control").toBeGreaterThan(0);
  }
  const points =
    over.length > 0
      ? over.map((r) => [(r.left + r.right) / 2, (r.top + r.bottom) / 2] as const)
      : [[b.left + b.width / 2, b.top + b.height / 2] as const];
  for (const [x, y] of points) {
    const hit = document.elementFromPoint(x, y);
    expect(
      hit === btn || btn.contains(hit),
      `a tap at ${String(Math.round(x))},${String(Math.round(y))}`,
    ).toBe(true);
  }
}
