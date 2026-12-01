// The shipped shell (`#app` from index.html) under the shipped stylesheet, and the claims the phone layout and the
// resume control make about it, for the touch and the mouse projects alike.

import { expect } from "vitest";
import { page as browser } from "vitest/browser";
import indexHtml from "../../static/index.html?raw";
import { mountAppCSS } from "./css-rules.js";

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

/** The shipped sheet with a notched phone's side insets, `px` on both inline edges, as iOS reports them on its side. */
export async function sideInsets(px: number): Promise<void> {
  style!.textContent = style!.textContent.replace(
    /env\(\s*safe-area-inset-(?:left|right)\s*(?:,[^)]*)?\)/g,
    `${String(px)}px`,
  );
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
export interface ReadingArea {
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
